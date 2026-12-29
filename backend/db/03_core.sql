-- V3 业务约束。仅按 01..10 顺序初始化空库，不能用于带历史订单的升级。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
DO $$ BEGIN
 IF EXISTS(SELECT FROM tasks) OR EXISTS(SELECT FROM route_versions) THEN
    RAISE EXCEPTION 'V3 requires a fresh database. Migrate historical data separately';
 END IF;
END $$;
ALTER TABLE tenants ADD COLUMN outstanding bigint NOT NULL DEFAULT 0 CHECK(outstanding>=0);
ALTER TABLE tasks ADD COLUMN queue_deadline timestamptz, ADD COLUMN confirmation_due_at timestamptz,
 ADD UNIQUE(id,sale_id);
ALTER TABLE billing_lines ADD FOREIGN KEY(task_id,price_id) REFERENCES tasks(id,sale_id);
CREATE INDEX usage_visible ON wallet_entries(tenant_id,seq) INCLUDE (created_at,task_id,kind,amount_mu)
 WHERE kind IN ('capture','refund') AND amount_mu>0;
CREATE INDEX usage_period ON wallet_entries(tenant_id,created_at,id) INCLUDE(seq)
 WHERE kind IN ('capture','refund') AND amount_mu>0;

CREATE FUNCTION guard_task_v3() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF (NEW.tenant_id,NEW.key_id,NEW.model_id,NEW.sale_id,NEW.idem_key,NEW.request_digest,NEW.quote,
     NEW.max_charge_mu,NEW.route_class,NEW.operation,NEW.params,NEW.webhook_id,NEW.input_count)
 IS DISTINCT FROM (OLD.tenant_id,OLD.key_id,OLD.model_id,OLD.sale_id,OLD.idem_key,OLD.request_digest,
     OLD.quote,OLD.max_charge_mu,OLD.route_class,OLD.operation,OLD.params,OLD.webhook_id,OLD.input_count)
 THEN RAISE EXCEPTION 'order contract immutable'; END IF;
 IF OLD.terminal_at IS NOT NULL AND
  (NEW.status,NEW.terminal_at,NEW.error_code) IS DISTINCT FROM (OLD.status,OLD.terminal_at,OLD.error_code)
 THEN RAISE EXCEPTION 'terminal order immutable'; END IF;
 IF NEW.status<>'queued' THEN NEW.stage:=NULL; END IF;
 NEW.rev:=OLD.rev+1; NEW.updated_at:=clock_timestamp();
 RETURN NEW;
END $$;
CREATE TRIGGER tasks_guard_v3 BEFORE UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION guard_task_v3();
CREATE FUNCTION guard_cap_v3() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE lim bigint;
BEGIN
 SELECT max_charge_mu INTO STRICT lim FROM tasks WHERE id=NEW.task_id AND tenant_id=NEW.tenant_id FOR UPDATE;
 IF (lim IS NOT NULL AND NEW.amount_mu>lim) OR (TG_OP='UPDATE' AND
   (NEW.task_id,NEW.tenant_id,NEW.amount_mu) IS DISTINCT FROM (OLD.task_id,OLD.tenant_id,OLD.amount_mu))
 THEN RAISE EXCEPTION 'customer authorization exceeded or modified'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER authorize_hold BEFORE INSERT OR UPDATE OF amount_mu,tenant_id,task_id ON holds
 FOR EACH ROW EXECUTE FUNCTION guard_cap_v3();

-- 发布版本永久指向同一上游身份。密钥可沿原身份轮换。
ALTER TABLE route_versions ADD COLUMN account_id uuid NOT NULL REFERENCES accounts,
 ADD COLUMN namespace_key text NOT NULL DEFAULT 'default' CHECK(btrim(namespace_key)<>''),
 ADD UNIQUE(id,account_id);
ALTER TABLE attempts ADD COLUMN account_id uuid NOT NULL,
 ADD FOREIGN KEY(version_id,account_id) REFERENCES route_versions(id,account_id), ADD UNIQUE(id,account_id);
