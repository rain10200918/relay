-- V3.1 · 原币采购。CNY 微元仍是唯一客户钱包和采购资金池单位。
-- 仅在空库执行。先建 price_versions，再建 native_tariffs，再注册 route_versions。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- 报价来源与换算凭据均随采购版本固定。用整数微元/定点单位数表达精确比例。
CREATE TABLE native_rates (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL REFERENCES accounts,
 currency text NOT NULL CHECK(currency ~ '^[A-Z][A-Z0-9_]{1,31}$'),
 cost_mu bigint NOT NULL CHECK(cost_mu>0),
 units numeric NOT NULL CHECK(units>0 AND units<1e15 AND units=trunc(units,6)),
 evidence_ref text NOT NULL CHECK(btrim(evidence_ref)<>''),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(account_id,evidence_ref), UNIQUE(id,account_id)
);
CREATE TABLE native_tariffs (
 price_id uuid PRIMARY KEY REFERENCES price_versions, account_id uuid NOT NULL,
 upstream_model text NOT NULL CHECK(btrim(upstream_model)<>''),
 catalog_digest text NOT NULL CHECK(catalog_digest ~ '^[a-f0-9]{64}$'),
 rate_id uuid NOT NULL, billing text NOT NULL CHECK(billing IN ('per_video','per_second','per_request')),
 output_count int NOT NULL DEFAULT 1 CHECK(output_count>=1 AND (billing='per_request' OR output_count=1)),
 tiers jsonb NOT NULL CHECK(jsonb_typeof(tiers)='object' AND tiers<>'{}'::jsonb),
 tick numeric NOT NULL DEFAULT 0.000001 CHECK(tick>0 AND tick<=1 AND tick=trunc(tick,6)),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(rate_id,account_id) REFERENCES native_rates(id,account_id),
 UNIQUE(price_id,account_id)
);
CREATE INDEX native_price_source ON native_tariffs(account_id,upstream_model,catalog_digest);
CREATE TABLE native_quotes (
 attempt_id uuid PRIMARY KEY, account_id uuid NOT NULL, price_id uuid NOT NULL,
 detail jsonb NOT NULL CHECK(jsonb_typeof(detail)='object'),
 cap_mu bigint NOT NULL CHECK(cap_mu>0 AND (detail->>'cap_mu')::bigint IS NOT DISTINCT FROM cap_mu),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(attempt_id,account_id) REFERENCES attempts(id,account_id),
 FOREIGN KEY(price_id,account_id) REFERENCES native_tariffs(price_id,account_id),
 UNIQUE(attempt_id,account_id)
);
-- 08 把多个凭据的 provider_scope 归并至同一上游账户。同一原始单号只能归属一次。
CREATE TABLE native_sources (
 provider_scope text NOT NULL, kind text NOT NULL CHECK(kind IN ('bill','estimate')),
 source_ref text NOT NULL CHECK(length(btrim(source_ref)) BETWEEN 1 AND 192),
 attempt_id uuid NOT NULL REFERENCES native_quotes,
 PRIMARY KEY(provider_scope,kind,source_ref), UNIQUE(provider_scope,kind,source_ref,attempt_id)
);
-- 原币与微元事实成对产生。原币先落，既有 post_purchase 再确认来源、版本、应用优先级。
CREATE TABLE native_facts (
 attempt_id uuid NOT NULL, account_id uuid NOT NULL, provider_scope text NOT NULL, kind text NOT NULL CHECK(kind IN ('bill','estimate')),
 revision bigint NOT NULL CHECK(revision>0), source_ref text NOT NULL CHECK(length(btrim(source_ref)) BETWEEN 1 AND 192),
 debit numeric NOT NULL CHECK(debit>=0 AND debit<1e15 AND debit=trunc(debit,6)),
 refund numeric NOT NULL CHECK(refund>=0 AND refund<=debit AND refund=trunc(refund,6) AND (kind='bill' OR refund=0)),
 net_mu bigint NOT NULL CHECK(net_mu>=0), scope text GENERATED ALWAYS AS ('total'::text) STORED,
 received_at timestamptz NOT NULL DEFAULT clock_timestamp(), PRIMARY KEY(attempt_id,kind,revision),
 FOREIGN KEY(attempt_id,account_id) REFERENCES native_quotes(attempt_id,account_id),
 FOREIGN KEY(provider_scope,kind,source_ref,attempt_id) REFERENCES native_sources(provider_scope,kind,source_ref,attempt_id),
 FOREIGN KEY(attempt_id,scope,kind,revision) REFERENCES purchase_facts(attempt_id,scope,kind,revision)
   DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX native_fact_lookup ON native_facts(account_id,source_ref);
DO $do$
DECLARE tab text;
BEGIN
 FOREACH tab IN ARRAY ARRAY['native_rates','native_tariffs','native_quotes','native_sources','native_facts'] LOOP
   EXECUTE format('CREATE TRIGGER no_edit BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION forbid_edit()',tab);
 END LOOP;
END $do$;

CREATE FUNCTION check_native_tariff() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE tier record; x jsonb; label text;
BEGIN
 IF NOT EXISTS(SELECT FROM price_versions p JOIN models m ON m.id=p.model_id
                WHERE p.id=NEW.price_id AND p.side='buy' AND p.terms='{"billing":"native"}'::jsonb
                AND (m.media='image')=(NEW.billing='per_request'))
 THEN RAISE EXCEPTION 'invalid native purchase model'; END IF;
 FOR tier IN SELECT * FROM jsonb_each(NEW.tiers) LOOP
   x:=tier.value;
   IF tier.key !~ '^([0-9]+[kp]|[0-9]+x[0-9]+|base)(_with_video)?$' OR
      (tier.key LIKE 'base%' AND NEW.billing<>'per_request') OR
      (right(tier.key,11)='_with_video' AND NEW.billing='per_request') OR
      jsonb_typeof(x)<>'object' OR NOT (x ? 'unit') OR
      (x-ARRAY['unit','input_basis','input_unit'])<>'{}'::jsonb OR
      (x ? 'input_basis')<>(x ? 'input_unit') OR
      (x ? 'input_basis' AND (right(tier.key,11)<>'_with_video' OR
         coalesce(x->>'input_basis','') NOT IN ('ceil_each','actual_total')))
   THEN RAISE EXCEPTION 'unsupported native tier %',tier.key; END IF;
   FOREACH label IN ARRAY ARRAY['unit','input_unit'] LOOP
     IF x ? label AND (jsonb_typeof(x->label)<>'number' OR (x->>label)::numeric<=0 OR
        (x->>label)::numeric>=1e12 OR (x->>label)::numeric<>trunc((x->>label)::numeric,6))
     THEN RAISE EXCEPTION 'invalid native rate %',label; END IF;
   END LOOP;
 END LOOP;
 RETURN NEW;
END $$;
CREATE TRIGGER verify_native_price BEFORE INSERT ON native_tariffs FOR EACH ROW EXECUTE FUNCTION check_native_tariff();

CREATE FUNCTION require_native_binding() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF EXISTS(SELECT FROM price_versions WHERE id=NEW.price_id AND terms->>'billing'='native') AND NOT EXISTS(
   SELECT FROM native_tariffs n WHERE n.price_id=NEW.price_id AND n.account_id=NEW.account_id
      AND n.upstream_model=NEW.upstream_model AND n.catalog_digest=NEW.evidence->>'catalog_digest')
 THEN RAISE EXCEPTION 'unverified native purchase binding'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER check_native_binding AFTER INSERT ON route_versions FOR EACH ROW EXECUTE FUNCTION require_native_binding();

-- 目录摘要只说明来源。绑定前还要核验审批者是否把原价、计量口径与出片数抄对。
-- 仅审核本次发布的子集。未发布档位在 preview_native 处拒绝，不能隐式套用默认价格。
CREATE FUNCTION check_catalog_tariff() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE c jsonb; n native_tariffs%ROWTYPE; curr text; typ text; plan text;
 tier record; ref boolean; res text; prices jsonb; ordinary jsonb; required_price jsonb;
BEGIN
 SELECT entry INTO STRICT c FROM provider_catalog WHERE id=NEW.catalog_id;
 SELECT t.* INTO STRICT n FROM route_versions v JOIN native_tariffs t ON t.price_id=v.price_id
   WHERE v.id=NEW.version_id;
 SELECT currency INTO STRICT curr FROM native_rates WHERE id=n.rate_id;
 typ:=CASE WHEN c ? 'modelType' THEN c->>'modelType' ELSE 'video' END;
 plan:=CASE WHEN c->>'billingMode'='PER_SECOND' AND c->>'priceUnit'='SECOND' AND typ='video' THEN 'per_second'
            WHEN c->>'billingMode'='PER_REQUEST' AND c->>'priceUnit'='REQUEST' THEN
              CASE typ WHEN 'video' THEN 'per_video' WHEN 'image' THEN 'per_request' END END;
 IF curr<>'HAPPY_BEANS' OR (c->>'currency') IS DISTINCT FROM curr OR plan IS DISTINCT FROM n.billing
   OR (typ='image' AND NOT (c ? 'outputCount'))
   OR (c ? 'outputCount' AND (c->'outputCount') IS DISTINCT FROM to_jsonb(n.output_count))
   OR jsonb_typeof(c->'priceBeans') IS DISTINCT FROM 'number' OR c->'priceBeans'<='0'::jsonb
   OR (c ? 'resolutions' AND jsonb_typeof(c->'resolutions') IS DISTINCT FROM 'array')
   OR (c ? 'resolutionPrices' AND jsonb_typeof(c->'resolutionPrices') IS DISTINCT FROM 'object')
 THEN RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='currency, protocol, output count or public price'; END IF;
 prices:=c->'resolutionPrices';
 FOR tier IN SELECT * FROM jsonb_each(n.tiers) LOOP
   ref:=right(tier.key,11)='_with_video';
   res:=CASE WHEN ref THEN left(tier.key,-11) ELSE tier.key END;
   IF (CASE WHEN c ? 'resolutions' THEN c->'resolutions' ? res ELSE typ='image' AND res='base' END) IS NOT TRUE
     OR (ref AND (jsonb_typeof(c->'maxVideos') IS DISTINCT FROM 'number'
          OR (c->>'maxVideos') !~ '^[1-9][0-9]*$'))
   THEN RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='unsupported specification '||tier.key; END IF;
   -- 有按档价表时缺档不回退；无价表时只允许一种输出规格。
   ordinary:=CASE WHEN prices IS NOT NULL THEN prices->res
                  WHEN coalesce(jsonb_array_length(c->'resolutions'),1)=1 THEN c->'priceBeans' END;
   required_price:=ordinary;
   IF ref THEN
     IF n.upstream_model='SEEDANCE_25_PER_SECOND' THEN
       required_price:=prices->tier.key;
       IF plan<>'per_second' OR tier.value->>'input_basis' IS DISTINCT FROM 'ceil_each'
          OR (tier.value->'input_unit' >= required_price) IS NOT TRUE
       THEN RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='expected per-clip ceiling and reference price'; END IF;
     ELSE
       -- 非每段加收的参考视频只放行已经批准的包干语义。新型号必须先核对附加费。
       IF (plan='per_video' AND n.upstream_model IN
             ('SEEDANCE_26_V3','WAN_HAPPYWAN_45_PRIME','WAN_HAPPYWAN_V7','WAN_HAPPYWAN_V6'))
          OR (plan='per_second' AND n.upstream_model IN ('SEEDANCE_26_SECONDS','WAN_HAPPYWAN_SECONDS')) THEN
          IF tier.value ? 'input_unit' OR
             (prices ? tier.key AND prices->tier.key IS DISTINCT FROM ordinary)
          THEN RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='review changed reference price'; END IF;
       ELSE
          RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='unknown reference metering policy';
       END IF;
     END IF;
   END IF;
   IF jsonb_typeof(required_price) IS DISTINCT FROM 'number' OR required_price<='0'::jsonb
     OR (tier.value->'unit' >= required_price) IS NOT TRUE
   THEN RAISE EXCEPTION 'catalog tariff mismatch' USING DETAIL='missing or underpriced tier '||tier.key; END IF;
 END LOOP;
 RETURN NEW;
END $$;
CREATE TRIGGER verify_catalog_tariff AFTER INSERT ON provider_bindings
 FOR EACH ROW EXECUTE FUNCTION check_catalog_tariff();

-- 非负金额。预算整笔向上取整，账单整笔四舍五入。禁止浮点，也不先截断单位汇率。
CREATE FUNCTION native_to_mu(p_amount numeric,p_cost_mu bigint,p_units numeric,p_upper boolean)
RETURNS bigint LANGUAGE plpgsql IMMUTABLE STRICT SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE n numeric:=p_amount*p_cost_mu;
BEGIN
 IF p_amount<0 OR p_amount>=1e15 OR p_cost_mu<=0 OR p_units<=0 OR p_units>=1e15
   THEN RAISE EXCEPTION 'native amount out of range'; END IF;
 IF p_upper THEN RETURN (div(n,p_units)+(mod(n,p_units)>0)::int)::bigint; END IF;
 RETURN div(n*2+p_units,2*p_units)::bigint;
END $$;

-- 候选计算。视频时长按实际投递顺序输入。预览可用于排序，不能直接信任其金额。
CREATE FUNCTION preview_native(p_price uuid,p_params jsonb,p_video_ms bigint[] DEFAULT '{}')
RETURNS jsonb LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE t native_tariffs%ROWTYPE; r native_rates%ROWTYPE; tier text; l jsonb;
 d bigint; qty bigint:=1; counted numeric:=0; raw numeric; amount numeric; cap bigint;
BEGIN
 SELECT * INTO STRICT t FROM native_tariffs WHERE price_id=p_price;
 SELECT * INTO STRICT r FROM native_rates WHERE id=t.rate_id AND account_id=t.account_id;
 IF p_video_ms IS NULL OR jsonb_typeof(p_params) IS DISTINCT FROM 'object' OR
    (p_params ? 'resolution' AND coalesce(p_params->>'resolution','') !~ '^([0-9]+[kp]|[0-9]+x[0-9]+|base)$')
 THEN RAISE EXCEPTION 'invalid native input'; END IF;
 IF t.billing='per_request' THEN
   IF coalesce((p_params->>'count')::int,1)<>t.output_count OR cardinality(p_video_ms)>0
   THEN RAISE EXCEPTION 'native output count or media mismatch'; END IF;
 ELSIF coalesce(p_params->>'duration','') !~ '^[1-9][0-9]*$' THEN
   RAISE EXCEPTION 'fixed duration required for native video';
 ELSIF t.billing='per_second' THEN qty:=(p_params->>'duration')::bigint;
 END IF;
 tier:=coalesce(p_params->>'resolution','base')||CASE WHEN cardinality(p_video_ms)>0 THEN '_with_video' ELSE '' END;
 l:=t.tiers->tier;
 IF l IS NULL THEN RAISE EXCEPTION 'no approved native tier %',tier; END IF;
 FOREACH d IN ARRAY p_video_ms LOOP
    IF d IS NULL OR d<=0 THEN RAISE EXCEPTION 'verified input milliseconds required'; END IF;
    counted:=counted+CASE l->>'input_basis'
        WHEN 'ceil_each' THEN div(d::numeric+999,1000)*1000
        WHEN 'actual_total' THEN d ELSE 0 END;
 END LOOP;
 raw:=qty::numeric*(l->>'unit')::numeric+counted*0.001*coalesce((l->>'input_unit')::numeric,0);
 amount:=(div(raw,t.tick)+(mod(raw,t.tick)>0)::int)*t.tick;
 cap:=native_to_mu(amount,r.cost_mu,r.units,true);
 RETURN jsonb_build_object('price_id',p_price,'catalog_digest',t.catalog_digest,'rate_id',r.id,
   'currency',r.currency,'cost_mu',r.cost_mu,'units',r.units,'tier',tier,'rule',l,'billing',t.billing,
   'output_qty',qty,'output_count',t.output_count,'video_ms',p_video_ms,'input_ms',counted,
   'tick',t.tick,'raw_amount',raw,'amount',amount,'cap_mu',cap);
END $$;

CREATE FUNCTION native_attempt_quote(p_attempt uuid) RETURNS jsonb
LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE p uuid; params jsonb; ms bigint[]; op text; plan text;
BEGIN
 SELECT v.price_id,t.params,t.operation,n.billing INTO STRICT p,params,op,plan
   FROM attempts a JOIN route_versions v ON v.id=a.version_id JOIN tasks t ON t.id=a.task_id
    JOIN native_tariffs n ON n.price_id=v.price_id AND n.account_id=a.account_id WHERE a.id=p_attempt;
 IF (plan='per_request' AND op NOT IN ('image_generation','image_edit')) OR
    (plan<>'per_request' AND op<>'video') THEN RAISE EXCEPTION 'native operation mismatch'; END IF;
 SELECT coalesce(array_agg((ai.measured->>'duration_ms')::bigint ORDER BY ai.ordinal),'{}') INTO ms
   FROM attempt_inputs ai JOIN task_inputs i ON i.task_id=ai.task_id AND i.ordinal=ai.ordinal
   WHERE ai.attempt_id=p_attempt AND i.media_type='video';
 RETURN preview_native(p,params,ms);
END $$;

-- T2a 与资金池一起提交。针对原币合同保留整笔输入凭据，避免分项微元舍入叠加。
CREATE FUNCTION freeze_native_quote() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE q jsonb;
BEGIN
 IF EXISTS(SELECT FROM attempts a JOIN route_versions v ON v.id=a.version_id JOIN native_tariffs n ON n.price_id=v.price_id
             WHERE a.id=NEW.attempt_id) THEN
  q:=native_attempt_quote(NEW.attempt_id);
  IF NEW.cap_mu<>(q->>'cap_mu')::bigint THEN RAISE EXCEPTION 'native cap mismatch'; END IF;
  INSERT INTO native_quotes(attempt_id,account_id,price_id,detail,cap_mu)
    VALUES(NEW.attempt_id,NEW.account_id,(q->>'price_id')::uuid,q,NEW.cap_mu);
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER native_reserve AFTER INSERT ON funding_holds FOR EACH ROW EXECUTE FUNCTION freeze_native_quote();

-- 保持旧版 CNY 路径。原币版本在占位、授权、最终出口都复核计量快照。
CREATE OR REPLACE FUNCTION purchase_ceiling(p_attempt uuid,p_terms jsonb,p_params jsonb) RETURNS bigint
LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE base jsonb; amount numeric; stored jsonb;
BEGIN
 IF p_terms='{"billing":"native"}'::jsonb THEN
   SELECT detail INTO STRICT stored FROM native_quotes WHERE attempt_id=p_attempt;
   IF stored IS DISTINCT FROM native_attempt_quote(p_attempt) THEN RAISE EXCEPTION 'native snapshot mismatch'; END IF;
   RETURN (stored->>'cap_mu')::bigint;
 END IF;
 IF p_terms ? 'max_mu' THEN RETURN dispatch_cap(p_terms,p_params); END IF;
 base:=p_terms-ARRAY['input_video_mu','input_image_mu','input_audio_mu','input_step_ms'];
 SELECT coalesce(sum(x.amount_mu),0) INTO amount FROM buy_input_lines(p_attempt,p_terms) x;
 RETURN dispatch_cap(base,p_params)+amount::bigint;
END $$;

-- 任何原币采购的 CNY 事实必须有同事务、同来源、同版本的原币证据。
CREATE FUNCTION check_native_fact() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 IF EXISTS(SELECT FROM native_quotes WHERE attempt_id=NEW.attempt_id) AND NOT EXISTS(
   SELECT FROM native_facts f WHERE f.attempt_id=NEW.attempt_id AND f.account_id=NEW.account_id
    AND f.scope=NEW.scope AND f.kind=NEW.kind AND f.revision=NEW.revision
    AND f.source_ref=NEW.source_ref AND f.net_mu=NEW.target_mu)
 THEN RAISE EXCEPTION 'native evidence required'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER native_fact_guard BEFORE INSERT ON purchase_facts FOR EACH ROW EXECUTE FUNCTION check_native_fact();

CREATE FUNCTION record_native(p_attempt uuid,p_account uuid,p_kind text,p_debit numeric,p_refund numeric,
                              p_revision bigint,p_source text)
RETURNS bigint LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE s text; r native_rates%ROWTYPE; net bigint; orig native_facts%ROWTYPE;
 result bigint; fresh boolean; pool uuid;
BEGIN
 PERFORM 1 FROM tasks WHERE id=(SELECT task_id FROM attempts WHERE id=p_attempt) FOR UPDATE;
 SELECT provider_scope INTO s FROM attempts WHERE id=p_attempt AND account_id=p_account FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'foreign native account'; END IF;
 SELECT fx.* INTO STRICT r FROM native_quotes q JOIN native_tariffs t ON t.price_id=q.price_id
     JOIN native_rates fx ON fx.id=t.rate_id WHERE q.attempt_id=p_attempt AND q.account_id=p_account;
 net:=native_to_mu(p_debit-p_refund,r.cost_mu,r.units,false);
 INSERT INTO native_sources(provider_scope,kind,source_ref,attempt_id)
    VALUES(s,p_kind,p_source,p_attempt) ON CONFLICT DO NOTHING;
 IF NOT EXISTS(SELECT FROM native_sources WHERE provider_scope=s AND kind=p_kind AND source_ref=p_source
         AND attempt_id=p_attempt) THEN RAISE EXCEPTION 'supplier source already assigned'; END IF;
 INSERT INTO native_facts(attempt_id,account_id,provider_scope,kind,revision,source_ref,debit,refund,net_mu)
    VALUES(p_attempt,p_account,s,p_kind,p_revision,p_source,p_debit,p_refund,net) ON CONFLICT DO NOTHING;
 fresh:=FOUND;
 IF NOT fresh THEN
   SELECT * INTO STRICT orig FROM native_facts WHERE attempt_id=p_attempt AND kind=p_kind AND revision=p_revision;
   IF (orig.account_id,orig.source_ref,orig.debit,orig.refund,orig.net_mu)
        IS DISTINCT FROM (p_account,p_source,p_debit,p_refund,net)
   THEN RAISE EXCEPTION 'native revision conflict'; END IF;
 END IF;
 IF p_kind='bill' THEN result:=confirm_procurement(p_attempt,net,p_revision,p_source);
 ELSE result:=estimate_procurement(p_attempt,net,p_revision,p_source); END IF;
 -- 只看当前生效的凭据。小于一微元的原币超额也报警。暂停不释放未知采购预占。
 IF fresh AND EXISTS(
     SELECT FROM native_quotes q JOIN purchase_facts f USING(attempt_id)
      WHERE q.attempt_id=p_attempt AND f.kind=p_kind AND f.revision=p_revision AND f.applied
        AND p_debit-p_refund>(q.detail->>'amount')::numeric) THEN
   SELECT pool_id INTO STRICT pool FROM funding_holds WHERE attempt_id=p_attempt FOR UPDATE;
   UPDATE funding_pools SET paused=true WHERE id=pool;
   INSERT INTO outbox(aggregate_id,event_type,dedup_key,body)
   VALUES(p_attempt,'funding.native_overrun','funding.native_overrun:'||p_attempt||':'||p_kind||':'||p_revision,
      jsonb_build_object('pool_id',pool,'attempt_id',p_attempt,'kind',p_kind,'revision',p_revision));
 END IF;
 RETURN result;
END $$;

CREATE FUNCTION confirm_native(p_attempt uuid,p_account uuid,p_debit numeric,p_refund numeric,
                               p_revision bigint,p_source text)
RETURNS bigint LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT relay.record_native(p_attempt,p_account,'bill',p_debit,p_refund,p_revision,p_source);
$$;
CREATE FUNCTION estimate_native(p_attempt uuid,p_account uuid,p_amount numeric,p_revision bigint,p_source text)
RETURNS bigint LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
 SELECT relay.record_native(p_attempt,p_account,'estimate',p_amount,0,p_revision,p_source);
$$;

-- 对照原币预算、账单、折算及资金池。未入账为 NULL，已确认免费为 0。
CREATE VIEW native_reconciliation AS
 SELECT q.attempt_id,q.account_id,q.price_id,q.detail->>'currency' AS currency,q.detail->>'tier' AS tier,
        (q.detail->>'amount')::numeric AS limit_native,q.cap_mu,h.state AS funding_state,
        f.revision,f.source_ref,f.debit,f.refund,f.debit-f.refund AS net_native,f.net_mu,
        f.debit-f.refund>(q.detail->>'amount')::numeric AS over_native,
        f.net_mu>q.cap_mu AS over_mu
 FROM native_quotes q JOIN funding_holds h USING(attempt_id,account_id)
 LEFT JOIN native_facts f ON f.attempt_id=q.attempt_id AND f.kind='bill' AND f.revision=h.revision;

REVOKE ALL ON native_rates,native_tariffs,native_quotes,native_sources,native_facts,native_reconciliation FROM PUBLIC;
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA relay FROM PUBLIC;
COMMIT;
