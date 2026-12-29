-- Isolated fixture. Roll back all writes, including the sample channel.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $test$
DECLARE
 t uuid; k uuid; m uuid; sale uuid; first_id uuid;
 args jsonb:='{"duration":5,"prompt":"one","resolution":"720p","references":[]}';
BEGIN
 INSERT INTO tenants(name,max_outstanding) VALUES('admission',1) RETURNING id INTO t;
 INSERT INTO wallets(tenant_id) VALUES(t);
 PERFORM credit_wallet(t,gen_random_uuid()::text,2500000);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
  VALUES(t,'test',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO k;
 INSERT INTO models(code,media,capabilities) VALUES(gen_random_uuid()::text,'video',
  '{"aspect_ratios":["16:9","1:1"],"default_aspect_ratio":"16:9","min_duration":4,"max_duration":30}') RETURNING id INTO m;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
  VALUES(m,'sale','contract',1,'{"billing":"per_second","basis":"requested","unit_mu":500000}',now(),'fixture') RETURNING id INTO sale;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,sale);
 INSERT INTO channels(code,supplier,adapter) VALUES('STC-01','mock','starcreate');
 INSERT INTO dispatch_groups(group_key,credit_cap) VALUES('main',100);
 IF replay_local(t,k,'abc',m,'video',args,2500000) IS NOT NULL THEN RAISE EXCEPTION 'unexpected replay'; END IF;
 -- Missing fair client forces an enqueue failure. Ensure all prior mutations roll back too.
 BEGIN
   PERFORM admit_local(t,k,'abc',m,'video',args,2500000);
   RAISE EXCEPTION 'unexpected enqueue success';
 EXCEPTION WHEN foreign_key_violation THEN NULL;
 END;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=t) OR (SELECT held_mu FROM wallets WHERE tenant_id=t)<>0
   OR (SELECT outstanding FROM tenants WHERE id=t)<>0 THEN RAISE EXCEPTION 'partial acceptance'; END IF;

 INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES('main',t,10);
 first_id:=admit_local(t,k,'abc',m,'video',args,2500000);
 IF first_id IS NULL OR (SELECT held_mu FROM wallets WHERE tenant_id=t)<>2500000
    OR (SELECT count(*) FROM dispatch_queue WHERE task_id=first_id)<>1
   THEN RAISE EXCEPTION 'admission did not freeze and enqueue once'; END IF;
 BEGIN
   PERFORM admit_local(t,k,'second',m,'video',args,2500000);
   RAISE EXCEPTION 'bypassed backlog';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'tenant backlog full' THEN RAISE; END IF; END;
 UPDATE tenants SET max_outstanding=2 WHERE id=t;
 BEGIN
   PERFORM admit_local(t,k,'second',m,'video',args,2500000);
   RAISE EXCEPTION 'overdraft';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM NOT LIKE 'insufficient%' THEN RAISE; END IF; END;
 UPDATE channels SET enabled=false WHERE code='STC-01';
 IF admit_local(t,k,'new',m,'video',args,2500000) IS NOT NULL THEN RAISE EXCEPTION 'pause bypass'; END IF;
 IF replay_local(t,k,'abc',m,'video',args,2500000) IS DISTINCT FROM first_id
    OR replay_local(t,k,'abc',m,'video',args||'{"aspect_ratio":"16:9"}',2500000) IS DISTINCT FROM first_id
    OR admit_local(t,k,'abc',m,'video',args,2500000) IS DISTINCT FROM first_id
    OR (SELECT count(*) FROM wallet_entries WHERE task_id=first_id AND kind='hold')<>1
    OR (SELECT count(*) FROM outbox WHERE aggregate_id=first_id AND event_type='task.accepted')<>1
   THEN RAISE EXCEPTION 'invalid replay'; END IF;
 BEGIN
   PERFORM replay_local(t,k,'abc',m,'video',args,NULL);
   RAISE EXCEPTION 'changed maximum charged';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'idempotency conflict' THEN RAISE; END IF; END;
 BEGIN
   PERFORM replay_local(t,k,'abc',m,'video',args||'{"prompt":"new"}',2500000);
   RAISE EXCEPTION 'changed prompt';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'idempotency conflict' THEN RAISE; END IF; END;
 IF request_cancel(first_id)<>'canceled' THEN RAISE EXCEPTION 'cancel failed'; END IF;
 IF replay_local(t,k,'abc',m,'video',args,2500000) IS DISTINCT FROM first_id
    OR (SELECT available_mu FROM wallets WHERE tenant_id=t)<>2500000 THEN RAISE EXCEPTION 'cancel replay'; END IF;
 UPDATE api_keys SET revoked_at=now() WHERE id=k;
 BEGIN
   PERFORM replay_local(t,k,'abc',m,'video',args,2500000);
   RAISE EXCEPTION 'revoked key bypass';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'invalid tenant key' THEN RAISE; END IF; END;
 RAISE NOTICE 'PASS atomic admission, frozen digest, disabled channel, credit and queue guards, canceled replay';
END $test$;
ROLLBACK;
