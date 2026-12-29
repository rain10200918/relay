package worker

import (
	"context"
	"sync/atomic"
	"time"
)

// Share only positive hints across senders in one process. A stale positive
// may cost a lookup, never a permit. Never cache a negative: a freshly
// committed refusal must be able to wake the next dispatcher immediately.
type dispatchHint struct {
	until atomic.Pointer[time.Time]
	check func(context.Context) (bool, error)
}

func (h *dispatchHint) ready(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if t := h.until.Load(); t != nil && time.Now().Before(*t) {
		return true, nil
	}
	due, err := h.check(ctx)
	if err != nil {
		return false, err
	}
	if due {
		t := time.Now().Add(150 * time.Millisecond)
		h.until.Store(&t)
	}
	return due, nil
}
