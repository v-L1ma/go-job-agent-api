package api

import (
	"errors"
	"net/http"
	"time"

	"job-agent-api/internal/common"
	"job-agent-api/internal/dto"
	"job-agent-api/internal/service"
	"job-agent-api/internal/types"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v5"
)

type RoleHandler struct{ roles *service.RoleService }

func NewRoleHandler(roles *service.RoleService) *RoleHandler { return &RoleHandler{roles: roles} }

func roleActor(c *echo.Context) (string, error) {
	claims := c.Get("user").(*service.Claims)
	var id pgtype.UUID
	if err := id.Scan(claims.UserID); err != nil {
		return "", err
	}
	return id.String(), nil
}

func parseRoleID(c *echo.Context) (pgtype.UUID, error) {
	param := new(dto.RoleIDParam)
	if err := c.Bind(param); err != nil {
		return pgtype.UUID{}, err
	}
	if err := c.Validate(param); err != nil {
		return pgtype.UUID{}, err
	}
	var id pgtype.UUID
	err := id.Scan(param.RoleID)
	return id, err
}

func mapRoleResponse(role types.Role) dto.RoleResponse {
	return dto.RoleResponse{
		Id: role.ID.String(), Name: role.Name, Active: role.Active,
		CreatedBy: role.CreatedBy, CreatedAt: role.CreatedAt.Format(time.RFC3339),
		LastModifiedBy: role.LastModifiedBy, LastModifiedAt: role.LastModifiedAt.Format(time.RFC3339),
	}
}

func (h *RoleHandler) List(c *echo.Context) error {
	roles, err := h.roles.List(c.Request().Context())
	if err != nil {
		return roleError(c, err, "")
	}
	result := make([]dto.RoleResponse, len(roles))
	for i, role := range roles {
		result[i] = mapRoleResponse(role)
	}
	return c.JSON(http.StatusOK, dto.ResponseBase[[]dto.RoleResponse]{Message: "Cargos listados com sucesso!", Data: result})
}

func (h *RoleHandler) Get(c *echo.Context) error {
	id, err := parseRoleID(c)
	if err != nil {
		return JSONError(c, http.StatusBadRequest, "ID de cargo inválido")
	}
	role, err := h.roles.Get(c.Request().Context(), id)
	if err != nil {
		return JSONError(c, http.StatusNotFound, "Cargo não encontrado")
	}
	return c.JSON(http.StatusOK, dto.ResponseBase[dto.RoleResponse]{Message: "Cargo encontrado com sucesso!", Data: mapRoleResponse(role)})
}

func (h *RoleHandler) Create(c *echo.Context) error {
	actor, err := roleActor(c)
	if err != nil {
		return roleError(c, err, "")
	}
	var req dto.CreateRoleRequest
	if err := c.Bind(&req); err != nil {
		return JSONError(c, http.StatusBadRequest, "Invalid request body")
	}
	if err := c.Validate(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]any{"errors": common.ValidationErrors(err)})
	}
	if err := h.roles.Create(c.Request().Context(), req.Name, actor); err != nil {
		return roleError(c, err, "Cargo já existe")
	}
	return c.JSON(http.StatusCreated, map[string]string{"message": "Cargo criado com sucesso!"})
}

func (h *RoleHandler) Update(c *echo.Context) error {
	actor, err := roleActor(c)
	if err != nil {
		return roleError(c, err, "")
	}
	var req dto.UpdateRoleRequest
	if err := c.Bind(&req); err != nil {
		return JSONError(c, http.StatusBadRequest, "Invalid request body")
	}
	if err := c.Validate(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]any{"errors": common.ValidationErrors(err)})
	}
	id, err := parseRoleID(c)
	if err != nil {
		return JSONError(c, http.StatusBadRequest, "ID de cargo inválido")
	}
	if err := h.roles.Update(c.Request().Context(), id, req.Name, req.Active, actor); err != nil {
		return roleError(c, err, "Já existe um cargo com este nome")
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "Cargo atualizado com sucesso!"})
}

func (h *RoleHandler) Deactivate(c *echo.Context) error {
	actor, err := roleActor(c)
	if err != nil {
		return roleError(c, err, "")
	}
	id, err := parseRoleID(c)
	if err != nil {
		return JSONError(c, http.StatusBadRequest, "ID de cargo inválido")
	}
	if err := h.roles.Deactivate(c.Request().Context(), id, actor); err != nil {
		return roleError(c, err, "")
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "Cargo desativado com sucesso!"})
}

func roleError(c *echo.Context, err error, conflictMessage string) error {
	switch {
	case errors.Is(err, service.ErrRoleNotFound):
		return JSONError(c, http.StatusNotFound, "Cargo não encontrado")
	case conflictMessage != "" && errors.Is(err, service.ErrRoleNameInUse):
		return JSONError(c, http.StatusConflict, conflictMessage)
	default:
		c.Logger().Error("falha na operação de cargo", "error", err)
		return JSONError(c, http.StatusInternalServerError, "Não foi possível concluir a operação de cargo.")
	}
}
