package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"job-agent-api/internal/types"

	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrRoleNotFound  = errors.New("cargo não encontrado")
	ErrRoleNameInUse = errors.New("nome do cargo já em uso")
)

type RoleRepository interface {
	List(context.Context) ([]types.Role, error)
	Get(context.Context, pgtype.UUID) (types.Role, error)
	Exists(context.Context, pgtype.UUID) (bool, error)
	ExistsByName(context.Context, string, pgtype.UUID) (bool, error)
	Create(context.Context, types.Role) error
	Update(context.Context, types.Role) error
	Deactivate(context.Context, types.Role) error
}

type RoleService struct{ repo RoleRepository }

func NewRoleService(repo RoleRepository) *RoleService { return &RoleService{repo: repo} }

func (s *RoleService) List(ctx context.Context) ([]types.Role, error) {
	return s.repo.List(ctx)
}

func (s *RoleService) Get(ctx context.Context, id pgtype.UUID) (types.Role, error) {
	return s.repo.Get(ctx, id)
}

func (s *RoleService) Create(ctx context.Context, name, actor string) error {
	if err := s.checkName(ctx, name, pgtype.UUID{}); err != nil {
		return err
	}
	now := time.Now()
	return s.repo.Create(ctx, types.Role{
		Name: name, Active: true, CreatedBy: actor, LastModifiedBy: actor,
		CreatedAt: now, LastModifiedAt: now,
	})
}

func (s *RoleService) Update(ctx context.Context, id pgtype.UUID, name string, active bool, actor string) error {
	if err := s.checkExists(ctx, id); err != nil {
		return err
	}
	if err := s.checkName(ctx, name, id); err != nil {
		return err
	}
	return s.repo.Update(ctx, types.Role{
		ID: id, Name: name, Active: active, LastModifiedBy: actor, LastModifiedAt: time.Now(),
	})
}

func (s *RoleService) Deactivate(ctx context.Context, id pgtype.UUID, actor string) error {
	if err := s.checkExists(ctx, id); err != nil {
		return err
	}
	return s.repo.Deactivate(ctx, types.Role{ID: id, LastModifiedBy: actor, LastModifiedAt: time.Now()})
}

func (s *RoleService) checkExists(ctx context.Context, id pgtype.UUID) error {
	exists, err := s.repo.Exists(ctx, id)
	if err != nil {
		return fmt.Errorf("verificar cargo: %w", err)
	}
	if !exists {
		return ErrRoleNotFound
	}
	return nil
}

func (s *RoleService) checkName(ctx context.Context, name string, excludeID pgtype.UUID) error {
	exists, err := s.repo.ExistsByName(ctx, name, excludeID)
	if err != nil {
		return fmt.Errorf("verificar nome de cargo: %w", err)
	}
	if exists {
		return ErrRoleNameInUse
	}
	return nil
}
