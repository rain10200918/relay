-- 新库专用，顺序 01、02、03、04。所有入口由可信服务在短事务内调用。
-- 外层负责密钥授权、能力校验、素材申请和签名。金额、价格与实扣不得来自客户。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
SET LOCAL lock_timeout='5s';

-- 全局资金凭证防止同一笔外部到账发给两个钱包。ref 应包含支付方和交易号。
CREATE TABLE cash_receipts (
 kind text NOT NULL CHECK(kind IN ('credit','refund')), ref text NOT NULL CHECK(length(ref) BETWEEN 1 AND 220),
 tenant_id uuid NOT NULL REFERENCES wallets, task_id uuid, amount_mu bigint NOT NULL CHECK(amount_mu>0),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(), PRIMARY KEY(kind,ref),
 FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id),
 CHECK((kind='credit')=(task_id IS NULL))
);
CREATE TRIGGER receipt_append BEFORE UPDATE OR DELETE ON cash_receipts FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TABLE delivery_evidence (
 task_id uuid PRIMARY KEY REFERENCES tasks, attempt_id uuid NOT NULL, outputs jsonb NOT NULL,
 lines jsonb NOT NULL, charged_mu bigint NOT NULL CHECK(charged_mu>=0),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(task_id,attempt_id) REFERENCES attempts(task_id,id)
);
CREATE TRIGGER delivery_append BEFORE UPDATE OR DELETE ON delivery_evidence FOR EACH ROW EXECUTE FUNCTION forbid_edit();

-- 计价整数运算。second 的原始计量和步长均为毫秒。先对计量进一，再按行四舍五入至微元。
CREATE FUNCTION sale_line(p_component text,p_unit text,p_qty bigint,p_rate bigint,
 p_step bigint DEFAULT 1,p_min bigint DEFAULT 0,p_per bigint DEFAULT 1)
RETURNS jsonb LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE n numeric; den numeric; amt bigint; scale int;
BEGIN
 IF p_unit IS NULL OR p_unit NOT IN ('second','video','image','token','request') OR
    p_qty IS NULL OR p_qty<=0 OR p_rate IS NULL OR p_rate<0 OR p_step IS NULL OR p_step<=0 OR
    p_min IS NULL OR p_min<0 OR p_per IS NULL OR p_per<1 THEN RAISE EXCEPTION 'invalid meter'; END IF;
 scale:=CASE WHEN p_unit='second' THEN 1000 ELSE 1 END;
 n:=div(greatest(p_qty,p_min)::numeric+p_step-1,p_step)*p_step;
 den:=scale::numeric*p_per;
 amt:=div(2*n*p_rate+den,2*den)::bigint;
 RETURN jsonb_build_object('component',p_component,'unit',p_unit,'raw',p_qty,
   'quantity',trim_scale(n/scale)::text,'unit_price_mu',p_rate,'price_per',p_per,'amount_mu',amt);
END $$;

CREATE FUNCTION credit_wallet(p_tenant uuid,p_ref text,p_mu bigint)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 INSERT INTO cash_receipts(kind,ref,tenant_id,amount_mu) VALUES('credit',p_ref,p_tenant,p_mu) ON CONFLICT DO NOTHING;
 IF NOT EXISTS(SELECT 1 FROM cash_receipts WHERE kind='credit' AND ref=p_ref AND tenant_id=p_tenant AND amount_mu=p_mu)
 THEN RAISE EXCEPTION 'receipt conflict'; END IF;
 RETURN post_wallet(p_tenant,NULL,'credit:'||p_ref,'credit',p_mu);
END $$;

CREATE FUNCTION refund_order(p_tenant uuid,p_task uuid,p_ref text,p_mu bigint)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE entry_no bigint;
BEGIN
 PERFORM 1 FROM tasks WHERE id=p_task AND tenant_id=p_tenant AND status='succeeded' FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'order not refundable'; END IF;
 INSERT INTO cash_receipts(kind,ref,tenant_id,task_id,amount_mu)
 VALUES('refund',p_ref,p_tenant,p_task,p_mu) ON CONFLICT DO NOTHING;
 IF NOT EXISTS(SELECT 1 FROM cash_receipts WHERE kind='refund' AND ref=p_ref AND tenant_id=p_tenant
               AND task_id=p_task AND amount_mu=p_mu) THEN RAISE EXCEPTION 'receipt conflict'; END IF;
 entry_no:=post_wallet(p_tenant,p_task,'refund:'||p_ref,'refund',p_mu);
 -- 内部账务消息，不复用客户的 task.succeeded 回调。
 INSERT INTO outbox(aggregate_id,event_type,dedup_key,body)
 VALUES(p_task,'wallet.refunded','refund:'||entry_no,
        jsonb_build_object('task_id',p_task,'entry_id',entry_no::text,'amount_mu',p_mu))
 ON CONFLICT(dedup_key) DO NOTHING;
 RETURN entry_no;
