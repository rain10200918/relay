package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
	"relay/internal/worker/polling"
)

func TestFullKeyStopsClaimsUntilWindowMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var probes, runs atomic.Int64
		g := gate{check: func(context.Context) (time.Duration, error) {
			if probes.Add(1) == 1 {
				return time.Second, nil
			}
			return 0, nil
		}}
		step := g.whenReady(func(context.Context) error { runs.Add(1); return nil })
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if err := step(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if runs.Load() != 0 || probes.Load() != 1 {
			t.Fatal("denied window acquired jobs or probed more than once")
		}
		time.Sleep(time.Second)
		if err := step(t.Context()); err != nil || runs.Load() != 1 || probes.Load() != 2 {
			t.Fatal(err)
		}
	})
}

func TestNoDatabaseClaimDuringBudgetOutage(t *testing.T) {
	fault := errors.New("redis unavailable")
	g := gate{check: func(context.Context) (time.Duration, error) { return 0, fault }}
	if err := g.whenReady(func(context.Context) error { t.Fatal("claimed during outage"); return nil })(t.Context()); !errors.Is(err, fault) {
		t.Fatal(err)
	}
}

type pollCommit struct {
	polling.Repository
	err error
}

func (p pollCommit) FinishPoll(context.Context, scheduling.Poll, statemachine.Observation) error {
	return p.err
}

func TestCommittedTerminalsWakeSchedulerOnly(t *testing.T) {
	for _, scenario := range []struct {
		state        string
		fail, notify bool
	}{
		{"running", false, false}, {"succeeded", true, false}, {"succeeded", false, true}, {"defer", false, false}, {"refunded", false, true},
	} {
		wake := make(chan struct{}, 1)
		repo := pollCommit{}
		if scenario.fail {
			repo.err = errors.New("roll back")
		}
		s := slotNotifier{repo, wake}
		err := s.FinishPoll(t.Context(), scheduling.Poll{}, statemachine.Observation{Result: provider.Result{Status: scenario.state}})
		if (err != nil) != scenario.fail || (len(wake) > 0) != scenario.notify {
			t.Fatalf("bad wake for %+v", scenario)
		}
	}
}

func TestGateBackoffStartsAfterSlowFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checks := 0
		g := gate{check: func(context.Context) (time.Duration, error) {
			checks++
			if checks == 1 {
				time.Sleep(time.Second)
				return 0, errors.New("timeout")
			}
			return 0, nil
		}}
		if ok, err := g.ready(t.Context()); ok || err == nil {
			t.Fatal(ok, err)
		}
		time.Sleep(499 * time.Millisecond)
		if ok, err := g.ready(t.Context()); ok || err != nil || checks != 1 {
			t.Fatal("backoff expired while reading")
		}
		time.Sleep(time.Millisecond)
		if ok, err := g.ready(t.Context()); !ok || err != nil || checks != 2 {
			t.Fatal("failed to recover")
		}
		cancelled, stop := context.WithCancel(t.Context())
		stop()
		if ok, err := g.ready(cancelled); ok || !errors.Is(err, context.Canceled) {
			t.Fatal("canceled probe reused positive result")
		}
	})
}
