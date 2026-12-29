BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE INDEX app_poll_by_time ON app_channel_events(at,attempt_id) WHERE stage='poll';
COMMIT;
