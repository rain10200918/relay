-- Compute order-wide evidence once per statement. Keep the single-version
-- function and the set-based dispatch query on the same billing contract.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

CREATE FUNCTION route_order_budget(p_task uuid)
 RETURNS TABLE(model_id uuid,floor_mu bigint,prior_mu bigint)
 LANGUAGE plpgsql VOLATILE STRICT ROWS 1 SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE n int;
BEGIN
 SELECT t.model_id,(t.quote->>'min_sale_mu')::bigint,t.input_count INTO model_id,floor_mu,n
 FROM tasks t WHERE t.id=p_task;
 IF NOT FOUND THEN RETURN; END IF;
 IF n>0 THEN
   SELECT floor_mu+coalesce(sum((e->>'amount_mu')::bigint),0)::bigint INTO floor_mu
   FROM jsonb_array_elements(sale_breakdown(p_task,NULL)) e;
 END IF;
 SELECT coalesce(sum(h.net_mu),0) INTO prior_mu FROM attempts a LEFT JOIN funding_holds h ON h.attempt_id=a.id
 WHERE a.task_id=p_task HAVING count(*) FILTER(WHERE h.state IS NULL OR h.state='open')=0;
 -- No budget row can authorize any candidate until every prior hold is resolved.
 IF prior_mu IS NOT NULL THEN RETURN NEXT; END IF;
END $$;
REVOKE ALL ON FUNCTION route_order_budget(uuid) FROM PUBLIC;

CREATE OR REPLACE FUNCTION route_affordable(p_task uuid,p_version uuid,p_cost bigint) RETURNS boolean
 LANGUAGE plpgsql VOLATILE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE ok boolean;
BEGIN
 IF NOT EXISTS (SELECT FROM tasks t JOIN route_versions v ON v.model_id=t.model_id
                WHERE t.id=p_task AND v.id=p_version) THEN RETURN false; END IF;
 SELECT route_margin_ok(p_version,p_cost,b.floor_mu,b.prior_mu) INTO ok
 FROM route_order_budget(p_task) b;
 IF NOT FOUND THEN RETURN false; END IF;
 RETURN ok;
END $$;
COMMIT;
