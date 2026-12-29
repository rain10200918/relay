package polling

import (
	"context"
	"errors"
	"testing"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
)

type fixture struct {
	t                   *testing.T
	allowed             bool
	budgetErr, blockErr error
	calls               int
	claimed             string
	cooldown            time.Duration
	obs                 statemachine.Observation
}

func (f *fixture) ClaimPoll(_ context.Context, scope string) (scheduling.Poll, error) {
	if scope != "scope" {
		f.t.Fatal("wrong scope")
	}
	return scheduling.Poll{Scope: scope, AttemptID: "A", Owner: "O", Fence: 9, UpstreamID: "T", Media: "image", Model: "original"}, nil
}
func (f *fixture) ClaimBoundPoll(ctx context.Context, scope, credential string) (scheduling.Poll, error) {
	f.claimed = credential
	job, err := f.ClaimPoll(ctx, scope)
	job.Credential = "original-key"
	return job, err
}
func (f *fixture) Take(ctx context.Context, job scheduling.Poll) (bool, time.Duration, error) {
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > time.Second {
		f.t.Fatal("budget acquisition must fit in the claim lease")
	}
	if job.AttemptID != "A" {
		f.t.Fatal("wrong attempt")
	}
	return f.allowed, 720 * time.Millisecond, f.budgetErr
}
func (f *fixture) Block(ctx context.Context, job scheduling.Poll, wait time.Duration) error {
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > time.Second {
		f.t.Fatal("budget cooldown must fit in the claim lease")
	}
	if job.Scope != "scope" {
		f.t.Fatal("wrong scope")
	}
	f.cooldown = wait
	return f.blockErr
}
func (f *fixture) PollFor(ctx context.Context, media, id, model string, count int) (provider.Result, error) {
	if media != "image" || id != "T" || model != "original" || count != 1 {
		f.t.Fatal("changed upstream request identity")
	}
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > 8*time.Second {
		f.t.Fatal("poll deadline not bounded")
	}
	f.calls++
	return provider.Result{ID: id, Status: "throttled", RetryAfter: 11}, nil
}
func (f *fixture) FinishPoll(_ context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	if job.Owner != "O" || job.Fence != 9 || job.UpstreamID != "T" {
		f.t.Fatal("lost poll fencing")
	}
	f.obs = obs
	return nil
}

func TestDeniedAndUnavailableBudgetDeferWithoutNetwork(t *testing.T) {
	cases := []struct {
		allowed   bool
		budgetErr error
		wait      time.Duration
	}{
		{false, nil, 720 * time.Millisecond},
		{true, errors.New("redis unavailable"), 3 * time.Second},
	}
	for _, row := range cases {
		f := &fixture{t: t, allowed: row.allowed, budgetErr: row.budgetErr}
		err := New(f, f, f, "scope").RunOnce(t.Context())
		if !errors.Is(err, row.budgetErr) || f.calls != 0 || f.obs.Result.Status != "defer" || f.obs.Wait != row.wait {
			t.Errorf("wrong deferral: %+v, %v", f, err)
		}
	}
}

func TestPersist429WhenBlockFails(t *testing.T) {
	f := &fixture{t: t, allowed: true, blockErr: errors.New("redis restart")}
	err := New(f, f, f, "scope").RunOnce(t.Context())
	if !errors.Is(err, f.blockErr) || f.calls != 1 || f.obs.Result.Status != "limited" || f.cooldown != 11*time.Second || f.obs.Wait != f.cooldown {
		t.Fatalf("cooldown not enforced: %+v", f)
	}
}

func TestBoundPollNeverUsesAnotherCredential(t *testing.T) {
	f := &fixture{t: t, allowed: true}
	w := NewBound(f, f, f, scheduling.Source{Scope: "scope", Credential: "different"})
	if err := w.RunOnce(t.Context()); err == nil || f.claimed != "different" || f.calls != 0 || f.obs.Result.Status != "defer" {
		t.Fatalf("unexpected credential must defer before contact: %+v, %v", f, err)
	}
}

func TestBoundPollClaimsOnlyConfiguredKey(t *testing.T) {
	f := &fixture{t: t, allowed: true}
	w := NewBound(f, f, f, scheduling.Source{Scope: "scope", Credential: "original-key"})
	if err := w.RunOnce(t.Context()); err != nil || f.claimed != "original-key" || f.calls != 1 {
		t.Fatalf("unexpected poll: %+v, %v", f, err)
	}
}
