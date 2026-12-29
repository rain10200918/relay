package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDispatchHintNeverMasksRecovery(t *testing.T) {
	calls := 0
	unavailable := errors.New("unavailable")
	h := dispatchHint{check: func(context.Context) (bool, error) {
		calls++
		if calls == 3 {
			return true, unavailable
		}
		return calls == 2, nil
	}}
	// An empty check followed immediately by a committed rejection.
	for _, want := range []bool{false, true, true} {
		if due, err := h.ready(t.Context()); err != nil || due != want {
			t.Fatal(due, err)
		}
	}
	if calls != 2 {
		t.Fatal("did not coalesce positive hints")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if due, err := h.ready(ctx); due || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled dispatcher")
	}
	stale := time.Now().Add(-time.Second)
	h.until.Store(&stale)
	if due, err := h.ready(t.Context()); due || !errors.Is(err, unavailable) {
		t.Fatal("failed hint authorized work")
	}
	if due, err := h.ready(t.Context()); due || err != nil || calls != 4 {
		t.Fatal("kept stale hint")
	}
}
