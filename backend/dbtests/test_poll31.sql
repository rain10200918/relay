-- 本文件仅在专用空库运行，模拟 HTTP、报价和对象验真，不发送网络请求。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $test$
DECLARE
 task uuid; attempt uuid; again uuid; other_task uuid; re record; result text; bucket uuid;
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
 IF poll_capacity(1)<>12 OR poll_capacity(2)<>24 OR poll_capacity(50,10,0)<>20
   OR poll_capacity(0)<>0 THEN RAISE EXCEPTION 'bad poll envelope'; END IF;

 -- 同一已发布版本中两个实际封存的模拟任务。
 bucket:=sb;
 task:=submit_order(cust,ky,'first',model,'video',params);
 attempt:=reserve_dispatch(task,v,550000,repeat('a',64));
 gen:=claim_send(attempt,'E1');
 PERFORM seal_provider_request(attempt,'E1',gen,repeat('a',64),repeat('b',64),'vault://lab/p1');
 ticket:=authorize_dispatch(attempt,'E1',gen);
 rid:=consume_dispatch(ticket,repeat('b',64));
 PERFORM converge_dispatch(attempt,'ack','unknown','evidence:202','vid_01');
 other_task:=submit_order(cust,ky,'second',model,'video',params);
 again:=reserve_dispatch(other_task,v,550000,repeat('c',64));
 gen:=claim_send(again,'E2');
 PERFORM seal_provider_request(again,'E2',gen,repeat('c',64),repeat('d',64),'vault://lab/p2');
 ticket:=authorize_dispatch(again,'E2',gen);
 rid:=consume_dispatch(ticket,repeat('d',64));
 -- 无上游号的 unknown 保留为核查单，不发送 GET /{null}。
 PERFORM converge_dispatch(again,'ack','unknown','evidence:timeout');
 UPDATE attempts SET next_poll_at=now()-interval '2 seconds' WHERE id IN (attempt,again);
 UPDATE jobs SET due_at=now()-interval '2 seconds' WHERE attempt_id IN (attempt,again) AND kind='verify';
 SELECT * INTO STRICT cl FROM claim_poll(sc,'W1');
 IF cl.attempt_id<>attempt OR cl.upstream_id<>'vid_01' OR cl.credential_id<>cred
  OR EXISTS(SELECT FROM claim_poll(sc,'W2')) THEN RAISE EXCEPTION 'duplicate or wrong claim'; END IF;
 IF (SELECT without_id FROM poll_pressure WHERE credential_id=cred)<>1 THEN RAISE EXCEPTION 'unknown without id'; END IF;
 UPDATE jobs SET lease_until=now()-interval '5 seconds' WHERE attempt_id=attempt AND kind='verify';
 SELECT * INTO STRICT re FROM claim_poll(sc,'W2');
 IF re.fence<=cl.fence OR finish_poll(attempt,'W1',cl.fence,'succeeded',NULL,'old evidence','vid_01')<>'stale'
 THEN RAISE EXCEPTION 'lost fencing'; END IF;
 result:=finish_poll(attempt,'W2',re.fence,'limited',45000);
 IF result<>'deferred'
    OR NOT EXISTS(SELECT FROM poll_cooldowns WHERE scope_id=sc AND blocked_until>=now()+interval '45 seconds')
 THEN RAISE EXCEPTION 'missing 429 pause'; END IF;
 IF EXISTS(SELECT FROM attempts a JOIN jobs j ON j.attempt_id=a.id AND j.kind='verify'
   WHERE a.id=attempt AND (a.next_poll_at<>j.due_at OR j.lease_until IS NOT NULL OR a.state<>'unknown'))
   OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>2 THEN RAISE EXCEPTION '429 mutated state'; END IF;
 PERFORM converge_dispatch(again,'lookup','accepted','evidence:found','vid_02');
 UPDATE attempts SET next_poll_at=now()-interval '2 seconds' WHERE id IN (attempt,again);
 UPDATE jobs SET due_at=now()-interval '2 seconds' WHERE attempt_id IN (attempt,again) AND kind='verify';
 IF EXISTS(SELECT FROM claim_poll(sc,'W3')) THEN RAISE EXCEPTION 'cooldown bypass'; END IF;
 UPDATE poll_cooldowns SET blocked_until=now()-interval '1 second' WHERE scope_id=sc;
 SELECT * INTO STRICT cl FROM claim_poll(sc,'W4');
 IF cl.attempt_id<>attempt THEN RAISE EXCEPTION 'unknown should have bounded priority'; END IF;
 result:=finish_poll(attempt,'W4',cl.fence,'running',NULL,'read:1','vid_01');
 IF result<>'running'
   OR NOT EXISTS(SELECT FROM attempts WHERE id=attempt
     AND next_poll_at BETWEEN clock_timestamp()+interval '11 seconds' AND clock_timestamp()+interval '13 seconds')
 THEN RAISE EXCEPTION 'dynamic cycle'; END IF;
 SELECT * INTO STRICT cl FROM claim_poll(sc,'W5');
 IF cl.attempt_id<>again THEN RAISE EXCEPTION 'ordinary due blocked'; END IF;
 result:=finish_poll(again,'W5',cl.fence,'missing',NULL,'http404');
 IF result<>'deferred'
   OR NOT EXISTS(SELECT FROM exception_cases WHERE attempt_id=again AND reason='poll_missing')
 THEN RAISE EXCEPTION '404 closed order'; END IF;
 UPDATE attempts SET next_poll_at=now()-interval '1 second' WHERE id=attempt;
 UPDATE jobs SET due_at=now()-interval '1 second' WHERE attempt_id=attempt AND kind='verify';
 SELECT * INTO STRICT cl FROM claim_poll(sc,'W6');
 BEGIN
   PERFORM finish_poll(attempt,'W6',cl.fence,'succeeded',NULL,'read:2','vid_other');
   RAISE EXCEPTION 'identity validation bypass' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'wrong poll identity' THEN RAISE; END IF; END;
 result:=finish_poll(attempt,'W6',cl.fence,'succeeded',NULL,'read:2','vid_01');
 IF result<>'succeeded'
   OR (SELECT status FROM tasks WHERE id=task)<>'transferring'
   OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>1
   OR NOT EXISTS(SELECT FROM jobs WHERE attempt_id=attempt AND kind='transfer' AND done_at IS NULL)
   OR NOT EXISTS(SELECT FROM holds WHERE task_id=task AND state='open')
 THEN RAISE EXCEPTION 'terminal should transfer only'; END IF;
 IF finish_poll(attempt,'W6',cl.fence,'failed',NULL,'late','vid_01')<>'stale'
 OR EXISTS(SELECT FROM quota_drift) OR EXISTS(SELECT FROM funding_drift) THEN RAISE EXCEPTION 'late update'; END IF;
 RAISE NOTICE 'PASS V3.1 poll scope, fence, 429, 404, unknown priority, dynamic period, identity, no early charge';
 -- 第一笔完成交付。迟到查询回执无权重开，后续财务冲正也不得冲掉已交付的客户账。
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
   VALUES('poll-out','mock','https://store.invalid','media','ref','{}') RETURNING id INTO node;
 INSERT INTO media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
   VALUES(cust,task,node,'out','output',1,'ready',9000,repeat('d',64),'video/mp4',10000);
 PERFORM settle_delivery(cust,task);
 PERFORM confirm_native(attempt,acct,55,0,1,'poll-first-debit');
 result:=finish_poll(attempt,'W6',cl.fence,'refunded',NULL,'late:refund','vid_01');
 PERFORM confirm_native(attempt,acct,55,55,2,'poll-first-adjustment');
 IF result<>'stale' OR (SELECT status FROM tasks WHERE id=task)<>'succeeded'
    OR NOT EXISTS(SELECT FROM holds WHERE task_id=task AND state='captured' AND captured_mu=1000000)
 THEN RAISE EXCEPTION 'refund rewrote delivery'; END IF;

 -- 第二笔仅有暂估，漏证据、错单号均不得停查。收到可信终态后才释放执行名额。
 PERFORM estimate_native(again,acct,55,1,'poll-second-estimate');
 -- 在隔离分支演练全额冲正先到的情况，执行状态和查证责任与资金独立。
 BEGIN
   PERFORM confirm_native(again,acct,55,55,1,'poll-finance-only');
   IF NOT EXISTS(SELECT FROM attempts WHERE id=again AND state='accepted')
      OR NOT EXISTS(SELECT FROM jobs WHERE attempt_id=again AND kind='verify' AND done_at IS NULL)
      OR NOT EXISTS(SELECT FROM holds WHERE task_id=other_task AND state='open')
      OR (SELECT occupied FROM quota_buckets WHERE id=bucket)<>1
   THEN RAISE EXCEPTION 'financial refund incorrectly released execution'; END IF;
   RAISE EXCEPTION 'end isolated scenario' USING ERRCODE='P9091';
 EXCEPTION WHEN SQLSTATE 'P9091' THEN NULL; END;
 UPDATE attempts SET next_poll_at=now()-interval '1 second' WHERE id=again;
 UPDATE jobs SET due_at=now()-interval '1 second' WHERE attempt_id=again AND kind='verify';
 SELECT * INTO STRICT cl FROM claim_poll(sc,'W7');
 BEGIN
   PERFORM finish_poll(again,'W7',cl.fence,'refunded',NULL,NULL,'vid_02');
   RAISE EXCEPTION 'missing proof accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'missing refund terminal evidence' THEN RAISE; END IF; END;
 BEGIN
   PERFORM finish_poll(again,'W7',cl.fence,'refunded',NULL,'proof:refund','vid_other');
   RAISE EXCEPTION 'wrong id accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'wrong poll identity' THEN RAISE; END IF; END;
 result:=finish_poll(again,'W7',cl.fence,'refunded',NULL,'proof:refund','vid_02');
 IF result<>'refunded' OR EXISTS(SELECT FROM claim_poll(sc,'W8'))
    OR EXISTS(SELECT FROM jobs WHERE attempt_id=again AND kind='verify' AND done_at IS NULL)
    OR NOT EXISTS(SELECT FROM jobs WHERE attempt_id=again AND kind='reconcile' AND done_at IS NULL)
    OR NOT EXISTS(SELECT FROM exception_cases WHERE attempt_id=again AND reason='poll_refunded' AND evidence_ref='proof:refund')
    OR NOT EXISTS(SELECT FROM attempts WHERE id=again AND state='failed' AND next_poll_at IS NULL)
    OR NOT EXISTS(SELECT FROM holds WHERE task_id=other_task AND state='released')
    OR NOT EXISTS(SELECT FROM funding_holds WHERE attempt_id=again AND state='open')
    OR (SELECT held_mu FROM funding_pools WHERE id=pool)<>550000
    OR EXISTS(SELECT FROM native_facts WHERE attempt_id=again AND kind='bill')
    OR EXISTS(SELECT FROM quota_buckets WHERE id IN (kb,sb) AND occupied<>0)
 THEN RAISE EXCEPTION 'refund prematurely settled or polling not stopped'; END IF;
 IF finish_poll(again,'W7',cl.fence,'refunded',NULL,'proof:refund','vid_02')<>'stale'
 THEN RAISE EXCEPTION 'duplicate refund'; END IF;
 -- 测试账单有部分退款，实际仍收 5 豆，验证状态不等于免费。
 PERFORM confirm_native(again,acct,55,50,1,'poll-second-bill');
 IF NOT EXISTS(SELECT FROM funding_pools WHERE id=pool AND spent_mu=50000 AND held_mu=0)
    OR EXISTS(SELECT FROM jobs WHERE attempt_id=again AND kind='reconcile' AND done_at IS NULL)
    OR EXISTS(SELECT FROM quota_drift) OR EXISTS(SELECT FROM funding_drift)
    OR EXISTS(SELECT FROM wallet_drift) THEN RAISE EXCEPTION 'refund bill mismatch'; END IF;
 RAISE NOTICE 'PASS V3.1 REFUNDED stops verify, keeps purchase exposure pending actual bill, preserves delivered orders';
END $test$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
