package app

import (
	"context"
	"net/http"
	"os"
	"strings"

	"job-agent-api/internal/database"
	"job-agent-api/internal/scraper"
	"job-agent-api/internal/service"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

type JobExtractor interface {
	ScrapeContext(context.Context, string) scraper.Result
}

type Dependencies struct {
	Database  *database.Database
	Roles     *service.RoleService
	JobList   *service.JobListService
	Extractor JobExtractor
}

func New(deps Dependencies) *echo.Echo {
	e := echo.New()
	e.Validator = &customValidator{validator.New()}
	e.Use(middleware.RequestLogger())
	e.Use(middleware.Recover())
	e.Use(middleware.CORSWithConfig(corsConfig()))
	registerRoutes(e, deps)
	return e
}

type customValidator struct{ validator *validator.Validate }

func (cv *customValidator) Validate(i any) error { return cv.validator.Struct(i) }

func corsConfig() middleware.CORSConfig {
	raw := os.Getenv("CORS_ORIGINS")
	if raw == "" {
		raw = "https://trampo.click,https://www.trampo.click,https://cv.trampo.click,http://localhost:3000,http://localhost:3001"
	}
	origins := strings.Split(raw, ",")
	for i := range origins {
		origins[i] = strings.TrimSpace(origins[i])
	}
	return middleware.CORSConfig{
		AllowOrigins: origins,
		AllowMethods: []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions},
		AllowHeaders: []string{"Content-Type", "Authorization"},
	}
}
