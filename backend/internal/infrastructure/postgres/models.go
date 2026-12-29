package postgres

// OnlineRoutes describes current, healthy routes. A quote still checks the
// specific request against each route's capabilities and price.
const OnlineRoutes = `select r.current_version as version_id,r.model_id,b.upstream_model,ch.adapter,ch.code as channel_code
    from routes r join channels ch on ch.id=r.channel_id
    join provider_bindings b on b.version_id=r.current_version
    join provider_model_gate g on g.catalog_id=b.catalog_id
    join accounts ac on ac.id=r.account_id
    join provider_credentials cr on cr.id=b.credential_id
    join route_health rh on rh.version_id=r.current_version
    join purchase_accounts pa on pa.account_id=r.account_id
    join funding_pools fp on fp.id=pa.pool_id
    where r.state='active' and ch.enabled
      and g.state='enabled' and g.checked_at<=now() and g.valid_until>now() and not fp.paused
      and ac.enabled and cr.enabled and rh.breaker='closed'
      and rh.observed_at>=now()-interval '2 minutes' and rh.price_checked_at>=now()-interval '30 minutes'
      and (fp.external_until is null or fp.external_until>now())`

const ModelOnline = `exists(select from (` + OnlineRoutes + `) ready where ready.model_id=m.id)`

// Same tenant > group > public precedence as accept_order in 04_billing.sql.
const ModelSales = ` from models m join lateral (
    select s.price_id from sales_bindings s join tenants t on t.id=$1
    where s.model_id=m.id and s.plan='standard'
      and (s.tenant_id=t.id or s.group_id=t.group_id or (s.tenant_id is null and s.group_id is null))
    order by (s.tenant_id is not null) desc,(s.group_id is not null) desc limit 1
  ) sale on true join price_versions p on p.id=sale.price_id `

// ListedModels is the tenant's public catalog. Both overview and /v1/models
// pass the tenant ID as $1 and expose the same model IDs and availability.
const ListedModels = `select m.code,m.media,m.capabilities||p.terms as product,
    ` + ModelOnline + ` as available, case m.code when 'seedance-2.6' then 0
      when 'seedance-2.5' then 1 when 'happywan' then 2 else 3 end as display_order
    ` + ModelSales + `where m.enabled and m.listed`
