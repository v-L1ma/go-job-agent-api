package repository

import (
	"context"
	"time"

	sqlc "job-agent-api/internal/database/queries"
	"job-agent-api/internal/dto"
	"job-agent-api/internal/service"

	"github.com/jackc/pgx/v5/pgtype"
)

type JobListRepository struct{ queries *sqlc.Queries }

var _ service.JobListRepository = (*JobListRepository)(nil)

func NewJobListRepository(queries *sqlc.Queries) *JobListRepository {
	return &JobListRepository{queries: queries}
}

func (r *JobListRepository) SimilarityThreshold(ctx context.Context, userID pgtype.UUID) (float64, error) {
	row, err := r.queries.GetUserPreferences(ctx, userID)
	return row.SimilarityPercent, err
}

func (r *JobListRepository) List(ctx context.Context, q service.JobListQuery) ([]dto.Job, error) {
	params := sqlc.GetJobsParams{
		UserId: q.UserID, Limit: q.Limit,
		Platform: pgtype.Text{String: q.Platform, Valid: q.Platform != ""},
		Stack: pgtype.Text{String: q.Stack, Valid: q.Stack != ""},
		Company: pgtype.Text{String: q.Company, Valid: q.Company != ""},
		MinSimilarity: pgtype.Float8{Float64: q.MinSimilarity, Valid: true},
	}
	if c := q.Cursor; c != nil {
		params.CursorSimilarity = pgtype.Float8{Float64: c.Score, Valid: true}
		params.CursorCreatedAt = pgtype.Timestamptz{Time: c.CreatedAt, Valid: true}
		params.CursorID = c.ID
	}
	rows, err := r.queries.GetJobs(ctx, params)
	if err != nil {
		return nil, err
	}
	jobs := make([]dto.Job, len(rows))
	for i, row := range rows {
		jobs[i] = dto.Job{
			Id: row.Id.String(), PlataformJobId: row.PlataformJobId,
			Title: row.Title, Description: row.Description, Url: row.Url, IsApplied: row.IsApplied,
			Status: row.Status, Active: row.Active, CreatedBy: row.CreatedBy,
			CreatedAt: row.CreatedAt.Time.Format(time.RFC3339), LastModifiedBy: row.LastModifiedBy,
			LastModifiedAt: row.LastModifiedAt.Time.Format(time.RFC3339), Platform: row.Platform,
			Company: row.Company, Score: float64(row.Similarity),
		}
	}
	return jobs, nil
}
