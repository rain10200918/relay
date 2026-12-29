// Package adminsql renders a single PostgreSQL statement for manual execution.
// It is offline and has no access to the running service or database.
package adminsql

import (
	"context"
	"fmt"
	"strings"

	"relay/internal/service/access"
)

// Escape both backslashes and quotes for PostgreSQL escape string literals.
func literal(value string) string {
	return "E'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(value) + "'"
}

func Prepare(ctx context.Context, name, email, password string) (statement, recovery string, err error) {
	c, code, err := access.NewCredential(ctx, name, email, password)
	if err != nil {
		return "", "", err
	}
	// Never upsert: a duplicate email must not silently change an existing login.
	return fmt.Sprintf(`WITH added AS (
  INSERT INTO relay.portal_users (role, tenant_id, name, email, salt, password_hash, recovery_hash)
  VALUES ('admin', NULL, %s, %s,
          decode('%x','hex'), decode('%x','hex'), decode('%x','hex'))
  RETURNING id
)
INSERT INTO relay.audit_log (actor, action, entity, entity_id, changes, trace_id)
SELECT current_user, 'admin.create', 'user', id, '{"role":"admin"}'::jsonb, gen_random_uuid()::text FROM added;`,
		literal(c.Name), literal(c.Email), c.Salt, c.Hash, c.Recovery), code, nil
}
