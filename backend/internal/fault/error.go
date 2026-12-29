// Package fault keeps safe, client-facing failures apart from infrastructure errors.
package fault

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

var Conflict = errors.New("idempotency conflict")

type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string               { return e.Code }
func New(status int, code, msg string) error { return &Error{status, code, msg} }

// Omit the SQL arguments, provider URLs and credentials from logs.
func Safe(err error) string {
	var p *pgconn.PgError
	if errors.As(err, &p) {
		return "database " + p.Code + " " + p.Message
	}
	if strings.Contains(err.Error(), "?") || strings.Contains(err.Error(), "://") {
		return "external I/O failed (address redacted)"
	}
	return err.Error()
}
