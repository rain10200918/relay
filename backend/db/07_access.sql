-- V3.1 核心授权基线，随后安装08至10。应用连接开放前执行。运行身份不得持有建表角色。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- 受理服务唯一入口。p_params 是可信适配层做过鉴权、模型能力与参数检查的请求。
-- 对内联 URL，p_imports 为按全局槽位编号的对象，内容是托管引用和预选落点，不含签名原文。
CREATE FUNCTION submit_order(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,p_params jsonb,
 p_cap bigint DEFAULT NULL,p_webhook uuid DEFAULT NULL,p_route text DEFAULT 'standard',p_imports jsonb DEFAULT '{}')
 RETURNS uuid LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE oid_new uuid; t tasks%ROWTYPE; r jsonb; x jsonb; n int:=0; f uuid; node uuid; path text;
BEGIN
 -- 同一租户串行维持幂等返回。旧单绝不重新登记素材。
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 SELECT id INTO oid_new FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem;
 IF FOUND THEN RETURN accept_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap,p_webhook,p_route); END IF;
 oid_new:=accept_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap,p_webhook,p_route);
 SELECT * INTO STRICT t FROM tasks WHERE id=oid_new FOR UPDATE;
 IF t.input_count=0 THEN RETURN t.id; END IF;
 -- 同单多文件按物理行顺序取得锁，实际绑定仍按客户序号。
 PERFORM 1 FROM media_files mf WHERE mf.tenant_id=p_tenant AND mf.id IN
 (SELECT (value->>'file_id')::uuid FROM jsonb_array_elements(p_params->'references') WHERE value ? 'file_id')
 ORDER BY mf.id FOR UPDATE;
 FOR r IN SELECT value FROM jsonb_array_elements(p_params->'references') LOOP
   n:=n+1;
   IF r ? 'file_id' THEN
     INSERT INTO task_inputs(tenant_id,task_id,file_id,ordinal,role,media_type)
       VALUES(p_tenant,t.id,(r->>'file_id')::uuid,n,r->>'role',r->>'type');
   ELSE
     x:=p_imports->(n::text); node:=(x->>'node_id')::uuid;
     IF NOT EXISTS(SELECT FROM storage_nodes WHERE id=node AND enabled)
       OR nullif(btrim(x->>'source_secret_ref'),'') IS NULL OR (x->>'expires_at')::timestamptz<=clock_timestamp()
       OR x->>'url_digest' IS DISTINCT FROM r->>'url_digest'
     THEN RAISE EXCEPTION 'import context unavailable'; END IF;
     f:=gen_random_uuid(); path:='staging/'||p_tenant||'/'||f;
     INSERT INTO media_files(id,tenant_id,node_id,object_key,purpose,state)
        VALUES(f,p_tenant,node,path,'input','fetching');
     INSERT INTO upload_requests(tenant_id,idem_key,request_digest,file_id,temp_key,expected,ingest,
             source_secret_ref,source_expires_at,parent_task,slot)
        VALUES(p_tenant,'@internal/'||t.id||'/'||n,r->>'url_digest',f,path,r,'inline',
               x->>'source_secret_ref',(x->>'expires_at')::timestamptz,t.id,n);
     INSERT INTO media_jobs(tenant_id,file_id,task_id,kind,job_key,data,due_at)
        VALUES(p_tenant,f,t.id,'fetch','fetch/'||f,jsonb_build_object('slot',n),clock_timestamp());
   END IF;
 END LOOP;
 IF NOT EXISTS(SELECT FROM upload_requests WHERE parent_task=t.id) THEN PERFORM finish_inputs(t.id); END IF;
 RETURN t.id;
END $$;

