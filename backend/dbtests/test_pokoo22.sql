-- 测试数据库本地模拟双渠道，不与供应商通信。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
\set local_catalog `cat ../db/catalog.json`
\set pokoo_catalog `cat ../internal/pokoodata/catalog.json`
SELECT init_local(:'local_catalog'::jsonb,sha256(uuid_send(gen_random_uuid())),'file://local','files');
SELECT set_config('relay.pokoo_catalog',:'pokoo_catalog',true);
SELECT set_config('relay.lab_config','{"stations":[{"code":"STC-01","limit":20},{"code":"POK-02","limit":24}]}',true);
DO $checks$
DECLARE data jsonb:=current_setting('relay.pokoo_catalog')::jsonb; bad jsonb;
BEGIN
 -- 未经审核的币种、计量、二次素材计费与维护模型不得发布。
 FOREACH bad IN ARRAY ARRAY[
   jsonb_set(data,'{0,currency}','"HAPPY_BEANS"'),
   jsonb_set(data,'{0,priceUnit}','"SECOND"'),
   jsonb_set(data,'{1,outputCount}','2'),
   jsonb_set(data,'{0,resolutionPrices,720p_with_video}','120'),
   jsonb_set(data,'{2,maintenance}','true')
 ] LOOP
   BEGIN
     PERFORM init_pokoo_local(bad,24);
     RAISE EXCEPTION 'invalid catalog accepted' USING ERRCODE='22000';
   EXCEPTION WHEN raise_exception THEN
     IF SQLERRM<>'Pokoo tariff mismatch' AND SQLERRM NOT LIKE 'Pokoo tier mismatch:%' THEN RAISE; END IF;
   END;
 END LOOP;
 IF EXISTS(SELECT FROM channels WHERE adapter='pokoo') OR (SELECT count(*) FROM funding_pools)<>1
 THEN RAISE EXCEPTION 'partial catalog installation'; END IF;
END $checks$;
\ir ../testkit/multi/pokoo.sql
SELECT init_pokoo_local(:'pokoo_catalog'::jsonb,24);
DO $cases$
DECLARE sc uuid; pool uuid; customer uuid; api uuid; acct uuid; model uuid; v uuid;
 node uuid; blob uuid; file uuid; variant uuid; refs jsonb; manifest jsonb;
 tid uuid; aid uuid; gen bigint; ticket uuid; params jsonb; rec record; lease record; receipt bigint;
 rebound uuid;
