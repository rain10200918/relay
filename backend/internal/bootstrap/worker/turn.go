package worker

import (
	"context"
	"os"
	"time"

	"relay/internal/lifecycle"
	"relay/internal/repository/execution"
)

// Only the policy lab starts this job. Existing single-site and multi-site
// databases need neither the extra tables nor a worker identity.
func startTurns(ctx context.Context, repo *execution.Repository) (lifecycle.Background, error) {
	if err := repo.RegisterWorker(ctx, os.Getenv("RELAY_WORKER_ID")); err != nil {
		return nil, err
	}
	return lifecycle.Loop("dispatch heartbeat", 250*time.Millisecond, nil, repo.Heartbeat), nil
}

// A single worker timer coalesces post-commit retry hints. At most one pulse
// can be armed and one more buffered, even if all first submits are refused.
// There is no extra polling when idle, and due_at remains authoritative.
func retryPulses(soon <-chan struct{}, wake chan<- struct{}) lifecycle.Background {
	return func(ctx context.Context) {
		timer := time.NewTimer(execution.RetryPulse)
		timer.Stop()
		defer timer.Stop()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-soon:
				timer.Reset(execution.RetryPulse)
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				notify(wake)
			}
		}
	}
}
