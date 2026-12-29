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
)

func TestFleetSharesInFlightReadsAndNeverCachesPositiveDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		src := scheduling.Source{Scope: "shared", Credential: "a"}
		var calls atomic.Int64
		b := windowBatch{sources: []scheduling.Source{src}, fetch: func(ctx context.Context, keys []scheduling.Source) (map[scheduling.Source]scheduling.Window, error) {
			n := calls.Add(1)
			<-gate
			w := scheduling.Window{Remaining: 60}
			if n > 1 {
				w.CooldownMS = 3000
				w.WaitMS = 3000
			}
			return map[scheduling.Source]scheduling.Window{src: w}, nil
		}}
		var wg sync.WaitGroup
		for i := range 64 {
			wg.Go(func() {
				fresh, err := b.read(t.Context(), i%2 == 0)
				if err != nil || fresh[src].Remaining != 60 || fresh[src].CooldownMS != 0 {
					t.Errorf("bad snapshot: %v %v", fresh, err)
				}
			})
		}
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := b.read(ctx, false); !errors.Is(err, context.Canceled) {
			t.Fatal("canceled read admitted")
		}
		close(gate)
		wg.Wait()
		if d, err := b.peek(t.Context(), src); d != 0 || err != nil || calls.Load() != 1 {
			t.Fatalf("reads=%d wait=%s err=%v", calls.Load(), d, err)
		}
		// Different worker sets a cooldown inside the advisory 40ms TTL.
		fresh, err := b.read(t.Context(), false)
		if err != nil || calls.Load() != 2 || fresh[src].CooldownMS != 3000 {
			t.Fatal("stale positive dispatch")
		}
		if d, err := b.peek(t.Context(), src); d <= 0 || err != nil {
			t.Fatal("poll saw a stale window")
		}
		time.Sleep(41 * time.Millisecond)
		if _, err := b.peek(t.Context(), src); err != nil || calls.Load() != 3 {
			t.Fatal("missed advisory refresh")
		}
	})
}
func TestFleetFailsClosedAndReprobes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fault := errors.New("network timeout")
		calls := 0
		src := scheduling.Source{Scope: "s", Credential: "a"}
		b := windowBatch{sources: []scheduling.Source{src}, fetch: func(context.Context, []scheduling.Source) (map[scheduling.Source]scheduling.Window, error) {
			calls++
			if calls == 2 {
				return nil, fault
			}
			return map[scheduling.Source]scheduling.Window{src: {Remaining: 60}}, nil
		}}
		if _, err := b.read(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		if w, err := b.read(t.Context(), false); !errors.Is(err, fault) || len(w) != 0 {
			t.Fatal("failure reused stale window")
		}
		for range 50 {
			if d, _ := b.peek(t.Context(), src); d == 0 {
				t.Fatal("enabled broken Redis")
			}
			if w, _ := b.read(t.Context(), false); len(w) != 0 {
				t.Fatal("dispatched from stale Redis")
			}
		}
		if calls != 2 {
			t.Fatalf("failure storm: %d", calls)
		}
		time.Sleep(250 * time.Millisecond)
		if w, err := b.read(t.Context(), false); err != nil || calls != 3 || len(w) != 1 {
			t.Fatal("no recovery")
		}
	})
}

func TestSlowWindowDoesNotTriggerImmediateReread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := scheduling.Source{Scope: "s", Credential: "a"}
		reads := 0
		b := windowBatch{sources: []scheduling.Source{src}, fetch: func(context.Context, []scheduling.Source) (map[scheduling.Source]scheduling.Window, error) {
			reads++
			time.Sleep(1100 * time.Millisecond)
			return map[scheduling.Source]scheduling.Window{src: {Remaining: 60}}, nil
		}}
		if _, err := b.read(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		if d, err := b.peek(t.Context(), src); err != nil || d != 0 || reads != 1 {
			t.Fatalf("unnecessary poll reread: %d %v", reads, err)
		}
		if _, err := b.read(t.Context(), false); err != nil || reads != 2 {
			t.Fatalf("dispatch reused old observation: %d %v", reads, err)
		}
	})
}
