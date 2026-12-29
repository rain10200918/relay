-- 20 · 星创一个上游账号对应一个 scope。每把 Key 独立绑定账户、报价和并发桶。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

-- dispatch_check_base 要求已获许可的占用不超出 max_active。下调至当前占用
-- 以下时先封住所有空位，随每次释放收缩上限，达到目标后退出排空状态。
ALTER TABLE quota_buckets ADD COLUMN drain_target int
 CHECK(drain_target IS NULL OR (kind='pool' AND drain_target>=0
   AND drain_target<occupied AND max_active=occupied));

CREATE FUNCTION drain_scope_bucket() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
BEGIN
 NEW.max_active:=greatest(OLD.drain_target,NEW.occupied);
 IF NEW.occupied<=OLD.drain_target THEN NEW.drain_target:=NULL; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER drain_scope BEFORE UPDATE OF occupied ON quota_buckets
 FOR EACH ROW WHEN (OLD.drain_target IS NOT NULL AND NEW.occupied<OLD.occupied)
 EXECUTE FUNCTION drain_scope_bucket();

CREATE FUNCTION set_scope_capacity(p_scope uuid,p_limit int) RETURNS void
 LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE previous int; bucket uuid;
BEGIN
 IF p_limit IS NULL OR p_limit<0 THEN RAISE EXCEPTION 'invalid scope capacity'; END IF;
 SELECT q.id,coalesce(q.drain_target,q.max_active) INTO STRICT bucket,previous
 FROM provider_scopes s JOIN quota_buckets q ON q.id=s.scope_bucket
 WHERE s.id=p_scope AND q.kind='pool' FOR NO KEY UPDATE OF q;
 IF previous=p_limit THEN RETURN; END IF;
 UPDATE quota_buckets SET max_active=greatest(occupied,p_limit),
    drain_target=CASE WHEN occupied>p_limit THEN p_limit END WHERE id=bucket;
 INSERT INTO audit_log(actor,action,entity,entity_id,changes,trace_id)
 VALUES(session_user,'set_capacity','provider_scope',p_scope,
    jsonb_build_object('previous',previous,'target',p_limit),gen_random_uuid()::text);
END $$;

-- 现有绑定不可变。新增绑定也不得将独立钱包挂到其他账号或 Key 上。
-- 三条配置路径对同一笔资金使用同一把行锁；此检查不进入派单热路径。
CREATE FUNCTION guard_provider_wallet() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE pool uuid; shared uuid;
BEGIN
 IF TG_TABLE_NAME='purchase_accounts' THEN
   pool:=NEW.pool_id;
 ELSIF TG_TABLE_NAME='provider_scopes' THEN
   pool:=NEW.shared_pool;
   IF pool IS NULL THEN RETURN NEW; END IF;
 ELSE
   SELECT pool_id INTO STRICT pool FROM purchase_accounts WHERE account_id=NEW.account_id;
   SELECT shared_pool INTO STRICT shared FROM provider_scopes WHERE id=NEW.scope_id;
   IF NEW.wallet_mode='shared' AND pool IS DISTINCT FROM shared THEN
     RAISE EXCEPTION 'wrong wallet pool';
   END IF;
 END IF;
 PERFORM 1 FROM funding_pools WHERE id=pool FOR NO KEY UPDATE;
 IF EXISTS(SELECT FROM purchase_accounts p JOIN provider_credentials c ON c.account_id=p.account_id
           WHERE p.pool_id=pool AND c.wallet_mode='dedicated')
 THEN RAISE EXCEPTION 'dedicated wallet already bound'; END IF;
 IF TG_TABLE_NAME='provider_credentials' THEN
   IF NEW.wallet_mode='dedicated' AND
      (EXISTS(SELECT FROM provider_scopes s WHERE s.shared_pool=pool) OR
       EXISTS(SELECT FROM purchase_accounts p WHERE p.pool_id=pool AND p.account_id<>NEW.account_id))
   THEN RAISE EXCEPTION 'dedicated wallet must be exclusive'; END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER protect_wallet BEFORE INSERT ON purchase_accounts
 FOR EACH ROW EXECUTE FUNCTION guard_provider_wallet();
CREATE TRIGGER protect_wallet BEFORE INSERT ON provider_scopes
 FOR EACH ROW EXECUTE FUNCTION guard_provider_wallet();
CREATE TRIGGER protect_wallet BEFORE INSERT ON provider_credentials
 FOR EACH ROW EXECUTE FUNCTION guard_provider_wallet();

