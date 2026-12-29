-- 14 · 固定资金池与名额锁序，取消和任务终结时原子出队。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

CREATE OR REPLACE FUNCTION change_slots(p_attempt uuid,p_acquire boolean) RETURNS boolean
LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE
 a attempts%ROWTYPE; b uuid; n int; c int:=0;
BEGIN
 IF p_acquire IS NULL THEN RAISE EXCEPTION 'operation required'; END IF;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 IF p_acquire THEN
  IF a.state<>'reserved' THEN RAISE EXCEPTION 'attempt not reserved'; END IF;
  IF EXISTS(SELECT 1 FROM reservations WHERE attempt_id=a.id) THEN RETURN false; END IF;
  PERFORM 1 FROM routes WHERE current_version=a.version_id AND state='active' FOR SHARE;
  IF NOT FOUND THEN RAISE EXCEPTION 'route changed or unavailable'; END IF;
  FOR b IN SELECT bucket_id FROM route_limits WHERE version_id=a.version_id ORDER BY bucket_id LOOP
   UPDATE quota_buckets SET occupied=occupied+1 WHERE id=b AND occupied<max_active;
   IF NOT FOUND THEN RAISE EXCEPTION 'quota exhausted: %',b; END IF;
   INSERT INTO reservations(attempt_id,bucket_id) VALUES(a.id,b);
   c:=c+1;
  END LOOP;
  IF c=0 THEN RAISE EXCEPTION 'no quota buckets'; END IF;
 ELSE
  IF a.state NOT IN ('rejected','failed','succeeded','canceled','voided')
    THEN RAISE EXCEPTION 'cannot free in-flight quota'; END IF;
  -- reserve_dispatch 与 dispatch_void 已先更新资金池。回执事务还会在归还名额后
  -- confirm_native，须在此先取相同的池锁，不能持有 quota_buckets 再等待资金池。
  PERFORM 1 FROM funding_holds h JOIN funding_pools p ON p.id=h.pool_id
   WHERE h.attempt_id=a.id FOR NO KEY UPDATE OF p;
  IF NOT FOUND THEN RAISE EXCEPTION 'missing funding reservation'; END IF;
  FOR b IN SELECT bucket_id FROM reservations WHERE attempt_id=a.id AND released_at IS NULL ORDER BY bucket_id LOOP
   UPDATE reservations SET released_at=clock_timestamp()
    WHERE attempt_id=a.id AND bucket_id=b AND released_at IS NULL RETURNING units INTO n;
   IF FOUND THEN
    UPDATE quota_buckets SET occupied=occupied-n WHERE id=b AND occupied>=n;
    IF NOT FOUND THEN RAISE EXCEPTION 'quota counter mismatch'; END IF;
    c:=c+1;
   END IF;
  END LOOP;
 END IF;
 RETURN c>0;
END $$;

-- 原触发器在任务首次进入终态时调用。保留上游查证和采购对账。
CREATE OR REPLACE FUNCTION stop_order_work() RETURNS trigger
 LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 DELETE FROM dispatch_queue WHERE task_id=NEW.id;
 UPDATE jobs SET done_at=clock_timestamp() WHERE task_id=NEW.id AND done_at IS NULL
   AND kind IN ('schedule','prepare_inputs','transfer');
 RETURN NEW;
END $$;

-- 兼容升级时已经取消的历史任务，不改在途任务、许可和任何账务数据。
DELETE FROM dispatch_queue q USING tasks t WHERE t.id=q.task_id AND t.terminal_at IS NOT NULL;

-- 保留 12 中的组互斥、租户量子和差额累计。跳过无效任务与尚在取消事务中的行，
-- 取票时同时锁定任务和队列项，避免与持任务行锁的取消事务相互等待。
CREATE OR REPLACE FUNCTION pick_fair(p_group text) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE g dispatch_groups%ROWTYPE; f fair_clients%ROWTYPE; q dispatch_queue%ROWTYPE;
 n bigint; same boolean; win boolean; more boolean; now_at timestamptz;
BEGIN
 SELECT * INTO STRICT g FROM dispatch_groups WHERE group_key=p_group FOR NO KEY UPDATE;
 now_at:=clock_timestamp();
 SELECT c.* INTO f FROM fair_clients c WHERE c.group_key=p_group
 AND EXISTS(SELECT FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
    WHERE x.group_key=p_group AND x.tenant_id=c.tenant_id AND x.due_at<=now_at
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
 WHERE x.group_key=p_group AND x.tenant_id=f.tenant_id AND x.due_at<=now_at
   AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
   AND least(t.queue_deadline,t.deadline)>now_at
 ORDER BY x.due_at,x.enqueued_at,x.task_id LIMIT 1 FOR UPDATE OF t,x SKIP LOCKED;
 IF NOT FOUND THEN RETURN NULL; END IF;
 n:=least(g.credit_cap,f.deficit+CASE WHEN same THEN 0 ELSE f.quantum END);
 win:=n>=q.work_units;
 IF win THEN
  n:=n-q.work_units;
  DELETE FROM dispatch_queue WHERE task_id=q.task_id;
 END IF;
 more:=EXISTS(SELECT FROM dispatch_queue x JOIN tasks t ON t.id=x.task_id
    WHERE x.group_key=p_group AND x.tenant_id=f.tenant_id AND x.due_at<=now_at
      AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
      AND least(t.queue_deadline,t.deadline)>now_at);
 UPDATE fair_clients SET deficit=CASE WHEN more THEN n ELSE 0 END WHERE group_key=p_group AND tenant_id=f.tenant_id;
 UPDATE dispatch_groups SET cursor_no=f.position,continuing=(win AND more AND n>0),
   round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END WHERE group_key=p_group;
 RETURN CASE WHEN win THEN q.task_id END;
END $$;

COMMIT;
