package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"job-agent-api/internal/service"

	"github.com/labstack/echo/v5"
)

func TestNewRegistersHTTPAuthBoundaries(t *testing.T) {
	t.Setenv("JWT_SECRET", "local-test-only")
	token, err := service.GenerateTokenFromClaims(&service.Claims{Role: "USER"})
	if err != nil {
		t.Fatal(err)
	}
	e := New(Dependencies{})
	for _, tt := range []struct {
		name, method, path, token string
		status                    int
	}{
		{"public login validates input without JWT", http.MethodPost, "/api/v1/login", "", http.StatusBadRequest},
		{"public Google login validates input without JWT", http.MethodPost, "/api/v1/login/google", "", http.StatusBadRequest},
		{"public Stripe webhook rejects an unsigned request", http.MethodPost, "/api/v1/webhook/stripe", "", http.StatusBadRequest},
		{"search query requires JWT", http.MethodGet, "/api/v1/search-query", "", http.StatusUnauthorized},
		{"admin routes require JWT", http.MethodGet, "/api/v1/admin/roles", "", http.StatusUnauthorized},
		{"user JWT cannot access admin routes", http.MethodGet, "/api/v1/admin/roles", token, http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(`{`))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			if tt.token != "" {
				req.Header.Set(echo.HeaderAuthorization, "Bearer "+tt.token)
			}
			resp := httptest.NewRecorder()
			e.ServeHTTP(resp, req)
			if resp.Code != tt.status {
				t.Fatalf("status = %d, want %d; response = %s", resp.Code, tt.status, resp.Body.String())
			}
		})
	}
}
