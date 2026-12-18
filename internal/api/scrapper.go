package api

import (
	"job-agent-api/internal/database"
	"job-agent-api/internal/dto"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v5"
)

func GetScrapperLogs(c *echo.Context, db *database.Database) error {
	// Implementation for getting scrapper logs
	param := new(dto.SearchQueryIDParam)
	if err := c.Bind(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	id := param.SearchQueryID
	var searchQueryId pgtype.UUID
	if err := searchQueryId.Scan(id); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	logs, err := db.Query.GetSearchQueryScrapperLogs(c.Request().Context(), searchQueryId)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{"message": "Scrapper logs listados com sucesso", "logs": logs})
}

func GetScrapperExecutionJobs(c *echo.Context, db *database.Database) error {
	param := new(dto.ExecutionIDParam)
	if err := c.Bind(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(param); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	id := param.ExecutionID
	var executionId pgtype.UUID
	if err := executionId.Scan(id); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	jobs, err := db.Query.GetExecutionJobs(c.Request().Context(), executionId)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{"message": "Scrapper jobs listados com sucesso", "jobs": jobs})
}
