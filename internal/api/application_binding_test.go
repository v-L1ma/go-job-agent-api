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

func TestRateApplicationRequestBindsExplicitFalse(t *testing.T) {
	e := echo.New()
	e.Validator = authTestValidator{validator.New()}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"liked":false}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	c := e.NewContext(req, httptest.NewRecorder())
	var body dto.RateApplicationRequest
	if err := c.Bind(&body); err != nil {
		t.Fatalf("Bind returned error: %v", err)
	}
	if err := c.Validate(&body); err != nil {
		t.Fatalf("Validate rejected explicit false: %v", err)
	}
	if body.Liked == nil || *body.Liked {
		t.Fatalf("Liked = %v, want pointer to false", body.Liked)
	}
}

func TestRateApplicationRequestRequiresLiked(t *testing.T) {
	e := echo.New()
	e.Validator = authTestValidator{validator.New()}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	c := e.NewContext(req, httptest.NewRecorder())
	var body dto.RateApplicationRequest
	if err := c.Bind(&body); err != nil {
		t.Fatalf("Bind returned error: %v", err)
	}
	if err := c.Validate(&body); err == nil {
		t.Fatal("Validate accepted missing liked field")
	}
}
