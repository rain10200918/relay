-- 运行期的输入收口、公平队列、故障核查及账本水位。所有函数由可信内部服务调用。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE FUNCTION finish_inputs(p_task uuid) RETURNS void LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE t tasks%ROWTYPE;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task FOR UPDATE;
 IF t.status='queued' AND t.stage='waiting_route' THEN RETURN; END IF;
 IF t.status<>'queued' OR t.stage IS DISTINCT FROM 'preparing_inputs' OR t.cancel_requested_at IS NOT NULL
 OR least(t.input_deadline,t.queue_deadline,t.deadline)<=clock_timestamp()
 OR t.input_count<>(SELECT count(*) FROM task_inputs WHERE task_id=t.id AND released_at IS NULL)
 THEN RAISE EXCEPTION 'input phase incomplete or expired'; END IF;
 IF EXISTS (
  SELECT FROM task_inputs i LEFT JOIN LATERAL (SELECT t.params->'references'->(i.ordinal-1) AS ref) z ON true
  WHERE i.task_id=t.id AND (i.role IS DISTINCT FROM (z.ref->>'role') OR i.media_type IS DISTINCT FROM (z.ref->>'type')
  OR CASE WHEN z.ref ? 'file_id' THEN i.file_id IS DISTINCT FROM (z.ref->>'file_id')::uuid
    ELSE NOT EXISTS (SELECT FROM upload_requests u WHERE u.tenant_id=t.tenant_id AND u.file_id=i.file_id
     AND u.parent_task=t.id AND u.slot=i.ordinal AND u.ingest='inline' AND u.expected->>'url_digest'=z.ref->>'url_digest') END))
 THEN RAISE EXCEPTION 'order manifest mismatch'; END IF;
 PERFORM sale_breakdown(p_task,NULL);
 UPDATE tasks SET stage='waiting_route' WHERE id=p_task;
 UPDATE jobs SET done_at=clock_timestamp() WHERE task_id=t.id AND kind='prepare_inputs' AND done_at IS NULL;
 INSERT INTO jobs(task_id,kind,dedup_key,due_at) VALUES(t.id,'schedule','ready/'||t.id,clock_timestamp())
  ON CONFLICT(dedup_key) DO NOTHING;
END $$;

-- 每组一个持久化轮询游标。一次调用只看一个活跃租户，避免长循环锁住整个组。
CREATE TABLE dispatch_groups (
 group_key text PRIMARY KEY, cursor_no bigint NOT NULL DEFAULT 0, continuing boolean NOT NULL DEFAULT false,
 round_no bigint NOT NULL DEFAULT 0, credit_cap int NOT NULL CHECK(credit_cap BETWEEN 1 AND 1000000)
);
CREATE TABLE fair_clients (
 group_key text NOT NULL REFERENCES dispatch_groups, tenant_id uuid NOT NULL REFERENCES tenants,
 position bigint GENERATED ALWAYS AS IDENTITY, quantum int NOT NULL CHECK(quantum BETWEEN 1 AND 1000000),
 deficit bigint NOT NULL DEFAULT 0 CHECK(deficit>=0), PRIMARY KEY(group_key,tenant_id), UNIQUE(group_key,position)
);
CREATE TABLE dispatch_queue (
 task_id uuid PRIMARY KEY, group_key text NOT NULL, tenant_id uuid NOT NULL, due_at timestamptz NOT NULL,
 work_units int NOT NULL CHECK(work_units>0), enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id),
 FOREIGN KEY(group_key,tenant_id) REFERENCES fair_clients(group_key,tenant_id)
);
CREATE INDEX fair_due ON dispatch_queue(group_key,tenant_id,due_at,enqueued_at,task_id);
CREATE FUNCTION enqueue_fair(p_group text,p_task uuid,p_units int,p_due timestamptz) RETURNS boolean
 LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE t tasks%ROWTYPE;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task FOR SHARE;
 IF NOT EXISTS(SELECT FROM dispatch_groups WHERE group_key=p_group AND p_units BETWEEN 1 AND credit_cap)
 OR t.status<>'queued' OR t.stage IS DISTINCT FROM 'waiting_route' OR t.cancel_requested_at IS NOT NULL
 OR least(t.queue_deadline,t.deadline)<=clock_timestamp()
 THEN RAISE EXCEPTION 'ineligible queue entry'; END IF;
 INSERT INTO dispatch_queue(task_id,group_key,tenant_id,due_at,work_units)
 VALUES(t.id,p_group,t.tenant_id,p_due,p_units) ON CONFLICT(task_id) DO NOTHING;
 RETURN FOUND;
