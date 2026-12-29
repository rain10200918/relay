-- Read-only, single-statement snapshot. Expected charges come from the lab definition and
-- requested duration, independent of preview_native, sale_breakdown and their stored results.
WITH fixture AS (SELECT %s::jsonb AS config),
rates AS (
 SELECT x->>'code' AS code, (x->>'limit')::int AS capacity,
        (x->>'second')::numeric AS per_second,(x->>'fixed')::numeric AS fixed
 FROM fixture CROSS JOIN LATERAL jsonb_array_elements(config->'stations') x
),
identities AS (
 SELECT x->>'name' AS name,decode(x->>'digest','hex') AS digest
 FROM fixture CROSS JOIN LATERAL jsonb_array_elements(config->'tenants') x
),
site AS (
 SELECT rates.code,capacity,per_second,fixed,a.id AS acct,cr.scope_id,cr.id AS credential,
        s.shared_pool,s.scope_bucket,cr.key_bucket,q1.max_active AS scope_cap,q2.max_active AS key_cap,
        q1.occupied AS scope_used,q2.occupied AS key_used,p.spent_mu,p.held_mu
 FROM rates LEFT JOIN channels ch USING(code)
 LEFT JOIN accounts a ON a.channel_id=ch.id
 LEFT JOIN provider_credentials cr ON cr.account_id=a.id
 LEFT JOIN provider_scopes s ON s.id=cr.scope_id
 LEFT JOIN funding_pools p ON p.id=s.shared_pool
 LEFT JOIN quota_buckets q1 ON q1.id=s.scope_bucket
 LEFT JOIN quota_buckets q2 ON q2.id=cr.key_bucket
),
contracts AS (
 SELECT s.code,m.model,
   v.upstream_model IS DISTINCT FROM m.model OR v.account_id IS DISTINCT FROM s.acct
   OR b.credential_id IS DISTINCT FROM s.credential OR b.scope_id IS DISTINCT FROM s.scope_id
   OR n.account_id IS DISTINCT FROM s.acct OR n.billing IS DISTINCT FROM m.billing
   OR (n.tiers->'720p'->>'unit')::numeric IS DISTINCT FROM m.unit
   OR (n.tiers->'720p_with_video'->>'unit')::numeric IS DISTINCT FROM m.unit
   OR (pc.entry->'resolutionPrices'->>'720p')::numeric IS DISTINCT FROM m.unit
   OR (pc.entry->>'priceBeans')::numeric IS DISTINCT FROM m.unit
   OR (fx.cost_mu,fx.units,fx.currency) IS DISTINCT FROM (1000000::bigint,100::numeric,'HAPPY_BEANS'::text)
   OR (SELECT count(*) FROM route_limits l WHERE l.version_id=v.id AND l.bucket_id IN (s.scope_bucket,s.key_bucket))<>2
   AS mismatch
 FROM site s CROSS JOIN LATERAL (VALUES ('SEEDANCE_26_V3','per_video',s.fixed),
       ('SEEDANCE_26_SECONDS','per_second',s.per_second)) m(model,billing,unit)
 LEFT JOIN routes r ON r.account_id=s.acct AND r.lane=m.model
 LEFT JOIN route_versions v ON v.id=r.current_version
 LEFT JOIN provider_bindings b ON b.version_id=v.id
 LEFT JOIN provider_catalog pc ON pc.id=b.catalog_id
 LEFT JOIN native_tariffs n ON n.price_id=v.price_id
 LEFT JOIN native_rates fx ON fx.id=n.rate_id
),
-- Count slots per independent bucket, using the half-open interval [permit consumed, release).
usage_edges AS (
 SELECT r.bucket_id,edge.stamp,sum(edge.delta) AS delta
 FROM reservations r JOIN dispatch_tickets d USING(attempt_id)
 CROSS JOIN LATERAL (VALUES (d.consumed_at,r.units),(r.released_at,-r.units)) edge(stamp,delta)
 WHERE d.consumed_at IS NOT NULL AND edge.stamp IS NOT NULL GROUP BY 1,2
),
peaks AS (
 SELECT bucket_id,max(active) AS peak FROM (
   SELECT bucket_id,sum(delta) OVER(PARTITION BY bucket_id ORDER BY stamp) AS active FROM usage_edges
 ) running GROUP BY 1
),
ledger AS (
 SELECT task_id,
   count(*) FILTER (WHERE kind='hold') AS freezes,
   count(*) FILTER (WHERE kind='release') AS releases,
   count(*) FILTER (WHERE kind='capture') AS captures,
   sum(amount_mu) FILTER (WHERE kind='hold') AS authorized_mu,
   coalesce(sum(amount_mu) FILTER (WHERE kind='capture'),0) AS captured_mu,
   coalesce(sum(delta_available_mu) FILTER (WHERE kind='release'),0) AS released_mu
 FROM wallet_entries WHERE task_id IS NOT NULL GROUP BY task_id
),
orders AS (
 SELECT t.id,t.tenant_id,t.status,t.error_code,t.terminal_at,t.created_at,t.sale_id,
   (t.params->>'duration')::int AS seconds,
   (t.params->>'duration')::bigint*500000 AS expected_hold,
   CASE WHEN t.status='succeeded' THEN (t.params->>'duration')::bigint*500000 ELSE 0 END expected_sale,
   n.name,k.key_digest IS DISTINCT FROM i.digest AS foreign_key_used,
   l.freezes,l.captures,l.releases,l.authorized_mu,l.captured_mu,l.released_mu,
   h.amount_mu AS hold_mu,h.captured_mu AS hold_capture,h.state AS hold_state,h.refunded_mu,
   d.charged_mu AS delivery_mu,
   (SELECT sum(amount_mu) FROM billing_lines bl WHERE bl.task_id=t.id AND bl.price_id=t.sale_id) sale_mu
 FROM tasks t JOIN tenants n ON n.id=t.tenant_id JOIN api_keys k ON k.id=t.key_id
 LEFT JOIN identities i ON i.name=n.name LEFT JOIN ledger l ON l.task_id=t.id
 LEFT JOIN holds h ON h.task_id=t.id LEFT JOIN delivery_evidence d ON d.task_id=t.id
),
facts AS (
 SELECT attempt_id,count(*) AS invoices,sum(debit) AS debit,sum(refund) AS refund,sum(net_mu) AS native_mu
 FROM native_facts WHERE kind='bill' GROUP BY attempt_id
),
events AS (
 SELECT attempt_id,count(*) FILTER(WHERE stage='submit') AS submissions,
   count(*) FILTER(WHERE stage='submit' AND code='unknown/RECONCILING') AS accepted_202,
   count(*) FILTER(WHERE stage='poll' AND code='limited/RATE_LIMITED') AS limited_429,
   count(*) FILTER(WHERE stage='poll' AND code='refunded/REFUNDED') AS refunds
 FROM app_channel_events GROUP BY attempt_id
),
buy_prices AS (
 SELECT a.id,a.task_id,a.sent_at,a.state,s.code,v.upstream_model AS model,o.seconds,
   a.provider_scope IS DISTINCT FROM 'provider/'||s.scope_id OR b.scope_id IS DISTINCT FROM s.scope_id
     OR b.credential_id IS DISTINCT FROM s.credential OR f.pool_id IS DISTINCT FROM s.shared_pool AS wrong_site,
   CASE v.upstream_model WHEN 'SEEDANCE_26_SECONDS' THEN s.per_second*o.seconds
     WHEN 'SEEDANCE_26_V3' THEN s.fixed END AS price_beans,
   least(s.per_second*o.seconds,s.fixed) AS best_beans,
   a.estimate_mu,q.cap_mu AS quote_mu,(q.detail->>'amount')::numeric AS quote_beans,
   f.cap_mu,f.state AS funding_state,f.net_mu AS purchase_mu,
   nf.invoices,nf.debit,nf.refund,nf.native_mu,
   (SELECT sum(delta_mu) FROM purchase_entries pe WHERE pe.attempt_id=a.id) AS journal_mu,
   e.submissions,e.accepted_202,e.limited_429,e.refunds,d.consumed_at
 FROM attempts a JOIN orders o ON o.id=a.task_id JOIN route_versions v ON v.id=a.version_id
 LEFT JOIN site s ON s.acct=a.account_id LEFT JOIN provider_bindings b ON b.version_id=a.version_id
 LEFT JOIN native_quotes q ON q.attempt_id=a.id LEFT JOIN funding_holds f ON f.attempt_id=a.id
 LEFT JOIN facts nf ON nf.attempt_id=a.id LEFT JOIN events e ON e.attempt_id=a.id
 LEFT JOIN dispatch_tickets d ON d.attempt_id=a.id
),
purchases AS (
 SELECT p.*,
   CASE WHEN state='succeeded' THEN round(price_beans*10000) ELSE 0 END AS expected_buy,
   wrong_site OR code IS NULL OR price_beans IS NULL
   OR quote_beans IS DISTINCT FROM price_beans OR cap_mu IS DISTINCT FROM ceil(price_beans*10000)
   OR quote_mu IS DISTINCT FROM cap_mu OR estimate_mu IS DISTINCT FROM cap_mu
   OR sent_at IS DISTINCT FROM consumed_at
   OR (consumed_at IS NOT NULL AND (
      submissions IS DISTINCT FROM 1 OR invoices IS DISTINCT FROM 1 OR funding_state IS DISTINCT FROM 'confirmed'
      OR debit IS DISTINCT FROM CASE WHEN state='succeeded' OR refunds>0 THEN price_beans ELSE 0 END
      OR refund IS DISTINCT FROM CASE WHEN refunds>0 THEN price_beans ELSE 0 END
      OR purchase_mu IS DISTINCT FROM CASE WHEN state='succeeded' THEN round(price_beans*10000) ELSE 0 END
      OR native_mu IS DISTINCT FROM purchase_mu OR journal_mu IS DISTINCT FROM purchase_mu
   )) AS bad_buy
 FROM buy_prices p
),
attempt_summary AS (
 SELECT task_id,count(consumed_at) AS permits,sum(purchase_mu) AS purchase_mu,sum(expected_buy) AS expected_buy,
   count(*) FILTER(WHERE state='succeeded') AS upstream_success,bool_or(bad_buy) AS bad_buy,
   min(sent_at) AS first_sent
 FROM purchases GROUP BY task_id
),
checked AS (
 SELECT o.*,coalesce(a.permits,0) AS permits,coalesce(a.purchase_mu,0) AS purchase_mu,
   coalesce(a.expected_buy,0) AS expected_buy,coalesce(a.bad_buy,false) AS bad_buy,
   a.permits>1 OR (o.status='succeeded' AND (a.permits IS DISTINCT FROM 1 OR a.upstream_success IS DISTINCT FROM 1))
      AS bad_dispatch,
   o.foreign_key_used OR expected_hold IS NULL OR freezes IS DISTINCT FROM 1
      OR authorized_mu IS DISTINCT FROM expected_hold OR hold_mu IS DISTINCT FROM expected_hold
      OR captured_mu IS DISTINCT FROM expected_sale OR hold_capture IS DISTINCT FROM expected_sale
      OR refunded_mu IS DISTINCT FROM 0
      OR hold_state IS DISTINCT FROM CASE WHEN status='succeeded' THEN 'captured' WHEN terminal_at IS NULL THEN 'open' ELSE 'released' END
      OR captures IS DISTINCT FROM (status='succeeded')::int
      OR releases IS DISTINCT FROM (status IN ('failed','canceled'))::int
      OR released_mu IS DISTINCT FROM CASE WHEN status IN ('failed','canceled') THEN expected_hold ELSE 0 END
      OR sale_mu IS DISTINCT FROM CASE WHEN status='succeeded' THEN expected_sale END
      OR delivery_mu IS DISTINCT FROM CASE WHEN status='succeeded' THEN expected_sale END AS bad_sale,
   round(extract(epoch FROM a.first_sent-o.created_at)*1000) AS queue_ms
 FROM orders o LEFT JOIN attempt_summary a ON o.id=a.task_id
),
by_tenant AS (
 SELECT n.name,count(c.id) AS orders,count(*) FILTER(WHERE c.status='succeeded') AS delivered,
   count(*) FILTER(WHERE c.status='failed') AS failed,count(*) FILTER(WHERE c.status='canceled') AS canceled,
   count(*) FILTER(WHERE c.id IS NOT NULL AND c.terminal_at IS NULL) AS pending,
   coalesce(sum(c.authorized_mu),0) AS authorized_mu,coalesce(sum(c.released_mu),0) AS released_mu,
   coalesce(sum(c.captured_mu),0) AS captured_mu,coalesce(sum(c.expected_sale),0) AS expected_capture_mu,
   coalesce(sum(c.purchase_mu),0) AS purchase_mu,coalesce(sum(c.expected_buy),0) AS expected_purchase_mu,
   w.available_mu,w.held_mu,10000000000-coalesce(sum(c.expected_sale),0)-w.available_mu-w.held_mu AS drift_mu,
   count(*) FILTER(WHERE c.bad_sale OR c.bad_buy OR c.bad_dispatch) AS errors,
   round(percentile_cont(0.95) WITHIN GROUP (ORDER BY c.queue_ms)) AS queue_p95_ms
 FROM tenants n JOIN wallets w ON w.tenant_id=n.id LEFT JOIN checked c ON c.tenant_id=n.id
 GROUP BY n.id,w.tenant_id
),
by_station AS (
 SELECT s.code,s.capacity AS "limit",s.per_second,s.fixed,s.scope_cap,s.key_cap,
   coalesce(sp.peak,0) AS scope_peak,coalesce(kp.peak,0) AS key_peak,s.scope_used,s.key_used,
   count(p.sent_at) AS sent,count(*) FILTER(WHERE o.status='succeeded' AND p.state='succeeded') AS delivered,
   count(*) FILTER(WHERE p.state IN ('rejected','failed')) AS failed,
   coalesce(sum(o.captured_mu) FILTER(WHERE p.state='succeeded'),0) AS captured_mu,
   coalesce(sum(p.purchase_mu),0) AS purchase_mu,coalesce(sum(p.expected_buy),0) AS expected_purchase_mu,
   coalesce(sum(p.accepted_202),0) AS accepted_202,coalesce(sum(p.limited_429),0) AS limited_429,
   coalesce(sum(p.refunds),0) AS refunds,s.held_mu,s.spent_mu,
   s.spent_mu-coalesce(sum(p.expected_buy),0) AS drift_mu
 FROM site s LEFT JOIN peaks sp ON sp.bucket_id=s.scope_bucket LEFT JOIN peaks kp ON kp.bucket_id=s.key_bucket
 LEFT JOIN purchases p ON p.code=s.code LEFT JOIN orders o ON o.id=p.task_id
 GROUP BY s.code,s.capacity,s.per_second,s.fixed,s.scope_cap,s.key_cap,s.scope_used,s.key_used,
          sp.peak,kp.peak,s.held_mu,s.spent_mu
),
by_route AS (
 SELECT p.code,p.model,p.seconds,p.price_beans,count(*) AS sent,
   count(*) FILTER(WHERE o.status='succeeded' AND p.state='succeeded') AS delivered,
   count(*) FILTER(WHERE p.state IN ('rejected','failed')) AS failed,
   coalesce(sum(o.captured_mu) FILTER(WHERE p.state='succeeded'),0) AS captured_mu,
   sum(p.purchase_mu) AS purchase_mu,sum(p.expected_buy) AS expected_purchase_mu
 FROM purchases p JOIN orders o ON o.id=p.task_id WHERE p.sent_at IS NOT NULL
 GROUP BY p.code,p.model,p.seconds,p.price_beans
),
totals AS (
 SELECT count(*) AS orders,count(*) FILTER(WHERE status='succeeded') AS delivered,
   count(*) FILTER(WHERE status='failed') AS failed,count(*) FILTER(WHERE status='canceled') AS canceled,
   count(*) FILTER(WHERE terminal_at IS NULL) AS pending,
   coalesce(sum(permits),0) AS sent,coalesce(sum(authorized_mu),0) AS authorized_mu,
   coalesce(sum(captured_mu),0) AS captured_mu,coalesce(sum(expected_sale),0) AS expected_capture_mu,
   coalesce(sum(released_mu),0) AS released_mu,coalesce(sum(purchase_mu),0) AS purchase_mu,
   coalesce(sum(expected_buy),0) AS expected_purchase_mu,
   count(*) FILTER(WHERE bad_sale OR bad_buy OR bad_dispatch) AS erroneous_orders
 FROM checked
),
mismatches AS (
 SELECT count(*) FILTER(WHERE bad_sale) AS sale_mismatch,count(*) FILTER(WHERE bad_buy) AS purchase_mismatch,
   count(*) FILTER(WHERE bad_dispatch) AS dispatch_mismatch,count(*) FILTER(WHERE captures>1) AS multi_charge,
   count(*) FILTER(WHERE status<>'succeeded' AND captured_mu>0) AS unexpected_capture,
   count(*) FILTER(WHERE foreign_key_used) AS foreign_key_used,count(*) FILTER(WHERE permits>1) AS multi_permit,
   (SELECT count(*) FROM identities i FULL JOIN tenants t USING(name)
      LEFT JOIN api_keys k ON k.tenant_id=t.id LEFT JOIN fair_clients c ON c.tenant_id=t.id AND c.group_key='main'
      WHERE k.key_digest IS DISTINCT FROM i.digest OR c.quantum IS DISTINCT FROM 1
         OR t.max_outstanding IS DISTINCT FROM 32) AS tenant_mismatch,
   (SELECT count(*)-least(count(DISTINCT acct),count(DISTINCT credential),count(DISTINCT scope_id),
         count(DISTINCT shared_pool),count(DISTINCT key_bucket),count(DISTINCT scope_bucket)) FROM site) AS shared_identity,
   (SELECT count(*) FROM contracts WHERE mismatch) AS route_contract_mismatch,
   (SELECT count(*) FROM purchases WHERE ceil(price_beans*10000)>ceil(best_beans*10000)) AS higher_local_cost,
   (SELECT count(*) FROM by_station WHERE scope_cap IS DISTINCT FROM "limit" OR key_cap IS DISTINCT FROM "limit"
      OR scope_peak>"limit" OR key_peak>"limit") AS quota_violation,
   (SELECT count(*) FROM by_tenant WHERE drift_mu IS DISTINCT FROM 0) AS customer_balance_mismatch,
   (SELECT count(*) FROM by_station WHERE drift_mu IS DISTINCT FROM 0) AS station_spend_mismatch,
   (SELECT count(*) FROM quota_drift) AS quota_drift,(SELECT count(*) FROM wallet_drift) AS wallet_drift,
   (SELECT count(*) FROM funding_drift) AS funding_drift,(SELECT count(*) FROM admission_drift) AS admission_drift
 FROM checked
)
SELECT jsonb_build_object('totals',to_jsonb(totals),'issues',to_jsonb(mismatches),
 'tenants',(SELECT jsonb_agg(to_jsonb(t) ORDER BY t.name) FROM by_tenant t),
 'stations',(SELECT jsonb_agg(to_jsonb(s) ORDER BY s.code) FROM by_station s),
 'routes',coalesce((SELECT jsonb_agg(to_jsonb(r) ORDER BY code,model,seconds) FROM by_route r),'[]'),
 'events',coalesce((SELECT jsonb_object_agg(event,n) FROM (
   SELECT stage||'/'||code AS event,count(*) AS n FROM app_channel_events GROUP BY 1) x),'{}'),
 'failures',coalesce((SELECT jsonb_object_agg(reason,n) FROM (
   SELECT coalesce(error_code,'unknown') AS reason,count(*) AS n FROM orders WHERE status='failed' GROUP BY 1) x),'{}'),
 'bad_orders',coalesce((SELECT jsonb_agg(to_jsonb(x)) FROM (
   SELECT id,name,status,bad_sale,bad_buy,bad_dispatch FROM checked WHERE bad_sale OR bad_buy OR bad_dispatch
   ORDER BY created_at LIMIT 30) x),'[]'))
FROM totals,mismatches
