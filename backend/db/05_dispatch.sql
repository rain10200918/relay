-- 05 · PostgreSQL 18。依赖 01..04。金额均为 CNY 整数微元。
-- 业务函数由独立、无登录的受限所有者持有。运行端按 07 最小授权，不授予直接 DML。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE TABLE funding_pools (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), code text NOT NULL UNIQUE,
 approved_mu bigint NOT NULL CHECK(approved_mu>=0), held_mu bigint NOT NULL DEFAULT 0 CHECK(held_mu>=0),
 spent_mu bigint NOT NULL DEFAULT 0 CHECK(spent_mu>=0),
 safety_mu bigint NOT NULL DEFAULT 0 CHECK(safety_mu>=0),
 paused boolean NOT NULL DEFAULT false,
 -- 可选额外护栏。external_limit_mu 是财务确认的累计支出上限，与 approved_mu 同口径，不是一次余额。
 external_limit_mu bigint CHECK(external_limit_mu>=0), external_until timestamptz,
 CHECK((external_limit_mu IS NULL)=(external_until IS NULL))
);
CREATE TABLE purchase_accounts (
 account_id uuid PRIMARY KEY REFERENCES accounts, pool_id uuid NOT NULL REFERENCES funding_pools,
 UNIQUE(account_id,pool_id)
);
CREATE TRIGGER purchase_accounts_fixed BEFORE UPDATE OR DELETE ON purchase_accounts
 FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TABLE funding_holds (
 attempt_id uuid PRIMARY KEY REFERENCES attempts, pool_id uuid NOT NULL REFERENCES funding_pools,
 account_id uuid NOT NULL, cap_mu bigint NOT NULL CHECK(cap_mu>0),
 state text NOT NULL DEFAULT 'open' CHECK(state IN ('open','confirmed','void')),
 net_mu bigint NOT NULL DEFAULT 0 CHECK(net_mu>=0), revision bigint NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(), closed_at timestamptz,
 FOREIGN KEY (account_id,pool_id) REFERENCES purchase_accounts(account_id,pool_id),
 CHECK ((closed_at IS NULL)=(state='open')),
 CHECK ((state='confirmed' AND revision>0) OR (state<>'confirmed' AND revision=0 AND net_mu=0))
);
CREATE INDEX funding_open ON funding_holds(pool_id,created_at) WHERE state='open';
CREATE TABLE dispatch_tickets (
 attempt_id uuid PRIMARY KEY REFERENCES attempts, task_rev bigint NOT NULL,
 request_digest text NOT NULL CHECK(btrim(request_digest)<>''), reserve_until timestamptz NOT NULL,
 permit_id uuid UNIQUE, owner text, fence bigint, permit_until timestamptz,
 consumed_at timestamptz, revoked_at timestamptz, reason text,
 retryable boolean NOT NULL DEFAULT false, terminal_event text,
 CHECK((permit_id IS NULL)=(permit_until IS NULL)),
 CHECK(consumed_at IS NULL OR (permit_id IS NOT NULL AND revoked_at IS NULL AND consumed_at<permit_until))
);
CREATE INDEX dispatch_open_reserve ON dispatch_tickets(reserve_until)
 WHERE permit_id IS NULL AND revoked_at IS NULL;
CREATE INDEX dispatch_open_permit ON dispatch_tickets(permit_until)
 WHERE permit_id IS NOT NULL AND consumed_at IS NULL AND revoked_at IS NULL;
CREATE TABLE dispatch_evidence (
 attempt_id uuid NOT NULL REFERENCES attempts, event_key text NOT NULL CHECK(btrim(event_key)<>''),
 outcome text NOT NULL, evidence_ref text NOT NULL CHECK(btrim(evidence_ref)<>''),
 upstream_id text, retryable boolean NOT NULL, received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(attempt_id,event_key)
);
CREATE TRIGGER dispatch_evidence_fixed BEFORE UPDATE OR DELETE ON dispatch_evidence
 FOR EACH ROW EXECUTE FUNCTION forbid_edit();
-- 固定总价、单条、单张乘请求张数、按秒计费。其他条款或潜在附加费明确拒绝。
CREATE FUNCTION dispatch_cap(p_terms jsonb,p_params jsonb) RETURNS bigint
LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE mode text; seconds numeric; step_ms numeric; minimum_ms numeric; unit numeric; cost numeric; v text;
BEGIN
 IF p_terms IS NULL OR jsonb_typeof(p_terms)<>'object' THEN RAISE EXCEPTION 'buy terms required'; END IF;
 IF p_terms ? 'max_mu' AND (p_terms-'max_mu')='{}'::jsonb THEN
  IF (p_terms->>'max_mu') !~ '^[1-9][0-9]*$' OR p_terms->>'max_mu' IS NULL THEN RAISE EXCEPTION 'invalid fixed buy'; END IF;
  RETURN (p_terms->>'max_mu')::bigint;
 END IF;
 mode:=p_terms->>'billing';
 IF mode IS NULL OR mode NOT IN ('per_video','per_image','per_second') OR
    (p_terms-ARRAY['billing','unit_mu','step_ms','min_ms','basis'])<>'{}'::jsonb OR
    coalesce(p_terms->>'unit_mu','') !~ '^[1-9][0-9]*$' THEN RAISE EXCEPTION 'unsupported buy terms'; END IF;
 unit:=(p_terms->>'unit_mu')::numeric;
 IF mode<>'per_second' AND p_terms ?| ARRAY['step_ms','min_ms','basis'] THEN RAISE EXCEPTION 'unexpected buy parameter'; END IF;
 IF mode='per_video' THEN RETURN unit::bigint;
 ELSIF mode='per_image' THEN
  v:=coalesce(p_params->>'count','1');
  IF v !~ '^[1-9][0-9]*$' THEN RAISE EXCEPTION 'image count missing'; END IF;
  RETURN (unit*v::numeric)::bigint;
 END IF;
 IF coalesce(p_terms->>'basis','requested') NOT IN ('requested','actual') OR
    coalesce(p_terms->>'step_ms','1000') !~ '^[1-9][0-9]*$' OR
    coalesce(p_terms->>'min_ms','0') !~ '^[0-9]+$' THEN RAISE EXCEPTION 'invalid second terms'; END IF;
 v:=CASE WHEN p_params->>'duration'='-1' THEN p_params->>'max_duration' ELSE p_params->>'duration' END;
 IF v IS NULL OR v !~ '^[1-9][0-9]*$' THEN RAISE EXCEPTION 'unbounded buy'; END IF;
 seconds:=v::numeric; step_ms:=coalesce((p_terms->>'step_ms')::numeric,1000);
 minimum_ms:=coalesce((p_terms->>'min_ms')::numeric,0);
 cost:=round(unit*div(greatest(seconds*1000,minimum_ms)+step_ms-1,step_ms)*step_ms/1000);
 IF cost<=0 THEN RAISE EXCEPTION 'zero exposure requires separate policy'; END IF;
 RETURN cost::bigint;
