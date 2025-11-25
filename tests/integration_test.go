package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"intership/internal/database"
	"intership/internal/repository"
	"intership/internal/service"
	"intership/pkg/api"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/stretchr/testify/suite"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

type HttpTestSuite struct {
	suite.Suite
	pgContainer *postgres.PostgresContainer
	db          *database.DB
	handler     http.Handler
	dbConnStr   string
}

func (s *HttpTestSuite) SetupSuite() {
	ctx := context.Background()

	pgContainer, err := postgres.Run(ctx,
		"postgres:17",
		postgres.WithDatabase("testdb"),
		postgres.WithUsername("user"),
		postgres.WithPassword("password"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready").
				WithOccurrence(2).
				WithStartupTimeout(5*time.Second)),
	)
	s.Require().NoError(err)
	s.pgContainer = pgContainer

	s.dbConnStr, err = pgContainer.ConnectionString(ctx, "sslmode=disable")
	s.Require().NoError(err)

	absPath, _ := filepath.Abs("../migrations")
	destPath := filepath.ToSlash(absPath)
	m, err := migrate.New("file://"+destPath, s.dbConnStr)
	s.Require().NoError(err)
	s.Require().NoError(m.Up())

	s.db, err = database.NewDB(s.dbConnStr)
	s.Require().NoError(err)

	repo := repository.NewRepository(s.db)
	svc := service.NewServer(repo)

	strictHandler := api.NewStrictHandlerWithOptions(svc, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		},
	})

	s.handler = api.Handler(strictHandler)
}

func (s *HttpTestSuite) SetupTest() {
	_, err := s.db.Pool.Exec(context.Background(), "TRUNCATE TABLE teams, users, pull_requests, pr_reviewers RESTART IDENTITY CASCADE")
	s.Require().NoError(err)
}

func (s *HttpTestSuite) makeRequest(method, url string, body interface{}, target interface{}) int {
	var bodyReader *bytes.Buffer
	if body != nil {
		jsonBody, _ := json.Marshal(body)
		bodyReader = bytes.NewBuffer(jsonBody)
	} else {
		bodyReader = bytes.NewBuffer(nil)
	}

	req := httptest.NewRequest(method, url, bodyReader)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	s.handler.ServeHTTP(w, req)

	res := w.Result()
	defer res.Body.Close()

	if target != nil {
		_ = json.NewDecoder(res.Body).Decode(target)
	}
	return res.StatusCode
}

func (s *HttpTestSuite) TestCreateTeam_Success() {
	req := api.Team{
		TeamName: "backend",
		Members: []api.TeamMember{
			{UserId: "u1", Username: "Alice", IsActive: true},
			{UserId: "u2", Username: "Bob", IsActive: true},
		},
	}

	var resp api.PostTeamAdd201JSONResponse

	code := s.makeRequest("POST", "/team/add", req, &resp)
	s.Equal(http.StatusCreated, code)
	s.Equal("backend", resp.Team.TeamName)
	s.Len(resp.Team.Members, 2)
}

func (s *HttpTestSuite) TestCreateTeam_Duplicate() {
	req := api.Team{
		TeamName: "backend",
		Members:  []api.TeamMember{{UserId: "u1", Username: "Alice", IsActive: true}},
	}

	s.Equal(http.StatusCreated, s.makeRequest("POST", "/team/add", req, nil))
	var errResp api.ErrorResponse
	code := s.makeRequest("POST", "/team/add", req, &errResp)

	s.Equal(http.StatusBadRequest, code)
	s.Equal(api.TEAMEXISTS, errResp.Error.Code)
}

func (s *HttpTestSuite) TestFull_CreatePR_And_Merge() {
	teamReq := api.Team{
		TeamName: "devs",
		Members: []api.TeamMember{
			{UserId: "u1", Username: "Author", IsActive: true},
			{UserId: "u2", Username: "Reviewer1", IsActive: true},
			{UserId: "u3", Username: "Reviewer2", IsActive: true},
		},
	}
	s.Equal(http.StatusCreated, s.makeRequest("POST", "/team/add", teamReq, nil))

	prReq := api.PostPullRequestCreateJSONBody{
		PullRequestId:   "pr-1",
		PullRequestName: "Add func",
		AuthorId:        "u1",
	}
	var prResp api.PostPullRequestCreate201JSONResponse
	code := s.makeRequest("POST", "/pullRequest/create", prReq, &prResp)

	s.Equal(http.StatusCreated, code)
	s.Equal("OPEN", string(prResp.Pr.Status))
	s.Len(prResp.Pr.AssignedReviewers, 2)
	s.Contains(prResp.Pr.AssignedReviewers, "u2")

	mergeReq := api.PostPullRequestMergeJSONBody{PullRequestId: "pr-1"}
	var mergeResp api.PostPullRequestMerge200JSONResponse
	codeMerge := s.makeRequest("POST", "/pullRequest/merge", mergeReq, &mergeResp)

	s.Equal(http.StatusOK, codeMerge)
	s.Equal("MERGED", string(mergeResp.Pr.Status))
	s.NotNil(mergeResp.Pr.MergedAt)
}

func (s *HttpTestSuite) TestReassign_Logic() {
	s.makeRequest("POST", "/team/add", api.Team{
		TeamName: "back",
		Members: []api.TeamMember{
			{UserId: "dev", Username: "Dev", IsActive: true},
			{UserId: "rev1", Username: "Reviewer 1", IsActive: true},
			{UserId: "rev2", Username: "Reviewer 2", IsActive: true},
		},
	}, nil)
	s.makeRequest("POST", "/team/add", api.Team{
		TeamName: "back",
		Members: []api.TeamMember{
			{UserId: "rev3", Username: "Reviewer 3", IsActive: true},
		},
	}, nil)

	var createResp api.PostPullRequestCreate201JSONResponse
	s.makeRequest("POST", "/pullRequest/create", api.PostPullRequestCreateJSONBody{
		PullRequestId: "pr-1", PullRequestName: "Fix bug", AuthorId: "dev",
	}, &createResp)

	oldReviewer := createResp.Pr.AssignedReviewers[0]

	reassignReq := api.PostPullRequestReassignJSONBody{
		PullRequestId: "pr-1",
		OldUserId:     oldReviewer,
	}
	var reassignResp api.PostPullRequestReassign200JSONResponse
	code := s.makeRequest("POST", "/pullRequest/reassign", reassignReq, &reassignResp)

	s.Equal(http.StatusOK, code)
	s.NotEqual(oldReviewer, reassignResp.ReplacedBy)

	s.Contains(reassignResp.Pr.AssignedReviewers, reassignResp.ReplacedBy)
	s.NotContains(reassignResp.Pr.AssignedReviewers, oldReviewer)
}

func TestSuite(t *testing.T) {
	suite.Run(t, new(HttpTestSuite))
}
