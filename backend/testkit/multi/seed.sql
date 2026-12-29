-- Local pressure-test data only. One transaction with admit.sql on a fresh init_local database.
-- multi_db sends no plaintext keys to PostgreSQL.
DO $fixture$
DECLARE
  lab jsonb := current_setting('relay.lab_config')::jsonb;
  tenant_cfg jsonb; site jsonb; first_row boolean := true;
  tenant uuid; station text; cap int; model uuid; channel uuid; acct uuid;
  scope_bucket_id uuid; key_bucket_id uuid; funds uuid; sc uuid; cred uuid; fx uuid;
  up text; tariff numeric; entry_json jsonb; cat uuid; dig text; buy uuid; rt uuid; ver uuid;
BEGIN
  IF (SELECT count(*) FROM tenants) <> 1 OR (SELECT count(*) FROM channels) <> 1
     OR (SELECT count(*) FROM api_keys) <> 1 OR EXISTS(SELECT FROM tasks)
     OR NOT EXISTS(SELECT FROM channels WHERE code='STC-01' AND adapter='starcreate')
     OR NOT EXISTS(SELECT FROM wallets WHERE available_mu=1000000000 AND held_mu=0)
     OR EXISTS(SELECT FROM quota_buckets WHERE occupied<>0)
  THEN RAISE EXCEPTION 'expected a fresh, idle simulator database'; END IF;

  FOR tenant_cfg IN SELECT value FROM jsonb_array_elements(lab->'tenants') LOOP
    IF first_row THEN
      SELECT tenant_id INTO STRICT tenant FROM api_keys
      WHERE key_prefix='local' AND key_digest=decode(tenant_cfg->>'digest','hex');
      UPDATE tenants SET name=tenant_cfg->>'name',max_outstanding=32 WHERE id=tenant;
      UPDATE fair_clients SET quantum=1 WHERE group_key='main' AND tenant_id=tenant;
      PERFORM credit_wallet(tenant,'lab-extra',9000000000);
      first_row:=false;
    ELSE
      INSERT INTO tenants(name,max_outstanding) VALUES(tenant_cfg->>'name',32) RETURNING id INTO tenant;
      INSERT INTO wallets(tenant_id) VALUES(tenant);
      INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
        VALUES(tenant,'lab-'||(tenant_cfg->>'name'),decode(tenant_cfg->>'digest','hex'),ARRAY['generate'],'{}');
      PERFORM credit_wallet(tenant,'lab-opening-'||tenant,10000000000);
      INSERT INTO fair_clients(group_key,tenant_id,quantum) VALUES('main',tenant,1);
    END IF;
  END LOOP;

  SELECT id INTO STRICT model FROM models WHERE code='seedance-2.6';
  FOR site IN SELECT value FROM jsonb_array_elements(lab->'stations') LOOP
    station:=site->>'code';
    cap:=(site->>'limit')::int;
    IF station='STC-01' THEN
      -- Keep the original reference, rates, approved gate and versioned routes intact.
      UPDATE quota_buckets SET max_active=cap WHERE code IN ('stc-key','stc-scope');
      UPDATE funding_pools SET approved_mu=10000000000 WHERE code='stc-funds';
      CONTINUE;
    END IF;
    INSERT INTO channels(code,supplier,adapter) VALUES(station,'星创模拟站 '||station,'starcreate')
      RETURNING id INTO channel;
    INSERT INTO accounts(channel_id,alias,secret_ref)
      VALUES(channel,'K-'||substr(station,5),'mock://isolated/'||station) RETURNING id INTO acct;
    INSERT INTO quota_buckets(code,kind,max_active) VALUES(lower(station)||'-scope','pool',cap)
      RETURNING id INTO scope_bucket_id;
    INSERT INTO quota_buckets(code,kind,max_active) VALUES(lower(station)||'-key','account',cap)
      RETURNING id INTO key_bucket_id;
    INSERT INTO funding_pools(code,approved_mu) VALUES(lower(station)||'-funds',10000000000)
      RETURNING id INTO funds;
    INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,funds);
    INSERT INTO provider_scopes(provider_code,external_ref,scope_bucket,shared_pool)
      VALUES('starcreate','local-'||station,scope_bucket_id,funds) RETURNING id INTO sc;
    INSERT INTO provider_credentials(scope_id,account_id,key_bucket)
      VALUES(sc,acct,key_bucket_id) RETURNING id INTO cred;
    INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
      VALUES(acct,'HAPPY_BEANS',1000000,100,'demo-100-beans-per-yuan') RETURNING id INTO fx;
    FOREACH up IN ARRAY ARRAY['SEEDANCE_26_SECONDS','SEEDANCE_26_V3'] LOOP
      SELECT entry INTO STRICT entry_json FROM app_catalog WHERE upstream_model=up;
      tariff:=(site->>CASE WHEN up='SEEDANCE_26_SECONDS' THEN 'second' ELSE 'fixed' END)::numeric;
      entry_json:=jsonb_set(entry_json,'{priceBeans}',to_jsonb(tariff));
      entry_json:=jsonb_set(entry_json,'{examplePriceBeans}',
        to_jsonb(tariff*CASE WHEN up='SEEDANCE_26_SECONDS' THEN 5 ELSE 1 END));
      entry_json:=jsonb_set(entry_json,'{resolutionPrices,720p}',to_jsonb(tariff));
      entry_json:=jsonb_set(entry_json,'{resolutionPrices,720p_with_video}',to_jsonb(tariff),false);
      dig:=encode(sha256(convert_to(entry_json::text,'UTF8')),'hex');
      INSERT INTO provider_catalog(scope_id,upstream_model,entry,catalog_digest,source_ref)
        VALUES(sc,up,entry_json,dig,'simulator/'||station) RETURNING id INTO cat;
      INSERT INTO provider_model_gate VALUES(sc,up,cat,'enabled',clock_timestamp(),now()+interval '30 minutes','lab');
      INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
        VALUES(model,'buy',station||'/'||up,1,'{"billing":"native"}',now(),'lab') RETURNING id INTO buy;
      INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers)
        VALUES(buy,acct,up,dig,fx,CASE WHEN up='SEEDANCE_26_SECONDS' THEN 'per_second' ELSE 'per_video' END,
          jsonb_build_object('720p',jsonb_build_object('unit',tariff),'720p_with_video',jsonb_build_object('unit',tariff)));
      INSERT INTO routes(model_id,channel_id,account_id,lane) VALUES(model,channel,acct,up) RETURNING id INTO rt;
      -- bind_provider validates protocol metadata. Go resolves the transport only via the loopback registry.
      INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
        VALUES(rt,model,1,up,'https://starcreateai.com/api/open/v1','star-1','{"read_window_s":7200}',buy,
          jsonb_build_object('catalog_digest',dig)) RETURNING id INTO ver;
      INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref)
        VALUES(ver,cred,sc,cat,up,7200,'lab');
      INSERT INTO route_limits VALUES(ver,scope_bucket_id),(ver,key_bucket_id);
      INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,stats)
        VALUES(ver,'closed',now(),now(),'{}');
      UPDATE routes SET state='active',current_version=ver WHERE id=rt;
    END LOOP;
  END LOOP;
END $fixture$;
