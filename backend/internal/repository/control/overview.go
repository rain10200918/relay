package control

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/infrastructure/postgres"
)

type Repository struct {
	db                            *pgxpool.Pool
	tenant, scope, driver, policy string
}

func New(db *pgxpool.Pool, id postgres.Identity) *Repository {
	return &Repository{db, id.Tenant, id.Scope, id.StorageName(), "cost"}
}
func (r *Repository) SetPolicy(policy string) {
	r.policy = policy
}
func (r *Repository) Overview(ctx context.Context, used int64) (map[string]any, error) {
	var report map[string]any
	err := r.db.QueryRow(ctx, controlOverviewSQL, r.tenant, r.scope, used, r.driver).Scan(&report)
	if err == nil && report != nil {
		report["dispatch_policy"] = r.policy
	}
	return report, err
}
func (r *Repository) Preview(ctx context.Context, platform string, duration int, video []int64) ([]map[string]any, error) {
	return postgres.List(ctx, r.db, `with choices as (
 select ch.code, v.upstream_model,preview_native(v.price_id,jsonb_build_object('duration',$2::int,'resolution',m.capabilities->'resolutions'->>0,'count',1),$3::bigint[]) q
 from routes r join models m on m.id=r.model_id join route_versions v on v.id=r.current_version
 join provider_bindings b on b.version_id=v.id join provider_model_gate g on g.catalog_id=b.catalog_id
 join provider_scopes ps on ps.id=b.scope_id join channels ch on ch.id=r.channel_id
 where (b.scope_id=$4 or (ps.provider_code='pokoo' and ps.external_ref='local-POK-02'))
 and m.code=$1 and m.enabled and m.listed and ch.enabled and r.state='active'
 and route_fits(v.id,jsonb_build_object('duration',$2::int,'resolution',m.capabilities->'resolutions'->>0,'video_count',cardinality($3::bigint[]))) and g.state='enabled' and g.valid_until>now()
 and (coalesce(jsonb_array_length(m.capabilities->'durations'),0)=0
      or m.capabilities->'durations' @> jsonb_build_array($2::int))
 and cardinality($3::bigint[])<=(m.capabilities->>'max_videos')::int
 and $2::int between (m.capabilities->>'min_duration')::int and (m.capabilities->>'max_duration')::int)
 select jsonb_build_object('channel_code',code,'model',upstream_model,'currency',q->>'currency','amount',q->>'amount','cap_mu',q->'cap_mu','tier',q->'tier','input_ms',q->'input_ms','billing',q->'billing',
 'unit',q->'rule'->'unit','input_unit',coalesce(q->'rule'->'input_unit','0'::jsonb),'input_basis',coalesce(q->'rule'->>'input_basis','included'),'cost_mu',q->'cost_mu','units',q->'units')
 from choices order by (q->>'cap_mu')::bigint,upstream_model`, platform, duration, video, r.scope)
}