END $$;

-- 合同按实际投递变体逐槽收费。取量与客户原片的销售量独立，两者都只读不可变快照。
CREATE FUNCTION buy_input_lines(p_attempt uuid,p_terms jsonb)
 RETURNS TABLE(pos int,component text,qty bigint,unit text,amount_mu bigint,details jsonb)
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE item record; rate_mu bigint; step_ms bigint; raw_qty bigint; calculated jsonb; k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['input_video_mu','input_audio_mu','input_image_mu','input_step_ms'] LOOP
  IF p_terms ? k AND coalesce(p_terms->>k,'') !~ '^[0-9]+$' THEN RAISE EXCEPTION 'invalid input fee'; END IF;
 END LOOP;
 step_ms:=coalesce((p_terms->>'input_step_ms')::bigint,1000);
 IF step_ms<1 THEN RAISE EXCEPTION 'invalid input step'; END IF;
 FOR item IN SELECT a.ordinal,a.variant_id,a.measured,i.media_type FROM attempt_inputs a JOIN task_inputs i
   ON i.task_id=a.task_id AND i.ordinal=a.ordinal WHERE a.attempt_id=p_attempt ORDER BY a.ordinal LOOP
   k:='input_'||item.media_type;
   rate_mu:=coalesce((p_terms->>(k||'_mu'))::bigint,0);
   IF rate_mu=0 THEN CONTINUE; END IF;
   pos:=item.ordinal; component:=k||':'||item.ordinal;
   IF item.media_type='image' THEN
    qty:=1; unit:='item'; amount_mu:=rate_mu;
    details:=jsonb_build_object('variant_id',item.variant_id,'unit_mu',rate_mu);
   ELSE
    raw_qty:=(item.measured->>'duration_ms')::bigint;
    IF raw_qty IS NULL OR raw_qty<=0 THEN RAISE EXCEPTION 'missing delivered input duration'; END IF;
    calculated:=sale_line(k,'second',raw_qty,rate_mu,step_ms);
    qty:=((calculated->>'quantity')::numeric*1000)::bigint; unit:='ms';
    amount_mu:=(calculated->>'amount_mu')::bigint;
    details:=calculated||jsonb_build_object('variant_id',item.variant_id);
   END IF;
   RETURN NEXT;
 END LOOP;
END $$;
CREATE FUNCTION purchase_ceiling(p_attempt uuid,p_terms jsonb,p_params jsonb) RETURNS bigint
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE base jsonb; amount numeric;
BEGIN
 IF p_terms ? 'max_mu' THEN RETURN dispatch_cap(p_terms,p_params); END IF;
 base:=p_terms-ARRAY['input_video_mu','input_image_mu','input_audio_mu','input_step_ms'];
 SELECT coalesce(sum(x.amount_mu),0) INTO amount FROM buy_input_lines(p_attempt,p_terms) x;
 RETURN dispatch_cap(base,p_params)+amount::bigint;
END $$;


-- 已锁订单及尝试。先复核身份、授权与时效，再锁资金池和全部名额。
-- 该函数只读业务值但持有行锁，T2a、T2b、出口消费均调用。
CREATE FUNCTION dispatch_check(p_attempt uuid) RETURNS text
LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; t tasks%ROWTYPE; v route_versions%ROWTYPE; cfg routes%ROWTYPE;
 pr price_versions%ROWTYPE; fh funding_holds%ROWTYPE; fp funding_pools%ROWTYPE; h holds%ROWTYPE;
 health route_health%ROWTYPE; floor_mu bigint; costs numeric; bps int; safety interval; n int;
 bound timestamptz; ts timestamptz;
