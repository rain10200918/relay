package admin

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"relay/internal/pokoodata"
)

// The public status feed has no authority over routing or billing.
func pokooStatus(ctx context.Context, db *pgxpool.Pool, root string) ([]byte, error) {
	rows, err := db.Query(ctx, `select b.upstream_model,m.code from provider_bindings b
   join routes r on r.current_version=b.version_id join models m on m.id=r.model_id
   join channels ch on ch.id=r.channel_id join provider_model_gate g on g.catalog_id=b.catalog_id
   join accounts a on a.id=r.account_id join provider_credentials c on c.id=b.credential_id
   join purchase_accounts pa on pa.account_id=a.id join funding_pools fp on fp.id=pa.pool_id
   join route_health h on h.version_id=b.version_id
   where m.listed and ch.adapter='pokoo' and ch.code='POK-02' and ch.enabled and a.enabled and c.enabled
     and not fp.paused and m.enabled and r.state='active' and h.breaker='closed'
     and g.state='enabled' and g.valid_until>now() and h.observed_at>now()-interval '2 minutes'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	enabled := map[string]string{}
	for rows.Next() {
		var model, code string
		if err := rows.Scan(&model, &code); err != nil {
			return nil, err
		}
		enabled[model] = code
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pokoodata.Availability(root, enabled)
}

func pokooHandler(pool *pgxpool.Pool, root string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := pokooStatus(r.Context(), pool, root)
		if err != nil {
			http.Error(w, "availability unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}
}
