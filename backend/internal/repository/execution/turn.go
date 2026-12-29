package execution

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Local grace applies only to the current permit sequence. No worker sleeps
// while holding a lock. On a later wake the peer may already have progressed.
type turnRegistration struct {
	id         string
	rotating   bool
	mu         sync.Mutex
	sequence   int64
	graceUntil time.Time
}

func (w *turnRegistration) waited(sequence int64, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sequence != sequence || w.graceUntil.IsZero() {
		w.sequence = sequence
		w.graceUntil = now.Add(50 * time.Millisecond)
	}
	return !now.Before(w.graceUntil)
}

// RegisterWorker is called once during bootstrap, before dispatch loops start.
func (r *Repository) RegisterWorker(ctx context.Context, id string) error {
	// Only the dedicated capacity fixture installs the wider ID constraint.
	rotating := os.Getenv("RELAY_MULTI_LAB") == "1" && os.Getenv("RELAY_POLICY_DB") == "cap" && os.Getenv("CAP_WORKERS") == "4"
	if id != "worker1" && id != "worker2" && !(rotating && (id == "worker3" || id == "worker4")) {
		return errors.New("policy lab requires RELAY_WORKER_ID worker1 or worker2")
	}
	r.turns = &turnRegistration{id: id, rotating: rotating}
	return r.Heartbeat(ctx)
}

func (r *Repository) Heartbeat(ctx context.Context) error {
	_, err := r.db.Exec(ctx, `insert into dispatch_workers(worker_id,seen_at) values($1,clock_timestamp())
		on conflict(worker_id) do update set seen_at=clock_timestamp()`, r.turns.id)
	return err
}

type dispatchTurn uint8

const (
	noTurn dispatchTurn = iota
	anyTurn
	recoveryOnly
)

// The queue index is just a hint. Only a verified recovery ticket selected
// by pick_fair may use recoveryOnly, never a regular ticket. The normal turn
// still owns the same lock, grant sequence and bounded peer catch-up.
func (r *Repository) mayDispatch(ctx context.Context, tx pgx.Tx) (dispatchTurn, error) {
	w := r.turns
	if w == nil {
		return anyTurn, nil
	}
	var issued int64
	var preferPeer, recoveryDue bool
	const paired = `(case when lead > 0 then $1='worker1' when lead < 0 then $1='worker2'
		      else last_worker is not distinct from $1 end)
		and exists(select from dispatch_workers where worker_id<>$1
		           and seen_at>clock_timestamp()-interval '1 second')`
	// The next live ID follows the previous permit holder with wraparound.
	// This remains a hint under the same short grace and transaction lock.
	const rotating = `coalesce((select worker_id<>$1 from dispatch_workers
	    where seen_at>statement_timestamp()-interval '1 second'
	    order by (worker_id>coalesce(last_worker,'')) desc,worker_id limit 1),false)`
	preference := paired
	if w.rotating {
		preference = rotating
	}
	err := tx.QueryRow(ctx, `select issued,`+preference+`,
		exists(select from dispatch_queue where group_key='main' and failover and due_at<=now())
		from dispatch_turn where group_key='main'
		and exists(select from dispatch_queue where group_key='main' and due_at<=now())
		and exists(select from provider_scopes s join quota_buckets q on q.id=s.scope_bucket
		           where q.occupied<q.max_active)
		for no key update skip locked`, w.id).Scan(&issued, &preferPeer, &recoveryDue)
	if errors.Is(err, pgx.ErrNoRows) {
		return noTurn, nil
	}
	if err != nil {
		return noTurn, err
	}
	if !preferPeer || w.waited(issued, time.Now()) {
		return anyTurn, nil
	}
	if recoveryDue {
		return recoveryOnly, nil
	}
	return noTurn, nil
}

// The signed lead is bounded: after an outage we catch up at most two
// permits. Rolling back a permit also rolls back its accounting and turn.
func (r *Repository) didDispatch(ctx context.Context, tx pgx.Tx) error {
	if r.turns == nil {
		return nil
	}
	if r.turns.rotating {
		_, err := tx.Exec(ctx, `update dispatch_turn set issued=issued+1, last_worker=$1,
			lead=0 where group_key='main'`, r.turns.id)
		return err
	}
	_, err := tx.Exec(ctx, `update dispatch_turn set issued=issued+1, last_worker=$1,
		lead=greatest(-2,least(2,lead + case when $1='worker1' then 1 else -1 end))
		where group_key='main'`, r.turns.id)
	return err
}
