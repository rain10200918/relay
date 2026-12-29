-- PostgreSQL 18 基线。仅用于新建空库。schema 已存在时主动失败，不覆盖原对象。
BEGIN;
CREATE SCHEMA relay;
SET LOCAL search_path=relay,pg_catalog;
CREATE TABLE customer_groups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text UNIQUE NOT NULL,
 policy jsonb NOT NULL DEFAULT '{}'
);
CREATE TABLE tenants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text NOT NULL, group_id uuid REFERENCES customer_groups,
 enabled boolean NOT NULL DEFAULT true, weight int NOT NULL DEFAULT 1 CHECK(weight>0),
 max_outstanding int NOT NULL DEFAULT 100 CHECK(max_outstanding>0), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE api_keys (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL REFERENCES tenants,
 key_prefix text NOT NULL, key_digest bytea UNIQUE NOT NULL, scopes text[] NOT NULL, limits jsonb NOT NULL,
 expires_at timestamptz, revoked_at timestamptz, UNIQUE(tenant_id,id)
);
CREATE TABLE webhook_endpoints (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL REFERENCES tenants,
 url text NOT NULL CHECK(url LIKE 'https://%'), secret_ref text NOT NULL, verified_at timestamptz,
 enabled boolean NOT NULL DEFAULT false, UNIQUE(tenant_id,id)
);
CREATE TABLE models (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), code text UNIQUE NOT NULL,
 media text NOT NULL CHECK(media IN ('video','image')), capabilities jsonb NOT NULL, enabled boolean NOT NULL DEFAULT true
);
CREATE TABLE channels (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), code text UNIQUE NOT NULL, supplier text NOT NULL,
 adapter text NOT NULL, enabled boolean NOT NULL DEFAULT true, sync_policy jsonb NOT NULL DEFAULT '{}'
);
CREATE TABLE accounts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), channel_id uuid NOT NULL REFERENCES channels, alias text NOT NULL,
 secret_ref text NOT NULL, enabled boolean NOT NULL DEFAULT true, balance_mu bigint, balance_at timestamptz,
 UNIQUE(channel_id,alias), UNIQUE(channel_id,id)
);
-- 资源维度在发布时解析，多个渠道可引用同一真实上游池。
CREATE TABLE quota_buckets (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), code text NOT NULL UNIQUE,
 kind text NOT NULL CHECK(kind IN ('pool','channel','account','route','tenant','reserved')),
 max_active int NOT NULL CHECK(max_active>=0), occupied int NOT NULL DEFAULT 0 CHECK(occupied>=0),
 submit_rps numeric(12,3) CHECK(submit_rps>0), poll_rps numeric(12,3) CHECK(poll_rps>0)
);
CREATE TABLE routes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), model_id uuid NOT NULL REFERENCES models,
 channel_id uuid NOT NULL REFERENCES channels, account_id uuid NOT NULL, lane text NOT NULL,
 state text NOT NULL DEFAULT 'paused' CHECK(state IN ('active','paused','draining','quarantined')),
 current_version uuid, weight int NOT NULL DEFAULT 100 CHECK(weight>0), policy jsonb NOT NULL DEFAULT '{}',
 FOREIGN KEY(channel_id,account_id) REFERENCES accounts(channel_id,id),
 UNIQUE(model_id,account_id,lane), UNIQUE(id,model_id), CHECK(state<>'active' OR current_version IS NOT NULL)
);
CREATE INDEX routes_select ON routes(model_id,state) INCLUDE (current_version,weight);
-- 每个版本只增不改。terms 含单位、分段、精度、最低量、取量依据、失败计费约定。
CREATE TABLE price_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), model_id uuid NOT NULL REFERENCES models,
 side text NOT NULL CHECK(side IN ('sale','buy')), rule_code text NOT NULL, revision int NOT NULL CHECK(revision>0),
 currency text NOT NULL DEFAULT 'CNY' CHECK(currency='CNY'), terms jsonb NOT NULL CHECK(jsonb_typeof(terms)='object'),
 valid_from timestamptz NOT NULL, valid_to timestamptz, source text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(valid_to IS NULL OR valid_to>valid_from), UNIQUE(model_id,side,rule_code,revision), UNIQUE(id,model_id,side)
);
CREATE TABLE sales_bindings (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), model_id uuid NOT NULL, tenant_id uuid REFERENCES tenants,
 group_id uuid REFERENCES customer_groups, plan text NOT NULL DEFAULT 'standard', price_id uuid NOT NULL,
 side text GENERATED ALWAYS AS ('sale'::text) STORED, CHECK(num_nonnulls(tenant_id,group_id)<=1),
 FOREIGN KEY(price_id,model_id,side) REFERENCES price_versions(id,model_id,side),
 UNIQUE NULLS NOT DISTINCT(model_id,plan,tenant_id,group_id)
);
CREATE TABLE route_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), route_id uuid NOT NULL, model_id uuid NOT NULL, revision int NOT NULL CHECK(revision>0),
 upstream_model text NOT NULL, endpoint text NOT NULL CHECK(endpoint LIKE 'https://%'), adapter_revision text NOT NULL,
 features jsonb NOT NULL, price_id uuid NOT NULL, side text GENERATED ALWAYS AS ('buy'::text) STORED,
 published_at timestamptz NOT NULL DEFAULT now(), evidence jsonb NOT NULL DEFAULT '{}',
 FOREIGN KEY(route_id,model_id) REFERENCES routes(id,model_id),
 FOREIGN KEY(price_id,model_id,side) REFERENCES price_versions(id,model_id,side),
 UNIQUE(route_id,revision), UNIQUE(id,route_id), UNIQUE(id,model_id)
);
ALTER TABLE routes ADD FOREIGN KEY(current_version,id) REFERENCES route_versions(id,route_id);
CREATE TABLE route_limits (
 version_id uuid NOT NULL REFERENCES route_versions, bucket_id uuid NOT NULL REFERENCES quota_buckets,
 PRIMARY KEY(version_id,bucket_id)
);
CREATE TABLE route_health (
 version_id uuid PRIMARY KEY REFERENCES route_versions, breaker text NOT NULL CHECK(breaker IN ('closed','open','half_open')),
 observed_at timestamptz NOT NULL, price_checked_at timestamptz NOT NULL, resume_at timestamptz,
 stats jsonb NOT NULL
);
CREATE TABLE discoveries (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL REFERENCES accounts, kind text NOT NULL,
 observed_at timestamptz NOT NULL DEFAULT now(), complete boolean NOT NULL, digest text NOT NULL,
 redacted_diff jsonb NOT NULL, decision text NOT NULL DEFAULT 'pending', reviewer text, decided_at timestamptz
);
CREATE INDEX discovery_pending ON discoveries(observed_at) WHERE decision='pending';
CREATE TABLE audit_log (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, actor text NOT NULL, action text NOT NULL,
 entity text NOT NULL, entity_id uuid NOT NULL, changes jsonb NOT NULL, trace_id text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_entity ON audit_log(entity,entity_id,created_at DESC);

CREATE TABLE wallets (
 tenant_id uuid PRIMARY KEY REFERENCES tenants, currency text NOT NULL DEFAULT 'CNY' CHECK(currency='CNY'),
 available_mu bigint NOT NULL DEFAULT 0 CHECK(available_mu>=0), held_mu bigint NOT NULL DEFAULT 0 CHECK(held_mu>=0),
 seq bigint NOT NULL DEFAULT 0
);
CREATE TABLE tasks (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL REFERENCES tenants, key_id uuid NOT NULL,
 idem_key text NOT NULL CHECK(length(idem_key) BETWEEN 1 AND 128), request_digest text NOT NULL,
 model_id uuid NOT NULL REFERENCES models, operation text NOT NULL, route_class text NOT NULL DEFAULT 'standard'
 CHECK(route_class IN ('economy','standard','fast','dedicated')), params jsonb NOT NULL,
 input_ref text, webhook_id uuid, sale_id uuid NOT NULL, side text GENERATED ALWAYS AS ('sale'::text) STORED,
 quote jsonb NOT NULL, status text NOT NULL DEFAULT 'queued' CHECK(status IN
 ('queued','processing','confirming','transferring','succeeded','failed','canceled')),
 rev bigint NOT NULL DEFAULT 1, updated_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now(), deadline timestamptz NOT NULL,
 cancel_requested_at timestamptz, terminal_at timestamptz, error_code text,
 FOREIGN KEY(tenant_id,key_id) REFERENCES api_keys(tenant_id,id),
 FOREIGN KEY(tenant_id,webhook_id) REFERENCES webhook_endpoints(tenant_id,id),
 FOREIGN KEY(sale_id,model_id,side) REFERENCES price_versions(id,model_id,side),
 CHECK((status IN ('succeeded','failed','canceled'))=(terminal_at IS NOT NULL)),
 UNIQUE(tenant_id,idem_key), UNIQUE(tenant_id,id), UNIQUE(id,model_id)
);
CREATE INDEX tasks_history ON tasks(tenant_id,created_at DESC,id DESC);
CREATE INDEX tasks_deadline ON tasks(deadline) WHERE terminal_at IS NULL;
CREATE TABLE attempts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), task_id uuid NOT NULL, model_id uuid NOT NULL, attempt_no int NOT NULL CHECK(attempt_no>0),
 version_id uuid NOT NULL, submit_ref uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE, provider_scope text NOT NULL,
 upstream_id text, state text NOT NULL CHECK(state IN ('reserved','submitting','unknown','accepted','running',
 'rejected','succeeded','failed','canceled','voided')), estimate_mu bigint NOT NULL CHECK(estimate_mu>=0),
 decision jsonb NOT NULL, usage_data jsonb, next_poll_at timestamptz, sent_at timestamptz, finished_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(), FOREIGN KEY(task_id,model_id) REFERENCES tasks(id,model_id),
 FOREIGN KEY(version_id,model_id) REFERENCES route_versions(id,model_id),
 UNIQUE(task_id,attempt_no), UNIQUE(provider_scope,upstream_id), UNIQUE(task_id,id)
);
CREATE UNIQUE INDEX attempts_one_live ON attempts(task_id)
 WHERE state IN ('reserved','submitting','unknown','accepted','running','succeeded');
