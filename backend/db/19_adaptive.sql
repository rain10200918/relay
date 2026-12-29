-- 19 · 同账户多 Key 查单、历史分位数、429 冷却。保留旧版双参数查单入口。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- 以发送到成功回执的可观测耗时为准，不使用用户排队、交付或失败耗时。
-- 借助 18 的 account_id + model_id + finished_at 索引，先限制各 Key，再取全账户最近 128 条。
CREATE OR REPLACE FUNCTION poll_forecast(p_scope uuid,p_model uuid)
RETURNS TABLE(p50 bigint,p90 bigint,p95 bigint,samples int)
LANGUAGE sql STABLE SET search_path=pg_catalog,relay,pg_temp AS $$
 WITH recent AS (
   SELECT greatest(1,ceil(extract(epoch FROM h.finished_at-h.sent_at))::bigint) AS seconds
   FROM provider_credentials c
   CROSS JOIN LATERAL (
     SELECT a.sent_at,a.finished_at FROM attempts a
     WHERE a.account_id=c.account_id AND a.model_id=p_model AND a.state='succeeded'
       AND a.sent_at IS NOT NULL AND a.finished_at>=a.sent_at
       AND a.finished_at>=statement_timestamp()-interval '24 hours'
     ORDER BY a.finished_at DESC LIMIT 128
   ) h
   WHERE c.scope_id=p_scope ORDER BY h.finished_at DESC LIMIT 128
 ), stats AS (
   SELECT percentile_disc(ARRAY[0.50,0.90,0.95]) WITHIN GROUP (ORDER BY seconds) AS q,
          count(*)::int AS n FROM recent
 )
 SELECT coalesce(q[1],0),coalesce(q[2],0),coalesce(q[3],0),n FROM stats;
$$;

-- 一次租约覆盖 Redis 许可、8 秒 HTTP、冷却存储和 4 秒的提交期限。
CREATE OR REPLACE FUNCTION claim_poll(p_scope uuid,p_worker text,p_credential uuid)
RETURNS TABLE(attempt_id uuid,credential_id uuid,upstream_id text,fence bigint,lease_until timestamptz)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE ts timestamptz:=clock_timestamp();
BEGIN
 IF p_scope IS NULL OR nullif(btrim(p_worker),'') IS NULL THEN RAISE EXCEPTION 'missing poll owner'; END IF;
 RETURN QUERY
 WITH picked AS (
   SELECT j.id,c.id AS cid,a.upstream_id AS ext
   FROM provider_credentials c JOIN accounts ac ON ac.id=c.account_id
   JOIN provider_bindings b ON b.scope_id=c.scope_id AND b.credential_id=c.id
   JOIN attempts a ON a.account_id=c.account_id AND a.version_id=b.version_id JOIN tasks t ON t.id=a.task_id
   JOIN dispatch_tickets x ON x.attempt_id=a.id
   JOIN jobs j ON j.attempt_id=a.id AND j.dedup_key='verify:'||a.id
   WHERE c.scope_id=p_scope AND (p_credential IS NULL OR c.id=p_credential) AND c.enabled AND ac.enabled
    AND a.state IN ('unknown','accepted','running') AND a.upstream_id IS NOT NULL
    AND x.consumed_at IS NOT NULL AND x.revoked_at IS NULL
    AND a.next_poll_at<=ts AND j.kind='verify' AND j.done_at IS NULL AND j.due_at<=ts
    AND (j.lease_until IS NULL OR j.lease_until<=ts)
    AND NOT EXISTS (SELECT FROM poll_cooldowns d WHERE d.scope_id=p_scope AND d.blocked_until>ts)
   -- 有限提前量，积压普通任务会越过新来的高优先级任务。
   ORDER BY greatest(a.next_poll_at,j.due_at) -
     CASE WHEN a.state='unknown' THEN interval '5 seconds'
          WHEN t.terminal_at IS NULL AND t.deadline<=ts+interval '60 seconds' THEN interval '3 seconds'
          ELSE interval '0 seconds' END,j.id
   LIMIT 1 FOR UPDATE OF j SKIP LOCKED
 )
 UPDATE jobs j SET owner=p_worker,lease_until=clock_timestamp()+interval '15 seconds',
    fence=j.fence+1,tries=j.tries+1
 FROM picked p WHERE j.id=p.id
 RETURNING j.attempt_id,p.cid,p.ext,j.fence,j.lease_until;
END $$;

CREATE OR REPLACE FUNCTION claim_poll(p_scope uuid,p_worker text)
RETURNS TABLE(attempt_id uuid,credential_id uuid,upstream_id text,fence bigint,lease_until timestamptz)
LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT * FROM claim_poll(p_scope,p_worker,NULL::uuid);
$$;

-- 合法结果需显式携带原始证据引用与回显的 taskId。观测服务不能据查询错误改派。
-- defer=本地限流。limited=上游429。transient=超时/5xx。missing=404。invalid_key=401。
-- refunded 仅表示可信任务查询已明确终止。财务退款流水单独走 confirm_native。
CREATE OR REPLACE FUNCTION finish_poll(p_attempt uuid,p_worker text,p_fence bigint,p_outcome text,
 p_wait_ms bigint DEFAULT NULL,p_evidence text DEFAULT NULL,p_upstream text DEFAULT NULL)
RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; j jobs%ROWTYPE; t tasks%ROWTYPE; cred provider_credentials%ROWTYPE;
 ts timestamptz; due timestamptz; blocked timestamptz; result text; wait_ms bigint; jitter integer; err text;
