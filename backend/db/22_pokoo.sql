-- 22 · Pokoo 独立渠道。安装迁移不会开放模型，也不新增资金或凭证。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- 保留 08 的身份、目录、配额及钱包约束。Pokoo 只允许固定端点，
-- 没有可信的跨请求去重证明，故即便人工审批也不授予再次提交窗口。
CREATE OR REPLACE FUNCTION bind_provider() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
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
   OR NOT (s.provider_code='starcreate' AND v.endpoint='https://starcreateai.com/api/open/v1'
           OR s.provider_code='pokoo' AND v.endpoint='https://pokoo.wiki/v1'
              AND v.adapter_revision='pokoo-1' AND NEW.replay_window_s=0)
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

CREATE OR REPLACE FUNCTION check_publication31() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF NEW.state='active' AND EXISTS(SELECT FROM channels WHERE id=NEW.channel_id AND adapter IN ('starcreate','pokoo'))
 AND NOT EXISTS(SELECT FROM provider_bindings b JOIN provider_scopes s ON s.id=b.scope_id
   JOIN provider_credentials k ON k.id=b.credential_id
   JOIN route_limits x ON x.version_id=b.version_id AND x.bucket_id=s.scope_bucket
   JOIN route_limits y ON y.version_id=b.version_id AND y.bucket_id=k.key_bucket
   WHERE b.version_id=NEW.current_version AND k.account_id=NEW.account_id)
 THEN RAISE EXCEPTION 'provider binding or poll buckets missing'; END IF;
 RETURN NEW;
END $$;

-- 两套目录分开核验。星创继续使用 09 的原有校验，不把积分当作豆。
CREATE FUNCTION is_pokoo_scope(p_scope uuid) RETURNS boolean
 LANGUAGE sql STABLE SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT EXISTS(SELECT FROM provider_scopes WHERE id=p_scope AND provider_code='pokoo')
$$;
CREATE FUNCTION check_pokoo_tariff() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE c jsonb; n native_tariffs%ROWTYPE; fx native_rates%ROWTYPE;
 tier record; spec text; is_ref boolean;
BEGIN
 SELECT entry INTO STRICT c FROM provider_catalog WHERE id=NEW.catalog_id;
 SELECT t.* INTO STRICT n FROM route_versions v JOIN native_tariffs t ON t.price_id=v.price_id
   WHERE v.id=NEW.version_id;
 SELECT * INTO STRICT fx FROM native_rates WHERE id=n.rate_id;
 IF fx.currency<>'KOKO_POINTS' OR fx.cost_mu<>1000000 OR fx.units<>10
    OR c->>'currency' IS DISTINCT FROM fx.currency OR n.billing<>'per_video'
    OR c->>'billingMode' IS DISTINCT FROM 'PER_REQUEST' OR c->>'priceUnit' IS DISTINCT FROM 'REQUEST'
    OR c->>'modelType' IS DISTINCT FROM 'video'
    OR n.upstream_model NOT IN ('KOKO-seedance-2.6','KOKO-seedance-2.5-full','KOKO-happywan-FLQZ-720p')
    OR n.output_count<>1 OR c->'outputCount' IS DISTINCT FROM '1'::jsonb
    OR jsonb_typeof(c->'pricePoints') IS DISTINCT FROM 'number' OR (c->>'pricePoints')::numeric<=0
    OR jsonb_typeof(c->'resolutions') IS DISTINCT FROM 'array'
    OR jsonb_typeof(c->'resolutionPrices') IS DISTINCT FROM 'object'
    OR coalesce(c->'durationPrices','{}'::jsonb)<>'{}'::jsonb
    OR coalesce(c->'maintenance','false'::jsonb)<>'false'::jsonb
    OR coalesce(c->'soldOut','false'::jsonb)<>'false'::jsonb
 THEN RAISE EXCEPTION 'Pokoo tariff mismatch'; END IF;
 FOR tier IN SELECT * FROM jsonb_each(n.tiers) LOOP
   is_ref:=right(tier.key,11)='_with_video';
   spec:=CASE WHEN is_ref THEN left(tier.key,-11) ELSE tier.key END;
   -- 首批合同仅允许包干参考素材价格，出现独立参考费率必须重新审批。
   IF NOT (c->'resolutions' ? spec)
     OR c->'resolutionPrices'->spec IS DISTINCT FROM c->'pricePoints'
     OR tier.value IS DISTINCT FROM jsonb_build_object('unit',c->'pricePoints')
     OR (is_ref AND (coalesce((c->>'maxVideos')::int,0)<=0
       OR (c->'resolutionPrices' ? tier.key AND c->'resolutionPrices'->tier.key IS DISTINCT FROM c->'pricePoints')))
   THEN RAISE EXCEPTION 'Pokoo tier mismatch: %',tier.key; END IF;
 END LOOP;
 RETURN NEW;
