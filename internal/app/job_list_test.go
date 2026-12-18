package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"job-agent-api/internal/dto"
	"job-agent-api/internal/service"

	"github.com/jackc/pgx/v5/pgtype"
)

type jobListRepositoryStub struct {
	query service.JobListQuery
	seen  any
	err   error
}

func (r *jobListRepositoryStub) SimilarityThreshold(context.Context, pgtype.UUID) (float64, error) {
	return 0.7, nil
}

func (r *jobListRepositoryStub) List(ctx context.Context, q service.JobListQuery) ([]dto.Job, error) {
	r.seen, r.query = ctx.Value(contextMarker{}), q
	return []dto.Job{}, r.err
}

func TestJobListRouteUsesInjectedService(t *testing.T) {
	t.Setenv("JWT_SECRET", "local-test-only")
	const userID = "550e8400-e29b-41d4-a716-446655440000"
	token, err := service.GenerateTokenFromClaims(&service.Claims{Role: "USER", UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	repo := &jobListRepositoryStub{}
	e := New(Dependencies{JobList: service.NewJobListService(repo)})
	request := func(query, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/jobs"+query, nil)
		req = req.WithContext(context.WithValue(req.Context(), contextMarker{}, "job-list"))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp := httptest.NewRecorder()
		e.ServeHTTP(resp, req)
		return resp
	}
	t.Run("requires JWT", func(t *testing.T) {
		if resp := request("", ""); resp.Code != http.StatusUnauthorized || repo.seen != nil {
			t.Fatalf("status=%d body=%s context=%v", resp.Code, resp.Body, repo.seen)
		}
	})
	t.Run("rejects invalid filters before persistence", func(t *testing.T) {
		for query, message := range map[string]string{"?limit=bad": "invalid limit", "?cursor=bad": "invalid cursor"} {
			resp := request(query, token)
			var payload map[string]string
			if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil || resp.Code != http.StatusBadRequest || payload["error"] != message || repo.seen != nil {
				t.Fatalf("query=%s status=%d body=%s context=%v", query, resp.Code, resp.Body, repo.seen)
			}
		}
	})
	t.Run("preserves query filters and empty response shape", func(t *testing.T) {
		resp := request("?limit=3&platform=gupy&stack=Go&company=Example", token)
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil || resp.Code != http.StatusOK || string(payload["jobs"]) != "[]" || len(payload) != 1 {
			t.Fatalf("status=%d body=%s", resp.Code, resp.Body)
		}
		q := repo.query
		if q.UserID.String() != userID || q.Limit != 3 || q.Platform != "gupy" || q.Stack != "Go" || q.Company != "Example" || repo.seen != "job-list" {
			t.Fatalf("query=%+v context=%v", q, repo.seen)
		}
	})
	t.Run("does not expose persistence errors", func(t *testing.T) {
		repo.err = errors.New("private persistence error")
		resp := request("", token)
		if resp.Code != http.StatusInternalServerError || strings.Contains(resp.Body.String(), repo.err.Error()) {
			t.Fatalf("status=%d body=%s", resp.Code, resp.Body)
		}
	})
}
