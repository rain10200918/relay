package worker

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"relay/internal/repository/execution"
)

func TestRetryPulsesCoalesceAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		soon := make(chan struct{}, 1)
		wake := make(chan struct{}, 4)
		done := make(chan struct{})
		go func() {
			defer close(done)
			retryPulses(soon, wake)(ctx)
		}()
		synctest.Wait()
		notify(soon)
		synctest.Wait()
		for range 100 {
			notify(soon)
		}
		time.Sleep(execution.RetryPulse - time.Millisecond)
		synctest.Wait()
		if len(wake) != 0 {
			t.Fatal("premature wake")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(wake) != 1 {
			t.Fatal("missed first wake")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(wake) != 2 {
			t.Fatalf("unexpected pulse count: %d", len(wake))
		}
		notify(soon)
		synctest.Wait()
		stop()
		<-done
		time.Sleep(time.Second)
		if len(wake) != 2 {
			t.Fatal("wake after shutdown")
		}
	})
}
