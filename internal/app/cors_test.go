package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
)

func TestCORSPreflightAllowsConfiguredOriginsOnly(t *testing.T) {
	t.Setenv("CORS_ORIGINS", "https://trampo.click,https://www.trampo.click,https://cv.trampo.click,http://localhost:3000")
	for _, origin := range []string{"https://trampo.click", "https://www.trampo.click", "https://cv.trampo.click", "http://localhost:3000"} {
		e := New(Dependencies{})
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/jobs", nil)
		req.Header.Set(echo.HeaderOrigin, origin)
		req.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodPost)
		req.Header.Set(echo.HeaderAccessControlRequestHeaders, "authorization,content-type")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Header().Get(echo.HeaderAccessControlAllowOrigin) != origin {
			t.Errorf("origin %s not allowed: headers=%v status=%d", origin, rec.Header(), rec.Code)
		}
		if rec.Header().Get(echo.HeaderAccessControlAllowCredentials) == "true" {
			t.Errorf("credentials unexpectedly enabled for %s", origin)
		}
	}
	e := New(Dependencies{})
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/jobs", nil)
	req.Header.Set(echo.HeaderOrigin, "https://evil.example")
	req.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodPost)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Header().Get(echo.HeaderAccessControlAllowOrigin) != "" {
		t.Fatalf("unlisted origin allowed: %v", rec.Header())
	}
}
