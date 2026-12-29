-- Batch dispatch can supply rows already joined in its statement snapshot.
-- Keep one spec, metering and margin contract for both that path and the
-- single-version checks at admission and reservation. Never cache balances,
-- model gates, credentials, prices, bucket occupancy or prior charges.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

CREATE FUNCTION route_spec_fits(cfg jsonb,product jsonb,up text,adapter text,p_params jsonb)
 RETURNS boolean LANGUAGE plpgsql IMMUTABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE spec text; ratio text; length_s int;
 imgs int; vids int; auds int; n int; refs jsonb:=p_params->'references';
BEGIN
 IF jsonb_typeof(p_params)<>'object' THEN RETURN false; END IF;
 spec:=coalesce(p_params->>'resolution',product->'resolutions'->>0);
 ratio:=coalesce(nullif(p_params->>'aspect_ratio',''),product->>'default_aspect_ratio',cfg->'defaults'->>'aspect_ratio');
 IF (cfg->'resolutions' ? spec) IS NOT TRUE
    OR (coalesce(cfg->'aspectRatiosByResolution'->spec,cfg->'aspectRatios') ? ratio) IS NOT TRUE
    OR coalesce(p_params->>'mode','generate')<>'generate'
    OR length(p_params->>'prompt')>coalesce((cfg->>'maxPromptLength')::int,2147483647)
 THEN RETURN false; END IF;
 IF coalesce(cfg->>'modelType','video')='video' THEN
   length_s:=(p_params->>'duration')::int;
   IF (length_s BETWEEN (cfg->>'minDuration')::int AND (cfg->>'maxDuration')::int) IS NOT TRUE
     OR (jsonb_array_length(cfg->'durations')>0 AND NOT (cfg->'durations' @> jsonb_build_array(length_s)))
   THEN RETURN false; END IF;
 ELSIF (cfg->>'outputCount')::int IS DISTINCT FROM coalesce((p_params->>'count')::int,1) THEN
   RETURN false;
 END IF;
 IF refs IS NOT NULL THEN
   IF jsonb_typeof(refs)<>'array' THEN RETURN false; END IF;
   SELECT count(*) FILTER(WHERE x->>'type'='image'),count(*) FILTER(WHERE x->>'type'='video'),
          count(*) FILTER(WHERE x->>'type'='audio'),count(*)
     INTO imgs,vids,auds,n FROM jsonb_array_elements(refs) x;
   IF imgs+vids+auds<>n THEN RETURN false; END IF;
 ELSE
   imgs:=coalesce((p_params->>'image_count')::int,0);
   vids:=coalesce((p_params->>'video_count')::int,0);
   auds:=coalesce((p_params->>'audio_count')::int,0);
 END IF;
 RETURN imgs BETWEEN greatest((cfg->>'minImages')::int,coalesce((cfg->>'imageRequired')::boolean,false)::int)
    AND least(coalesce((cfg->>'maxImages')::int,0),(cfg->>'maxReferenceImages')::int)
    AND vids BETWEEN greatest((cfg->>'minVideos')::int,coalesce((cfg->>'videoRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxVideos')::int,0)
    AND auds BETWEEN greatest((cfg->>'minAudios')::int,coalesce((cfg->>'audioRequired')::boolean,false)::int)
    AND coalesce((cfg->>'maxAudios')::int,0)
    AND (adapter<>'pokoo' OR imgs+vids+auds<=CASE WHEN up='KOKO-happywan-FLQZ-720p' THEN 60 ELSE 50 END);
EXCEPTION WHEN invalid_text_representation OR numeric_value_out_of_range THEN RETURN false;
END $$;

CREATE OR REPLACE FUNCTION route_fits(p_version uuid,p_params jsonb) RETURNS boolean
 LANGUAGE plpgsql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE ok boolean;
BEGIN
 SELECT route_spec_fits(c.entry,m.capabilities,b.upstream_model,s.provider_code,p_params) INTO ok
 FROM provider_bindings b JOIN provider_catalog c ON c.id=b.catalog_id
 JOIN provider_scopes s ON s.id=b.scope_id JOIN route_versions v ON v.id=b.version_id
 JOIN models m ON m.id=v.model_id WHERE b.version_id=p_version;
 IF NOT FOUND THEN RETURN false; END IF;
 RETURN ok;
END $$;

-- Compute the original quantities and native tick rounding once. The
-- candidate needs only amount; the sealed invoice keeps all evidence.
CREATE FUNCTION native_meter(p_billing text,p_output_count int,p_tiers jsonb,p_tick numeric,
 p_params jsonb,p_video_ms bigint[],OUT tier text,OUT l jsonb,OUT qty bigint,
 OUT counted numeric,OUT raw numeric,OUT amount numeric)
 RETURNS record LANGUAGE plpgsql IMMUTABLE SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE d bigint;
BEGIN
 qty:=1;
 counted:=0;
 IF p_video_ms IS NULL OR jsonb_typeof(p_params) IS DISTINCT FROM 'object' OR
    (p_params ? 'resolution' AND coalesce(p_params->>'resolution','') !~ '^([0-9]+[kp]|[0-9]+x[0-9]+|base)$')
 THEN RAISE EXCEPTION 'invalid native input'; END IF;
 IF p_billing='per_request' THEN
   IF coalesce((p_params->>'count')::int,1)<>p_output_count OR cardinality(p_video_ms)>0
   THEN RAISE EXCEPTION 'native output count or media mismatch'; END IF;
 ELSIF coalesce(p_params->>'duration','') !~ '^[1-9][0-9]*$' THEN
   RAISE EXCEPTION 'fixed duration required for native video';
 ELSIF p_billing='per_second' THEN qty:=(p_params->>'duration')::bigint;
 END IF;
 tier:=coalesce(p_params->>'resolution','base')||CASE WHEN cardinality(p_video_ms)>0 THEN '_with_video' ELSE '' END;
 l:=p_tiers->tier;
 IF l IS NULL THEN RAISE EXCEPTION 'no approved native tier %',tier; END IF;
 FOREACH d IN ARRAY p_video_ms LOOP
    IF d IS NULL OR d<=0 THEN RAISE EXCEPTION 'verified input milliseconds required'; END IF;
    counted:=counted+CASE l->>'input_basis'
        WHEN 'ceil_each' THEN div(d::numeric+999,1000)*1000
        WHEN 'actual_total' THEN d ELSE 0 END;
 END LOOP;
 raw:=qty::numeric*(l->>'unit')::numeric+counted*0.001*coalesce((l->>'input_unit')::numeric,0);
 amount:=(div(raw,p_tick)+(mod(raw,p_tick)>0)::int)*p_tick;
END $$;

CREATE OR REPLACE FUNCTION preview_native(p_price uuid,p_params jsonb,p_video_ms bigint[] DEFAULT '{}')
RETURNS jsonb LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t native_tariffs%ROWTYPE; r native_rates%ROWTYPE; m record; cap bigint;
BEGIN
 SELECT * INTO STRICT t FROM native_tariffs WHERE price_id=p_price;
 SELECT * INTO STRICT r FROM native_rates WHERE id=t.rate_id AND account_id=t.account_id;
 SELECT * INTO STRICT m FROM native_meter(t.billing,t.output_count,t.tiers,t.tick,p_params,p_video_ms);
 cap:=native_to_mu(m.amount,r.cost_mu,r.units,true);
 RETURN jsonb_build_object('price_id',p_price,'catalog_digest',t.catalog_digest,'rate_id',r.id,
   'currency',r.currency,'cost_mu',r.cost_mu,'units',r.units,'tier',m.tier,'rule',m.l,'billing',t.billing,
   'output_qty',m.qty,'output_count',t.output_count,'video_ms',p_video_ms,'input_ms',m.counted,
   'tick',t.tick,'raw_amount',m.raw,'amount',m.amount,'cap_mu',cap);
END $$;

-- SQL-standard body binds operators at migration time. This scalar predicate
-- can be inlined without a per-candidate route_versions/routes lookup.
CREATE FUNCTION route_margin_values(p_bps int,p_delivery bigint,p_cost_mu bigint,p_sale_mu bigint,p_prior_mu bigint)
 RETURNS boolean LANGUAGE sql IMMUTABLE
 RETURN p_bps BETWEEN 0 AND 10000 AND p_delivery>=0
    AND p_cost_mu>0 AND p_sale_mu>0 AND p_prior_mu>=0
    AND 10000*(p_sale_mu::numeric-p_cost_mu-p_prior_mu-p_delivery)>=p_sale_mu::numeric*p_bps;

CREATE OR REPLACE FUNCTION route_margin_ok(p_version uuid,p_cost_mu bigint,p_sale_mu bigint,p_prior_mu bigint DEFAULT 0)
 RETURNS boolean LANGUAGE sql STABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT EXISTS(
   SELECT FROM route_versions v JOIN routes r ON r.id=v.route_id
   WHERE v.id=p_version AND route_margin_values(coalesce((r.policy->>'margin_bps')::int,1500),
     coalesce((v.features->>'delivery_mu')::bigint,0),p_cost_mu,p_sale_mu,p_prior_mu))
$$;

REVOKE ALL ON FUNCTION route_spec_fits(jsonb,jsonb,text,text,jsonb),
 native_meter(text,int,jsonb,numeric,jsonb,bigint[]),
 route_margin_values(int,bigint,bigint,bigint,bigint) FROM PUBLIC;
COMMIT;
