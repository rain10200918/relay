-- 08 · 供应商身份、经审批的目录、订单画幅、冻结请求与发单闸门。按 01..10 安装。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
-- 同一个供应商账户可含多个 Key。账户限流与采购资金从不同维度建模。
CREATE TABLE provider_scopes(
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), provider_code text NOT NULL CHECK(btrim(provider_code)<>''),
 external_ref text NOT NULL CHECK(btrim(external_ref)<>''), scope_bucket uuid UNIQUE REFERENCES quota_buckets,
 shared_pool uuid REFERENCES funding_pools, UNIQUE(provider_code,external_ref)
);
CREATE TABLE provider_credentials(
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),scope_id uuid NOT NULL REFERENCES provider_scopes,
 account_id uuid UNIQUE NOT NULL REFERENCES accounts,enabled boolean NOT NULL DEFAULT true,
 wallet_mode text NOT NULL DEFAULT 'shared' CHECK(wallet_mode IN ('shared','dedicated')),
 key_bucket uuid UNIQUE REFERENCES quota_buckets, UNIQUE(id,scope_id)
);
CREATE TRIGGER scope_fixed BEFORE UPDATE OR DELETE ON provider_scopes FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER credential_fixed BEFORE UPDATE OF id,scope_id,account_id,wallet_mode,key_bucket OR DELETE
 ON provider_credentials FOR EACH ROW EXECUTE FUNCTION forbid_edit();
