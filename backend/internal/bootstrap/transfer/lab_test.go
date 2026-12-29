package transfer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"golang.org/x/sync/semaphore"
)

func TestTransferBurstWaitsBeforeClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const credentials = 199
		slots := semaphore.NewWeighted(maxDeliveries)
		claimed := make(chan struct{}, credentials)
		release := make(chan struct{})
		failed := errors.New("transfer failed")
		var group sync.WaitGroup
		for range credentials {
			run := boundedDelivery(slots, func(context.Context) error {
				claimed <- struct{}{}
				<-release
				return failed
			})
			group.Go(func() {
				if err := run(context.Background()); !errors.Is(err, failed) {
					t.Errorf("lost delivery error: %v", err)
				}
			})
		}
		synctest.Wait()
		if n := len(claimed); n != 8 {
			t.Errorf("started %d claims before the first release, want 8", n)
		}
		close(release)
		group.Wait()
		if len(claimed) != credentials || !slots.TryAcquire(maxDeliveries) {
			t.Fatal("lost a pending credential or leaked a slot after failure")
		}
		slots.Release(maxDeliveries)
	})
}

func TestTransferWaitersRespectOrderAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := semaphore.NewWeighted(1)
		if !slots.TryAcquire(1) {
			t.Fatal("cannot occupy sole transfer slot")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		claims := make(chan int, 4)
		done := make(chan error, 3)
		for key, live := range []context.Context{context.Background(), ctx, context.Background()} {
			run := boundedDelivery(slots, func(context.Context) error {
				claims <- key
				return nil
			})
			go func() { done <- run(live) }()
			synctest.Wait() // establish arrival order while the first slot is held
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || len(claims) != 0 {
			t.Fatal("canceled waiter claimed a job or did not exit promptly", err)
		}
		slots.Release(1)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if len(claims) != 2 || <-claims != 0 || <-claims != 2 {
			t.Fatal("queued keys did not claim in order")
		}
		run := boundedDelivery(slots, func(context.Context) error {
			t.Fatal("already canceled worker claimed work")
			return nil
		})
		if err := run(ctx); !errors.Is(err, context.Canceled) || !slots.TryAcquire(1) {
			t.Fatal("cancellation leaked a slot", err)
		}
		slots.Release(1)
	})
}
