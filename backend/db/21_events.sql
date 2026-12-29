-- 21 · 最终就绪事件仅是查单提示。每次尝试已有唯一的 verify 任务，
-- 用其持久化去重，断线重放、重复推送和多个 Worker 竞争共享同一标记。
BEGIN;
SET LOCAL search_path=relay,pg_catalog;
ALTER TABLE jobs ADD COLUMN ready_notified_at timestamptz;

CREATE FUNCTION notify_ready(p_scope uuid,p_credential uuid,p_upstream text)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,relay,pg_temp AS $$
DECLARE aid uuid; jid bigint; ts timestamptz; ready_at timestamptz;
BEGIN
 IF p_scope IS NULL OR p_credential IS NULL OR p_upstream IS NULL
    OR p_upstream !~ '^[A-Za-z0-9_-]{1,128}$' THEN RETURN false; END IF;

 -- 通过唯一索引 (provider_scope, upstream_id) 定位。和 finish_poll 相同的锁顺序，
 -- 任一行正忙即退出，不等待，不阻塞正在执行的回执或撤销操作。
 SELECT a.id INTO aid FROM attempts a
 JOIN tasks t ON t.id=a.task_id
 JOIN provider_bindings b ON b.version_id=a.version_id
 JOIN provider_credentials c ON c.id=b.credential_id AND c.scope_id=b.scope_id
 JOIN accounts ac ON ac.id=c.account_id AND ac.id=a.account_id
 WHERE a.provider_scope='provider/'||p_scope AND a.upstream_id=p_upstream
   AND b.scope_id=p_scope AND b.credential_id=p_credential AND c.enabled AND ac.enabled
   AND t.terminal_at IS NULL
 FOR NO KEY UPDATE OF t SKIP LOCKED;
 IF NOT FOUND THEN RETURN false; END IF;
 PERFORM 1 FROM attempts WHERE id=aid AND upstream_id=p_upstream
   AND state IN ('unknown','accepted','running') AND sent_at IS NOT NULL
   AND finished_at IS NULL AND next_poll_at IS NOT NULL FOR NO KEY UPDATE SKIP LOCKED;
 IF NOT FOUND THEN RETURN false; END IF;
 PERFORM 1 FROM dispatch_tickets WHERE attempt_id=aid AND consumed_at IS NOT NULL
   AND revoked_at IS NULL FOR NO KEY UPDATE SKIP LOCKED;
 IF NOT FOUND THEN RETURN false; END IF;

 ts:=clock_timestamp();
 SELECT id INTO jid FROM jobs WHERE attempt_id=aid AND dedup_key='verify:'||aid
   AND kind='verify' AND done_at IS NULL AND ready_notified_at IS NULL
   AND (lease_until IS NULL OR lease_until<=ts)
   AND (last_error IS NULL OR due_at<=ts)
   AND NOT EXISTS(SELECT FROM poll_cooldowns WHERE scope_id=p_scope AND blocked_until>ts)
 FOR NO KEY UPDATE SKIP LOCKED;
 IF NOT FOUND THEN RETURN false; END IF;

 -- 保留已到期任务的顺序。查单间隔从上次 GET 回执算起，实际出站仍需
 -- claim_poll 的租约与冷却校验、Redis Take 的账户/Key/任务四重限流。
 SELECT greatest(ts,max(at)+interval '5 seconds') INTO ready_at
 FROM app_channel_events WHERE attempt_id=aid AND stage='poll';
 UPDATE attempts SET next_poll_at=least(next_poll_at,ready_at) WHERE id=aid;
 UPDATE jobs SET due_at=least(due_at,ready_at),ready_notified_at=ts WHERE id=jid;
 RETURN true;
END $$;
REVOKE EXECUTE ON FUNCTION notify_ready(uuid,uuid,text) FROM PUBLIC;
COMMIT;
