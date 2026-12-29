-- Administrators are provisioned in the database. Keep UNIQUE(role,email)
-- and the tenant constraint, without a special first administrator.
BEGIN;
DROP INDEX relay.portal_bootstrap_admin;
COMMIT;