-- 同一钱包只计算一次。资金归属必须在绑定发布前配置完毕。
CREATE TABLE provider_catalog(
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),scope_id uuid NOT NULL REFERENCES provider_scopes,
 upstream_model text NOT NULL CHECK(btrim(upstream_model)<>''), entry jsonb NOT NULL,
 catalog_digest text NOT NULL CHECK(catalog_digest ~ '^[a-f0-9]{64}$'),
 observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),source_ref text NOT NULL CHECK(btrim(source_ref)<>''),
 CHECK(jsonb_typeof(entry)='object' AND (entry->>'model') IS NOT DISTINCT FROM upstream_model),
 CHECK(catalog_digest=encode(sha256(convert_to(entry::text,'UTF8')),'hex')),
 UNIQUE(scope_id,upstream_model,catalog_digest), UNIQUE(id,scope_id,upstream_model)
);
CREATE TABLE provider_model_gate(
 scope_id uuid NOT NULL,upstream_model text NOT NULL,catalog_id uuid NOT NULL,
 state text NOT NULL CHECK(state IN ('enabled','blocked','review')),checked_at timestamptz NOT NULL,
 valid_until timestamptz NOT NULL,reviewer text NOT NULL CHECK(btrim(reviewer)<>''),
 PRIMARY KEY(scope_id,upstream_model), CHECK(valid_until>checked_at),
 FOREIGN KEY(catalog_id,scope_id,upstream_model) REFERENCES provider_catalog(id,scope_id,upstream_model)
);
CREATE TABLE provider_bindings(
 version_id uuid PRIMARY KEY REFERENCES route_versions,credential_id uuid NOT NULL,scope_id uuid NOT NULL,
 catalog_id uuid NOT NULL,upstream_model text NOT NULL,read_window_s int NOT NULL CHECK(read_window_s>=60),
 replay_window_s int NOT NULL DEFAULT 0 CHECK(replay_window_s>=0),
 approval_ref text NOT NULL CHECK(btrim(approval_ref)<>''),
 FOREIGN KEY(credential_id,scope_id) REFERENCES provider_credentials(id,scope_id),
 FOREIGN KEY(catalog_id,scope_id,upstream_model) REFERENCES provider_catalog(id,scope_id,upstream_model)
);
CREATE INDEX provider_bind_by_scope ON provider_bindings(scope_id,upstream_model);
CREATE TABLE provider_requests(
 attempt_id uuid PRIMARY KEY REFERENCES attempts,template_digest text NOT NULL CHECK(template_digest ~ '^[a-f0-9]{64}$'),
 wire_digest text NOT NULL CHECK(wire_digest ~ '^[a-f0-9]{64}$'),
 envelope_ref text NOT NULL CHECK(envelope_ref ~ '^vault://[A-Za-z0-9_./-]+$'),
 read_until timestamptz, sealed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE provider_replays(
 attempt_id uuid PRIMARY KEY REFERENCES provider_requests, approved_by text NOT NULL CHECK(btrim(approved_by)<>''),
 isolation_ref text NOT NULL CHECK(btrim(isolation_ref)<>''),issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK(expires_at>issued_at)
);
DO $immutable$
DECLARE n text;
BEGIN
 FOREACH n IN ARRAY ARRAY['provider_catalog','provider_bindings','provider_requests','provider_replays'] LOOP
  EXECUTE format('CREATE TRIGGER append_only BEFORE UPDATE OR DELETE ON relay.%I FOR EACH ROW EXECUTE FUNCTION relay.forbid_edit()',n);
 END LOOP;
END $immutable$;
-- 供应商账户层防止同一 taskId 被两把 Key 分别绑定到不同订单。
CREATE FUNCTION scope_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE real_id uuid;
BEGIN
 SELECT scope_id INTO real_id FROM provider_bindings WHERE version_id=NEW.version_id;
 IF FOUND THEN NEW.provider_scope:='provider/'||real_id; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER stamp_provider_scope BEFORE INSERT ON attempts FOR EACH ROW EXECUTE FUNCTION scope_attempt();

CREATE FUNCTION bind_provider() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE v route_versions%ROWTYPE; k provider_credentials%ROWTYPE; s provider_scopes%ROWTYPE;
 c provider_catalog%ROWTYPE; fund uuid;
BEGIN
 SELECT * INTO STRICT v FROM route_versions WHERE id=NEW.version_id FOR UPDATE;
 SELECT * INTO STRICT s FROM provider_scopes WHERE id=NEW.scope_id FOR UPDATE;
 SELECT * INTO STRICT k FROM provider_credentials WHERE id=NEW.credential_id;
 SELECT * INTO STRICT c FROM provider_catalog WHERE id=NEW.catalog_id;
 SELECT pool_id INTO STRICT fund FROM purchase_accounts WHERE account_id=k.account_id;
 IF EXISTS(SELECT FROM route_publications WHERE version_id=v.id)
   OR k.account_id<>v.account_id OR k.scope_id<>s.id OR NOT k.enabled OR v.upstream_model<>NEW.upstream_model
   OR v.evidence->>'catalog_digest' IS DISTINCT FROM c.catalog_digest
   OR NOT EXISTS(SELECT FROM accounts a JOIN channels ch ON ch.id=a.channel_id
                 WHERE a.id=v.account_id AND ch.adapter=s.provider_code)
   OR s.provider_code<>'starcreate' OR v.endpoint<>'https://starcreateai.com/api/open/v1'
   OR (SELECT terms FROM price_versions WHERE id=v.price_id) IS DISTINCT FROM '{"billing":"native"}'::jsonb
   OR (v.features->>'read_window_s')::int IS DISTINCT FROM NEW.read_window_s
 THEN RAISE EXCEPTION 'binding identity, native price or catalog mismatch'; END IF;
 IF (k.wallet_mode='shared' AND s.shared_pool IS DISTINCT FROM fund)
   OR (k.wallet_mode='dedicated' AND (fund IS NOT DISTINCT FROM s.shared_pool OR
       EXISTS(SELECT FROM purchase_accounts WHERE pool_id=fund AND account_id<>k.account_id)))
 THEN RAISE EXCEPTION 'wrong wallet pool'; END IF;
 IF NOT EXISTS(SELECT FROM quota_buckets WHERE id=s.scope_bucket AND kind='pool')
    OR NOT EXISTS(SELECT FROM quota_buckets WHERE id=k.key_bucket AND kind='account')
 THEN RAISE EXCEPTION 'missing provider buckets'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER binding_identity BEFORE INSERT ON provider_bindings FOR EACH ROW EXECUTE FUNCTION bind_provider();
CREATE FUNCTION check_publication31() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.state='active' AND EXISTS(SELECT FROM channels WHERE id=NEW.channel_id AND adapter='starcreate')
 AND NOT EXISTS(SELECT FROM provider_bindings b JOIN provider_scopes s ON s.id=b.scope_id
   JOIN provider_credentials k ON k.id=b.credential_id
   JOIN route_limits x ON x.version_id=b.version_id AND x.bucket_id=s.scope_bucket
   JOIN route_limits y ON y.version_id=b.version_id AND y.bucket_id=k.key_bucket
   WHERE b.version_id=NEW.current_version AND k.account_id=NEW.account_id)
 THEN RAISE EXCEPTION 'provider binding or poll buckets missing'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER require_provider BEFORE UPDATE OF current_version,state ON routes FOR EACH ROW EXECUTE FUNCTION check_publication31();
-- 将省略的画幅冻结到订单参数。重放时从旧任务读取已规范化值，不能引入新的默认画幅。
ALTER FUNCTION submit_order(uuid,uuid,text,uuid,text,jsonb,bigint,uuid,text,jsonb) RENAME TO submit_order_base;
ALTER FUNCTION submit_order_base(uuid,uuid,text,uuid,text,jsonb,bigint,uuid,text,jsonb) SECURITY INVOKER;
CREATE FUNCTION submit_order(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,p_params jsonb,
 p_cap bigint DEFAULT NULL,p_webhook uuid DEFAULT NULL,p_route text DEFAULT 'standard',p_imports jsonb DEFAULT '{}')
 RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER AS $$
DECLARE prev jsonb; caps jsonb; allowed jsonb; ratio text; res text:=p_params->>'resolution';
BEGIN
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 SELECT params INTO prev FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem;
 IF FOUND THEN
  IF NOT (p_params ? 'aspect_ratio') AND prev ? 'aspect_ratio' THEN
   p_params:=p_params||jsonb_build_object('aspect_ratio',prev->>'aspect_ratio');
  END IF;
 ELSE
  SELECT capabilities INTO STRICT caps FROM models WHERE id=p_model AND enabled FOR SHARE;
  IF caps ? 'resolutions' AND (caps->'resolutions' ? res) IS NOT TRUE THEN RAISE EXCEPTION 'unsupported resolution'; END IF;
  IF p_operation='video' AND ((p_params->>'duration')::int=-1 AND caps->>'supports_auto_duration'='false'
    OR ((p_params->>'duration')::int>0 AND jsonb_array_length(coalesce(caps->'durations','[]'))=0 AND
      ((p_params->>'duration')::int < (caps->>'min_duration')::int OR
       (p_params->>'duration')::int > (caps->>'max_duration')::int)))
    THEN RAISE EXCEPTION 'unsupported duration'; END IF;
  allowed:=coalesce(caps->'aspect_ratios_by_resolution'->res,caps->'aspect_ratios');
  IF p_params ? 'aspect_ratio' AND (jsonb_typeof(p_params->'aspect_ratio')<>'string' OR btrim(p_params->>'aspect_ratio')='')
  THEN RAISE EXCEPTION 'invalid aspect ratio'; END IF;
  ratio:=coalesce(p_params->>'aspect_ratio',caps->'default_aspect_ratio_by_resolution'->>res,caps->>'default_aspect_ratio');
  IF allowed IS NOT NULL OR ratio IS NOT NULL THEN
    IF ratio IS NULL OR jsonb_typeof(allowed) IS DISTINCT FROM 'array' OR NOT (allowed ? ratio)
    THEN RAISE EXCEPTION 'unsupported aspect ratio'; END IF;
    p_params:=p_params||jsonb_build_object('aspect_ratio',ratio);
  END IF;
  IF p_operation='video' AND jsonb_array_length(coalesce(caps->'durations','[]'))>0
    AND NOT (caps->'durations' @> jsonb_build_array(p_params->'duration'))
    AND (p_params->>'duration')::int<>-1 THEN RAISE EXCEPTION 'unsupported duration'; END IF;
  IF p_operation<>'video' AND caps ? 'output_counts'
    AND NOT (caps->'output_counts' @> jsonb_build_array(coalesce((p_params->>'count')::int,1)))
  THEN RAISE EXCEPTION 'unsupported output count'; END IF;
 END IF;
 RETURN submit_order_base(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap,p_webhook,p_route,p_imports);
END $$;
-- T2a 以不含 client_request_id 的稳定模板摘要占位。随后将完整 JSON 字节放入独立加密库。
CREATE FUNCTION seal_provider_request(p_attempt uuid,p_owner text,p_fence bigint,p_template text,p_wire text,
 p_ref text,p_until timestamptz DEFAULT NULL) RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER AS $$
DECLARE a attempts%ROWTYPE; b provider_bindings%ROWTYPE;
BEGIN
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt AND state='reserved' FOR UPDATE;
 SELECT * INTO STRICT b FROM provider_bindings WHERE version_id=a.version_id;
 PERFORM 1 FROM jobs j JOIN dispatch_tickets d ON d.attempt_id=j.attempt_id
 WHERE j.attempt_id=a.id AND j.kind='send' AND j.owner=p_owner AND j.fence=p_fence
   AND j.lease_until>clock_timestamp() AND j.done_at IS NULL AND d.request_digest=p_template
   AND d.revoked_at IS NULL AND d.permit_id IS NULL FOR UPDATE OF j;
 IF NOT FOUND OR (EXISTS(SELECT FROM attempt_inputs WHERE attempt_id=a.id) AND
    (p_until IS NULL OR p_until<=clock_timestamp()+make_interval(secs=>b.read_window_s)))
 THEN RAISE EXCEPTION 'expired claim, template conflict or short input'; END IF;
 INSERT INTO provider_requests(attempt_id,template_digest,wire_digest,envelope_ref,read_until)
 VALUES(a.id,p_template,p_wire,p_ref,p_until) ON CONFLICT DO NOTHING;
 IF NOT EXISTS(SELECT FROM provider_requests WHERE attempt_id=a.id AND template_digest=p_template
     AND wire_digest=p_wire AND envelope_ref=p_ref AND read_until IS NOT DISTINCT FROM p_until)
 THEN RAISE EXCEPTION 'wire request already sealed'; END IF;
 RETURN a.submit_ref;
END $$;

CREATE FUNCTION check_provider31(p_attempt uuid,p_sealed boolean) RETURNS text LANGUAGE plpgsql AS $$
DECLARE a attempts%ROWTYPE; t tasks%ROWTYPE; b provider_bindings%ROWTYPE; cfg jsonb; ratios jsonb;
 dur int; res text; imgs int; vids int; auds int; stamp timestamptz;
BEGIN
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt;
 SELECT * INTO b FROM provider_bindings WHERE version_id=a.version_id;
 IF NOT FOUND THEN
  IF EXISTS(SELECT FROM accounts k JOIN channels c ON c.id=k.channel_id
       WHERE k.id=a.account_id AND c.adapter='starcreate') THEN RETURN 'unbound'; END IF;
  RETURN NULL;
 END IF;
 -- 10_poll.sql 维护冷却。只挡新采购，不停用原单查证和转存。
 IF EXISTS(SELECT FROM poll_cooldowns pc WHERE pc.scope_id=b.scope_id AND pc.blocked_until>clock_timestamp())
 THEN RETURN 'provider_query_cooling'; END IF;
 SELECT * INTO STRICT t FROM tasks WHERE id=a.task_id;
 SELECT c.entry,g.valid_until INTO cfg,stamp FROM provider_catalog c
 JOIN provider_model_gate g ON g.catalog_id=c.id
 JOIN provider_credentials k ON k.id=b.credential_id
 WHERE c.id=b.catalog_id AND k.account_id=a.account_id AND k.enabled AND g.state='enabled'
   AND g.checked_at<=clock_timestamp() AND g.valid_until>clock_timestamp()
   AND c.observed_at<=g.checked_at FOR SHARE OF g,k;
 IF NOT FOUND THEN RETURN 'catalog_or_key_unavailable'; END IF;
 IF coalesce(btrim(t.params->>'prompt'),'')='' OR coalesce(t.params->>'mode','generate')<>'generate'
   OR t.operation='image_edit' OR t.input_count>128
   OR EXISTS(SELECT FROM task_inputs i JOIN attempt_inputs ai ON ai.attempt_id=a.id AND ai.ordinal=i.ordinal
             WHERE i.task_id=t.id AND (i.role NOT IN ('reference_image','reference_video','reference_audio') OR ai.transport<>'url'))
 THEN RETURN 'provider_input_mode'; END IF;
 res:=t.params->>'resolution';
 ratios:=coalesce(cfg->'aspectRatiosByResolution'->res,cfg->'aspectRatios');
 IF (ratios ? (t.params->>'aspect_ratio')) IS NOT TRUE
   OR (NOT (cfg ? 'resolutions') AND res IS DISTINCT FROM 'base')
   OR (cfg ? 'resolutions' AND (cfg->'resolutions' ? res) IS NOT TRUE)
   OR length(t.params->>'prompt')>coalesce((cfg->>'maxPromptLength')::int,2147483647)
 THEN RETURN 'provider_geometry_or_prompt'; END IF;
 IF t.operation='video' THEN
  dur:=(t.params->>'duration')::int;
  IF coalesce(cfg->>'modelType','video')<>'video' OR dur IS NULL OR dur<1 OR res IS NULL OR NOT (cfg ? 'resolutions')
   OR (CASE WHEN jsonb_array_length(coalesce(cfg->'durations','[]'))>0 THEN
      NOT (cfg->'durations' @> jsonb_build_array(dur))
    ELSE (dur BETWEEN (cfg->>'minDuration')::int AND (cfg->>'maxDuration')::int) IS NOT TRUE END)
  THEN RETURN 'provider_duration'; END IF;
 ELSIF cfg->>'modelType' IS DISTINCT FROM 'image' OR
    (cfg->>'outputCount')::int IS DISTINCT FROM coalesce((t.params->>'count')::int,1)
 THEN RETURN 'provider_output_count'; END IF;
 SELECT count(*) FILTER(WHERE media_type='image'),count(*) FILTER(WHERE media_type='video'),
   count(*) FILTER(WHERE media_type='audio') INTO imgs,vids,auds FROM task_inputs WHERE task_id=t.id;
 IF imgs NOT BETWEEN greatest((cfg->>'minImages')::int,coalesce((cfg->>'imageRequired')::boolean,false)::int)
    AND least(coalesce((cfg->>'maxImages')::int,0),(cfg->>'maxReferenceImages')::int)
 OR vids NOT BETWEEN greatest((cfg->>'minVideos')::int,coalesce((cfg->>'videoRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxVideos')::int,0)
 OR auds NOT BETWEEN greatest((cfg->>'minAudios')::int,coalesce((cfg->>'audioRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxAudios')::int,0)
 THEN RETURN 'provider_reference_count'; END IF;
 IF p_sealed AND NOT EXISTS(
   SELECT FROM provider_requests r JOIN dispatch_tickets d USING(attempt_id)
    WHERE r.attempt_id=p_attempt AND r.template_digest=d.request_digest
    AND (t.input_count=0 OR r.read_until>clock_timestamp()+make_interval(secs=>b.read_window_s)))
 THEN RETURN 'provider_seal_or_ttl'; END IF;
 IF stamp<=clock_timestamp() THEN RETURN 'catalog_expired'; END IF;
 RETURN NULL;
END $$;
ALTER FUNCTION dispatch_check(uuid) RENAME TO dispatch_check_base;
CREATE FUNCTION dispatch_check(p_attempt uuid) RETURNS text LANGUAGE plpgsql AS $$
DECLARE why text;
BEGIN
 why:=dispatch_check_base(p_attempt);
 IF why IS NOT NULL THEN RETURN why; END IF;
 RETURN check_provider31(p_attempt,EXISTS(SELECT FROM jobs WHERE attempt_id=p_attempt AND kind='send'));
END $$;
-- 独立的受控恢复。默认窗口 0，绝不换号。发放一张限时单用恢复凭据，不复用首发许可。
-- 仅在核验供应商书面幂等条款且完成旧出口隔离时，才可向隔离的恢复服务授权。
CREATE FUNCTION claim_provider_replay(p_attempt uuid,p_digest text,p_approval text,p_isolation text)
 RETURNS TABLE(original_id uuid,wire_ref text,send_before timestamptz) LANGUAGE plpgsql SECURITY DEFINER AS $$
DECLARE a attempts%ROWTYPE; t tasks%ROWTYPE; b provider_bindings%ROWTYPE; r provider_requests%ROWTYPE;
 at_ts timestamptz; cutoff timestamptz;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 SELECT * INTO STRICT b FROM provider_bindings WHERE version_id=a.version_id;
 IF b.replay_window_s=0 OR a.state<>'unknown' OR a.upstream_id IS NOT NULL OR a.sent_at IS NULL
   OR t.status<>'confirming' OR t.cancel_requested_at IS NOT NULL OR t.terminal_at IS NOT NULL
   OR EXISTS(SELECT FROM provider_replays WHERE attempt_id=a.id)
   OR nullif(btrim(p_approval),'') IS NULL OR nullif(btrim(p_isolation),'') IS NULL THEN RETURN; END IF;
 SELECT * INTO STRICT r FROM provider_requests WHERE attempt_id=a.id;
 IF r.wire_digest IS DISTINCT FROM p_digest OR check_provider31(a.id,true) IS NOT NULL THEN RETURN; END IF;
 PERFORM 1 FROM route_versions v JOIN routes x ON x.current_version=v.id
  JOIN channels c ON c.id=x.channel_id JOIN accounts k ON k.id=x.account_id
  JOIN price_versions p ON p.id=v.price_id JOIN route_health h ON h.version_id=v.id
  JOIN funding_holds f ON f.attempt_id=a.id JOIN funding_pools m ON m.id=f.pool_id
  JOIN holds l ON l.task_id=t.id JOIN tenants u ON u.id=t.tenant_id JOIN models z ON z.id=t.model_id
  WHERE v.id=a.version_id AND x.state='active' AND c.enabled AND k.enabled AND z.enabled AND u.enabled
   AND f.state='open' AND NOT m.paused AND l.state='open' AND h.breaker='closed'
   AND h.observed_at>clock_timestamp()-interval '2 minutes' AND h.price_checked_at>clock_timestamp()-interval '30 minutes'
   AND (m.external_until IS NULL OR m.external_until>clock_timestamp()+interval '3 seconds')
   AND (p.valid_to IS NULL OR p.valid_to>clock_timestamp()+interval '3 seconds')
   FOR SHARE OF x,c,k,f,m,h,l,u,z;
 IF NOT FOUND THEN RETURN; END IF;
 at_ts:=clock_timestamp();
 cutoff:=least(at_ts+interval '2 seconds',a.sent_at+make_interval(secs=>b.replay_window_s),t.deadline,t.queue_deadline,
   r.read_until-make_interval(secs=>b.read_window_s),
   (SELECT valid_until FROM provider_model_gate WHERE catalog_id=b.catalog_id));
 IF cutoff<=at_ts THEN RETURN; END IF;
 INSERT INTO provider_replays(attempt_id,approved_by,isolation_ref,issued_at,expires_at)
  VALUES(a.id,p_approval,p_isolation,at_ts,cutoff);
 RETURN QUERY SELECT a.submit_ref,r.envelope_ref,cutoff;
END $$;
-- 组装服务可读取请求号但没有网络出口。该标识不构成发单授权。
CREATE FUNCTION provider_request_id(p_attempt uuid,p_owner text,p_fence bigint)
 RETURNS uuid LANGUAGE sql SECURITY DEFINER AS $$
 SELECT a.submit_ref FROM attempts a JOIN provider_bindings b ON b.version_id=a.version_id
 JOIN jobs j ON j.attempt_id=a.id JOIN dispatch_tickets d ON d.attempt_id=a.id
 WHERE a.id=p_attempt AND a.state='reserved' AND j.kind='send'
   AND j.owner=p_owner AND j.fence=p_fence AND j.lease_until>clock_timestamp()
   AND j.done_at IS NULL AND d.permit_id IS NULL AND d.revoked_at IS NULL
$$;
-- 保留原签名。绑定星创的出口传完整字节摘要，旧渠道传原摘要，未封存不能绕行。
ALTER FUNCTION consume_dispatch(uuid,text) RENAME TO consume_dispatch_base;
ALTER FUNCTION consume_dispatch_base(uuid,text) SECURITY INVOKER;
CREATE FUNCTION consume_dispatch(p_permit uuid,p_digest text) RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER AS $$
DECLARE tpl text; wire text;
BEGIN
 SELECT r.template_digest,r.wire_digest INTO tpl,wire FROM dispatch_tickets d
  JOIN attempts a ON a.id=d.attempt_id JOIN provider_bindings b ON b.version_id=a.version_id
  LEFT JOIN provider_requests r ON r.attempt_id=a.id WHERE d.permit_id=p_permit;
 IF FOUND THEN
   IF wire IS NULL OR wire IS DISTINCT FROM p_digest THEN RAISE EXCEPTION 'wire digest mismatch'; END IF;
   RETURN consume_dispatch_base(p_permit,tpl);
 END IF;
 RETURN consume_dispatch_base(p_permit,p_digest);
END $$;

-- 恢复许可领取后，不能凭到期或一次拒单推定恢复出口已失去发包能力。
CREATE TABLE provider_replay_closures(
 attempt_id uuid PRIMARY KEY REFERENCES provider_replays,closed_by text NOT NULL CHECK(btrim(closed_by)<>''),
 barrier_ref text NOT NULL CHECK(btrim(barrier_ref)<>''),closed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TRIGGER replay_barrier_fixed BEFORE UPDATE OR DELETE ON provider_replay_closures
 FOR EACH ROW EXECUTE FUNCTION forbid_edit();
-- 仅核验过网络隔离的安全控制服务可执行。隔离证据与是否受理的业务证据分开。
CREATE FUNCTION close_provider_replay(p_attempt uuid,p_actor text,p_barrier text)
 RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER AS $$
BEGIN
 PERFORM 1 FROM attempts WHERE id=p_attempt FOR UPDATE;
 INSERT INTO provider_replay_closures(attempt_id,closed_by,barrier_ref)
  VALUES(p_attempt,p_actor,p_barrier) ON CONFLICT DO NOTHING;
 IF FOUND THEN RETURN true; END IF;
 IF NOT EXISTS(SELECT FROM provider_replay_closures WHERE attempt_id=p_attempt
    AND closed_by=p_actor AND barrier_ref=p_barrier)
 THEN RAISE EXCEPTION 'replay closure conflict'; END IF;
 RETURN false;
END $$;
CREATE FUNCTION check_replay_barrier() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE a uuid;
BEGIN
 IF TG_TABLE_NAME='attempts' THEN a:=NEW.id; ELSE a:=NEW.attempt_id; END IF;
 IF EXISTS(SELECT FROM provider_replays r LEFT JOIN provider_replay_closures c USING(attempt_id)
    WHERE r.attempt_id=a AND c.attempt_id IS NULL)
 THEN RAISE EXCEPTION 'recovery outlet not fenced'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER replay_terminal BEFORE UPDATE OF state ON attempts FOR EACH ROW
 WHEN (NEW.state IN ('rejected','failed','succeeded','canceled','voided'))
 EXECUTE FUNCTION check_replay_barrier();
CREATE TRIGGER replay_bill BEFORE UPDATE OF state,net_mu ON funding_holds FOR EACH ROW
 WHEN (NEW.state IN ('confirmed','void')) EXECUTE FUNCTION check_replay_barrier();

DO $perms$
DECLARE f regprocedure;
BEGIN
 FOR f IN SELECT oid::regprocedure FROM pg_proc WHERE pronamespace='relay'::regnamespace LOOP
  EXECUTE format('ALTER FUNCTION %s SET search_path TO pg_catalog,relay,pg_temp',f);
 END LOOP;
END $perms$;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA relay FROM PUBLIC;
REVOKE ALL ON ALL TABLES IN SCHEMA relay FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA relay FROM PUBLIC;
COMMIT;
