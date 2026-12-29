-- 01..10 之后，仅在空白隔离演练库执行。测试所有者构造已验真的上游事实，结尾回滚。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $cases$
DECLARE
 t uuid; t2 uuid; k uuid; mdl uuid; sale uuid; sale2 uuid; buyer uuid; ch uuid; acct uuid; r uuid; version_id0 uuid;
 node uuid; original uuid; f uuid; args jsonb; ctx jsonb; o uuid; a uuid; o2 uuid; a2 uuid; ev bigint;
 image uuid; ip uuid; timage uuid; captured bigint; refund bigint; r1 bigint; w wallets%ROWTYPE;
 receipt text:='demo/'||gen_random_uuid(); mark text;
BEGIN
 IF sale_line('tokens','token',3,1500000,1,0,1000000)->>'amount_mu'<>'5'
    OR sale_line('sec','second',5001,100000,1000)->>'amount_mu'<>'600000'
    OR sale_line('sec','second',5001,500000,1)->>'amount_mu'<>'2500500'
 THEN RAISE EXCEPTION 'incorrect rounding'; END IF;
 INSERT INTO tenants(name,max_outstanding) VALUES('billing A',1) RETURNING id INTO t;
 INSERT INTO tenants(name) VALUES('billing B') RETURNING id INTO t2;
 INSERT INTO wallets(tenant_id) VALUES(t),(t2);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(t,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO k;
 r1:=credit_wallet(t,receipt,10000000);
 IF credit_wallet(t,receipt,10000000)<>r1 THEN RAISE EXCEPTION 'credit duplicated'; END IF;
 BEGIN
  PERFORM credit_wallet(t2,receipt,10000000);
  RAISE EXCEPTION 'cross-tenant duplicate receipt' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'receipt conflict' THEN RAISE; END IF; END;
 INSERT INTO models(code,media,capabilities) VALUES(gen_random_uuid()::text,'video','{}') RETURNING id INTO mdl;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(mdl,'sale','contract',1,
     '{"billing":"per_second","basis":"actual","min_ms":5000,"unit_mu":500000,"input_video_mu":100000,"input_max_ms":15000}',
     now(),'fixture') RETURNING id INTO sale;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(mdl,'sale','contract',2,'{"billing":"per_video","unit_mu":3000000}',now(),'fixture') RETURNING id INTO sale2;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(mdl,sale);
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(mdl,'buy','upstream',1,'{"max_mu":2250000}',now(),'fixture') RETURNING id INTO buyer;
 INSERT INTO channels(code,supplier,adapter) VALUES(gen_random_uuid()::text,'mock','test') RETURNING id INTO ch;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(ch,'test','stub') RETURNING id INTO acct;
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(mdl,ch,acct,'standard') RETURNING id INTO r;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id)
 VALUES(r,mdl,1,'mock','https://vendor.example.com','1','{}',buyer) RETURNING id INTO version_id0;
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
 VALUES(gen_random_uuid()::text,'mock','https://store.example.com','demo','stub','{}') RETURNING id INTO node;
 args:=jsonb_build_object('duration',10,'prompt','demo','resolution','720p','references',
       jsonb_build_array(jsonb_build_object('type','video','role','reference_video','url_digest',repeat('a',64))));
 ctx:=jsonb_build_object('1',jsonb_build_object('node_id',node,'source_secret_ref','token/one',
      'expires_at',clock_timestamp()+interval '10 minutes','url_digest',repeat('a',64)));
 BEGIN
   PERFORM submit_order(t,k,'one',mdl,'video',args,6499999,NULL,'standard',ctx);
   RAISE EXCEPTION 'limit bypass' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'max charge exceeded' THEN RAISE; END IF; END;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=t) OR (SELECT outstanding FROM tenants WHERE id=t)<>0
 THEN RAISE EXCEPTION 'unsuccessful order survived'; END IF;
 o:=submit_order(t,k,'one',mdl,'video',args,6500000,NULL,'standard',ctx);
 UPDATE sales_bindings SET price_id=sale2 WHERE model_id=mdl;
 IF submit_order(t,k,'one',mdl,'video',args,6500000,NULL,'standard',ctx)<>o OR
   (SELECT sum(amount_mu) FROM holds WHERE task_id=o)<>6500000 OR
   (SELECT count(*) FROM outbox WHERE aggregate_id=o AND event_type='task.accepted')<>1 OR
   (SELECT count(*) FROM media_jobs WHERE task_id=o AND kind='fetch')<>1 OR
   (SELECT quote->>'min_sale_mu' FROM tasks WHERE id=o)<>'2500000'
 THEN RAISE EXCEPTION 'acceptance mismatch'; END IF;
 BEGIN
   PERFORM submit_order(t,k,'one',mdl,'video',args,7000000,NULL,'standard',ctx);
   RAISE EXCEPTION 'changed limit allowed' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'idempotency conflict' THEN RAISE; END IF; END;
 BEGIN
   PERFORM submit_order(t,k,'two',mdl,'video','{"duration":10}');
   RAISE EXCEPTION 'exceeded outstanding' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'tenant backlog full' THEN RAISE; END IF; END;
 RAISE NOTICE 'PASS B1. Correct rounding, credit identity, authorization, admission, price lock and replay';
 -- 仅模拟媒体工作进程的验真回执，不执行存储或供应商网络调用。
 SELECT file_id INTO STRICT f FROM upload_requests WHERE parent_task=o AND slot=1;
 INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
 VALUES(t,node,'coast','g1',repeat('b',64),1000,'video','video/mp4',8000,1280,720,'test') RETURNING id INTO original;
 UPDATE media_files SET state='ready',blob_id=original WHERE id=f;
 PERFORM attach_import(o,f);
 IF (SELECT stage FROM tasks WHERE id=o)<>'waiting_route' THEN RAISE EXCEPTION 'input not ready'; END IF;
 -- 跳过调度，测试所有者直接造成功结果用于客户账务单测。调度实际流程另测。
 INSERT INTO attempts(task_id,model_id,attempt_no,version_id,provider_scope,state,estimate_mu,decision)
 VALUES(o,mdl,1,version_id0,'fixture','succeeded',2250000,'{}') RETURNING id INTO a;
 UPDATE tasks SET status='transferring' WHERE id=o;
 BEGIN
   PERFORM settle_delivery(t,o);
   RAISE EXCEPTION 'captured without output' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'incomplete delivery' THEN RAISE; END IF; END;
 BEGIN
   INSERT INTO billing_lines(task_id,line_no,price_id,basis,quantity,amount_mu) VALUES(o,1,buyer,'{}',1,2250000);
   RAISE EXCEPTION 'purchase price in customer bill' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'closed or mismatched sale' THEN RAISE; END IF; END;
 INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,state,bytes,sha256,mime,duration_ms)
 VALUES(t,o,node,'result','output','ready',11223,repeat('c',64),'video/mp4',10000);
 captured:=settle_delivery(t,o);
 IF settle_delivery(t,o)<>captured OR
   (SELECT sum(amount_mu) FROM billing_lines WHERE task_id=o) IS DISTINCT FROM 5800000::numeric OR
   (SELECT amount_mu FROM wallet_entries WHERE id=captured)<>5800000 OR
   (SELECT delta_available_mu FROM wallet_entries WHERE id=captured)<>700000 OR
   (SELECT count(*) FROM input_metering WHERE task_id=o AND price_id=sale AND amount_mu=800000)<>1 OR
   (SELECT outstanding FROM tenants WHERE id=t)<>0
 THEN RAISE EXCEPTION 'delivery totals or replay wrong'; END IF;
 BEGIN
   INSERT INTO billing_lines(task_id,line_no,price_id,basis,quantity,amount_mu) VALUES(o,3,sale,'{}',1,1);
   RAISE EXCEPTION 'late bill line allowed' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'closed or mismatched sale' THEN RAISE; END IF; END;
 refund:=refund_order(t,o,receipt||'/refund',1200000);
 IF refund_order(t,o,receipt||'/refund',1200000)<>refund THEN RAISE EXCEPTION 'refund duplicated'; END IF;
 BEGIN
   PERFORM refund_order(t,o,receipt||'/second',4600001);
   RAISE EXCEPTION 'over-refund allowed' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM NOT LIKE 'refund above%' THEN RAISE; END IF; END;
 SELECT * INTO STRICT w FROM wallets WHERE tenant_id=t;
 IF (w.available_mu,w.held_mu,w.seq) IS DISTINCT FROM (5400000::bigint,0::bigint,4::bigint)
 THEN RAISE EXCEPTION 'refund totals wrong'; END IF;
 RAISE NOTICE 'PASS B2. URL 6.50 held, 5.80 charged, 0.70 released, 1.20 refund, 5.40 available';
 o2:=submit_order(t,k,'two',mdl,'video','{"duration":10}');
 IF (SELECT amount_mu FROM holds WHERE task_id=o2)<>3000000 THEN RAISE EXCEPTION 'new sale not effective'; END IF;
 INSERT INTO attempts(task_id,model_id,attempt_no,version_id,provider_scope,state,estimate_mu,decision)
 VALUES(o2,mdl,1,version_id0,'fixture','unknown',2250000,'{}') RETURNING id INTO a2;
 BEGIN
   PERFORM close_unfulfilled(t,o2,'failed','investigating');
   RAISE EXCEPTION 'unknown released early' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'procurement unresolved' THEN RAISE; END IF; END;
 UPDATE tasks SET deadline=clock_timestamp()-interval '1 second' WHERE id=o2;
 ev:=close_unfulfilled(t,o2,'failed','delivery_deadline');
 IF close_unfulfilled(t,o2,'failed','delivery_deadline')<>ev OR
   (SELECT state FROM attempts WHERE id=a2)<>'unknown' OR (SELECT outstanding FROM tenants WHERE id=t)<>0
 THEN RAISE EXCEPTION 'unknown exposure or closure changed'; END IF;
 RAISE NOTICE 'PASS B3. Unknown cost protected, customer released only at deadline, no reopened obligation';
 PERFORM post_purchase(a,acct,'total','bill','202612/id1',1,2320000);
 PERFORM post_purchase(a,acct,'total','estimate','usage/id1',10,2250000);
 IF (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=a) IS DISTINCT FROM 2320000::numeric
 THEN RAISE EXCEPTION 'late accrual double counted'; END IF;
 PERFORM post_purchase(a,acct,'total','bill','202612/id1',2,2180000);
 IF post_purchase(a,acct,'total','bill','202612/id1',1,2320000)<>2180000 OR
   (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=a)<>2180000
 THEN RAISE EXCEPTION 'stale revision overrode newer bill'; END IF;
 BEGIN
   PERFORM post_purchase(a,acct,'total','bill','202612/id1',2,2190000);
   RAISE EXCEPTION 'same revision mutated' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'purchase revision conflict' THEN RAISE; END IF; END;
 BEGIN
   PERFORM post_purchase(a2,acct,'total','bill','202612/id1',1,2320000);
   RAISE EXCEPTION 'duplicate source' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'source belongs to another purchase' THEN RAISE; END IF; END;
 BEGIN
   PERFORM post_purchase(a2,gen_random_uuid(),'total','bill','202612/id2',1,2320000);
   RAISE EXCEPTION 'invalid purchase account' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'purchase account mismatch' THEN RAISE; END IF; END;
 PERFORM post_purchase(a2,acct,'output','estimate','usage/id2/out',1,2000000);
 PERFORM post_purchase(a2,acct,'input_video','estimate','usage/id2/in',1,250000);
 PERFORM post_purchase(a2,acct,'output','bill','202612/id2/out',1,2070000);
 PERFORM post_purchase(a2,acct,'input_video','bill','202612/id2/in',1,0);
 IF (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=a2)<>2070000
 THEN RAISE EXCEPTION 'partial coverage error'; END IF;
 BEGIN
   PERFORM post_purchase(a2,acct,'total','bill','202612/id2',1,2070000);
   RAISE EXCEPTION 'overlapping scopes' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'overlapping purchase coverage' THEN RAISE; END IF; END;
 RAISE NOTICE 'PASS B4. Late accrual, revisions, replay, wrong-account defense, partial coverage and reversal';
 INSERT INTO models(code,media,capabilities) VALUES(gen_random_uuid()::text,'image','{}') RETURNING id INTO image;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(image,'sale','picture',1,'{"billing":"per_image","unit_mu":150000}',now(),'fixture') RETURNING id INTO ip;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(image,ip);
 timage:=submit_order(t,k,'pictures',image,'image_generation','{"count":2,"resolution":"1024x1024"}');
 IF (SELECT amount_mu FROM holds WHERE task_id=timage)<>300000 THEN RAISE EXCEPTION 'image count'; END IF;
 UPDATE tasks SET cancel_requested_at=clock_timestamp() WHERE id=timage;
 PERFORM close_unfulfilled(t,timage,'canceled','client_request');
 SELECT * INTO STRICT w FROM wallets WHERE tenant_id=t;
 IF w.available_mu<>5400000 OR w.held_mu<>0 OR (SELECT outstanding FROM tenants WHERE id=t)<>0
 THEN RAISE EXCEPTION 'final balance'; END IF;
 RAISE NOTICE 'PASS B5. Per-image freeze and pre-dispatch cancellation';
END $cases$;
ROLLBACK;
