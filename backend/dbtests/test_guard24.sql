-- A recovery queue entry needs consumed dispatch evidence and a current zero
-- invoice. A waiting ordinary task gets the third ticket even under a storm.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
\set star_catalog `cat ../db/catalog.json`
\set pokoo_catalog `cat ../internal/pokoodata/catalog.json`
SELECT init_local(:'star_catalog'::jsonb,sha256(uuid_send(gen_random_uuid())),'file://local','files');
SELECT init_pokoo_local(:'pokoo_catalog'::jsonb,96);

DO $guard$
DECLARE
  tenant uuid; api uuid; model uuid; v uuid; acct uuid; normal uuid; tid uuid; aid uuid;
  generation bigint; permit uuid; recovered uuid[]:='{}'; issued uuid[]:='{}'; k int;
  params jsonb:='{"prompt":"normal","resolution":"720p","duration":15}';
BEGIN
 SELECT tenant_id,id INTO STRICT tenant,api FROM api_keys;
 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
 SELECT id,account_id INTO STRICT v,acct FROM route_versions WHERE upstream_model='SEEDANCE_26_V3';
 IF reserve_for(false,model,'pokoo',3)<>3 THEN RAISE EXCEPTION 'peer missing'; END IF;
 UPDATE provider_scopes SET failover_slots=0 WHERE provider_code='pokoo';
 IF NOT FOUND OR NOT EXISTS (SELECT FROM audit_log WHERE action='scope.failover_slots'
   AND changes='{"before":3,"after":0}'::jsonb)
 THEN RAISE EXCEPTION 'configuration not audited'; END IF;
 BEGIN
   UPDATE provider_scopes SET failover_slots=33;
   RAISE EXCEPTION 'bad limit accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
 BEGIN
   UPDATE provider_scopes SET external_ref='changed',failover_slots=5 WHERE provider_code='pokoo';
   RAISE EXCEPTION 'identity updated';
 EXCEPTION WHEN raise_exception THEN
   IF SQLERRM NOT LIKE 'append only:%' THEN RAISE; END IF;
 END;
 UPDATE provider_scopes SET failover_slots=3 WHERE provider_code='pokoo';
 normal:=admit_local(tenant,api,'first',model,'video',params,7500000);
 IF priority_retry(normal) OR (SELECT failover FROM dispatch_queue WHERE task_id=normal)
 THEN RAISE EXCEPTION 'ordinary got priority'; END IF;
 FOR k IN 1..3 LOOP
   tid:=admit_local(tenant,api,'guard-'||k,model,'video',params,7500000);
   DELETE FROM dispatch_queue WHERE task_id=tid;
   aid:=reserve_dispatch(tid,v,550000,repeat('a',64));
   generation:=claim_send(aid,'worker');
   PERFORM seal_provider_request(aid,'worker',generation,repeat('a',64),repeat('b',64),'vault://lab/only');
   permit:=authorize_dispatch(aid,'worker',generation);
   PERFORM consume_dispatch(permit,repeat('b',64));
   IF priority_retry(tid) THEN RAISE EXCEPTION 'uncertain submit received priority'; END IF;
   PERFORM confirm_native(aid,acct,0,0,1,'no-charge-'||k);
   IF priority_retry(tid) THEN RAISE EXCEPTION 'invoice alone granted priority'; END IF;
   PERFORM converge_dispatch(aid,'submit','rejected','mock:declined',NULL,true);
   IF NOT priority_retry(tid) THEN RAISE EXCEPTION 'legitimate transfer blocked'; END IF;
   PERFORM enqueue_fair('main',tid,1,clock_timestamp());
   PERFORM enqueue_fair('main',tid,1,clock_timestamp());
   IF NOT (SELECT failover FROM dispatch_queue WHERE task_id=tid)
   THEN RAISE EXCEPTION 'retry priority lost'; END IF;
   recovered:=array_append(recovered,tid);
 END LOOP;
 UPDATE channels SET enabled=false WHERE code='STC-01';
 IF reserve_for(false,model,'pokoo',3)<>0 OR reserve_for(priority_retry(tid),model,'pokoo',3)<>3
    OR reserve_for(priority_retry(tid),model,'pokoo',0)<>0 THEN
   RAISE EXCEPTION 'origin shutdown took recovery capacity or stranded normal capacity';
 END IF;
 FOR k IN 1..4 LOOP
   issued:=array_append(issued,pick_fair('main'));
 END LOOP;
 IF issued[3] IS DISTINCT FROM normal OR issued[1]=normal OR issued[2]=normal
    OR NOT (issued @> recovered) OR pick_fair('main') IS NOT NULL
 THEN RAISE EXCEPTION 'starvation or duplicate in guarded queue: %',issued; END IF;
 IF (SELECT held_mu FROM wallets WHERE tenant_id=tenant)<>30000000
    OR EXISTS(SELECT FROM funding_pools WHERE held_mu<>0 OR spent_mu<>0)
    OR EXISTS(SELECT FROM quota_buckets WHERE occupied<>0)
 THEN RAISE EXCEPTION 'funding or slots not preserved'; END IF;
 -- A corrected nonzero invoice revokes the right to reroute, even when
 -- a zero-cost refusal previously qualified. Priority is checked at ranking too.
 PERFORM confirm_native(aid,acct,55,0,2,'no-charge-3');
 IF priority_retry(tid) THEN RAISE EXCEPTION 'revised paid attempt eligible'; END IF;
 RAISE NOTICE 'PASS retry eligibility, one-use queue ticket, two-retry fairness bound, revised bill, disabled origin, configuration audit';
END $guard$;
ROLLBACK;
