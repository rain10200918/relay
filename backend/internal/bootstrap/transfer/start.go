package transfer

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/bootstrap/access"
	"relay/internal/bootstrap/channel"
	"relay/internal/config"
	"relay/internal/handler/media"
	"relay/internal/infrastructure/postgres"
	"relay/internal/infrastructure/storage"
	"relay/internal/lifecycle"
	"relay/internal/middleware"
	"relay/internal/pokoodata"
	repo "relay/internal/repository/asset"
	"relay/internal/router"
	"relay/internal/service/asset"
	"relay/internal/signing"
	"relay/internal/worker/transfer"
)

// FileHandler composes the customer gateway independently of transfer loops.
func FileHandler(cfg config.Config, pool *pgxpool.Pool, store *storage.Store, node string) http.Handler {
	signer := signing.New(cfg.Ports.Origin(), cfg.Master)
	inputs := asset.New(repo.NewWorkerInputs(pool, node), store, signer)
	current := func(c *gin.Context) string { return middleware.Current(c).TenantID }
	customer := func(tenant string) *asset.Service {
		return asset.New(repo.New(pool, tenant, node), store, signer.ForTenant(tenant))
	}
	return router.TransferWithAuth(cfg.Ports, middleware.Customer(access.New(pool)), store.Driver(),
		media.RegisterCustomers(current, customer, inputs))
}

func Start(ctx context.Context, cfg config.Config, pool *pgxpool.Pool) error {
	migrate := flag.Bool("migrate", false, "initialize or upgrade the local database and exit")
	flag.Parse()
	store, err := storage.New(cfg.Root)
	if err != nil {
		return err
	}
	if *migrate {
		if err = postgres.Migrate(ctx, pool, cfg.CustomerKey, store.Endpoint(), store.Bucket()); err != nil {
			return err
		}
	}
	id, err := postgres.Local(ctx, pool, cfg.CustomerKey)
	if err != nil {
		return err
	}
	if id.Endpoint != store.Endpoint() || id.Bucket != store.Bucket() {
		return errors.New("storage binding mismatch: check original endpoint and bucket")
	}
	if *migrate {
		if os.Getenv("RELAY_MULTI_LAB") == "1" {
			return nil
		}
		_, limit, err := config.SingleSchedule()
		if err != nil {
			return err
		}
		if os.Getenv("RELAY_POKOO_MOCK") == "1" {
			if limit == 0 {
				limit = 96
			}
			if _, err = pool.Exec(ctx, "select init_pokoo_local($1::jsonb,$2)", pokoodata.Catalog, limit); err != nil {
				return err
			}
		}
		if limit == 0 {
			return err
		}
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "select set_scope_capacity($1,$2)", id.Scope, limit); err != nil {
				return err
			}
			// The account ceiling handles any downward drain. Keep an
			// existing higher key ceiling so old reservations stay valid.
			_, err := tx.Exec(ctx, `update quota_buckets set max_active=$2
                where id=(select key_bucket from provider_credentials where id=$1)
                and max_active<$2`, id.Credential, limit)
			return err
		})
	}
	vault, err := cfg.Vault()
	if err != nil {
		return err
	}
	lab, err := config.LoadLab(cfg.Root)
	if err != nil {
		return err
	}
	if lab != nil {
		return serveLab(ctx, cfg, pool, id, lab, vault, store)
	}
	client, err := channel.Local(id.Adapter, cfg.Ports)
	if err != nil {
		return err
	}
	r := FileHandler(cfg, pool, store, id.Node)
	bound := repo.NewCustomerStation(pool, id.Node, id.Credential)
	mover := transfer.New(bound, store, vault, client)
	loop := lifecycle.Loop("transfer", time.Second, nil, mover.RunOnce)
	jobs := []lifecycle.Background{loop, loop}
	_, credential, installed, err := postgres.LocalPokoo(ctx, pool)
	if err != nil {
		return err
	}
	if installed {
		pk, err := channel.Local("pokoo", cfg.Ports)
		if err != nil {
			return err
		}
		binding := repo.NewCustomerStation(pool, id.Node, credential)
		jobs = append(jobs, lifecycle.Loop("transfer-pokoo", 250*time.Millisecond, nil, transfer.New(binding, store, vault, pk).RunOnce))
	}
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.Transfer), r, jobs...)
}
