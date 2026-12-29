-- 本地压测，只读。整库核账与单场指标来自同一个快照。
-- psql -XAt -v ON_ERROR_STOP=1 [-v since=2026-01-02T12:00:00Z] [-v until=...] -f scripts/bench_audit.sql
-- [since,until) 按任务创建时间选单，包含这些任务稍后发生的查单和交付。
-- global 始终检查整库。金额单位为微元。时间取数据库事件，HTTP 延迟另看客户端。
\set QUIET 1
\if :{?since}
\else
\set since '-infinity'
\endif
\if :{?until}
\else
\set until 'infinity'
\endif
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path=pg_catalog,relay;
SET LOCAL timezone='UTC';
WITH
selected AS (
 SELECT id, created_at, (quote->>'quoted_at')::timestamptz quoted_at, terminal_at, status, error_code
 FROM tasks WHERE created_at>=:'since'::timestamptz AND created_at<:'until'::timestamptz
),
accepted AS (
 SELECT aggregate_id,count(*) n,min(published_at) published_at
 FROM outbox WHERE event_type='task.accepted' GROUP BY aggregate_id
),
selected_attempts AS (
 SELECT a.id, a.task_id, a.state, a.sent_at, a.finished_at, v.upstream_model, h.net_mu, h.state AS bill
 FROM attempts a JOIN selected s ON s.id=a.task_id JOIN route_versions v ON v.id=a.version_id
 LEFT JOIN funding_holds h ON h.attempt_id=a.id
),
-- reserved_at 默认 now()，可能早于锁等待。按许可消费到释放的半开区间计算已派发占位。
-- 并发按桶分别计算，不累加账户桶与密钥桶。window 只含本场，global 含跨场重叠。
slot_edges AS (
 SELECT r.bucket_id, e.at, e.delta, (s.id IS NOT NULL) AS chosen
 FROM reservations r JOIN dispatch_tickets d USING(attempt_id)
 LEFT JOIN selected_attempts s ON s.id=r.attempt_id
 CROSS JOIN LATERAL (VALUES (d.consumed_at,r.units),(r.released_at,-r.units)) e(at,delta)
 WHERE d.consumed_at IS NOT NULL AND e.at IS NOT NULL
),
concurrency AS (
 SELECT bucket_id,
   sum(sum(delta)) OVER w AS active,
   sum(sum(CASE WHEN chosen THEN delta ELSE 0 END)) OVER w AS active_selected
 FROM slot_edges GROUP BY bucket_id,at WINDOW w AS (PARTITION BY bucket_id ORDER BY at)
),
peaks AS (
 SELECT b.code,b.occupied,b.max_active,coalesce(max(c.active),0) AS peak,
        coalesce(max(c.active_selected),0) AS selected_peak
 FROM quota_buckets b LEFT JOIN concurrency c ON c.bucket_id=b.id GROUP BY b.id
),
attempt_totals AS (
 SELECT task_id,min(sent_at) first_send,max(finished_at) FILTER(WHERE state='succeeded') upstream_success
 FROM selected_attempts GROUP BY task_id
),
durations AS (
 SELECT d.phase, extract(epoch FROM d.elapsed)*1000 AS ms
 FROM selected s LEFT JOIN attempt_totals a ON a.task_id=s.id
 LEFT JOIN accepted o ON o.aggregate_id=s.id
 LEFT JOIN holds h ON h.task_id=s.id
 CROSS JOIN LATERAL (VALUES
  ('begin_to_quote',s.quoted_at-s.created_at),
  ('quote_to_first_send',a.first_send-s.quoted_at),
  ('begin_to_publish',o.published_at-s.created_at),
  ('begin_to_first_send',a.first_send-s.created_at),
  ('success_to_capture',CASE WHEN s.status='succeeded' THEN h.closed_at-a.upstream_success END),
  ('begin_to_close',h.closed_at-s.created_at),
  ('begin_to_capture',CASE WHEN s.status='succeeded' THEN h.closed_at-s.created_at END)
 ) d(phase,elapsed) WHERE d.elapsed IS NOT NULL
 UNION ALL
 SELECT 'send_to_upstream_terminal',extract(epoch FROM (a.finished_at-a.sent_at))*1000
 FROM selected_attempts a WHERE a.sent_at IS NOT NULL AND a.finished_at IS NOT NULL
),
quantiles AS (
 SELECT phase,count(*) n,
   round((percentile_cont(.50) WITHIN GROUP(ORDER BY ms))::numeric,2) p50,
   round((percentile_cont(.95) WITHIN GROUP(ORDER BY ms))::numeric,2) p95,
   round((percentile_cont(.99) WITHIN GROUP(ORDER BY ms))::numeric,2) p99,
   round(max(ms),2) AS max
 FROM durations GROUP BY phase
),
run AS (
 SELECT count(*) orders,count(*) FILTER(WHERE s.terminal_at IS NULL) AS pending,
   min(s.created_at) first_order,max(s.created_at) last_order,max(h.closed_at) last_close,
   round(extract(epoch FROM max(h.closed_at)-min(s.created_at)),3) close_span_s,
   coalesce(sum(h.amount_mu),0) authorized_mu,coalesce(sum(h.captured_mu),0) captured_mu,
   coalesce(sum(h.amount_mu-h.captured_mu) FILTER(WHERE h.closed_at IS NOT NULL),0) released_mu,
   coalesce(sum(h.refunded_mu),0) refunded_mu,coalesce(sum(h.amount_mu) FILTER(WHERE h.state='open'),0) held_mu,
   count(o.published_at) accepted_published
 FROM selected s LEFT JOIN holds h ON s.id=h.task_id
 LEFT JOIN accepted o ON o.aggregate_id=s.id
),
routes_used AS (
 SELECT a.upstream_model,count(*) attempts,count(a.sent_at) sent,
  count(*) FILTER(WHERE a.state='succeeded') upstream_success,
  count(*) FILTER(WHERE a.bill='confirmed') confirmed,
  coalesce(sum(a.net_mu),0) purchase_mu
 FROM selected_attempts a GROUP BY a.upstream_model
),
event_counts AS (
 SELECT e.stage||'/'||e.code AS name,count(*) n FROM app_channel_events e
 JOIN selected_attempts a ON a.id=e.attempt_id GROUP BY 1
),
-- 每次查单领租约增加 tries；被限流延后、过期或进程中断的领取不一定留下上游事件。
work AS (
 SELECT count(*) FILTER(WHERE a.state='unknown') unknown,
  count(*) FILTER(WHERE a.state IN ('unknown','submitting') AND a.upstream_id IS NULL) without_id,
  coalesce(sum(j.tries),0) poll_claims,coalesce(sum(greatest(d.tries-1,0)),0) transfer_retries
 FROM selected_attempts s JOIN attempts a ON s.id=a.id
 LEFT JOIN jobs j ON j.attempt_id=a.id AND j.dedup_key='verify:'||a.id
 LEFT JOIN app_delivery d ON d.attempt_id=a.id
),
-- 以下全部为全库检查，不能通过窗口裁掉相邻场次的未结费用或重复流水。
ledger AS (
 SELECT task_id,count(*) FILTER(WHERE kind='hold') n_hold,
   count(*) FILTER(WHERE kind='capture') n_capture, count(*) FILTER(WHERE kind='release') n_release,
   sum(amount_mu) FILTER(WHERE kind='hold') authorized,
   coalesce(sum(amount_mu) FILTER(WHERE kind='capture'),0) charged,
   coalesce(sum(amount_mu) FILTER(WHERE kind='refund'),0) refunded,
   sum(delta_held_mu) held,sum(delta_available_mu) available
 FROM wallet_entries WHERE task_id IS NOT NULL GROUP BY task_id
),
history AS (
 SELECT seq,after_available_mu,after_held_mu,
   sum(delta_available_mu) OVER w available,sum(delta_held_mu) OVER w held,
   row_number() OVER w AS expected_seq
 FROM wallet_entries WINDOW w AS (PARTITION BY tenant_id ORDER BY seq)
),
customer_check AS (
 SELECT count(*) FILTER(WHERE h.task_id IS NULL OR l.n_hold IS DISTINCT FROM 1
    OR h.amount_mu IS DISTINCT FROM (t.quote->>'hold_mu')::bigint OR h.amount_mu>t.max_charge_mu
    OR l.authorized IS DISTINCT FROM h.amount_mu::numeric) bad_hold,
   count(*) FILTER(WHERE l.n_capture>1) multi_charge,
   count(*) FILTER(WHERE t.status='succeeded' AND l.n_capture IS DISTINCT FROM 1) missing_capture,
   count(*) FILTER(WHERE t.status<>'succeeded' AND l.n_capture>0) unexpected_capture,
   count(*) FILTER(WHERE t.status IN ('failed','canceled') AND l.n_release IS DISTINCT FROM 1) missing_release,
   count(*) FILTER(WHERE h.state IS DISTINCT FROM CASE WHEN t.status='succeeded' THEN 'captured'
      WHEN t.terminal_at IS NULL THEN 'open' ELSE 'released' END
    OR l.n_capture+l.n_release IS DISTINCT FROM (t.terminal_at IS NOT NULL)::int
    OR h.captured_mu IS DISTINCT FROM l.charged OR h.refunded_mu IS DISTINCT FROM l.refunded
    OR l.held IS DISTINCT FROM CASE WHEN t.terminal_at IS NULL THEN h.amount_mu ELSE 0 END
    OR l.available IS DISTINCT FROM l.refunded-l.charged-l.held) settlement_mismatch,
   count(*) FILTER(WHERE t.status='succeeded' AND (b.amount IS DISTINCT FROM h.captured_mu::numeric
      OR d.charged_mu IS DISTINCT FROM h.captured_mu)) sale_mismatch,
   count(*) FILTER(WHERE t.status='succeeded' AND (f.task_id IS NULL OR x.done_at IS NULL
      OR f.files IS DISTINCT FROM jsonb_array_length(d.outputs))) undelivered,
   count(*) FILTER(WHERE t.status<>'succeeded' AND (f.task_id IS NOT NULL OR d.task_id IS NOT NULL
      OR b.task_id IS NOT NULL)) unexpected_delivery
 FROM tasks t LEFT JOIN holds h ON h.task_id=t.id LEFT JOIN ledger l ON l.task_id=t.id
 LEFT JOIN (SELECT task_id,sum(amount_mu) amount FROM billing_lines GROUP BY task_id) b ON b.task_id=t.id
 LEFT JOIN delivery_evidence d ON d.task_id=t.id LEFT JOIN app_delivery x ON x.attempt_id=d.attempt_id
 LEFT JOIN (SELECT task_id,count(*) files FROM media_files WHERE purpose='output' AND state='ready'
            GROUP BY task_id) f ON f.task_id=t.id
),
procurement AS (
 SELECT count(*) FILTER(WHERE h.attempt_id IS NULL OR n.attempt_id IS NULL
      OR n.cap_mu IS DISTINCT FROM h.cap_mu) bad_funding_hold,
   count(*) FILTER(WHERE a.finished_at IS NOT NULL AND d.consumed_at IS NOT NULL
       AND h.state IS DISTINCT FROM 'confirmed') missing_bill,
   count(*) FILTER(WHERE h.state='confirmed' AND (h.net_mu IS DISTINCT FROM n.net_mu
       OR h.net_mu IS DISTINCT FROM p.amount OR h.net_mu IS DISTINCT FROM pf.amount
       OR p.rows IS DISTINCT FROM pf.rows OR ps.confirmed IS NOT TRUE
       OR h.net_mu IS DISTINCT FROM ps.target_mu OR h.revision IS DISTINCT FROM ps.revision)) purchase_mismatch,
   count(*) FILTER(WHERE n.over_mu OR n.over_native) over_budget,
   count(*) FILTER(WHERE d.attempt_id IS NULL OR a.sent_at IS DISTINCT FROM d.consumed_at
        OR (d.consumed_at IS NOT NULL AND (pr.attempt_id IS NULL OR env.attempt_id IS NULL))) bad_permit
 FROM attempts a LEFT JOIN funding_holds h ON h.attempt_id=a.id
 LEFT JOIN dispatch_tickets d ON d.attempt_id=a.id
 LEFT JOIN provider_requests pr ON pr.attempt_id=a.id LEFT JOIN app_envelope env ON env.attempt_id=a.id
 LEFT JOIN native_reconciliation n ON n.attempt_id=a.id
 LEFT JOIN purchase_scopes ps ON ps.attempt_id=a.id AND ps.scope='total'
 LEFT JOIN (SELECT attempt_id,sum(delta_mu) amount,count(*) AS rows FROM purchase_entries GROUP BY attempt_id) p
   ON p.attempt_id=a.id
 LEFT JOIN (SELECT attempt_id,sum(delta_mu) amount,count(*) AS rows FROM purchase_facts WHERE applied GROUP BY attempt_id) pf
   ON pf.attempt_id=a.id
),
dispatch_counts AS (
 SELECT a.task_id,count(*) attempts,count(d.consumed_at) consumed
 FROM attempts a LEFT JOIN dispatch_tickets d ON d.attempt_id=a.id GROUP BY a.task_id
),
scheduling AS (
 SELECT count(*) FILTER(WHERE dc.attempts>1) multi_attempt,
   count(*) FILTER(WHERE dc.consumed>1) multi_permit,
   count(*) FILTER(WHERE t.status='succeeded' AND dc.consumed IS DISTINCT FROM 1) success_without_one_permit,
   count(*) FILTER(WHERE o.aggregate_id IS NULL) missing_accepted_event,
   count(*) FILTER(WHERE o.n>1) multi_accepted_event,
   count(*) FILTER(WHERE o.published_at IS NULL) unpublished_accepted,
   count(*) FILTER(WHERE t.terminal_at IS NULL) pending_orders,
   count(*) FILTER(WHERE t.terminal_at IS NULL AND (t.deadline<=now() OR
        (t.status='queued' AND t.queue_deadline<=now()))) expired_pending
 FROM tasks t LEFT JOIN dispatch_counts dc ON dc.task_id=t.id
 LEFT JOIN accepted o ON o.aggregate_id=t.id
),
-- 核对已应用的采购凭据和逐笔流水。正常修订会有多行，不应误判为重复扣费。
purchase_journal AS (
 SELECT pf.fact_id,pe.id FROM (SELECT * FROM purchase_facts WHERE applied) pf
 FULL JOIN purchase_entries pe ON pe.attempt_id=pf.attempt_id AND pe.source_ref='fact:'||pf.fact_id
 WHERE pf.fact_id IS NULL OR pe.id IS NULL OR pe.delta_mu<>pf.delta_mu
)
SELECT jsonb_build_object(
 'snapshot',now(),
 'window',to_jsonb(run)||to_jsonb(work)||jsonb_build_object(
   'since',:'since'::timestamptz,'until',:'until'::timestamptz,
   'status',coalesce((SELECT jsonb_object_agg(status,n) FROM (SELECT status,count(*) n FROM selected GROUP BY status) b),'{}'),
   'errors',coalesce((SELECT jsonb_object_agg(error_code,n) FROM
      (SELECT error_code,count(*) n FROM selected WHERE error_code IS NOT NULL GROUP BY error_code) b),'{}'),
   'routes',coalesce((SELECT jsonb_agg(r ORDER BY upstream_model) FROM routes_used r),'[]'),
   'events',coalesce((SELECT jsonb_object_agg(name,n) FROM event_counts WHERE name IS NOT NULL),'{}'),
   'latency_ms',coalesce((SELECT jsonb_object_agg(phase,to_jsonb(q)-'phase') FROM quantiles q),'{}'),
   'sent_peak',coalesce((SELECT jsonb_object_agg(code,selected_peak) FROM peaks),'{}')
 ),
 'global',jsonb_build_object(
    'orders',(SELECT count(*) FROM tasks),
    'customer',to_jsonb(customer_check)||jsonb_build_object(
     'history_mismatch',(SELECT count(*) FROM history WHERE (seq,after_available_mu,after_held_mu)
        IS DISTINCT FROM (expected_seq,available,held)),
     'wallet_drift',(SELECT count(*) FROM wallet_drift),'pending_customer',(SELECT count(*) FROM holds WHERE state='open'),
     'available_mu',(SELECT sum(available_mu) FROM wallets),'held_mu',(SELECT sum(held_mu) FROM wallets)),
    'procurement',to_jsonb(procurement)||jsonb_build_object(
     'journal_mismatch',(SELECT count(*) FROM purchase_journal),
     'funding_drift',(SELECT count(*) FROM funding_drift),'pending_purchase',(SELECT count(*) FROM funding_holds WHERE state='open'),
     'spent_mu',(SELECT sum(spent_mu) FROM funding_pools),'held_mu',(SELECT sum(held_mu) FROM funding_pools)),
    'dispatch',to_jsonb(scheduling)||jsonb_build_object(
     'provider_replays',(SELECT count(*) FROM provider_replays),
     'missing_slots',(SELECT count(*) FROM attempts a JOIN route_limits rl ON rl.version_id=a.version_id
         LEFT JOIN reservations r ON r.attempt_id=a.id AND r.bucket_id=rl.bucket_id
         WHERE a.sent_at IS NOT NULL AND (r.attempt_id IS NULL OR (a.finished_at IS NULL)<>(r.released_at IS NULL))),
     'multi_submit_event',(SELECT count(*) FROM (SELECT attempt_id FROM app_channel_events WHERE stage='submit'
         GROUP BY attempt_id HAVING count(*)>1) t),
     'unknown_without_id',(SELECT count(*) FROM attempts WHERE state IN ('unknown','submitting') AND upstream_id IS NULL),
     'quota_drift',(SELECT count(*) FROM quota_drift),'admission_drift',(SELECT count(*) FROM admission_drift),
     'stranded',(SELECT count(*) FROM stranded_work),'queue',(SELECT count(*) FROM dispatch_queue),
     'slots',coalesce((SELECT jsonb_object_agg(code,to_jsonb(p)-'code'-'selected_peak') FROM peaks p),'{}'),
     'pending_jobs',coalesce((SELECT jsonb_object_agg(kind,n) FROM
         (SELECT kind,count(*) n FROM jobs WHERE done_at IS NULL GROUP BY kind) j),'{}'),
     'open_cases',coalesce((SELECT jsonb_object_agg(reason,n) FROM
         (SELECT reason,count(*) n FROM exception_cases WHERE closed_at IS NULL GROUP BY reason) x),'{}'))
 ))
FROM run,work,customer_check,procurement,scheduling;
COMMIT;
