package admin

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestConcurrentOverviewBatchHasNoStaleReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b batch
		var calls atomic.Int64
		load := func(context.Context) (map[string]any, error) { return map[string]any{"revision": calls.Add(1)}, nil }
		var clients sync.WaitGroup
		for range 32 {
			clients.Go(func() {
				v, err := b.read(t.Context(), load)
				if err != nil || string(v) != `{"revision":1}` {
					t.Errorf("%q %v", v, err)
				}
			})
		}
		clients.Wait()
		got, err := b.read(t.Context(), load)
		if err != nil || string(got) != `{"revision":2}` {
			t.Fatalf("snapshot reused after completion %q %v", got, err)
		}
	})
}
func TestCanceledReadDoesNotAbortOtherReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b batch
		f := func(ctx context.Context) (map[string]any, error) { return map[string]any{"fresh": true}, ctx.Err() }
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := b.read(ctx, f)
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		got, err := b.read(t.Context(), f)
		if err != nil || string(got) != `{"fresh":true}` {
			t.Fatal(err, string(got))
		}
	})
}
