-- 23 · 三种公开模型各自共用一份销售合同，采购仍按独立路由版本、原币和钱包计量。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- listed 决定能否接新单，enabled 同时约束旧单发单。升级时不能停用未发出的旧单。
ALTER TABLE models ADD COLUMN listed boolean NOT NULL DEFAULT true;

CREATE FUNCTION guard_listed_product() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF NOT EXISTS(SELECT FROM models WHERE id=NEW.model_id AND listed)
 THEN RAISE EXCEPTION 'product retired'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER new_order_product BEFORE INSERT ON tasks
 FOR EACH ROW EXECUTE FUNCTION guard_listed_product();

-- 精确映射到平台型号。型号 ID 变化须显式审核，禁止按上游名称模糊匹配。
CREATE FUNCTION pokoo_product(p_upstream text) RETURNS text
 LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT CASE p_upstream
   WHEN 'KOKO-seedance-2.6' THEN 'seedance-2.6'
   WHEN 'KOKO-seedance-2.5-full' THEN 'seedance-2.5'
   WHEN 'KOKO-happywan-FLQZ-720p' THEN 'happywan'
 END
$$;

-- 升级 22 使用增量版本。原身份、合同、资金池、凭据、目录、订单和历史账单不改写。
-- 旧凭据停用期间不创建新版本。恢复后再次运行初始化即可完成挂接。
CREATE FUNCTION link_pokoo_legacy(p_scope uuid) RETURNS void
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE old record; product uuid; buy uuid; rt uuid; ver uuid; pending boolean;
BEGIN
 FOR old IN
   SELECT r.*,v.upstream_model,v.price_id,m.enabled AS old_enabled,k.enabled AS credential_enabled
   FROM routes r JOIN route_versions v ON v.id=r.current_version
   JOIN models m ON m.id=r.model_id JOIN provider_bindings b ON b.version_id=v.id
   JOIN provider_credentials k ON k.id=b.credential_id
   WHERE b.scope_id=p_scope AND m.code='pokoo-'||pokoo_product(v.upstream_model)
   ORDER BY r.id FOR UPDATE OF r,m
 LOOP
   SELECT id INTO STRICT product FROM models WHERE code=pokoo_product(old.upstream_model) AND media='video' AND listed;
   IF old.credential_enabled AND NOT EXISTS(SELECT FROM routes
       WHERE model_id=product AND account_id=old.account_id AND lane=old.lane)
   THEN
     INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,valid_to,source)
     SELECT product,side,rule_code,revision,terms,valid_from,valid_to,source FROM price_versions
       WHERE id=old.price_id RETURNING id INTO buy;
     INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers,output_count,tick)
     SELECT buy,account_id,upstream_model,catalog_digest,rate_id,billing,tiers,output_count,tick FROM native_tariffs
       WHERE price_id=old.price_id;
     INSERT INTO routes(model_id,channel_id,account_id,lane,weight,policy)
       VALUES(product,old.channel_id,old.account_id,old.lane,old.weight,old.policy) RETURNING id INTO rt;
     INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,
                                features,price_id,evidence,namespace_key)
     SELECT rt,product,revision,upstream_model,endpoint,adapter_revision,features,buy,
       evidence||jsonb_build_object('previous_version',id),namespace_key
       FROM route_versions WHERE id=old.current_version RETURNING id INTO ver;
     INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,
                                  read_window_s,approval_ref,replay_window_s)
     SELECT ver,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref,replay_window_s
       FROM provider_bindings WHERE version_id=old.current_version;
     INSERT INTO route_limits SELECT ver,bucket_id FROM route_limits WHERE version_id=old.current_version;
     INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,resume_at,stats)
       SELECT ver,breaker,observed_at,price_checked_at,resume_at,stats FROM route_health
       WHERE version_id=old.current_version;
     UPDATE routes SET state=CASE WHEN old.old_enabled THEN old.state ELSE 'paused' END,current_version=ver WHERE id=rt;
   END IF;
   SELECT EXISTS(SELECT FROM tasks WHERE model_id=old.model_id AND terminal_at IS NULL) INTO pending;
   UPDATE models SET listed=false,enabled=enabled AND (pending OR NOT old.credential_enabled) WHERE id=old.model_id;
   IF NOT pending AND old.credential_enabled THEN
     UPDATE routes SET state='draining' WHERE id=old.id AND state='active';
   END IF;
 END LOOP;