CREATE INDEX poll_due ON attempts(next_poll_at,id) WHERE state IN ('accepted','running','unknown','submitting');
CREATE TABLE reservations (
 attempt_id uuid NOT NULL REFERENCES attempts, bucket_id uuid NOT NULL REFERENCES quota_buckets,
 units int NOT NULL DEFAULT 1 CHECK(units>0), reserved_at timestamptz NOT NULL DEFAULT now(), released_at timestamptz,
 PRIMARY KEY(attempt_id,bucket_id)
);
CREATE INDEX reservations_open ON reservations(bucket_id) WHERE released_at IS NULL;
-- job 是短租约，可重复领取；reservation 是供应商实际占位，不能因 job 超时自动归还。
CREATE TABLE jobs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, task_id uuid NOT NULL REFERENCES tasks, attempt_id uuid,
 kind text NOT NULL, dedup_key text NOT NULL UNIQUE, due_at timestamptz NOT NULL,
 owner text, lease_until timestamptz, fence bigint NOT NULL DEFAULT 0, tries int NOT NULL DEFAULT 0,
 done_at timestamptz, last_error text, FOREIGN KEY(task_id,attempt_id) REFERENCES attempts(task_id,id)
);
CREATE INDEX jobs_due ON jobs(kind,due_at,id) WHERE done_at IS NULL;
CREATE TABLE outbox (
 event_id uuid PRIMARY KEY DEFAULT gen_random_uuid(), aggregate_id uuid NOT NULL, event_type text NOT NULL,
 dedup_key text NOT NULL UNIQUE, body jsonb NOT NULL, due_at timestamptz NOT NULL DEFAULT now(),
 published_at timestamptz, tries int NOT NULL DEFAULT 0
);
CREATE INDEX outbox_due ON outbox(due_at,event_id) WHERE published_at IS NULL;
CREATE TABLE inbox (
 consumer text NOT NULL, source_scope text NOT NULL, event_key text NOT NULL, payload_digest text NOT NULL,
 received_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(consumer,source_scope,event_key)
);
-- 先于提交响应到达的上游通知先入库，异步匹配。payload_ref 仅存加密存储引用。
CREATE TABLE provider_events (
 scope text NOT NULL, external_event text NOT NULL, upstream_id text, submit_ref uuid,
 payload_ref text NOT NULL, digest text NOT NULL, received_at timestamptz NOT NULL DEFAULT now(),
 attempt_id uuid REFERENCES attempts, processed_at timestamptz, PRIMARY KEY(scope,external_event)
);
CREATE INDEX events_unmatched ON provider_events(received_at) WHERE processed_at IS NULL;
CREATE TABLE webhook_deliveries (
 event_id uuid NOT NULL REFERENCES outbox, tenant_id uuid NOT NULL, endpoint_id uuid NOT NULL, task_id uuid NOT NULL,
 tries int NOT NULL DEFAULT 0, next_at timestamptz, delivered_at timestamptz, last_http int,
 FOREIGN KEY(tenant_id,endpoint_id) REFERENCES webhook_endpoints(tenant_id,id),
 FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id), PRIMARY KEY(event_id,endpoint_id)
);
CREATE INDEX webhook_due ON webhook_deliveries(next_at) WHERE delivered_at IS NULL;

