-- 仅在项目专用的数据库上读取账务快照。查账不会改写任何数据。
BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path=relay,pg_catalog;
select (select count(*) from wallet_drift) wallet,(select count(*) from funding_drift) funding,(select count(*) from quota_drift) quota,(select count(*) from admission_drift) admission,(select count(*) from stranded_work) stranded;
select status,count(*) total from tasks group by status; select available_mu,held_mu from wallets;select count(*) n,count(published_at) published from outbox where event_type='task.accepted';
select count(*) multi_attempt from (select task_id from attempts group by task_id having count(*)>1) x;
select count(*) multi_charge from (select task_id from wallet_entries where kind='capture' group by task_id having count(*)>1) x;
select code,occupied,max_active from quota_buckets;select kind,count(*) from jobs where done_at is null group by kind;select name,applied_at from app_migrations;
select count(*) as successful_without_capture from tasks t where status='succeeded'
  and not exists (select from wallet_entries e where e.task_id=t.id and e.kind='capture');
select count(*) as failure_with_capture from tasks t where status in ('failed','canceled')
  and exists (select from wallet_entries e where e.task_id=t.id and e.kind='capture');
select count(*) as undelivered from tasks t where status='succeeded'
  and not exists (select from media_files f where f.task_id=t.id and f.purpose='output' and f.state='ready');
select count(*) as pending_purchase from funding_holds where state='open';
select count(*) as pending_customer from holds where state='open';
COMMIT;
