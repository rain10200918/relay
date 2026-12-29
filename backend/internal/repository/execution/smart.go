package execution

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"relay/internal/domain/scheduling"
)

// One immutable snapshot per dispatch. Acquire Redis observations before
// entering PostgreSQL, not while holding a shared queue lock.
type Smart struct {
	*Repository
	Policy  string
	Windows map[scheduling.Source]scheduling.Window
}

func (s *Smart) ReserveFrom(ctx context.Context, scopes []string, prepare scheduling.Prepare) (scheduling.Send, error) {
	switch s.Policy {
	case "cost", "speed", "balanced":
		return s.reserve(ctx, scopes, prepare, s)
	default:
		return scheduling.Send{}, errors.New("unknown dispatch policy")
	}
}

// DispatchDue avoids a full set of Redis observations when the queue is idle.
// A positive result is advisory. The transaction still selects the fair head,
// checks the route and obtains the real dispatch permit.
func (r *Repository) DispatchDue(ctx context.Context) (bool, error) {
	var due bool
	err := r.db.QueryRow(ctx, `select exists(select from dispatch_queue
        where group_key='main' and due_at <= statement_timestamp())`).Scan(&due)
	return due, err
}

var errWindowFull = errors.New("no dynamic capacity")

// Share observations across the two tariff lanes of a station. The last 24
// terminal samples for this account + model bound the scan. Median filters
// slow outliers (in particular recovery polls). Cold starts get equal priors.
const smartRoute = pricedRoutes + `, stats as materialized (
    select a.account,h.service_ms,h.success_pct
    from (select distinct account,model_id from eligible) a
    cross join lateral (
        select coalesce(percentile_disc(0.5) within group (order by
            greatest(1,least(600000,round(extract(epoch from finished_at-sent_at)*1000)::bigint)))
            filter(where state='succeeded'),7000) service_ms,
            coalesce(round(100.0*count(*) filter(where state='succeeded')/nullif(count(*),0))::int,100) success_pct
        from (select finished_at,sent_at,state from attempts
            where account_id=a.account and model_id=a.model_id and state in ('succeeded','failed')
              and sent_at is not null and finished_at>now()-interval '10 minutes'
            order by finished_at desc limit 24) recent
    ) h
), options as (
    select e.site,e.model,e.cost,e.version,e.scope,e.credential,
       greatest(e.scope_active,e.active) active,least(e.scope_limit,e.key_limit) as "limit",
       h.service_ms,h.success_pct
    from eligible e join stats h using(account)
    where e.scope_active is not null and e.active is not null
)
select t.params,t.media,t.manifest,(select json_agg(o) from options o)
from request t where exists(select from eligible)`

func (s *Smart) choose(ctx context.Context, tx pgx.Tx, order string, scopes []string) (scheduling.Route, string, int64, []byte, error) {
	var route scheduling.Route
	var manifest []byte
	var options []scheduling.Option
	sql := smartRoute
	if s.adaptive {
		sql = adaptiveRoute
	}
	err := tx.QueryRow(ctx, sql, order, scopes).Scan(&route.Input, &route.Media, &manifest, &options)
	if err != nil {
		return route, "", 0, nil, err
	}
	ranked := scheduling.Rank(s.Policy, options, s.Windows)
	if len(ranked) == 0 {
		return route, "", 0, nil, errWindowFull
	}
	for _, o := range ranked {
		route.Candidates = append(route.Candidates, o.Candidate)
	}
	best := ranked[0]
	route.Source = scheduling.Source{Scope: best.Scope, Credential: best.Credential}
	route.Model = best.Model
	return route, best.Version, best.Cost, manifest, nil
}

// Resolve aliases inside a station, not by public model name. The hard
// ceilings are mutable and read again at reservation, never cached here.
func (r *Repository) Credential(ctx context.Context, code, alias, wallet, adapter string) (scheduling.Source, error) {
	var src scheduling.Source
	err := r.db.QueryRow(ctx, `select s.id::text,c.id::text
       from channels ch join accounts a on a.channel_id=ch.id
       join provider_credentials c on c.account_id=a.id
       join provider_scopes s on s.id=c.scope_id
       join purchase_accounts pa on pa.account_id=a.id
       where ch.code=$1 and a.alias=$2 and c.wallet_mode=$3 and ch.adapter=$4 and ch.adapter in ('starcreate','pokoo')
         and s.provider_code=ch.adapter and ((c.wallet_mode='shared')=(pa.pool_id=s.shared_pool))
         and exists(select from provider_bindings where credential_id=c.id and scope_id=s.id)`,
		code, alias, wallet, adapter).Scan(&src.Scope, &src.Credential)
	return src, err
}