CREATE TABLE holds (
 task_id uuid PRIMARY KEY, tenant_id uuid NOT NULL, amount_mu bigint NOT NULL CHECK(amount_mu>=0),
 state text NOT NULL DEFAULT 'open' CHECK(state IN ('open','captured','released')),
 captured_mu bigint NOT NULL DEFAULT 0 CHECK(captured_mu BETWEEN 0 AND amount_mu),
 refunded_mu bigint NOT NULL DEFAULT 0 CHECK(refunded_mu BETWEEN 0 AND captured_mu),
 closed_at timestamptz, FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id),
 CHECK((state='open')=(closed_at IS NULL)), CHECK(state='captured' OR captured_mu=0)
);
CREATE TABLE wallet_entries (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, tenant_id uuid NOT NULL REFERENCES wallets, task_id uuid,
 ref text NOT NULL, kind text NOT NULL CHECK(kind IN ('credit','hold','capture','release','refund')),
 amount_mu bigint NOT NULL CHECK(amount_mu>=0), delta_available_mu bigint NOT NULL, delta_held_mu bigint NOT NULL,
 after_available_mu bigint NOT NULL CHECK(after_available_mu>=0), after_held_mu bigint NOT NULL CHECK(after_held_mu>=0),
 seq bigint NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(tenant_id,ref), UNIQUE(tenant_id,seq),
 FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id), CHECK((kind='credit')=(task_id IS NULL)),
 CHECK(delta_available_mu+delta_held_mu=CASE WHEN kind IN ('credit','refund') THEN amount_mu WHEN kind='capture' THEN -amount_mu ELSE 0 END)
);
CREATE UNIQUE INDEX one_freeze ON wallet_entries(task_id) WHERE kind='hold';
CREATE UNIQUE INDEX one_close ON wallet_entries(task_id) WHERE kind IN ('capture','release');
CREATE INDEX wallet_task ON wallet_entries(task_id);
CREATE TABLE billing_lines (
 task_id uuid NOT NULL REFERENCES tasks, line_no int NOT NULL, price_id uuid NOT NULL REFERENCES price_versions,
 basis jsonb NOT NULL, quantity numeric(24,8) NOT NULL CHECK(quantity>=0), amount_mu bigint NOT NULL CHECK(amount_mu>=0),
 PRIMARY KEY(task_id,line_no)
);
CREATE TABLE purchase_entries (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, attempt_id uuid NOT NULL REFERENCES attempts,
 source_ref text NOT NULL, kind text NOT NULL CHECK(kind IN ('accrual','adjustment','reversal')),
 delta_mu bigint NOT NULL, evidence jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(attempt_id,source_ref)
);
CREATE TABLE reconciliations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL REFERENCES accounts,
 statement_ref text NOT NULL, attempt_id uuid REFERENCES attempts, billed_mu bigint NOT NULL, diff_mu bigint NOT NULL,
 state text NOT NULL CHECK(state IN ('unmatched','open','matched','resolved')), evidence_ref text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(account_id,statement_ref)
);
CREATE INDEX recon_open ON reconciliations(account_id,created_at) WHERE state IN ('unmatched','open');

