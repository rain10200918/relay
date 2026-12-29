-- Only the isolated multi-station lab overrides the single-site admission gate.
-- Must run in the same transaction as its fixtures, after migration 15.
SET LOCAL search_path=relay,pg_catalog;
CREATE OR REPLACE FUNCTION admit_local(p_tenant uuid,p_key uuid,p_idem text,p_model uuid,p_operation text,
 p_params jsonb,p_cap bigint) RETURNS uuid
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE order_id uuid;
BEGIN
 PERFORM 1 FROM tenants WHERE id=p_tenant FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM tasks WHERE tenant_id=p_tenant AND idem_key=p_idem) THEN
    RETURN submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 END IF;
 -- Full buckets may queue. A disabled first channel must not mask another active offer.
 PERFORM 1 FROM channels ch JOIN routes r ON r.channel_id=ch.id
   JOIN provider_bindings b ON b.version_id=r.current_version
   JOIN provider_model_gate g ON g.catalog_id=b.catalog_id
   JOIN purchase_accounts pa ON pa.account_id=r.account_id
   JOIN funding_pools fp ON fp.id=pa.pool_id
   WHERE r.model_id=p_model AND r.state='active' AND ch.enabled AND ch.adapter IN ('starcreate','pokoo')
     AND g.state='enabled' AND g.valid_until>now() AND NOT fp.paused
   ORDER BY ch.code LIMIT 1 FOR SHARE OF ch;
 IF NOT FOUND THEN RETURN NULL; END IF;
 order_id:=submit_order(p_tenant,p_key,p_idem,p_model,p_operation,p_params,p_cap);
 PERFORM enqueue_fair('main',id,1,clock_timestamp()) FROM tasks
   WHERE id=order_id AND status='queued' AND stage='waiting_route' AND cancel_requested_at IS NULL;
 RETURN order_id;
END $$;
