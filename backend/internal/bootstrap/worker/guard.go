package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"relay/internal/config"
	"relay/internal/domain/scheduling"
	"relay/internal/worker/dispatch"
)

// A deployment restart can temporarily remove the mock submission endpoint
// or the signed media path. Probe outside the SQL transaction. A positive
// probe is only a hint; uncertain receipts are still never automatically replayed.
type guard struct {
	ports config.Topology
	wake  chan<- struct{}
	dispatch.Repository
	client          *http.Client
	mu              sync.Mutex
	checked         time.Time
	upstream, media bool
}

func guarded(repo dispatch.Repository, ports config.Topology) *guard {
	return &guard{ports: ports, Repository: repo, client: &http.Client{
		Transport:     &http.Transport{IdleConnTimeout: 30 * time.Second},
		Timeout:       time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (g *guard) ready(ctx context.Context, addr, role string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return false
	}
	r, err := g.client.Do(req)
	if err != nil {
		return false
	}
	defer r.Body.Close()
	var h struct{ Service, Status, Mode string }
	return r.StatusCode == 200 && json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&h) == nil && h.Service == role && h.Mode == "mock" && h.Status == "ok"
}
func (g *guard) check(ctx context.Context) (bool, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.checked) > 250*time.Millisecond {
		up := g.ready(ctx, g.ports.Mock, "mock")
		media := g.ready(ctx, g.ports.API, "api") && g.ready(ctx, g.ports.Transfer, "transfer")
		if g.upstream != up || g.media != media || g.checked.IsZero() {
			log.Printf("dispatch dependencies upstream=%t references=%t", up, media)
		}
		g.upstream, g.media, g.checked = up, media, time.Now()
	}
	return g.upstream, g.media
}
func (g *guard) Reserve(ctx context.Context, scope string, prepare scheduling.Prepare) (scheduling.Send, error) {
	upstream, media := g.check(ctx)
	if !upstream {
		return scheduling.Send{}, nil
	}
	send, err := g.Repository.Reserve(ctx, scope, func(route scheduling.Route) (scheduling.Plan, error) {
		if len(route.Input.Refs) > 0 && !media {
			return scheduling.Plan{}, errors.New("reference gateway offline, deferring dispatch")
		}
		return prepare(route)
	})

	if err == nil && send.AttemptID != "" {
		notify(g.wake)
	}
	return send, err
}