const adaptiveRoute = pricedRoutes + `, forecasts as materialized (
    -- One bounded, index-backed pass per scope/model. The distribution
    -- uses successful samples, the reliability prior includes failures.
    select a.scope,jsonb_build_object('p50',coalesce(h.q[1],0),'p90',coalesce(h.q[2],0),
             'p95',coalesce(h.q[3],0),'samples',h.n) forecast,
           ((h.n+9)*100/(h.total+10))::int success_pct
      from (select distinct scope,model_id from eligible) a
      cross join lateral (
        select percentile_disc(array[.50,.90,.95]) within group (order by recent.seconds)
                   filter(where recent.state='succeeded') q,
               count(*) filter(where recent.state='succeeded') n, count(*) total
        from (
          select r.state,greatest(1,ceil(extract(epoch from r.finished_at-r.sent_at))::bigint) seconds
          from provider_credentials cr
          cross join lateral (
             select x.state,x.finished_at,x.sent_at from attempts x
             where x.account_id=cr.account_id and x.model_id=a.model_id
               and x.state in ('succeeded','failed') and x.sent_at is not null
               and x.finished_at>=x.sent_at and x.finished_at>=statement_timestamp()-interval '24 hours'
             order by x.finished_at desc,x.id desc limit 128
          ) r
          where cr.scope_id=a.scope
          order by r.finished_at desc,cr.id desc limit 128
        ) recent
      ) h
), recovery as materialized (
    select priority_retry($1) as failover,
      (select ch.adapter from attempts a join accounts ac on ac.id=a.account_id
       join channels ch on ch.id=ac.channel_id
       where a.task_id=t.id and a.state='rejected' and a.upstream_id is null
       order by a.attempt_no desc limit 1) rejected_adapter,
      greatest(0,floor(extract(epoch from t.deadline-statement_timestamp())*1000)::bigint) delivery_ms,
      greatest(0,floor(extract(epoch from statement_timestamp()-t.created_at)*1000)::bigint) queue_ms,
      greatest(0,floor(extract(epoch from least(t.deadline,t.queue_deadline)-statement_timestamp())*1000)::bigint) deadline_ms
    from tasks t where t.id=$1
), burst as materialized (
    -- Queue tickets disappear immediately after a successful failover.
    -- Sample immutable zero-cost refusal evidence independently of the
    -- queue. Restrict it to the current model and expire after 30s.
    select ch.code as site,count(*) as recent_rejects,
           count(*) filter(where q.failover and t.status='queued' and t.stage='waiting_route'
               and t.cancel_requested_at is null and least(t.queue_deadline,t.deadline)>statement_timestamp()) pending_retries
    from (select id,account_id,task_id from attempts
          where model_id=(select model_id from tasks where id=$1)
            and state='rejected' and upstream_id is null and attempt_no=1
            and finished_at>statement_timestamp()-interval '30 seconds'
          order by finished_at desc,id limit 32) a
    join accounts ac on ac.id=a.account_id
    join channels ch on ch.id=ac.channel_id
    join dispatch_tickets d on d.attempt_id=a.id
    join dispatch_evidence ev on ev.attempt_id=a.id and ev.event_key=d.terminal_event
    join funding_holds h on h.attempt_id=a.id
    left join dispatch_queue q on q.task_id=a.task_id and q.group_key='main' and q.failover
    left join tasks t on t.id=q.task_id
    where not (select failover from recovery)
      and d.retryable and d.consumed_at is not null and d.revoked_at is null
      and ev.event_key='submit' and ev.outcome='rejected' and ev.retryable and ev.upstream_id is null
      and h.state='confirmed' and h.net_mu=0
    group by ch.code having count(*)>=2
), due_pressure as materialized (
    -- Same due rows as poll_pressure, including earlier route versions.
    -- Start at poll_due rather than all in-flight attempts. The disjoint
    -- reserved branch can use stranded_attempt and normally matches none.
    select b.credential_id,b.scope_id,a.account_id,count(*) due_count,min(a.next_poll_at) oldest_due
    from (
        select version_id,account_id,next_poll_at from attempts
        where state in ('accepted','running','unknown','submitting')
          and upstream_id is not null and next_poll_at<=statement_timestamp()
        union all
        select version_id,account_id,next_poll_at from attempts
        where state='reserved' and upstream_id is not null and next_poll_at<=statement_timestamp()
    ) a join provider_bindings b on b.version_id=a.version_id
    group by b.credential_id,b.scope_id,a.account_id
), lanes as materialized (
    select e.*,least(e.scope_limit,e.key_limit) as "limit",coalesce(pp.due_count,0) due,
           coalesce(pp.oldest_due>statement_timestamp()-interval '1 second',false) fresh_due
    from eligible e left join due_pressure pp on pp.credential_id=e.credential
       and pp.scope_id=e.scope and pp.account_id=e.account
    where e.active<least(e.scope_limit,e.key_limit) and e.scope_active<e.scope_limit
), reservation_args as materialized (
    select distinct model_id,adapter,failover_slots from lanes
), reservations_by_arg as materialized (
    select p.*,reserve_for(r.failover,p.model_id,p.adapter,p.failover_slots) as reserve_max
    from reservation_args p cross join recovery r
), options as (
    select e.site,e.model,e.cost,e.version,e.scope,e.credential,e.alias,e.adapter,e.sale_mu,
       e.active,e."limit",h.forecast,e.scope_active,e.scope_limit,
       recovery.failover,recovery.rejected_adapter,recovery.queue_ms,recovery.deadline_ms,recovery.delivery_ms,
       coalesce(burst.recent_rejects,0) recent_rejects,coalesce(burst.pending_retries,0) pending_retries,
       limits.reserve_max,
       coalesce(nullif((h.forecast->>'p50')::bigint,0)*1000,12000) service_ms,
       h.success_pct,e.due,e.fresh_due,e.enabled_keys as keys
    from lanes e join forecasts h using(scope) cross join recovery
    left join burst on burst.site=e.site
    join reservations_by_arg limits on limits.model_id=e.model_id and limits.adapter=e.adapter
       and limits.failover_slots=e.failover_slots
)
select t.params,t.media,t.manifest,(select json_agg(o) from options o)
from request t where exists(select from eligible)`
