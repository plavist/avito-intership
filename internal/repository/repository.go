package repository

import (
	"context"
	"errors"
	"fmt"
	"intership/internal/database"
	"intership/pkg/api"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrTeamAlreadyExists = errors.New("team already exists")
	ErrTeamNotFound      = errors.New("team not found")
	ErrUserNotFound      = errors.New("user not found")

	ErrPRAlreadyExists = errors.New("pull request already exists")
	ErrPRNotFound      = errors.New("pull request not found")

	ErrPRMerged            = errors.New("cannot reassign on merged PR")
	ErrReviewerNotAssigned = errors.New("reviewer is not assigned to this PR")
	ErrNoCandidate         = errors.New("no active replacement candidate in team")
)

type Repository struct {
	db *database.DB
}

func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) AddTeam(ctx context.Context, team *api.Team) error {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	teamQuery := `INSERT INTO teams(name) VALUES ($1)`

	_, err = tx.Exec(ctx, teamQuery, team.TeamName)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
			return ErrTeamAlreadyExists
		}
		return fmt.Errorf("failed to insert team: %w", err)
	}

	memberQuery := `
		INSERT INTO users (team_name, user_id, username, is_active)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) 
		DO UPDATE SET 
			team_name = EXCLUDED.team_name,
			username = EXCLUDED.username,
			is_active = EXCLUDED.is_active
	`

	for _, m := range team.Members {
		_, err = tx.Exec(ctx, memberQuery, team.TeamName, m.UserId, m.Username, m.IsActive)
		if err != nil {
			return fmt.Errorf("failed to upsert member %r: %w", m.UserId, err)
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

func (r *Repository) GetTeam(ctx context.Context, teamName string) (*api.Team, error) {
	query := `
		SELECT 
			u.user_id,
			u.username,
			u.is_active
		FROM teams t
		LEFT JOIN users u ON t.name = u.team_name
		WHERE t.name = $1
	`

	rows, err := r.db.Pool.Query(ctx, query, teamName)
	if err != nil {
		return nil, fmt.Errorf("failed to query team: %w", err)
	}
	defer rows.Close()

	team := api.Team{
		TeamName: teamName,
		Members:  make([]api.TeamMember, 0),
	}
	found := false
	for rows.Next() {
		found = true

		var (
			userID   *string
			username *string
			isActive *bool
		)

		if err := rows.Scan(&userID, &username, &isActive); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		if userID != nil {
			member := api.TeamMember{
				UserId:   *userID,
				Username: *username,
				IsActive: *isActive,
			}
			team.Members = append(team.Members, member)
		}
	}

	if !found {
		return nil, ErrTeamNotFound
	}

	return &team, nil
}

func (r *Repository) SetUserActive(ctx context.Context, userID string, isActive bool) (*api.User, error) {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `
		UPDATE users
		SET is_active = $2
		WHERE user_id = $1
		RETURNING user_id, username, team_name, is_active
	`
	var user api.User

	err = tx.QueryRow(ctx, query, userID, isActive).Scan(
		&user.UserId,
		&user.Username,
		&user.TeamName,
		&user.IsActive,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to update user activity: %w", err)
	}

	err = tx.Commit(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return &user, nil
}

func (r *Repository) CreatePullRequest(ctx context.Context, prID, prName, authorID string) (*api.PullRequest, error) {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	teamNameQuery := `SELECT team_name FROM users WHERE user_id = $1`
	var teamName string
	err = tx.QueryRow(ctx, teamNameQuery, authorID).Scan(&teamName)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("failed to to get author team: %w", err)
	}

	insertPRQuery := `
		INSERT INTO pull_requests (id, name, author_id, status)
		VALUES ($1, $2, $3, 'OPEN')
		RETURNING created_at
	`
	var createdAt time.Time
	err = tx.QueryRow(ctx, insertPRQuery, prID, prName, authorID).Scan(&createdAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
			return nil, ErrPRAlreadyExists
		}
		return nil, fmt.Errorf("failed to insert pull request: %w", err)
	}

	selectReviewsQuery := `
		SELECT user_id 
		FROM users 
		WHERE team_name = $1 AND user_id != $2 AND is_active = true
		ORDER BY RANDOM()
		LIMIT 2
	`
	rows, err := tx.Query(ctx, selectReviewsQuery, teamName, authorID)
	if err != nil {
		return nil, fmt.Errorf("failed to select reviewers: %w", err)
	}
	defer rows.Close()

	reviewers := make([]string, 0)
	for rows.Next() {
		var reviewerID string
		if err := rows.Scan(&reviewerID); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}
		reviewers = append(reviewers, reviewerID)
	}

	if len(reviewers) > 0 {
		insertReviewersQuery := `
			INSERT INTO pr_reviewers (pull_request_id, reviewer_id)
			VALUES ($1, $2)
		`
		for _, reviewerID := range reviewers {
			_, err = tx.Exec(ctx, insertReviewersQuery, prID, reviewerID)
			if err != nil {
				return nil, fmt.Errorf("failed to insert reviewers: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return &api.PullRequest{
		PullRequestId:     prID,
		PullRequestName:   prName,
		AuthorId:          authorID,
		Status:            api.PullRequestStatusOPEN,
		AssignedReviewers: reviewers,
		CreatedAt:         &createdAt,
	}, nil
}

func (r *Repository) GetReviews(ctx context.Context, userID string) ([]api.PullRequestShort, error) {
	query := `
		SELECT 
			p.id, 
			p.name, 
			p.author_id, 
			p.status
		FROM pull_requests p
		JOIN pr_reviewers r ON p.id = r.pull_request_id
		WHERE r.reviewer_id = $1
		ORDER BY p.created_at DESC
	`
	rows, err := r.db.Pool.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query reviewers: %w", err)
	}
	defer rows.Close()

	reviews := make([]api.PullRequestShort, 0)

	for rows.Next() {
		var pr api.PullRequestShort
		var status string

		err = rows.Scan(&pr.PullRequestId, &pr.PullRequestName, &pr.AuthorId, &status)
		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}
		pr.Status = api.PullRequestShortStatus(status)
		reviews = append(reviews, pr)
	}

	return reviews, nil
}

func (r *Repository) SetPullRequestMerged(ctx context.Context, prID string) (*api.PullRequest, error) {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `
		UPDATE pull_requests
		SET 
		    status = 'MERGED',
		    merged_at = COALESCE(merged_at, NOW())
		WHERE id = $1
		RETURNING id, name, author_id, status, created_at, merged_at
	`
	var pr api.PullRequest
	var status string

	err = tx.QueryRow(ctx, query, prID).Scan(
		&pr.PullRequestId,
		&pr.PullRequestName,
		&pr.AuthorId,
		&status,
		&pr.CreatedAt,
		&pr.MergedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPRNotFound
		}
		return nil, fmt.Errorf("failed to merge PR: %w", err)
	}
	pr.Status = api.PullRequestStatus(status)

	reviewersQuery := `SELECT reviewer_id FROM pr_reviewers WHERE pull_request_id = $1`
	rows, err := tx.Query(ctx, reviewersQuery, prID)
	if err != nil {
		return nil, fmt.Errorf("failed to get reviewers: %w", err)
	}
	defer rows.Close()

	pr.AssignedReviewers = make([]string, 0)
	for rows.Next() {
		var reviewerID string
		if err := rows.Scan(&reviewerID); err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}
		pr.AssignedReviewers = append(pr.AssignedReviewers, reviewerID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return &pr, nil
}

func (r *Repository) ReassignReviewer(ctx context.Context, prID, oldReviewerID string) (*api.PullRequest, string, error) {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	prQuery := `
		SELECT 
		    p.status, 
		    p.author_id, 
		    u.team_name, 
		    p.name, 
		    p.created_at, 
		    p.merged_at
		FROM pull_requests p
		JOIN users u ON p.author_id = u.user_id
		WHERE p.id = $1
	`
	var (
		statusStr string
		authorID  string
		teamName  string
		prName    string
		createdAt *time.Time
		mergedAt  *time.Time
	)

	err = tx.QueryRow(ctx, prQuery, prID).Scan(&statusStr, &authorID, &teamName, &prName, &createdAt, &mergedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrPRNotFound
		}
		return nil, "", fmt.Errorf("failed to get PR: %w", err)
	}

	if api.PullRequestStatus(statusStr) == api.PullRequestStatusMERGED {
		return nil, "", ErrPRMerged
	}

	checkAssignQuery := `SELECT EXISTS(SELECT 1 FROM pr_reviewers WHERE pull_request_id = $1 AND reviewer_id = $2)`
	isAssigned := false
	err = tx.QueryRow(ctx, checkAssignQuery, prID, oldReviewerID).Scan(&isAssigned)
	if err != nil {
		return nil, "", fmt.Errorf("failed to check reviewer assigned: %w", err)
	}
	if !isAssigned {

		return nil, "", ErrReviewerNotAssigned
	}

	newReviewerQuery := `
		SELECT user_id 
		FROM users 
		WHERE 
			team_name = $1 
		  	AND is_active = true
		  	AND user_id != $2
		  	AND user_id != $3
		  	AND user_id NOT IN (
				SELECT reviewer_id FROM pr_reviewers WHERE pull_request_id = $4
		  	)
		ORDER BY RANDOM()
		LIMIT 1
	`
	var newReviewerID string
	err = tx.QueryRow(ctx, newReviewerQuery, teamName, authorID, oldReviewerID, prID).Scan(&newReviewerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrNoCandidate
		}
		return nil, "", fmt.Errorf("failed to find candidate: %w", err)
	}

	updateQuery := `
		UPDATE pr_reviewers 
		SET 
		    reviewer_id = $1, 
		    assigned_at = NOW()
		WHERE pull_request_id = $2 AND reviewer_id = $3
	`
	_, err = tx.Exec(ctx, updateQuery, newReviewerID, prID, oldReviewerID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to update reviewer: %w", err)
	}

	reviewersQuery := `SELECT reviewer_id FROM pr_reviewers WHERE pull_request_id = $1`
	rows, err := tx.Query(ctx, reviewersQuery, prID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get reviewers: %w", err)
	}
	defer rows.Close()

	reviewers := make([]string, 0)
	for rows.Next() {
		var rID string
		if err := rows.Scan(&rID); err != nil {
			return nil, "", fmt.Errorf("failed to scan row: %w", err)
		}
		reviewers = append(reviewers, rID)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", err
	}

	resultPR := &api.PullRequest{
		PullRequestId:     prID,
		PullRequestName:   prName,
		AuthorId:          authorID,
		Status:            api.PullRequestStatus(statusStr),
		AssignedReviewers: reviewers,
		CreatedAt:         createdAt,
		MergedAt:          mergedAt,
	}

	return resultPR, newReviewerID, nil
}
