-- Run after 26 in a disposable database only. Synthetic processing records
-- exercise the scheduling projection, never a real submission or settlement.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

CREATE FUNCTION pg_temp.fair26_enqueue(g text,who uuid,k uuid,m uuid,age_s int DEFAULT 0,due_s int DEFAULT 0)
 RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE v uuid;
BEGIN
 v:=submit_order(who,k,gen_random_uuid()::text,m,'video','{"duration":5}');
 UPDATE tasks SET created_at=clock_timestamp()-age_s*interval '1 second' WHERE id=v;
 IF NOT enqueue_fair(g,v,1,clock_timestamp()+due_s*interval '1 second') THEN
   RAISE EXCEPTION 'queue insertion failed';
 END IF;
 RETURN v;
END $$;

DO $test$
DECLARE
 g text:=gen_random_uuid()::text; other text:=gen_random_uuid()::text;
 a uuid; b uuid; ka uuid; kb uuid; m uuid; price uuid;
 hot uuid[]:='{}'; waiting uuid; deferred uuid; expired uuid; extra uuid;
 active uuid; foreign_active uuid; next_a uuid; chosen uuid; before_rev bigint;
BEGIN
 INSERT INTO models(code,media,capabilities) VALUES(g,'video','{}') RETURNING id INTO m;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
 VALUES(m,'sale','mock',1,'{"billing":"per_video","unit_mu":10000}',now(),'fair26') RETURNING id INTO price;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,price);
 INSERT INTO tenants(name,max_outstanding) VALUES(g,200) RETURNING id INTO a;
 INSERT INTO tenants(name,max_outstanding) VALUES(other,200) RETURNING id INTO b;
 INSERT INTO wallets(tenant_id) VALUES(a),(b);
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(a,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO ka;
 INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
 VALUES(b,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO kb;
 PERFORM credit_wallet(a,g,10000000);
 PERFORM credit_wallet(b,other,10000000);
 INSERT INTO dispatch_groups(group_key,credit_cap) VALUES(g,12),(other,12);
 INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES(g,a,8),(g,b,1),(other,a,8),(other,b,1);

 FOR i IN 1..4 LOOP
   hot:=array_append(hot,pg_temp.fair26_enqueue(g,a,ka,m));
 END LOOP;
 deferred:=pg_temp.fair26_enqueue(g,b,kb,m,120,300);
 expired:=pg_temp.fair26_enqueue(g,b,kb,m,90);
 UPDATE tasks SET queue_deadline=clock_timestamp()-interval '1 second' WHERE id=expired;
 waiting:=pg_temp.fair26_enqueue(g,b,kb,m,60);
 extra:=pg_temp.fair26_enqueue(g,b,kb,m,50);
 FOR i IN 1..3 LOOP
   IF pick_fair(g) IS DISTINCT FROM hot[i] THEN RAISE EXCEPTION 'premature boost'; END IF;
 END LOOP;
 DELETE FROM dispatch_queue WHERE task_id=waiting;
 PERFORM enqueue_fair(g,waiting,1,clock_timestamp());
 SELECT rev INTO STRICT before_rev FROM tasks WHERE id=waiting;
 IF pick_fair(g) IS DISTINCT FROM waiting THEN RAISE EXCEPTION 'lost age on requeue or selected future/expired'; END IF;
 IF (SELECT rev FROM tasks WHERE id=waiting)<>before_rev
    OR (SELECT deficit FROM fair_clients WHERE group_key=g AND tenant_id=a)<>5
    OR NOT EXISTS(SELECT FROM dispatch_owners WHERE task_id=waiting AND group_key=g)
 THEN RAISE EXCEPTION 'unexpected revision, credit or owner'; END IF;
 IF pick_fair(g) IS DISTINCT FROM hot[4] THEN RAISE EXCEPTION 'boost starved DRR'; END IF;
 PERFORM request_cancel(waiting);
 IF EXISTS(SELECT FROM dispatch_owners WHERE task_id=waiting) THEN RAISE EXCEPTION 'terminal owner leak'; END IF;
 FOREACH chosen IN ARRAY hot LOOP PERFORM request_cancel(chosen); END LOOP;
 PERFORM request_cancel(deferred);
 PERFORM request_cancel(expired);
 PERFORM request_cancel(extra);

 -- A has a live task in another group. It must have no bearing on g.
 foreign_active:=pg_temp.fair26_enqueue(other,a,ka,m);
 IF pick_fair(other) IS DISTINCT FROM foreign_active THEN RAISE EXCEPTION 'fixture failure'; END IF;
 UPDATE tasks SET status='processing' WHERE id=foreign_active;
 UPDATE dispatch_groups SET ordinary_phase=3,cursor_no=0,continuing=false WHERE group_key=g;
 active:=pg_temp.fair26_enqueue(g,a,ka,m);
 waiting:=pg_temp.fair26_enqueue(g,b,kb,m);
 IF pick_fair(g) IS DISTINCT FROM active THEN RAISE EXCEPTION 'active share leaked across groups'; END IF;
 UPDATE tasks SET status='confirming' WHERE id=active;

 -- A now owns all of g's in-flight work and more than the entire age
 -- sample. The extra tenant ranges must still surface B, then lend to A.
 next_a:=pg_temp.fair26_enqueue(g,a,ka,m,90);
 FOR i IN 1..100 LOOP PERFORM pg_temp.fair26_enqueue(g,a,ka,m,80); END LOOP;
 UPDATE dispatch_groups SET ordinary_phase=3,cursor_no=0,continuing=false WHERE group_key=g;
 IF pick_fair(g) IS DISTINCT FROM waiting THEN RAISE EXCEPTION 'large tenant hid competitor'; END IF;
 UPDATE dispatch_groups SET ordinary_phase=3 WHERE group_key=g;
 IF pick_fair(g) IS DISTINCT FROM next_a THEN RAISE EXCEPTION 'idle slot not lent to only ready tenant'; END IF;
 IF EXISTS (SELECT FROM wallet_drift WHERE tenant_id IN (a,b)) OR
    EXISTS (SELECT FROM admission_drift WHERE id IN (a,b)) THEN RAISE EXCEPTION 'balance drift'; END IF;
 RAISE NOTICE 'PASS age survives retry, bounded boost, owner cleanup, group isolation, dominance guard and idle borrowing';
END $test$;
ROLLBACK;