END $$;

-- T1 使用服务端编译的规范化参数。已有输入按实测计上界，URL 用已发布合同的单段上界。
-- 仅支持确定的每条、每张、每秒与可选输入秒费。其他收费模板一律拒绝。
CREATE FUNCTION accept_order(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,p_params jsonb,
 p_cap bigint DEFAULT NULL,p_webhook uuid DEFAULT NULL,p_route text DEFAULT 'standard')
RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE customer tenants%ROWTYPE; prev tasks%ROWTYPE; contract price_versions%ROWTYPE;
 fingerprint text; o uuid:=gen_random_uuid(); rules jsonb; ref jsonb; refs jsonb; hold_mu bigint; low_mu bigint;
 max_ms bigint; min_ms bigint; step_ms bigint; qty bigint; n int; fee bigint; paid_input bigint:=0;
 ms bigint; input_limit bigint; input_rate bigint; input_step bigint; queue_kind text; code text; basis text;
 tm timestamptz; selected_id uuid; input_limits jsonb:='[]'; item_no int:=0;
BEGIN
 IF p_params IS NULL OR jsonb_typeof(p_params)<>'object' OR p_operation IS NULL OR
    p_operation NOT IN ('video','image_generation','image_edit') OR p_route IS NULL OR
    p_params ? 'input_file_ids' OR p_cap<0 THEN RAISE EXCEPTION 'invalid normalized order'; END IF;
 SELECT * INTO STRICT customer FROM tenants WHERE id=p_tenant AND enabled FOR NO KEY UPDATE;
 PERFORM 1 FROM api_keys WHERE tenant_id=p_tenant AND id=p_key AND revoked_at IS NULL
    AND (expires_at IS NULL OR expires_at>clock_timestamp()) FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'invalid tenant key'; END IF;
 fingerprint:=encode(sha256(convert_to(jsonb_build_array(p_model,p_operation,p_params,p_cap,p_webhook,p_route)::text,'UTF8')),'hex');
 SELECT * INTO prev FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem;
 IF FOUND THEN
   IF prev.request_digest<>fingerprint THEN RAISE EXCEPTION 'idempotency conflict'; END IF;
   RETURN prev.id;
 END IF;
 IF p_webhook IS NOT NULL THEN
   PERFORM 1 FROM webhook_endpoints WHERE tenant_id=p_tenant AND id=p_webhook AND enabled AND verified_at IS NOT NULL FOR SHARE;
   IF NOT FOUND THEN RAISE EXCEPTION 'invalid webhook'; END IF;
 END IF;
 PERFORM 1 FROM models WHERE id=p_model AND enabled AND media=CASE WHEN p_operation='video' THEN 'video' ELSE 'image' END FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'invalid model'; END IF;
 -- 优先命中客户、客户组、公开套餐。既有绑定过期时拒绝，不能下探到另一个价。
 SELECT s.price_id INTO selected_id FROM sales_bindings s WHERE s.model_id=p_model AND s.plan=p_route AND
   (s.tenant_id=p_tenant OR s.group_id=customer.group_id OR (s.tenant_id IS NULL AND s.group_id IS NULL))
   ORDER BY (s.tenant_id IS NOT NULL) DESC,(s.group_id IS NOT NULL) DESC LIMIT 1 FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'sale plan unavailable'; END IF;
 SELECT * INTO STRICT contract FROM price_versions
   WHERE id=selected_id AND model_id=p_model AND side='sale' AND currency='CNY';
 rules:=contract.terms; code:=rules->>'billing'; basis:=coalesce(rules->>'basis','actual');
 IF (rules-ARRAY['billing','unit_mu','basis','step_ms','min_ms','input_video_mu','input_step_ms','input_max_ms','resolution'])<>'{}'::jsonb
    OR EXISTS(SELECT 1 FROM jsonb_each(rules) e WHERE jsonb_typeof(e.value)='null')
    OR (rules ? 'resolution' AND (rules->>'resolution') IS DISTINCT FROM (p_params->>'resolution'))
    OR code IS NULL OR basis NOT IN ('actual','requested')
    OR (p_operation='video' AND code NOT IN ('per_second','per_video'))
    OR (p_operation<>'video' AND code<>'per_image')
 THEN RAISE EXCEPTION 'unsupported sale contract'; END IF;
 fee:=(rules->>'unit_mu')::bigint; step_ms:=coalesce((rules->>'step_ms')::bigint,1000);
 min_ms:=coalesce((rules->>'min_ms')::bigint,0);
 input_limit:=(rules->>'input_max_ms')::bigint; input_rate:=coalesce((rules->>'input_video_mu')::bigint,0);
 input_step:=coalesce((rules->>'input_step_ms')::bigint,1000);
 IF fee IS NULL OR fee<0 OR step_ms<=0 OR min_ms<0 OR input_step<=0 OR input_rate<0 OR input_limit<=0
 THEN RAISE EXCEPTION 'invalid rate'; END IF;
 IF p_operation='video' THEN
   qty:=(p_params->>'duration')::bigint;
   IF qty IS NULL OR (qty<>-1 AND qty<1) OR ((qty=-1)<>(p_params ? 'max_duration')) OR
      (qty=-1 AND code='per_second' AND basis='requested')
   THEN RAISE EXCEPTION 'invalid output bounds'; END IF;
   max_ms:=1000 * CASE WHEN qty=-1 THEN (p_params->>'max_duration')::bigint ELSE qty END;
   IF max_ms IS NULL OR max_ms<=0 THEN RAISE EXCEPTION 'unbounded output'; END IF;
   IF code='per_video' THEN hold_mu:=fee; low_mu:=fee;
   ELSE
     hold_mu:=(sale_line('output_video','second',max_ms,fee,step_ms,min_ms)->>'amount_mu')::bigint;
     low_mu:=CASE WHEN basis='requested' THEN hold_mu WHEN min_ms=0 THEN 0
             ELSE (sale_line('output_video','second',min_ms,fee,step_ms,min_ms)->>'amount_mu')::bigint END;
   END IF;
 ELSE
   qty:=coalesce((p_params->>'count')::bigint,1);
   IF qty<1 THEN RAISE EXCEPTION 'invalid image count'; END IF;
   hold_mu:=qty*fee; low_mu:=hold_mu;
 END IF;
 refs:=coalesce(p_params->'references','[]'::jsonb); n:=jsonb_array_length(refs);
 IF (p_params ? 'input_count' AND (p_params->>'input_count')::int IS DISTINCT FROM n)
 THEN RAISE EXCEPTION 'invalid input count'; END IF;
 FOR ref IN SELECT value FROM jsonb_array_elements(refs) LOOP
   item_no:=item_no+1; ms:=NULL;
   IF jsonb_typeof(ref)<>'object' OR ref->>'type' IS NULL OR ref->>'role' IS NULL OR
      (ref ? 'file_id')=(ref ? 'url_digest') OR ref ? 'url' OR
      ref->>'type' NOT IN ('image','video','audio') THEN RAISE EXCEPTION 'invalid input source'; END IF;
   IF ref ? 'file_id' THEN
     SELECT b.duration_ms INTO ms FROM media_files f JOIN media_blobs b ON b.id=f.blob_id AND b.tenant_id=f.tenant_id
       WHERE f.tenant_id=p_tenant AND f.id=(ref->>'file_id')::uuid AND f.purpose='input' AND f.state='ready'
         AND b.kind=ref->>'type' AND b.state='live' AND (f.expires_at IS NULL OR f.expires_at>clock_timestamp());
     IF NOT FOUND THEN RAISE EXCEPTION 'file unavailable'; END IF;
   ELSE
     IF coalesce(ref->>'url_digest','') !~ '^[0-9a-f]{64}$' THEN RAISE EXCEPTION 'invalid URL digest'; END IF;
     ms:=input_limit;
   END IF;
   IF ref->>'type'='video' THEN
     IF ms>input_limit THEN RAISE EXCEPTION 'input over ceiling'; END IF;
     IF input_rate>0 AND ms IS NULL THEN RAISE EXCEPTION 'unbounded charge'; END IF;
     IF input_rate>0 THEN
       paid_input:=paid_input+(sale_line('input_video','second',ms,input_rate,input_step)->>'amount_mu')::bigint;
     END IF;
   END IF;
   input_limits:=input_limits||jsonb_build_array(ms);
 END LOOP;
 hold_mu:=hold_mu+paid_input;
 IF hold_mu>p_cap THEN RAISE EXCEPTION 'max charge exceeded'; END IF;
 tm:=clock_timestamp();
 IF contract.valid_from>tm OR contract.valid_to<=tm THEN RAISE EXCEPTION 'expired sale'; END IF;
 UPDATE tenants SET outstanding=outstanding+1 WHERE id=p_tenant AND outstanding<max_outstanding;
 IF NOT FOUND THEN RAISE EXCEPTION 'tenant backlog full'; END IF;
 queue_kind:=CASE WHEN n=0 THEN 'schedule' ELSE 'prepare_inputs' END;
 INSERT INTO tasks(id,tenant_id,key_id,idem_key,request_digest,model_id,operation,params,route_class,
                   webhook_id,sale_id,quote,max_charge_mu,input_count,stage,input_deadline,queue_deadline,deadline,confirmation_due_at)
 VALUES(o,p_tenant,p_key,p_idem,fingerprint,p_model,p_operation,p_params,p_route,p_webhook,contract.id,
   jsonb_build_object('min_sale_mu',low_mu,'hold_mu',hold_mu,'max_output_ms',max_ms,'input_limits_ms',input_limits,
                      'quoted_at',tm,'terms',rules),p_cap,n,
   CASE WHEN n=0 THEN 'waiting_route' ELSE 'preparing_inputs' END,
   CASE WHEN n>0 THEN tm+interval '10 minutes' END,tm+interval '15 minutes',
   tm+interval '1 hour',tm+interval '24 hours');
 PERFORM post_wallet(p_tenant,o,'hold:'||o,'hold',hold_mu);
 INSERT INTO jobs(task_id,kind,dedup_key,due_at) VALUES(o,queue_kind,queue_kind||':'||o,tm);
 INSERT INTO outbox(aggregate_id,event_type,dedup_key,body)
 VALUES(o,'task.accepted','accepted:'||o,jsonb_build_object('task_id',o,'kind',queue_kind));
 RETURN o;