ALTER TABLE provider_credentials ADD COLUMN template_id uuid,
 ADD FOREIGN KEY(template_id,scope_id) REFERENCES provider_credentials(id,scope_id);
CREATE TRIGGER credential_template_fixed BEFORE UPDATE OF template_id ON provider_credentials
 FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE INDEX provider_keys_by_scope ON provider_credentials(scope_id);
CREATE INDEX purchase_accounts_by_pool ON purchase_accounts(pool_id);
CREATE INDEX bound_versions_by_key ON provider_bindings(credential_id,version_id);

-- 只传密钥引用，真实凭证保存在数据库外。无显式模板时要求 scope 下唯一原始 Key。
-- 同名重试只返回原凭证，不加款、不重新启用被停用的路由、不覆盖新价格。
CREATE FUNCTION add_starcreate_key(p_scope uuid,p_alias text,p_secret_ref text,p_key_limit int,
 p_wallet_mode text DEFAULT 'shared',p_funds_mu bigint DEFAULT NULL,p_template uuid DEFAULT NULL)
RETURNS uuid LANGUAGE plpgsql SECURITY INVOKER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE
 sc provider_scopes%ROWTYPE; src provider_credentials%ROWTYPE; ch uuid; acct uuid;
 fund uuid; bucket uuid; cred uuid; buy uuid; rt uuid; ver uuid; fx uuid;
 existing record; item record; copied int:=0;