BEGIN
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt;
 SELECT * INTO STRICT t FROM tasks WHERE id=a.task_id;
 IF t.status NOT IN ('queued','processing') OR t.cancel_requested_at IS NOT NULL OR
    t.stage='preparing_inputs' OR NOT EXISTS(SELECT 1 FROM dispatch_tickets x WHERE x.attempt_id=a.id
    AND x.task_rev=t.rev AND x.revoked_at IS NULL AND x.consumed_at IS NULL) THEN RETURN 'task_or_revision'; END IF;
 SELECT * INTO STRICT v FROM route_versions WHERE id=a.version_id;
 SELECT * INTO STRICT cfg FROM routes WHERE id=v.route_id FOR SHARE;
 IF cfg.state<>'active' OR cfg.current_version IS DISTINCT FROM v.id OR cfg.account_id<>a.account_id
   OR v.account_id<>a.account_id OR v.model_id<>t.model_id THEN RETURN 'route_changed'; END IF;
 PERFORM 1 FROM accounts ac JOIN channels ch ON ch.id=ac.channel_id JOIN models m ON m.id=t.model_id
    JOIN tenants ten ON ten.id=t.tenant_id
    WHERE ac.id=a.account_id AND ch.id=cfg.channel_id AND ac.enabled AND ch.enabled AND m.enabled AND ten.enabled
    FOR SHARE OF ac,ch,m,ten;
 IF NOT FOUND THEN RETURN 'identity_disabled'; END IF;
 SELECT * INTO health FROM route_health WHERE version_id=v.id FOR SHARE;
 IF NOT FOUND OR health.breaker<>'closed' THEN RETURN 'unhealthy'; END IF;
 SELECT * INTO STRICT pr FROM price_versions WHERE id=v.price_id;
 IF (pr.terms->>'billing'='per_second' AND (t.params->>'duration'='-1' OR pr.terms->>'basis'='actual')
   AND (v.features->>'duration_bound_verified') IS DISTINCT FROM 'true') THEN RETURN 'duration_not_guaranteed'; END IF;
 IF (pr.terms->>'billing' IN ('per_video','per_second') AND t.operation<>'video') OR
    (pr.terms->>'billing'='per_image' AND t.operation NOT IN ('image_generation','image_edit')) OR
    purchase_ceiling(a.id,pr.terms,t.params) IS DISTINCT FROM a.estimate_mu THEN RETURN 'cap_mismatch'; END IF;
 IF v.features ? 'operations' AND NOT (v.features->'operations' ? t.operation) THEN RETURN 'operation_unsupported'; END IF;
 IF v.features ? 'classes' AND NOT (v.features->'classes' ? t.route_class) THEN RETURN 'class_unsupported'; END IF;
 IF t.route_class='dedicated' AND NOT EXISTS (SELECT 1 FROM route_limits l JOIN quota_buckets b ON b.id=l.bucket_id
        WHERE l.version_id=v.id AND b.kind='reserved') THEN RETURN 'dedicated_pool_required'; END IF;
 floor_mu:=(t.quote->>'min_sale_mu')::bigint;
 -- 输入已固定，按原销售规则计入可证明的附加费，严禁使用 URL 上限替代。
 IF t.input_count>0 THEN
   SELECT floor_mu+coalesce(sum((e->>'amount_mu')::bigint),0)::bigint INTO floor_mu
    FROM jsonb_array_elements(sale_breakdown(t.id,NULL)) e;
 END IF;
 bps:=coalesce((cfg.policy->>'margin_bps')::int,1500);
 costs:=a.estimate_mu::numeric+coalesce((v.features->>'delivery_mu')::bigint,0);
 IF coalesce((v.features->>'delivery_mu')::bigint,0)<0 OR bps NOT BETWEEN 0 AND 10000 OR
     floor_mu IS NULL OR floor_mu<=0 THEN RETURN 'unproven_margin'; END IF;
 IF EXISTS(SELECT 1 FROM attempts prev LEFT JOIN funding_holds x ON x.attempt_id=prev.id
   WHERE prev.task_id=t.id AND prev.id<>a.id AND (x.state IS NULL OR x.state='open')) THEN RETURN 'unresolved_cost'; END IF;
 SELECT costs+coalesce(sum(x.net_mu),0) INTO costs FROM funding_holds x JOIN attempts prev ON prev.id=x.attempt_id
   WHERE prev.task_id=t.id AND prev.id<>a.id;
 IF 10000*(floor_mu::numeric-costs)<floor_mu::numeric*bps THEN RETURN 'margin_floor'; END IF;
 -- 固定素材身份和版本，授权有效期要覆盖安全窗口，不能只看入库时状态。
 PERFORM 1 FROM task_inputs i JOIN media_files f ON f.id=i.file_id JOIN media_blobs b ON b.id=i.blob_id
   JOIN attempt_inputs ai ON ai.attempt_id=a.id AND ai.ordinal=i.ordinal AND ai.blob_id=b.id
   JOIN media_variants mv ON mv.id=ai.variant_id
   WHERE i.task_id=t.id AND i.tenant_id=t.tenant_id AND ai.account_id=a.account_id
    AND i.released_at IS NULL AND f.state='ready' AND f.purpose='input' AND b.state='live' AND mv.state='ready'
   ORDER BY f.id,b.id,mv.id FOR SHARE OF i,f,b,mv;
 GET DIAGNOSTICS n=ROW_COUNT;
 IF n<>t.input_count THEN RETURN 'input_manifest'; END IF;
 PERFORM 1 FROM attempt_inputs ai JOIN provider_assets pa ON pa.id=ai.asset_id
   WHERE ai.attempt_id=a.id ORDER BY pa.id FOR SHARE OF pa;
 IF EXISTS(SELECT 1 FROM attempt_inputs ai JOIN provider_assets pa ON pa.id=ai.asset_id
   WHERE ai.attempt_id=a.id AND (pa.state<>'ready' OR pa.namespace_key IS DISTINCT FROM v.namespace_key
     OR pa.account_id<>a.account_id OR pa.variant_id<>ai.variant_id OR pa.tenant_id<>t.tenant_id))
    THEN RETURN 'asset_revoked'; END IF;
 SELECT * INTO STRICT fh FROM funding_holds WHERE attempt_id=a.id FOR UPDATE;
 SELECT * INTO STRICT fp FROM funding_pools WHERE id=fh.pool_id FOR UPDATE;
 IF fp.paused OR fh.account_id<>a.account_id OR fh.state<>'open' OR fh.cap_mu<>a.estimate_mu OR fp.held_mu<fh.cap_mu OR
    fp.spent_mu::numeric+fp.held_mu+fp.safety_mu>least(fp.approved_mu,fp.external_limit_mu)
    THEN RETURN 'funding_unavailable'; END IF;
 PERFORM 1 FROM route_limits rl JOIN quota_buckets b ON b.id=rl.bucket_id WHERE rl.version_id=v.id
    ORDER BY b.id FOR SHARE OF b;
 IF NOT EXISTS(SELECT 1 FROM route_limits rl JOIN quota_buckets b ON b.id=rl.bucket_id
    WHERE rl.version_id=v.id AND b.kind='pool') OR EXISTS(
    SELECT 1 FROM route_limits rl JOIN quota_buckets b ON b.id=rl.bucket_id
    LEFT JOIN reservations x ON x.attempt_id=a.id AND x.bucket_id=rl.bucket_id AND x.released_at IS NULL
    WHERE rl.version_id=v.id AND (x.units IS DISTINCT FROM 1 OR b.occupied>b.max_active OR b.occupied<1))
   OR EXISTS(SELECT 1 FROM reservations x WHERE x.attempt_id=a.id AND x.released_at IS NULL
    AND NOT EXISTS(SELECT 1 FROM route_limits rl WHERE rl.version_id=v.id AND rl.bucket_id=x.bucket_id))
   THEN RETURN 'incomplete_reservation'; END IF;
 SELECT * INTO h FROM holds WHERE task_id=t.id FOR SHARE;
 IF NOT FOUND OR h.state<>'open' OR h.amount_mu<floor_mu OR h.amount_mu>t.max_charge_mu OR h.amount_mu IS DISTINCT FROM (t.quote->>'hold_mu')::bigint THEN RETURN 'customer_hold'; END IF;
 ts:=clock_timestamp();
 IF t.deadline<=ts OR t.queue_deadline<=ts THEN RETURN 'deadline'; END IF;
 IF health.price_checked_at<ts-interval '30 minutes' OR health.observed_at<ts-interval '2 minutes'
    OR pr.valid_from>ts OR pr.valid_to<=ts OR fp.external_until<=ts THEN RETURN 'stale'; END IF;
 safety:=make_interval(secs=>greatest(60,coalesce((v.features->>'read_window_s')::integer,60)));
 bound:=ts+safety;
 IF EXISTS(SELECT 1 FROM task_inputs i JOIN media_files f ON f.id=i.file_id
    JOIN attempt_inputs ai ON ai.attempt_id=a.id AND ai.ordinal=i.ordinal
    JOIN media_variants mv ON mv.id=ai.variant_id LEFT JOIN provider_assets pa ON pa.id=ai.asset_id
    WHERE i.task_id=t.id AND (f.expires_at<=bound OR mv.expires_at<=bound OR pa.expires_at<=bound))
    THEN RETURN 'input_ttl'; END IF;
 RETURN NULL;
