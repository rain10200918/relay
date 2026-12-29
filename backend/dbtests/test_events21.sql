-- 只在 db_check 的临时空库中运行，模拟收到经过认证的最终就绪事件。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
\set local_catalog `cat ../db/catalog.json`
SELECT init_local(:'local_catalog'::jsonb,sha256(uuid_send(gen_random_uuid())),'file://local','files');
DO $test$
DECLARE
 sc uuid; cred uuid; other_key uuid; tenant uuid; api uuid; model uuid; version uuid;
 tid uuid; aid uuid; ticket uuid; gen bigint; ext text; ts timestamptz; before_due timestamptz;
 leased record; held bigint;
BEGIN
 SELECT scope_id,id INTO STRICT sc,cred FROM provider_credentials;
 other_key:=add_starcreate_key(sc,'event-other','mock://isolated/STC-01/other',1);
 SELECT tenant_id,id INTO STRICT tenant,api FROM api_keys;
 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
 SELECT version_id INTO STRICT version FROM provider_bindings
 WHERE credential_id=cred AND upstream_model='SEEDANCE_26_SECONDS';
 FOR i IN 1..4 LOOP
   ext:='event_'||i;
   tid:=submit_order(tenant,api,ext,model,'video','{"prompt":"event","resolution":"720p","duration":5}');
   aid:=reserve_dispatch(tid,version,175000,repeat('a',64));
   gen:=claim_send(aid,'sender');
   PERFORM seal_provider_request(aid,'sender',gen,repeat('a',64),repeat('b',64),'vault://test/payload');
   ticket:=authorize_dispatch(aid,'sender',gen);
   PERFORM consume_dispatch(ticket,repeat('b',64));
   PERFORM converge_dispatch(aid,'ack','accepted','test:response',ext);
   SELECT held_mu INTO STRICT held FROM funding_pools;
   IF i=1 THEN
     IF notify_ready(gen_random_uuid(),cred,ext) OR notify_ready(sc,other_key,ext)
        OR notify_ready(sc,cred,'not_found') THEN RAISE EXCEPTION 'foreign identity accepted'; END IF;
     INSERT INTO poll_cooldowns(scope_id,blocked_until) VALUES(sc,clock_timestamp()+interval '2 minutes');
     IF notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'ignored Retry-After'; END IF;
     DELETE FROM poll_cooldowns WHERE scope_id=sc;
     UPDATE jobs SET lease_until=clock_timestamp()+interval '1 minute',owner='poller'
       WHERE attempt_id=aid AND kind='verify';
     IF notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'interfered with active lease'; END IF;
     UPDATE jobs SET lease_until=NULL,owner=NULL,last_error='transient' WHERE attempt_id=aid AND kind='verify';
     IF notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'overrode error backoff'; END IF;
     UPDATE jobs SET last_error=NULL WHERE attempt_id=aid AND kind='verify';
     IF NOT notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'ready task not woken'; END IF;
     IF NOT EXISTS(SELECT FROM jobs j JOIN attempts a ON a.id=j.attempt_id
       WHERE a.id=aid AND j.kind='verify' AND a.next_poll_at=j.due_at AND j.due_at<=clock_timestamp()
         AND j.ready_notified_at IS NOT NULL AND a.state='accepted' AND j.tries=0)
     THEN RAISE EXCEPTION 'event changed attempt or failed to wake both clocks'; END IF;
     SELECT * INTO STRICT leased FROM claim_poll(sc,'poller',cred);
     PERFORM finish_poll(aid,'poller',leased.fence,'running',0,'test:poll',ext);
     SELECT next_poll_at INTO before_due FROM attempts WHERE id=aid;
     IF notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'replay after running receipt'; END IF;
     IF (SELECT next_poll_at FROM attempts WHERE id=aid)<>before_due THEN RAISE EXCEPTION 'replay moved timer'; END IF;
   ELSIF i=2 THEN
     ts:=clock_timestamp()-interval '1 second';
     INSERT INTO app_channel_events(attempt_id,stage,code,at) VALUES(aid,'poll','running/',ts);
     IF NOT notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'lost event within task window'; END IF;
     IF NOT EXISTS(SELECT FROM jobs j JOIN attempts a ON a.id=j.attempt_id
       WHERE a.id=aid AND j.kind='verify' AND a.next_poll_at=j.due_at AND j.due_at=ts+interval '5 seconds')
     THEN RAISE EXCEPTION 'ignored per-task 5s limit'; END IF;
   ELSIF i=3 THEN
     ts:=clock_timestamp()-interval '20 seconds';
     UPDATE attempts SET next_poll_at=ts WHERE id=aid;
     UPDATE jobs SET due_at=ts WHERE attempt_id=aid AND kind='verify';
     IF NOT notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'due event rejected'; END IF;
     IF NOT EXISTS(SELECT FROM jobs j JOIN attempts a ON a.id=j.attempt_id
       WHERE a.id=aid AND j.kind='verify' AND a.next_poll_at=ts AND j.due_at=ts)
     THEN RAISE EXCEPTION 'overdue task moved to back of queue'; END IF;
   ELSE
     PERFORM converge_dispatch(aid,'end','succeeded','test:poll',ext);
     IF notify_ready(sc,cred,ext) THEN RAISE EXCEPTION 'late terminal event accepted'; END IF;
   END IF;
   IF (SELECT held_mu FROM funding_pools)<>held OR EXISTS(SELECT FROM holds WHERE captured_mu<>0)
      OR EXISTS(SELECT FROM wallet_drift) OR EXISTS(SELECT FROM funding_drift)
   THEN RAISE EXCEPTION 'hint mutated balances'; END IF;
 END LOOP;
 RAISE NOTICE 'PASS ready event identity, cooldown, lease, deduplication, scheduling and funding isolation';
END $test$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
