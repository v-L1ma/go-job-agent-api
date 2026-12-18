package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v5"
	"job-agent-api/internal/service"
)

func newBindingTestContext(method, target, body string) (*echo.Echo, *echo.Context, *httptest.ResponseRecorder) {
	e := echo.New()
	e.Validator = authTestValidator{validator.New()}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	rec := httptest.NewRecorder()
	return e, e.NewContext(req, rec), rec
}

func TestGetJobByIDRejectsInvalidRouteParameter(t *testing.T) {
	_, c, rec := newBindingTestContext(http.MethodGet, "/jobs/not-a-uuid", "")
	c.SetPathValues(echo.PathValues{{Name: "jobId", Value: "not-a-uuid"}})
	if err := GetJobById(c, nil); err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body)
	}
}

func TestAnswerQuestionRejectsMalformedJSONBeforeDatabaseAccess(t *testing.T) {
	_, c, rec := newBindingTestContext(http.MethodPost, "/questions", "{")
	c.Set("user", &service.Claims{UserID: "11111111-1111-4111-8111-111111111111"})
	if err := AnswerQuestion(c, nil); err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body)
	}
}

func TestJobListRejectsInvalidQueryParameter(t *testing.T) {
	_, c, rec := newBindingTestContext(http.MethodGet, "/jobs?limit=not-a-number", "")
	c.Set("user", &service.Claims{UserID: "11111111-1111-4111-8111-111111111111"})
	handler := NewJobListHandler(service.NewJobListService(nil))
	if err := handler(c); err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body)
	}
}