END $$;
-- SELECT pick_fair(...) 与 reserve_dispatch 同一短事务。无合格任务返回 NULL 仍要提交轮转进度。
-- 找不到候选应回滚取票事务，另将该任务 due_at 延后。不得在组锁中等待网络。
CREATE FUNCTION pick_fair(p_group text) RETURNS uuid LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE g dispatch_groups%ROWTYPE; f fair_clients%ROWTYPE; q dispatch_queue%ROWTYPE;
 n bigint; same boolean; win boolean; more boolean; now_at timestamptz;
BEGIN
 SELECT * INTO STRICT g FROM dispatch_groups WHERE group_key=p_group FOR UPDATE;
 now_at:=clock_timestamp();
 SELECT c.* INTO f FROM fair_clients c WHERE c.group_key=p_group
 AND EXISTS(SELECT FROM dispatch_queue x WHERE x.group_key=p_group AND x.tenant_id=c.tenant_id AND x.due_at<=now_at)
 ORDER BY CASE WHEN g.continuing AND c.position=g.cursor_no THEN 0 WHEN c.position>g.cursor_no THEN 1 ELSE 2 END,c.position
 LIMIT 1 FOR UPDATE OF c;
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

-- 临期和冲突处理队列。人工决定只留证据，不能代替真实状态与账务事务。
CREATE TABLE exception_cases (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), task_id uuid NOT NULL REFERENCES tasks, attempt_id uuid,
 reason text NOT NULL, risk_mu bigint NOT NULL DEFAULT 0 CHECK(risk_mu>=0), owner text NOT NULL CHECK(btrim(owner)<>''),
 next_at timestamptz NOT NULL, deadline timestamptz NOT NULL, evidence_ref text, reviewer text,
 opened_at timestamptz NOT NULL DEFAULT clock_timestamp(), closed_at timestamptz,
 FOREIGN KEY(task_id,attempt_id) REFERENCES attempts(task_id,id),
 CHECK(closed_at IS NULL OR (nullif(btrim(evidence_ref),'') IS NOT NULL AND nullif(btrim(reviewer),'') IS NOT NULL AND reviewer<>owner))
);
CREATE UNIQUE INDEX active_exception ON exception_cases(task_id,attempt_id,reason) NULLS NOT DISTINCT WHERE closed_at IS NULL;
CREATE INDEX exceptions_due ON exception_cases(next_at,id) WHERE closed_at IS NULL;
CREATE INDEX stranded_attempt ON attempts(state,created_at) WHERE state IN ('reserved','submitting','unknown','accepted','running');
CREATE INDEX pending_by_task ON jobs(task_id,kind) WHERE done_at IS NULL;
CREATE INDEX pending_by_attempt ON jobs(attempt_id) WHERE done_at IS NULL AND attempt_id IS NOT NULL;

-- 全量审计只在隔离读负载下按分片运行，热路径使用索引点查。
CREATE VIEW quota_drift AS
 SELECT b.id,b.occupied,coalesce(sum(r.units),0) AS expected
 FROM quota_buckets b LEFT JOIN reservations r ON b.id=r.bucket_id AND r.released_at IS NULL
 GROUP BY b.id HAVING b.occupied<>coalesce(sum(r.units),0);
