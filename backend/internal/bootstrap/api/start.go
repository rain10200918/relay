package api

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gin-gonic/gin"
	boot "relay/internal/bootstrap/access"
	"relay/internal/config"
	"relay/internal/domain/identity"
	"relay/internal/handler/access"
	"relay/internal/handler/api"
	"relay/internal/infrastructure/postgres"
	"relay/internal/lifecycle"
	"relay/internal/middleware"
	repo "relay/internal/repository/order"
	"relay/internal/router"
	"relay/internal/service/order"
	"relay/internal/signing"
)

func Start(ctx context.Context, cfg config.Config, pool *pgxpool.Pool) error {
	id, err := postgres.Local(ctx, pool, cfg.CustomerKey)
	if err != nil {
		return err
	}
	signer := signing.New(cfg.Ports.Origin(), cfg.Master)
	lab, err := config.LoadLab(cfg.Root)
	if err != nil {
		return err
	}
	if lab != nil {
		tenants, err := postgres.LabTenants(ctx, pool, lab)
		if err != nil {
			return err
		}
		mux := &router.LabMux{}
		for i, t := range tenants {
			key := lab.Tenants[i].Key
			service := order.New(repo.New(pool, t.Tenant, t.APIKeyID), signer.Link)
			server := router.API(cfg.Ports, key, id.StorageName(), api.New(service).Register)
			if i == 0 {
				mux.Public = server
			}
			mux.Bind(key, server, postgres.LiveLabKey(pool, t, key))
		}
		return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.API), mux)
	}
	accounts := boot.New(pool)
	r := router.APIWithAuth(cfg.Ports, middleware.Customer(accounts), id.StorageName(), func(g *gin.RouterGroup) {
		api.RegisterPortal(g, func(p identity.Principal) *order.Service {
			return order.New(repo.New(pool, p.TenantID, p.KeyID), signer.ForTenant(p.TenantID).Link)
		})
	})
	access.RegisterCustomer(r, accounts)
	router.ForwardModels(r, cfg.Ports)
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.API), r)
}
