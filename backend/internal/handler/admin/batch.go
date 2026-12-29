package admin

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// An authenticated admin handler is scoped to exactly one tenant and source.
// Only callers already waiting BEFORE the snapshot starts can share it. Never
// serve cached balances or stale order states to a later request.
type snapshot struct {
	done chan struct{}
	data []byte
	err  error
}

type batch struct {
	mu      sync.Mutex
	pending *snapshot
}

func (b *batch) read(ctx context.Context, load func(context.Context) (map[string]any, error)) ([]byte, error) {
	b.mu.Lock()
	s := b.pending
	if s == nil {
		s = &snapshot{done: make(chan struct{})}
		b.pending = s
		time.AfterFunc(time.Millisecond, func() {
			b.mu.Lock()
			b.pending = nil
			b.mu.Unlock()
			defer close(s.done)
			work, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			data, err := load(work)
			if err != nil {
				s.err = err
				return
			}
			s.data, s.err = json.Marshal(data)
		})
	}
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return s.data, s.err
	}
}
