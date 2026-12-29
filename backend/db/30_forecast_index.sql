-- The per-key history probe orders by timestamp AND attempt UUID before
-- LIMIT 128. Keep the existing prefix and predicate for poll_forecast.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE INDEX attempts_service_recent_ordered
 ON attempts(account_id,model_id,finished_at DESC,id DESC)
 INCLUDE (sent_at,state) WHERE state IN ('succeeded','failed') AND sent_at IS NOT NULL;
DROP INDEX relay.attempts_service_recent;
ALTER INDEX relay.attempts_service_recent_ordered RENAME TO attempts_service_recent;
COMMIT;
