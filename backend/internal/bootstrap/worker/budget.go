package worker

import (
	"context"
	"sync"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/worker/polling"
)

// One gate per local account/key. At most one Redis check per tick; an exhausted
// shared window leaves jobs unclaimed, with their existing fairness and age.
// Positive hints can race and must never bypass the final four-window Take.
type gate struct {
	mu               sync.Mutex
	check            func(context.Context) (time.Duration, error)
	refresh, blocked time.Time
}

func (g *gate) ready(ctx context.Context) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	now := time.Now()
	if now.Before(g.refresh) {
		return !now.Before(g.blocked), nil
	}
	wait, err := g.check(ctx)
	// Start the backoff when the coalesced read returns. With a blocked
	// socket the old start time could put the entire backoff in the past.
	now = time.Now()
	if err != nil {
		g.refresh = now.Add(500 * time.Millisecond)
		g.blocked = g.refresh
		return false, err
	}
	g.blocked = now.Add(wait)
	g.refresh = now.Add(min(2*time.Second, max(40*time.Millisecond, wait)))
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return wait == 0, nil
}

func (g *gate) whenReady(run func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		ok, err := g.ready(ctx)
		if !ok {
			return err
		}
		return run(ctx)
	}
}

func notify(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Committed terminal polls free capacity. Don't make queued work wait for
// the periodic scan. Lost wakeups remain harmless, including across replicas.
type slotNotifier struct {
	polling.Repository
	wake chan<- struct{}
}

func (s slotNotifier) FinishPoll(ctx context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	if err := s.Repository.FinishPoll(ctx, job, obs); err != nil {
		return err
	}
	switch obs.Result.Status {
	case "succeeded", "failed", "canceled", "refunded", "rejected":
		notify(s.wake)
	}
	return nil
}
