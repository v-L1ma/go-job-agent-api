package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"job-agent-api/internal/database"
	"github.com/labstack/echo/v5"
)

func TestUpdatePlanLimitsRejectsMalformedJSONBeforeDatabaseAccess(t *testing.T) {
	e := echo.New()
	e.PUT("/api/v1/admin/plans/:planId/limits", func(c *echo.Context) error {
		return UpdatePlanLimits(c, (*database.Database)(nil))
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/plans/00000000-0000-0000-0000-000000000001/limits", strings.NewReader("{"))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestStripeWebhookRejectsInvalidSignatureWithoutDatabaseAccess(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhook/stripe", strings.NewReader(`{"type":"checkout.session.completed"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("Stripe-Signature", "invalid")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	if err := StripeWebhook(c, (*database.Database)(nil)); err != nil {
		t.Fatalf("StripeWebhook() error = %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid stripe signature") {
		t.Fatalf("unexpected response: %s", rec.Body.String())
	}
}
