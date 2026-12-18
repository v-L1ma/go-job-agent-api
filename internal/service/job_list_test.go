package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"job-agent-api/internal/dto"

	"github.com/jackc/pgx/v5/pgtype"
)

type jobListRepoStub struct {
	query JobListQuery
	calls int
}

func (r *jobListRepoStub) SimilarityThreshold(context.Context, pgtype.UUID) (float64, error) {
	return 0, errors.New("preferences unavailable")
}

func (r *jobListRepoStub) List(_ context.Context, q JobListQuery) ([]dto.Job, error) {
	r.query = q
	r.calls++
	return []dto.Job{{Id: "550e8400-e29b-41d4-a716-446655440000", CreatedAt: "2026-01-01T00:00:00Z", Score: 0.8}}, nil
}

func TestJobListPreservesFiltersAndCursor(t *testing.T) {
	repo := &jobListRepoStub{}
	svc := NewJobListService(repo)
	p := dto.ListJobsRequest{Platform: "Gupy", Stack: "Go", Company: "Acme"}
	result, err := svc.List(context.Background(), pgtype.UUID{}, p)
	if err != nil || len(result.Jobs) != 1 || result.NextCursor == "" {
		t.Fatalf("first page: result=%+v err=%v", result, err)
	}
	if q := repo.query; q.Limit != 10 || q.MinSimilarity != 0.7 || q.Platform != p.Platform || q.Stack != p.Stack || q.Company != p.Company || q.Cursor != nil {
		t.Fatalf("first query: %+v", q)
	}
	decoded, err := base64.StdEncoding.DecodeString(result.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(decoded, &payload); err != nil || payload["s"] != 0.8 || payload["c"] != result.Jobs[0].CreatedAt || payload["i"] != result.Jobs[0].Id {
		t.Fatalf("cursor payload: %v err=%v", payload, err)
	}
	p.Cursor = result.NextCursor
	if _, err := svc.List(context.Background(), pgtype.UUID{}, p); err != nil {
		t.Fatal(err)
	}
	if c := repo.query.Cursor; c == nil || c.Score != 0.8 || c.ID.String() != result.Jobs[0].Id {
		t.Fatalf("next query cursor: %+v", c)
	}
}

func TestJobListRejectsInvalidCursorBeforePersistence(t *testing.T) {
	repo := &jobListRepoStub{}
	_, err := NewJobListService(repo).List(context.Background(), pgtype.UUID{}, dto.ListJobsRequest{Cursor: "invalid"})
	if !errors.Is(err, ErrInvalidJobCursor) || repo.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, repo.calls)
	}
}