END $$;

-- T2a 固定身份和输入版本，预算与全部并发桶同事务获得。传入的金额仅是断言，不能替代重算。
CREATE FUNCTION reserve_dispatch(p_task uuid,p_version uuid,p_cap_mu bigint,p_digest text,p_inputs jsonb DEFAULT '[]')
RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; v route_versions%ROWTYPE; x uuid; n int; bound timestamptz; why text; fp_id uuid;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task FOR UPDATE;
 IF t.status<>'queued' OR t.stage IS DISTINCT FROM 'waiting_route' OR t.cancel_requested_at IS NOT NULL
   OR p_cap_mu IS NULL OR p_cap_mu<=0 OR coalesce(btrim(p_digest),'')=''
   OR jsonb_typeof(p_inputs) IS DISTINCT FROM 'array' OR jsonb_array_length(p_inputs)<>t.input_count
 THEN RAISE EXCEPTION 'order not ready or invalid request'; END IF;
 IF EXISTS(SELECT 1 FROM attempts a LEFT JOIN dispatch_tickets dt ON dt.attempt_id=a.id
      LEFT JOIN funding_holds fh ON fh.attempt_id=a.id WHERE a.task_id=t.id AND
   (a.state NOT IN ('failed','rejected','voided') OR fh.state IS NULL OR fh.state='open' OR
    (a.state<>'voided' AND dt.retryable IS NOT TRUE))) OR
   (SELECT count(*) FROM attempts WHERE task_id=t.id AND state<>'voided')>=2
   THEN RAISE EXCEPTION 'unresolved, non-retryable or exhausted'; END IF;
 SELECT coalesce(max(attempt_no),0)+1 INTO n FROM attempts WHERE task_id=t.id;
 SELECT * INTO STRICT v FROM route_versions WHERE id=p_version AND model_id=t.model_id;
 PERFORM 1 FROM routes WHERE id=v.route_id AND current_version=v.id AND state='active' FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'inactive route'; END IF;
 SELECT pool_id INTO STRICT fp_id FROM purchase_accounts WHERE account_id=v.account_id;
 bound:=least(clock_timestamp()+interval '30 seconds',t.queue_deadline,t.deadline);
 INSERT INTO attempts(task_id,model_id,attempt_no,version_id,provider_scope,state,estimate_mu,decision)
  VALUES(t.id,t.model_id,n,v.id,v.account_id::text||'/'||v.namespace_key,'reserved',p_cap_mu,
           jsonb_build_object('request_digest',p_digest,'buy_id',v.price_id,'pool_id',fp_id)) RETURNING id INTO x;
 INSERT INTO dispatch_tickets(attempt_id,task_rev,request_digest,reserve_until) VALUES(x,t.rev,p_digest,bound);
 INSERT INTO attempt_inputs(tenant_id,task_id,attempt_id,ordinal,blob_id,variant_id,account_id,asset_id,transport,payload_label)
  SELECT t.tenant_id,t.id,x,i.ordinal,i.blob_id,b.variant_id,v.account_id,b.asset_id,b.transport,b.payload_label
  FROM jsonb_to_recordset(p_inputs) AS b(ordinal int,variant_id uuid,asset_id uuid,transport text,payload_label text)
   JOIN task_inputs i ON i.task_id=t.id AND i.ordinal=b.ordinal
  WHERE i.released_at IS NULL AND i.tenant_id=t.tenant_id AND btrim(b.payload_label)<>''
  ORDER BY b.variant_id,b.asset_id;
 GET DIAGNOSTICS n=ROW_COUNT;
 IF n<>t.input_count THEN RAISE EXCEPTION 'manifest incomplete'; END IF;
 UPDATE funding_pools SET held_mu=held_mu+p_cap_mu
  WHERE id=fp_id AND NOT paused AND (external_until IS NULL OR external_until>clock_timestamp())
   AND spent_mu::numeric+held_mu+safety_mu+p_cap_mu<=least(approved_mu,external_limit_mu);
 IF NOT FOUND THEN RAISE EXCEPTION 'funding budget exhausted or paused'; END IF;
 INSERT INTO funding_holds(attempt_id,pool_id,account_id,cap_mu) VALUES(x,fp_id,v.account_id,p_cap_mu);
 PERFORM change_slots(x,true);
 why:=dispatch_check(x);
 IF why IS NOT NULL OR bound<=clock_timestamp() THEN RAISE EXCEPTION 'reservation denied: %',coalesce(why,'timeout'); END IF;
 INSERT INTO input_metering(task_id,attempt_id,price_id,side,component,ordinals,measured,billable_qty,unit,amount_mu)
 SELECT t.id,x,v.price_id,'buy',b.component,ARRAY[b.pos],b.details,b.qty,b.unit,b.amount_mu
 FROM price_versions pr CROSS JOIN LATERAL buy_input_lines(x,pr.terms) b WHERE pr.id=v.price_id;
 INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
 VALUES(t.id,x,'send','send:'||x,clock_timestamp()),(t.id,x,'watch_send','watch:'||x,bound);
 UPDATE jobs SET done_at=clock_timestamp() WHERE task_id=t.id AND kind='schedule' AND done_at IS NULL;
 RETURN x;
