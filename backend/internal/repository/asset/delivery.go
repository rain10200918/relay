package asset

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"relay/internal/domain/media"
)

var errLeaseLost = errors.New("delivery lease expired or reassigned")

// Recovery can lag behind the deadline. Use the database clock for both
// discovery and claiming, then recheck at the lease update after selection.
const deliveryReady = `t.status='transferring' and t.deadline>statement_timestamp()
   and d.done_at is null and d.retry_at<=statement_timestamp()`

// ClaimDelivery leaves media I/O outside the transaction. Only a new claim
// advances tries. Heartbeats extend the deadline without changing the fence.
func (r *Repository) ClaimDelivery(ctx context.Context, ttl time.Duration) (*media.Delivery, error) {
	var job media.Delivery
	err := r.db.QueryRow(ctx, `with candidate as (
   select d.attempt_id,t.deadline from app_delivery d join attempts a on a.id=d.attempt_id join tasks t on t.id=a.task_id
   where t.tenant_id=$1 and `+deliveryReady+`
   order by d.retry_at limit 1 for update of d skip locked)
  update app_delivery d set tries=tries+1,retry_at=clock_timestamp()+make_interval(secs=>$2),last_error=null
  from candidate c,attempts a,models m where d.attempt_id=c.attempt_id and a.id=c.attempt_id and m.id=a.model_id
    and c.deadline>clock_timestamp()
  returning d.attempt_id::text,a.task_id::text,m.media,d.sealed_url,d.tries`, r.tenant, ttl.Seconds()).
		Scan(&job.AttemptID, &job.TaskID, &job.Kind, &job.EncryptedURL, &job.Lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// Re-check the original attempt -> task -> tenant binding on every mutation
// before extending a lease, writing an object receipt or charging a wallet.
const owned = ` where attempt_id=$1 and tries=$2 and done_at is null
                  and last_error is null and retry_at>clock_timestamp()
                  and exists (select 1 from attempts a join tasks t on t.id=a.task_id
                              where a.id=$1 and t.id=$3 and t.tenant_id=$4)`

func (r *Repository) RenewDelivery(ctx context.Context, job media.Delivery, ttl time.Duration) error {
	res, err := r.db.Exec(ctx, `update app_delivery set retry_at=clock_timestamp()+make_interval(secs=>$5)`+owned,
		job.AttemptID, job.Lease, job.TaskID, r.tenant, ttl.Seconds())
	if err == nil && res.RowsAffected() != 1 {
		return errLeaseLost
	}
	return err
}

func (r *Repository) RetryDelivery(ctx context.Context, job media.Delivery, delay time.Duration) error {
	_, err := r.db.Exec(ctx, `update app_delivery set retry_at=clock_timestamp()+make_interval(secs=>$5),last_error='transfer_failed'`+owned,
		job.AttemptID, job.Lease, job.TaskID, r.tenant, delay.Seconds())
	return err
}

// Deliver fences late workers before publishing a result or charging a wallet.
// All four updates commit together and a replay is harmless.
func (r *Repository) Deliver(ctx context.Context, job media.Delivery, m media.Meta) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		res, err := tx.Exec(ctx, `update app_delivery set done_at=clock_timestamp(),last_error=null`+owned,
			job.AttemptID, job.Lease, job.TaskID, r.tenant)
		if err != nil || res.RowsAffected() != 1 {
			return err
		}
		_, err = tx.Exec(ctx, `insert into media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms,expires_at)
   values($1,$2,$3,$4,'output',1,'ready',$5,$6,$7,nullif($8::bigint,0),now()+interval '7 days')`,
			r.tenant, job.TaskID, r.node, m.Key, m.Size, m.SHA, m.MIME, m.Duration)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "select settle_delivery($1,$2)", r.tenant, job.TaskID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "update jobs set done_at=now() where task_id=$1 and kind='transfer' and done_at is null", job.TaskID)
		return err
	})
}
