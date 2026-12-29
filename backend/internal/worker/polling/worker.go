package polling

import (
	"context"
	"errors"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
)

type SingleRepository interface {
	ClaimPoll(context.Context, string) (scheduling.Poll, error)
	FinishPoll(context.Context, scheduling.Poll, statemachine.Observation) error
}

type Repository interface {
	SingleRepository
	ClaimBoundPoll(context.Context, string, string) (scheduling.Poll, error)
}

type Client interface {
	PollFor(context.Context, string, string, string, int) (provider.Result, error)
}

type Budget interface {
	Take(context.Context, scheduling.Poll) (allowed bool, wait time.Duration, err error)
	Block(context.Context, scheduling.Poll, time.Duration) error
}

type Worker struct {
	repo       SingleRepository
	claim      func(context.Context, string) (scheduling.Poll, error)
	client     Client
	budget     Budget
	scope      string
	credential string
}

func New(repo SingleRepository, client Client, budget Budget, scope string) *Worker {
	return &Worker{repo: repo, claim: repo.ClaimPoll, client: client, budget: budget, scope: scope}
}

// NewBound pins all receipt lookups to the configured identity, even if a
// database binding is edited while a worker is running.
func NewBound(repo Repository, client Client, budget Budget, src scheduling.Source) *Worker {
	w := New(repo, client, budget, src.Scope)
	w.credential = src.Credential
	w.claim = func(ctx context.Context, scope string) (scheduling.Poll, error) {
		return repo.ClaimBoundPoll(ctx, scope, src.Credential)
	}
	return w
}

func (w *Worker) RunOnce(ctx context.Context) error {
	job, err := w.claim(ctx, w.scope)
	if err != nil || job.AttemptID == "" {
		return err
	}

	if job.Scope != w.scope || (w.credential != "" && job.Credential != w.credential) {
		return errors.Join(errors.New("unexpected poll credential"), w.finish(ctx, job, statemachine.Deferred(job.UpstreamID, 5*time.Second)))
	}
	// Fit both Redis operations, the HTTP deadline and the save within
	// the claim lease. A slow Redis node must not keep the fence forever.
	take, stop := context.WithTimeout(ctx, time.Second)
	allowed, wait, err := w.budget.Take(take, job)
	stop()
	if err != nil || !allowed {
		if err != nil {
			wait = 3 * time.Second
		}
		observation := statemachine.Deferred(job.UpstreamID, wait)
		return errors.Join(err, w.finish(ctx, job, observation))
	}

	// The model and upstream ID come from the durable lease, not a process cache.
	call, cancel := context.WithTimeout(ctx, 8*time.Second)
	res, callErr := w.client.PollFor(call, job.Media, job.UpstreamID, job.Model, 1)
	cancel()
	observation := statemachine.Polled(job.UpstreamID, res, callErr)
	if observation.Result.Status == "limited" {
		block, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		err = w.budget.Block(block, job, observation.Wait)
		stop()
	}
	// Persist the cooldown and release the claim even when the Redis block fails.
	return errors.Join(err, w.finish(ctx, job, observation))
}

func (w *Worker) finish(ctx context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	return w.repo.FinishPoll(save, job, obs)
}