CREATE TABLE storage_nodes (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), code text UNIQUE NOT NULL, driver text NOT NULL, endpoint text NOT NULL,
 bucket text NOT NULL, secret_ref text NOT NULL, enabled boolean NOT NULL DEFAULT true, policy jsonb NOT NULL
);
CREATE TABLE media_files (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL REFERENCES tenants, task_id uuid,
 node_id uuid NOT NULL REFERENCES storage_nodes, object_key text NOT NULL, purpose text NOT NULL CHECK(purpose IN ('input','output')),
 ordinal int NOT NULL DEFAULT 0 CHECK(ordinal>=0), state text NOT NULL CHECK(state IN ('pending','ready','failed','expired')),
 bytes bigint CHECK(bytes>=0), sha256 text, mime text, duration_ms bigint CHECK(duration_ms>=0), expires_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(), FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id),
 CHECK((purpose='output')=(task_id IS NOT NULL)), UNIQUE(node_id,object_key), UNIQUE(task_id,ordinal), UNIQUE(tenant_id,id)
);
CREATE INDEX files_expiry ON media_files(expires_at) WHERE state='ready';
CREATE TABLE upload_requests (
 tenant_id uuid NOT NULL, idem_key text NOT NULL CHECK(length(idem_key) BETWEEN 1 AND 128),
 request_digest text NOT NULL, file_id uuid NOT NULL UNIQUE, temp_key text NOT NULL, expected jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(tenant_id,idem_key),
 FOREIGN KEY(tenant_id,file_id) REFERENCES media_files(tenant_id,id)
);
CREATE TABLE task_inputs (
 tenant_id uuid NOT NULL, task_id uuid NOT NULL, file_id uuid NOT NULL, ordinal int NOT NULL,
 PRIMARY KEY(task_id,ordinal), FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id),
 FOREIGN KEY(tenant_id,file_id) REFERENCES media_files(tenant_id,id)
);
CREATE FUNCTION forbid_edit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'append only: %',TG_TABLE_NAME; END $$;
DO $$
DECLARE t text;
BEGIN
 FOREACH t IN ARRAY ARRAY['price_versions','route_versions','wallet_entries','purchase_entries','billing_lines','audit_log']
 LOOP
 EXECUTE format('CREATE TRIGGER no_edit BEFORE UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION forbid_edit()',t);
 END LOOP;
END $$;

