// Package execution owns the transactional boundary between the durable task
// queue, one-use permits, supplier evidence and delivery outbox.
package execution

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/domain/scheduling"
)

type Repository struct {
	db        *pgxpool.Pool
	vault     cipher.AEAD
	turns     *turnRegistration
	adaptive  bool
	watchers  map[string]func() bool
	retryWake chan<- struct{}
}

// SetAdaptive must be configured before starting background workers.
func (r *Repository) SetAdaptive(enabled bool) { r.adaptive = enabled }

func New(db *pgxpool.Pool, vault cipher.AEAD) *Repository {
	return &Repository{db: db, vault: vault}
}

// Price comparison uses the complete measured input manifest and a single
// currency. reserve_dispatch revalidates the selected row and capacity.
const pricedRoutes = `
with inputs as (
    select coalesce(array_agg((v.metadata->>'duration_ms')::bigint order by i.ordinal)
                    filter(where i.media_type='video'),'{}'::bigint[]) ds,
           coalesce(jsonb_agg(jsonb_build_object('ordinal',i.ordinal,'transport','url',
               'payload_label',i.media_type||i.ordinal,'variant_id',v.id) order by i.ordinal),'[]') manifest
    from task_inputs i join media_variants v on v.blob_id=i.blob_id
       and v.recipe_digest='original' and v.state='ready'
    where i.task_id=$1
), request as materialized (
    select t.id,t.model_id,t.params,m.media,m.capabilities,(t.quote->>'hold_mu')::bigint as sale_mu,
           x.ds,x.manifest
    from tasks t join models m on m.id=t.model_id cross join inputs x
    where t.id=$1
      and not exists(select from attempts prev join funding_holds held on held.attempt_id=prev.id
                     where prev.task_id=t.id and prev.state='rejected' and
                       (held.state<>'confirmed' or held.net_mu<>0))
), route_keys as materialized (
    -- Compute the enabled share before a quota, balance or tariff filter.
    -- A duplicated scope in the worker's list never multiplies credentials.
    select c.id as credential,c.scope_id as scope,ac.id as account,ac.alias,ac.channel_id,
           ps.provider_code,ps.failover_slots,q.occupied as scope_active,q.max_active as scope_limit,
           k.occupied as active,k.max_active as key_limit,
           count(*) filter(where q.id is not null and k.id is not null) over(partition by c.scope_id) as enabled_keys
    from provider_credentials c
    join provider_scopes ps on ps.id=c.scope_id
    join accounts ac on ac.id=c.account_id
    left join quota_buckets q on q.id=ps.scope_bucket
    left join quota_buckets k on k.id=c.key_bucket
    where c.enabled and ac.enabled and c.scope_id in (select unnest($2::text[]::uuid[]))
), live_versions as materialized (
    -- Join via the route identity rather than scanning every lane of the
    -- model for each version. Keep the mutable masks inside this statement.
    select r.model_id,r.channel_id,r.policy,v.id as version_id,v.features,v.price_id,
           b.credential_id,b.scope_id,b.catalog_id,b.upstream_model
    from routes r
    join route_versions v on v.id=r.current_version and v.route_id=r.id and v.model_id=r.model_id
    join provider_bindings b on b.version_id=v.id
    join provider_model_gate g on g.catalog_id=b.catalog_id
    join route_health h on h.version_id=v.id
    join price_versions p on p.id=v.price_id
    where r.model_id=(select model_id from request) and r.state='active'
      and g.state='enabled' and g.valid_until>now() and h.breaker='closed'
      and h.observed_at>=now()-interval '2 minutes' and h.price_checked_at>=now()-interval '30 minutes'
      and p.valid_from<=now() and (p.valid_to is null or p.valid_to>now())
      and not exists(select from route_limits rl join quota_buckets q on q.id=rl.bucket_id
                     where rl.version_id=v.id and q.occupied>=q.max_active)
      and not exists(select from poll_cooldowns d where d.scope_id=b.scope_id and d.blocked_until>now())
      -- A different Key or tariff on the declined channel is not a failover.
      and not exists(select from attempts a join route_versions old on old.id=a.version_id
                     join routes prior on prior.id=old.route_id where a.task_id=$1 and a.state='rejected'
                     and prior.channel_id=r.channel_id)
), priced as materialized (
    select k.*,v.model_id,v.upstream_model as model,v.version_id::text as version,
           ch.code as site,ch.adapter,t.sale_mu,
           v.policy->>'margin_bps' as margin_bps,v.features->>'delivery_mu' as delivery_mu,
           native_to_mu((native_meter(n.billing,n.output_count,n.tiers,n.tick,t.params,t.ds)).amount,
                        fx.cost_mu,fx.units,true) as cost,
           least(f.approved_mu,f.external_limit_mu)::numeric-f.held_mu-f.spent_mu-f.safety_mu as available
    from live_versions v join request t on t.model_id=v.model_id
    join route_keys k on k.credential=v.credential_id and k.scope=v.scope_id and k.channel_id=v.channel_id
    join channels ch on ch.id=k.channel_id and ch.adapter=k.provider_code
    join provider_catalog pc on pc.id=v.catalog_id
    join purchase_accounts pa on pa.account_id=k.account join funding_pools f on f.id=pa.pool_id
    join native_tariffs n on n.price_id=v.price_id and n.account_id=k.account
    join native_rates fx on fx.id=n.rate_id and fx.account_id=n.account_id
    where ch.enabled and ch.adapter in ('starcreate','pokoo')
      and not f.paused and (f.external_until is null or f.external_until>now())
      -- Match offer_channel. Catalog support does not imply an approved
      -- tariff for this resolution and the measured reference videos.
      and n.tiers ? (coalesce(t.params->>'resolution','base') ||
                     case when cardinality(t.ds)>0 then '_with_video' else '' end)
      and route_spec_fits(pc.entry,t.capabilities,v.upstream_model,ch.adapter,t.params)
), order_budget as materialized (
    -- sale_breakdown may lock input evidence. Do this only once, and
    -- only if at least one priced route can afford the quoted cap.
    select * from route_order_budget($1)
    where exists(select from priced where cost>0 and cost<=available)
), eligible as materialized (
    select p.* from priced p join order_budget b on b.model_id=p.model_id
    -- Do not parse a policy for a lane that cannot pay for this order.
    where case when p.cost>0 and p.cost<=p.available then
        route_margin_values(coalesce(p.margin_bps::int,1500),coalesce(p.delivery_mu::bigint,0),
                            p.cost,b.floor_mu,b.prior_mu)
        else false end
)`