END $$;

SELECT link_pokoo_legacy(id) FROM provider_scopes WHERE provider_code='pokoo' AND external_ref='local-POK-02';

-- 新版本只能映射到审核过的型号。
CREATE FUNCTION guard_pokoo_product() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF NOT EXISTS(SELECT FROM route_versions v JOIN models m ON m.id=v.model_id WHERE v.id=NEW.version_id
     AND m.media='video' AND m.code=pokoo_product(NEW.upstream_model))
 THEN RAISE EXCEPTION 'Pokoo product mismatch'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER verify_pokoo_product AFTER INSERT ON provider_bindings FOR EACH ROW
 WHEN (is_pokoo_scope(NEW.scope_id)) EXECUTE FUNCTION guard_pokoo_product();

CREATE OR REPLACE FUNCTION init_pokoo_local(catalog jsonb,maxactive int) RETURNS uuid
 LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE channel uuid; acct uuid; pool uuid; sb uuid; kb uuid; sc uuid; cred uuid; fx uuid;
 r record; entry_json jsonb; tiers jsonb; dig text; product uuid;
 cat uuid; buy uuid; rt uuid; ver uuid;
BEGIN
 IF jsonb_typeof(catalog) IS DISTINCT FROM 'array' OR jsonb_array_length(catalog)<>3 OR
    maxactive IS NULL OR maxactive NOT BETWEEN 1 AND 10000
 THEN RAISE EXCEPTION 'invalid Pokoo mock configuration'; END IF;
 PERFORM pg_advisory_xact_lock(2881733);
 SELECT id INTO sc FROM provider_scopes WHERE provider_code='pokoo' AND external_ref='local-POK-02';
 IF FOUND THEN
   IF (SELECT count(DISTINCT p.upstream_model) FROM provider_bindings b JOIN provider_catalog p ON p.id=b.catalog_id
       JOIN routes rt0 ON rt0.current_version=b.version_id WHERE b.scope_id=sc
       AND EXISTS(SELECT FROM jsonb_array_elements(catalog) x WHERE x=p.entry))<>3
   THEN RAISE EXCEPTION 'changed Pokoo mock catalog requires review'; END IF;
   PERFORM link_pokoo_legacy(sc);
   RETURN sc;
 END IF;
 INSERT INTO channels(code,supplier,adapter) VALUES('POK-02','Pokoo · KOKO','pokoo') RETURNING id INTO channel;
 INSERT INTO accounts(channel_id,alias,secret_ref)
  VALUES(channel,'K-02','mock://isolated/POK-02') RETURNING id INTO acct;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('pok-02-scope','pool',maxactive) RETURNING id INTO sb;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('pok-02-key','account',maxactive) RETURNING id INTO kb;
 INSERT INTO funding_pools(code,approved_mu) VALUES('pok-02-funds',10000000000) RETURNING id INTO pool;
 INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,pool);
 INSERT INTO provider_scopes(provider_code,external_ref,scope_bucket,shared_pool)
  VALUES('pokoo','local-POK-02',sb,pool) RETURNING id INTO sc;
 INSERT INTO provider_credentials(scope_id,account_id,key_bucket) VALUES(sc,acct,kb) RETURNING id INTO cred;
 INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
  VALUES(acct,'KOKO_POINTS',1000000,10,'pokoo-docs-10-points-per-yuan') RETURNING id INTO fx;

 -- 本地只开放审核后的三种 720p 按条视频合同，公开报价不自动修改采购上限。
 FOR r IN SELECT * FROM (VALUES
  ('KOKO-seedance-2.6',60,4,30,30,'[]'::jsonb),
  ('KOKO-seedance-2.5-full',53,5,30,30,'[5,6,8,10,12,15,20,25,30]'::jsonb),
  ('KOKO-happywan-FLQZ-720p',55,4,45,50,'[]'::jsonb)
 ) x(up,points,min_secs,max_secs,images,durations) LOOP
   SELECT value INTO STRICT entry_json FROM jsonb_array_elements(catalog) WHERE value->>'model'=r.up;
   IF entry_json->'resolutions' IS DISTINCT FROM '["720p"]'::jsonb
     OR (entry_json->'aspectRatios' ? '16:9') IS NOT TRUE
     OR entry_json->'pricePoints' IS DISTINCT FROM to_jsonb(r.points)
     OR entry_json->'minDuration' IS DISTINCT FROM to_jsonb(r.min_secs)
     OR entry_json->'maxDuration' IS DISTINCT FROM to_jsonb(r.max_secs)
     OR coalesce(entry_json->'durations','[]'::jsonb) IS DISTINCT FROM r.durations
     OR entry_json->'maxImages' IS DISTINCT FROM to_jsonb(r.images)
     OR entry_json->'maxVideos' IS DISTINCT FROM '10'::jsonb
     OR entry_json->'maxAudios' IS DISTINCT FROM '10'::jsonb
   THEN RAISE EXCEPTION 'unapproved Pokoo mock product %',r.up; END IF;
   SELECT id INTO STRICT product FROM models WHERE code=pokoo_product(r.up) AND media='video' AND listed;
   dig:=encode(sha256(convert_to(entry_json::text,'UTF8')),'hex');
   INSERT INTO provider_catalog(scope_id,upstream_model,entry,catalog_digest,source_ref)
    VALUES(sc,r.up,entry_json,dig,'pokoo/mock-fixture') RETURNING id INTO cat;
   INSERT INTO provider_model_gate VALUES(sc,r.up,cat,'enabled',clock_timestamp(),
      clock_timestamp()+interval '30 minutes','mock-pokoo');
   INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
    VALUES(product,'buy',r.up,1,'{"billing":"native"}',now(),'mock-pokoo') RETURNING id INTO buy;
   tiers:=jsonb_build_object('720p',jsonb_build_object('unit',r.points),
      '720p_with_video',jsonb_build_object('unit',r.points));
   INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
    VALUES(buy,acct,r.up,dig,fx,'per_video',tiers);
   INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(product,channel,acct,r.up) RETURNING id INTO rt;
   INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
    VALUES(rt,product,1,r.up,'https://pokoo.wiki/v1','pokoo-1','{"read_window_s":7200}',buy,
      jsonb_build_object('catalog_digest',dig)) RETURNING id INTO ver;
   INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref)
    VALUES(ver,cred,sc,cat,r.up,7200,'mock-pokoo');
   INSERT INTO route_limits VALUES(ver,sb),(ver,kb);
   INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats)
    VALUES(ver,'closed',now(),now(),'{}');
   UPDATE routes SET state='active',current_version=ver WHERE id=rt;
 END LOOP;
 RETURN sc;