BEGIN
 SELECT id,shared_pool INTO STRICT sc,pool FROM provider_scopes WHERE provider_code='pokoo';
 SELECT account_id INTO STRICT acct FROM provider_credentials WHERE scope_id=sc;
 SELECT tenant_id,id INTO STRICT customer,api FROM api_keys;
 SELECT id INTO STRICT node FROM storage_nodes;
 IF (SELECT count(*) FROM provider_bindings WHERE scope_id=sc AND replay_window_s=0)<>3
    OR (SELECT count(*) FROM funding_pools)<>2
    OR (SELECT count(*) FROM routes WHERE state='active')<>9
 THEN RAISE EXCEPTION 'wrong scope or credentials'; END IF;
 BEGIN
   PERFORM init_pokoo_local(jsonb_set(current_setting('relay.pokoo_catalog')::jsonb,'{0,pricePoints}','59'),24);
   RAISE EXCEPTION 'changed catalog silently accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN
   IF SQLERRM<>'changed Pokoo mock catalog requires review' THEN RAISE; END IF;
 END;
 -- 不允许复用星创端点，也不授予 Pokoo 不确定提交的二次发单。
 FOR rec IN SELECT * FROM (VALUES
   ('https://starcreateai.com/api/open/v1',0),
   ('https://pokoo.wiki/v1',60)
 ) t(target,replay) LOOP
   BEGIN
     INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
     SELECT route_id,model_id,2,upstream_model,rec.target,adapter_revision,features,price_id,evidence
       FROM route_versions WHERE upstream_model='KOKO-seedance-2.6' AND revision=1 RETURNING id INTO rebound;
     INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,
       read_window_s,approval_ref,replay_window_s)
     SELECT rebound,credential_id,scope_id,catalog_id,upstream_model,read_window_s,'invalid',rec.replay
       FROM provider_bindings WHERE scope_id=sc AND upstream_model='KOKO-seedance-2.6';
     RAISE EXCEPTION 'unapproved binding' USING ERRCODE='22000';
   EXCEPTION WHEN raise_exception THEN
     IF SQLERRM<>'binding identity, native price or catalog mismatch' THEN RAISE; END IF;
   END;
 END LOOP;
 IF EXISTS(SELECT FROM models WHERE code LIKE 'pokoo-%')
    OR (SELECT count(*) FROM sales_bindings)<>4
    OR (SELECT count(*) FROM (SELECT m.id FROM models m JOIN routes r ON m.id=r.model_id
        JOIN channels c ON c.id=r.channel_id WHERE m.media='video' AND m.enabled AND m.listed
        GROUP BY m.id HAVING count(DISTINCT c.adapter)=2) pairs)<>3
 THEN RAISE EXCEPTION 'duplicate public model or sale'; END IF;
 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
 params:='{"prompt":"ref","resolution":"720p","duration":15}';
 IF NOT has_offer(model,params,7500000,'{}',(SELECT id FROM channels WHERE adapter='starcreate'))
   OR NOT has_offer(model,params,7500000,'{}',(SELECT id FROM channels WHERE adapter='pokoo'))
 THEN RAISE EXCEPTION 'missing fallback'; END IF;
 UPDATE channels SET enabled=false WHERE adapter='starcreate';
 UPDATE provider_model_gate SET state='review' WHERE scope_id=sc;
 IF admit_local(customer,api,'gate',model,'video',params,NULL) IS NOT NULL
 THEN RAISE EXCEPTION 'unreviewed model admitted'; END IF;
 UPDATE provider_model_gate SET state='enabled' WHERE scope_id=sc;
 UPDATE channels SET enabled=false WHERE adapter='pokoo';
 IF admit_local(customer,api,'gate',model,'video',params,NULL) IS NOT NULL
 THEN RAISE EXCEPTION 'paused Pokoo purchase admitted'; END IF;
 UPDATE channels SET enabled=(adapter='pokoo');

 INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
  VALUES(customer,node,'in','1',repeat('a',64),2000,'video','video/mp4',3210,1280,720,'private') RETURNING id INTO blob;
 INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
  VALUES(customer,node,'in','input','ready',blob) RETURNING id INTO file;
 INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
  VALUES(customer,blob,'original',node,'in','1','{"duration_ms":3210}',now()) RETURNING id INTO variant;
 refs:=jsonb_build_array(jsonb_build_object('type','video','role','reference_video','file_id',file));
 manifest:=jsonb_build_array(jsonb_build_object('ordinal',1,'variant_id',variant,'transport','url','payload_label','v1'));

 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.5';
 SELECT version_id INTO STRICT v FROM provider_bindings WHERE scope_id=sc AND upstream_model='KOKO-seedance-2.5-full';
 IF route_fits(v,params||'{"duration":7}'::jsonb)
   OR has_offer(model,params||'{"duration":7}'::jsonb,10000000)
   OR (SELECT array_agg(s ORDER BY s) FROM generate_series(4,30) s
        WHERE route_fits(v,params||jsonb_build_object('duration',s))) IS DISTINCT FROM ARRAY[5,6,8,10,12,15,20,25,30]
   OR admit_local(customer,api,'bad-duration',model,'video',params||'{"duration":7}'::jsonb,NULL) IS NOT NULL
   OR admit_local(customer,api,'low-margin',model,'video',params||'{"duration":10}'::jsonb,NULL) IS NOT NULL
   OR EXISTS(SELECT FROM tasks) OR EXISTS(SELECT FROM wallets WHERE held_mu<>0)
 THEN RAISE EXCEPTION 'unsupported duration, margin or hold'; END IF;
 IF NOT route_margin_ok(v,5300000,6300000,55000) OR route_margin_ok(v,5300000,6300000,55001)
   OR route_fits(v,params||'{"video_count":11}'::jsonb) OR route_fits(v,params||'{"aspect_ratio":"auto"}'::jsonb)
   OR route_fits(v,params||'{"resolution":"1080p"}'::jsonb)
 THEN RAISE EXCEPTION 'incorrect offer or margin boundary'; END IF;
 UPDATE channels SET enabled=true WHERE adapter='starcreate';
 tid:=admit_local(customer,api,'star-only',model,'video',params||'{"duration":17}'::jsonb,NULL);
 IF tid IS NULL THEN RAISE EXCEPTION 'lost StarCreate duration'; END IF;
 BEGIN
   PERFORM reserve_dispatch(tid,v,5300000,repeat('a',64));
   RAISE EXCEPTION 'unsupported Pokoo duration dispatched' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN
   IF SQLERRM<>'reservation denied: incompatible Pokoo specification' THEN RAISE; END IF;
 END;
 IF request_cancel(tid)<>'canceled' THEN RAISE EXCEPTION 'cancellation failed'; END IF;
 UPDATE channels SET enabled=false WHERE adapter='starcreate';
 SELECT version_id INTO STRICT v FROM provider_bindings WHERE scope_id=sc AND upstream_model='KOKO-happywan-FLQZ-720p';
 IF route_fits(v,params||'{"image_count":50,"video_count":10,"audio_count":1}'::jsonb)
   OR NOT route_fits(v,params||'{"image_count":50,"video_count":10}'::jsonb)
 THEN RAISE EXCEPTION 'HappyWan reference total'; END IF;
 FOR rec IN SELECT * FROM (VALUES
   ('seedance-2.6','seed26',7900000,6000000,60,15),
   ('seedance-2.5','seed25',10400000,5300000,53,20),
   ('happywan','wan',22900000,5500000,55,45),
   ('seedance-2.6','refund',7900000,6000000,60,15)
 ) t(product,ref,sale_mu,buy_mu,points,secs)
 LOOP
   SELECT m.id,r.current_version INTO STRICT model,v FROM models m JOIN routes r ON r.model_id=m.id
      JOIN channels ch ON ch.id=r.channel_id WHERE m.code=rec.product AND ch.adapter='pokoo';
   params:=jsonb_build_object('prompt','test','duration',rec.secs,'references',refs,'resolution','720p');
   tid:=admit_local(customer,api,rec.ref,model,'video',params,rec.sale_mu);
   IF tid IS NULL OR NOT route_affordable(tid,v,rec.buy_mu) OR (SELECT amount_mu FROM holds WHERE task_id=tid) IS DISTINCT FROM rec.sale_mu::bigint
       OR admit_local(customer,api,rec.ref,model,'video',params,rec.sale_mu) IS DISTINCT FROM tid
   THEN RAISE EXCEPTION 'request or sale mismatch %',rec.ref; END IF;
   aid:=reserve_dispatch(tid,v,rec.buy_mu,repeat('a',64),manifest);
   IF route_affordable(tid,v,rec.buy_mu) OR NOT EXISTS(SELECT FROM native_quotes WHERE attempt_id=aid AND detail->>'currency'='KOKO_POINTS'
        AND (detail->>'amount')::numeric=rec.points AND cap_mu=rec.buy_mu
        AND detail->>'tier'='720p_with_video' AND detail->>'billing'='per_video')
   THEN RAISE EXCEPTION 'incorrect native points or reference price %',rec.ref; END IF;
   gen:=claim_send(aid,'worker');
   PERFORM seal_provider_request(aid,'worker',gen,repeat('a',64),repeat('b',64),'vault://lab/v1',
     clock_timestamp()+interval '3 hours');
   ticket:=authorize_dispatch(aid,'worker',gen);
   IF consume_dispatch(ticket,repeat('b',64)) IS NULL THEN RAISE EXCEPTION 'missing permit'; END IF;
   PERFORM converge_dispatch(aid,'submit','accepted','mock:queued',rec.ref);
   IF estimate_pokoo(aid) IS NOT NULL THEN RAISE EXCEPTION 'premature posting'; END IF;
   UPDATE attempts SET next_poll_at=now()-interval '1 second' WHERE id=aid;
   UPDATE jobs SET due_at=now()-interval '1 second' WHERE attempt_id=aid AND kind='verify';
   SELECT * INTO STRICT lease FROM claim_poll(sc,'poller');
   PERFORM finish_poll(aid,'poller',lease.fence,
     CASE WHEN rec.ref='refund' THEN 'failed' ELSE 'succeeded' END,NULL,'mock:poll',rec.ref);
   IF rec.ref='refund' THEN
     PERFORM confirm_native(aid,acct,rec.points,rec.points,1,'refund-pair');
     IF NOT EXISTS(SELECT FROM holds WHERE task_id=tid AND state='released' AND captured_mu=0)
       OR NOT EXISTS(SELECT FROM native_reconciliation WHERE attempt_id=aid AND net_mu=0
         AND debit=rec.points AND refund=rec.points)
     THEN RAISE EXCEPTION 'refund did not restore both ledgers'; END IF;
   ELSE
     PERFORM estimate_pokoo(aid);
     PERFORM estimate_pokoo(aid);
     IF NOT EXISTS(SELECT FROM purchase_scopes WHERE attempt_id=aid AND NOT confirmed AND target_mu=rec.buy_mu)
       OR (SELECT held_mu FROM funding_pools WHERE id=pool)<>rec.buy_mu
       OR EXISTS(SELECT FROM native_facts WHERE attempt_id=aid AND kind='bill')
       OR NOT EXISTS(SELECT FROM holds WHERE task_id=tid AND state='open')
     THEN RAISE EXCEPTION 'estimate or delivery evidence mismatch'; END IF;
     INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
       VALUES(customer,tid,node,rec.ref,'output',1,'ready',9000,repeat('e',64),
          'video/mp4',rec.secs*1000);
     receipt:=settle_delivery(customer,tid);
     IF settle_delivery(customer,tid)<>receipt OR (SELECT count(*) FROM billing_lines WHERE task_id=tid)<>2
      OR NOT EXISTS(SELECT FROM wallet_entries WHERE id=receipt AND amount_mu=rec.sale_mu)
     THEN RAISE EXCEPTION 'duplicate or incorrect capture %',rec.ref; END IF;
     PERFORM confirm_native(aid,acct,rec.points,0,1,'final-'||rec.ref);
     PERFORM confirm_native(aid,acct,rec.points,0,1,'final-'||rec.ref);
     IF estimate_pokoo(aid) IS NOT NULL THEN RAISE EXCEPTION 'bill replaced by estimate'; END IF;
   END IF;
 END LOOP;
 IF (SELECT spent_mu FROM funding_pools WHERE id=pool)<>16800000
    OR (SELECT available_mu FROM wallets WHERE tenant_id=customer)<>958800000
    OR EXISTS(SELECT FROM funding_pools WHERE held_mu<>0) OR EXISTS(SELECT FROM wallets WHERE held_mu<>0)
    OR EXISTS(SELECT FROM quota_buckets WHERE occupied<>0)
    OR EXISTS(SELECT FROM wallet_drift) OR EXISTS(SELECT FROM funding_drift)
 THEN RAISE EXCEPTION 'ledger mismatch or leaked reservations'; END IF;
 RAISE NOTICE 'PASS Pokoo unified sales and channel fallback, margin floors, references, three per-task videos, discrete durations, delivery, estimates, bills and refunds';