const bestRoute = pricedRoutes + `
select t.params,t.media,model,version,cost,t.manifest,scope::text,credential::text,
   (select json_agg(json_build_object('site',site,'model',model,'cost',cost)
                    order by cost,model,site) from eligible)
from eligible cross join request t order by cost,model,site limit 1`

// Short-circuit full or idle pools before taking the group's fairness lock.
// This hint never grants a slot. reserve_dispatch rechecks all buckets atomically.
const readyOrder = `select case when
    exists(select from dispatch_queue where group_key='main' and due_at<=now())
    and exists(select from provider_scopes s join provider_credentials c on c.scope_id=s.id
      join quota_buckets q on q.id=s.scope_bucket join quota_buckets k on k.id=c.key_bucket
      join accounts a on a.id=c.account_id join channels ch on ch.id=a.channel_id
      join purchase_accounts pa on pa.account_id=a.id join funding_pools f on f.id=pa.pool_id
      where s.id in (select unnest($1::text[]::uuid[])) and c.enabled and a.enabled and ch.enabled and not f.paused
        and q.occupied<q.max_active and k.occupied<k.max_active
        and not exists(select from poll_cooldowns where scope_id=s.id and blocked_until>now()))
    then coalesce(pick_fair('main')::text,'') else '' end`

var errYieldTurn = errors.New("ordinary ticket belongs to peer")

