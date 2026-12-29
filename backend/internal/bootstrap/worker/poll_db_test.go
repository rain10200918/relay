package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/domain/statemachine"
	"relay/internal/provider"
	"relay/internal/worker/polling"
)

type waitingPollStore struct {
	pollStore
	claim, finish chan struct{}
}

func (s *waitingPollStore) ClaimBoundPoll(_ context.Context, scope, key string) (scheduling.Poll, error) {
	<-s.claim
	return scheduling.Poll{Scope: scope, Credential: key}, nil
}

func (s *waitingPollStore) FinishPoll(_ context.Context, _ scheduling.Poll, _ statemachine.Observation) error {
	<-s.finish
	return nil
}

func TestSharedPollLimitsPrioritizeLeasedResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &waitingPollStore{claim: make(chan struct{}), finish: make(chan struct{})}
		db := newPollDB(store, 12)
		var requests sync.WaitGroup
		for range 200 {
			requests.Go(func() {
				job, err := db.ClaimBoundPoll(t.Context(), "scope", "credential")
				if err != nil || job.Scope != "scope" || job.Credential != "credential" {
					t.Error(job, err)
				}
			})
		}
		synctest.Wait()
		if len(db.claims) != 6 || len(db.all) != 6 {
			t.Fatal("a wake burst must leave room to save active leases")
		}
		for range 10 {
			requests.Go(func() {
				if err := db.FinishPoll(t.Context(), scheduling.Poll{}, statemachine.Observation{}); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if len(db.all) != 8 {
			t.Fatal("poll operations used the dispatch reserve")
		}
		close(store.claim)
		synctest.Wait()
		if len(db.all) != 8 {
			t.Fatal("results could not borrow idle claim capacity")
		}
		close(store.finish)
		requests.Wait()
		if len(db.all)+len(db.claims) != 0 {
			t.Fatal("leaked slots after wake burst")
		}
	})
}

func TestCanceledPollDoesNotLeakHalfAcquiredSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := newPollDB(nil, 1)
		if err := db.enter(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		done := make(chan error, 1)
		go func() {
			_, err := db.ClaimBoundPoll(ctx, "account", "key")
			done <- err
		}()
		synctest.Wait()
		if len(db.claims) != 1 || len(db.all) != 1 {
			t.Fatal("claim did not wait for the shared database slot")
		}
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) || len(db.claims) != 0 {
			t.Fatal("canceled claim consumed future capacity", err)
		}
		db.leave(true)
		if len(db.pending) != 0 {
			t.Fatal("cancellation retained a claim")
		}
		if err := db.enter(ctx, true); !errors.Is(err, context.Canceled) || len(db.all) > 0 {
			t.Fatal("canceled save borrowed an available slot", err)
		}
	})
}

type throttledPoll struct {
	pollStore
	db      *pollDB
	t       *testing.T
	blocked time.Duration
}

func (s *throttledPoll) ClaimBoundPoll(_ context.Context, scope, key string) (scheduling.Poll, error) {
	return scheduling.Poll{Scope: scope, Credential: key, AttemptID: "A", UpstreamID: "U", Fence: 3}, nil
}

func (s *throttledPoll) noSQL() {
	if len(s.db.all)+len(s.db.claims) != 0 {
		s.t.Fatal("network operation held a poll SQL slot")
	}
}

func (s *throttledPoll) Take(context.Context, scheduling.Poll) (bool, time.Duration, error) {
	s.noSQL()
	return true, 0, nil
}

func (s *throttledPoll) PollFor(context.Context, string, string, string, int) (provider.Result, error) {
	s.noSQL()
	return provider.Result{Status: "throttled", RetryAfter: 31}, nil
}

func (s *throttledPoll) Block(_ context.Context, _ scheduling.Poll, wait time.Duration) error {
	s.noSQL()
	s.blocked = wait
	return nil
}

var errPollRollback = errors.New("mock rollback")

func (s *throttledPoll) FinishPoll(_ context.Context, job scheduling.Poll, obs statemachine.Observation) error {
	if len(s.db.all) != 1 || len(s.db.claims) != 0 || job.Fence != 3 || obs.Wait != 31*time.Second || obs.Wait != s.blocked || obs.Result.Status != "limited" {
		s.t.Fatal("lost lease fence or cooldown")
	}
	return errPollRollback
}

func TestPollSlotsCoverOnlySQLAndReleaseAfterError(t *testing.T) {
	store := &throttledPoll{t: t}
	store.db = newPollDB(store, 12)
	p := polling.NewBound(store.db, store, store, scheduling.Source{Scope: "account", Credential: "key"})
	if err := p.RunOnce(t.Context()); !errors.Is(err, errPollRollback) {
		t.Fatal(err)
	}
	store.noSQL()
}

func TestDelayedClaimsDoNotWakeMoreConsumersForTheSameDemand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &waitingPollStore{claim: make(chan struct{})}
		db := newPollDB(store, 1)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() { _, _ = db.ClaimBoundPoll(t.Context(), "account", "A") })
		}
		synctest.Wait()
		due := db.unclaimed(map[string]int{"A": 1, "B": 2})
		if len(due) != 1 || due["B"] != 2 {
			t.Fatal(due)
		}
		if got := db.unclaimed(map[string]int{"A": 3})["A"]; got != 1 {
			t.Fatal(got)
		}
		close(store.claim)
		wg.Wait()
		if len(db.pending) != 0 || db.unclaimed(map[string]int{"A": 1})["A"] != 1 {
			t.Fatal("stale hint blocked redelivery")
		}
	})
}
