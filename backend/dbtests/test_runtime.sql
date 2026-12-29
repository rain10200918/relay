-- 独立测试库。生产不执行。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $$
DECLARE m uuid; s uuid; cust uuid[]:='{}'; k uuid[]:='{}'; t uuid; key0 uuid; id0 uuid; winner uuid; g text:=gen_random_uuid()::text;
  n integer; idx integer; services int[]:=ARRAY[0,0]; node uuid; b uuid; f uuid; order0 uuid;
BEGIN
 INSERT INTO models(code,media,capabilities) VALUES(g,'video','{}') RETURNING id INTO m;
 INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
   VALUES(m,'sale','contract',1,'{"billing":"per_video","unit_mu":100000}',now(),'fixture') RETURNING id INTO s;
 INSERT INTO sales_bindings(model_id,price_id) VALUES(m,s);
 INSERT INTO dispatch_groups(group_key,credit_cap) VALUES(g,12);
 FOR idx IN 1..2 LOOP
  INSERT INTO tenants(name) VALUES(g||idx) RETURNING id INTO t;
  INSERT INTO wallets(tenant_id) VALUES(t);
  INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
   VALUES(t,'demo',uuid_send(gen_random_uuid()),ARRAY['generate'],'{}') RETURNING id INTO key0;
  PERFORM credit_wallet(t,g||idx,10000000);
  INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES(g,t,3-idx);
  cust:=array_append(cust,t); k:=array_append(k,key0);
  FOR n IN 1..30 LOOP
   id0:=submit_order(t,key0,'s'||n,m,'video','{"duration":5}');
   IF NOT enqueue_fair(g,id0,1,now()) OR enqueue_fair(g,id0,1,now()) THEN RAISE EXCEPTION 'duplicate queue'; END IF;
  END LOOP;
 END LOOP;
 FOR n IN 1..30 LOOP
  id0:=pick_fair(g);
  SELECT tenant_id INTO STRICT winner FROM tasks WHERE id=id0;
  idx:=array_position(cust,winner); services[idx]:=services[idx]+1;
  PERFORM request_cancel(id0);
 END LOOP;
 IF services<>ARRAY[20,10] THEN RAISE EXCEPTION 'unexpected service ratio %',services; END IF;
 RAISE NOTICE 'PASS 2:1 fairness, 30 equal-cost assignments split 20 and 10';
 -- 检验发布时已就绪文件直接绑定、重复下单与物理回收。
 INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
   VALUES(g,'mock','https://store.invalid','demo','stub','{}') RETURNING id INTO node;
 INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,width,height,scope_key)
   VALUES(t,node,'fixed','1',repeat('e',64),1000,'image','image/png',120,200,'private') RETURNING id INTO b;
 INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
   VALUES(t,node,'input','input','ready',b) RETURNING id INTO f;
 order0:=submit_order(t,key0,'mixed',m,'video',jsonb_build_object('duration',5,'references',jsonb_build_array(
     jsonb_build_object('type','image','role','first_frame','file_id',f))));
 IF (SELECT stage FROM tasks WHERE id=order0)<>'waiting_route' OR
  NOT EXISTS(SELECT FROM task_inputs WHERE task_id=order0 AND file_id=f)
 THEN RAISE EXCEPTION 'input not bound'; END IF;
 BEGIN
  UPDATE media_blobs SET state='deleting' WHERE id=b;
  RAISE EXCEPTION 'deleted live blob' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'blob has references' THEN RAISE; END IF; END;
 PERFORM request_cancel(order0);
 UPDATE task_inputs SET released_at=now() WHERE task_id=order0 AND released_at IS NULL;
 UPDATE media_files SET state='deleted' WHERE id=f;
 UPDATE media_blobs SET state='deleting' WHERE id=b;
 BEGIN
  INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id)
    VALUES(t,node,'late-alias','input','ready',b);
  RAISE EXCEPTION 'reused deleting blob' USING ERRCODE='22000';
 EXCEPTION WHEN raise_exception THEN IF SQLERRM<>'blob is not live' THEN RAISE; END IF; END;
 IF EXISTS(SELECT FROM wallet_drift) OR EXISTS(SELECT FROM admission_drift) OR EXISTS(SELECT FROM stranded_work)
 THEN RAISE EXCEPTION 'drift or work lost'; END IF;
 RAISE NOTICE 'PASS ready file pinned in T1, GC refuses references and rejects new alias after deletion starts';
END $$;
ROLLBACK;
