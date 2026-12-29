package execution

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
)

func evidence(method string, res provider.Result) (string, error) {
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return "mock:" + method + ":" + scheduling.Digest(b), nil
}

// Only an explicit refusal before acceptance can move to a second outlet.
// A timeout, an HTTP 429 or a failure after acceptance keeps its original ID.
func safeDecline(res provider.Result) bool {
	return res.Status == "rejected" && res.ID == "" && res.Beans == "" && res.URL == "" && len(res.URLs) == 0 &&
		(res.Code == "INSUFFICIENT_BALANCE" || res.Code == "KEY_QUOTA_EXCEEDED")
}

// Serialized by the task lock. A duplicate receipt reuses the original decision,
// even if the alternative channel has changed in the meantime.
const declineDecision = `
select coalesce(e.retryable,case when a.state='submitting' and a.upstream_id is null
   and t.cancel_requested_at is null and t.terminal_at is null
   and least(t.deadline,t.queue_deadline)>clock_timestamp()
   and not exists(select from attempts other where other.task_id=t.id and other.id<>a.id and other.state<>'voided')
   then has_offer(t.model_id,t.params,(t.quote->>'hold_mu')::bigint,
       array(select (v.metadata->>'duration_ms')::bigint from task_inputs i
         join media_variants v on v.blob_id=i.blob_id and v.recipe_digest='original' and v.state='ready'
         where i.task_id=t.id and i.media_type='video' order by i.ordinal),ac.channel_id)
   else false end)
from attempts a join tasks t on t.id=a.task_id join accounts ac on ac.id=a.account_id
 left join dispatch_evidence e on e.attempt_id=a.id and e.event_key='submit'
where a.id=$1 for update of t`

func (r *Repository) RecordSubmit(ctx context.Context, attemptID string, res provider.Result) error {
	proof, err := evidence("post", res)
	if err != nil {
		return err
	}
	if res.ID == "" || (res.Status != "accepted" && res.Status != "running") {
		return r.persistSubmit(ctx, attemptID, res, proof, false)
	}
	first, cancel := context.WithTimeout(ctx, 4*time.Second)
	err = r.persistSubmit(first, attemptID, res, proof, false)
	cancel()
	if err == nil || ctx.Err() != nil || !transientReceiptFailure(err) {
		return err
	}
	// The original commit may have succeeded. Replay only its local,
	// immutable acknowledgement and never the provider request.
	retry, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	return r.persistSubmit(retry, attemptID, res, proof, true)
}

func transientReceiptFailure(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "40001", "40P01", "55P03", "57P01", "57P02", "57P03", "08003", "08006":
			return true
		}
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || pgconn.Timeout(err) || pgconn.SafeToRetry(err)
}

// Lock first, then take a new READ COMMITTED snapshot. A previous transaction
// that committed without replying must not emit a second event or move a poll.
func receivedSubmit(ctx context.Context, tx pgx.Tx, id string, res provider.Result, proof string) (bool, error) {
	var locked int
	if err := tx.QueryRow(ctx, `select 1 from tasks where id=(select task_id from attempts where id=$1) for update`, id).Scan(&locked); err != nil {
		return false, err
	}
	var same bool
	err := tx.QueryRow(ctx, `select outcome=$2 and evidence_ref=$3 and upstream_id is not distinct from $4::text and not retryable
		from dispatch_evidence where attempt_id=$1 and event_key='submit'`, id, res.Status, proof, res.ID).Scan(&same)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err == nil && !same {
		return false, errors.New("conflicting submit receipt")
	}
	return same, err
}

