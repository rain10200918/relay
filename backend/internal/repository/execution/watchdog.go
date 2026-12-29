package execution

import (
	"context"
	"relay/internal/domain/scheduling"
)

// Called only while wiring workers, before dispatch and polling goroutines run.
func (r *Repository) BindWatcher(src scheduling.Source, live func() bool) {
	if r.watchers == nil {
		r.watchers = make(map[string]func() bool)
	}
	r.watchers[src.Credential] = live
}

// After an event transport failure, shorten only outstanding watchdog timers.
// A lost stream cannot bypass a retry delay or steal an active claim. If the
// process dies before this query, the original watchdog is still durable.
func (r *Repository) FallBack(ctx context.Context, src scheduling.Source) error {
	_, err := r.db.Exec(ctx, `with candidates as materialized (
        select a.id from attempts a join provider_bindings b on b.version_id=a.version_id
        join jobs j on j.attempt_id=a.id and j.kind='verify'
        where b.scope_id=$1 and b.credential_id=$2 and a.state in ('unknown','accepted','running')
          and j.done_at is null and j.last_error is null and j.owner is null
          and a.next_poll_at>now()+interval '15 seconds'
          and not exists(select from poll_cooldowns where scope_id=$1 and blocked_until>now())
        order by a.id for no key update of a skip locked
    ), rescheduled as (
        update attempts a set next_poll_at=now()+interval '12 seconds'
        from candidates c where a.id=c.id returning a.id,a.next_poll_at
    )
    update jobs j set due_at=c.next_poll_at from rescheduled c where j.attempt_id=c.id
        and j.kind='verify' and j.done_at is null and j.owner is null and j.last_error is null`,
		src.Scope, src.Credential)
	return err
}
