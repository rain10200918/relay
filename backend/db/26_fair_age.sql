-- 26 · One protected selection in four ordinary wins. No new permit, quota
-- or billing path. The two-retry cap and regular DRR cursor remain independent.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

ALTER TABLE dispatch_groups ADD COLUMN ordinary_phase smallint NOT NULL DEFAULT 0
  CHECK (ordinary_phase BETWEEN 0 AND 3);

-- due_at and enqueued_at both change on a retry. Index the original order
-- age within each group so postponing a ticket never makes it look younger.
ALTER TABLE dispatch_queue ADD COLUMN origin_at timestamptz;
UPDATE dispatch_queue q SET origin_at=t.created_at FROM tasks t WHERE t.id=q.task_id;
ALTER TABLE dispatch_queue ALTER COLUMN origin_at SET NOT NULL;
CREATE INDEX fair_oldest ON dispatch_queue(group_key,origin_at,task_id)
 WHERE NOT failover AND work_units=1;
CREATE OR REPLACE FUNCTION mark_retry_lane() RETURNS trigger LANGUAGE plpgsql
 SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 NEW.failover:=NEW.work_units=1 AND priority_retry(NEW.task_id);
 NEW.origin_at:=(SELECT t.created_at FROM tasks t WHERE t.id=NEW.task_id);
 RETURN NEW;
END $$;

-- One tenant can belong to multiple dispatch groups. Attribute only an
-- actual pick, not a tenant's entire balance of unfinished orders. No prior
-- group can be inferred for pre-upgrade work that has already left its queue.
CREATE TABLE dispatch_owners (
 task_id uuid PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 group_key text NOT NULL REFERENCES dispatch_groups(group_key)
);
CREATE INDEX dispatch_owners_group ON dispatch_owners(group_key,task_id);
CREATE INDEX active_dispatch_tenant ON tasks(id) INCLUDE (tenant_id)
 WHERE status IN ('processing','confirming');

CREATE FUNCTION record_fair_pick(p_task uuid,p_group text) RETURNS uuid
 LANGUAGE plpgsql STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 INSERT INTO dispatch_owners AS o(task_id,group_key) VALUES(p_task,p_group)
 ON CONFLICT(task_id) DO UPDATE SET group_key=excluded.group_key
 WHERE o.group_key<>excluded.group_key;
 RETURN p_task;
END $$;
REVOKE ALL ON FUNCTION record_fair_pick(uuid,text) FROM PUBLIC;

-- Keep the existing terminal trigger and its lock order. A rolled-back
-- terminal transition retains the owner, just like its jobs and queue row.
CREATE OR REPLACE FUNCTION stop_order_work() RETURNS trigger
 LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 DELETE FROM dispatch_queue WHERE task_id=NEW.id;
 DELETE FROM dispatch_owners WHERE task_id=NEW.id;
 UPDATE jobs SET done_at=clock_timestamp() WHERE task_id=NEW.id AND done_at IS NULL
   AND kind IN ('schedule','prepare_inputs','transfer');
 RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION pick_fair(p_group text) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE g dispatch_groups%ROWTYPE; f fair_clients%ROWTYPE; q dispatch_queue%ROWTYPE;
 n bigint; same boolean; win boolean; more boolean; now_at timestamptz; dominant uuid;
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
     RETURN record_fair_pick(q.task_id,p_group);
   END IF;
 END IF;
 IF g.recovery_run>0 THEN
   UPDATE dispatch_groups SET recovery_run=0 WHERE group_key=p_group;
 END IF;
 -- One protected slot per four ordinary tickets; it does not advance or
 -- consume DRR credit. A burst of rejections still cannot skip the two-retry
 -- limit. A future, expired, canceled or locked job never qualifies.
 IF g.ordinary_phase=3 THEN
   -- Read at most 10,001 of this group's nonterminal owners. Above 10,000
   -- do not infer dominance from a truncated sample: age and DRR still apply.
   WITH owned AS MATERIALIZED (
     SELECT task_id FROM dispatch_owners WHERE group_key=p_group LIMIT 10001
   ), counts AS (
     SELECT t.tenant_id,count(*) n
     FROM owned o JOIN tasks t ON t.id=o.task_id
     WHERE t.status IN ('processing','confirming')
       AND (SELECT count(*) FROM owned)<=10000
     GROUP BY t.tenant_id
   )
   SELECT tenant_id INTO dominant
   FROM (SELECT tenant_id,counts.n,sum(counts.n) OVER () total FROM counts) shares
   WHERE shares.n*2>total;

   -- Bounded age sample, plus two small index ranges on either side of a
   -- dominant tenant. A single large backlog cannot hide all its peers
   -- behind the first 96 rows. If none qualifies, borrow the slot for DRR.
   WITH heads AS MATERIALIZED (
     (SELECT task_id FROM dispatch_queue WHERE group_key=p_group
        AND NOT failover AND work_units=1
        AND origin_at<=CASE WHEN dominant IS NULL THEN now_at-interval '30 seconds' ELSE now_at END
      ORDER BY origin_at,task_id LIMIT 96)
     UNION
     (SELECT task_id FROM dispatch_queue WHERE group_key=p_group AND tenant_id<dominant
      ORDER BY tenant_id DESC,due_at DESC,enqueued_at DESC,task_id DESC LIMIT 16)
     UNION
     (SELECT task_id FROM dispatch_queue WHERE group_key=p_group AND tenant_id>dominant
      ORDER BY tenant_id,due_at,enqueued_at,task_id LIMIT 16)
   )
   SELECT x.task_id INTO q.task_id
   FROM heads h JOIN dispatch_queue x ON x.task_id=h.task_id
   JOIN tasks t ON t.id=x.task_id
   WHERE x.group_key=p_group AND NOT x.failover AND x.work_units=1
     AND x.tenant_id IS DISTINCT FROM dominant AND x.due_at<=now_at
     AND (dominant IS NOT NULL OR t.created_at<=now_at-interval '30 seconds')
     AND t.status='queued' AND t.stage='waiting_route' AND t.cancel_requested_at IS NULL
     AND least(t.queue_deadline,t.deadline)>now_at
   ORDER BY t.created_at,x.due_at,x.enqueued_at,x.task_id
   LIMIT 1 FOR UPDATE OF t,x SKIP LOCKED;
   IF FOUND THEN
     DELETE FROM dispatch_queue WHERE task_id=q.task_id;
     UPDATE dispatch_groups SET ordinary_phase=0 WHERE group_key=p_group;
     RETURN record_fair_pick(q.task_id,p_group);
   END IF;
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
   ordinary_phase=CASE WHEN win THEN (g.ordinary_phase+1)%4 ELSE g.ordinary_phase END,
   round_no=round_no+CASE WHEN NOT same AND f.position<=g.cursor_no THEN 1 ELSE 0 END WHERE group_key=p_group;
 RETURN CASE WHEN win THEN record_fair_pick(q.task_id,p_group) END;
END $$;

COMMIT;
