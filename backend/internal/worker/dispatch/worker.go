package dispatch

import (
	"context"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
)

type Repository interface {
	Reserve(context.Context, string, scheduling.Prepare) (scheduling.Send, error)
	RecordSubmit(context.Context, string, provider.Result) error
}

type Client interface {
	Build(provider.Request) ([]byte, error)
	Submit(context.Context, string, []byte) (provider.Result, error)
}

type Worker struct {
	repo   Repository
	client Client
	link   func(string, string, time.Time) string
	scope  string
}

func New(repo Repository, client Client, link func(string, string, time.Time) string, scope string) *Worker {
	return &Worker{repo: repo, client: client, link: link, scope: scope}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	send, err := w.repo.Reserve(ctx, w.scope, func(route scheduling.Route) (scheduling.Plan, error) {
		return scheduling.PreparePlan(route, time.Now(), w.link, w.client.Build)
	})
	if err != nil || send.AttemptID == "" {
		return err
	}

	return submit(ctx, w.repo, w.client, send)
}

type Recorder interface {
	RecordSubmit(context.Context, string, provider.Result) error
}

func submit(ctx context.Context, repo Recorder, client Client, send scheduling.Send) error {
	// Reserve returns only after the one-use permit was consumed and committed.
	// A failed save or ambiguous POST must never cause this worker to resend.
	res, err := client.Submit(ctx, send.Media, send.Body)
	// Shutdown must not discard an upstream ID we just received. Give only the
	// database write (never the external call) a bounded window to finish.
	receipt := statemachine.Submitted(res, err)
	limit := 4 * time.Second
	if receipt.ID != "" && (receipt.Status == "accepted" || receipt.Status == "running") {
		// Extra time for a single local write retry. The client is never called again.
		limit *= 2
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	return repo.RecordSubmit(save, send.AttemptID, receipt)
}