// The channel, model history, orders and totals share one SQL snapshot. The
// Redis counter uses the same microsecond clock and open left edge as poll_budget.lua.
const controlOverviewSQL = `
with channel_info as (
 select ch.code,ch.supplier,ch.enabled and k.enabled and cr.enabled and not f.paused as enabled,
        k.alias, b.occupied,b.max_active, f.approved_mu,f.held_mu,f.spent_mu,
        greatest(0,ceil(extract(epoch from pc.blocked_until-now()))) cooldown_s
 from provider_scopes s join provider_credentials cr on cr.scope_id=s.id
 join accounts k on k.id=cr.account_id join channels ch on ch.id=k.channel_id
 join quota_buckets b on b.id=s.scope_bucket join funding_pools f on f.id=s.shared_pool
 left join poll_cooldowns pc on pc.scope_id=s.id
 where s.id=$2 and ch.code='STC-01' and k.alias='K-01'
), poll_slots as (
 select floor(extract(epoch from now()-e.at)/5)::int slot,count(*) n
 from app_channel_events e
 join attempts a on a.id=e.attempt_id join provider_bindings pb on pb.version_id=a.version_id
 where pb.scope_id=$2 and e.stage='poll' and e.at>now()-interval '16 minutes' and e.at<=now()
 group by 1
), poll_series as (
 select slot,now()-slot*interval '5 seconds' sample_at,
        sum(coalesce(n,0)) over(order by slot rows between current row and 11 following) qty
 from generate_series(0,191) w(slot) left join poll_slots using(slot)
), platform as (
 ` + postgres.ListedModels + `
), bindings as (
 -- Multiple credentials in one scope are alternative routes, not extra models.
 select distinct on (b.scope_id,b.upstream_model,m.code)
   b.scope_id,b.upstream_model,b.catalog_id,ch.code channel_code,m.code,m.capabilities,m.media,
   case when g.state='blocked' then 'blocked'
        when g.catalog_id is distinct from b.catalog_id or g.valid_until<=now() or g.checked_at>now() then 'review'
        else g.state end gate,
   m.enabled and ready.version_id is not null as enabled
 from provider_bindings b join routes r on r.current_version=b.version_id
 join models m on m.id=r.model_id join channels ch on ch.id=r.channel_id
 left join (` + postgres.OnlineRoutes + `) ready on ready.version_id=b.version_id
 left join provider_model_gate g on g.scope_id=b.scope_id and g.upstream_model=b.upstream_model
 where m.listed and (b.scope_id=$2 or (ch.adapter='pokoo' and ch.code='POK-02'))
 order by b.scope_id,b.upstream_model,m.code,enabled desc,(b.catalog_id=g.catalog_id) desc,b.version_id
), subjects as (
 select null::uuid scope_id,code model from platform
 union select $2::uuid,upstream_model from app_catalog
 union select scope_id,upstream_model from bindings
), completed as (
 -- One terminal order contributes once to the platform (NULL scope) and
 -- once to the last attempt's original scope, even after a route change.
 select source.scope_id,source.model, floor(extract(epoch from now()-t.terminal_at)/600)::int slot,
        t.status,extract(epoch from t.terminal_at-t.created_at) seconds
 from tasks t join models m on m.id=t.model_id
 join lateral (select version_id from attempts where task_id=t.id order by attempt_no desc limit 1) a on true
 join provider_bindings b on b.version_id=a.version_id
 cross join lateral (values (b.scope_id,b.upstream_model),(null::uuid,m.code)) source(scope_id,model)
 where t.tenant_id=$1 and t.status in ('succeeded','failed')
   and t.terminal_at>now()-interval '120 minutes' and t.terminal_at<=now()
), windows as (
 select s.scope_id,s.model,w.slot,count(*) filter(where x.status='succeeded') ok,
   count(*) filter(where x.status='failed') bad,
   coalesce(sum(x.seconds) filter(where x.status='succeeded'),0) elapsed
 from subjects s cross join generate_series(0,11) w(slot)
 left join completed x on x.scope_id is not distinct from s.scope_id and x.model=s.model and x.slot=w.slot
 group by s.scope_id,s.model,w.slot
), performance as (
 select scope_id,model,
   case when sum(ok+bad)=0 then 'unknown' when sum(bad)=0 then 'available'
        when sum(ok)=0 then 'unavailable' else 'flaky' end status,
   jsonb_build_object('total',sum(ok+bad),'success',sum(ok),'failed',sum(bad),
     'avg_seconds',coalesce(round(sum(elapsed)/nullif(sum(ok),0),1),0),
     'history',jsonb_agg(case when ok+bad=0 then 'unknown' when bad=0 then 'available'
              when ok=0 then 'unavailable' else 'flaky' end order by slot desc)) metrics
 from windows group by scope_id,model
), catalog as (
 select c.upstream_model as model,c.entry e,coalesce(b.code,'') platform,b.capabilities->'min_duration' as platform_min_duration,
   b.capabilities->'max_duration' as platform_max_duration,coalesce(b.capabilities->>'name',case
     when c.upstream_model like 'WAN_HAPPYWAN%' then 'HappyWan'
     when c.upstream_model like 'SEEDANCE_26%' then 'Seedance 2.6'
     when c.upstream_model like 'SEEDANCE_SD20%' then 'Seedance 2.0'
     when c.upstream_model like 'SEEDANCE%' or c.upstream_model='STARCREATE_V1' then 'Seedance 2.5'
     when c.upstream_model like 'KLING%' then '可灵 4.5'
     when c.upstream_model='mj-v8.2' then 'Midjourney'
     when c.upstream_model='MAGI_2_V2' then 'Magi 2'
     else coalesce(c.entry->>'displayName',c.upstream_model) end) as name,
   coalesce(c.entry#>>'{defaults,resolution}',c.entry#>>'{resolutions,0}','base') res,
   coalesce(b.gate,'unbound') gate,
   coalesce(b.enabled,false) enabled,p.metrics,p.status
 from app_catalog c join performance p on p.scope_id=$2 and p.model=c.upstream_model
 left join bindings b on b.scope_id=$2 and b.upstream_model=c.upstream_model
), recent_orders as materialized (
 select * from tasks where tenant_id=$1 order by created_at desc,id desc limit 100
), order_list as (
 select t.created_at,t.id, ` + postgres.TaskFields + ` || jsonb_build_object(
   'channel_code',coalesce(oc.code,''),'currency',coalesce(n.currency,''),
   'attempt_id',coalesce(a.id::text,''),'upstream_model',coalesce(v.upstream_model,''),
   'upstream_id',coalesce(a.upstream_id,''),'attempt_state',coalesce(a.state,''),
   'beans',coalesce(trim_scale(n.limit_native)::text,''),'cap_mu',coalesce(n.cap_mu,0),
   'purchase_mu',coalesce(n.net_mu,0),'purchase_state',coalesce(nullif(n.funding_state,'void'),'none'),
   'poll_count',(select count(*) from app_channel_events ce where ce.attempt_id=a.id and ce.stage='poll'),
   'debit',coalesce(n.debit::text,''),'refund',coalesce(n.refund::text,''),
   'revision',coalesce(n.revision,0),'source',coalesce(n.source_ref,'')) as item
 from recent_orders t join models m on m.id=t.model_id join holds h on h.task_id=t.id
 left join lateral (select * from attempts where task_id=t.id order by attempt_no desc limit 1) a on true
 left join accounts oa on oa.id=a.account_id left join channels oc on oc.id=oa.channel_id
 left join route_versions v on v.id=a.version_id left join native_reconciliation n on n.attempt_id=a.id
 where t.tenant_id=$1 order by t.created_at desc,t.id desc limit 100
)
select jsonb_build_object('mode','mock',
 'poll_history',(select jsonb_agg(jsonb_build_object('at',floor(extract(epoch from sample_at)*1000),'count',qty)
                       order by slot desc) from poll_series where slot<=180 and
                 sample_at>=(select min(observed_at) from provider_catalog where scope_id=$2)),
 'channel',jsonb_build_object('code',ch.code,'name',ch.supplier,'enabled',ch.enabled,'key',ch.alias,
    'active',ch.occupied,'capacity',ch.max_active,'poll_used',$3::bigint,'poll_limit',120,'key_limit',60,
    'bucket',$4::text,'checked_at',(select max(checked_at) from app_catalog),
    'approved_mu',ch.approved_mu,'held_mu',ch.held_mu,'spent_mu',ch.spent_mu,'cooldown_s',ch.cooldown_s),
 'platform_models',(select coalesce(jsonb_agg(p.metrics||jsonb_build_object(
    'code',m.code,'name',coalesce(m.product->>'name',m.code),'media',m.media,'available',m.available,
    'status',case when not m.available then 'maintenance' else p.status end)
    order by m.display_order,m.code),'[]'::jsonb)
    from platform m join performance p on p.scope_id is null and p.model=m.code),
 'models',(select coalesce(jsonb_agg(metrics||jsonb_build_object(
    'model',model,'name',name,'platform',platform,'platform_min_duration',platform_min_duration,'platform_max_duration',platform_max_duration,'media',coalesce(e->>'modelType','video'),
    'resolution',res,'price',coalesce(e->'resolutionPrices'->res,e->'priceBeans', '0'::jsonb),
    'unit',case when e->>'billingMode'='PER_SECOND' then '秒' when e->>'modelType'='image' then '次' else '条' end,
    'max_images',coalesce(e->'maxImages','0'),'max_videos',coalesce(e->'maxVideos','0'),'max_audios',coalesce(e->'maxAudios','0'),
    'min_duration',coalesce(e->'minDuration','0'),'max_duration',coalesce(e->'maxDuration','0'),
    'aspect_ratios',coalesce(e->'aspectRatiosByResolution'->res,e->'aspectRatios','[]'),
    'gate',gate,'enabled',enabled,'status',case when gate='unbound' then 'unknown' when not enabled then 'maintenance'
       else status end)
    order by enabled desc,platform='',name,model),'[]') from catalog),
 'pokoo_channel',(select jsonb_build_object('code',ck.code,'supplier',ck.supplier,'alias',a.alias,
    'enabled',ck.enabled and a.enabled and c.enabled and not f.paused,
    'approved_mu',f.approved_mu,'spent_mu',f.spent_mu,'held_mu',f.held_mu,
    'occupied',q.occupied,'max_active',q.max_active)
    from channels ck join accounts a on a.channel_id=ck.id
    join provider_credentials c on c.account_id=a.id join provider_scopes ps on ps.id=c.scope_id
    join quota_buckets q on q.id=ps.scope_bucket join purchase_accounts pa on pa.account_id=a.id
    join funding_pools f on f.id=pa.pool_id where ck.code='POK-02' and ck.adapter='pokoo' and a.alias='K-02'),
 'pokoo_models',(select coalesce(jsonb_agg(b.capabilities||p.metrics||jsonb_build_object(
    'durations',coalesce(pc.entry->'durations','[]'::jsonb),'min_duration',pc.entry->'minDuration','max_duration',pc.entry->'maxDuration',
    'platform',b.code,'model',b.upstream_model,'media',b.media,'resolution',b.capabilities->'resolutions'->>0,
    'price',pc.entry->'pricePoints','unit','条','currency',pc.entry->>'currency','channel_code',b.channel_code,
    'gate',b.gate,'enabled',b.enabled,'status',case when not b.enabled then 'maintenance' else p.status end)
    order by b.code,b.upstream_model),'[]'::jsonb)
    from bindings b join provider_catalog pc on pc.id=b.catalog_id
    join performance p on p.scope_id=b.scope_id and p.model=b.upstream_model
    where b.channel_code='POK-02'),
 'orders',(select coalesce(jsonb_agg(item order by created_at desc,id desc),'[]') from order_list),
 'stats',(select jsonb_build_object('total',count(*),'success',count(*) filter(where t.status='succeeded'),
    'failed',count(*) filter(where t.status='failed'),'confirming',count(*) filter(where t.status='confirming'),
    'charged_mu',coalesce(sum(h.captured_mu),0),'refunded_mu',coalesce(sum(h.refunded_mu),0),
    'purchase_mu',(select coalesce(sum(f.net_mu),0) from funding_holds f join attempts a on a.id=f.attempt_id
                   join tasks p on p.id=a.task_id where p.tenant_id=$1 and f.state='confirmed'))
    from tasks t join holds h on h.task_id=t.id where t.tenant_id=$1))
from channel_info ch`
