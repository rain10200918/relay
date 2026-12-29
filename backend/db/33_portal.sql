-- Portal principals are never inferred from local/lab bindings.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;

CREATE TABLE portal_users (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 role text NOT NULL CHECK(role IN ('customer','admin')),
 tenant_id uuid UNIQUE REFERENCES tenants,
 email text NOT NULL CHECK(email=lower(email) AND length(email) BETWEEN 3 AND 254),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 60),
 password_hash bytea NOT NULL CHECK(octet_length(password_hash)=32),
 salt bytea NOT NULL CHECK(octet_length(salt)=16),
 recovery_hash bytea NOT NULL CHECK(octet_length(recovery_hash)=32),
 revision bigint NOT NULL DEFAULT 1,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(role,email), CHECK((role='customer')=(tenant_id IS NOT NULL))
);
CREATE UNIQUE INDEX portal_bootstrap_admin ON portal_users(role) WHERE role='admin';
CREATE TABLE portal_sessions (
 digest bytea PRIMARY KEY CHECK(octet_length(digest)=32),
 user_id uuid NOT NULL REFERENCES portal_users ON DELETE CASCADE,
 expires_at timestamptz NOT NULL
);
CREATE INDEX portal_sessions_user ON portal_sessions(user_id);
CREATE INDEX portal_sessions_expiry ON portal_sessions(expires_at);
CREATE TABLE portal_throttles (
 bucket bytea PRIMARY KEY, hits int NOT NULL, until_at timestamptz NOT NULL
);
CREATE INDEX portal_throttles_expiry ON portal_throttles(until_at);

ALTER TABLE api_keys
 ADD COLUMN name text CHECK(length(name) BETWEEN 1 AND 60),
 ADD COLUMN enabled boolean NOT NULL DEFAULT true,
 ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(),
 ADD COLUMN last_used_at timestamptz,
 ADD COLUMN requests bigint NOT NULL DEFAULT 0,
 ADD COLUMN usage_day date,
 ADD COLUMN today_requests bigint NOT NULL DEFAULT 0,
 ADD COLUMN daily_limit bigint NOT NULL DEFAULT 0 CHECK(daily_limit BETWEEN 0 AND 10000000),
 ADD COLUMN limit_mu bigint NOT NULL DEFAULT 0 CHECK(limit_mu BETWEEN 0 AND 1000000000000);
CREATE INDEX portal_key_list ON api_keys(tenant_id,created_at DESC) WHERE name IS NOT NULL AND revoked_at IS NULL;
CREATE INDEX portal_key_tasks ON tasks(key_id,tenant_id);
CREATE INDEX portal_user_spend ON holds(tenant_id) WHERE state='captured';
-- Admission already locks tenant and key. Include open holds in the budget so
-- parallel reservations cannot spend the same remaining amount twice.
CREATE FUNCTION portal_hold_budget() RETURNS trigger
 LANGUAGE plpgsql SET search_path=pg_catalog,relay AS $$
DECLARE k api_keys%ROWTYPE; reserved numeric;
BEGIN
 SELECT a.* INTO STRICT k FROM api_keys a JOIN tasks t
   ON t.key_id=a.id AND t.tenant_id=a.tenant_id
   WHERE t.id=NEW.task_id AND t.tenant_id=NEW.tenant_id FOR SHARE OF a;
 IF k.name IS NULL THEN RETURN NEW; END IF;
 IF NOT k.enabled OR k.revoked_at IS NOT NULL OR k.expires_at<=clock_timestamp()
    OR NOT ('tasks'=ANY(k.scopes)) THEN RAISE EXCEPTION 'invalid tenant key'; END IF;
 IF k.limit_mu>0 THEN
   SELECT coalesce(sum(CASE WHEN h.state='open' THEN h.amount_mu ELSE h.captured_mu-h.refunded_mu END),0)
    INTO reserved FROM holds h JOIN tasks t ON h.task_id=t.id AND h.tenant_id=t.tenant_id
    WHERE t.tenant_id=NEW.tenant_id AND t.key_id=k.id;
   IF reserved+NEW.amount_mu>k.limit_mu THEN RAISE EXCEPTION 'key budget exceeded'; END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER portal_hold_check BEFORE INSERT ON holds FOR EACH ROW EXECUTE FUNCTION portal_hold_budget();

ALTER TABLE wallet_entries
 DROP CONSTRAINT wallet_entries_check,
 DROP CONSTRAINT wallet_entries_check1,
 DROP CONSTRAINT wallet_entries_kind_check,
 ADD COLUMN reason text,
 ADD COLUMN actor_id uuid REFERENCES portal_users,
 ADD CONSTRAINT wallet_ledger_kind CHECK(kind IN ('credit','debit','hold','capture','release','refund')),
 ADD CONSTRAINT wallet_ledger_owner CHECK((kind IN ('credit','debit'))=(task_id IS NULL)),
 ADD CONSTRAINT wallet_ledger_delta CHECK(delta_available_mu+delta_held_mu=
    CASE WHEN kind IN ('credit','refund') THEN amount_mu WHEN kind IN ('capture','debit') THEN -amount_mu ELSE 0 END),
 ADD CONSTRAINT wallet_adjustment_actor CHECK((kind<>'debit' AND actor_id IS NULL) OR
    (kind IN ('credit','debit') AND actor_id IS NOT NULL AND reason IS NOT NULL
      AND length(reason) BETWEEN 1 AND 200 AND amount_mu>0 AND delta_held_mu=0));
COMMIT;
