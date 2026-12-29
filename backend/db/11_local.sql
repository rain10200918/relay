-- 本地集成环境。上游订单、预算和产品合同均为隔离的示例。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE TABLE app_delivery (
 attempt_id uuid PRIMARY KEY REFERENCES attempts, sealed_url bytea NOT NULL, retry_at timestamptz NOT NULL DEFAULT now(),
 tries int NOT NULL DEFAULT 0, done_at timestamptz, last_error text
);
CREATE TABLE app_envelope(attempt_id uuid PRIMARY KEY REFERENCES attempts, sealed bytea NOT NULL);
CREATE TABLE app_catalog (upstream_model text PRIMARY KEY,entry jsonb NOT NULL,checked_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE app_channel_events(event_id bigserial PRIMARY KEY,attempt_id uuid REFERENCES attempts,stage text,code text,at timestamptz DEFAULT now());
CREATE INDEX app_channel_events_lookup ON app_channel_events(attempt_id,stage);
CREATE FUNCTION init_local(catalog jsonb,digest bytea,store text,buck text)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE cust uuid; model uuid; sale uuid; buy uuid; ch uuid; acct uuid; rt uuid; v uuid;
 kb uuid; sb uuid; pool uuid; sc uuid; cred uuid; cat uuid; fx uuid; dig text;
 c jsonb; r record; terms jsonb; tiers jsonb; price numeric; res text; b text;
BEGIN
 IF EXISTS (SELECT FROM tenants) THEN RAISE EXCEPTION 'not empty'; END IF;
 INSERT INTO tenants(name) VALUES('映流本地测试') RETURNING id INTO cust;
 INSERT INTO wallets(tenant_id) VALUES(cust);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits) VALUES(cust,'local',digest,ARRAY['generate'],'{}');
 PERFORM credit_wallet(cust,'local-opening',1000000000);
 INSERT INTO dispatch_groups(group_key,credit_cap) VALUES('main',100);
 INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES('main',cust,10);
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy) VALUES('private','s3',store,buck,'config://storage','{}');
 INSERT INTO channels(code,supplier,adapter) VALUES('STC-01','星创 AI','starcreate') RETURNING id INTO ch;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(ch,'K-01','mock://isolated') RETURNING id INTO acct;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('stc-scope','pool',8) RETURNING id INTO sb;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('stc-key','account',8) RETURNING id INTO kb;
 INSERT INTO funding_pools(code,approved_mu) VALUES('stc-funds',1000000000) RETURNING id INTO pool;
 INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,pool);
 INSERT INTO provider_scopes(provider_code,external_ref,scope_bucket,shared_pool)
 VALUES('starcreate','local',sb,pool) RETURNING id INTO sc;
 INSERT INTO provider_credentials(scope_id,account_id,key_bucket) VALUES(sc,acct,kb) RETURNING id INTO cred;
 INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
 VALUES(acct,'HAPPY_BEANS',1000000,100,'demo-100-beans-per-yuan') RETURNING id INTO fx;
 INSERT INTO app_catalog SELECT value->>'model',value,clock_timestamp() FROM jsonb_array_elements(catalog);
 FOR r IN SELECT * FROM (VALUES
   ('seedance-2.6','Seedance 2.6','SEEDANCE_26_V3',4,30,30,10,10),
   ('seedance-2.6','Seedance 2.6','SEEDANCE_26_SECONDS',4,30,30,10,10),
   ('seedance-2.5','Seedance 2.5','SEEDANCE_25_PER_SECOND',4,30,30,10,10),
   ('happywan','HappyWan','WAN_HAPPYWAN_45_PRIME',4,45,50,10,10),
   ('happywan','HappyWan','WAN_HAPPYWAN_SECONDS',4,45,50,10,10),
   ('gpt-image-2.6','GPT Image 2.6','gpt-image-2.6',0,0,16,0,0)
 ) x(code,title,up,lo,hi,mi,mv,ma) LOOP
   SELECT entry INTO STRICT c FROM app_catalog WHERE upstream_model=r.up;
   res:=CASE WHEN r.hi=0 THEN '1k' ELSE '720p' END;
   SELECT id INTO model FROM models WHERE code=r.code;
   IF model IS NULL THEN
     INSERT INTO models(code,media,capabilities) VALUES(r.code,CASE WHEN r.hi=0 THEN 'image' ELSE 'video' END,
      jsonb_build_object('id',r.code,'name',r.title,'default_aspect_ratio',CASE WHEN r.hi=0 THEN '1:1' ELSE '16:9' END,
      'resolutions',jsonb_build_array(res),'aspect_ratios',(c->'aspectRatios')-'adaptive',
      'min_duration',r.lo,'max_duration',r.hi,'max_images',r.mi,'max_videos',r.mv,'max_audios',r.ma,
      'supports_auto_duration',false,'output_counts',jsonb_build_array(1))) RETURNING id INTO model;
     terms:=CASE WHEN r.hi=0 THEN '{"billing":"per_image","unit_mu":200000,"resolution":"1k"}'::jsonb
       ELSE '{"billing":"per_second","unit_mu":500000,"basis":"requested","resolution":"720p","input_video_mu":100000,"input_step_ms":1000,"input_max_ms":15000}'::jsonb END;
     INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
      VALUES(model,'sale','standard',1,terms,now(),'local') RETURNING id INTO sale;
     INSERT INTO sales_bindings(model_id,price_id) VALUES(model,sale);
   END IF;
   INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
    VALUES(model,'buy',r.up,1,'{"billing":"native"}',now(),'local') RETURNING id INTO buy;
   dig:=encode(sha256(convert_to(c::text,'UTF8')),'hex');
   INSERT INTO provider_catalog(scope_id,upstream_model,entry,catalog_digest,source_ref)
    VALUES(sc,r.up,c,dig,'catalog.json') RETURNING id INTO cat;
   INSERT INTO provider_model_gate VALUES(sc,r.up,cat,'enabled',clock_timestamp(),now()+interval '30 minutes','local');
   b:=CASE WHEN r.hi=0 THEN 'per_request' WHEN c->>'priceUnit'='SECOND' THEN 'per_second' ELSE 'per_video' END;
   price:=(c->'resolutionPrices'->>res)::numeric;
   tiers:=jsonb_build_object(res,jsonb_build_object('unit',price));
   IF r.hi>0 THEN
     tiers:=tiers||jsonb_build_object(res||'_with_video',CASE WHEN r.up='SEEDANCE_25_PER_SECOND'
       THEN '{"unit":2.42,"input_unit":2.42,"input_basis":"ceil_each"}'::jsonb ELSE jsonb_build_object('unit',price) END);
   END IF;
   INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
    VALUES(buy,acct,r.up,dig,fx,b,tiers);
   INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(model,ch,acct,r.up) RETURNING id INTO rt;
   INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
    VALUES(rt,model,1,r.up,'https://starcreateai.com/api/open/v1','star-1','{"read_window_s":7200}',buy,
      jsonb_build_object('catalog_digest',dig)) RETURNING id INTO v;
   INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref)
    VALUES(v,cred,sc,cat,r.up,7200,'local');
   INSERT INTO route_limits VALUES(v,sb),(v,kb);
   INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats) VALUES(v,'closed',now(),now(),'{}');
   UPDATE routes SET state='active',current_version=v WHERE id=rt;
 END LOOP;
END $$;
REVOKE ALL ON FUNCTION init_local(jsonb,bytea,text,text) FROM PUBLIC;
COMMIT;
