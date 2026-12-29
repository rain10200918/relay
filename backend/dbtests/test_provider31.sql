-- 本文件仅在专用空库运行，模拟 HTTP、报价和对象验真，不发送网络请求。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $lab$
DECLARE
 cust uuid; ky uuid; model uuid; sale uuid; buy uuid; ch uuid; acct uuid; rt uuid; v uuid;
 kb uuid; sb uuid; pool uuid; o uuid; o2 uuid; a uuid; a2 uuid; ticket uuid; gen bigint; rid uuid;
 node uuid; sc uuid; cred uuid; cat uuid; fx uuid; dig text; cl record;
 params jsonb:='{"duration":10,"prompt":"test","resolution":"720p"}';
 rec jsonb:='{"model":"SEEDANCE_26_V3","minDuration":4,"maxDuration":30,"maxImages":30,"maxVideos":10,"maxAudios":10,"resolutions":["720p"],"aspectRatios":["16:9","9:16"],"priceBeans":55,"billingMode":"PER_REQUEST","priceUnit":"REQUEST","currency":"HAPPY_BEANS"}';
BEGIN
 INSERT INTO tenants(name) VALUES('star lab') RETURNING id INTO cust;
 INSERT INTO wallets(tenant_id) VALUES(cust);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(cust,'lab',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO ky;
 PERFORM credit_wallet(cust,gen_random_uuid()::text,50000000);
 INSERT INTO models(code,media,capabilities) VALUES('seedance-2.6','video',
  '{"default_aspect_ratio":"16:9","aspect_ratios":["16:9","9:16"],"min_duration":4,"max_duration":30,"supports_auto_duration":false}')
 RETURNING id INTO model;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(model,'sale','video',1,'{"billing":"per_video","unit_mu":1000000}',now(),'lab') RETURNING id INTO sale;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(model,sale);
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(model,'buy','upstream',1,'{"billing":"native"}',now(),'lab') RETURNING id INTO buy;
 INSERT INTO channels(code,supplier,adapter) VALUES('test-star','lab','starcreate') RETURNING id INTO ch;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(ch,'a','offline') RETURNING id INTO acct;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('test-scope','pool',16) RETURNING id INTO sb;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES('test-key','account',8) RETURNING id INTO kb;
 INSERT INTO funding_pools(code,approved_mu) VALUES('test-money',10000000) RETURNING id INTO pool;
 INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,pool);
 INSERT INTO provider_scopes(provider_code,external_ref,scope_bucket,shared_pool)
 VALUES('starcreate','lab',sb,pool) RETURNING id INTO sc;
 INSERT INTO provider_credentials(scope_id,account_id,key_bucket) VALUES(sc,acct,kb) RETURNING id INTO cred;
 dig:=encode(sha256(convert_to(rec::text,'UTF8')),'hex');
 INSERT INTO provider_catalog(scope_id,upstream_model,entry,catalog_digest,source_ref)
 VALUES(sc,rec->>'model',rec,dig,'lab-catalog') RETURNING id INTO cat;
 INSERT INTO provider_model_gate VALUES(sc,rec->>'model',cat,'enabled',clock_timestamp(),now()+interval '10 minutes','lab');
 INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
 VALUES(acct,'HAPPY_BEANS',1000000,100,'lab-buy') RETURNING id INTO fx;
 FOR n IN 1..2 LOOP
 BEGIN
 INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
 VALUES(buy,acct,rec->>'model',dig,fx,CASE WHEN n=1 THEN 'per_second' ELSE 'per_video' END,jsonb_build_object('720p',jsonb_build_object('unit',CASE WHEN n=1 THEN 55 ELSE 54 END)));
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(model,ch,acct,'standard') RETURNING id INTO rt;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
 VALUES(rt,model,1,rec->>'model','https://starcreateai.com/api/open/v1','star-1','{"read_window_s":7200}',buy,
 jsonb_build_object('catalog_digest',dig)) RETURNING id INTO v;
 INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref,replay_window_s)
 VALUES(v,cred,sc,cat,rec->>'model',7200,'lab',300);
  RAISE EXCEPTION 'wrong price dimension accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'catalog tariff mismatch' THEN RAISE; END IF; END;
 END LOOP;
 RAISE NOTICE 'PASS tariff guard: wrong unit and understated unit price rejected';
 INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
 VALUES(buy,acct,rec->>'model',dig,fx,'per_video','{"720p":{"unit":55},"720p_with_video":{"unit":55}}');
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(model,ch,acct,'standard') RETURNING id INTO rt;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
 VALUES(rt,model,1,rec->>'model','https://starcreateai.com/api/open/v1','star-1','{"read_window_s":7200}',buy,
 jsonb_build_object('catalog_digest',dig)) RETURNING id INTO v;
 INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref,replay_window_s)
 VALUES(v,cred,sc,cat,rec->>'model',7200,'lab',300);
 INSERT INTO route_limits VALUES(v,sb);
 BEGIN
  UPDATE routes SET state='active',current_version=v WHERE id=rt;
  RAISE EXCEPTION 'missing key budget accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'provider binding or poll buckets missing' THEN RAISE; END IF; END;
 INSERT INTO route_limits VALUES(v,kb);
 INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats) VALUES(v,'closed',now(),now(),'{}');
 UPDATE routes SET state='active',current_version=v WHERE id=rt;
 o:=submit_order(cust,ky,'demo1',model,'video',params);
 UPDATE models SET capabilities=capabilities||'{"default_aspect_ratio":"9:16"}' WHERE id=model;
 IF o<>submit_order(cust,ky,'demo1',model,'video',params) OR (SELECT params0.params->>'aspect_ratio' FROM tasks params0 WHERE id=o)<>'16:9'
 THEN RAISE EXCEPTION 'default changed after replay'; END IF;
 BEGIN
  PERFORM submit_order(cust,ky,'bad',model,'video',params||'{"aspect_ratio":"4:1"}');
  RAISE EXCEPTION 'bad ratio accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'unsupported aspect ratio' THEN RAISE; END IF; END;
 a:=reserve_dispatch(o,v,550000,repeat('a',64));
 gen:=claim_send(a,'worker');
 IF provider_request_id(a,'worker',gen+1) IS NOT NULL THEN RAISE EXCEPTION 'stale assembly'; END IF;
 rid:=provider_request_id(a,'worker',gen);
 PERFORM seal_provider_request(a,'worker',gen,repeat('a',64),repeat('b',64),'vault://lab/v1');
 ticket:=authorize_dispatch(a,'worker',gen);
 BEGIN
  PERFORM consume_dispatch(ticket,repeat('a',64));
  RAISE EXCEPTION 'wire tamper missed' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'wire digest mismatch' THEN RAISE; END IF; END;
 IF rid IS NULL OR consume_dispatch(ticket,repeat('b',64)) IS DISTINCT FROM rid THEN RAISE EXCEPTION 'missing original id'; END IF;
 PERFORM converge_dispatch(a,'202','unknown','trusted:202','vid_lab');
 IF NOT EXISTS(SELECT FROM attempts WHERE id=a AND upstream_id='vid_lab' AND provider_scope='provider/'||sc)
   OR NOT EXISTS(SELECT FROM tasks WHERE id=o AND status='confirming') OR (SELECT held_mu FROM funding_pools WHERE id=pool)<>550000
   OR EXISTS(SELECT FROM claim_provider_replay(a,repeat('b',64),'person','fence'))
 THEN RAISE EXCEPTION '202 mishandled'; END IF;
 -- 移除新单资格仍须允许旧任务按原 ID 收敛。
 o2:=submit_order(cust,ky,'demo2',model,'video',params);
 a2:=reserve_dispatch(o2,v,550000,repeat('c',64));
 gen:=claim_send(a2,'worker2');
 PERFORM seal_provider_request(a2,'worker2',gen,repeat('c',64),repeat('d',64),'vault://lab/v2');
 UPDATE provider_model_gate SET state='blocked' WHERE scope_id=sc;
 ticket:=authorize_dispatch(a2,'worker2',gen); IF ticket IS NOT NULL OR (SELECT state FROM attempts WHERE id=a2)<>'voided'
 THEN RAISE EXCEPTION 'blocked route sent'; END IF;
 PERFORM request_cancel(o2);
 UPDATE attempts SET next_poll_at=now()-interval '2 seconds' WHERE id=a;
 UPDATE jobs SET due_at=now()-interval '2 seconds' WHERE attempt_id=a AND kind='verify';
 SELECT * INTO STRICT cl FROM claim_poll(sc,'poller');
 PERFORM finish_poll(a,'poller',cl.fence,'succeeded',NULL,'trusted:get','vid_lab');
 IF NOT EXISTS(SELECT FROM tasks WHERE id=o AND status='transferring')
   OR NOT EXISTS(SELECT FROM holds WHERE task_id=o AND state='open')
 THEN RAISE EXCEPTION 'captured before transfer'; END IF;
 PERFORM confirm_native(a,acct,55,0,1,'lab-invoice-1');
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
 VALUES('test-out','mock','https://store.invalid','media','ref','{}') RETURNING id INTO node;
 INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
 VALUES(cust,o,node,'out','output',1,'ready',9000,repeat('d',64),'video/mp4',10000);
 PERFORM settle_delivery(cust,o);
 IF NOT EXISTS(SELECT FROM holds WHERE task_id=o AND captured_mu=1000000 AND state='captured')
 OR (SELECT spent_mu FROM funding_pools WHERE id=pool)<>550000 OR (SELECT held_mu FROM funding_pools WHERE id=pool)<>0
 OR EXISTS(SELECT FROM quota_buckets WHERE id IN (kb,sb) AND occupied<>0)
 THEN RAISE EXCEPTION 'settlement or release mismatch'; END IF;
 -- 仅测试版启用 300 秒合同窗口，工单和隔离凭据均为桩。不能带新 ID 再投。
 UPDATE provider_model_gate SET state='enabled' WHERE scope_id=sc;
 o2:=submit_order(cust,ky,'demo3',model,'video',params);
 a2:=reserve_dispatch(o2,v,550000,repeat('e',64));
 gen:=claim_send(a2,'worker3');
 PERFORM seal_provider_request(a2,'worker3',gen,repeat('e',64),repeat('f',64),'vault://lab/v3');
 ticket:=authorize_dispatch(a2,'worker3',gen);
 rid:=consume_dispatch(ticket,repeat('f',64));
 PERFORM converge_dispatch(a2,'timeout','unknown','trusted:timeout');
 IF EXISTS(SELECT FROM claim_provider_replay(a2,repeat('a',64),'lab-recovery','old-egress-fenced'))
 THEN RAISE EXCEPTION 'changed request replayed'; END IF;
 SELECT * INTO STRICT cl FROM claim_provider_replay(a2,repeat('f',64),'lab-recovery','old-egress-fenced');
 IF cl.original_id IS DISTINCT FROM rid OR cl.wire_ref<>'vault://lab/v3'
   OR EXISTS(SELECT FROM claim_provider_replay(a2,repeat('f',64),'again','isolated'))
   OR (SELECT count(*) FROM attempts WHERE task_id=o2)<>1
 THEN RAISE EXCEPTION 'replay duplicated purchase'; END IF;
 BEGIN
   PERFORM confirm_native(a2,acct,0,0,1,'lab-premature');
   RAISE EXCEPTION 'unfenced zero bill released' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'recovery outlet not fenced' THEN RAISE; END IF; END;
 BEGIN
   PERFORM converge_dispatch(a2,'early','rejected','evidence');
   RAISE EXCEPTION 'unfenced rejection released' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'recovery outlet not fenced' THEN RAISE; END IF; END;
 PERFORM close_provider_replay(a2,'lab-guard','lab-recovery-fenced');
 PERFORM confirm_native(a2,acct,0,0,1,'lab-declined');
 PERFORM converge_dispatch(a2,'reject','rejected','evidence');
 IF (SELECT held_mu FROM funding_pools WHERE id=pool)<>0 THEN RAISE EXCEPTION 'unreleased'; END IF;
 RAISE NOTICE 'PASS V3.1 controlled replay original id and signed envelope, no second reservation';
 RAISE NOTICE 'PASS V3.1 StarCreate mock: account and key caps, defaults, signed payload, 202, catalog stop, polling, private storage proof, 55 units and single capture';
END $lab$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