func (r *Repository) persistSubmit(ctx context.Context, attemptID string, res provider.Result, proof string, replay bool) error {
	var queued bool
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if replay {
			if exists, err := receivedSubmit(ctx, tx, attemptID, res, proof); err != nil || exists {
				return err
			}
		}
		var state string
		var retry bool
		if safeDecline(res) {
			if err := tx.QueryRow(ctx, declineDecision, attemptID).Scan(&retry); err != nil {
				return err
			}
			// In this simulator a balance refusal is definitive evidence of a
			// zero invoice. Release its purchase hold before converge_dispatch
			// decides if a retry is safe; customer funds remain on the same task.
			if retry {
				if _, err := tx.Exec(ctx, `select confirm_native(id,account_id,0,0,1,'mock-invoice-'||id) from attempts where id=$1`, attemptID); err != nil {
					return err
				}
			}
		}
		err := tx.QueryRow(ctx, `select converge_dispatch($1,'submit',$2,$3,nullif($4::text,''),$5)`,
			attemptID, res.Status, proof, res.ID, retry).Scan(&state)
		if err != nil {
			return err
		}
		if retry {
			tag, err := tx.Exec(ctx, `with queued as (
              select j.id,enqueue_fair('main',t.id,1,clock_timestamp())
              from jobs j join tasks t on t.id=j.task_id
              where j.dedup_key='retry:'||$1::text and j.done_at is null
              and t.status='queued' and t.stage='waiting_route' and t.cancel_requested_at is null
              and least(t.queue_deadline,t.deadline)>clock_timestamp())
              update jobs set done_at=clock_timestamp() where id in (select id from queued)`, attemptID)
			if err != nil {
				return err
			}
			queued = tag.RowsAffected() > 0
		}
		if res.Code != "RATE_LIMITED" && res.ID != "" && statemachine.NeedsPoll(state) {
			if err = r.advancePoll(ctx, tx, attemptID, true); err != nil {
				return err
			}
		}
		res.Status = state
		return r.record(ctx, tx, attemptID, "submit", res)
	})
	if err == nil && queued {
		// The sender already wakes dispatch immediately. Schedule a bounded
		// follow-up in case that wake races a peer holding the turn lock.
		r.recheckSoon()
	}
	return err
}

// All local side effects commit together with the task transition. A status by
// itself must not enqueue a transfer with no authenticated delivery URL.
func (r *Repository) record(ctx context.Context, tx pgx.Tx, id, stage string, res provider.Result) error {
	if _, err := tx.Exec(ctx, "insert into app_channel_events(attempt_id,stage,code) values($1,$2,$3)", id, stage, res.Status+"/"+res.Code); err != nil {
		return err
	}
	if stage == "submit" && res.Code == "RATE_LIMITED" {
		// A 429 on create is still ambiguous. Persist the account-wide
		// cooldown alongside the unknown attempt, never replay the POST.
		_, err := tx.Exec(ctx, `insert into poll_cooldowns as d(scope_id,blocked_until)
			select b.scope_id,clock_timestamp()+make_interval(secs=>$2::bigint)
			from attempts a join provider_bindings b on b.version_id=a.version_id where a.id=$1
			on conflict(scope_id) do update set blocked_until=greatest(d.blocked_until,excluded.blocked_until),
			updated_at=clock_timestamp()`, id, int64(statemachine.RetryDelay(res.RetryAfter)/time.Second))
		if err != nil {
			return err
		}
	}
	switch res.Status {
	case "unknown":
		if res.ID == "" {
			_, err := tx.Exec(ctx, `insert into exception_cases(task_id,attempt_id,reason,risk_mu,owner,next_at,deadline)
                select task_id,id,'no_provider_id',estimate_mu,'provider_ops',now(),now()+interval '15 minutes'
                from attempts where id=$1 on conflict do nothing`, id)
			return err
		}
	case "succeeded":
		if res.URL == "" {
			return errors.New("successful task missing artifact")
		}
		sealed := r.vault.Seal(nil, nil, []byte(res.URL), []byte("url/"+id))
		if _, err := tx.Exec(ctx, `insert into app_delivery(attempt_id,sealed_url) values($1,$2) on conflict do nothing`, id, sealed); err != nil {
			return err
		}
	}
	amount, refund, confirmed := statemachine.MockInvoice(res)
	// A provider's terminal state alone cannot establish its settled price.
	// On Pokoo even a failed generation can have a debit awaiting refund.
	if res.Beans == "" && (res.Status == "succeeded" || res.Status == "failed" || res.Status == "refunded") {
		var pokoo bool
		if err := tx.QueryRow(ctx, `select exists(select from attempts a join provider_bindings b on b.version_id=a.version_id
         join provider_scopes s on s.id=b.scope_id where a.id=$1 and s.provider_code='pokoo')`, id).Scan(&pokoo); err != nil {
			return err
		}
		if pokoo {
			_, err := tx.Exec(ctx, "select estimate_pokoo($1)", id)
			return err
		}
	}
	if !confirmed {
		return nil
	}
	_, err := tx.Exec(ctx, `select confirm_native(id,account_id,$2::text::numeric,$3::text::numeric,1,$4) from attempts where id=$1`,
		id, amount, refund, "mock-invoice-"+id)
	return err
}
