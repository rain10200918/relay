package control

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"relay/internal/fault"
)

func controlAudit(ctx context.Context, tx pgx.Tx, action, entity, id string, changes map[string]any) error {
	_, err := tx.Exec(ctx, `insert into audit_log(actor,action,entity,entity_id,changes,trace_id)
 values ('local-ops',$1,$2,$3,$4,gen_random_uuid()::text)`, action, entity, id, changes)
	return err
}

func (r *Repository) SetEnabled(ctx context.Context, enabled bool) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var id string
		var old, blocked bool
		// Reserve takes the funding lock before checking the channel. Do not
		// acquire these in the opposite order while operators drain a station.
		if _, err := tx.Exec(ctx, `select f.id from provider_scopes s
		 join funding_pools f on f.id=s.shared_pool where s.id=$1 for no key update of f`, r.scope); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `select ch.id::text,ch.enabled,
    f.paused or f.spent_mu::numeric+f.held_mu+f.safety_mu>=least(f.approved_mu,f.external_limit_mu)
    or (f.external_until is not null and f.external_until<=now())
    from provider_scopes s join provider_credentials cr on cr.scope_id=s.id
    join accounts k on k.id=cr.account_id join channels ch on ch.id=k.channel_id
    join funding_pools f on f.id=s.shared_pool
    where s.id=$1 and ch.code='STC-01' and k.alias='K-01' for no key update of ch`, r.scope).Scan(&id, &old, &blocked)
		if err != nil {
			return err
		}
		if enabled && blocked {
			return fault.New(409, "funding_blocked", "采购资金池已暂停或额度不足，请先核查采购预算")
		}
		if old == enabled {
			return nil
		}
		if _, err = tx.Exec(ctx, "update channels set enabled=$1 where id=$2", enabled, id); err != nil {
			return err
		}
		return controlAudit(ctx, tx, "channel.toggle", "channel", id, map[string]any{"before": old, "enabled": enabled})
	})

}

// Compare the complete snapshot with the approved catalog. A model change
// quarantines just that binding. Restoring an old price cannot re-enable it.
func (r *Repository) SaveCatalog(ctx context.Context, entries []json.RawMessage) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "select pg_advisory_xact_lock(2881732)"); e != nil {
			return e
		}
		// Match the lock order of the dispatch checks before updating gates.
		if _, e := tx.Exec(ctx, `select h.version_id from route_health h join provider_bindings b on b.version_id=h.version_id
		 where b.scope_id=$1 order by h.version_id for no key update of h`, r.scope); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, `insert into app_catalog select x->>'model',x,clock_timestamp() from jsonb_array_elements($1::jsonb) x on conflict (upstream_model) do update set entry=excluded.entry,checked_at=excluded.checked_at`, entries); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, `with current_data as (select x->>'model' as code,x from jsonb_array_elements($1::jsonb) x)
 update provider_model_gate g set state=case when c.entry=n.x then g.state else 'review' end,
 checked_at=clock_timestamp(),valid_until=clock_timestamp()+interval '30 minutes'
 from provider_catalog c left join current_data n on n.code=c.upstream_model where g.scope_id=$2 and g.catalog_id=c.id`, entries, r.scope); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, `update route_health h set observed_at=clock_timestamp(),price_checked_at=clock_timestamp() from provider_bindings b join provider_model_gate g on g.catalog_id=b.catalog_id where b.version_id=h.version_id and g.scope_id=$1 and g.state='enabled'`, r.scope)
		return e
	})
}
