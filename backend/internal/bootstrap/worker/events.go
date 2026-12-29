package worker

import (
	"context"
	"errors"
	"log"
	"sync/atomic"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/provider"
)

type readyRepo interface {
	NotifyReady(context.Context, scheduling.Source, string) (bool, error)
	FallBack(context.Context, scheduling.Source) error
}

type readyFeed struct {
	source    scheduling.Source
	alias     string
	stream    provider.ReadyWatcher
	repo      readyRepo
	connected atomic.Bool
	signal    chan<- struct{}
}

type retryAfter interface{ RetryAfter() time.Duration }

// One stream per opted-in credential and replica. No per-order goroutine.
// The stream reader has bounded memory and never performs status requests.
func (f *readyFeed) run(ctx context.Context) {
	hints := make(chan string, 256)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-hints:
				call, cancel := context.WithTimeout(ctx, 2*time.Second)
				ok, err := f.repo.NotifyReady(call, f.source, id)
				cancel()
				if err != nil {
					log.Printf("ready hint unavailable alias=%s", f.alias)
				}
				if ok {
					notify(f.signal)
				}
			}
		}
	}()
	defer func() { f.connected.Store(false); <-stopped }()
	backoff := time.Second
	fallback := false
	for ctx.Err() == nil {
		opened := false
		err := f.stream.WatchReady(ctx, func() {
			opened = true
			f.connected.Store(true)
			backoff = time.Second
			fallback = false
		}, func(id string) {
			select {
			case hints <- id:
			case <-ctx.Done():
			}
		})
		f.connected.Store(false)
		if ctx.Err() != nil {
			return
		}
		// Normal stream rotation tries an immediate reconnect. Only if a
		// handshake fails do we shorten the existing watchdog timers.
		if !opened && !fallback {
			call, cancel := context.WithTimeout(ctx, 2*time.Second)
			fallback = f.repo.FallBack(call, f.source) == nil
			cancel()
			log.Printf("ready stream offline alias=%s fallback=poll", f.alias)
		}
		wait := backoff
		if opened && errors.Is(err, context.DeadlineExceeded) {
			wait = 100 * time.Millisecond
		}
		var throttle retryAfter
		if errors.As(err, &throttle) {
			wait = max(wait, throttle.RetryAfter())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(15*time.Second, backoff*2)
	}
}
