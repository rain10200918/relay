package execution

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lock the task before invoking each function. A dispatcher, cancel, poll or
// delivery already working on it wins and we revisit the row on the next pass.
// Never lock an attempt first or retain a wallet lock while picking a new task.
// The sender can die between consuming its single-use permit and recording
// an upstream ID. The polling worker cannot claim a verify job with no ID.
// Make the risk visible in the same transaction, including pre-upgrade orphans.
const recoverOne = `
with recovered as materialized (
    select picked.*,recover_dispatch(picked.id) as result
    from (
    select a.id,a.created_at,a.task_id,a.estimate_mu,a.upstream_id
    from attempts a join tasks t on t.id=a.task_id
    where (a.state in ('submitting','reserved') or
           (a.state='unknown' and a.upstream_id is null and not exists (
             select from exception_cases x where x.task_id=a.task_id and x.attempt_id=a.id and x.reason='no_provider_id')))
      and a.created_at<now()-interval '35 seconds'
      and ($1::timestamptz is null or (a.created_at,a.id)>($1,$2::uuid))
    order by a.created_at,a.id limit 1 for update of t skip locked
    ) picked
), opened as (
    insert into exception_cases(task_id,attempt_id,reason,risk_mu,owner,next_at,deadline)
    select task_id,id,'no_provider_id',estimate_mu,'provider_ops',now(),now()+interval '15 minutes'
    from recovered where result='unknown' and upstream_id is null
    on conflict do nothing
)
select created_at,id::text,result from recovered`

const expireOne = `
select picked.deadline,picked.id::text,close_unfulfilled(picked.tenant_id,picked.id,'failed','delivery_deadline')
from (
    select t.id,t.tenant_id,t.deadline from tasks t
    where t.terminal_at is null and (t.deadline<=now() or (t.status='queued' and t.queue_deadline<=now()))
      and not exists(select from attempts a where a.task_id=t.id and a.state='reserved')
      and ($1::timestamptz is null or (t.deadline,t.id)>($1,$2::uuid))
    order by t.deadline,t.id limit 1 for update of t skip locked
) picked`

const requeueOne = `
select picked.queue_deadline,picked.id::text,enqueue_fair('main',picked.id,1,now())
from (
    select t.id,t.queue_deadline from tasks t
    where t.status='queued' and t.stage='waiting_route' and t.cancel_requested_at is null
      and t.queue_deadline>now() and t.deadline>now()
      and not exists(select from dispatch_queue q where q.task_id=t.id)
      and ($1::timestamptz is null or (t.queue_deadline,t.id)>($1,$2::uuid))
    order by t.queue_deadline,t.id limit 1 for update of t skip locked
) picked`

type recoveryDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Each pool query runs in its own implicit transaction. The cursor prevents
// revisiting a still-valid permit within the same pass, including timestamp ties.
func recoverBatch(ctx context.Context, db recoveryDB, query string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var cursor *time.Time
	var id *string
	for range 50 {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := db.QueryRow(ctx, query, cursor, id).Scan(&cursor, &id, nil)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) RecoverDispatch(ctx context.Context) error {
	return recoverBatch(ctx, r.db, recoverOne)
}

func (r *Repository) ExpireOrders(ctx context.Context) error {
	if err := recoverBatch(ctx, r.db, expireOne); err != nil {
		return err
	}
	// A late receipt or interrupted transfer can outlive the customer order.
	// Never acquire delivery rows while holding task locks: Deliver takes the
	// opposite order. A single bounded statement can run on all replicas.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err := r.db.Exec(ctx, `with retired as (
		select d.attempt_id from app_delivery d join attempts a on a.id=d.attempt_id
		join tasks t on t.id=a.task_id
		where d.done_at is null and t.terminal_at is not null
		order by d.retry_at,d.attempt_id limit 50 for update of d skip locked
	)
	update app_delivery d set done_at=clock_timestamp(),last_error='order_closed'
	from retired where d.attempt_id=retired.attempt_id and d.done_at is null`)
	return err
}

func (r *Repository) RequeueWaiting(ctx context.Context) error {
	return recoverBatch(ctx, r.db, requeueOne)
}