END $$;
DROP TRIGGER verify_catalog_tariff ON provider_bindings;
CREATE TRIGGER verify_catalog_tariff AFTER INSERT ON provider_bindings FOR EACH ROW
 WHEN (NOT is_pokoo_scope(NEW.scope_id)) EXECUTE FUNCTION check_catalog_tariff();
CREATE TRIGGER verify_pokoo_tariff AFTER INSERT ON provider_bindings FOR EACH ROW
 WHEN (is_pokoo_scope(NEW.scope_id)) EXECUTE FUNCTION check_pokoo_tariff();

-- 生成成功仅是交付依据。无正式原币账单时记预估，保留采购预占和对账任务。
-- 后续 confirm_native 使用正式净额冲销差值。任何未知受理结果都不能提前记零。
CREATE FUNCTION estimate_pokoo(p_attempt uuid) RETURNS bigint
 LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT estimate_native(a.id,a.account_id,CASE WHEN a.state='succeeded'
   THEN (q.detail->>'amount')::numeric ELSE 0 END,1,'pokoo-estimate-'||a.id)
 FROM attempts a JOIN native_quotes q ON q.attempt_id=a.id
 JOIN provider_bindings b ON b.version_id=a.version_id
 JOIN funding_holds h ON h.attempt_id=a.id
 JOIN dispatch_tickets d ON d.attempt_id=a.id
 WHERE a.id=p_attempt AND is_pokoo_scope(b.scope_id) AND h.state='open'
   AND a.state IN ('succeeded','failed','rejected') AND d.consumed_at IS NOT NULL;
$$;

-- 多种参考素材合并时仍须遵守模型总量。原有产品无此字段，保持原规则。
CREATE FUNCTION check_reference_total() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF NEW.input_count>(SELECT (capabilities->>'max_references')::int FROM models WHERE id=NEW.model_id)
 THEN RAISE EXCEPTION 'unsupported reference total'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER guard_reference_total BEFORE INSERT ON tasks FOR EACH ROW
 WHEN (NEW.input_count>0) EXECUTE FUNCTION check_reference_total();

-- 单站模式保持 15 的原子入场和幂等逻辑。在混合模式按对应渠道核准路由入场，
-- 不允许只因星创可用就预扣一个已暂停的 Pokoo 产品。
CREATE OR REPLACE FUNCTION admit_local(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,
 p_params jsonb,p_cap bigint) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE order_id uuid;
