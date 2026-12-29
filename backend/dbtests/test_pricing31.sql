-- 09 集成回归。模拟上游账单及已验真变体，不调用网络。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $$
DECLARE seed text:=gen_random_uuid()::text; cust uuid; k uuid; m uuid; im uuid; sell uuid; buy uuid; alt uuid;
 c uuid; ac uuid; r uuid; fx uuid; v uuid; bucket uuid; pf uuid; o uuid; a uuid; node uuid; file uuid; blob uuid;
 variant uuid; params jsonb; refs jsonb:='[]'; manifest jsonb:='[]'; token uuid; n int; d bigint;
 q jsonb; digest text:=repeat('b',64);
BEGIN
 INSERT INTO tenants(name) VALUES(seed) RETURNING id INTO cust;
 INSERT INTO wallets(tenant_id) VALUES(cust);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
  VALUES(cust,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO k;
 PERFORM credit_wallet(cust,seed,10000000);
 INSERT INTO models(code,media,capabilities) VALUES(seed,'video','{}') RETURNING id INTO m;
 INSERT INTO models(code,media,capabilities) VALUES(seed||'i','image','{}') RETURNING id INTO im;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'sale','video',1,'{"billing":"per_video","unit_mu":2000000,"input_max_ms":15000}',now(),'lab') RETURNING id INTO sell;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,sell);
 INSERT INTO channels(code,supplier,adapter) VALUES(seed,'mock','mock') RETURNING id INTO c;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(c,'a','ref') RETURNING id INTO ac;
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(m,c,ac,'standard') RETURNING id INTO r;
 INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
 VALUES(ac,'HAPPY_BEANS',1000000,100,'lab-rate') RETURNING id INTO fx;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'buy','channel',1,'{"billing":"native"}',now(),'test') RETURNING id INTO buy;
 INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
 VALUES(buy,ac,'demo-25',digest,fx,'per_second',
  '{"720p":{"unit":3.96},"720p_with_video":{"unit":2.42,"input_unit":2.42,"input_basis":"ceil_each"},"1080p":{"unit":7.92}}');
 params:='{"duration":10,"resolution":"720p","prompt":"demo"}';
 q:=preview_native(buy,params,ARRAY[2100,3200]::bigint[]);
 IF (q->>'amount')::numeric<>41.14 OR (q->>'input_ms')::bigint<>7000 OR (q->>'cap_mu')::bigint<>411400
   OR (preview_native(buy,params)->>'amount')::numeric<>39.6
   OR (preview_native(buy,params||'{"resolution":"1080p"}'::jsonb)->>'amount')::numeric<>79.2
 THEN RAISE EXCEPTION 'tier error %',q; END IF;
 BEGIN
  PERFORM preview_native(buy,params||'{"resolution":"1080p"}'::jsonb,ARRAY[2100]::bigint[]);
  RAISE EXCEPTION 'unsafe fallback' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'no approved native tier 1080p_with_video' THEN RAISE; END IF; END;
 IF native_to_mu(1,1,3,true)<>1 OR native_to_mu(1,1,3,false)<>0 OR native_to_mu(1,1,2,false)<>1
 THEN RAISE EXCEPTION 'rounding error'; END IF;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'buy','channel',2,'{"billing":"native"}',now(),'test') RETURNING id INTO alt;
 INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
 VALUES(alt,ac,'demo-per-video',digest,fx,'per_video',
   '{"720p":{"unit":55},"720p_with_video":{"unit":55,"input_unit":1.5,"input_basis":"actual_total"}}');
 IF (preview_native(alt,params)->>'amount')::numeric<>55 OR
    (preview_native(alt,params,ARRAY[2100,3200]::bigint[])->>'amount')::numeric<>62.95
 THEN RAISE EXCEPTION 'total actual input fee'; END IF;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(im,'buy','channel',1,'{"billing":"native"}',now(),'test') RETURNING id INTO alt;
 INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,output_count,tiers)
 VALUES(alt,ac,'demo-batch',digest,fx,'per_request',4,'{"base":{"unit":12}}');
 IF (preview_native(alt,'{"count":4,"resolution":"base"}')->>'cap_mu')::bigint<>120000 THEN RAISE EXCEPTION 'batch price'; END IF;
 BEGIN
  PERFORM preview_native(alt,'{"count":1}');
  RAISE EXCEPTION 'unsafe output count' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'native output count or media mismatch' THEN RAISE; END IF; END;
 BEGIN
  UPDATE native_rates SET cost_mu=900000 WHERE id=fx;
  RAISE EXCEPTION 'changed historical rate' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'append only: native_rates' THEN RAISE; END IF; END;
 BEGIN
  INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id)
   VALUES(r,m,1,'demo-25','https://demo.invalid','1','{}',buy);
  RAISE EXCEPTION 'missing digest accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'unverified native purchase binding' THEN RAISE; END IF; END;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
 VALUES(r,m,1,'demo-25','https://demo.invalid','1','{}',buy,jsonb_build_object('catalog_digest',digest)) RETURNING id INTO v;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES(seed,'pool',1) RETURNING id INTO bucket;
 INSERT INTO route_limits VALUES(v,bucket);
 INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats) VALUES(v,'closed',now(),now(),'{}');
 INSERT INTO funding_pools(code,approved_mu) VALUES(seed,10000000) RETURNING id INTO pf;
 INSERT INTO purchase_accounts VALUES(ac,pf);
 UPDATE routes SET state='active',current_version=v WHERE id=r;
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
 VALUES(seed,'mock','https://store.invalid','media','ref','{}') RETURNING id INTO node;
 FOR n IN 1..2 LOOP
   d:=CASE n WHEN 1 THEN 2100 ELSE 3200 END;
   INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
    VALUES(cust,node,seed||n,'1',repeat(n::text,64),2000,'video','video/mp4',d,1280,720,'private') RETURNING id INTO blob;
   INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
    VALUES(cust,node,seed||n,'input','ready',blob) RETURNING id INTO file;
   INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
    VALUES(cust,blob,'original',node,seed||n,'1',jsonb_build_object('duration_ms',d),now()) RETURNING id INTO variant;
   refs:=refs||jsonb_build_array(jsonb_build_object('type','video','role','reference_video','file_id',file));
   manifest:=manifest||jsonb_build_array(jsonb_build_object('ordinal',n,'variant_id',variant,'transport','url','payload_label','v'||n));
 END LOOP;
 o:=submit_order(cust,k,seed,m,'video',params||jsonb_build_object('references',refs),2000000);
 BEGIN
  PERFORM reserve_dispatch(o,v,396000,'missing-video',manifest);
  RAISE EXCEPTION 'ignored input fee' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'native cap mismatch' THEN RAISE; END IF; END;
 IF (SELECT held_mu FROM funding_pools WHERE id=pf)<>0 THEN RAISE EXCEPTION 'failed reserve leaked'; END IF;
 a:=reserve_dispatch(o,v,411400,'native',manifest);
 IF (SELECT detail FROM native_quotes WHERE attempt_id=a) IS DISTINCT FROM q
 THEN RAISE EXCEPTION 'quote not frozen'; END IF;
 token:=authorize_dispatch(a,'worker',claim_send(a,'worker'));
 IF consume_dispatch(token,'native') IS NULL THEN RAISE EXCEPTION 'permit lost'; END IF;
 PERFORM converge_dispatch(a,'e1','unknown','simulated','up1');
 PERFORM estimate_native(a,ac,41.14,1,'meter');
 IF (SELECT held_mu FROM funding_pools WHERE id=pf)<>411400 OR
    (SELECT net_native IS NOT NULL FROM native_reconciliation WHERE attempt_id=a)
 THEN RAISE EXCEPTION 'estimate released funding'; END IF;
 BEGIN
  PERFORM confirm_procurement(a,411400,1,'invoice');
  RAISE EXCEPTION 'bypassed native bill' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'native evidence required' THEN RAISE; END IF; END;
 BEGIN
  PERFORM confirm_native(a,gen_random_uuid(),41.14,0,1,'invoice');
  RAISE EXCEPTION 'accepted foreign account' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'foreign native account' THEN RAISE; END IF; END;
 PERFORM estimate_native(a,ac,41.140001,2,'meter');
 IF NOT EXISTS(SELECT FROM funding_pools WHERE id=pf AND paused AND held_mu=411400)
   OR NOT EXISTS(SELECT FROM outbox WHERE aggregate_id=a AND event_type='funding.native_overrun')
 THEN RAISE EXCEPTION 'unnoticed small overrun'; END IF;
 IF confirm_native(a,ac,45,0,1,'invoice')<>450000 THEN RAISE EXCEPTION 'first bill'; END IF;
 IF NOT EXISTS(SELECT FROM funding_pools WHERE id=pf AND paused AND spent_mu=450000 AND held_mu=0)
   OR NOT EXISTS(SELECT FROM native_reconciliation WHERE attempt_id=a AND over_native AND over_mu)
 THEN RAISE EXCEPTION 'overrun'; END IF;
 IF confirm_native(a,ac,45,0,1,'invoice')<>0 THEN RAISE EXCEPTION 'duplicate'; END IF;
 BEGIN
  PERFORM confirm_native(a,ac,46,1,1,'invoice');
  RAISE EXCEPTION 'different gross same net' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'native revision conflict' THEN RAISE; END IF; END;
 IF confirm_native(a,ac,45,5,3,'invoice')<>-50000 THEN RAISE EXCEPTION 'revision net'; END IF;
 IF confirm_native(a,ac,45,3,2,'invoice')<>0 THEN RAISE EXCEPTION 'late bill'; END IF;
 PERFORM estimate_native(a,ac,51,3,'meter');
 IF (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=a)<>400000
   OR NOT EXISTS(SELECT FROM native_reconciliation WHERE attempt_id=a AND revision=3 AND net_native=40 AND net_mu=400000)
   OR (SELECT count(*) FROM native_facts WHERE attempt_id=a)<>6
   OR (SELECT count(*) FROM outbox WHERE aggregate_id=a AND event_type='funding.native_overrun')<>2
   OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>1
 THEN RAISE EXCEPTION 'ledger or slots'; END IF;
 PERFORM converge_dispatch(a,'e2','failed','verified-failure','up1');
 IF confirm_native(a,ac,45,45,4,'invoice')<>-400000 THEN RAISE EXCEPTION 'full refund'; END IF;
 IF NOT EXISTS(SELECT FROM funding_pools WHERE id=pf AND paused AND held_mu=0 AND spent_mu=0)
   OR (SELECT available_mu FROM wallets WHERE tenant_id=cust)<>10000000
   OR EXISTS(SELECT FROM funding_drift WHERE id=pf)
 THEN RAISE EXCEPTION 'unexpected funds'; END IF;
 RAISE NOTICE 'PASS native tariff, 41.14 beans, exact rate, frozen dispatch, duplicate, late bill, overrun, refunds and wallet isolation';
END $$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
