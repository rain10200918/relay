package worker

import (
	"context"
	"sync"
	"time"

	"relay/internal/bootstrap"
	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/worker/polling"
)

type pollStore interface {
	polling.Repository
	readyRepo
}

// A due scan can wake three goroutines per credential at once. Bound just
// their SQL sections per process. Redis, upstream HTTP and idle consumers
// hold neither a connection nor a slot here.
type pollDB struct {
	repo        pollStore
	claims, all chan struct{}
	mu          sync.Mutex
	pending     map[string]int
}

func newPollDB(repo pollStore, poolSize int) *pollDB {
	// At the standard 12 connections reserve four for dispatch, receipt
	// writes and background work. Claims and event hints may use six of
	// the remaining eight. Finishes can borrow all eight to clear leases.
	all := max(1, 2*poolSize/3)
	return &pollDB{repo: repo, claims: make(chan struct{}, max(1, all*3/4)), all: make(chan struct{}, all), pending: make(map[string]int)}
}

// Only start measuring after a failed immediate acquisition. Count a wait
// across the two limits once, including time lost before cancellation.
func (p *pollDB) enter(ctx context.Context, finishing bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var since time.Time
	take := func(slots chan struct{}) error {
		select {
		case slots <- struct{}{}:
			return nil
		default:
		}
		if since.IsZero() {
			since = time.Now()
		}
		select {
		case slots <- struct{}{}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() {
		if !since.IsZero() {
			bootstrap.RecordPollWait(finishing, time.Since(since))
		}
	}()
	if !finishing {
		if err := take(p.claims); err != nil {
			return err
		}
	}
	if err := take(p.all); err != nil {
		if !finishing {
			<-p.claims
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		p.leave(finishing)
		return err
	}
	return nil
}

func (p *pollDB) leave(finishing bool) {
	<-p.all
	if !finishing {
		<-p.claims
	}
}

// During a slow claim the due scan can still see the same unleased job.
// Coalesce only local, unfinished claim calls. Never hold a lock for SQL,
// suppress a provider signal, or count network I/O against another job.
// The caller owns a fresh map for each scan. A racing hint self-heals
// on the next scan and PostgreSQL still decides actual ownership.
func (p *pollDB) unclaimed(due map[string]int) map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, n := range p.pending {
		if due[key] <= n {
			delete(due, key)
		} else {
			due[key] -= n
		}
	}
	return due
}
func (p *pollDB) ClaimBoundPoll(ctx context.Context, scope, key string) (scheduling.Poll, error) {
	p.mu.Lock()
	p.pending[key]++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.pending[key]--
		if p.pending[key] == 0 {
			delete(p.pending, key)
		}
		p.mu.Unlock()
	}()
	if err := p.enter(ctx, false); err != nil {
		return scheduling.Poll{}, err
	}
	defer p.leave(false)
	return p.repo.ClaimBoundPoll(ctx, scope, key)
}

func (p *pollDB) ClaimPoll(ctx context.Context, scope string) (scheduling.Poll, error) {
	if err := p.enter(ctx, false); err != nil {
		return scheduling.Poll{}, err
	}
	defer p.leave(false)
	return p.repo.ClaimPoll(ctx, scope)
}

func (p *pollDB) FinishPoll(ctx context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	if err := p.enter(ctx, true); err != nil {
		return err
	}
	defer p.leave(true)
	return p.repo.FinishPoll(ctx, job, obs)
}

func (p *pollDB) NotifyReady(ctx context.Context, src scheduling.Source, id string) (bool, error) {
	if err := p.enter(ctx, false); err != nil {
		return false, err
	}
	defer p.leave(false)
	return p.repo.NotifyReady(ctx, src, id)
}

func (p *pollDB) FallBack(ctx context.Context, src scheduling.Source) error {
	if err := p.enter(ctx, false); err != nil {
		return err
	}
	defer p.leave(false)
	return p.repo.FallBack(ctx, src)
}
