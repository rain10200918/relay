package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"relay/internal/bootstrap/channel"
	"relay/internal/bootstrap/due"
	"relay/internal/config"
	"relay/internal/domain/scheduling"
	"relay/internal/infrastructure/ratelimit"
	"relay/internal/lifecycle"
	"relay/internal/provider"
	"relay/internal/repository/execution"
	"relay/internal/signing"
	"relay/internal/worker/dispatch"
	"relay/internal/worker/polling"
)

// Each station has its own independent probe. A stopped or slow station cannot
// delay dispatch to other stations. Expire even a positive result if the
// supervising loop stalls. In-flight polls keep their original station.
type probe struct{ lastOK atomic.Pointer[time.Time] }

func (p *probe) ready() bool {
	t := p.lastOK.Load()
	return t != nil && time.Since(*t) < time.Second
}

func (p *probe) watch(name string, interval time.Duration, wake chan<- struct{}, check func(context.Context) bool) lifecycle.Background {
	return lifecycle.Loop("probe "+name, interval, nil, func(ctx context.Context) error {
		wasUp := p.ready()
		live, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		ok := check(live)
		cancel()
		if ok {
			now := time.Now()
			p.lastOK.Store(&now)
		} else {
			p.lastOK.Store(nil)
		}
		if ok != wasUp {
			log.Printf("dispatch probe site=%s ready=%t", name, ok)
			if ok {
				notify(wake)
			}
		}
		return nil
	})
}

type outlet struct {
	station dispatch.Station
	source  scheduling.Source
	health  *probe
	budget  *gate
}

func candidates(ctx context.Context, sites []*outlet) (map[scheduling.Source]dispatch.Station, error) {
	available := make(map[scheduling.Source]dispatch.Station, len(sites))
	var fault error
	for _, s := range sites {
		if !s.health.ready() {
			continue
		}
		ok, err := s.budget.ready(ctx)
		if err != nil {
			fault = errors.Join(fault, err)
			continue
		}
		if ok {
			available[s.source] = s.station
		}
	}
	return available, fault
}