ALTER TABLE reconciliations ADD FOREIGN KEY(attempt_id,account_id) REFERENCES attempts(id,account_id);
CREATE FUNCTION snapshot_identity() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE expected uuid;
BEGIN
 IF TG_OP='UPDATE' THEN
  IF (OLD.id,OLD.task_id,OLD.model_id,OLD.attempt_no,OLD.version_id,OLD.provider_scope,OLD.account_id,
        OLD.submit_ref,OLD.estimate_mu) IS DISTINCT FROM
     (NEW.id,NEW.task_id,NEW.model_id,NEW.attempt_no,NEW.version_id,NEW.provider_scope,NEW.account_id,
        NEW.submit_ref,NEW.estimate_mu) OR (OLD.upstream_id IS NOT NULL AND OLD.upstream_id IS DISTINCT FROM NEW.upstream_id)
   THEN RAISE EXCEPTION 'purchase identity immutable'; END IF;
   RETURN NEW;
 END IF;
 IF TG_TABLE_NAME='route_versions' THEN
   SELECT account_id INTO STRICT expected FROM routes WHERE id=NEW.route_id FOR SHARE;
 ELSE
   SELECT account_id INTO STRICT expected FROM route_versions WHERE id=NEW.version_id;
 END IF;
 IF NEW.account_id IS NOT NULL AND NEW.account_id<>expected THEN RAISE EXCEPTION 'foreign account'; END IF;
 NEW.account_id:=expected; RETURN NEW;
END $$;
CREATE TRIGGER snapshot_route BEFORE INSERT ON route_versions FOR EACH ROW EXECUTE FUNCTION snapshot_identity();
CREATE TRIGGER snapshot_attempt BEFORE INSERT OR UPDATE ON attempts FOR EACH ROW EXECUTE FUNCTION snapshot_identity();
CREATE TABLE route_publications(
 version_id uuid PRIMARY KEY REFERENCES route_versions, first_active_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 bucket_ids uuid[] NOT NULL CHECK(cardinality(bucket_ids)>0)
);
CREATE TRIGGER seal_pub BEFORE UPDATE OR DELETE ON route_publications FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER immutable_route_identity BEFORE UPDATE OF model_id,channel_id,account_id,lane ON routes
 FOR EACH ROW WHEN ((OLD.model_id,OLD.channel_id,OLD.account_id,OLD.lane) IS DISTINCT FROM
 (NEW.model_id,NEW.channel_id,NEW.account_id,NEW.lane)) EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER immutable_account_owner BEFORE UPDATE OF channel_id ON accounts
 FOR EACH ROW WHEN (OLD.channel_id IS DISTINCT FROM NEW.channel_id) EXECUTE FUNCTION forbid_edit();
CREATE FUNCTION seal_route() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE buckets uuid[];
BEGIN
 IF NEW.state='active' THEN
   PERFORM 1 FROM route_versions WHERE id=NEW.current_version AND route_id=NEW.id AND account_id=NEW.account_id FOR UPDATE;
   IF NOT FOUND THEN RAISE EXCEPTION 'missing version for identity'; END IF;
   SELECT array_agg(bucket_id ORDER BY bucket_id) INTO buckets FROM route_limits WHERE version_id=NEW.current_version;
   IF buckets IS NULL THEN RAISE EXCEPTION 'route without buckets'; END IF;
   INSERT INTO route_publications(version_id,bucket_ids) VALUES(NEW.current_version,buckets)
      ON CONFLICT(version_id) DO NOTHING;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER publish_route BEFORE UPDATE OF current_version,state ON routes FOR EACH ROW EXECUTE FUNCTION seal_route();
CREATE FUNCTION guard_limits() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE v uuid;
BEGIN
 IF TG_OP='UPDATE' THEN RAISE EXCEPTION 'replace unpublished binding via delete and insert'; END IF;
 IF TG_OP='DELETE' THEN v:=OLD.version_id; ELSE v:=NEW.version_id; END IF;
 PERFORM 1 FROM route_versions WHERE id=v FOR UPDATE;
 IF EXISTS(SELECT FROM route_publications WHERE version_id=v) THEN RAISE EXCEPTION 'published buckets frozen'; END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER limits_sealed BEFORE INSERT OR UPDATE OR DELETE ON route_limits FOR EACH ROW EXECUTE FUNCTION guard_limits();

