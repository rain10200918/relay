package admin

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/bootstrap/channel"
	"relay/internal/config"
	"relay/internal/handler/admin"
	"relay/internal/infrastructure/cache"
	"relay/internal/infrastructure/postgres"
	"relay/internal/lifecycle"
	repo "relay/internal/repository/control"
	"relay/internal/router"
	"relay/internal/service/control"
)

func Start(ctx context.Context, cfg config.Config, pool *pgxpool.Pool) error {
	lab, err := config.LoadLab(cfg.Root)
	if err != nil {
		return err
	}
	if lab != nil {
		return runLab(ctx, cfg, pool, lab)
	}
	id, err := postgres.Local(ctx, pool, "")
	if err != nil {
		return err
	}
	redis, err := cache.Open(ctx, cfg.Root)
	if err != nil {
		return err
	}
	defer redis.Close()
	client, err := channel.Local(id.Adapter, cfg.Ports)
	if err != nil {
		return err
	}
	store := repo.New(pool, id)
	policy, _, err := config.SingleSchedule()
	if err != nil {
		return err
	}
	store.SetPolicy(policy)
	service := control.New(store, cache.PollCounter{Redis: redis}, client, id.Scope)
	r := router.Admin(cfg.Ports, cfg.AdminKey, id.StorageName(), func(g *gin.RouterGroup) {
		admin.New(service).Register(g)
		g.GET("/pokoo/availability", gin.WrapF(pokooHandler(pool, cfg.Root)))
	})
	if err := service.SyncCatalog(ctx); err != nil {
		return err
	}
	jobs := []lifecycle.Background{lifecycle.Loop("catalog", time.Minute, nil, service.SyncCatalog)}
	scope, _, installed, err := postgres.LocalPokoo(ctx, pool)
	if err != nil {
		return err
	}
	if installed {
		pk, err := channel.Local("pokoo", cfg.Ports)
		if err != nil {
			return err
		}
		syncPK := func(ctx context.Context) error { return refreshLab(ctx, pool, pk, scope) }
		if err := syncPK(ctx); err != nil {
			return err
		}
		jobs = append(jobs, lifecycle.Loop("catalog POK-02", 30*time.Second, nil, syncPK))
	}
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.Admin), r, jobs...)
}