func multiJobs(ctx context.Context, cfg config.Config, lab *config.Lab, repo *execution.Repository, b *ratelimit.Budget, wake chan struct{}, poolSize int) ([]lifecycle.Background, error) {
	var sites []*outlet
	var jobs []lifecycle.Background
	seen := make(map[string]bool)
	httpCheck := guarded(repo, cfg.Ports)
	var media probe
	jobs = append(jobs, media.watch("media", 100*time.Millisecond, wake, func(ctx context.Context) bool {
		return httpCheck.ready(ctx, cfg.Ports.API, "api") && httpCheck.ready(ctx, cfg.Ports.Transfer, "transfer")
	}))
	repo.SetAdaptive(lab.Adaptive)
	if lab.Adaptive && len(lab.Stations) > 1 {
		soon := make(chan struct{}, 1)
		repo.BindRetryWake(soon)
		jobs = append(jobs, retryPulses(soon, wake))
	}
	views := windowBatch{fetch: b.Snapshots}
	pollDB := newPollDB(repo, poolSize)
	polls := due.New(func(ctx context.Context) (map[string]int, error) {
		counts, err := repo.PollDue(ctx)
		return pollDB.unclaimed(counts), err
	})
	interval := 100 * time.Millisecond
	if len(lab.Stations) >= 10 {
		interval = 250 * time.Millisecond
	}
	for _, account := range lab.Stations {
		// /healthz is unauthenticated and reports station liveness, not
		// credential status. Keep each Key's cooldown, quota and poller separate.
		health := &probe{}
		addr := fmt.Sprintf("127.0.0.1:%d", account.Port)
		if lab.Tenants == nil {
			addr = cfg.Ports.Mock
		}
		jobs = append(jobs, health.watch(account.Code, interval, wake, func(ctx context.Context) bool {
			return httpCheck.ready(ctx, addr, "mock")
		}))
		var scope string
		for _, credential := range account.Credentials() {
			s := account
			s.Key = credential.Key
			var src scheduling.Source
			var err error
			if lab.Adaptive {
				src, err = repo.Credential(ctx, s.Code, credential.Alias, credential.Wallet, s.Adapter())
			} else {
				src, err = repo.Station(ctx, s.Code, s.Limit)
			}
			if err != nil {
				return nil, fmt.Errorf("station %s binding: %w", s.Code, err)
			}
			if scope != "" && src.Scope != scope {
				return nil, errors.New("cross-account credential")
			}
			if scope == "" && seen[src.Scope] {
				return nil, errors.New("stations must have independent scopes")
			}
			scope = src.Scope
			seen[src.Scope] = true
			var client provider.Client
			if lab.Tenants == nil {
				client, err = channel.Local(s.Adapter(), cfg.Ports)
			} else {
				client, err = channel.Station(s)
			}
			if err != nil {
				return nil, err
			}
			slots := &gate{check: func(ctx context.Context) (time.Duration, error) { return b.Peek(ctx, src.Scope, src.Credential) }}
			if lab.Policy != "" {
				views.sources = append(views.sources, src)
				slots.check = func(ctx context.Context) (time.Duration, error) { return views.peek(ctx, src) }
			}
			site := &outlet{station: dispatch.Station{Code: s.Code, Client: client}, source: src, health: health, budget: slots}
			sites = append(sites, site)
			var signal chan struct{}
			if credential.Events {
				if stream, ok := client.(provider.ReadyWatcher); ok {
					signal = make(chan struct{}, 1)
					feed := &readyFeed{source: src, alias: credential.Alias, stream: stream, repo: pollDB, signal: signal}
					repo.BindWatcher(src, feed.connected.Load)
					jobs = append(jobs, feed.run)
				}
			}
			poller := polling.NewBound(slotNotifier{pollDB, wake}, client, b, src)
			jobs = append(jobs, polls.Bind(src.Credential, "poll "+s.Code, 3, signal, slots.whenReady(poller.RunOnce))...)
		}
	}
	jobs = append(jobs, lifecycle.Loop("poll due", 200*time.Millisecond, nil, polls.Scan))
	link := signing.New(cfg.Ports.Origin(), cfg.Master).Link
	if lab.Policy != "" && lab.Tenants != nil {
		heartbeat, err := startTurns(ctx, repo)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, heartbeat)
	}
	hint := dispatchHint{check: repo.DispatchDue}
	send := func(ctx context.Context) error {
		if lab.Adaptive && lab.Policy != "" {
			if due, err := hint.ready(ctx); err != nil || !due {
				return err
			}
		}
		var available map[scheduling.Source]dispatch.Station
		var probeErr error
		if lab.Adaptive {
			// Poll windows affect the estimated in-flight target, never serve
			// as submit permits. Only health and the explicit 429 cooldown gate.
			available = make(map[scheduling.Source]dispatch.Station)
			for _, s := range sites {
				if s.health.ready() {
					available[s.source] = s.station
				}
			}
		} else {
			available, probeErr = candidates(ctx, sites)
		}
		var selector dispatch.FleetRepository = repo
		if lab.Policy != "" && len(available) > 0 {
			observed, err := views.read(ctx, false)
			// SQL selects by account. Expose only healthy credentials even
			// when a sibling Key in the same account passed its health check.
			windows := make(map[scheduling.Source]scheduling.Window, len(available))
			probeErr = errors.Join(probeErr, err)
			for src := range available {
				w, ok := observed[src]
				if !ok || w.CooldownMS > 0 || (!lab.Adaptive && (w.WaitMS > 0 || w.Remaining == 0)) {
					delete(available, src)
					continue
				}
				windows[src] = w
			}
			selector = &execution.Smart{Repository: repo, Policy: lab.Policy, Windows: windows}
		}
		dispatched, err := dispatch.DispatchOne(ctx, selector, available, link, media.ready())
		if dispatched {
			notify(wake)
		}
		return errors.Join(err, probeErr)
	}
	for i := range 3 {
		// One fast fallback per instance. The other two senders remain
		// event driven instead of running three identical polling loops.
		delay := 500 * time.Millisecond
		if lab.Policy != "" && i == 0 {
			delay = 50 * time.Millisecond
		}
		jobs = append(jobs, lifecycle.Loop("dispatch", delay, wake, send))
	}
	return jobs, nil
}