END $$;

-- 只有 T2b 创建的有效许可可进入 submitting。旧触发器仍引用原函数 OID。
CREATE OR REPLACE FUNCTION guard_submit() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE why text;
BEGIN
 IF NEW.state<>'submitting' THEN RETURN NEW; END IF;
 IF TG_OP='INSERT' OR OLD.state<>'reserved' THEN RAISE EXCEPTION 'require reserved first'; END IF;
 PERFORM 1 FROM tasks WHERE id=NEW.task_id FOR UPDATE;
 PERFORM 1 FROM dispatch_tickets d JOIN jobs j ON j.attempt_id=d.attempt_id AND j.kind='send'
 WHERE d.attempt_id=NEW.id AND d.permit_id IS NOT NULL AND d.permit_until>clock_timestamp()
   AND d.revoked_at IS NULL AND d.consumed_at IS NULL AND j.owner=d.owner AND j.fence=d.fence
   AND j.done_at IS NULL AND j.lease_until>clock_timestamp() FOR SHARE OF j;
 IF NOT FOUND OR NEW.next_poll_at IS NULL THEN RAISE EXCEPTION 'missing live send permit'; END IF;
 why:=dispatch_check(NEW.id);
 IF why IS NOT NULL THEN RAISE EXCEPTION 'final gate rejected: %',why; END IF;
 RETURN NEW;
END $$;

CREATE FUNCTION claim_send(p_attempt uuid,p_owner text) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE f bigint;
BEGIN
 IF coalesce(btrim(p_owner),'')='' THEN RAISE EXCEPTION 'empty owner'; END IF;
 UPDATE jobs j SET owner=p_owner,fence=j.fence+1,tries=j.tries+1,
   lease_until=least(clock_timestamp()+interval '15 seconds',d.reserve_until)
 FROM dispatch_tickets d
 WHERE d.attempt_id=p_attempt AND j.dedup_key='send:'||p_attempt AND j.attempt_id=p_attempt
   AND d.permit_id IS NULL AND d.revoked_at IS NULL AND d.reserve_until>clock_timestamp()
   AND j.done_at IS NULL AND (j.lease_until IS NULL OR j.lease_until<=clock_timestamp())
 RETURNING j.fence INTO f;
 IF NOT FOUND THEN RAISE EXCEPTION 'send work unavailable'; END IF;
 RETURN f;
END $$;

