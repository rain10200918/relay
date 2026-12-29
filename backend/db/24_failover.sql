-- 24 · Durable, bounded failover priority. Keep quotas shared across worker replicas.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

ALTER TABLE provider_scopes ADD COLUMN failover_slots smallint NOT NULL DEFAULT 3
 CHECK(failover_slots BETWEEN 0 AND 32);
ALTER TABLE dispatch_groups ADD COLUMN recovery_cursor bigint NOT NULL DEFAULT 0,
 ADD COLUMN recovery_run smallint NOT NULL DEFAULT 0 CHECK(recovery_run BETWEEN 0 AND 2);
ALTER TABLE dispatch_queue ADD COLUMN failover boolean NOT NULL DEFAULT false;
CREATE INDEX fair_retry_due ON dispatch_queue(group_key,due_at,tenant_id) WHERE failover;

-- The request, tenant and worker cannot select this lane. Check immutable evidence,
-- the current invoice and the consumed single-use ticket. Also recheck when ranking.
CREATE FUNCTION priority_retry(p_task uuid) RETURNS boolean
 LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT EXISTS (
   SELECT FROM attempts a JOIN dispatch_tickets d ON d.attempt_id=a.id
   JOIN dispatch_evidence e ON e.attempt_id=a.id AND e.event_key=d.terminal_event
   JOIN funding_holds h ON h.attempt_id=a.id
   WHERE a.task_id=p_task AND a.state='rejected' AND a.upstream_id IS NULL
     AND d.retryable AND d.consumed_at IS NOT NULL AND d.revoked_at IS NULL
     AND e.event_key='submit' AND e.outcome='rejected' AND e.retryable AND e.upstream_id IS NULL
     AND h.state='confirmed' AND h.net_mu=0 AND NOT EXISTS (
       SELECT FROM attempts x WHERE x.task_id=p_task AND x.id<>a.id AND x.state<>'voided'))
$$;

CREATE FUNCTION mark_retry_lane() RETURNS trigger LANGUAGE plpgsql
 SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 NEW.failover:=NEW.work_units=1 AND priority_retry(NEW.task_id);
 RETURN NEW;
END $$;
CREATE TRIGGER fair_retry_lane BEFORE INSERT ON dispatch_queue FOR EACH ROW EXECUTE FUNCTION mark_retry_lane();
UPDATE dispatch_queue SET failover=true WHERE work_units=1 AND priority_retry(task_id);

CREATE OR REPLACE FUNCTION pick_fair(p_group text) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE g dispatch_groups%ROWTYPE; f fair_clients%ROWTYPE; q dispatch_queue%ROWTYPE;
 n bigint; same boolean; win boolean; more boolean; now_at timestamptz;
BEGIN
 SELECT * INTO STRICT g FROM dispatch_groups WHERE group_key=p_group FOR NO KEY UPDATE;
 now_at:=clock_timestamp();
 -- Pay at most two one-unit retries before giving the ordinary DRR cursor a turn.
 -- Recovery has its own tenant cursor. Hot suppliers cannot pin the normal cursor.
 IF (g.recovery_run<2 OR NOT EXISTS (
      SELECT FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
      WHERE x.group_key=p_group AND NOT x.failover AND x.due_at<=now_at
        AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
        AND least(t.queue_deadline,t.deadline)>now_at))
 THEN
   SELECT x.task_id,c.position INTO q.task_id,f.position
   FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
   JOIN fair_clients c ON c.group_key=x.group_key AND c.tenant_id=x.tenant_id
   WHERE x.group_key=p_group AND x.failover AND x.due_at<=now_at
     AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
     AND least(t.queue_deadline,t.deadline)>now_at
   ORDER BY (c.position<=g.recovery_cursor),c.position,t.created_at,x.task_id
   LIMIT 1 FOR UPDATE OF t,x SKIP LOCKED;
   IF FOUND THEN
     DELETE FROM dispatch_queue WHERE task_id=q.task_id;
     UPDATE dispatch_groups SET recovery_cursor=f.position,recovery_run=least(2,g.recovery_run+1)
       WHERE group_key=p_group;
     RETURN q.task_id;
   END IF;
 END IF;
 IF g.recovery_run>0 THEN
   UPDATE dispatch_groups SET recovery_run=0 WHERE group_key=p_group;
 END IF;
 SELECT c.* INTO f FROM fair_clients c WHERE c.group_key=p_group
 AND EXISTS(SELECT FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
    WHERE x.group_key=p_group AND x.tenant_id=c.tenant_id AND x.due_at<=now_at AND NOT x.failover
      AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
      AND least(t.queue_deadline,t.deadline)>now_at)
 ORDER BY CASE WHEN g.continuing AND c.position=g.cursor_no THEN 0 WHEN c.position>g.cursor_no THEN 1 ELSE 2 END,c.position
 LIMIT 1 FOR NO KEY UPDATE OF c;
 IF NOT FOUND THEN
  IF g.continuing THEN UPDATE dispatch_groups SET continuing=false WHERE group_key=p_group; END IF;
  RETURN NULL;
 END IF;
 same:=g.continuing AND f.position=g.cursor_no;
 SELECT x.* INTO q FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
 WHERE x.group_key=p_group AND x.tenant_id=f.tenant_id AND x.due_at<=now_at AND NOT x.failover
   AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
   AND least(t.queue_deadline,t.deadline)>now_at
 ORDER BY t.created_at,x.due_at,x.enqueued_at,x.task_id LIMIT 1 FOR UPDATE OF t,x SKIP LOCKED;
 IF NOT FOUND THEN
  -- 候选可能全部被取消事务锁住，或在选出租户之后已离开队列。
  -- 与成功取票一样提交游标，让下一次取票从下一个租户开始。
  -- 保留该租户原有 deficit，既不发放新 quantum，也不扣减 work_units。
  UPDATE dispatch_groups SET cursor_no=f.position,continuing=false,
    round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END
  WHERE group_key=p_group;
  RETURN NULL;
 END IF;
 n:=least(g.credit_cap,f.deficit+CASE WHEN same THEN 0 ELSE f.quantum END);
 win:=n>=q.work_units;
 IF win THEN
  n:=n-q.work_units;
  DELETE FROM dispatch_queue WHERE task_id=q.task_id;
 END IF;
 more:=EXISTS(SELECT FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
    WHERE x.group_key=p_group AND x.tenant_id=f.tenant_id AND x.due_at<=now_at AND NOT x.failover
      AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
      AND least(t.queue_deadline,t.deadline)>now_at);
 UPDATE fair_clients SET deficit=CASE WHEN more THEN n ELSE 0 END WHERE group_key=p_group AND tenant_id=f.tenant_id;
 UPDATE dispatch_groups SET cursor_no=f.position,continuing=(win AND more AND n>0),
   round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END WHERE group_key=p_group;
 RETURN CASE WHEN win THEN q.task_id END;
END $$;

REVOKE ALL ON FUNCTION priority_retry(uuid),mark_retry_lane() FROM PUBLIC;
COMMIT;
