package api

import (
	"errors"
	"fmt"
	"job-agent-api/internal/database"
	sqlc "job-agent-api/internal/database/queries"
	"job-agent-api/internal/dto"
	"job-agent-api/internal/service"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v5"
)

func NewJobListHandler(jobs *service.JobListService) echo.HandlerFunc {
	return func(c *echo.Context) error {
		claims := c.Get("user").(*service.Claims)
		var userID pgtype.UUID
		if err := userID.Scan(claims.UserID); err != nil {
			return JSONError(c, http.StatusInternalServerError, "Não foi possível listar as vagas.")
		}
		var req dto.ListJobsRequest
		if err := c.Bind(&req); err != nil {
			return JSONError(c, http.StatusBadRequest, err.Error())
		}
		if err := c.Validate(&req); err != nil {
			return JSONError(c, http.StatusBadRequest, err.Error())
		}
		result, err := jobs.List(c.Request().Context(), userID, req)
		switch {
		case err == nil:
			return c.JSON(http.StatusOK, result)
		case errors.Is(err, service.ErrInvalidJobLimit), errors.Is(err, service.ErrInvalidJobCursor):
			return JSONError(c, http.StatusBadRequest, err.Error())
		default:
			c.Logger().Error("falha ao listar vagas", "error", err)
			return JSONError(c, http.StatusInternalServerError, "Não foi possível listar as vagas.")
		}
	}
}

func GetJobById(c *echo.Context, db *database.Database) error {
	param := new(dto.JobIDParam)
	if err := c.Bind(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	var jobID pgtype.UUID
	id := param.JobID
	if err := jobID.Scan(id); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	job, err := db.Query.GetJobById(c.Request().Context(), jobID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, job)
}

type RateJobRequest struct {
	Liked    bool   `json:"liked"`
	Feedback string `json:"feedback"`
}

func RateJob(c *echo.Context, db *database.Database) error {
	param := new(dto.JobIDParam)
	if err := c.Bind(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	id := param.JobID
	fmt.Println("Job ID:", id)
	var jobID pgtype.UUID
	if err := jobID.Scan(id); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	var req RateJobRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Invalid request body"})
	}

	claims := c.Get("user").(*service.Claims)
	var userID pgtype.UUID
	if err := userID.Scan(claims.UserID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	alreadyRated, err := db.Query.ExistsJobEvaluation(c.Request().Context(), sqlc.ExistsJobEvaluationParams{
		UserId: userID,
		JobId:  jobID,
	})
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	if alreadyRated {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Você já avaliou esta vaga."})
	}

	rating := sqlc.EvaluateJobParams{
		UserId:         userID,
		JobId:          jobID,
		Liked:          req.Liked,
		Feedback:       pgtype.Text{String: req.Feedback, Valid: true},
		Active:         true,
		CreatedBy:      userID.String(),
		CreatedAt:      pgtype.Timestamptz{Time: time.Now(), Valid: true},
		LastModifiedBy: userID.String(),
		LastModifiedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
	}

	err = db.Query.EvaluateJob(c.Request().Context(), rating)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]string{"message": "Muito obrigado pela sua avaliação!"})
}

func SyncJobsEmbeddings(c *echo.Context, db *database.Database) error {
	jobs, err := db.Query.GetJobsWithoutEmbeddings(c.Request().Context())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	for i, job := range jobs {
		// Process each job to generate embeddings
		titleEmbedding, err := service.GenerateEmbeddings(c.Request().Context(), job.Title, "gemini-embedding-2")
		if err != nil {
			fmt.Println("Erro ao gerar embedding do titulo com gemini-embedding-2: ", err)
			titleEmbedding, err = service.GenerateEmbeddings(c.Request().Context(), job.Title, "gemini-embedding-001")
			if err != nil {
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Erro ao gerar embedding do titulo: " + err.Error()})
			}
		}

		var descriptionEmbedding interface{}

		if job.Description != "" {
			descriptionEmbedding, err = service.GenerateEmbeddings(c.Request().Context(), job.Description, "gemini-embedding-2")
			if err != nil {
				fmt.Println("Erro ao gerar embedding da descrição com gemini-embedding-2: ", err)
				descriptionEmbedding, err = service.GenerateEmbeddings(c.Request().Context(), job.Description, "gemini-embedding-001")
				if err != nil {
					return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Erro ao gerar embedding da descrição: " + err.Error()})
				}
			}
		}

		err = db.Query.AddEmbeddings(c.Request().Context(), sqlc.AddEmbeddingsParams{
			Id:                   job.Id,
			TitleEmbedding:       titleEmbedding,
			DescriptionEmbedding: descriptionEmbedding,
		})
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Erro ao salvar embeddings: " + err.Error()})
		}

		fmt.Println("Embedding salvo para: ", job.Title)
		if i == 60 {
			time.Sleep(1 * 60)
			fmt.Println("Pausa de 1 minuto após processar 90 vagas para evitar sobrecarga.")
		}
	}

	return c.JSON(http.StatusOK, map[string]string{"message": "Sync completed successfully!"})
}
