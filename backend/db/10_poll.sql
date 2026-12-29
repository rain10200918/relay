-- V3.1 · 真实账户查单。先安装 01..09。只授予可信查证服务指定入口。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE TABLE poll_cooldowns (
 scope_id uuid PRIMARY KEY REFERENCES provider_scopes,
 blocked_until timestamptz NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX poll_by_key ON attempts(account_id,next_poll_at,id)
 WHERE state IN ('unknown','accepted','running');
-- 理论预算，只给配置和预检使用。最终硬约束靠共享并发桶和出口滚动窗。
CREATE FUNCTION poll_capacity(p_keys int,p_interval_s int DEFAULT 15,p_reserve_bps int DEFAULT 2000)
RETURNS int LANGUAGE plpgsql IMMUTABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF p_keys<0 OR p_interval_s NOT BETWEEN 5 AND 3600 OR p_reserve_bps NOT BETWEEN 0 AND 10000
 THEN RAISE EXCEPTION 'invalid capacity'; END IF;
 RETURN floor(least(120::bigint,60::bigint*p_keys)*p_interval_s*(10000-p_reserve_bps)/600000.0)::int;
END $$;
CREATE VIEW poll_pressure AS
 SELECT c.scope_id,c.id AS credential_id,c.enabled,d.blocked_until,
   count(a.id) AS in_flight,
   count(a.id) FILTER(WHERE a.state IN ('accepted','running','unknown') AND a.upstream_id IS NULL) AS without_id,
   count(a.id) FILTER(WHERE a.next_poll_at<=statement_timestamp() AND a.upstream_id IS NOT NULL) AS due_count,
   min(a.next_poll_at) FILTER(WHERE a.upstream_id IS NOT NULL AND a.next_poll_at<=statement_timestamp()) AS oldest_due
 FROM provider_credentials c LEFT JOIN poll_cooldowns d ON d.scope_id=c.scope_id
 LEFT JOIN provider_bindings b ON b.scope_id=c.scope_id AND b.credential_id=c.id
 LEFT JOIN attempts a ON a.version_id=b.version_id AND a.account_id=c.account_id AND a.state IN ('reserved','submitting','unknown','accepted','running')
 GROUP BY c.scope_id,c.id,c.enabled,d.blocked_until;

-- 认领时仅锁 jobs，一次一个短事务。受理未知且无上游号的记录归人工核查或受控恢复。
CREATE FUNCTION claim_poll(p_scope uuid,p_worker text)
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
   WHERE c.scope_id=p_scope AND c.enabled AND ac.enabled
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
 UPDATE jobs j SET owner=p_worker,lease_until=clock_timestamp()+interval '12 seconds',
    fence=j.fence+1,tries=j.tries+1
 FROM picked p WHERE j.id=p.id
 RETURNING j.attempt_id,p.cid,p.ext,j.fence,j.lease_until;
END $$;

-- 合法结果需显式携带原始证据引用与回显的 taskId。观测服务不能据查询错误改派。
-- defer=本地限流。limited=上游429。transient=超时/5xx。missing=404。invalid_key=401。
-- refunded 仅表示可信任务查询已明确终止。财务退款流水单独走 confirm_native。
CREATE FUNCTION finish_poll(p_attempt uuid,p_worker text,p_fence bigint,p_outcome text,
 p_wait_ms bigint DEFAULT NULL,p_evidence text DEFAULT NULL,p_upstream text DEFAULT NULL)
RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; j jobs%ROWTYPE; t tasks%ROWTYPE; cred provider_credentials%ROWTYPE;
 ts timestamptz; due timestamptz; result text; wait_ms bigint; jitter integer; err text;
BEGIN
 IF p_outcome IS NULL OR p_outcome NOT IN ('defer','limited','transient','missing','invalid_key',
   'unknown','accepted','running','failed','canceled','succeeded','refunded') OR
   nullif(btrim(p_worker),'') IS NULL OR p_fence IS NULL
 THEN RAISE EXCEPTION 'invalid poll result'; END IF;
 IF p_outcome IN ('defer','limited') AND (p_wait_ms IS NULL OR p_wait_ms<1)
 THEN RAISE EXCEPTION 'positive delay required'; END IF;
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
       VALUES(cred.scope_id,ts+p_wait_ms*interval '1 millisecond')
       ON CONFLICT(scope_id) DO UPDATE SET blocked_until=greatest(d.blocked_until,excluded.blocked_until),
        updated_at=clock_timestamp();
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
 due:=clock_timestamp()+(wait_ms+jitter)*interval '1 millisecond';
 UPDATE attempts SET next_poll_at=due WHERE id=a.id;
 UPDATE jobs SET due_at=due,lease_until=NULL,owner=NULL,last_error=err WHERE id=j.id;
 RETURN coalesce(result,'deferred');
END $$;
REVOKE ALL ON TABLE poll_cooldowns,poll_pressure FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION poll_capacity(int,int,int),claim_poll(uuid,text),
 finish_poll(uuid,text,bigint,text,bigint,text,text) FROM PUBLIC;
COMMIT;