-- 仅绑定相同账号、工作区、变体和租户的登记，临近发送还要复验。
CREATE FUNCTION check_namespace() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF NEW.asset_id IS NOT NULL AND NOT EXISTS(
   SELECT 1 FROM attempts a JOIN route_versions v ON v.id=a.version_id
     JOIN provider_assets p ON p.id=NEW.asset_id AND p.tenant_id=NEW.tenant_id
      AND p.account_id=v.account_id AND p.namespace_key=v.namespace_key AND p.variant_id=NEW.variant_id
   WHERE a.id=NEW.attempt_id AND a.account_id=NEW.account_id FOR SHARE OF p)
 THEN RAISE EXCEPTION 'provider workspace mismatch'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER workspace_guard BEFORE INSERT ON attempt_inputs FOR EACH ROW EXECUTE FUNCTION check_namespace();
CREATE TRIGGER asset_identity BEFORE UPDATE OF tenant_id,account_id,variant_id,namespace_key ON provider_assets
 FOR EACH ROW WHEN ((OLD.tenant_id,OLD.account_id,OLD.variant_id,OLD.namespace_key) IS DISTINCT FROM
 (NEW.tenant_id,NEW.account_id,NEW.variant_id,NEW.namespace_key)) EXECUTE FUNCTION forbid_edit();

-- 同一物理对象的别名、派生版本与回收串行。进入 deleting 后不得新增可读引用。
CREATE FUNCTION require_live_blob() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF NEW.blob_id IS NOT NULL AND NEW.state NOT IN ('deleted','deleting') THEN
   PERFORM 1 FROM media_blobs WHERE tenant_id=NEW.tenant_id AND id=NEW.blob_id AND state='live' FOR SHARE;
   IF NOT FOUND THEN RAISE EXCEPTION 'blob is not live'; END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER alias_live BEFORE INSERT OR UPDATE OF blob_id,state ON media_files
 FOR EACH ROW EXECUTE FUNCTION require_live_blob();
CREATE TRIGGER variant_live BEFORE INSERT OR UPDATE OF state ON media_variants
 FOR EACH ROW EXECUTE FUNCTION require_live_blob();
CREATE FUNCTION guard_gc() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF NEW.state=OLD.state THEN RETURN NEW; END IF;
 IF OLD.state='deleting' AND NEW.state='deleted' THEN RETURN NEW; END IF;
 IF OLD.state<>'live' OR NEW.state<>'deleting' THEN RAISE EXCEPTION 'invalid gc transition'; END IF;
 IF EXISTS(SELECT FROM media_files WHERE blob_id=OLD.id AND state<>'deleted') OR
    EXISTS(SELECT FROM task_inputs WHERE blob_id=OLD.id AND released_at IS NULL) OR
    EXISTS(SELECT FROM media_variants WHERE blob_id=OLD.id AND state<>'deleted') OR
    EXISTS(SELECT FROM media_jobs j JOIN media_files f ON j.file_id=f.id
      WHERE f.blob_id=OLD.id AND j.finished_at IS NULL AND j.kind<>'gc')
 THEN RAISE EXCEPTION 'blob has references'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER gc_fence BEFORE UPDATE OF state ON media_blobs FOR EACH ROW EXECUTE FUNCTION guard_gc();
CREATE INDEX blob_alias_gc ON media_files(blob_id) WHERE state<>'deleted';
CREATE INDEX variant_gc ON media_variants(blob_id) WHERE state<>'deleted';
CREATE INDEX blob_pins_gc ON task_inputs(blob_id) WHERE released_at IS NULL;

-- 跨租户投递额外关联 outbox 聚合对象与获准回调地址。
ALTER TABLE outbox ADD UNIQUE(event_id,aggregate_id);
ALTER TABLE webhook_deliveries ADD FOREIGN KEY(event_id,task_id) REFERENCES outbox(event_id,aggregate_id);
ALTER TABLE tasks ADD UNIQUE(tenant_id,id,webhook_id);
ALTER TABLE webhook_deliveries ADD FOREIGN KEY(tenant_id,task_id,endpoint_id) REFERENCES tasks(tenant_id,id,webhook_id);
COMMIT;
