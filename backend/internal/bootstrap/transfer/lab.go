package transfer

import (
	"context"
	"crypto/cipher"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/semaphore"

	"relay/internal/bootstrap/channel"
	"relay/internal/bootstrap/due"
	"relay/internal/config"
	"relay/internal/handler/media"
	"relay/internal/infrastructure/postgres"
	"relay/internal/infrastructure/storage"
	"relay/internal/lifecycle"
	repo "relay/internal/repository/asset"
	"relay/internal/router"
	"relay/internal/service/asset"
	"relay/internal/signing"
	"relay/internal/worker/transfer"
)

// Allow at most one additional download or settlement per decoder.
const maxDeliveries = 8

func boundedDelivery(slots *semaphore.Weighted, run func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		// Equal-weight FIFO waiters hold neither a lease nor a DB connection.
		// Only RunOnce may claim a job and start the transfer deadline.
		if err := slots.Acquire(ctx, 1); err != nil {
			return err
		}
		defer slots.Release(1)
		if err := ctx.Err(); err != nil {
			return err
		}
		return run(ctx)
	}
}

func serveLab(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, id postgres.Identity, lab *config.Lab, vault cipher.AEAD, store *storage.Store) error {
	tenants, err := postgres.LabTenants(ctx, pool, lab)
	if err != nil {
		return err
	}
	signer := signing.New(cfg.Ports.Origin(), cfg.Master)
	owners := make(map[string]*repo.Repository)
	servers := make(map[string]http.Handler)
	mux := &router.LabMux{}
	for i, t := range tenants {
		key := lab.Tenants[i].Key
		owner := repo.New(pool, t.Tenant, id.Node)
		owners[t.Tenant] = owner
		service := asset.New(owner, store, signer)
		server := router.Transfer(cfg.Ports, key, store.Driver(), media.New(service).Register)
		servers[t.Tenant] = server
		mux.Bind(key, server, postgres.LiveLabKey(pool, t, key))
	}
	// Signed transfers are capabilities used by upstreams without customer
	// keys. Authenticate the signed path before even looking up the owner.
	mux.Public = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			servers[tenants[0].Tenant].ServeHTTP(w, r)
			return
		}
		file := strings.TrimPrefix(r.URL.Path, "/objects/")
		if !signer.Verify(r.Method, file, r.URL.Query().Get("expires"), r.URL.Query().Get("sig")) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var tenant string
		err := pool.QueryRow(r.Context(), "select tenant_id::text from media_files where id=$1 and node_id=$2", file, id.Node).Scan(&tenant)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if server := servers[tenant]; server != nil {
			server.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
	jobs := make([]lifecycle.Background, 0, len(lab.Stations))
	deliveries := due.New(func(ctx context.Context) (map[string]int, error) {
		return repo.DeliveryDue(ctx, pool)
	})
	slots := semaphore.NewWeighted(int64(min(maxDeliveries, 2*store.InspectionSlots())))
	for _, station := range lab.Stations {
		for _, key := range station.Credentials() {
			// Resolve only the identity. A disabled route must not strand an
			// existing receipt or send it to a different key on the same host.
			var credential string
			err := pool.QueryRow(ctx, `select c.id::text from channels ch
				join accounts a on a.channel_id=ch.id join provider_credentials c on c.account_id=a.id
				where ch.adapter=$3 and ch.code=$1 and a.alias=$2`, station.Code, key.Alias, station.Adapter()).Scan(&credential)
			if err != nil {
				return err
			}
			site := station
			site.Key = key.Key
			client, err := channel.Station(site)
			if err != nil {
				return err
			}
			mover := transfer.New(repo.NewStation(pool, id.Node, credential, owners), store, vault, client)
			jobs = append(jobs, deliveries.Bind(credential, "transfer-"+station.Code+"-"+key.Alias, 1, nil, boundedDelivery(slots, mover.RunOnce))...)
		}
	}
	jobs = append(jobs, lifecycle.Loop("transfer due", 200*time.Millisecond, nil, deliveries.Scan))
	return lifecycle.Serve(ctx, cfg.Ports.Bind(cfg.Ports.Transfer), mux, jobs...)
}
