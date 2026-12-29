-- 历史订单只验当前身份和原始请求摘要。新订单的冻结、入场、消息、素材、排队仍在同一个事务内。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- 只读查找无需跟新订单争用租户的写锁。字段顺序和画幅默认值分别与 04 / 08 一致。
-- 这里只接受本机客户入口的 standard 订单，无 webhook。未命中必须转入 admit_local 重查。
CREATE FUNCTION replay_local(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,
 p_params jsonb,p_cap bigint) RETURNS uuid
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE old_id uuid; saved jsonb; fingerprint text;
BEGIN
 SELECT id,params,request_digest INTO old_id,saved,fingerprint FROM tasks
  WHERE tenant_id=p_tenant AND idem_key=p_idem;
 IF NOT FOUND THEN RETURN NULL; END IF;
 IF NOT EXISTS(SELECT FROM tenants t JOIN api_keys k ON k.tenant_id=t.id
   WHERE t.id=p_tenant AND t.enabled AND k.id=p_key AND k.revoked_at IS NULL
     AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp()))
 THEN RAISE EXCEPTION 'invalid tenant key'; END IF;
 IF NOT (p_params ? 'aspect_ratio') AND saved ? 'aspect_ratio' THEN
   p_params:=p_params||jsonb_build_object('aspect_ratio',saved->>'aspect_ratio');
 END IF;
 IF fingerprint IS DISTINCT FROM encode(sha256(convert_to(
    jsonb_build_array(p_model,p_operation,p_params,p_cap,NULL::uuid,'standard'::text)::text,'UTF8')),'hex')
 THEN RAISE EXCEPTION 'idempotency conflict'; END IF;
 RETURN old_id;
END $$;

-- 单条调用避免事务持锁时在应用和数据库之间往返。写锁后再次核对，兼容同时到达的同键请求。
-- 已有订单不重排、不重冻。新单在渠道停用时返回 NULL。
CREATE FUNCTION admit_local(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,
 p_params jsonb,p_cap bigint) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE order_id uuid;
BEGIN
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem) THEN
    RETURN submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 END IF;
 PERFORM 1 FROM channels WHERE code='STC-01' AND enabled FOR SHARE;
 IF NOT FOUND THEN RETURN NULL; END IF;
 order_id:=submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 PERFORM enqueue_fair('main',id,1,clock_timestamp()) FROM tasks
   WHERE id=order_id AND status='queued' AND stage='waiting_route' AND cancel_requested_at IS NULL;
 RETURN order_id;
END $$;
REVOKE ALL ON FUNCTION replay_local(uuid,uuid,text,uuid,text,jsonb,bigint) FROM PUBLIC;
REVOKE ALL ON FUNCTION admit_local(uuid,uuid,text,uuid,text,jsonb,bigint) FROM PUBLIC;
COMMIT;