-- 已持久化并验真的内联文件登记为对应槽位。最后一个成功才进入待调度。
CREATE FUNCTION attach_import(p_task uuid,p_file uuid) RETURNS boolean
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; u upload_requests%ROWTYPE;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task FOR UPDATE;
 SELECT * INTO STRICT u FROM upload_requests
  WHERE tenant_id=t.tenant_id AND file_id=p_file AND parent_task=t.id AND ingest='inline' FOR SHARE;
 IF EXISTS(SELECT FROM task_inputs WHERE task_id=t.id AND ordinal=u.slot AND file_id=p_file) THEN RETURN false; END IF;
 IF t.status<>'queued' OR t.stage IS DISTINCT FROM 'preparing_inputs' OR least(t.input_deadline,t.deadline)<=clock_timestamp()
 OR t.cancel_requested_at IS NOT NULL THEN RAISE EXCEPTION 'input phase closed'; END IF;
 INSERT INTO task_inputs(tenant_id,task_id,file_id,ordinal,role,media_type)
   VALUES(t.tenant_id,t.id,p_file,u.slot,u.expected->>'role',u.expected->>'type');
 UPDATE media_jobs SET finished_at=clock_timestamp() WHERE file_id=p_file AND job_key='fetch/'||p_file AND finished_at IS NULL;
 IF (SELECT count(*) FROM task_inputs WHERE task_id=t.id)=t.input_count THEN PERFORM finish_inputs(t.id); END IF;
 RETURN true;
END $$;

ALTER TABLE funding_holds ADD FOREIGN KEY(attempt_id,account_id) REFERENCES attempts(id,account_id);
CREATE VIEW unknown_exposure AS
 SELECT h.pool_id,count(*) AS attempts_count,sum(h.cap_mu) AS exposure_mu,min(h.created_at) AS oldest_at
 FROM funding_holds h JOIN attempts a ON a.id=h.attempt_id
 WHERE h.state='open' AND a.state IN ('submitting','unknown') GROUP BY h.pool_id;

-- 仅供可信计量工作写入整单暂估。正式账单必须经 confirm_procurement。
CREATE FUNCTION estimate_procurement(p_attempt uuid,p_net_mu bigint,p_revision bigint,p_source text)
 RETURNS bigint LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE acc uuid;
BEGIN
 SELECT a.account_id INTO STRICT acc FROM attempts a JOIN dispatch_tickets d ON d.attempt_id=a.id
  WHERE a.id=p_attempt AND d.consumed_at IS NOT NULL FOR UPDATE OF a;
 RETURN post_purchase(p_attempt,acc,'total','estimate',p_source,p_revision,p_net_mu);
END $$;
-- 调用者仅拿到按职责选择的入口。防止临时对象遮蔽、继承 PUBLIC 的默认执行权。
REVOKE ALL ON SCHEMA relay FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA relay FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA relay FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA relay FROM PUBLIC;
DO $install$
DECLARE f record;
BEGIN
 FOR f IN SELECT p.oid::regprocedure AS sig,p.proname FROM pg_proc p
   JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='relay'
 LOOP
    EXECUTE format('ALTER FUNCTION %s SET search_path TO pg_catalog,relay,pg_temp',f.sig);
    IF f.proname IN ('submit_order','attach_import','enqueue_fair','pick_fair','reserve_dispatch','claim_send',
       'authorize_dispatch','consume_dispatch','request_cancel','recover_dispatch','estimate_procurement','converge_dispatch','confirm_procurement',
       'close_unfulfilled','settle_delivery','credit_wallet','refund_order','usage_increment')
    THEN EXECUTE format('ALTER FUNCTION %s SECURITY DEFINER',f.sig);
    ELSE EXECUTE format('ALTER FUNCTION %s SECURITY INVOKER',f.sig); END IF;
 END LOOP;
END $install$;
COMMIT;
-- 请按本环境的 NOLOGIN 组角色分别授权 USAGE 和精确函数签名。不可整体授权全部函数。
-- 示例 GRANT USAGE ON SCHEMA relay TO relay_ingress;
-- GRANT EXECUTE ON FUNCTION relay.submit_order(uuid,uuid,text,uuid,text,jsonb,bigint,uuid,text,jsonb) TO relay_ingress;
