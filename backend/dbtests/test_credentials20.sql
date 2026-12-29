-- 三把 Key、同一上游账号。全程使用本地目录，结束后回滚。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
-- scripts/db_check.sh 从 backend/dbtests 启动 psql，目录由客户端读取。
\set local_catalog `cat ../db/catalog.json`
SELECT init_local(:'local_catalog'::jsonb,sha256(uuid_send(gen_random_uuid())),'file://local','files');

DO $test$
DECLARE
 sc provider_scopes%ROWTYPE; original uuid; shared_key uuid; private_key uuid;
 private_fund uuid; acct uuid; tenant uuid; api uuid; model uuid; id1 uuid; id2 uuid; id3 uuid;
 v1 uuid; v2 uuid; v3 uuid; a1 uuid; a2 uuid; entry record; ticket uuid; gen bigint;
 args jsonb:='{"prompt":"test","resolution":"720p","duration":5}';
BEGIN
 SELECT * INTO STRICT sc FROM provider_scopes WHERE external_ref='local';
 SELECT id INTO STRICT original FROM provider_credentials WHERE scope_id=sc.id;
 shared_key:=add_starcreate_key(sc.id,'K-01-02','mock://isolated/STC-01/K-01-02',1);
 private_key:=add_starcreate_key(sc.id,'K-01-03','vault://relay/star/key3',2,'dedicated',550000,original);
 IF shared_key IS DISTINCT FROM add_starcreate_key(sc.id,'K-01-02','mock://isolated/STC-01/K-01-02',1)
    OR private_key IS DISTINCT FROM add_starcreate_key(sc.id,'K-01-03','vault://relay/star/key3',2,'dedicated',550000)
    OR (SELECT count(*) FROM audit_log WHERE action='add_starcreate_key')<>2
    OR (SELECT count(DISTINCT key_bucket) FROM provider_credentials)<>3
    OR (SELECT count(DISTINCT account_id) FROM provider_credentials)<>3
    OR (SELECT count(*) FROM funding_pools)<>2
 THEN RAISE EXCEPTION 'not idempotent or shared Key capacity'; END IF;

 IF (SELECT count(*) FROM provider_catalog)<>6 OR (SELECT count(*) FROM provider_bindings)<>18
   OR (SELECT count(DISTINCT price_id) FROM route_versions)<>18
   OR EXISTS(SELECT FROM provider_credentials c JOIN provider_bindings b ON b.credential_id=c.id
     JOIN route_versions v ON v.id=b.version_id JOIN native_tariffs n ON n.price_id=v.price_id
     JOIN route_publications rp ON rp.version_id=v.id
     WHERE v.account_id<>c.account_id OR n.account_id<>c.account_id
        OR NOT (rp.bucket_ids @> ARRAY[sc.scope_bucket,c.key_bucket]) OR cardinality(rp.bucket_ids)<>2)
 THEN RAISE EXCEPTION 'incorrect route or tariff clone'; END IF;
 SELECT p.pool_id INTO STRICT private_fund FROM purchase_accounts p JOIN provider_credentials c USING(account_id)
 WHERE c.id=private_key;
 IF private_fund=sc.shared_pool OR (SELECT count(*) FROM purchase_accounts WHERE pool_id=sc.shared_pool)<>2
 THEN RAISE EXCEPTION 'wrong funding topology'; END IF;
 BEGIN
   PERFORM add_starcreate_key(sc.id,'K-01-02','mock://isolated/STC-01/K-01-02',2);
   RAISE EXCEPTION 'changed parameters accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'conflicting StarCreate key configuration' THEN RAISE; END IF; END;
 BEGIN
   PERFORM add_starcreate_key(sc.id,'dup','vault://relay/star/key3',1);
   RAISE EXCEPTION 'same reference accepted twice' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'duplicate StarCreate key reference' THEN RAISE; END IF; END;
 BEGIN
   PERFORM add_starcreate_key(sc.id,'plaintext','not-a-reference',1);
   RAISE EXCEPTION 'raw credential accepted' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'invalid StarCreate key configuration' THEN RAISE; END IF; END;
 BEGIN
   INSERT INTO accounts(channel_id,alias,secret_ref)
   SELECT id,'test','mock://isolated/test' FROM channels WHERE code='STC-01' RETURNING id INTO acct;
   INSERT INTO purchase_accounts VALUES(acct,private_fund);
   RAISE EXCEPTION 'reused dedicated wallet' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'dedicated wallet already bound' THEN RAISE; END IF; END;

 SELECT tenant_id,id INTO STRICT tenant,api FROM api_keys;
 SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
 SELECT version_id INTO STRICT v1 FROM provider_bindings WHERE credential_id=shared_key AND upstream_model='SEEDANCE_26_SECONDS';
 SELECT version_id INTO STRICT v2 FROM provider_bindings WHERE credential_id=private_key AND upstream_model='SEEDANCE_26_V3';
 SELECT version_id INTO STRICT v3 FROM provider_bindings WHERE credential_id=original AND upstream_model='SEEDANCE_26_V3';
 id1:=submit_order(tenant,api,'a',model,'video',args);
 id2:=submit_order(tenant,api,'b',model,'video',args);
 id3:=submit_order(tenant,api,'c',model,'video',args);
 a1:=reserve_dispatch(id1,v1,175000,repeat('a',64));
 a2:=reserve_dispatch(id2,v2,550000,repeat('b',64));
 IF (SELECT held_mu FROM funding_pools WHERE id=sc.shared_pool)<>175000
    OR (SELECT held_mu FROM funding_pools WHERE id=private_fund)<>550000
 THEN RAISE EXCEPTION 'incorrect holds'; END IF;
 BEGIN
   PERFORM reserve_dispatch(id3,v1,175000,repeat('c',64));
   RAISE EXCEPTION 'key limit ignored' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM NOT LIKE 'quota exhausted:%' THEN RAISE; END IF; END;
 BEGIN
   PERFORM reserve_dispatch(id3,v2,550000,repeat('c',64));
   RAISE EXCEPTION 'borrowed shared funds' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'funding budget exhausted or paused' THEN RAISE; END IF; END;

 PERFORM set_scope_capacity(sc.id,0);
 IF NOT EXISTS(SELECT FROM quota_buckets WHERE id=sc.scope_bucket AND max_active=2 AND drain_target=0 AND occupied=2)
 THEN RAISE EXCEPTION 'outstanding work invalidated'; END IF;
 BEGIN
   PERFORM reserve_dispatch(id3,v3,550000,repeat('c',64));
   RAISE EXCEPTION 'scope limit ignored' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM NOT LIKE 'quota exhausted:%' THEN RAISE; END IF; END;
 FOR entry IN SELECT * FROM (VALUES
   (a1,shared_key,'a',17.5),(a2,private_key,'b',55)) x(attempt,credential,label,beans)
 LOOP
   gen:=claim_send(entry.attempt,'worker');
   PERFORM seal_provider_request(entry.attempt,'worker',gen,repeat(entry.label,64),repeat('d',64),'vault://test/payload');
   ticket:=authorize_dispatch(entry.attempt,'worker',gen);
   IF ticket IS NULL OR consume_dispatch(ticket,repeat('d',64)) IS NULL
   THEN RAISE EXCEPTION 'revoked pre-existing reservation'; END IF;
   PERFORM converge_dispatch(entry.attempt,'ack','succeeded','test:response','vid_'||entry.label);
   SELECT account_id INTO STRICT acct FROM provider_credentials WHERE id=entry.credential;
   PERFORM confirm_native(entry.attempt,acct,entry.beans,0,1,'invoice-'||entry.label);
   PERFORM confirm_native(entry.attempt,acct,entry.beans,0,1,'invoice-'||entry.label);
 END LOOP;
 BEGIN
   PERFORM confirm_native(a1,acct,17.5,0,1,'invoice-a');
   RAISE EXCEPTION 'foreign key charged' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'foreign native account' THEN RAISE; END IF; END;
 IF NOT EXISTS(SELECT FROM quota_buckets WHERE id=sc.scope_bucket AND max_active=0 AND drain_target IS NULL AND occupied=0)
    OR NOT EXISTS(SELECT FROM funding_pools WHERE id=sc.shared_pool AND spent_mu=175000 AND held_mu=0)
    OR NOT EXISTS(SELECT FROM funding_pools WHERE id=private_fund AND spent_mu=550000 AND held_mu=0)
    OR EXISTS(SELECT FROM quota_drift) OR EXISTS(SELECT FROM funding_drift)
    OR EXISTS(SELECT FROM wallet_drift) OR EXISTS(SELECT FROM holds WHERE captured_mu<>0)
 THEN RAISE EXCEPTION 'quota, purchase, or early customer charge'; END IF;
 PERFORM set_scope_capacity(sc.id,1);
 PERFORM reserve_dispatch(id3,v3,550000,repeat('c',64));
 RAISE NOTICE 'PASS independent keys, shared/dedicated funds, tariffs and live scope drain';
END $test$;
SET CONSTRAINTS ALL IMMEDIATE;
ROLLBACK;