CREATE VIEW wallet_drift AS
 SELECT w.tenant_id,w.available_mu,w.held_mu,w.seq FROM wallets w
 LEFT JOIN LATERAL (SELECT coalesce(sum(delta_available_mu),0) da,coalesce(sum(delta_held_mu),0) dh,
   coalesce(max(seq),0) mx,count(*) ct FROM wallet_entries e WHERE e.tenant_id=w.tenant_id) v ON true
 LEFT JOIN LATERAL (SELECT coalesce(sum(amount_mu),0) frozen FROM holds h WHERE h.tenant_id=w.tenant_id AND h.state='open') h ON true
 WHERE (w.available_mu,w.held_mu,w.seq,w.seq,w.held_mu) IS DISTINCT FROM (v.da,v.dh,v.mx,v.ct,h.frozen);
CREATE VIEW admission_drift AS SELECT n.id,n.outstanding,count(t.id) expected
 FROM tenants n LEFT JOIN tasks t ON t.tenant_id=n.id AND t.terminal_at IS NULL
 GROUP BY n.id HAVING n.outstanding<>count(t.id);
CREATE INDEX active_tasks_tenant ON tasks(tenant_id,id) WHERE terminal_at IS NULL;
CREATE VIEW stranded_work AS
 SELECT a.task_id,a.id AS attempt_id,'missing_attempt_work'::text AS reason
 FROM attempts a WHERE a.state IN ('reserved','submitting','unknown','accepted','running')
  AND a.next_poll_at IS NULL AND NOT EXISTS(SELECT FROM jobs j WHERE j.attempt_id=a.id AND j.done_at IS NULL)
  AND NOT EXISTS(SELECT FROM exception_cases x WHERE x.attempt_id=a.id AND x.closed_at IS NULL)
 UNION ALL
 SELECT t.id,NULL::uuid,'missing_order_work' FROM tasks t WHERE t.terminal_at IS NULL
  AND NOT EXISTS(SELECT FROM attempts a WHERE a.task_id=t.id AND a.state IN ('reserved','submitting','unknown','accepted','running'))
  AND NOT EXISTS(SELECT FROM jobs j WHERE j.task_id=t.id AND j.done_at IS NULL)
  AND NOT EXISTS(SELECT FROM media_jobs m WHERE m.task_id=t.id AND m.finished_at IS NULL)
  AND NOT EXISTS(SELECT FROM dispatch_queue q WHERE q.task_id=t.id)
  AND NOT EXISTS(SELECT FROM exception_cases x WHERE x.task_id=t.id AND x.closed_at IS NULL);

-- 首次读 wallets.seq 固定快照上界。返回分页字段与证据，API 再按授权组装销售明细。
CREATE FUNCTION usage_increment(p_tenant uuid,p_after bigint,p_through bigint,p_limit int)
 RETURNS TABLE(entry_id bigint,seq bigint,task_id uuid,kind text,amount_mu bigint,posted_at timestamptz)
 LANGUAGE plpgsql STABLE SET search_path=pg_catalog,relay AS $$
BEGIN
 IF p_after IS NULL OR p_after<0 OR p_through IS NULL OR p_through<p_after OR p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 1001
   OR NOT EXISTS(SELECT FROM wallets w WHERE w.tenant_id=p_tenant AND w.seq>=p_through)
 THEN RAISE EXCEPTION 'invalid or unavailable wallet watermark'; END IF;
 RETURN QUERY SELECT e.id,e.seq,e.task_id,CASE e.kind WHEN 'capture' THEN 'charge' ELSE 'refund' END,e.amount_mu,e.created_at
 FROM wallet_entries e WHERE e.tenant_id=p_tenant AND e.seq>p_after AND e.seq<=p_through
   AND e.kind IN ('capture','refund') AND e.amount_mu>0 ORDER BY e.seq LIMIT p_limit;
END $$;
-- 终态保持上游查证和采购对账工作，关停本单的入场和交付任务。
CREATE FUNCTION stop_order_work() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 UPDATE jobs SET done_at=clock_timestamp() WHERE task_id=NEW.id AND done_at IS NULL
   AND kind IN ('schedule','prepare_inputs','transfer');
 RETURN NEW;
END $$;
CREATE TRIGGER stop_order_work AFTER UPDATE OF terminal_at ON tasks
 FOR EACH ROW WHEN (OLD.terminal_at IS NULL AND NEW.terminal_at IS NOT NULL) EXECUTE FUNCTION stop_order_work();
COMMIT;