-- 内部入口，调用者已持有 task、attempt、ticket 锁。仅能撤回从未被唯一出口消费的许可。
CREATE FUNCTION dispatch_void(p_attempt uuid,p_reason text) RETURNS void
LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE fh funding_holds%ROWTYPE; task_uuid uuid; t tasks%ROWTYPE;
BEGIN
 UPDATE dispatch_tickets SET revoked_at=clock_timestamp(),reason=p_reason
   WHERE attempt_id=p_attempt AND consumed_at IS NULL AND revoked_at IS NULL;
 IF NOT FOUND THEN RAISE EXCEPTION 'cannot void spent or revoked permit'; END IF;
 UPDATE attempts SET state='voided',finished_at=clock_timestamp(),next_poll_at=NULL
   WHERE id=p_attempt AND state IN ('reserved','submitting') RETURNING task_id INTO STRICT task_uuid;
 UPDATE funding_holds SET state='void',closed_at=clock_timestamp()
   WHERE attempt_id=p_attempt AND state='open' RETURNING * INTO STRICT fh;
 UPDATE funding_pools SET held_mu=held_mu-fh.cap_mu WHERE id=fh.pool_id;
 PERFORM change_slots(p_attempt,false);
 UPDATE jobs SET done_at=clock_timestamp() WHERE attempt_id=p_attempt AND done_at IS NULL;
 SELECT * INTO STRICT t FROM tasks WHERE id=task_uuid;
 IF t.terminal_at IS NOT NULL THEN RETURN; END IF;
 IF t.cancel_requested_at IS NOT NULL OR t.deadline<=clock_timestamp() OR t.queue_deadline<=clock_timestamp() THEN
   PERFORM close_unfulfilled(t.tenant_id,t.id,CASE WHEN t.cancel_requested_at IS NULL THEN 'failed' ELSE 'canceled' END,p_reason);
 ELSE
   UPDATE tasks SET status='queued',stage='waiting_route' WHERE id=task_uuid;
   INSERT INTO jobs(task_id,kind,dedup_key,due_at)
    VALUES(task_uuid,'schedule','reschedule:'||p_attempt,clock_timestamp()+interval '1 second');
 END IF;
END $$;

CREATE FUNCTION authorize_dispatch(p_attempt uuid,p_owner text,p_fence bigint) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; t tasks%ROWTYPE; d dispatch_tickets%ROWTYPE; j jobs%ROWTYPE;
 why text; at_time timestamptz; expires timestamptz; pid uuid:=gen_random_uuid(); new_rev bigint;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 SELECT * INTO STRICT d FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 IF a.state<>'reserved' OR d.permit_id IS NOT NULL OR d.revoked_at IS NOT NULL THEN RETURN NULL; END IF;
 SELECT * INTO STRICT j FROM jobs WHERE dedup_key='send:'||a.id FOR UPDATE;
 IF j.done_at IS NOT NULL OR j.owner IS NULL OR j.owner IS DISTINCT FROM p_owner OR j.fence IS DISTINCT FROM p_fence
    OR j.lease_until IS NULL OR j.lease_until<=clock_timestamp() THEN RETURN NULL; END IF;
 why:=dispatch_check(a.id);
 at_time:=clock_timestamp(); expires:=least(d.reserve_until,j.lease_until,t.deadline,t.queue_deadline,at_time+interval '5 seconds');
 IF why IS NOT NULL OR expires<=at_time THEN
  PERFORM dispatch_void(a.id,coalesce(why,'lease_expired')); RETURN NULL;
 END IF;
 UPDATE dispatch_tickets SET permit_id=pid,owner=p_owner,fence=p_fence,permit_until=expires WHERE attempt_id=a.id;
 UPDATE attempts SET state='submitting',next_poll_at=expires WHERE id=a.id AND state='reserved';
 IF NOT FOUND THEN RAISE EXCEPTION 'send ownership lost'; END IF;
 UPDATE tasks SET status='processing' WHERE id=t.id RETURNING rev INTO new_rev;
 UPDATE dispatch_tickets SET task_rev=new_rev WHERE attempt_id=a.id;
 UPDATE jobs SET done_at=clock_timestamp() WHERE id=j.id;
 UPDATE jobs SET due_at=expires WHERE dedup_key='watch:'||a.id;
 INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at) VALUES(t.id,a.id,'verify','verify:'||a.id,expires);
 RETURN pid;
END $$;

-- 仅受控出口可执行。只可在独立事务成功提交、核对出口时窗和限速后发一次。
CREATE FUNCTION consume_dispatch(p_permit uuid,p_digest text) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; d dispatch_tickets%ROWTYPE; why text; ts timestamptz;
BEGIN
 PERFORM 1 FROM tasks WHERE id=(SELECT t.task_id FROM attempts t JOIN dispatch_tickets x ON x.attempt_id=t.id
   WHERE x.permit_id=p_permit) FOR UPDATE;
 IF NOT FOUND THEN RETURN NULL; END IF;
 SELECT * INTO STRICT a FROM attempts WHERE id=(SELECT attempt_id FROM dispatch_tickets WHERE permit_id=p_permit) FOR UPDATE;
 SELECT * INTO STRICT d FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 IF d.consumed_at IS NOT NULL OR d.revoked_at IS NOT NULL OR a.state<>'submitting' THEN RETURN NULL; END IF;
 IF d.request_digest IS DISTINCT FROM p_digest THEN RAISE EXCEPTION 'request digest mismatch'; END IF;
 why:=dispatch_check(a.id); ts:=clock_timestamp();
 IF why IS NOT NULL OR d.permit_until<=ts THEN
   PERFORM dispatch_void(a.id,coalesce(why,'permit_expired')); RETURN NULL;
 END IF;
 UPDATE dispatch_tickets SET consumed_at=ts WHERE attempt_id=a.id AND consumed_at IS NULL AND revoked_at IS NULL;
 IF NOT FOUND THEN RETURN NULL; END IF;
 UPDATE attempts SET sent_at=ts,next_poll_at=ts+interval '15 seconds' WHERE id=a.id;
 UPDATE jobs SET done_at=ts WHERE dedup_key='watch:'||a.id;
 UPDATE jobs SET due_at=ts+interval '15 seconds' WHERE dedup_key='verify:'||a.id;
 RETURN a.submit_ref;
END $$;

