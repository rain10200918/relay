// Package access wires database-backed session and API-key authentication.
package access

import (
	"github.com/jackc/pgx/v5/pgxpool"
	repo "relay/internal/repository/access"
	"relay/internal/service/access"
)

func New(pool *pgxpool.Pool) *access.Service { return access.New(repo.Store{DB: pool}) }