-- v2.0 素材模块（已包含完整定义，新库不要另跑升级脚本）
SET LOCAL lock_timeout='4s';
CREATE TABLE media_blobs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL REFERENCES tenants,
 node_id uuid NOT NULL REFERENCES storage_nodes, object_key text NOT NULL, generation text NOT NULL,
 sha256 text NOT NULL CHECK(sha256 ~ '^[a-f0-9]{64}$'), bytes bigint NOT NULL CHECK(bytes>0),
 kind text NOT NULL CHECK(kind IN ('image','audio','video')), mime text NOT NULL, duration_ms bigint,
 width int, height int, metadata jsonb NOT NULL DEFAULT '{}', verified_at timestamptz NOT NULL DEFAULT now(),
 state text NOT NULL DEFAULT 'live' CHECK(state IN ('live','deleting','deleted')), scope_key text NOT NULL,
 UNIQUE(tenant_id,id), UNIQUE(node_id,object_key,generation),
 CHECK(kind='image' OR (duration_ms IS NOT NULL AND duration_ms>0)),
 CHECK(kind='audio' OR (width IS NOT NULL AND height IS NOT NULL AND width>0 AND height>0))
);
CREATE UNIQUE INDEX dedupe_blob ON media_blobs(tenant_id,scope_key,sha256,bytes) WHERE state='live';
ALTER TABLE media_files DROP CONSTRAINT media_files_state_check,
 ADD CONSTRAINT file_state_v2 CHECK(state IN ('pending','uploading','fetching','verifying','ready','failed','expired','deleting','deleted')),
 ADD COLUMN blob_id uuid, ADD COLUMN error_code text, ADD COLUMN deleted_at timestamptz,
 ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(),
 ADD FOREIGN KEY(tenant_id,blob_id) REFERENCES media_blobs(tenant_id,id), ADD UNIQUE(tenant_id,id,blob_id);
-- 新建库强制校验所有已确认的输入文件。
ALTER TABLE media_files ADD CONSTRAINT input_ready_verified
 CHECK(purpose<>'input' OR state<>'ready' OR blob_id IS NOT NULL);
CREATE INDEX file_by_blob ON media_files(tenant_id,blob_id) WHERE blob_id IS NOT NULL;
ALTER TABLE upload_requests ADD COLUMN ingest text NOT NULL DEFAULT 'direct'
 CHECK(ingest IN ('direct','multipart','import','inline')), ADD COLUMN source_secret_ref text,
 ADD COLUMN source_expires_at timestamptz, ADD COLUMN parent_task uuid,
 ADD COLUMN slot int CHECK(slot>=1), ADD FOREIGN KEY(tenant_id,parent_task) REFERENCES tasks(tenant_id,id),
 ADD UNIQUE(parent_task,slot), ADD CHECK((ingest='inline')=(parent_task IS NOT NULL) AND (parent_task IS NULL)=(slot IS NULL));
ALTER TABLE tasks ADD COLUMN stage text CHECK(stage IN ('preparing_inputs','waiting_route')),
 ADD COLUMN max_charge_mu bigint CHECK(max_charge_mu>=0), ADD COLUMN input_deadline timestamptz,
 ADD COLUMN input_count int NOT NULL DEFAULT 0 CHECK(input_count>=0);
CREATE INDEX input_deadlines ON tasks(input_deadline) WHERE stage='preparing_inputs' AND terminal_at IS NULL;

