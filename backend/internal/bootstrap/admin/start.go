package admin

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	boot "relay/internal/bootstrap/access"
	"relay/internal/bootstrap/channel"
	"relay/internal/config"
	"relay/internal/handler/access"
	"relay/internal/handler/admin"
	"relay/internal/infrastructure/cache"
	"relay/internal/infrastructure/postgres"
	"relay/internal/lifecycle"
	"relay/internal/middleware"
	"relay/internal/provider/accountread"
	"relay/internal/provider/publicstatus"
	portalrepo "relay/internal/repository/access"
	keys "relay/internal/repository/channelkeys"
	repo "relay/internal/repository/control"
	"relay/internal/repository/retail"
	"relay/internal/router"
	"relay/internal/service/channelkeys"
	"relay/internal/service/control"
	"relay/internal/service/customercatalog"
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
	feeds := publicstatus.New()
	var accounts *channelkeys.Service
	// An unavailable vault must not prevent local orders or public feeds.
	if vault, err := keys.Open(cfg.Root, cfg.Master); err == nil {
		defer vault.Close()
		accounts, _ = channelkeys.New(vault, accountread.WithPublic(feeds))
	}
	saleStore := retail.Store{DB: pool}
	catalog := customercatalog.New(feeds, accounts).WithPricing(saleStore)
	portal := boot.New(pool)
	r := router.AdminWithAuth(cfg.Ports, middleware.Admin(portal), id.StorageName(), func(g *gin.RouterGroup) {
		admin.New(service).Register(g, feeds)
		admin.RegisterAccounts(g, accounts)
		admin.RegisterPricing(g, catalog)
		admin.RegisterConversions(g, saleStore)
		g.GET("/pokoo/availability", gin.WrapF(pokooHandler(pool, cfg.Root)))
	})
	access.RegisterAdmin(r, portal)
	admin.RegisterCatalogWithAuth(r, middleware.Customer(portal), catalog)
	if err := service.SyncCatalog(ctx); err != nil {
		return err
	}
	jobs := []lifecycle.Background{lifecycle.Loop("catalog", time.Minute, nil, service.SyncCatalog),
		lifecycle.Loop("session cleanup", 15*time.Minute, nil, portalrepo.Store{DB: pool}.Prune)}
	if accounts != nil {
		jobs = append(jobs, accounts.Run)
	}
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
