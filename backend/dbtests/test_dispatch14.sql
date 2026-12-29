-- 仅在隔离测试库运行。检查批量撤单、历史脏队列以及跳过失效记录时的公平性。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $$
DECLARE
 g text:=gen_random_uuid()::text; m uuid; s uuid; t uuid; k uuid; x uuid;
 first_order uuid; next_order uuid; last_order uuid;
BEGIN
 INSERT INTO tenants(name) VALUES(g) RETURNING id INTO t;
 INSERT INTO wallets(tenant_id) VALUES(t);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(t,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO k;
 PERFORM credit_wallet(t,g,1000000);
 INSERT INTO models(code,media,capabilities) VALUES(g,'video','{}') RETURNING id INTO m;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
  VALUES(m,'sale','mock',1,'{"billing":"per_video","unit_mu":10000}',now(),'test') RETURNING id INTO s;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,s);
 INSERT INTO dispatch_groups(group_key,credit_cap) VALUES(g,8);
 INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES(g,t,2);
 FOR i IN 1..96 LOOP
  x:=submit_order(t,k,'cancellation-'||i,m,'video','{"duration":5}');
  PERFORM enqueue_fair(g,x,1,now());
 END LOOP;
 FOR x IN SELECT id FROM tasks WHERE tenant_id=t LOOP
  PERFORM request_cancel(x);
 END LOOP;
 IF EXISTS(SELECT FROM dispatch_queue WHERE group_key=g)
     OR EXISTS(SELECT FROM wallets WHERE tenant_id=t AND (held_mu<>0 OR available_mu<>1000000))
     OR (SELECT count(*) FROM wallet_entries WHERE tenant_id=t AND kind='release')<>96
     OR EXISTS(SELECT FROM tasks WHERE tenant_id=t AND status<>'canceled')
 THEN RAISE EXCEPTION 'canceled orders or funds still outstanding'; END IF;

 -- 模拟升级前的历史终态记录。即使重新出现，也不得让有效任务多等一个轮询周期。
 INSERT INTO dispatch_queue(group_key,tenant_id,task_id,due_at,work_units)
  SELECT g,t,id,now()-interval '1 minute',1 FROM tasks WHERE tenant_id=t;
 first_order:=submit_order(t,k,'live-1',m,'video','{"duration":5}');
 next_order:=submit_order(t,k,'live-2',m,'video','{"duration":5}');
 last_order:=submit_order(t,k,'later',m,'video','{"duration":5}');
 PERFORM enqueue_fair(g,first_order,1,now()-interval '2 seconds');
 PERFORM enqueue_fair(g,next_order,1,now()-interval '1 second');
 PERFORM enqueue_fair(g,last_order,1,now()+interval '1 minute');
 IF pick_fair(g) IS DISTINCT FROM first_order THEN RAISE EXCEPTION 'blocked by stale queue'; END IF;
 IF pick_fair(g) IS DISTINCT FROM next_order THEN RAISE EXCEPTION 'out of order'; END IF;
 IF pick_fair(g) IS NOT NULL THEN RAISE EXCEPTION 'invalid or early dispatch'; END IF;
 PERFORM request_cancel(first_order);
 PERFORM request_cancel(next_order);
 PERFORM request_cancel(last_order);
 IF EXISTS(SELECT FROM dispatch_queue WHERE task_id=last_order) OR EXISTS(SELECT FROM wallet_drift)
    OR EXISTS(SELECT FROM admission_drift)
 THEN RAISE EXCEPTION 'deferred order or stale accounting'; END IF;
 RAISE NOTICE 'PASS 96 cancellations released and dequeued, stale rows skipped, future job not dispatched early';
END $$;
ROLLBACK;