-- 没有回执不能推断失败。监督程序到期调用本函数，已消费的许可仅登记查证。
CREATE FUNCTION recover_dispatch(p_attempt uuid) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; d dispatch_tickets%ROWTYPE; ts timestamptz;
BEGIN
 PERFORM 1 FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 SELECT * INTO STRICT d FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 ts:=clock_timestamp();
 IF a.state NOT IN ('reserved','submitting','unknown','accepted','running') THEN RETURN a.state; END IF;
 IF d.consumed_at IS NULL THEN
   IF coalesce(d.permit_until,d.reserve_until)<=ts THEN PERFORM dispatch_void(a.id,'expired_unsent'); RETURN 'voided'; END IF;
   RETURN a.state;
 END IF;
 IF a.next_poll_at IS NOT NULL AND a.next_poll_at>ts THEN RETURN a.state; END IF;
 IF a.state='submitting' THEN
   UPDATE attempts SET state='unknown',next_poll_at=ts WHERE id=a.id;
   UPDATE tasks SET status='confirming' WHERE id=a.task_id AND terminal_at IS NULL;
   a.state:='unknown';
 END IF;
 INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
 VALUES(a.task_id,a.id,'verify','verify:'||a.id,ts)
 ON CONFLICT(dedup_key) DO UPDATE SET done_at=NULL,due_at=excluded.due_at;
 RETURN a.state;
END $$;

CREATE FUNCTION request_cancel(p_task uuid) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; t tasks%ROWTYPE; d dispatch_tickets%ROWTYPE;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=p_task FOR UPDATE;
 IF t.terminal_at IS NOT NULL OR t.status='transferring' THEN RETURN t.status; END IF;
 IF t.cancel_requested_at IS NULL THEN UPDATE tasks SET cancel_requested_at=clock_timestamp() WHERE id=t.id; END IF;
 SELECT * INTO a FROM attempts WHERE task_id=p_task AND state IN ('reserved','submitting','unknown','accepted','running')
    FOR UPDATE;
 IF NOT FOUND THEN
   PERFORM close_unfulfilled(t.tenant_id,t.id,'canceled','client_cancel'); RETURN 'canceled';
 END IF;
 SELECT * INTO STRICT d FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 IF d.consumed_at IS NULL THEN
   PERFORM dispatch_void(a.id,'client_cancel'); RETURN 'canceled';
 END IF;
 INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
 VALUES(t.id,a.id,'cancel','cancel:'||a.id,clock_timestamp()) ON CONFLICT(dedup_key) DO NOTHING;
 RETURN 'pending';
END $$;

-- 消费后的终态收敛。可信回执由协议适配器验签并关联账号/请求号后传入。
-- rejected 只接受明确未受理的拒绝证据。重试还需原出口已隔离、无未决费用。
CREATE FUNCTION converge_dispatch(p_attempt uuid,p_event text,p_state text,p_evidence text,
 p_upstream_id text DEFAULT NULL,p_retryable boolean DEFAULT false) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t tasks%ROWTYPE; a attempts%ROWTYPE; d dispatch_tickets%ROWTYPE;
 e dispatch_evidence%ROWTYPE; ts timestamptz; upstream text; retry boolean;
BEGIN
 IF p_state IS NULL OR p_state NOT IN ('unknown','accepted','running','failed','canceled','rejected','succeeded')
   OR p_retryable IS NULL OR (p_retryable AND p_state NOT IN ('failed','rejected')) OR
   coalesce(btrim(p_event),'')='' OR coalesce(btrim(p_evidence),'')='' OR btrim(p_upstream_id)=''
 THEN RAISE EXCEPTION 'invalid or missing outcome evidence'; END IF;
 SELECT * INTO STRICT t FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 SELECT * INTO STRICT d FROM dispatch_tickets WHERE attempt_id=a.id FOR UPDATE;
 IF d.consumed_at IS NULL OR d.revoked_at IS NOT NULL THEN RAISE EXCEPTION 'never consumed'; END IF;
 INSERT INTO dispatch_evidence(attempt_id,event_key,outcome,evidence_ref,upstream_id,retryable)
 VALUES(a.id,p_event,p_state,p_evidence,p_upstream_id,p_retryable) ON CONFLICT DO NOTHING;
 IF NOT FOUND THEN
  SELECT * INTO STRICT e FROM dispatch_evidence WHERE attempt_id=a.id AND event_key=p_event;
  IF (e.outcome,e.evidence_ref,e.upstream_id,e.retryable) IS DISTINCT FROM (p_state,p_evidence,p_upstream_id,p_retryable)
    THEN RAISE EXCEPTION 'conflicting event replay'; END IF;
  RETURN a.state;
 END IF;
 IF a.upstream_id IS NOT NULL AND p_upstream_id IS NOT NULL AND a.upstream_id<>p_upstream_id
    THEN RAISE EXCEPTION 'different upstream identity'; END IF;
 upstream:=coalesce(a.upstream_id,p_upstream_id);
 IF a.state IN ('succeeded','failed','rejected','canceled') THEN
   IF p_state NOT IN ('unknown','accepted','running') AND a.state<>p_state
    THEN RAISE EXCEPTION 'conflicting terminal evidence'; END IF;
   RETURN a.state;
 END IF;
 IF a.state NOT IN ('submitting','unknown','accepted','running') THEN RAISE EXCEPTION 'invalid dispatch state'; END IF;
 IF (a.state IN ('accepted','running') AND p_state='unknown') OR (a.state='running' AND p_state='accepted') THEN RETURN a.state; END IF;
 IF (p_state IN ('accepted','running') AND upstream IS NULL) OR (p_state='rejected' AND a.state IN ('accepted','running'))
   THEN RAISE EXCEPTION 'invalid supplier transition'; END IF;
 ts:=clock_timestamp();
 IF p_state IN ('unknown','accepted','running') THEN
   UPDATE attempts SET state=p_state,upstream_id=upstream,next_poll_at=ts+interval '15 seconds' WHERE id=a.id;
   UPDATE tasks SET status=CASE WHEN p_state='unknown' THEN 'confirming' ELSE 'processing' END
     WHERE id=t.id AND terminal_at IS NULL;
   INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
    VALUES(t.id,a.id,'verify','verify:'||a.id,ts+interval '15 seconds')
    ON CONFLICT(dedup_key) DO UPDATE SET done_at=NULL,due_at=excluded.due_at;
   RETURN p_state;
 END IF;
 -- 成功、明确终结或确认未受理才释放并发。采购费用未明确时保留资金占用。
 UPDATE attempts SET state=p_state,upstream_id=upstream,next_poll_at=NULL,finished_at=ts WHERE id=a.id;
 PERFORM change_slots(a.id,false);
 UPDATE jobs SET done_at=ts WHERE attempt_id=a.id AND done_at IS NULL;
 SELECT p_retryable AND t.terminal_at IS NULL AND t.cancel_requested_at IS NULL AND least(t.deadline,t.queue_deadline)>ts
    AND (SELECT count(*) FROM attempts WHERE task_id=t.id AND state<>'voided')<2
    AND EXISTS(SELECT 1 FROM funding_holds WHERE attempt_id=a.id AND state='confirmed') INTO retry;
 UPDATE dispatch_tickets SET terminal_event=p_event,retryable=retry WHERE attempt_id=a.id;
 IF EXISTS(SELECT 1 FROM funding_holds WHERE attempt_id=a.id AND state='open') THEN
   INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
    VALUES(t.id,a.id,'reconcile','reconcile:'||a.id,ts);
 END IF;
 IF t.terminal_at IS NOT NULL THEN RETURN p_state; END IF;
 IF p_state='succeeded' THEN
   UPDATE tasks SET status='transferring' WHERE id=t.id;
   INSERT INTO jobs(task_id,attempt_id,kind,dedup_key,due_at)
     VALUES(t.id,a.id,'transfer','transfer:'||a.id,ts);
 ELSIF retry THEN
   UPDATE tasks SET status='queued',stage='waiting_route' WHERE id=t.id;
   INSERT INTO jobs(task_id,kind,dedup_key,due_at) VALUES(t.id,'schedule','retry:'||a.id,ts+interval '1 second');
 ELSE
   PERFORM close_unfulfilled(t.tenant_id,t.id,
    CASE WHEN p_state='canceled' OR (p_state='rejected' AND t.cancel_requested_at IS NOT NULL)
      THEN 'canceled' ELSE 'failed' END,'upstream_'||p_state);
 END IF;
 RETURN p_state;
