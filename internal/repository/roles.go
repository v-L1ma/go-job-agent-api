package repository

import (
	"context"

	sqlc "job-agent-api/internal/database/queries"
	"job-agent-api/internal/service"
	"job-agent-api/internal/types"

	"github.com/jackc/pgx/v5/pgtype"
)

type RoleRepository struct{ queries *sqlc.Queries }

var _ service.RoleRepository = (*RoleRepository)(nil)

func NewRoleRepository(queries *sqlc.Queries) *RoleRepository {
	return &RoleRepository{queries: queries}
}

func (r *RoleRepository) List(ctx context.Context) ([]types.Role, error) {
	rows, err := r.queries.GetRoles(ctx)
	if err != nil {
		return nil, err
	}
	roles := make([]types.Role, len(rows))
	for i, row := range rows {
		roles[i] = mapRole(row)
	}
	return roles, nil
}

func (r *RoleRepository) Get(ctx context.Context, id pgtype.UUID) (types.Role, error) {
	row, err := r.queries.GetRoleById(ctx, id)
	if err != nil {
		return types.Role{}, err
	}
	return mapRole(row), nil
}

func (r *RoleRepository) Exists(ctx context.Context, id pgtype.UUID) (bool, error) {
	return r.queries.ExistsRoleById(ctx, id)
}

func (r *RoleRepository) ExistsByName(ctx context.Context, name string, excludeID pgtype.UUID) (bool, error) {
	return r.queries.ExistsRoleByName(ctx, sqlc.ExistsRoleByNameParams{Name: name, ID: excludeID})
}

func (r *RoleRepository) Create(ctx context.Context, role types.Role) error {
	return r.queries.CreateRole(ctx, sqlc.CreateRoleParams{
		Name: role.Name, Active: role.Active, CreatedBy: role.CreatedBy, LastModifiedBy: role.LastModifiedBy,
		CreatedAt:      pgtype.Timestamptz{Time: role.CreatedAt, Valid: true},
		LastModifiedAt: pgtype.Timestamptz{Time: role.LastModifiedAt, Valid: true},
	})
}

func (r *RoleRepository) Update(ctx context.Context, role types.Role) error {
	return r.queries.UpdateRole(ctx, sqlc.UpdateRoleParams{
		Id: role.ID, Name: role.Name, Active: role.Active, LastModifiedBy: role.LastModifiedBy,
		LastModifiedAt: pgtype.Timestamptz{Time: role.LastModifiedAt, Valid: true},
	})
}

func (r *RoleRepository) Deactivate(ctx context.Context, role types.Role) error {
	return r.queries.DeactivateRole(ctx, sqlc.DeactivateRoleParams{
		Id: role.ID, LastModifiedBy: role.LastModifiedBy,
		LastModifiedAt: pgtype.Timestamptz{Time: role.LastModifiedAt, Valid: true},
	})
}

func mapRole(row sqlc.Role) types.Role {
	return types.Role{
		ID: row.Id, Name: row.Name, Active: row.Active,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt.Time,
		LastModifiedBy: row.LastModifiedBy, LastModifiedAt: row.LastModifiedAt.Time,
	}
}