CREATE TABLE multipart_uploads (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL, file_id uuid NOT NULL UNIQUE,
 backend_ref text NOT NULL, part_size bigint NOT NULL CHECK(part_size>0),
 total_bytes bigint NOT NULL CHECK(total_bytes>0), part_count int NOT NULL CHECK(part_count>0),
 state text NOT NULL DEFAULT 'open' CHECK(state IN ('open','completing','completed','aborting','aborted','expired','failed')),
 manifest_digest text, expires_at timestamptz NOT NULL, rev bigint NOT NULL DEFAULT 1,
 FOREIGN KEY(tenant_id,file_id) REFERENCES media_files(tenant_id,id),
 CHECK(part_count=1+(total_bytes-1)/part_size), UNIQUE(tenant_id,id)
);
CREATE INDEX multipart_expiry ON multipart_uploads(expires_at) WHERE state='open';
CREATE TABLE multipart_parts (
 tenant_id uuid NOT NULL, upload_id uuid NOT NULL, part_number int NOT NULL CHECK(part_number>0),
 etag text NOT NULL CHECK(length(etag)>0), bytes bigint NOT NULL CHECK(bytes>0),
 checksum text, confirmed_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(upload_id,part_number), FOREIGN KEY(tenant_id,upload_id) REFERENCES multipart_uploads(tenant_id,id)
);
CREATE TABLE media_variants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL, blob_id uuid NOT NULL, recipe_digest text NOT NULL,
 node_id uuid NOT NULL REFERENCES storage_nodes, object_key text NOT NULL, generation text NOT NULL,
 metadata jsonb NOT NULL, verified_at timestamptz NOT NULL, expires_at timestamptz,
 state text NOT NULL DEFAULT 'ready' CHECK(state IN ('ready','expired','deleting','deleted')),
 FOREIGN KEY(tenant_id,blob_id) REFERENCES media_blobs(tenant_id,id),
 UNIQUE(tenant_id,id), UNIQUE(tenant_id,blob_id,id), UNIQUE(node_id,object_key,generation)
);
CREATE UNIQUE INDEX active_variant ON media_variants(tenant_id,blob_id,recipe_digest) WHERE state='ready';
-- original 也是一种 variant，复用同一不可变对象。禁止删除该别名时直接删除源对象。
CREATE TABLE provider_assets (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL, variant_id uuid NOT NULL,
 account_id uuid NOT NULL REFERENCES accounts, namespace_key text NOT NULL, remote_ref text,
 state text NOT NULL CHECK(state IN ('uploading','ready','unknown','expired','revoked','failed','deleted')),
 fence bigint NOT NULL DEFAULT 1, lease_until timestamptz, expires_at timestamptz NOT NULL, last_used_at timestamptz,
 FOREIGN KEY(tenant_id,variant_id) REFERENCES media_variants(tenant_id,id),
 UNIQUE(tenant_id,account_id,variant_id,id), CHECK(state<>'ready' OR nullif(remote_ref,'') IS NOT NULL)
);
CREATE UNIQUE INDEX provider_cache ON provider_assets(tenant_id,account_id,namespace_key,variant_id)
 WHERE state IN ('uploading','ready','unknown');
CREATE INDEX provider_expiry ON provider_assets(expires_at) WHERE state IN ('uploading','ready','unknown');
CREATE TABLE media_jobs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid NOT NULL, file_id uuid NOT NULL, task_id uuid,
 kind text NOT NULL CHECK(kind IN ('fetch','verify','finalize','convert','register','revoke','gc')),
 job_key text NOT NULL, data jsonb NOT NULL DEFAULT '{}', due_at timestamptz NOT NULL DEFAULT now(),
 owner text, lease_until timestamptz, fence bigint NOT NULL DEFAULT 0, tries int NOT NULL DEFAULT 0,
 finished_at timestamptz, error_code text, UNIQUE(tenant_id,job_key),
 FOREIGN KEY(tenant_id,file_id) REFERENCES media_files(tenant_id,id),
 FOREIGN KEY(tenant_id,task_id) REFERENCES tasks(tenant_id,id)
);
CREATE INDEX media_jobs_due ON media_jobs(kind,due_at,id) WHERE finished_at IS NULL;
CREATE INDEX media_jobs_file ON media_jobs(tenant_id,file_id) WHERE finished_at IS NULL;

ALTER TABLE task_inputs ADD COLUMN role text, ADD COLUMN media_type text, ADD COLUMN blob_id uuid,
 ADD COLUMN measured jsonb, ADD COLUMN released_at timestamptz,
 ADD FOREIGN KEY(tenant_id,file_id,blob_id) REFERENCES media_files(tenant_id,id,blob_id),
 ADD UNIQUE(tenant_id,task_id,ordinal,blob_id);
-- 历史空角色明确保留，禁止新建空角色。迁移期旧订单由旧协议只读查询。
ALTER TABLE task_inputs ADD CONSTRAINT input_roles_v2 CHECK(
 role IS NOT NULL AND media_type IS NOT NULL AND blob_id IS NOT NULL AND measured IS NOT NULL AND ordinal>=1 AND
 ((media_type='image' AND role IN ('first_frame','last_frame','reference_image','source_image','mask'))
 OR (media_type='video' AND role IN ('reference_video','source_video'))
 OR (media_type='audio' AND role='reference_audio')));
CREATE UNIQUE INDEX single_input ON task_inputs(task_id,role)
 WHERE role IN ('first_frame','last_frame','source_video','source_image','mask');
