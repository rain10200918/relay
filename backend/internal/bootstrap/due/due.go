// Package due multiplexes a single read-only due-work query across bound
// consumers. A hint is never a permit. Each consumer still has to claim its
// lease and pass the normal credential, tenant and quota checks.
package due

import (
	"context"
	"log"

	"relay/internal/fault"
	"relay/internal/lifecycle"
)

type Group struct {
	fetch func(context.Context) (map[string]int, error)
	wake  map[string]chan struct{}
}

func New(fetch func(context.Context) (map[string]int, error)) *Group {
	return &Group{fetch: fetch, wake: make(map[string]chan struct{})}
}

// Bind is called only at bootstrap. Both provider events and scan hints use
// the original bounded number of consumers, including during reconnects.
func (g *Group) Bind(key, name string, parallel int, events <-chan struct{}, run func(context.Context) error) []lifecycle.Background {
	wake := make(chan struct{}, parallel)
	g.wake[key] = wake
	jobs := make([]lifecycle.Background, parallel)
	for i := range jobs {
		jobs[i] = func(ctx context.Context) {
			feed := events
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-wake:
				case _, ok := <-feed:
					if !ok {
						// A closed feed must not spin or disable the watchdog.
						feed = nil
						continue
					}
				}
				if ctx.Err() == nil {
					if err := run(ctx); err != nil && ctx.Err() == nil {
						log.Printf("%s: %s", name, fault.Safe(err))
					}
				}
			}
		}
	}
	return jobs
}

// Scan coalesces missed ticks and never waits on a slow consumer. Pending
// jobs stay in PostgreSQL, so missed events or a database outage self-heal
// on the next successful tick, including after a claim lease expires.
func (g *Group) Scan(ctx context.Context) error {
	counts, err := g.fetch(ctx)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	for key, n := range counts {
		ch := g.wake[key]
		for range min(n, cap(ch)) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	return nil
}
