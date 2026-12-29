-- 仅在隔离测试库完成 01..10 后执行。测试最后回滚，允许序列产生空号。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $test$
DECLARE
 tenant uuid; key_id uuid; model uuid; sale uuid; buy uuid; channel uuid; acct uuid; route uuid; version uuid;
 bucket uuid; money uuid; task uuid; other_task uuid; attempt uuid; again uuid; ticket uuid; gen bigint; request_id uuid;
 node uuid; original uuid; src uuid; variant uuid; asset uuid; result text; amount bigint; manifest jsonb;
 params jsonb:='{"duration":10,"prompt":"demo","resolution":"720p"}';
BEGIN
 INSERT INTO tenants(name) VALUES('dispatch demo') RETURNING id INTO tenant;
 INSERT INTO wallets(tenant_id) VALUES(tenant);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(tenant,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO key_id;
 PERFORM credit_wallet(tenant,gen_random_uuid()::text,200000000);
 INSERT INTO models(code,media,capabilities) VALUES(gen_random_uuid()::text,'video','{}') RETURNING id INTO model;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(model,'sale','video',1,'{"billing":"per_video","unit_mu":10000000}',now(),'demo') RETURNING id INTO sale;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(model,sale);
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(model,'buy','seconds',1,'{"billing":"per_second","unit_mu":750000}',now(),'demo') RETURNING id INTO buy;
 INSERT INTO channels(code,supplier,adapter) VALUES(gen_random_uuid()::text,'demo','test') RETURNING id INTO channel;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(channel,'a','offline') RETURNING id INTO acct;
 INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(model,channel,acct,'standard') RETURNING id INTO route;
 INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id)
 VALUES(route,model,1,'offline','https://example.invalid','test','{}',buy) RETURNING id INTO version;
 INSERT INTO quota_buckets(code,kind,max_active) VALUES(gen_random_uuid()::text,'pool',20) RETURNING id INTO bucket;
 INSERT INTO route_limits(version_id,bucket_id) VALUES(version,bucket);
 INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats) VALUES(version,'closed',now(),now(),'{}');
 UPDATE routes SET state='active',current_version=version WHERE id=route;
 INSERT INTO funding_pools(code,approved_mu) VALUES(gen_random_uuid()::text,10000000) RETURNING id INTO money;
 INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,money);
 IF dispatch_cap('{"billing":"per_second","unit_mu":420000,"step_ms":1000}','{"duration":-1,"max_duration":15}')<>6300000
    OR dispatch_cap('{"billing":"per_video","unit_mu":2000000}',params)<>2000000
    OR dispatch_cap('{"billing":"per_image","unit_mu":150000}','{"count":3}')<>450000
 THEN RAISE EXCEPTION 'bad upper bound'; END IF;
 task:=submit_order(tenant,key_id,'one',model,'video',params);
 other_task:=submit_order(tenant,key_id,'two',model,'video',params);
 attempt:=reserve_dispatch(task,version,7500000,'digest1');
 BEGIN
  UPDATE attempts SET state='submitting' WHERE id=attempt;
  RAISE EXCEPTION 'raw transition allowed' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'missing live send permit' THEN RAISE; END IF; END;
 BEGIN
  PERFORM reserve_dispatch(other_task,version,7500000,'digest2');
  RAISE EXCEPTION 'budget overspent' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'funding budget exhausted or paused' THEN RAISE; END IF; END;
 gen:=claim_send(attempt,'W1');
 IF authorize_dispatch(attempt,'W1',gen+1) IS NOT NULL THEN RAISE EXCEPTION 'stale worker'; END IF;
 UPDATE routes SET state='paused' WHERE id=route;
 IF authorize_dispatch(attempt,'W1',gen) IS NOT NULL THEN RAISE EXCEPTION 'paused route issued permit'; END IF;
 IF (SELECT held_mu FROM funding_pools WHERE id=money)<>0 OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>0
 THEN RAISE EXCEPTION 'reservation leaked'; END IF;
 UPDATE routes SET state='active' WHERE id=route;
 RAISE NOTICE 'PASS: verified upper bounds, guarded submit, shared budget, stale worker, route suspension and atomic release';

 attempt:=reserve_dispatch(task,version,7500000,'digest3');
 gen:=claim_send(attempt,'W2');
 ticket:=authorize_dispatch(attempt,'W2',gen);
 IF ticket IS NULL THEN RAISE EXCEPTION 'missing ticket'; END IF;
 IF request_cancel(task)<>'canceled' THEN RAISE EXCEPTION 'cancellation lost'; END IF;
 request_id:=consume_dispatch(ticket,'digest3');
 IF request_id IS NOT NULL OR (SELECT state FROM attempts WHERE id=attempt)<>'voided'
 THEN RAISE EXCEPTION 'revoked permit reused'; END IF;
 attempt:=reserve_dispatch(other_task,version,7500000,'digest4');
 UPDATE dispatch_tickets SET reserve_until=clock_timestamp()-interval '1 second' WHERE attempt_id=attempt;
 IF recover_dispatch(attempt)<>'voided' THEN RAISE EXCEPTION 'reserved timeout leak'; END IF;
 attempt:=reserve_dispatch(other_task,version,7500000,'digest5');
 gen:=claim_send(attempt,'W3');
 ticket:=authorize_dispatch(attempt,'W3',gen);
 IF ticket IS NULL THEN RAISE EXCEPTION 'missing permit'; END IF;
 UPDATE dispatch_tickets SET permit_until=clock_timestamp()-interval '1 second' WHERE attempt_id=attempt;
 request_id:=consume_dispatch(ticket,'digest5');
 IF request_id IS NOT NULL OR (SELECT state FROM attempts WHERE id=attempt)<>'voided'
    THEN RAISE EXCEPTION 'expired permit'; END IF;
 RAISE NOTICE 'PASS: cancel after authorization, abandoned reservation and expired unused permit';

 attempt:=reserve_dispatch(other_task,version,7500000,'digest6');
 gen:=claim_send(attempt,'W4');
 ticket:=authorize_dispatch(attempt,'W4',gen);
 request_id:=consume_dispatch(ticket,'digest6');
 IF request_id IS NULL OR request_id IS DISTINCT FROM (SELECT submit_ref FROM attempts WHERE id=attempt)
  THEN RAISE EXCEPTION 'outbound request identity'; END IF;
 request_id:=consume_dispatch(ticket,'digest6');
 IF request_id IS NOT NULL THEN RAISE EXCEPTION 'outbound authorization replay'; END IF;
 UPDATE attempts SET next_poll_at=clock_timestamp()-interval '1 second' WHERE id=attempt;
 IF recover_dispatch(attempt)<>'unknown' THEN RAISE EXCEPTION 'missing recovery'; END IF;
 IF request_cancel(other_task)<>'pending' THEN RAISE EXCEPTION 'cannot cancel in flight'; END IF;
 IF (SELECT held_mu FROM funding_pools WHERE id=money)<>7500000 OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>1
 THEN RAISE EXCEPTION 'unknown exposure lost'; END IF;
 PERFORM converge_dispatch(attempt,'e1','accepted','verified-receipt','u1');
 PERFORM converge_dispatch(attempt,'e2','succeeded','verified-final','u1');
 PERFORM converge_dispatch(attempt,'e2','succeeded','verified-final','u1');
 PERFORM converge_dispatch(attempt,'e3','running','delayed','u1');
 IF (SELECT status FROM tasks WHERE id=other_task)<>'transferring' OR
    (SELECT held_mu FROM funding_pools WHERE id=money)<>7500000 OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>0
 THEN RAISE EXCEPTION 'late event or wrong terminal settlement'; END IF;
 amount:=confirm_procurement(attempt,7300000,1,'statement-1');
 IF amount<>7300000 THEN RAISE EXCEPTION 'first settlement'; END IF;
 amount:=confirm_procurement(attempt,7100000,2,'statement-1');
 IF amount<>-200000 THEN RAISE EXCEPTION 'wrong adjustment'; END IF;
 amount:=confirm_procurement(attempt,7300000,1,'statement-1');
 IF amount<>0 OR (SELECT spent_mu FROM funding_pools WHERE id=money)<>7100000
  OR (SELECT sum(delta_mu) FROM purchase_entries WHERE attempt_id=attempt)<>7100000
  THEN RAISE EXCEPTION 'revision replay'; END IF;
 RAISE NOTICE 'PASS: consume once, unknown and cancel preserve exposure, success beats late cancel, separate quota and cost finality';

 -- 绑定后撤销的远端登记不能参选，触发器已通过不代表临发时仍可用。
 UPDATE funding_pools SET approved_mu=50000000 WHERE id=money;
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
 VALUES(gen_random_uuid()::text,'fake','https://example.invalid','demo','test','{}') RETURNING id INTO node;
 INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
 VALUES(tenant,node,'fixed','1',repeat('a',64),10000000,'video','video/mp4',8000,1280,720,'private') RETURNING id INTO original;
 INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
 VALUES(tenant,node,'fixed','input','ready',original) RETURNING id INTO src;
 INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
 VALUES(tenant,original,'original',node,'fixed','1','{"duration_ms":8000}',now()) RETURNING id INTO variant;
 INSERT INTO provider_assets(tenant_id,account_id,variant_id,namespace_key,remote_ref,state,expires_at)
 VALUES(tenant,acct,variant,'default','registry','ready',now()+interval '1 hour') RETURNING id INTO asset;
 task:=submit_order(tenant,key_id,'three',model,'video',params||jsonb_build_object('references',
   jsonb_build_array(jsonb_build_object('file_id',src,'type','video','role','reference_video'))));
 manifest:=jsonb_build_array(jsonb_build_object('ordinal',1,'variant_id',variant,'asset_id',asset,
                                                'transport','asset_id','payload_label','video1'));
 attempt:=reserve_dispatch(task,version,7500000,'digest7',manifest);
 gen:=claim_send(attempt,'W5');
 UPDATE provider_assets SET state='revoked' WHERE id=asset;
 IF authorize_dispatch(attempt,'W5',gen) IS NOT NULL THEN RAISE EXCEPTION 'revoked asset sent'; END IF;
 IF (SELECT reason FROM dispatch_tickets WHERE attempt_id=attempt) IS DISTINCT FROM 'asset_revoked'
 THEN RAISE EXCEPTION 'missing revoked asset evidence'; END IF;
 PERFORM request_cancel(task);
 RAISE NOTICE 'PASS: remote asset revocation rechecked after reservation';

 task:=submit_order(tenant,key_id,'four',model,'video',params);
 attempt:=reserve_dispatch(task,version,7500000,'digest8');
 gen:=claim_send(attempt,'W6');
 ticket:=authorize_dispatch(attempt,'W6',gen);
 PERFORM consume_dispatch(ticket,'digest8');
 PERFORM confirm_procurement(attempt,0,1,'refusal-free');
 PERFORM converge_dispatch(attempt,'e4','rejected','verified_no_acceptance',NULL,true);
 again:=reserve_dispatch(task,version,7500000,'digest9');
 gen:=claim_send(again,'W7');
 ticket:=authorize_dispatch(again,'W7',gen);
 PERFORM consume_dispatch(ticket,'digest9');
 PERFORM converge_dispatch(again,'e5','failed','terminal-failure','u2',true);
 IF (SELECT status FROM tasks WHERE id=task)<>'failed' OR (SELECT state FROM funding_holds WHERE attempt_id=again)<>'open'
   THEN RAISE EXCEPTION 'retries bypassed or unconfirmed spend released'; END IF;
 PERFORM confirm_procurement(again,7600000,1,'overrun');
 IF NOT (SELECT paused FROM funding_pools WHERE id=money) OR (SELECT spent_mu FROM funding_pools WHERE id=money)<>14700000
   OR EXISTS(SELECT 1 FROM funding_drift WHERE id=money) OR EXISTS(SELECT 1 FROM quota_drift WHERE id=bucket)
   OR EXISTS(SELECT 1 FROM wallet_drift WHERE tenant_id=tenant) OR EXISTS(SELECT 1 FROM admission_drift WHERE id=tenant)
 THEN RAISE EXCEPTION 'unexpected account drift'; END IF;
 RAISE NOTICE 'PASS: confirmed free refusal allows one retry, unresolved bill held, overrun fully charged and pool paused';
END $test$;
ROLLBACK;