END $$;

-- p_output=NULL 仅复核输入。视频实长为已验证输出毫秒，图片为已核实张数。
CREATE FUNCTION sale_breakdown(p_task uuid,p_output bigint DEFAULT NULL)
RETURNS jsonb LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; i task_inputs%ROWTYPE; refs jsonb; r jsonb; lines jsonb:='[]'; rule jsonb;
 n int:=0; ms bigint; cap bigint; rate bigint; step_ms bigint; unit_mu bigint; row_json jsonb;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task;
 rule:=t.quote->'terms'; refs:=t.params->'references';
 rate:=coalesce((rule->>'input_video_mu')::bigint,0);
 step_ms:=coalesce((rule->>'input_step_ms')::bigint,1000);
 unit_mu:=(rule->>'unit_mu')::bigint;
 FOR i IN SELECT * FROM task_inputs WHERE task_id=t.id ORDER BY ordinal FOR SHARE LOOP
   r:=refs->n; cap:=(t.quote->'input_limits_ms'->>n)::bigint; n:=n+1;
   IF i.released_at IS NOT NULL OR i.ordinal<>n OR i.media_type IS DISTINCT FROM (r->>'type')
    OR i.role IS DISTINCT FROM (r->>'role')
    OR (r ? 'file_id' AND (r->>'file_id')::uuid IS DISTINCT FROM i.file_id)
    OR (r ? 'url_digest' AND NOT EXISTS(
       SELECT 1 FROM upload_requests u WHERE u.tenant_id=t.tenant_id AND u.file_id=i.file_id
         AND u.ingest='inline' AND u.parent_task=t.id AND u.slot=i.ordinal))
   THEN RAISE EXCEPTION 'input binding mismatch'; END IF;
   IF i.media_type='video' THEN
     ms:=(i.measured->>'duration_ms')::bigint;
     IF ms IS NULL OR ms<=0 OR ms>cap OR (rate>0 AND cap IS NULL) THEN RAISE EXCEPTION 'invalid input duration'; END IF;
     IF rate>0 THEN
       row_json:=sale_line('input_video','second',ms,rate,step_ms)||jsonb_build_object('ordinal',n);
       lines:=lines||jsonb_build_array(row_json);
     END IF;
   END IF;
 END LOOP;
 IF n<>t.input_count THEN RAISE EXCEPTION 'input list incomplete'; END IF;
 IF p_output IS NULL THEN RETURN lines; END IF;
 IF p_output<=0 THEN RAISE EXCEPTION 'invalid output measure'; END IF;
 CASE rule->>'billing'
 WHEN 'per_image' THEN
   IF p_output<>coalesce((t.params->>'count')::bigint,1) THEN RAISE EXCEPTION 'incomplete delivery'; END IF;
   row_json:=sale_line('output_image','image',p_output,unit_mu);
 WHEN 'per_video' THEN row_json:=sale_line('output_video','video',1,unit_mu);
 WHEN 'per_second' THEN
   ms:=CASE WHEN rule->>'basis'='requested' THEN (t.quote->>'max_output_ms')::bigint ELSE p_output END;
   IF ms>(t.quote->>'max_output_ms')::bigint THEN RAISE EXCEPTION 'actual output exceeds authorized bounds'; END IF;
   row_json:=sale_line('output_video','second',ms,unit_mu,
        coalesce((rule->>'step_ms')::bigint,1000),coalesce((rule->>'min_ms')::bigint,0));
 ELSE RAISE EXCEPTION 'unsupported delivery contract';
 END CASE;
 RETURN jsonb_build_array(row_json)||lines;
