package service

import (
	"context"
	"errors"
	"fmt"
	"intership/internal/repository"
	"intership/pkg/api"
	"log/slog"
)

var _ api.StrictServerInterface = (*Server)(nil)

type Server struct {
	repo *repository.Repository
}

func NewServer(repo *repository.Repository) *Server {
	return &Server{repo: repo}
}

func (s *Server) PostPullRequestCreate(ctx context.Context, request api.PostPullRequestCreateRequestObject) (api.PostPullRequestCreateResponseObject, error) {
	body := request.Body
	pr, err := s.repo.CreatePullRequest(ctx, body.PullRequestId, body.PullRequestName, body.AuthorId)
	if err != nil {
		if errors.Is(err, repository.ErrPRAlreadyExists) {
			var resp api.PostPullRequestCreate409JSONResponse
			resp.Error.Code = api.PREXISTS
			resp.Error.Message = fmt.Sprintf("PR '%s' already exists", body.PullRequestId)
			return resp, nil
		}
		if errors.Is(err, repository.ErrUserNotFound) {
			var resp api.PostPullRequestCreate404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "resource not found"
			return resp, nil
		}
		slog.Error("failed to create pull request", "error", err, "pr_id", body.PullRequestId)
		return nil, err
	}

	return api.PostPullRequestCreate201JSONResponse{Pr: pr}, nil
}

func (s *Server) PostPullRequestMerge(ctx context.Context, request api.PostPullRequestMergeRequestObject) (api.PostPullRequestMergeResponseObject, error) {
	prID := request.Body.PullRequestId
	pr, err := s.repo.SetPullRequestMerged(ctx, prID)
	if err != nil {
		if errors.Is(err, repository.ErrPRNotFound) {
			var resp api.PostPullRequestMerge404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "resource not found"
			return resp, nil
		}
		slog.Error("failed to merge pull request", "error", err, "pr_id", prID)
		return nil, err
	}

	return api.PostPullRequestMerge200JSONResponse{Pr: pr}, nil
}

func (s *Server) PostPullRequestReassign(ctx context.Context, request api.PostPullRequestReassignRequestObject) (api.PostPullRequestReassignResponseObject, error) {
	body := request.Body

	pr, newReviewerID, err := s.repo.ReassignReviewer(ctx, body.PullRequestId, body.OldUserId)
	if err != nil {
		if errors.Is(err, repository.ErrPRNotFound) {
			var resp api.PostPullRequestReassign404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "PR not found"
			return resp, nil
		}
		if errors.Is(err, repository.ErrUserNotFound) {
			var resp api.PostPullRequestReassign404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "user not found"
			return resp, nil
		}
		if errors.Is(err, repository.ErrPRMerged) {
			var resp api.PostPullRequestReassign409JSONResponse
			resp.Error.Code = api.PRMERGED
			resp.Error.Message = "cannot reassign on merged PR"
			return resp, nil
		}
		if errors.Is(err, repository.ErrReviewerNotAssigned) {
			var resp api.PostPullRequestReassign409JSONResponse
			resp.Error.Code = api.NOTASSIGNED
			resp.Error.Message = "reviewer is not assigned to this PR"
			return resp, nil
		}
		if errors.Is(err, repository.ErrNoCandidate) {
			var resp api.PostPullRequestReassign409JSONResponse
			resp.Error.Code = api.NOCANDIDATE
			resp.Error.Message = "no active replacement candidate in team"
			return resp, nil
		}
		slog.Error("failed to reassign PR", "error", err, "pr_id", body.PullRequestId)
		return nil, err
	}

	return api.PostPullRequestReassign200JSONResponse{Pr: *pr, ReplacedBy: newReviewerID}, nil
}

func (s *Server) GetTeamGet(ctx context.Context, request api.GetTeamGetRequestObject) (api.GetTeamGetResponseObject, error) {
	team, err := s.repo.GetTeam(ctx, request.Params.TeamName)
	if err != nil {
		if errors.Is(err, repository.ErrTeamNotFound) {
			var resp api.GetTeamGet404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "resource not found"
			return resp, nil
		}
		slog.Error("failed to get team", "error", err, "team_name", request.Params.TeamName)
		return nil, err
	}

	return api.GetTeamGet200JSONResponse{
		TeamName: team.TeamName,
		Members:  team.Members,
	}, nil
}

func (s *Server) GetUsersGetReview(ctx context.Context, request api.GetUsersGetReviewRequestObject) (api.GetUsersGetReviewResponseObject, error) {
	pr, err := s.repo.GetReviews(ctx, request.Params.UserId)
	if err != nil {
		slog.Error("failed to get user reviews", "error", err, "user_id", request.Params.UserId)
		return nil, err
	}
	return api.GetUsersGetReview200JSONResponse{
		UserId:       request.Params.UserId,
		PullRequests: pr,
	}, nil
}

func (s *Server) PostUsersSetIsActive(ctx context.Context, request api.PostUsersSetIsActiveRequestObject) (api.PostUsersSetIsActiveResponseObject, error) {
	user, err := s.repo.SetUserActive(ctx, request.Body.UserId, request.Body.IsActive)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			var resp api.PostUsersSetIsActive404JSONResponse
			resp.Error.Code = api.NOTFOUND
			resp.Error.Message = "resource not found"
			return resp, nil
		}
		slog.Error("failed to set user active status", "error", err, "user_id", request.Body.UserId)
		return nil, err
	}

	return api.PostUsersSetIsActive200JSONResponse{User: user}, nil
}

func (s *Server) PostTeamAdd(ctx context.Context, request api.PostTeamAddRequestObject) (api.PostTeamAddResponseObject, error) {
	team := request.Body

	err := s.repo.AddTeam(ctx, team)
	if err != nil {
		if errors.Is(err, repository.ErrTeamAlreadyExists) {
			var resp api.PostTeamAdd400JSONResponse
			resp.Error.Code = api.TEAMEXISTS
			resp.Error.Message = team.TeamName + " already exists"
			return resp, nil
		}
		slog.Error("failed to add team", "error", err, "team_name", team.TeamName)
		return nil, err
	}

	return api.PostTeamAdd201JSONResponse{Team: team}, nil
}
