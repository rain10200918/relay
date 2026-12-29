package admin

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"relay/internal/infrastructure/postgres"
	"relay/internal/pokoodata"
)

// The public status feed has no authority over routing or billing.
func pokooStatus(ctx context.Context, db *pgxpool.Pool, root string) ([]byte, error) {
	rows, err := db.Query(ctx, `select ready.upstream_model,m.code
   from (`+postgres.OnlineRoutes+`) ready join models m on m.id=ready.model_id
   where m.enabled and m.listed and ready.adapter='pokoo' and ready.channel_code='POK-02'`)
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
