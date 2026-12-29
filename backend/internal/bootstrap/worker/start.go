package worker

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"relay/db"
	"relay/internal/bootstrap/channel"
	"relay/internal/config"
	"relay/internal/domain/scheduling"
	"relay/internal/infrastructure/broker"
	"relay/internal/infrastructure/cache"
	"relay/internal/infrastructure/postgres"
	"relay/internal/infrastructure/ratelimit"
	"relay/internal/lifecycle"
	"relay/internal/repository/execution"
	"relay/internal/signing"
	"relay/internal/worker/dispatch"
	"relay/internal/worker/polling"
	"relay/internal/worker/recovery"
)

func Start(ctx context.Context, cfg config.Config, pool *pgxpool.Pool) error {
	lab, err := config.LoadLab(cfg.Root)
	if err != nil {
		return err
	}
	redis, err := cache.Open(ctx, cfg.Root)
	if err != nil {
		return err
	}
	defer redis.Close()
	vault, err := cfg.Vault()
	if err != nil {
		return err
	}
	repo := execution.New(pool, vault)
	wake := make(chan struct{}, 3)
	b := ratelimit.New(redis, string(db.Asset("poll_budget.lua")))
	if err := b.Warm(ctx); err != nil {
		return err
	}
	jobs := []lifecycle.Background{
		func(ctx context.Context) { broker.Run(ctx, pool, cfg.BrokerURL, wake) },
		lifecycle.Loop("recover", 4*time.Second, nil, recovery.New(repo).RunOnce),
	}
	if lab == nil {
		_, _, installed, err := postgres.LocalPokoo(ctx, pool)
		if err != nil {
			return err
		}
		if installed {
			policy, _, err := config.SingleSchedule()
			if err != nil {
				return err
			}
			lab = &config.Lab{Policy: policy, Adaptive: true, Stations: []config.Station{{Code: "STC-01"}, {Code: "POK-02"}}}
		}
	}
	if lab != nil {
		stationJobs, err := multiJobs(ctx, cfg, lab, repo, b, wake, int(pool.Stat().MaxConns()))
		if err != nil {
			return err
		}
		jobs = append(jobs, stationJobs...)
	} else {
		id, err := postgres.Local(ctx, pool, "")
		if err != nil {
			return err
		}
		client, err := channel.Local(id.Adapter, cfg.Ports)
		if err != nil {
			return err
		}
		slots := &gate{check: func(ctx context.Context) (time.Duration, error) { return b.Peek(ctx, id.Scope, id.Credential) }}
		checked := guarded(repo, cfg.Ports)
		checked.wake = wake
		sender := dispatch.New(checked, client, signing.New(cfg.Ports.Origin(), cfg.Master).Link, id.Scope)
		src := scheduling.Source{Scope: id.Scope, Credential: id.Credential}
		poller := polling.NewBound(slotNotifier{repo, wake}, client, b, src)
		run := slots.whenReady(sender.RunOnce)
		policy, _, err := config.SingleSchedule()
		if err != nil {
			return err
		}
		if config.SingleAdaptive() {
			repo.SetAdaptive(true)
			clients := map[scheduling.Source]dispatch.Station{src: {Code: "STC-01", Client: client}}
			link := signing.New(cfg.Ports.Origin(), cfg.Master).Link
			run = func(ctx context.Context) error {
				up, media := checked.check(ctx)
				if !up {
					return nil
				}
				window, err := b.Snapshot(ctx, src.Scope, src.Credential)
				if err != nil || window.CooldownMS > 0 {
					return err
				}
				selector := &execution.Smart{Repository: repo, Policy: policy, Windows: map[scheduling.Source]scheduling.Window{src: window}}
				ok, err := dispatch.DispatchOne(ctx, selector, clients, link, media)
				if ok {
					notify(wake)
				}
				return err
			}
		}
		for range 3 {
			jobs = append(jobs, lifecycle.Loop("dispatch", 500*time.Millisecond, wake, run),
				lifecycle.Loop("poll", 400*time.Millisecond, nil, slots.whenReady(poller.RunOnce)))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", lifecycle.Health("worker", ""))
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.Worker), mux, jobs...)
}