CREATE INDEX file_pins ON task_inputs(tenant_id,file_id) WHERE released_at IS NULL;
CREATE TABLE attempt_inputs (
 tenant_id uuid NOT NULL, task_id uuid NOT NULL, attempt_id uuid NOT NULL, ordinal int NOT NULL,
 blob_id uuid NOT NULL, variant_id uuid NOT NULL, account_id uuid NOT NULL REFERENCES accounts, asset_id uuid,
 transport text NOT NULL CHECK(transport IN ('url','base64','multipart','asset_id')),
 payload_label text NOT NULL, measured jsonb NOT NULL, PRIMARY KEY(attempt_id,ordinal),
 FOREIGN KEY(task_id,attempt_id) REFERENCES attempts(task_id,id),
 FOREIGN KEY(tenant_id,task_id,ordinal,blob_id) REFERENCES task_inputs(tenant_id,task_id,ordinal,blob_id),
 FOREIGN KEY(tenant_id,blob_id,variant_id) REFERENCES media_variants(tenant_id,blob_id,id),
 FOREIGN KEY(tenant_id,account_id,variant_id,asset_id) REFERENCES provider_assets(tenant_id,account_id,variant_id,id),
 CHECK((transport='asset_id')=(asset_id IS NOT NULL))
);
CREATE TABLE input_metering (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, task_id uuid NOT NULL, attempt_id uuid,
 price_id uuid NOT NULL REFERENCES price_versions, side text NOT NULL CHECK(side IN ('sale','buy')),
 component text NOT NULL, ordinals int[] NOT NULL CHECK(cardinality(ordinals)>0 AND 1<=ALL(ordinals)),
 measured jsonb NOT NULL, billable_qty bigint NOT NULL CHECK(billable_qty>=0), unit text NOT NULL CHECK(unit IN ('ms','item','byte','token')),
 amount_mu bigint NOT NULL CHECK(amount_mu>=0), created_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(task_id) REFERENCES tasks(id), FOREIGN KEY(task_id,attempt_id) REFERENCES attempts(task_id,id),
 CHECK((side='buy')=(attempt_id IS NOT NULL)), UNIQUE NULLS NOT DISTINCT(task_id,attempt_id,component)
);
-- 用于最终计量凭据，不是第二套收费流水。component 是含计费分组的稳定键。
CREATE FUNCTION freeze_blob() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF (to_jsonb(NEW)-'state') IS DISTINCT FROM (to_jsonb(OLD)-'state') THEN RAISE EXCEPTION 'immutable media'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER immutable_blob BEFORE UPDATE ON media_blobs FOR EACH ROW EXECUTE FUNCTION freeze_blob();
CREATE TRIGGER immutable_variant BEFORE UPDATE ON media_variants FOR EACH ROW EXECUTE FUNCTION freeze_blob();
CREATE FUNCTION check_part() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE u multipart_uploads%ROWTYPE;
BEGIN
 SELECT * INTO STRICT u FROM multipart_uploads WHERE id=NEW.upload_id AND tenant_id=NEW.tenant_id FOR UPDATE;
 IF u.state<>'open' OR u.expires_at<=clock_timestamp() OR NEW.part_number>u.part_count OR
  NEW.bytes<>(CASE WHEN NEW.part_number=u.part_count THEN u.total_bytes-u.part_size*(u.part_count-1) ELSE u.part_size END)
 THEN RAISE EXCEPTION 'invalid part or closed upload'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER part_shape BEFORE INSERT OR UPDATE ON multipart_parts FOR EACH ROW EXECUTE FUNCTION check_part();

CREATE FUNCTION pin_input() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE f media_files%ROWTYPE; b media_blobs%ROWTYPE; t tasks%ROWTYPE;
BEGIN
 SELECT * INTO STRICT t FROM tasks WHERE tenant_id=NEW.tenant_id AND id=NEW.task_id FOR UPDATE;
 IF t.status<>'queued' OR NEW.ordinal<1 OR NEW.ordinal>t.input_count OR NEW.released_at IS NOT NULL
 THEN RAISE EXCEPTION 'invalid input position or task'; END IF;
 SELECT * INTO f FROM media_files WHERE tenant_id=NEW.tenant_id AND id=NEW.file_id FOR UPDATE;
 IF NOT FOUND OR f.purpose<>'input' OR f.state<>'ready' OR f.blob_id IS NULL OR f.expires_at<=clock_timestamp()
 THEN RAISE EXCEPTION 'file unavailable'; END IF;
 SELECT * INTO STRICT b FROM media_blobs WHERE id=f.blob_id AND tenant_id=NEW.tenant_id FOR SHARE;
 IF b.state<>'live' OR b.kind<>NEW.media_type THEN RAISE EXCEPTION 'media kind mismatch or unavailable'; END IF;
 NEW.blob_id:=b.id;
 NEW.measured:=jsonb_build_object('bytes',b.bytes,'duration_ms',b.duration_ms,'width',b.width,
    'height',b.height,'sha256',b.sha256,'generation',b.generation,'mime',b.mime);
 RETURN NEW;
END $$;
CREATE FUNCTION guard_pinned_fields() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF (to_jsonb(NEW)-'released_at') IS DISTINCT FROM (to_jsonb(OLD)-'released_at') OR OLD.released_at IS NOT NULL
 THEN RAISE EXCEPTION 'input snapshot immutable'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER input_frozen BEFORE UPDATE ON task_inputs FOR EACH ROW EXECUTE FUNCTION guard_pinned_fields();
