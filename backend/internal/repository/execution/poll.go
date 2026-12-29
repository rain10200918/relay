package execution

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
)

// The original simulator keeps its 1s/5s cycle. Adaptive polling learns from
// the same account and model, never from the tenant's queue or transfer time.
func (r *Repository) advancePoll(ctx context.Context, tx pgx.Tx, id string, first bool) error {
	seconds := int64(5)
	if first {
		seconds = 1
	}
	if r.adaptive {
		var elapsed int64
		var activeKey, activeScope int
		var f scheduling.Forecast
		err := tx.QueryRow(ctx, `select f.p50,f.p90,f.p95,f.samples,
			greatest(0,floor(extract(epoch from clock_timestamp()-a.sent_at))::bigint),
			k.occupied,q.occupied
			from attempts a join provider_bindings b on b.version_id=a.version_id
			join provider_credentials c on c.id=b.credential_id
			join provider_scopes s on s.id=b.scope_id
			join quota_buckets k on k.id=c.key_bucket
			join quota_buckets q on q.id=s.scope_bucket
			cross join lateral poll_forecast(b.scope_id,a.model_id) f where a.id=$1`, id).
			Scan(&f.P50, &f.P90, &f.P95, &f.Samples, &elapsed, &activeKey, &activeScope)
		if err != nil {
			return err
		}
		if first {
			seconds = max(1, f.NextWithPressure(0, activeKey, activeScope)-elapsed)
		} else {
			seconds = f.NextWithPressure(max(1, elapsed), activeKey, activeScope)
		}
	}
	// A live event feed replaces regular status polling with a watchdog.
	// Never extend provider backoffs or apply this to unrelated credentials.
	if len(r.watchers) > 0 {
		var key string
		if err := tx.QueryRow(ctx, `select b.credential_id::text from attempts a join provider_bindings b on b.version_id=a.version_id where a.id=$1`, id).Scan(&key); err != nil {
			return err
		}
		if ready := r.watchers[key]; ready != nil && ready() {
			seconds = 60
		}
	}
	_, err := tx.Exec(ctx, `with next_poll as (
            update attempts set next_poll_at=clock_timestamp()+make_interval(secs=>$2::bigint)
            where id=$1 returning id,next_poll_at
        )
        update jobs j set due_at=a.next_poll_at from next_poll a
        where j.attempt_id=a.id and j.kind='verify' and j.done_at is null`, id, seconds)
	return err
}

func (r *Repository) ClaimPoll(ctx context.Context, scope string) (scheduling.Poll, error) {
	return r.claimPoll(ctx, scope, "")
}

func (r *Repository) ClaimBoundPoll(ctx context.Context, scope, credential string) (scheduling.Poll, error) {
	if credential == "" {
		return scheduling.Poll{}, errors.New("missing poll credential")
	}
	return r.claimPoll(ctx, scope, credential)
}

func (r *Repository) claimPoll(ctx context.Context, scope, credential string) (scheduling.Poll, error) {
	job := scheduling.Poll{Scope: scope, Owner: uuid.NewString()}
	claim := "claim_poll(ready.scope,$2)"
	args := []any{job.Scope, job.Owner}
	if credential != "" {
		claim = "claim_poll(ready.scope,$2,$3::uuid)"
		args = append(args, credential)
	}
	err := r.db.QueryRow(ctx, `
        select q.attempt_id::text,q.credential_id::text,q.upstream_id,q.fence,m.media,v.upstream_model
        from (
            -- claim_poll locks and returns at most one job. Expose that bound
            -- before joining the growing attempts table (default SRF rows=1000).
            select claimed.* from (select $1::uuid as scope where exists (
              select from jobs where kind='verify' and done_at is null and due_at<=now()
                and (lease_until is null or lease_until<=now())) offset 0) ready
            cross join lateral `+claim+` claimed limit 1
        ) q join attempts a on a.id=q.attempt_id
        join models m on m.id=a.model_id join route_versions v on v.id=a.version_id`,
		args...).Scan(&job.AttemptID, &job.Credential, &job.UpstreamID, &job.Fence, &job.Media, &job.Model)
	if errors.Is(err, pgx.ErrNoRows) {
		return scheduling.Poll{}, nil
	}
	return job, err
}

func (r *Repository) FinishPoll(ctx context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	res := obs.Result
	proof, err := evidence("get", res)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, "select finish_poll($1,$2,$3,$4,$5,$6,$7)",
			job.AttemptID, job.Owner, job.Fence, res.Status, obs.Wait.Milliseconds(), proof, job.UpstreamID).Scan(&state)
		// A response from a previous lease must not publish output or bill.
		if err != nil || state == "stale" || res.Status == "defer" {
			return err
		}
		// Never replace a cooldown, transient backoff or uncertain receipt.
		if (state == "running" || state == "accepted") && (res.Status == "running" || res.Status == "accepted") {
			if err = r.advancePoll(ctx, tx, job.AttemptID, false); err != nil {
				return err
			}
		}
		return r.record(ctx, tx, job.AttemptID, "poll", res)
	})
}
