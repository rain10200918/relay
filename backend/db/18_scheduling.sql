-- 18 · 退避只改变下次可选时间，同租户就绪任务按原始提交时间排序。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE INDEX attempts_service_recent ON attempts(account_id,model_id,finished_at DESC)
 INCLUDE (sent_at,state) WHERE state IN ('succeeded','failed') AND sent_at IS NOT NULL;

CREATE TABLE dispatch_workers (
    worker_id text PRIMARY KEY CHECK (worker_id IN ('worker1','worker2')),
    seen_at timestamptz NOT NULL
);
CREATE TABLE dispatch_turn (
    group_key text PRIMARY KEY REFERENCES dispatch_groups(group_key),
    last_worker text REFERENCES dispatch_workers(worker_id),
    issued bigint NOT NULL DEFAULT 0,
    lead smallint NOT NULL DEFAULT 0 CHECK (lead BETWEEN -2 AND 2)
);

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
    WHERE x.group_key=p_group AND x.tenant_id=f.tenant_id AND x.due_at<=now_at
      AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
      AND least(t.queue_deadline,t.deadline)>now_at);
 UPDATE fair_clients SET deficit=CASE WHEN more THEN n ELSE 0 END WHERE group_key=p_group AND tenant_id=f.tenant_id;
 UPDATE dispatch_groups SET cursor_no=f.position,continuing=(win AND more AND n>0),
   round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END WHERE group_key=p_group;
 RETURN CASE WHEN win THEN q.task_id END;
END $$;

COMMIT;
