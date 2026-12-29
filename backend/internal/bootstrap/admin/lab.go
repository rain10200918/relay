package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/bootstrap/channel"
	"relay/internal/config"
	"relay/internal/lifecycle"
	"relay/internal/provider"
)

// Keep per-station catalog refreshes independent. The single-site app_catalog
// table is keyed by model alone and must not be used to merge station prices.
func refreshLab(ctx context.Context, pool *pgxpool.Pool, c provider.Client, scope string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows, err := c.Catalog(ctx)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// dispatch_check locks health before the model gate. Match that order.
		if _, err := tx.Exec(ctx, `select h.version_id from route_health h join provider_bindings b on b.version_id=h.version_id
		   where b.scope_id=$1 order by h.version_id for no key update of h`, scope); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `with incoming as (select x->>'model' as model,x from jsonb_array_elements($2::jsonb) x)
   update provider_model_gate g set state=case when c.entry=i.x then g.state else 'review' end,
    checked_at=clock_timestamp(),valid_until=clock_timestamp()+interval '30 minutes'
    from provider_catalog c left join incoming i on c.upstream_model=i.model
    where g.catalog_id=c.id and g.scope_id=$1 and c.scope_id=$1`, scope, rows); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `update route_health h set observed_at=clock_timestamp(),price_checked_at=clock_timestamp()
    from provider_bindings b join provider_model_gate g on g.catalog_id=b.catalog_id
    where h.version_id=b.version_id and b.scope_id=$1 and g.scope_id=$1 and g.state='enabled'`, scope)
		return err
	})
}

func runLab(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, lab *config.Lab) error {
	var loops []lifecycle.Background
	for _, site := range lab.Stations {
		client, err := channel.Station(site)
		if err != nil {
			return err
		}
		var scope string
		if err = pool.QueryRow(ctx, `select distinct cr.scope_id::text from channels ch join accounts a on a.channel_id=ch.id
    join provider_credentials cr on cr.account_id=a.id where ch.code=$1 and ch.adapter=$2`, site.Code, site.Adapter()).Scan(&scope); err != nil {
			return err
		}
		syncSite := func(ctx context.Context) error { return refreshLab(ctx, pool, client, scope) }
		if err = syncSite(ctx); err != nil {
			return errors.New("station catalog failed at startup: " + site.Code)
		}
		loops = append(loops, lifecycle.Loop("catalog "+site.Code, 30*time.Second, nil, syncSite))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", lifecycle.Health("admin", ""))
	mux.HandleFunc("GET /control/pokoo/availability", func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+cfg.AdminKey)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		pokooHandler(pool, cfg.Root)(w, r)
	})
	mux.HandleFunc("GET /control/lab", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+cfg.AdminKey)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		var body json.RawMessage
		err := pool.QueryRow(r.Context(), `select jsonb_agg(jsonb_build_object('code',ch.code,'occupied',q.occupied,
   'limit',q.max_active,'spent_mu',f.spent_mu,'held_mu',f.held_mu,'enabled',ch.enabled,
   'alias',a.alias,'wallet',c.wallet_mode,'pool',f.code,'account_limit',aq.max_active,'account_active',aq.occupied,
   'due',pp.due_count,'blocked_until',pp.blocked_until,
   'routes',(select count(*) from provider_model_gate g where g.scope_id=s.id and g.state='enabled' and g.valid_until>now())) order by ch.code,a.alias)
   from channels ch join accounts a on a.channel_id=ch.id join provider_credentials c on c.account_id=a.id
   join provider_scopes s on s.id=c.scope_id join quota_buckets q on q.id=c.key_bucket
   join quota_buckets aq on aq.id=s.scope_bucket join poll_pressure pp on pp.credential_id=c.id
   join purchase_accounts pa on pa.account_id=a.id join funding_pools f on f.id=pa.pool_id`).Scan(&body)
		if err != nil {
			http.Error(w, "overview unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	})
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.Admin), mux, loops...)
}
