package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/config"
)

const liveLabKey = ` from tenants t join api_keys k on k.tenant_id=t.id
where t.enabled and k.key_digest=decode($1,'hex') and k.revoked_at is null
and (k.expires_at is null or k.expires_at>clock_timestamp()) and 'generate'=any(k.scopes)`

// Load each tenant's immutable handler binding once. Lab requests must still
// pass LiveLabKey, so revocation or key reassignment cannot expose old data.
func LabTenants(ctx context.Context, pool *pgxpool.Pool, lab *config.Lab) ([]Identity, error) {
	ids := make([]Identity, len(lab.Tenants))
	seen := map[string]bool{}
	for i, c := range lab.Tenants {
		id := &ids[i]
		if err := pool.QueryRow(ctx, "select t.id::text,k.id::text"+liveLabKey+" and t.name=$2", keyDigest(c.Key), c.Name).Scan(&id.Tenant, &id.APIKeyID); err != nil {
			return nil, errors.New("missing lab tenant or invalid credential")
		}
		if seen[id.Tenant] {
			return nil, errors.New("duplicate lab tenant")
		}
		seen[id.Tenant] = true
	}
	if len(ids) == 0 {
		return nil, errors.New("no lab tenants")
	}
	return ids, nil
}

func LiveLabKey(pool *pgxpool.Pool, id Identity, key string) func(context.Context) (bool, error) {
	digest := keyDigest(key)
	return func(ctx context.Context) (bool, error) {
		var ok bool
		err := pool.QueryRow(ctx, "select exists(select 1"+liveLabKey+" and t.id=$2 and k.id=$3)", digest, id.Tenant, id.APIKeyID).Scan(&ok)
		return ok, err
	}
}
