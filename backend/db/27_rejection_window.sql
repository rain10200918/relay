-- Bounded per-model signals for new intake only. Keep the immutable
-- first-attempt evidence visible after its retry queue ticket is consumed.
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE INDEX attempts_recent_rejections
 ON attempts(model_id,finished_at DESC,id) INCLUDE(account_id,task_id)
 WHERE state='rejected' AND upstream_id IS NULL AND attempt_no=1;
COMMIT;