func pickTurn(ctx context.Context, tx pgx.Tx, scopes []string, turn dispatchTurn) (string, error) {
	if turn == noTurn {
		return "", nil
	}
	var order string
	if err := tx.QueryRow(ctx, readyOrder, scopes).Scan(&order); err != nil {
		return "", err
	}
	if turn == recoveryOnly {
		// A competing cancel, a locked task or the two-retry burst cap may
		// have led pick_fair to a regular ticket. Roll back the pick and
		// cursor together in that case, with no backoff applied to the task.
		if order == "" {
			return "", errYieldTurn
		}
		var confirmed bool
		if err := tx.QueryRow(ctx, "select priority_retry($1)", order).Scan(&confirmed); err != nil {
			return "", err
		}
		if !confirmed {
			return "", errYieldTurn
		}
	}
	return order, nil
}

// The initial 500ms are timed from durable rejection, never from the last
// requeue. Prolonged saturation returns to the ordinary 80ms recovery delay.
const RetryPulse = 20 * time.Millisecond

const requeueWindow = `
with delayed as materialized (
  select t.id, case when priority_retry(t.id) then
            case when exists(select from attempts a where a.task_id=t.id and a.state='rejected'
                      and a.finished_at>statement_timestamp()-interval '500 milliseconds')
                 then $2::int else 80 end
       when t.created_at<=statement_timestamp()-interval '60 seconds' then 120
       when t.created_at<=statement_timestamp()-interval '30 seconds' then 240
       when t.created_at<=statement_timestamp()-interval '10 seconds' then 350
       else 700 end ms
  from tasks t where t.id=$1
)
select enqueue_fair('main',id,1,clock_timestamp()+ms*interval '1 millisecond'),ms from delayed`

// Bound once at startup. A missed wake can cost one periodic scan, never a
// ticket. Notifications occur after commit and do not grant capacity.
func (r *Repository) BindRetryWake(wake chan<- struct{}) { r.retryWake = wake }

func (r *Repository) recheckSoon() {
	select {
	case r.retryWake <- struct{}{}:
	default:
	}
}

// Reserve never returns bytes if the transaction outcome is uncertain. Only pure
// request building and local encryption run while holding the fairness cursor.
func (r *Repository) Reserve(ctx context.Context, scope string, prepare scheduling.Prepare) (scheduling.Send, error) {
	return r.ReserveFrom(ctx, []string{scope}, prepare)
}

// ReserveFrom compares all eligible versions for a single fair-queue head
// under the same snapshot. The live capacity and price checks inside the
// permit transaction remain authoritative across competing processes.
func (r *Repository) ReserveFrom(ctx context.Context, scopes []string, prepare scheduling.Prepare) (scheduling.Send, error) {
	return r.reserve(ctx, scopes, prepare, nil)
}

