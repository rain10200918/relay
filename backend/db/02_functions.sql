-- 原子记账与多级配额示例。由调用方在业务事务内执行，不能直接暴露给租户。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE FUNCTION post_wallet(p_tenant uuid,p_task uuid,p_ref text,p_kind text,p_mu bigint)
RETURNS bigint LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE
 w wallets%ROWTYPE; h holds%ROWTYPE; e wallet_entries%ROWTYPE;
 da bigint:=0; dh bigint:=0; entry_no bigint;
BEGIN
 IF p_mu IS NULL OR p_mu<0 OR p_ref IS NULL OR length(p_ref)=0 OR
    (p_kind='credit')<>(p_task IS NULL) THEN RAISE EXCEPTION 'invalid posting'; END IF;
 IF p_task IS NOT NULL THEN
  PERFORM 1 FROM tasks WHERE id=p_task AND tenant_id=p_tenant FOR UPDATE;
  IF NOT FOUND THEN RAISE EXCEPTION 'task/tenant mismatch'; END IF;
  SELECT * INTO h FROM holds WHERE task_id=p_task FOR UPDATE;
 END IF;
 SELECT * INTO STRICT w FROM wallets WHERE tenant_id=p_tenant FOR UPDATE;
 SELECT * INTO e FROM wallet_entries WHERE tenant_id=p_tenant AND ref=p_ref;
 IF FOUND THEN
  IF (e.kind,e.task_id,e.amount_mu) IS DISTINCT FROM (p_kind,p_task,p_mu)
  THEN RAISE EXCEPTION 'posting reference conflict'; END IF;
  RETURN e.id;
 END IF;
 CASE p_kind
 WHEN 'credit' THEN
  IF p_mu=0 THEN RAISE EXCEPTION 'zero credit'; END IF;
  da:=p_mu;
 WHEN 'hold' THEN
  IF h.task_id IS NOT NULL THEN RAISE EXCEPTION 'already held'; END IF;
  INSERT INTO holds(task_id,tenant_id,amount_mu) VALUES(p_task,p_tenant,p_mu);
  da:=-p_mu; dh:=p_mu;
 WHEN 'capture','release' THEN
  IF p_kind='release' AND p_mu<>0 THEN RAISE EXCEPTION 'release amount must be zero'; END IF;
  UPDATE holds SET state=CASE WHEN p_kind='capture' THEN 'captured' ELSE 'released' END,
    captured_mu=p_mu,closed_at=clock_timestamp()
    WHERE task_id=p_task AND state='open' AND amount_mu>=p_mu;
  IF NOT FOUND THEN RAISE EXCEPTION 'hold not open or amount above authorized'; END IF;
  da:=h.amount_mu-p_mu; dh:=-h.amount_mu;
 WHEN 'refund' THEN
  UPDATE holds SET refunded_mu=refunded_mu+p_mu WHERE task_id=p_task AND state='captured'
    AND p_mu>0 AND captured_mu-refunded_mu>=p_mu;
  IF NOT FOUND THEN RAISE EXCEPTION 'refund above remaining capture or zero'; END IF;
  da:=p_mu;
 ELSE RAISE EXCEPTION 'unsupported posting';
 END CASE;
 UPDATE wallets SET available_mu=available_mu+da, held_mu=held_mu+dh, seq=seq+1
  WHERE tenant_id=p_tenant AND available_mu+da>=0 AND held_mu+dh>=0 RETURNING * INTO w;
 IF NOT FOUND THEN RAISE EXCEPTION 'insufficient funds'; END IF;
 INSERT INTO wallet_entries(tenant_id,task_id,ref,kind,amount_mu,delta_available_mu,delta_held_mu,
  after_available_mu,after_held_mu,seq)
 VALUES(p_tenant,p_task,p_ref,p_kind,p_mu,da,dh,w.available_mu,w.held_mu,w.seq) RETURNING id INTO entry_no;
 RETURN entry_no;
END $$;

CREATE FUNCTION change_slots(p_attempt uuid,p_acquire boolean) RETURNS boolean
LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE
 a attempts%ROWTYPE; b uuid; n int; c int:=0;
BEGIN
 IF p_acquire IS NULL THEN RAISE EXCEPTION 'operation required'; END IF;
 SELECT * INTO STRICT a FROM attempts WHERE id=p_attempt FOR UPDATE;
 IF p_acquire THEN
  IF a.state<>'reserved' THEN RAISE EXCEPTION 'attempt not reserved'; END IF;
  IF EXISTS(SELECT 1 FROM reservations WHERE attempt_id=a.id) THEN RETURN false; END IF;
  PERFORM 1 FROM routes WHERE current_version=a.version_id AND state='active' FOR SHARE;
  IF NOT FOUND THEN RAISE EXCEPTION 'route changed or unavailable'; END IF;
  FOR b IN SELECT bucket_id FROM route_limits WHERE version_id=a.version_id ORDER BY bucket_id LOOP
   UPDATE quota_buckets SET occupied=occupied+1 WHERE id=b AND occupied<max_active;
   IF NOT FOUND THEN RAISE EXCEPTION 'quota exhausted: %',b; END IF;
   INSERT INTO reservations(attempt_id,bucket_id) VALUES(a.id,b);
   c:=c+1;
  END LOOP;
  IF c=0 THEN RAISE EXCEPTION 'no quota buckets'; END IF;
 ELSE
  IF a.state NOT IN ('rejected','failed','succeeded','canceled','voided')
    THEN RAISE EXCEPTION 'cannot free in-flight quota'; END IF;
  FOR b IN SELECT bucket_id FROM reservations WHERE attempt_id=a.id AND released_at IS NULL ORDER BY bucket_id LOOP
   UPDATE reservations SET released_at=clock_timestamp()
    WHERE attempt_id=a.id AND bucket_id=b AND released_at IS NULL RETURNING units INTO n;
   IF FOUND THEN
    UPDATE quota_buckets SET occupied=occupied-n WHERE id=b AND occupied>=n;
    IF NOT FOUND THEN RAISE EXCEPTION 'quota counter mismatch'; END IF;
    c:=c+1;
   END IF;
  END LOOP;
 END IF;
 RETURN c>0;
END $$;
-- 两个函数均以调用者权限执行。正式环境仅向相应内部角色授予函数及必要表权限。
REVOKE EXECUTE ON FUNCTION post_wallet(uuid,uuid,text,text,bigint) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION change_slots(uuid,boolean) FROM PUBLIC;
COMMIT;
