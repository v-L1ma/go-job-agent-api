package api

import (
	"job-agent-api/internal/database"
	"job-agent-api/internal/dto"
	sqlc "job-agent-api/internal/database/queries"
	"job-agent-api/internal/service"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v5"
)

func GetSearchQueries(c *echo.Context, db *database.Database) error {
	logs, err := db.Query.GetSearchQueries(c.Request().Context())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{"message": "Search queries listados com sucesso", "logs": logs})
}

func GetUserSearchQuery(c *echo.Context, db *database.Database) error {
	claims := c.Get("user").(*service.Claims)
	var userID pgtype.UUID
	if err := userID.Scan(claims.UserID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	sq, err := db.Query.GetSearchQueryByUserId(c.Request().Context(), userID)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "Search query não encontrada."})
	}

	return c.JSON(http.StatusOK, dto.ResponseBase[sqlc.GetSearchQueryByUserIdRow]{
		Message: "Search query encontrada com sucesso!",
		Data:    sq,
	})
}
