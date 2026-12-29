"""Independent per-order journal checks for the disposable 720p load fixture."""
from cap_watch import *
import hashlib
from pathlib import Path

SALES="""with l as (select task_id,count(*) filter(where kind='hold') freezes,
 count(*) filter(where kind='release') releases,count(*) filter(where kind='capture') captures,
 sum(amount_mu) filter(where kind='hold') auth, coalesce(sum(amount_mu) filter(where kind='capture'),0) paid,
 coalesce(sum(delta_available_mu) filter(where kind='release'),0) rel
 from wallet_entries where task_id is not null group by task_id),
 a as (select task_id,count(*) filter(where upstream_id is not null) generated,
 count(*) filter(where state='succeeded') successful from attempts group by task_id),
 f as (select t.id,t.status,t.tenant_id,t.idem_key,k.tenant_id is distinct from t.tenant_id foreign_key,
 t.terminal_at,(t.params->>'duration')::bigint*500000 price, h.amount_mu,h.captured_mu,h.state,h.refunded_mu,
 d.charged_mu, l.*,a.generated,a.successful
 from tasks t left join api_keys k on k.id=t.key_id left join holds h on h.task_id=t.id
 left join delivery_evidence d on d.task_id=t.id left join l on l.task_id=t.id left join a on a.task_id=t.id)
select count(*) orders,count(distinct tenant_id) tenants,count(*) filter(where status='succeeded') delivered,
 count(*) filter(where status='failed') failed,count(*) filter(where status='canceled') canceled,
 count(*) filter(where terminal_at is null) pending,count(*) filter(where generated>1) duplicate_generation,
 count(*) filter(where captures>1) duplicate_capture,coalesce(sum(price),0)::bigint authorized_mu,
 coalesce(sum(paid),0)::bigint charged_mu,coalesce(sum(rel),0)::bigint released_mu,
 count(*) filter(where foreign_key or freezes is distinct from 1 or price is null or auth is distinct from price
 or amount_mu is distinct from price or captured_mu is distinct from paid or refunded_mu is distinct from 0 or
 (status='succeeded' and (successful is distinct from 1 or captures<>1 or releases<>0 or state<>'captured'
 or paid<>price or charged_mu is distinct from price)) or
 (status in ('canceled','failed') and (releases<>1 or state<>'released' or captures<>0 or rel<>price or paid<>0))) bad_order
 from f"""
BUY="""with x as (
 select a.id,a.state,a.sent_at,a.upstream_id,q.cap_mu,a.estimate_mu,d.consumed_at,f.net_mu,f.state funding_state,
  (select sum(delta_mu) from purchase_entries where attempt_id=a.id) journal,
  (select sum(net_mu) from native_facts where attempt_id=a.id and kind='bill') native,
  case v.upstream_model when 'SEEDANCE_26_V3' then 550000 when 'SEEDANCE_26_SECONDS' then 35000*(t.params->>'duration')::int
   when 'SEEDANCE_25_PER_SECOND' then 39600*(t.params->>'duration')::int when 'WAN_HAPPYWAN_45_PRIME' then 400000
   when 'WAN_HAPPYWAN_SECONDS' then 20000*(t.params->>'duration')::int when 'KOKO-seedance-2.6' then 6000000
   when 'KOKO-seedance-2.5-full' then 5300000 when 'KOKO-happywan-FLQZ-720p' then 5500000 end price
 from attempts a join tasks t on t.id=a.task_id join route_versions v on v.id=a.version_id
 left join funding_holds f on f.attempt_id=a.id left join native_quotes q on q.attempt_id=a.id left join dispatch_tickets d on d.attempt_id=a.id
)
select count(*) attempts,count(*) filter(where state='rejected') rejected,
 coalesce(sum(net_mu),0)::bigint purchase_mu,count(*) filter(where sent_at is not null and
  (price is null or cap_mu is distinct from price or estimate_mu is distinct from price or
  consumed_at is distinct from sent_at or funding_state is distinct from 'confirmed' or
  native is distinct from net_mu or coalesce(journal,0) is distinct from net_mu or net_mu is distinct from
  case when state='succeeded' then price else 0 end)) bad_buy
 from x"""
BALANCE="""with l as (select tenant_id,sum(delta_available_mu) as a,sum(delta_held_mu) as h from wallet_entries group by tenant_id)
 select coalesce(sum(abs(l.a-w.available_mu)+abs(l.h-w.held_mu)),0)::bigint drift_mu,
 coalesce(sum(w.held_mu),0)::bigint customer_held_mu,
 (select sum(held_mu)::bigint from funding_pools) supplier_held_mu,
 (select sum(spent_mu)::bigint from funding_pools) supplier_spend_mu,
 (select count(*) from quota_buckets where occupied<>0) occupied,
 (select count(*) from app_delivery where done_at is null) open_transfers,
 (select coalesce(sum(greatest(0,tries-1)),0)::bigint from app_delivery) transfer_retries,
 (select count(*) from attempts where state='unknown') unresolved,
 (select count(*) from app_channel_events where stage='poll' and code='limited/RATE_LIMITED') throttled,
 (select deadlocks from pg_stat_database where datname=current_database()) deadlocks
 from wallets w left join l using(tenant_id)"""

def audit(c,folder):
    stats={**one(c,SALES),**one(c,BUY),**one(c,BALANCE)}
    cache=STATE/'cache.json'
    if cache.exists():
        loaded=read(cache)
        ids={x['id'] for x in loaded['tasks']}
        persisted={x['id'] for x in query(c,'select id::text id from tasks')}
        stats.update(accepted_lost=len(ids-persisted),unobserved_commit=len(persisted-ids),ambiguous_requests=len(loaded.get('unknown') or []))
    stats['events']=query(c,'select stage,code,count(*) n from app_channel_events group by 1,2 order by 1,2')
    stats['counts']=query(c,"""select count(distinct c.scope_id) accounts,count(distinct c.id) credentials, count(distinct c.id) filter(where a.sent_at is not null) used_keys,
       count(distinct c.scope_id) filter(where a.sent_at is not null) used_accounts
       from provider_credentials c join provider_bindings b on c.id=b.credential_id left join attempts a on a.version_id=b.version_id""")[0]
    stats['exception_cases']=query(c,'select reason,count(*) n,count(*) filter(where closed_at is null) open from exception_cases group by reason')
    stats['duration']=one(c,"""select percentile_cont(array[0.50,0.95,0.99]) within group (order by extract(epoch from t.terminal_at-t.created_at)) as delivery_s,
      percentile_cont(array[0.50,0.95,0.99]) within group (order by extract(epoch from a.sent_at-t.created_at)) as queue_s,
      percentile_cont(array[0.50,0.95,0.99]) within group (order by extract(epoch from t.terminal_at-a.finished_at)) as transfer_s
      from tasks t join attempts a on a.task_id=t.id where t.status='succeeded' and a.state='succeeded'""")
    put(folder/'audit.json',stats)
    assert not any(stats.get(k) for k in ('bad_order','pending','bad_buy','drift_mu','customer_held_mu','supplier_held_mu','duplicate_capture','duplicate_generation','accepted_lost','open_transfers','occupied','unresolved')),stats
    assert stats['authorized_mu']==stats['charged_mu']+stats['released_mu']
    assert stats['purchase_mu']==stats['supplier_spend_mu']
    return stats
