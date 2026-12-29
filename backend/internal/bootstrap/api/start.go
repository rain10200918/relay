package api

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/config"
	"relay/internal/handler/api"
	"relay/internal/infrastructure/postgres"
	"relay/internal/lifecycle"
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
	service := order.New(repo.New(pool, id.Tenant, id.APIKeyID), signer.Link)
	r := router.API(cfg.Ports, cfg.CustomerKey, id.StorageName(), api.New(service).Register)
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.API), r)
}