END $cases$;
-- 两个方向均覆盖同一客户合同、首次确认零账单、跨帐号二次占位和最终只捕获一次。
DO $failover$
DECLARE tenant uuid; api uuid; model uuid; node uuid; star uuid; pokoo uuid;
    params jsonb:='{"prompt":"switch","resolution":"720p","duration":15}';
    k int; i int; tid uuid; aid uuid; version uuid; account uuid; cap bigint;
    gen bigint; ticket uuid; rec bigint; target uuid[]; channel uuid;
BEGIN
 UPDATE channels SET enabled=true;
 SELECT tenant_id,id INTO STRICT tenant,api FROM api_keys;
 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
 SELECT id INTO STRICT node FROM storage_nodes;
 SELECT id INTO STRICT star FROM route_versions WHERE upstream_model='SEEDANCE_26_V3';
 SELECT id INTO STRICT pokoo FROM route_versions WHERE upstream_model='KOKO-seedance-2.6';
 FOR k IN 1..2 LOOP
   target:=CASE WHEN k=1 THEN ARRAY[star,pokoo] ELSE ARRAY[pokoo,star] END;
   tid:=admit_local(tenant,api,'switch-'||k,model,'video',params,7500000);
   FOR i IN 1..2 LOOP
     version:=target[i];
     cap:=CASE WHEN version=star THEN 550000 ELSE 6000000 END;
     SELECT v.account_id,r.channel_id INTO STRICT account,channel FROM route_versions v JOIN routes r ON r.id=v.route_id
       WHERE v.id=version;
     IF NOT route_affordable(tid,version,cap) THEN RAISE EXCEPTION 'eligible target lost'; END IF;
     aid:=reserve_dispatch(tid,version,cap,repeat('a',64));
     gen:=claim_send(aid,'worker');
     PERFORM seal_provider_request(aid,'worker',gen,repeat('a',64),repeat('b',64),'vault://lab/v1');
     ticket:=authorize_dispatch(aid,'worker',gen);
     IF consume_dispatch(ticket,repeat('b',64)) IS NULL THEN RAISE EXCEPTION 'missing send permit'; END IF;
     IF i=1 THEN
       IF NOT has_offer(model,params,7500000,'{}',channel)
          OR route_affordable(tid,target[2],CASE WHEN target[2]=star THEN 550000 ELSE 6000000 END)
       THEN RAISE EXCEPTION 'open funding must prevent resubmission'; END IF;
       PERFORM confirm_native(aid,account,0,0,1,'declined-'||k);
       PERFORM converge_dispatch(aid,'submit','rejected','mock:declined',NULL,true);
       PERFORM converge_dispatch(aid,'submit','rejected','mock:declined',NULL,true);
       IF NOT EXISTS(SELECT FROM tasks WHERE id=tid AND status='queued')
          OR (SELECT held_mu FROM wallets WHERE tenant_id=tenant)<>7500000
          OR EXISTS(SELECT FROM funding_pools WHERE held_mu<>0)
       THEN RAISE EXCEPTION 'rejected supplier should not consume customer funds'; END IF;
     ELSE
       PERFORM converge_dispatch(aid,'submit','succeeded','mock:accepted','retry-'||k);
       PERFORM confirm_native(aid,account,CASE WHEN version=star THEN 55 ELSE 60 END,0,1,'accepted-'||k);
       INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
       VALUES(tenant,tid,node,'result-'||k,'output',1,'ready',9000,repeat('e',64),'video/mp4',15000);
       rec:=settle_delivery(tenant,tid);
       IF rec IS DISTINCT FROM settle_delivery(tenant,tid)
          OR (SELECT count(*) FROM wallet_entries WHERE task_id=tid AND kind='hold')<>1
          OR (SELECT count(*) FROM wallet_entries WHERE task_id=tid AND kind='capture' AND amount_mu=7500000)<>1
          OR (SELECT sum(h.net_mu) FROM funding_holds h JOIN attempts a ON a.id=h.attempt_id WHERE a.task_id=tid)<>cap
       THEN RAISE EXCEPTION 'double billed after switch'; END IF;
     END IF;
   END LOOP;
 END LOOP;
 IF EXISTS(SELECT FROM funding_drift) OR EXISTS(SELECT FROM wallet_drift)
    OR EXISTS(SELECT FROM funding_pools WHERE held_mu<>0) OR EXISTS(SELECT FROM quota_buckets WHERE occupied<>0)
    OR EXISTS(SELECT FROM wallets WHERE held_mu<>0)
 THEN RAISE EXCEPTION 'switch drift or leaked holds'; END IF;
 RAISE NOTICE 'PASS both cross-provider retry directions, single hold and capture, original native currencies';
END $failover$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