BEGIN
 IF p_outcome IS NULL OR p_outcome NOT IN ('defer','limited','transient','missing','invalid_key',
   'unknown','accepted','running','failed','canceled','succeeded','refunded') OR
   nullif(btrim(p_worker),'') IS NULL OR p_fence IS NULL
 THEN RAISE EXCEPTION 'invalid poll result'; END IF;
 IF p_outcome IN ('defer','limited') AND (p_wait_ms IS NULL OR p_wait_ms<1)
 THEN RAISE EXCEPTION 'positive delay required'; END IF;
 -- Go time.Duration 最大可表达的完整毫秒数。越界不得截成短等待或产生加法溢出。
 IF p_outcome IN ('defer','limited') AND p_wait_ms>9223372036854
 THEN RAISE EXCEPTION 'poll delay exceeds duration range'; END IF;
 SELECT * INTO STRICT t FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 PERFORM 1 FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 SELECT * INTO STRICT j FROM jobs WHERE dedup_key='verify:'||a.id AND attempt_id=a.id AND kind='verify' FOR UPDATE;
 ts:=clock_timestamp();
 IF a.state NOT IN ('unknown','accepted','running') OR a.upstream_id IS NULL
    OR j.done_at IS NOT NULL OR j.owner IS DISTINCT FROM p_worker OR j.fence<>p_fence
    OR j.lease_until IS NULL OR j.lease_until<=ts OR j.due_at>ts OR a.next_poll_at>ts
 THEN RETURN 'stale'; END IF;
 SELECT * INTO STRICT cred FROM provider_credentials WHERE account_id=a.account_id;
 jitter:=floor(random()*500)::int;
 IF p_outcome IN ('defer','limited','transient','missing','invalid_key') THEN
   err:=p_outcome;
   wait_ms:=CASE p_outcome WHEN 'defer' THEN greatest(p_wait_ms,100)
             WHEN 'limited' THEN p_wait_ms WHEN 'transient' THEN 15000
             WHEN 'missing' THEN 30000 ELSE 60000 END;
   IF p_outcome='limited' THEN
     INSERT INTO poll_cooldowns AS d(scope_id,blocked_until)
       VALUES(cred.scope_id,ts+(p_wait_ms/1000)*interval '1 second'+(p_wait_ms%1000)*interval '1 millisecond')
       ON CONFLICT(scope_id) DO UPDATE SET blocked_until=greatest(d.blocked_until,excluded.blocked_until),
        updated_at=clock_timestamp() RETURNING blocked_until INTO blocked;
   END IF;
   IF p_outcome IN ('missing','invalid_key') THEN
     INSERT INTO exception_cases(task_id,attempt_id,reason,risk_mu,owner,next_at,deadline,evidence_ref)
      VALUES(t.id,a.id,'poll_'||p_outcome,a.estimate_mu,'provider_ops',ts,
       least(ts+interval '15 minutes',t.confirmation_due_at),p_evidence)
      ON CONFLICT DO NOTHING;
   END IF;
 ELSE
   IF p_upstream IS DISTINCT FROM a.upstream_id THEN RAISE EXCEPTION 'wrong poll identity'; END IF;
   IF p_outcome='refunded' THEN
     IF nullif(btrim(p_evidence),'') IS NULL THEN RAISE EXCEPTION 'missing refund terminal evidence'; END IF;
     -- 已确认原任务终止，执行按未交付失败收敛。保留原事件和工单，不从状态猜测财务净额。
     result:=converge_dispatch(a.id,'poll:refunded:'||a.id||':'||p_fence,'failed',p_evidence,p_upstream,false);
     IF result<>'failed' THEN RAISE EXCEPTION 'refund terminal conflict'; END IF;
     -- 05 对未确认账单已登记 reconcile；原费用若已确认，则补登核对可能出现的后续冲正。
     INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
       VALUES(t.id,a.id,'reconcile','reconcile:'||a.id,ts)
       ON CONFLICT(dedup_key) DO UPDATE SET done_at=NULL,due_at=excluded.due_at,
          owner=NULL,lease_until=NULL,fence=jobs.fence+1 WHERE jobs.done_at IS NOT NULL;
     INSERT INTO exception_cases(task_id,attempt_id,reason,risk_mu,owner,next_at,deadline,evidence_ref)
       VALUES(t.id,a.id,'poll_refunded',a.estimate_mu,'provider_finance',ts,
        least(ts+interval '15 minutes',t.confirmation_due_at),p_evidence)
       ON CONFLICT DO NOTHING;
     RETURN 'refunded';
   END IF;
   result:=converge_dispatch(a.id,'poll:'||a.id||':'||p_fence,p_outcome,p_evidence,p_upstream,false);
   IF result IN ('succeeded','failed','canceled') THEN RETURN result; END IF;
   wait_ms:=CASE WHEN result='unknown' OR (t.terminal_at IS NULL AND t.deadline<=ts+interval '60 seconds')
           THEN 10000 WHEN result='running' THEN 12000 ELSE 14500 END;
 END IF;
 -- 旧状态不会覆盖新回执。非终态统一改写 verify 与 attempt 的时间，防止恢复扫描提前唤醒。
 due:=greatest(blocked,clock_timestamp()+(wait_ms/1000)*interval '1 second'+(wait_ms%1000+jitter)*interval '1 millisecond');
 UPDATE attempts SET next_poll_at=due WHERE id=a.id;
 UPDATE jobs SET due_at=due,lease_until=NULL,owner=NULL,last_error=err WHERE id=j.id;
 RETURN coalesce(result,'deferred');
END $$;
REVOKE EXECUTE ON FUNCTION poll_forecast(uuid,uuid),claim_poll(uuid,text,uuid),
 claim_poll(uuid,text),finish_poll(uuid,text,bigint,text,bigint,text,text) FROM PUBLIC;
COMMIT;
