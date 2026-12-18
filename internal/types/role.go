package types

import (
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Role is an administrative role and its audit data, independent of sqlc rows.
type Role struct {
	ID             pgtype.UUID
	Name           string
	Active         bool
	CreatedBy      string
	CreatedAt      time.Time
	LastModifiedBy string
	LastModifiedAt time.Time
}