CREATE TRIGGER pinned_no_delete BEFORE DELETE ON task_inputs FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER input_pin BEFORE INSERT ON task_inputs FOR EACH ROW EXECUTE FUNCTION pin_input();
CREATE FUNCTION guard_file() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
BEGIN
 IF OLD.blob_id IS NOT NULL AND OLD.blob_id IS DISTINCT FROM NEW.blob_id
 THEN RAISE EXCEPTION 'file version immutable'; END IF;
 IF NEW.state IN ('deleting','deleted') AND EXISTS (
  SELECT 1 FROM task_inputs WHERE tenant_id=OLD.tenant_id AND file_id=OLD.id AND released_at IS NULL
 ) THEN RAISE EXCEPTION 'file in use'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER guard_file_pin BEFORE UPDATE ON media_files FOR EACH ROW EXECUTE FUNCTION guard_file();

CREATE FUNCTION verify_attempt_input() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE expected uuid;
BEGIN
 SELECT r.account_id INTO STRICT expected FROM attempts a JOIN route_versions rv ON rv.id=a.version_id
 JOIN routes r ON r.id=rv.route_id WHERE a.id=NEW.attempt_id AND a.task_id=NEW.task_id AND a.state='reserved' FOR SHARE OF a;
 IF NEW.account_id<>expected THEN RAISE EXCEPTION 'account mismatch'; END IF;
 SELECT v.metadata INTO NEW.measured FROM media_variants v WHERE v.id=NEW.variant_id AND v.tenant_id=NEW.tenant_id
  AND v.blob_id=NEW.blob_id AND v.state='ready' AND (v.expires_at IS NULL OR v.expires_at>clock_timestamp()) FOR SHARE;
 IF NOT FOUND THEN RAISE EXCEPTION 'variant unavailable'; END IF;
 IF NEW.asset_id IS NOT NULL THEN
  PERFORM 1 FROM provider_assets WHERE tenant_id=NEW.tenant_id AND id=NEW.asset_id AND account_id=NEW.account_id
    AND variant_id=NEW.variant_id AND state='ready' AND expires_at>clock_timestamp() FOR SHARE;
  IF NOT FOUND THEN RAISE EXCEPTION 'asset unavailable'; END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER valid_attempt_input BEFORE INSERT ON attempt_inputs FOR EACH ROW EXECUTE FUNCTION verify_attempt_input();
CREATE FUNCTION guard_submit() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE t tasks%ROWTYPE;
BEGIN
 IF NEW.state<>'submitting' THEN RETURN NEW; END IF;
 IF TG_OP='INSERT' OR OLD.state<>'reserved' THEN RAISE EXCEPTION 'require reserved first'; END IF;
 SELECT * INTO STRICT t FROM tasks WHERE id=NEW.task_id;
 IF t.status NOT IN ('processing','queued') OR t.stage='preparing_inputs' OR t.cancel_requested_at IS NOT NULL
 OR t.deadline<=clock_timestamp() OR t.input_count<>(SELECT count(*) FROM attempt_inputs WHERE attempt_id=NEW.id)
 OR EXISTS (SELECT 1 FROM task_inputs WHERE task_id=NEW.task_id AND released_at IS NOT NULL)
 THEN RAISE EXCEPTION 'inputs incomplete or task unavailable'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER send_ready BEFORE INSERT OR UPDATE OF state ON attempts FOR EACH ROW EXECUTE FUNCTION guard_submit();
CREATE FUNCTION verify_meter() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE p uuid;
BEGIN
 IF NEW.side='sale' THEN SELECT sale_id INTO p FROM tasks WHERE id=NEW.task_id;
 ELSE SELECT rv.price_id INTO p FROM attempts a JOIN route_versions rv ON rv.id=a.version_id
   WHERE a.id=NEW.attempt_id AND a.task_id=NEW.task_id; END IF;
 IF p IS DISTINCT FROM NEW.price_id OR EXISTS(SELECT 1 FROM unnest(NEW.ordinals) AS x(n)
  WHERE x.n IS NULL OR NOT EXISTS(SELECT 1 FROM task_inputs ti WHERE ti.task_id=NEW.task_id AND ti.ordinal=x.n))
 THEN RAISE EXCEPTION 'meter price or position mismatch'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER input_meter_rule BEFORE INSERT ON input_metering FOR EACH ROW EXECUTE FUNCTION verify_meter();
CREATE TRIGGER meter_log_only BEFORE UPDATE OR DELETE ON input_metering FOR EACH ROW EXECUTE FUNCTION forbid_edit();
CREATE TRIGGER attempt_input_log_only BEFORE UPDATE OR DELETE ON attempt_inputs FOR EACH ROW EXECUTE FUNCTION forbid_edit();
COMMIT;