BEGIN
 IF p_alias IS NULL OR p_alias !~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$'
    OR p_secret_ref IS NULL OR length(p_secret_ref)>256
    OR p_secret_ref !~ '^(mock|vault|config)://[A-Za-z0-9_][A-Za-z0-9_./-]*$'
    OR p_key_limit IS NULL OR p_key_limit<1 OR p_wallet_mode IS NULL
    OR p_wallet_mode NOT IN ('shared','dedicated')
    OR (p_wallet_mode='shared' AND p_funds_mu IS NOT NULL)
    OR (p_wallet_mode='dedicated' AND (p_funds_mu IS NULL OR p_funds_mu<0))
 THEN RAISE EXCEPTION 'invalid StarCreate key configuration'; END IF;
 SELECT * INTO STRICT sc FROM provider_scopes WHERE id=p_scope AND provider_code='starcreate' FOR UPDATE;
 SELECT * INTO STRICT src FROM provider_credentials
 WHERE scope_id=p_scope AND CASE WHEN p_template IS NULL THEN template_id IS NULL ELSE id=p_template END;
 SELECT a.channel_id INTO STRICT ch FROM accounts a JOIN channels c ON c.id=a.channel_id
 WHERE a.id=src.account_id AND c.adapter='starcreate';
 SELECT a.secret_ref,c.id,c.template_id,c.wallet_mode,c.scope_id,q.max_active,p.pool_id,f.approved_mu
 INTO existing FROM accounts a LEFT JOIN provider_credentials c ON c.account_id=a.id
 LEFT JOIN quota_buckets q ON q.id=c.key_bucket LEFT JOIN purchase_accounts p ON p.account_id=a.id
 LEFT JOIN funding_pools f ON f.id=p.pool_id WHERE a.channel_id=ch AND a.alias=p_alias;
 IF FOUND THEN
   IF (existing.secret_ref,existing.template_id,existing.wallet_mode,existing.scope_id,existing.max_active)
       IS DISTINCT FROM (p_secret_ref,src.id,p_wallet_mode,p_scope,p_key_limit)
      OR (p_wallet_mode='shared' AND existing.pool_id IS DISTINCT FROM sc.shared_pool)
      OR (p_wallet_mode='dedicated' AND existing.approved_mu IS DISTINCT FROM p_funds_mu)
   THEN RAISE EXCEPTION 'conflicting StarCreate key configuration'; END IF;
   RETURN existing.id;
 END IF;
 IF EXISTS(SELECT FROM provider_credentials c JOIN accounts a ON a.id=c.account_id
           WHERE c.scope_id=p_scope AND a.secret_ref=p_secret_ref)
 THEN RAISE EXCEPTION 'duplicate StarCreate key reference'; END IF;
 INSERT INTO accounts(channel_id,alias,secret_ref) VALUES(ch,p_alias,p_secret_ref) RETURNING id INTO acct;
 INSERT INTO quota_buckets(code,kind,max_active)
 VALUES('key/'||acct,'account',p_key_limit) RETURNING id INTO bucket;
 IF p_wallet_mode='shared' THEN
   IF sc.shared_pool IS NULL THEN RAISE EXCEPTION 'scope has no shared wallet'; END IF;
   fund:=sc.shared_pool;
 ELSE
   INSERT INTO funding_pools(code,approved_mu) VALUES('wallet/'||acct,p_funds_mu) RETURNING id INTO fund;
 END IF;
 INSERT INTO purchase_accounts(account_id,pool_id) VALUES(acct,fund);
 INSERT INTO provider_credentials(scope_id,account_id,key_bucket,wallet_mode,template_id)
 VALUES(sc.id,acct,bucket,p_wallet_mode,src.id) RETURNING id INTO cred;

 -- 模板只复制当前已发布版本。目录、健康时间、审批、有效期和附加并发约束均不能放宽。
 FOR item IN
   SELECT r.model_id,r.lane,r.weight,r.policy,r.state,v.id AS original,v.upstream_model,v.endpoint,
     v.adapter_revision,v.features,v.price_id,v.evidence,v.namespace_key,b.catalog_id,b.read_window_s,
     b.replay_window_s,b.approval_ref,n.rate_id,h.breaker,h.observed_at,h.price_checked_at,h.resume_at,h.stats
   FROM routes r JOIN route_versions v ON v.id=r.current_version
   JOIN provider_bindings b ON b.version_id=v.id JOIN native_tariffs n ON n.price_id=v.price_id
   JOIN route_health h ON h.version_id=v.id
   WHERE r.account_id=src.account_id AND b.credential_id=src.id
   ORDER BY r.id FOR SHARE OF r
 LOOP
   INSERT INTO native_rates(account_id,currency,cost_mu,units,evidence_ref)
   SELECT acct,currency,cost_mu,units,evidence_ref FROM native_rates WHERE id=item.rate_id
   ON CONFLICT(account_id,evidence_ref) DO NOTHING;
   SELECT new_rate.id INTO STRICT fx FROM native_rates old_rate JOIN native_rates new_rate
     ON old_rate.evidence_ref=new_rate.evidence_ref AND new_rate.account_id=acct
   WHERE old_rate.id=item.rate_id;
   INSERT INTO price_versions(model_id,side,rule_code,revision,currency,terms,valid_from,valid_to,source)
   SELECT model_id,side,'key/'||cred||'/'||item.original,1,currency,terms,valid_from,valid_to,source
   FROM price_versions WHERE id=item.price_id RETURNING id INTO buy;
   INSERT INTO native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,output_count,tiers,tick)
   SELECT buy,acct,upstream_model,catalog_digest,fx,billing,output_count,tiers,tick
   FROM native_tariffs WHERE price_id=item.price_id;
   INSERT INTO routes(model_id,channel_id,account_id,lane,weight,policy)
   VALUES(item.model_id,ch,acct,item.lane,item.weight,item.policy) RETURNING id INTO rt;
   INSERT INTO route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,
                              features,price_id,evidence,namespace_key)
   VALUES(rt,item.model_id,1,item.upstream_model,item.endpoint,item.adapter_revision,
          item.features,buy,item.evidence,item.namespace_key) RETURNING id INTO ver;
   INSERT INTO provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,
                                 read_window_s,replay_window_s,approval_ref)
   VALUES(ver,cred,sc.id,item.catalog_id,item.upstream_model,
          item.read_window_s,item.replay_window_s,item.approval_ref);
   INSERT INTO route_limits(version_id,bucket_id)
   SELECT ver,CASE WHEN bucket_id=src.key_bucket THEN bucket ELSE bucket_id END
   FROM route_limits WHERE version_id=item.original;
   INSERT INTO route_health(version_id,breaker,observed_at,price_checked_at,resume_at,stats)
   VALUES(ver,item.breaker,item.observed_at,item.price_checked_at,item.resume_at,item.stats);
   UPDATE routes SET current_version=ver,state=item.state WHERE id=rt;
   copied:=copied+1;
 END LOOP;
 IF copied=0 THEN RAISE EXCEPTION 'template has no published routes'; END IF;
 INSERT INTO audit_log(actor,action,entity,entity_id,changes,trace_id)
 VALUES(session_user,'add_starcreate_key','provider_credential',cred,
   jsonb_build_object('scope',sc.id,'template',src.id,'alias',p_alias,'limit',p_key_limit,
                      'wallet_mode',p_wallet_mode,'pool',fund,'routes',copied),gen_random_uuid()::text);
 RETURN cred;
END $$;
REVOKE EXECUTE ON FUNCTION drain_scope_bucket(),guard_provider_wallet(),set_scope_capacity(uuid,int),
 add_starcreate_key(uuid,text,text,int,text,bigint,uuid) FROM PUBLIC;
COMMIT;