END $$;

-- 冻结关闭后禁止补写明细。主函数写入每一行时已经锁定任务。
CREATE FUNCTION guard_new_line() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 PERFORM 1 FROM tasks t JOIN holds h ON h.task_id=t.id
 WHERE t.id=NEW.task_id AND t.status='transferring' AND t.sale_id=NEW.price_id AND h.state='open'
 FOR UPDATE OF t;
 IF NOT FOUND THEN RAISE EXCEPTION 'closed or mismatched sale'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER only_active_lines BEFORE INSERT ON billing_lines FOR EACH ROW EXECUTE FUNCTION guard_new_line();

-- 仅供两个受控终态入口调用。没有权限直接授予运行角色。
CREATE FUNCTION finish_order(p_tenant uuid,p_task uuid,p_state text,p_reason text,p_debit bigint)
RETURNS bigint LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE entry_no bigint; event uuid:=gen_random_uuid(); tm timestamptz:=clock_timestamp(); hook uuid;
BEGIN
 UPDATE tenants SET outstanding=outstanding-1 WHERE id=p_tenant AND outstanding>0;
 IF NOT FOUND THEN RAISE EXCEPTION 'invalid admission counter'; END IF;
 entry_no:=post_wallet(p_tenant,p_task,'close:'||p_task,
     CASE WHEN p_state='succeeded' THEN 'capture' ELSE 'release' END,p_debit);
 UPDATE tasks SET status=p_state,error_code=p_reason,terminal_at=tm,stage=NULL
 WHERE id=p_task AND tenant_id=p_tenant AND terminal_at IS NULL RETURNING webhook_id INTO hook;
 IF NOT FOUND THEN RAISE EXCEPTION 'order no longer active'; END IF;
 INSERT INTO outbox(event_id,aggregate_id,event_type,dedup_key,body)
 VALUES(event,p_task,'task.'||p_state,'terminal:'||p_task,jsonb_build_object(
    'event_id',event,'type','task.'||p_state,'task_id',p_task,'status',p_state,'occurred_at',tm));
 IF hook IS NOT NULL THEN
   INSERT INTO webhook_deliveries(event_id,tenant_id,endpoint_id,task_id,next_at)
   VALUES(event,p_tenant,hook,p_task,tm);
 END IF;
 RETURN entry_no;
