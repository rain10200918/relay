-- 模拟自建存储已验真事实，实际服务在各短事务之间调用网络。本例无真实发送。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $$
DECLARE seed text:=gen_random_uuid()::text; cust uuid; k uuid; m uuid; sell uuid; buy uuid; c uuid; ac uuid; r uuid;
 v uuid; bucket uuid; pf uuid; o uuid; a uuid; node uuid; file uuid; blob uuid; variant uuid; kind text;
 params jsonb; refs jsonb:='[]'; manifest jsonb:='[]'; imports jsonb; token uuid; row_no int; x bigint;
BEGIN
 INSERT INTO tenants(name) VALUES(seed) RETURNING id INTO cust;
 INSERT INTO wallets(tenant_id) VALUES(cust);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
  VALUES(cust,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO k;
 PERFORM credit_wallet(cust,seed,10000000);
 INSERT INTO models(code,media,capabilities) VALUES(seed,'video','{}') RETURNING id INTO m;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'sale','video',1,'{"billing":"per_second","basis":"requested","unit_mu":500000,"input_video_mu":100000,"input_max_ms":15000}',now(),'demo') RETURNING id INTO sell;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,sell);
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'buy','channel',1,'{"billing":"per_second","basis":"requested","unit_mu":300000,"input_video_mu":150000,"input_image_mu":20000}',now(),'demo') RETURNING id INTO buy;
 INSERT INTO channels(code,supplier,adapter) VALUES(seed,'mock','mock') RETURNING id INTO c;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(c,'a','ref') RETURNING id INTO ac;
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(m,c,ac,'standard') RETURNING id INTO r;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id)
 VALUES(r,m,1,'old-id','https://demo.invalid','1','{}',buy) RETURNING id INTO v;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES(seed,'pool',1) RETURNING id INTO bucket;
 INSERT INTO route_limits VALUES(v,bucket);
 INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats) VALUES(v,'closed',now(),now(),'{}');
 INSERT INTO funding_pools(code,approved_mu) VALUES(seed,10000000) RETURNING id INTO pf;
 INSERT INTO purchase_accounts VALUES(ac,pf);
 UPDATE routes SET state='active',current_version=v WHERE id=r;
 BEGIN
  DELETE FROM route_limits WHERE version_id=v;
  RAISE EXCEPTION 'changed pool' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'published buckets frozen' THEN RAISE; END IF; END;
 BEGIN
  UPDATE routes SET account_id=gen_random_uuid() WHERE id=r;
  RAISE EXCEPTION 'changed identity' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'append only: routes' THEN RAISE; END IF; END;
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
 VALUES(seed,'mock','https://store.invalid','media','ref','{}') RETURNING id INTO node;
 FOR row_no IN 1..4 LOOP
   kind:=CASE WHEN row_no<=3 THEN 'image' ELSE 'audio' END;
   INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
   VALUES(cust,node,seed||row_no,'1',repeat(row_no::text,64),2000,kind,CASE WHEN row_no<=3 THEN 'image/png' ELSE 'audio/mpeg' END,
          CASE WHEN row_no=4 THEN 5000 END,1280,720,'private') RETURNING id INTO blob;
   INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
    VALUES(cust,node,seed||row_no,'input','ready',blob) RETURNING id INTO file;
   INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
    VALUES(cust,blob,'original',node,seed||row_no,'1','{}',now()) RETURNING id INTO variant;
   refs:=refs||jsonb_build_array(jsonb_build_object('type',kind,'role','reference_'||kind,'file_id',file));
   manifest:=manifest||jsonb_build_array(jsonb_build_object('ordinal',row_no,'variant_id',variant,'transport','url','payload_label',kind||row_no));
 END LOOP;
 refs:=refs||jsonb_build_array(jsonb_build_object('type','video','role','reference_video','url_digest',repeat('c',64)));
 params:=jsonb_build_object('duration',10,'resolution','720p','prompt','demo','references',refs);
 imports:=jsonb_build_object('5',jsonb_build_object('url_digest',repeat('c',64),'node_id',node,'source_secret_ref','vault/demo','expires_at',now()+interval '1 hour'));
 o:=submit_order(cust,k,seed,m,'video',params,6500000,NULL,'standard',imports);
 SELECT file_id INTO STRICT file FROM upload_requests WHERE parent_task=o AND slot=5;
 INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
 VALUES(cust,node,'video','1',repeat('a',64),5000,'video','video/mp4',8000,1280,720,'private') RETURNING id INTO blob;
 UPDATE media_files SET state='ready',blob_id=blob WHERE id=file;
 PERFORM attach_import(o,file);
 INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
 VALUES(cust,blob,'original',node,'video','1','{"duration_ms":8000}',now()) RETURNING id INTO variant;
 manifest:=manifest||jsonb_build_array(jsonb_build_object('ordinal',5,'variant_id',variant,'transport','url','payload_label','video1'));
 BEGIN
  PERFORM reserve_dispatch(o,v,3000000,'short',manifest);
  RAISE EXCEPTION 'missing input cost' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'reservation denied: cap_mismatch' THEN RAISE; END IF; END;
 a:=reserve_dispatch(o,v,4260000,'mixed',manifest);
 IF (SELECT sum(amount_mu) FROM input_metering WHERE task_id=o AND side='buy') IS DISTINCT FROM 1260000::numeric
 THEN RAISE EXCEPTION 'missing input proof'; END IF;
 x:=claim_send(a,'mixed-worker');
 token:=authorize_dispatch(a,'mixed-worker',x);
 IF consume_dispatch(token,'mixed') IS NULL THEN RAISE EXCEPTION 'no permit'; END IF;
 PERFORM converge_dispatch(a,'e1','succeeded','trusted','u1');
 PERFORM confirm_procurement(a,4260000,1,seed);
 PERFORM estimate_procurement(a,4260000,1,seed);
 INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
 VALUES(cust,o,node,'out','output',1,'ready',9000,repeat('d',64),'video/mp4',10000);
 PERFORM settle_delivery(cust,o);
 IF NOT EXISTS(SELECT FROM holds WHERE task_id=o AND amount_mu=6500000 AND captured_mu=5800000 AND state='captured')
   OR (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=a)<>4260000
   OR (SELECT available_mu FROM wallets WHERE tenant_id=cust)<>4200000
   OR (SELECT sum(amount_mu) FROM billing_lines WHERE task_id=o)<>5800000 THEN RAISE EXCEPTION 'mixed order mismatch'; END IF;
 RAISE NOTICE 'PASS: sealed identity and buckets. Three images, audio, video URL, 6.50 authorized, 5.80 captured, 4.26 cost, 1.54 margin';
END $$;
ROLLBACK;
