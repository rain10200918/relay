-- 可重复运行的增量由 app_migrations 校验，兼容原有账本和签名数据。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
CREATE INDEX app_delivery_ready ON app_delivery(retry_at, attempt_id) WHERE done_at IS NULL;
CREATE INDEX outbox_accept_due ON outbox(due_at,event_id) WHERE published_at IS NULL AND event_type='task.accepted';
CREATE INDEX attempts_active_by_version ON attempts(version_id,next_poll_at,id)
 WHERE state IN ('unknown','accepted','running') AND upstream_id IS NOT NULL;
CREATE INDEX tasks_recent_completions ON tasks(tenant_id,terminal_at DESC) INCLUDE (id,status,created_at)
 WHERE status IN ('succeeded','failed');
COMMIT;
