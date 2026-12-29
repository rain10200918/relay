package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"relay/internal/domain/scheduling"
)

// One read in flight per worker process. Dispatch must always request a fresh
// view; only polling's advisory readiness check can reuse a recent result.
// Poll authorization still uses the full atomic Redis Take after a DB claim.
type windowBatch struct {
	sources []scheduling.Source
	fetch   func(context.Context, []scheduling.Source) (map[scheduling.Source]scheduling.Window, error)

	mu   sync.Mutex
	last *windowRead
}
type windowRead struct {
	ready     chan struct{}
	completed time.Time
	retry     time.Time
	data      map[scheduling.Source]scheduling.Window
	err       error
}

func (b *windowBatch) read(ctx context.Context, poll bool) (map[scheduling.Source]scheduling.Window, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	now := time.Now()
	r := b.last
	if r != nil {
		select {
		case <-r.ready:
			if now.Before(r.retry) {
				b.mu.Unlock()
				return nil, nil // closed for a short backoff after a reported outage
			}
			if poll && r.err == nil && now.Sub(r.completed) < 40*time.Millisecond {
				b.mu.Unlock()
				return r.data, nil
			}
		default:
			b.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-r.ready:
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return r.data, r.err
			}
		}
	}
	r = &windowRead{ready: make(chan struct{})}
	b.last = r
	b.mu.Unlock()
	r.data, r.err = b.fetch(ctx, b.sources)
	r.completed = time.Now()
	if r.err != nil && len(r.data) == 0 {
		r.retry = r.completed.Add(250 * time.Millisecond)
	}
	close(r.ready)
	return r.data, r.err
}

func (b *windowBatch) peek(ctx context.Context, src scheduling.Source) (time.Duration, error) {
	windows, err := b.read(ctx, true)
	w, ok := windows[src]
	if !ok {
		if err != nil {
			return 0, err
		}
		if windows == nil {
			return 250 * time.Millisecond, nil
		}
		return 0, errors.New("missing credential window")
	}
	return time.Duration(min(w.WaitMS, 2000)) * time.Millisecond, nil
}