END $$;

-- 同一尝试的正式整单账单通过 04 的目标净额机制入账。只按最新确认净额差修正预算。
CREATE FUNCTION confirm_procurement(p_attempt uuid,p_net_mu bigint,p_revision bigint,p_source text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE a attempts%ROWTYPE; fh funding_holds%ROWTYPE; latest bigint; delta bigint; ver bigint; released bigint;
BEGIN
 PERFORM 1 FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 IF NOT EXISTS(SELECT 1 FROM dispatch_tickets WHERE attempt_id=a.id AND consumed_at IS NOT NULL)
   THEN RAISE EXCEPTION 'charge before consumption'; END IF;
 SELECT * INTO STRICT fh FROM funding_holds WHERE attempt_id=a.id FOR UPDATE;
 IF fh.state='void' THEN RAISE EXCEPTION 'void procurement'; END IF;
 PERFORM post_purchase(a.id,a.account_id,'total','bill',p_source,p_revision,p_net_mu);
 SELECT target_mu,revision INTO STRICT latest,ver FROM purchase_scopes WHERE attempt_id=a.id AND scope='total' AND confirmed;
 IF fh.state='confirmed' AND fh.revision=ver THEN RETURN 0; END IF;
 delta:=latest-fh.net_mu;
 released:=CASE WHEN fh.state='open' THEN fh.cap_mu ELSE 0 END;
 UPDATE funding_pools SET held_mu=held_mu-released,spent_mu=spent_mu+delta,
   paused=paused OR latest>fh.cap_mu OR
    spent_mu::numeric+delta+held_mu-released+safety_mu>least(approved_mu,external_limit_mu)
 WHERE id=fh.pool_id;
 UPDATE funding_holds SET state='confirmed',net_mu=latest,revision=ver,closed_at=coalesce(closed_at,clock_timestamp())
   WHERE attempt_id=a.id;
 UPDATE jobs SET done_at=clock_timestamp() WHERE dedup_key='reconcile:'||a.id AND done_at IS NULL;
 IF latest>fh.cap_mu THEN
  INSERT INTO outbox(aggregate_id,event_type,dedup_key,body) VALUES(a.id,'funding.overrun',
   'funding.overrun:'||a.id||':'||ver,jsonb_build_object('pool_id',fh.pool_id,'attempt_id',a.id,'excess_mu',latest-fh.cap_mu));
 END IF;
 RETURN delta;
END $$;
CREATE VIEW funding_drift AS
 SELECT p.id,p.held_mu,p.spent_mu,coalesce(sum(h.cap_mu) FILTER(WHERE h.state='open'),0) expected_held,
 coalesce(sum(h.net_mu) FILTER(WHERE h.state='confirmed'),0) expected_spent
 FROM funding_pools p LEFT JOIN funding_holds h ON p.id=h.pool_id GROUP BY p.id
 HAVING p.held_mu<>coalesce(sum(h.cap_mu) FILTER(WHERE h.state='open'),0)
 OR p.spent_mu<>coalesce(sum(h.net_mu) FILTER(WHERE h.state='confirmed'),0);
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA relay FROM PUBLIC;
COMMIT;