END $$;

CREATE FUNCTION settle_delivery(p_tenant uuid,p_task uuid)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; a attempts%ROWTYPE; m media_files%ROWTYPE; q bigint:=0; n int:=0;
 rows_json jsonb; proof jsonb:='[]'; actual bigint; entry_no bigint; frozen bigint;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE tenant_id=p_tenant AND id=p_task FOR UPDATE;
 IF t.status='succeeded' THEN
   SELECT id INTO STRICT entry_no FROM wallet_entries WHERE task_id=t.id AND tenant_id=p_tenant AND kind='capture';
   RETURN entry_no;
 END IF;
 IF t.status<>'transferring' OR t.deadline<=clock_timestamp() THEN RAISE EXCEPTION 'not deliverable'; END IF;
 SELECT * INTO STRICT a FROM attempts WHERE task_id=t.id AND state='succeeded' FOR UPDATE;
 -- 转存服务须先验证对象可读、摘要、媒体流、实际时长，写独立只读键。
 FOR m IN SELECT * FROM media_files WHERE tenant_id=p_tenant AND task_id=t.id AND purpose='output'
          ORDER BY ordinal FOR SHARE LOOP
   IF m.state<>'ready' OR coalesce(m.bytes,0)<=0 OR coalesce(m.sha256,'') !~ '^[a-f0-9]{64}$'
      OR m.expires_at<=clock_timestamp() OR coalesce(m.mime,'') NOT LIKE
             (CASE WHEN t.operation='video' THEN 'video/%' ELSE 'image/%' END)
   THEN RAISE EXCEPTION 'unverified result'; END IF;
   n:=n+1;
   IF t.operation='video' THEN q:=m.duration_ms; ELSE q:=n; END IF;
   proof:=proof||jsonb_build_array(jsonb_build_object('file_id',m.id,'ordinal',m.ordinal,
       'node_id',m.node_id,'object_key',m.object_key,'sha256',m.sha256,'bytes',m.bytes,'duration_ms',m.duration_ms));
 END LOOP;
 IF n=0 OR (t.operation='video' AND n<>1) OR q IS NULL OR q<=0 THEN RAISE EXCEPTION 'incomplete delivery'; END IF;
 -- 延长模式按实际新增时长销售时，须从已验证的量测中读到新增量。不得把整片作增量。
 IF t.params->>'mode'='extend' AND t.quote->'terms'->>'billing'='per_second'
    AND coalesce(t.quote->'terms'->>'basis','actual')='actual' THEN
   IF a.usage_data->>'verified_added_ms' IS NULL OR (a.usage_data->>'verified_added_ms')::bigint>q
   THEN RAISE EXCEPTION 'missing verified extension'; END IF;
   q:=(a.usage_data->>'verified_added_ms')::bigint;
 END IF;
 rows_json:=sale_breakdown(t.id,q);
 SELECT sum((e->>'amount_mu')::bigint) INTO actual FROM jsonb_array_elements(rows_json) e;
 SELECT amount_mu INTO STRICT frozen FROM holds WHERE task_id=t.id AND tenant_id=p_tenant AND state='open';
 IF frozen IS DISTINCT FROM (t.quote->>'hold_mu')::bigint OR actual IS NULL OR actual>frozen OR actual>t.max_charge_mu
   OR EXISTS(SELECT 1 FROM billing_lines WHERE task_id=t.id)
 THEN RAISE EXCEPTION 'invalid sale total'; END IF;
 INSERT INTO billing_lines(task_id,line_no,price_id,basis,quantity,amount_mu)
 SELECT t.id,pos::int,t.sale_id,e,(e->>'quantity')::numeric,(e->>'amount_mu')::bigint
 FROM jsonb_array_elements(rows_json) WITH ORDINALITY AS z(e,pos);
 INSERT INTO input_metering(task_id,price_id,side,component,ordinals,measured,billable_qty,unit,amount_mu)
 SELECT t.id,t.sale_id,'sale','input_video:'||i.ordinal,ARRAY[i.ordinal],i.measured,
   ((e->>'quantity')::numeric*1000)::bigint,'ms',(e->>'amount_mu')::bigint
 FROM jsonb_array_elements(rows_json) e JOIN task_inputs i ON i.task_id=t.id AND i.ordinal=(e->>'ordinal')::int;
 IF (SELECT sum(amount_mu) FROM billing_lines WHERE task_id=t.id) IS DISTINCT FROM actual::numeric
 THEN RAISE EXCEPTION 'sale lines do not balance'; END IF;
 INSERT INTO delivery_evidence(task_id,attempt_id,outputs,lines,charged_mu) VALUES(t.id,a.id,proof,rows_json,actual);
 RETURN finish_order(p_tenant,t.id,'succeeded',NULL,actual);