func (r *Repository) reserve(ctx context.Context, scopes []string, prepare scheduling.Prepare, smart *Smart) (scheduling.Send, error) {
	if len(scopes) == 0 {
		return scheduling.Send{}, nil
	}
	var order string
	var send scheduling.Send
	var recheck bool
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		turn, err := r.mayDispatch(ctx, tx)
		if err != nil {
			return err
		}
		if order, err = pickTurn(ctx, tx, scopes, turn); err != nil || order == "" {
			return err
		}
		var route scheduling.Route
		var version string
		var cost int64
		var manifest []byte
		if smart != nil {
			route, version, cost, manifest, err = smart.choose(ctx, tx, order, scopes)
		} else {
			err = tx.QueryRow(ctx, bestRoute, order, scopes).Scan(&route.Input, &route.Media, &route.Model, &version, &cost, &manifest,
				&route.Source.Scope, &route.Source.Credential, &route.Candidates)
		}
		if errors.Is(err, errWindowFull) && r.adaptive {
			// A full dynamic window for this model must not strand a different
			// model behind it on the fair cursor (e.g. only one accepts 16 s).
			// A fixed delay lets later tickets repeatedly take the first slot
			// after a completion. Retry older work more often within its
			// existing tenant turn. Never reset age on a requeue.
			var queued bool
			var ms int64
			err = tx.QueryRow(ctx, requeueWindow, order, RetryPulse.Milliseconds()).Scan(&queued, &ms)
			recheck = queued && ms == RetryPulse.Milliseconds()
			return err
		}
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = tx.Exec(ctx, "select enqueue_fair('main',$1,1,clock_timestamp()+case when priority_retry($1) then interval '350 milliseconds' else interval '2 seconds' end)", order)
			return err
		}
		if err != nil {
			return err
		}
		plan, err := prepare(route)
		if err != nil {
			return err
		}
		send.Media = route.Media
		err = tx.QueryRow(ctx, "select reserve_dispatch($1,$2,$3,$4,$5)::text", order, version, cost, plan.Digest, manifest).Scan(&send.AttemptID)
		if err != nil {
			return err
		}
		send.Body, err = r.authorize(ctx, tx, send.AttemptID, plan)
		if err != nil {
			return err
		}
		return r.didDispatch(ctx, tx)
	})
	if errors.Is(err, errWindowFull) || errors.Is(err, errYieldTurn) {
		// Yielding rolls back both the ticket and the fair cursor.
		return scheduling.Send{}, nil
	}
	if err != nil {
		if order != "" {
			// The original queue row survives a rollback. Back off that row only.
			_, delayErr := r.db.Exec(ctx, "update dispatch_queue set due_at=now()+interval '4 seconds' where task_id=$1", order)
			err = errors.Join(err, delayErr)
		}
		return scheduling.Send{}, fmt.Errorf("reserve: %w", err)
	}
	if recheck {
		r.recheckSoon()
	}
	return send, nil
}

func (r *Repository) authorize(ctx context.Context, tx pgx.Tx, id string, plan scheduling.Plan) ([]byte, error) {
	owner := uuid.NewString()
	var fence int64
	var requestID, permit, consumedID string
	if err := tx.QueryRow(ctx, "select claim_send($1,$2)", id, owner).Scan(&fence); err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, "select provider_request_id($1,$2,$3)::text", id, owner, fence).Scan(&requestID); err != nil {
		return nil, err
	}
	body, err := plan.Render(requestID)
	if err != nil {
		return nil, err
	}
	digest := scheduling.Digest(body)
	sealed := r.vault.Seal(nil, nil, body, []byte("request/"+id))
	if _, err = tx.Exec(ctx, "insert into app_envelope values($1,$2)", id, sealed); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, "select seal_provider_request($1,$2,$3,$4,$5,$6,$7)", id, owner, fence, plan.Digest, digest, "vault://db/"+id, plan.Until); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, "select authorize_dispatch($1,$2,$3)::text", id, owner, fence).Scan(&permit); err != nil {
		return nil, err
	}
	if err = tx.QueryRow(ctx, "select consume_dispatch($1,$2)::text", permit, digest).Scan(&consumedID); err != nil {
		return nil, err
	}
	if requestID != consumedID {
		return nil, errors.New("dispatch identity mismatch")
	}
	return body, nil
}

// Station resolves a local simulator's shared budget identity once at startup.
// The legacy profile requires exactly one credential.
func (r *Repository) Station(ctx context.Context, code string, limit int) (scheduling.Source, error) {
	rows, err := r.db.Query(ctx, `select s.id::text,c.id::text from channels ch
    join accounts a on a.channel_id=ch.id join provider_credentials c on c.account_id=a.id
    join provider_scopes s on s.id=c.scope_id
    join quota_buckets q on q.id=s.scope_bucket join quota_buckets k on k.id=c.key_bucket
    where ch.code=$1 and ch.adapter='starcreate' and s.provider_code=ch.adapter
      and q.max_active=$2 and k.max_active=$2
      and not exists(select from provider_credentials other where other.scope_id=s.id and other.id<>c.id)`, code, limit)
	if err != nil {
		return scheduling.Source{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[scheduling.Source])
}
