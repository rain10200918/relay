-- Allow changes to the bounded operational setting while keeping identities fixed.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DROP TRIGGER scope_fixed ON provider_scopes;
CREATE TRIGGER scope_fixed BEFORE UPDATE OF id,provider_code,external_ref,scope_bucket,shared_pool
 OR DELETE ON provider_scopes FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE FUNCTION audit_failover_slots() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 INSERT INTO audit_log(actor,action,entity,entity_id,changes,trace_id)
 VALUES(session_user,'scope.failover_slots','provider_scope',NEW.id,
        jsonb_build_object('before',OLD.failover_slots,'after',NEW.failover_slots),gen_random_uuid()::text);
 RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION audit_failover_slots() FROM PUBLIC;
CREATE TRIGGER scope_capacity_changed AFTER UPDATE OF failover_slots ON provider_scopes
 FOR EACH ROW WHEN (NEW.failover_slots IS DISTINCT FROM OLD.failover_slots)
 EXECUTE FUNCTION audit_failover_slots();

-- An already rejected task retains recovery capacity after the origin is
-- administratively disabled. Do not withhold slots for a disabled peer on intake.
CREATE FUNCTION reserve_for(p_recovery boolean,p_model uuid,p_adapter text,p_max int)
 RETURNS integer LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT CASE WHEN p_max=0 THEN 0 WHEN p_recovery OR EXISTS(
    SELECT FROM routes r JOIN channels ch ON ch.id=r.channel_id
     JOIN accounts a ON a.id=r.account_id
     JOIN provider_bindings b ON b.version_id=r.current_version
     JOIN provider_credentials c ON c.id=b.credential_id
     JOIN provider_model_gate g ON g.catalog_id=b.catalog_id
     WHERE r.model_id=p_model AND ch.adapter<>p_adapter AND r.state='active'
       AND ch.enabled AND a.enabled AND c.enabled AND g.state='enabled' AND g.valid_until>now()
       AND NOT EXISTS (SELECT FROM route_limits l JOIN quota_buckets q ON q.id=l.bucket_id
                       WHERE l.version_id=r.current_version AND q.max_active=0)
 ) THEN p_max ELSE 0 END
$$;
REVOKE ALL ON FUNCTION reserve_for(boolean,uuid,text,int) FROM PUBLIC;
COMMIT;