END $$;

CREATE FUNCTION close_unfulfilled(p_tenant uuid,p_task uuid,p_status text,p_reason text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; entry_no bigint;
BEGIN
 IF p_status IS NULL OR p_status NOT IN ('failed','canceled') OR p_reason IS NULL
    OR p_reason !~ '^[a-zA-Z0-9_.-]{1,96}$' THEN RAISE EXCEPTION 'invalid closure'; END IF;
 SELECT * INTO STRICT t FROM tasks WHERE tenant_id=p_tenant AND id=p_task FOR UPDATE;
 IF t.terminal_at IS NOT NULL THEN
   IF t.status<>p_status OR t.error_code IS DISTINCT FROM p_reason THEN RAISE EXCEPTION 'terminal conflict'; END IF;
   SELECT id INTO STRICT entry_no FROM wallet_entries WHERE task_id=t.id AND tenant_id=p_tenant AND kind='release';
   RETURN entry_no;
 END IF;
 PERFORM 1 FROM attempts WHERE task_id=t.id ORDER BY attempt_no FOR UPDATE;
 IF EXISTS(SELECT 1 FROM attempts WHERE task_id=t.id AND state='reserved')
 THEN RAISE EXCEPTION 'void reserved attempt before closure'; END IF;
 IF EXISTS(SELECT 1 FROM attempts WHERE task_id=t.id AND state IN ('submitting','unknown','accepted','running','succeeded'))
    AND (p_status<>'failed' OR t.deadline>clock_timestamp())
 THEN RAISE EXCEPTION 'procurement unresolved'; END IF;
 IF p_status='canceled' AND t.cancel_requested_at IS NULL AND NOT EXISTS(
    SELECT 1 FROM attempts WHERE task_id=t.id AND state='canceled')
 THEN RAISE EXCEPTION 'cancel not confirmed'; END IF;
 -- 超期失败只终结客户义务，不释放未知采购的资金池、素材和上游名额。
 RETURN finish_order(p_tenant,t.id,p_status,p_reason,0);
END $$;

-- 采购投影。一个 attempt 只能采用整单净额或互不重叠的固定分项。
-- 每条单据传入该范围完整替换后的非负净额，绝不能把零散账单行当作整单金额。
CREATE TABLE purchase_scopes (
 attempt_id uuid NOT NULL REFERENCES attempts, scope text NOT NULL CHECK(scope IN
   ('total','output','input_video','input_image','input_audio','delivery')),
 confirmed boolean NOT NULL, revision bigint NOT NULL CHECK(revision>0),
 target_mu bigint NOT NULL CHECK(target_mu>=0), source_ref text NOT NULL,
 PRIMARY KEY(attempt_id,scope)
);
CREATE TABLE purchase_sources (
 account_id uuid NOT NULL, kind text NOT NULL CHECK(kind IN ('estimate','bill')),
 source_ref text NOT NULL CHECK(length(btrim(source_ref)) BETWEEN 1 AND 192),
 attempt_id uuid NOT NULL, scope text NOT NULL,
 PRIMARY KEY(account_id,kind,source_ref), UNIQUE(account_id,kind,source_ref,attempt_id,scope),
 FOREIGN KEY(attempt_id,account_id) REFERENCES attempts(id,account_id)
);
CREATE TABLE purchase_facts (
 fact_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, attempt_id uuid NOT NULL, account_id uuid NOT NULL,
 scope text NOT NULL, kind text NOT NULL, source_ref text NOT NULL,
 revision bigint NOT NULL CHECK(revision>0), target_mu bigint NOT NULL CHECK(target_mu>=0),
 applied boolean NOT NULL, delta_mu bigint NOT NULL, received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(account_id,kind,source_ref,attempt_id,scope)
  REFERENCES purchase_sources(account_id,kind,source_ref,attempt_id,scope),
 UNIQUE(attempt_id,scope,kind,revision), UNIQUE(account_id,kind,source_ref,revision),
 CHECK(applied OR delta_mu=0)
);
CREATE TRIGGER fixed_cost_source BEFORE UPDATE OR DELETE ON purchase_sources FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER fixed_cost_fact BEFORE UPDATE OR DELETE ON purchase_facts FOR EACH ROW EXECUTE FUNCTION forbid_edit();

CREATE FUNCTION post_purchase(p_attempt uuid,p_account uuid,p_scope text,p_kind text,p_source text,
 p_revision bigint,p_target_mu bigint)
RETURNS bigint LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE current_row purchase_scopes%ROWTYPE; previous purchase_facts%ROWTYPE;
 apply_it boolean; delta bigint; fact bigint; is_bill boolean;
BEGIN
 IF p_scope IS NULL OR p_scope NOT IN ('total','output','input_video','input_image','input_audio','delivery')
    OR p_kind IS NULL OR p_kind NOT IN ('estimate','bill') OR p_revision IS NULL OR p_revision<=0 OR
    p_target_mu IS NULL OR p_target_mu<0 OR nullif(btrim(p_source),'') IS NULL
 THEN RAISE EXCEPTION 'invalid cost fact'; END IF;
 PERFORM 1 FROM attempts WHERE id=p_attempt AND account_id=p_account FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'purchase account mismatch'; END IF;
 IF EXISTS(SELECT 1 FROM purchase_scopes WHERE attempt_id=p_attempt AND (scope='total')<>(p_scope='total'))
 THEN RAISE EXCEPTION 'overlapping purchase coverage'; END IF;
 INSERT INTO purchase_sources(account_id,kind,source_ref,attempt_id,scope)
 VALUES(p_account,p_kind,p_source,p_attempt,p_scope) ON CONFLICT DO NOTHING;
 IF NOT EXISTS(SELECT 1 FROM purchase_sources WHERE account_id=p_account AND kind=p_kind AND source_ref=p_source
                  AND attempt_id=p_attempt AND scope=p_scope)
 THEN RAISE EXCEPTION 'source belongs to another purchase'; END IF;
 SELECT * INTO current_row FROM purchase_scopes WHERE attempt_id=p_attempt AND scope=p_scope FOR UPDATE;
 SELECT * INTO previous FROM purchase_facts WHERE attempt_id=p_attempt AND scope=p_scope AND kind=p_kind AND revision=p_revision;
 IF FOUND THEN
   IF (previous.account_id,previous.source_ref,previous.target_mu) IS DISTINCT FROM (p_account,p_source,p_target_mu)
   THEN RAISE EXCEPTION 'purchase revision conflict'; END IF;
   RETURN current_row.target_mu;
 END IF;
 is_bill:=p_kind='bill';
 apply_it:=current_row.attempt_id IS NULL OR (is_bill AND NOT current_row.confirmed)
         OR (is_bill=current_row.confirmed AND p_revision>current_row.revision);
 delta:=CASE WHEN apply_it THEN p_target_mu-coalesce(current_row.target_mu,0) ELSE 0 END;
 INSERT INTO purchase_facts(attempt_id,account_id,scope,kind,source_ref,revision,target_mu,applied,delta_mu)
 VALUES(p_attempt,p_account,p_scope,p_kind,p_source,p_revision,p_target_mu,apply_it,delta) RETURNING fact_id INTO fact;
 IF NOT apply_it THEN RETURN current_row.target_mu; END IF;
 INSERT INTO purchase_scopes(attempt_id,scope,confirmed,revision,target_mu,source_ref)
 VALUES(p_attempt,p_scope,is_bill,p_revision,p_target_mu,p_source)
 ON CONFLICT(attempt_id,scope) DO UPDATE SET confirmed=EXCLUDED.confirmed,revision=EXCLUDED.revision,
   target_mu=EXCLUDED.target_mu,source_ref=EXCLUDED.source_ref;
 -- 已确认免费也保留零额凭据，区分没有任何凭据的成本未知。
 INSERT INTO purchase_entries(attempt_id,source_ref,kind,delta_mu,evidence)
 VALUES(p_attempt,'fact:'||fact,
       CASE WHEN delta<0 THEN 'reversal' WHEN is_bill THEN 'adjustment' ELSE 'accrual' END,
       delta,jsonb_build_object('fact_id',fact,'scope',p_scope,'revision',p_revision,
                               'source_ref',p_source,'kind',p_kind,'target_mu',p_target_mu));
 RETURN p_target_mu;
END $$;

REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA relay FROM PUBLIC;
COMMIT;
