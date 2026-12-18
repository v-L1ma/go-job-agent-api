package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"job-agent-api/internal/common"
	"job-agent-api/internal/dto"

	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrInvalidJobLimit  = errors.New("invalid limit")
	ErrInvalidJobCursor = errors.New("invalid cursor")
)

type JobCursor struct {
	Score     float64
	CreatedAt time.Time
	ID        pgtype.UUID
}

type JobListQuery struct {
	UserID                   pgtype.UUID
	Limit                    int32
	Cursor                   *JobCursor
	Platform, Stack, Company string
	MinSimilarity            float64
}

type JobListRepository interface {
	SimilarityThreshold(context.Context, pgtype.UUID) (float64, error)
	List(context.Context, JobListQuery) ([]dto.Job, error)
}

type JobListService struct{ repo JobListRepository }

func NewJobListService(repo JobListRepository) *JobListService { return &JobListService{repo: repo} }

type jobCursorWire struct {
	Score     float64 `json:"s"`
	CreatedAt string  `json:"c"`
	ID        string  `json:"i"`
}

func decodeJobCursor(cursor string) (*JobCursor, error) {
	if cursor == "" {
		return nil, nil
	}
	data, err := base64.StdEncoding.DecodeString(cursor)
	if err != nil {
		return nil, ErrInvalidJobCursor
	}
	var wire jobCursorWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, ErrInvalidJobCursor
	}
	createdAt, err := time.Parse(time.RFC3339, wire.CreatedAt)
	if err != nil {
		return nil, ErrInvalidJobCursor
	}
	var id pgtype.UUID
	if err := id.Scan(wire.ID); err != nil {
		return nil, ErrInvalidJobCursor
	}
	return &JobCursor{Score: wire.Score, CreatedAt: createdAt, ID: id}, nil
}

func (s *JobListService) List(ctx context.Context, userID pgtype.UUID, req dto.ListJobsRequest) (dto.ListJobsResponse, error) {
	if req.Limit == "" {
		req.Limit = "10"
	}
	limit, err := common.ParseInt32(req.Limit)
	if err != nil {
		return dto.ListJobsResponse{}, ErrInvalidJobLimit
	}
	cursor, err := decodeJobCursor(req.Cursor)
	if err != nil {
		return dto.ListJobsResponse{}, err
	}
	threshold, err := s.repo.SimilarityThreshold(ctx, userID)
	if err != nil {
		threshold = 0.7
	}
	jobs, err := s.repo.List(ctx, JobListQuery{
		UserID: userID, Limit: limit, Cursor: cursor,
		Platform: req.Platform, Stack: req.Stack, Company: req.Company, MinSimilarity: threshold,
	})
	if err != nil {
		return dto.ListJobsResponse{}, fmt.Errorf("listar vagas: %w", err)
	}
	result := dto.ListJobsResponse{Jobs: jobs}
	if len(jobs) > 0 {
		last := jobs[len(jobs)-1]
		data, err := json.Marshal(jobCursorWire{Score: last.Score, CreatedAt: last.CreatedAt, ID: last.Id})
		if err != nil {
			return dto.ListJobsResponse{}, fmt.Errorf("codificar cursor: %w", err)
		}
		result.NextCursor = base64.StdEncoding.EncodeToString(data)
	}
	return result, nil
}
