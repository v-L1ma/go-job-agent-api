package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v5"
	"job-agent-api/internal/dto"
)

func TestPathDTOKeepsRouteIDAgainstBodyOverride(t *testing.T) {
	e := echo.New()
	e.Validator = authTestValidator{validator.New()}
	req := httptest.NewRequest(http.MethodPost, "/jobs/11111111-1111-4111-8111-111111111111", strings.NewReader(`{"jobId":"22222222-2222-4222-8222-222222222222"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	c := e.NewContext(req, httptest.NewRecorder())
	c.SetPathValues(echo.PathValues{{Name: "jobId", Value: "11111111-1111-4111-8111-111111111111"}})
	param := new(dto.JobIDParam)
	if err := c.Bind(param); err != nil {
		t.Fatalf("Bind returned error: %v", err)
	}
	if err := c.Validate(param); err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	if param.JobID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("JobID = %q, body overrode route value", param.JobID)
	}
}

func TestPathDTORejectsInvalidRouteID(t *testing.T) {
	e := echo.New()
	e.Validator = authTestValidator{validator.New()}
	req := httptest.NewRequest(http.MethodGet, "/jobs/not-a-uuid", nil)
	c := e.NewContext(req, httptest.NewRecorder())
	c.SetPathValues(echo.PathValues{{Name: "jobId", Value: "not-a-uuid"}})
	param := new(dto.JobIDParam)
	if err := c.Bind(param); err != nil {
		t.Fatalf("Bind returned error: %v", err)
	}
	if err := c.Validate(param); err == nil {
		t.Fatal("Validate accepted malformed route ID")
	}
}