END $$;

-- 每条线路按自己的不可变目录判断。报价可以给分类计数，实单以原始顺序的引用为准。
CREATE FUNCTION route_fits(p_version uuid,p_params jsonb) RETURNS boolean
 LANGUAGE plpgsql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE cfg jsonb; product jsonb; up text; adapter text; spec text; ratio text; length_s int;
 imgs int; vids int; auds int; n int; refs jsonb:=p_params->'references';
BEGIN
 SELECT c.entry,m.capabilities,b.upstream_model,s.provider_code INTO cfg,product,up,adapter
 FROM provider_bindings b JOIN provider_catalog c ON c.id=b.catalog_id
 JOIN provider_scopes s ON s.id=b.scope_id JOIN route_versions v ON v.id=b.version_id
 JOIN models m ON m.id=v.model_id WHERE b.version_id=p_version;
 IF NOT FOUND OR jsonb_typeof(p_params)<>'object' THEN RETURN false; END IF;
 spec:=coalesce(p_params->>'resolution',product->'resolutions'->>0);
 ratio:=coalesce(nullif(p_params->>'aspect_ratio',''),product->>'default_aspect_ratio',cfg->'defaults'->>'aspect_ratio');
 IF (cfg->'resolutions' ? spec) IS NOT TRUE
    OR (coalesce(cfg->'aspectRatiosByResolution'->spec,cfg->'aspectRatios') ? ratio) IS NOT TRUE
    OR coalesce(p_params->>'mode','generate')<>'generate'
    OR length(p_params->>'prompt')>coalesce((cfg->>'maxPromptLength')::int,2147483647)
 THEN RETURN false; END IF;
 IF coalesce(cfg->>'modelType','video')='video' THEN
   length_s:=(p_params->>'duration')::int;
   IF (length_s BETWEEN (cfg->>'minDuration')::int AND (cfg->>'maxDuration')::int) IS NOT TRUE
     OR (jsonb_array_length(cfg->'durations')>0 AND NOT (cfg->'durations' @> jsonb_build_array(length_s)))
   THEN RETURN false; END IF;
 ELSIF (cfg->>'outputCount')::int IS DISTINCT FROM coalesce((p_params->>'count')::int,1) THEN
   RETURN false;
 END IF;
 IF refs IS NOT NULL THEN
   IF jsonb_typeof(refs)<>'array' THEN RETURN false; END IF;
   SELECT count(*) FILTER(WHERE x->>'type'='image'),count(*) FILTER(WHERE x->>'type'='video'),
          count(*) FILTER(WHERE x->>'type'='audio'),count(*)
     INTO imgs,vids,auds,n FROM jsonb_array_elements(refs) x;
   IF imgs+vids+auds<>n THEN RETURN false; END IF;
 ELSE
   imgs:=coalesce((p_params->>'image_count')::int,0);
   vids:=coalesce((p_params->>'video_count')::int,0);
   auds:=coalesce((p_params->>'audio_count')::int,0);
 END IF;
 RETURN imgs BETWEEN greatest((cfg->>'minImages')::int,coalesce((cfg->>'imageRequired')::boolean,false)::int)
    AND least(coalesce((cfg->>'maxImages')::int,0),(cfg->>'maxReferenceImages')::int)
    AND vids BETWEEN greatest((cfg->>'minVideos')::int,coalesce((cfg->>'videoRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxVideos')::int,0)
    AND auds BETWEEN greatest((cfg->>'minAudios')::int,coalesce((cfg->>'audioRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxAudios')::int,0)
    AND (adapter<>'pokoo' OR imgs+vids+auds<=CASE WHEN up='KOKO-happywan-FLQZ-720p' THEN 60 ELSE 50 END);
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range THEN RETURN false;
END $$;

-- 08 会在最终出口复核规格。补充聚合参考数约束，覆盖绕过调度器直调 reserve_dispatch 的情况。
CREATE FUNCTION guard_pokoo_attempt() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF EXISTS(SELECT FROM provider_bindings b JOIN provider_scopes s ON s.id=b.scope_id
           WHERE b.version_id=NEW.version_id AND s.provider_code='pokoo')
    AND route_fits(NEW.version_id,(SELECT params FROM tasks WHERE id=NEW.task_id)) IS NOT TRUE
 THEN RAISE EXCEPTION 'reservation denied: incompatible Pokoo specification'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER guard_pokoo_attempt BEFORE INSERT ON attempts
 FOR EACH ROW EXECUTE FUNCTION guard_pokoo_attempt();

-- 与 05 的 dispatch_check_base 同一公式，按微元整笔比较，已确认的历史采购计入本单总成本。
CREATE FUNCTION route_margin_ok(p_version uuid,p_cost_mu bigint,p_sale_mu bigint,p_prior_mu bigint DEFAULT 0)
 RETURNS boolean LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT EXISTS(
   SELECT FROM route_versions v JOIN routes r ON r.id=v.route_id
   CROSS JOIN LATERAL (SELECT coalesce((r.policy->>'margin_bps')::int,1500) bps,
                       coalesce((v.features->>'delivery_mu')::bigint,0) delivery) x
   WHERE v.id=p_version AND x.bps BETWEEN 0 AND 10000 AND x.delivery>=0
    AND p_cost_mu>0 AND p_sale_mu>0 AND p_prior_mu>=0
    AND 10000*(p_sale_mu::numeric-p_cost_mu-p_prior_mu-x.delivery)>=p_sale_mu::numeric*x.bps)
$$;

CREATE FUNCTION route_affordable(p_task uuid,p_version uuid,p_cost bigint) RETURNS boolean
 LANGUAGE plpgsql VOLATILE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE floor_mu bigint; n int; prior bigint;
BEGIN
 SELECT (t.quote->>'min_sale_mu')::bigint,t.input_count INTO floor_mu,n
 FROM tasks t JOIN route_versions v ON v.model_id=t.model_id WHERE t.id=p_task AND v.id=p_version;
 IF NOT FOUND THEN RETURN false; END IF;
 IF n>0 THEN
   SELECT floor_mu+coalesce(sum((e->>'amount_mu')::bigint),0)::bigint INTO floor_mu
   FROM jsonb_array_elements(sale_breakdown(p_task,NULL)) e;
 END IF;
 SELECT coalesce(sum(h.net_mu),0) INTO prior FROM attempts a LEFT JOIN funding_holds h ON h.attempt_id=a.id
 WHERE a.task_id=p_task HAVING count(*) FILTER(WHERE h.state IS NULL OR h.state='open')=0;
 RETURN prior IS NOT NULL AND route_margin_ok(p_version,p_cost,floor_mu,prior);
END $$;

-- 查询和入场使用同一候选过滤。暂时占满允许排队，明确停用、永久无名额和
-- 资金不足不进入。冷却期由发单阶段处理。候选排序只为了短路，不决定最终分配。
CREATE FUNCTION offer_channel(p_model uuid,p_params jsonb,p_sale_mu bigint,p_video_ms bigint[],
                              p_exclude_channel uuid) RETURNS uuid
 LANGUAGE plpgsql STABLE SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE x record; cost bigint; ts timestamptz:=statement_timestamp();
BEGIN
 IF p_sale_mu IS NULL OR p_sale_mu<=0 OR p_video_ms IS NULL THEN RETURN NULL; END IF;
 FOR x IN
   SELECT ch.id AS channel,v.id AS version,v.price_id,
          least(fp.approved_mu,fp.external_limit_mu)::numeric-fp.spent_mu-fp.safety_mu-fp.held_mu AS available
   FROM routes r JOIN models m ON m.id=r.model_id JOIN channels ch ON ch.id=r.channel_id
   JOIN route_versions v ON v.id=r.current_version JOIN provider_bindings b ON b.version_id=v.id
   JOIN provider_model_gate g ON g.catalog_id=b.catalog_id JOIN provider_credentials k ON k.id=b.credential_id
   JOIN accounts a ON a.id=r.account_id JOIN purchase_accounts pa ON pa.account_id=a.id
   JOIN funding_pools fp ON fp.id=pa.pool_id JOIN route_health h ON h.version_id=v.id
   JOIN price_versions pr ON pr.id=v.price_id JOIN native_tariffs nt ON nt.price_id=v.price_id
   WHERE r.model_id=p_model AND m.listed AND m.enabled AND r.state='active' AND ch.enabled
     AND (p_exclude_channel IS NULL OR ch.id<>p_exclude_channel)
     AND ch.adapter IN ('starcreate','pokoo') AND a.enabled AND k.enabled
     AND g.state='enabled' AND g.checked_at<=ts AND g.valid_until>ts AND h.breaker='closed'
     AND h.observed_at>=ts-interval '2 minutes' AND h.price_checked_at>=ts-interval '30 minutes'
     AND pr.valid_from<=ts AND (pr.valid_to IS NULL OR pr.valid_to>ts)
     AND NOT fp.paused AND (fp.external_until IS NULL OR fp.external_until>ts)
     AND nt.tiers ? (coalesce(p_params->>'resolution','base')||
                      CASE WHEN cardinality(p_video_ms)>0 THEN '_with_video' ELSE '' END)
     AND NOT EXISTS(SELECT FROM route_limits l JOIN quota_buckets q ON q.id=l.bucket_id
       WHERE l.version_id=v.id AND coalesce(q.drain_target,q.max_active)=0)
 LOOP
   IF route_fits(x.version,p_params) THEN
     cost:=(preview_native(x.price_id,p_params,p_video_ms)->>'cap_mu')::bigint;
     IF cost<=x.available AND route_margin_ok(x.version,cost,p_sale_mu) THEN RETURN x.channel; END IF;
   END IF;
 END LOOP;
 RETURN NULL;
END $$;

CREATE FUNCTION has_offer(p_model uuid,p_params jsonb,p_sale_mu bigint,p_video_ms bigint[] DEFAULT '{}',
                          p_exclude_channel uuid DEFAULT NULL) RETURNS boolean
 LANGUAGE sql STABLE SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT offer_channel(p_model,p_params,p_sale_mu,p_video_ms,p_exclude_channel) IS NOT NULL
$$;

-- T1 严格使用本次实际销售快照与已量取的视频时长。无可用承接线路时连同冻结、
-- 素材占用和消息原子回滚。旧请求在所有新规则之前命中原订单。
CREATE OR REPLACE FUNCTION admit_local(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,
 p_params jsonb,p_cap bigint) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE order_id uuid; sale_mu bigint; params jsonb; ms bigint[]; channel uuid;
BEGIN
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem) THEN
   RETURN submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 END IF;
 IF EXISTS(SELECT FROM channels WHERE adapter='pokoo') THEN
   IF NOT EXISTS(SELECT FROM models WHERE id=p_model AND enabled AND listed) THEN RETURN NULL; END IF;
   BEGIN
     order_id:=submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
     SELECT t.params,(t.quote->>'min_sale_mu')::bigint INTO STRICT params,sale_mu FROM tasks t WHERE t.id=order_id;
     ms:='{}';
     IF jsonb_array_length(params->'references')>0 THEN
       SELECT sale_mu+coalesce(sum((e->>'amount_mu')::bigint),0)::bigint INTO sale_mu
       FROM jsonb_array_elements(sale_breakdown(order_id,NULL)) e;
       SELECT coalesce(array_agg((measured->>'duration_ms')::bigint ORDER BY ordinal),'{}') INTO ms
       FROM task_inputs WHERE task_id=order_id AND media_type='video';
     END IF;
     channel:=offer_channel(p_model,params,sale_mu,ms,NULL);
     PERFORM 1 FROM channels WHERE id=channel AND enabled FOR SHARE;
     IF NOT FOUND THEN RAISE SQLSTATE 'RA023' USING MESSAGE='no compatible offer'; END IF;
   EXCEPTION WHEN SQLSTATE 'RA023' THEN RETURN NULL;
   END;
 ELSE
   PERFORM 1 FROM channels WHERE code='STC-01' AND enabled FOR SHARE;
   IF NOT FOUND THEN RETURN NULL; END IF;
   order_id:=submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 END IF;
 PERFORM enqueue_fair('main',id,1,clock_timestamp()) FROM tasks
   WHERE id=order_id AND status='queued' AND stage='waiting_route' AND cancel_requested_at IS NULL;
 RETURN order_id;
END $$;

REVOKE ALL ON FUNCTION guard_listed_product(),pokoo_product(text),link_pokoo_legacy(uuid),
 guard_pokoo_product(),route_fits(uuid,jsonb),guard_pokoo_attempt(),route_margin_ok(uuid,bigint,bigint,bigint),
 route_affordable(uuid,uuid,bigint),offer_channel(uuid,jsonb,bigint,bigint[],uuid),
 has_offer(uuid,jsonb,bigint,bigint[],uuid) FROM PUBLIC;
COMMIT;
