package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"job-agent-api/internal/service"
	"job-agent-api/internal/types"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v5"
)

type roleRepositoryStub struct {
	service.RoleRepository
	nameInUse bool
	created   types.Role
	seen      any
}

type contextMarker struct{}

func (r *roleRepositoryStub) List(ctx context.Context) ([]types.Role, error) {
	r.seen = ctx.Value(contextMarker{})
	return nil, nil
}

func (r *roleRepositoryStub) ExistsByName(_ context.Context, _ string, excluded pgtype.UUID) (bool, error) {
	if excluded.Valid {
		panic("create must not exclude a role")
	}
	return r.nameInUse, nil
}

func (r *roleRepositoryStub) Create(_ context.Context, role types.Role) error {
	r.created = role
	return nil
}

func TestRolesRoutesUseInjectedService(t *testing.T) {
	t.Setenv("JWT_SECRET", "local-test-only")
	const userID = "550e8400-e29b-41d4-a716-446655440000"
	token, err := service.GenerateTokenFromClaims(&service.Claims{Role: "ADMIN", UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	repo := &roleRepositoryStub{}
	e := New(Dependencies{Roles: service.NewRoleService(repo)})
	request := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/admin/roles", strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), contextMarker{}, "request"))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
		resp := httptest.NewRecorder()
		e.ServeHTTP(resp, req)
		return resp
	}
	t.Run("empty list keeps the legacy envelope and context", func(t *testing.T) {
		resp := request(http.MethodGet, "")
		var payload map[string]json.RawMessage
		err := json.Unmarshal(resp.Body.Bytes(), &payload)
		_, hasData := payload["data"]
		if resp.Code != http.StatusOK || err != nil || hasData || string(payload["message"]) != `"Cargos listados com sucesso!"` || repo.seen != "request" {
			t.Fatalf("status=%d body=%s err=%v context=%v", resp.Code, resp.Body, err, repo.seen)
		}
	})
	t.Run("create records actor and active state", func(t *testing.T) {
		resp := request(http.MethodPost, `{"name":"Recruiter"}`)
		if resp.Code != http.StatusCreated || repo.created.Name != "Recruiter" || !repo.created.Active || repo.created.CreatedBy != userID || repo.created.LastModifiedBy != userID {
			t.Fatalf("status=%d body=%s role=%+v", resp.Code, resp.Body, repo.created)
		}
	})
	t.Run("duplicate returns conflict without persisting", func(t *testing.T) {
		repo.nameInUse, repo.created = true, types.Role{}
		resp := request(http.MethodPost, `{"name":"Recruiter"}`)
		if resp.Code != http.StatusConflict || repo.created.Name != "" {
			t.Fatalf("status=%d body=%s role=%+v", resp.Code, resp.Body, repo.created)
		}
	})
}
