-- 取票只更新 deficit。允许新单入队的外键 KEY SHARE 与取票并行，避免
-- 受理持有 tenants、取票持有 fair_clients 后各自等待另一行。组游标仍互斥。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE OR REPLACE FUNCTION pick_fair(p_group text) RETURNS uuid LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE g dispatch_groups%ROWTYPE; f fair_clients%ROWTYPE; q dispatch_queue%ROWTYPE;
 n bigint; same boolean; win boolean; more boolean; now_at timestamptz;
BEGIN
 SELECT * INTO STRICT g FROM dispatch_groups WHERE group_key=p_group FOR UPDATE;
 now_at:=clock_timestamp();
 SELECT c.* INTO f FROM fair_clients c WHERE c.group_key=p_group
 AND EXISTS(SELECT FROM dispatch_queue x WHERE x.group_key=p_group AND x.tenant_id=c.tenant_id AND x.due_at<=now_at)
 ORDER BY CASE WHEN g.continuing AND c.position=g.cursor_no THEN 0 WHEN c.position>g.cursor_no THEN 1 ELSE 2 END,c.position
 LIMIT 1 FOR NO KEY UPDATE OF c;
 IF NOT FOUND THEN
  UPDATE dispatch_groups SET continuing=false WHERE group_key=p_group;
  RETURN NULL;
 END IF;
 same:=g.continuing AND f.position=g.cursor_no;
 SELECT * INTO q FROM dispatch_queue WHERE group_key=p_group AND tenant_id=f.tenant_id AND due_at<=now_at
  ORDER BY due_at,enqueued_at,task_id LIMIT 1 FOR UPDATE;
 IF NOT FOUND THEN RETURN NULL; END IF;
 IF NOT EXISTS(SELECT FROM tasks WHERE id=q.task_id AND status='queued' AND stage='waiting_route'
   AND cancel_requested_at IS NULL AND least(queue_deadline,deadline)>now_at) THEN
   DELETE FROM dispatch_queue WHERE task_id=q.task_id;
   RETURN NULL;
 END IF;
 n:=least(g.credit_cap,f.deficit+CASE WHEN same THEN 0 ELSE f.quantum END);
 win:=n>=q.work_units;
 IF win THEN
  n:=n-q.work_units;
  DELETE FROM dispatch_queue WHERE task_id=q.task_id;
 END IF;
 more:=EXISTS(SELECT FROM dispatch_queue WHERE group_key=p_group AND tenant_id=f.tenant_id AND due_at<=now_at);
 UPDATE fair_clients SET deficit=CASE WHEN more THEN n ELSE 0 END WHERE group_key=p_group AND tenant_id=f.tenant_id;
 UPDATE dispatch_groups SET cursor_no=f.position,continuing=(win AND more AND n>0),
   round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END WHERE group_key=p_group;
 RETURN CASE WHEN win THEN q.task_id END;
END $$;

COMMIT;
