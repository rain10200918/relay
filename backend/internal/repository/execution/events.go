package execution

import (
	"context"

	"relay/internal/domain/scheduling"
)

// NotifyReady accepts at most one hint per live attempt. True means the
// regular poll loop can be woken. The hint conveys no completion or price.
func (r *Repository) NotifyReady(ctx context.Context, src scheduling.Source, upstream string) (bool, error) {
	if src.Scope == "" || src.Credential == "" || len(upstream) == 0 || len(upstream) > 128 {
		return false, nil
	}
	var accepted bool
	err := r.db.QueryRow(ctx, "select notify_ready($1,$2,$3)", src.Scope, src.Credential, upstream).Scan(&accepted)
	return accepted, err
}