BEGIN
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem) THEN
    RETURN submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 END IF;
 IF EXISTS(SELECT FROM channels WHERE adapter='pokoo') THEN
   PERFORM 1 FROM channels ch JOIN routes r ON r.channel_id=ch.id
    JOIN provider_bindings b ON b.version_id=r.current_version
    JOIN provider_model_gate g ON g.catalog_id=b.catalog_id
    JOIN purchase_accounts pa ON pa.account_id=r.account_id
    JOIN funding_pools fp ON fp.id=pa.pool_id
    WHERE r.model_id=p_model AND r.state='active' AND ch.enabled AND ch.adapter IN ('starcreate','pokoo')
     AND g.state='enabled' AND g.valid_until>now() AND NOT fp.paused
    ORDER BY ch.code LIMIT 1 FOR SHARE OF ch;
 ELSE
   PERFORM 1 FROM channels WHERE code='STC-01' AND enabled FOR SHARE;
 END IF;
 IF NOT FOUND THEN RETURN NULL; END IF;
 order_id:=submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 PERFORM enqueue_fair('main',id,1,clock_timestamp()) FROM tasks
   WHERE id=order_id AND status='queued' AND stage='waiting_route' AND cancel_requested_at IS NULL;
 RETURN order_id;
END $$;

-- 仅在本地模拟环境显式启用。产品与星创销售合同分离，重启不重新开户、不刷新已暂停路由。
CREATE FUNCTION init_pokoo_local(catalog jsonb,maxactive int) RETURNS uuid
 LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE channel uuid; acct uuid; pool uuid; sb uuid; kb uuid; sc uuid; cred uuid; fx uuid;
 r record; entry_json jsonb; plan jsonb; tiers jsonb; dig text; product uuid; sale uuid;
 cat uuid; buy uuid; rt uuid; ver uuid; title text;
BEGIN
 IF jsonb_typeof(catalog) IS DISTINCT FROM 'array' OR jsonb_array_length(catalog)<>3 OR
    maxactive IS NULL OR maxactive NOT BETWEEN 1 AND 10000
 THEN RAISE EXCEPTION 'invalid Pokoo mock configuration'; END IF;
 PERFORM pg_advisory_xact_lock(2881733);
 SELECT id INTO sc FROM provider_scopes WHERE provider_code='pokoo' AND external_ref='local-POK-02';
 IF FOUND THEN
   IF (SELECT count(*) FROM provider_bindings b JOIN provider_catalog p ON p.id=b.catalog_id
       WHERE b.scope_id=sc
       AND EXISTS(SELECT FROM jsonb_array_elements(catalog) x WHERE x=p.entry))<>3
   THEN RAISE EXCEPTION 'changed Pokoo mock catalog requires review'; END IF;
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
  ('KOKO-seedance-2.6','pokoo-seedance-2.6',60,8000000,4,30,30,50,'[]'::jsonb),
  ('KOKO-seedance-2.5-full','pokoo-seedance-2.5',53,7000000,5,30,30,50,'[5,6,8,10,12,15,20,25,30]'::jsonb),
  ('KOKO-happywan-FLQZ-720p','pokoo-happywan',55,7500000,4,45,50,60,'[]'::jsonb)
 ) x(up,product_code,points,sale_mu,min_secs,max_secs,images,total,durations) LOOP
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
   title:='Pokoo · '||(entry_json->>'displayName');
   INSERT INTO models(code,media,capabilities) VALUES(r.product_code,'video',
    jsonb_build_object('id',r.product_code,'name',title,'default_aspect_ratio','16:9',
     'resolutions',entry_json->'resolutions','aspect_ratios',entry_json->'aspectRatios',
     'min_duration',r.min_secs,'max_duration',r.max_secs,'durations',r.durations,
     'max_images',r.images,'max_videos',10,'max_audios',10,'max_references',r.total,
     'supports_auto_duration',false,'output_counts',jsonb_build_array(1))) RETURNING id INTO product;
   plan:=jsonb_build_object('billing','per_video','unit_mu',r.sale_mu,'resolution','720p');
   INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
    VALUES(product,'sale','standard',1,plan,now(),'mock-pokoo') RETURNING id INTO sale;
   INSERT INTO sales_bindings(model_id,price_id) VALUES(product,sale);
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

REVOKE ALL ON FUNCTION is_pokoo_scope(uuid),check_pokoo_tariff(),estimate_pokoo(uuid),
  check_reference_total(),init_pokoo_local(jsonb,int) FROM PUBLIC;
COMMIT;
