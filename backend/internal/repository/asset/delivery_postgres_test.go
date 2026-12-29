package asset

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/domain/media"
)

// Use the isolated recovery fixture, with session-local tables only.
func isolatedPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dir := os.Getenv("RELAY_RECOVERY_TEST_SOCKET")
	name := os.Getenv("PGDATABASE")
	tcp := regexp.MustCompile(`^cp_test_[0-9]+$`).MatchString(name) &&
		os.Getenv("PGHOST") == "127.0.0.1" && os.Getenv("PGPORT") == "58439" &&
		os.Getenv("PGUSER") == "relay" && (os.Getenv("CAP_PG_TCP") == "1" || dir != "")
	if !tcp && dir == "" {
		t.Skip("requires the isolated recovery PostgreSQL fixture")
	}
	if !tcp && !filepath.IsAbs(dir) {
		t.Fatal("expected absolute socket directory")
	}
	cfg, err := pgxpool.ParseConfig("dbname=relay_test_recovery sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = dir
	cfg.ConnConfig.Fallbacks = nil
	if tcp {
		cfg.ConnConfig.Host, cfg.ConnConfig.Port, cfg.ConnConfig.Database = "127.0.0.1", 58439, name
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp,pg_catalog"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return ctx, pool
}

func TestDeliveryDeadlinePostgres(t *testing.T) {
	ctx, pool := isolatedPool(t)
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`create temp table tasks(id text,tenant_id text,status text,deadline timestamptz);
		create temp table attempts(id text,task_id text,version_id text,model_id text);
		create temp table provider_bindings(version_id text,credential_id text);
		create temp table models(id text,media text);
		create temp table app_delivery(attempt_id text,tries int,retry_at timestamptz,done_at timestamptz,last_error text,sealed_url bytea);
		insert into provider_bindings values ('version','key');
		insert into models values ('model','video');
		insert into tasks values ('expired','tenant','transferring',now()-interval '1 minute'),
			('live','tenant','transferring',now()+interval '1 hour');
		insert into attempts select id,id,'version','model' from tasks;
		insert into app_delivery select id,0,deadline-interval '2 hours',null,null,'sealed' from tasks`)
	owner := New(pool, "tenant", "node")
	station := NewStation(pool, "node", "key", map[string]*Repository{"tenant": owner})
	for _, claim := range []func(context.Context, time.Duration) (*media.Delivery, error){
		owner.ClaimDelivery, station.ClaimDelivery,
	} {
		exec("update tasks set deadline=now()+interval '1 hour' where id='live'")
		exec("update app_delivery set retry_at=now()-interval '1 minute',tries=0 where attempt_id='live'")
		if hints, err := DeliveryDue(ctx, pool); err != nil || hints["key"] != 1 {
			t.Fatal("missing live hint", hints, err)
		}
		// Expire after scanning but before claiming. Recovery has not run yet.
		exec("update tasks set deadline=clock_timestamp() where id='live'")
		if job, err := claim(ctx, time.Minute); err != nil || job != nil {
			t.Fatal("stale hint claimed expired delivery", job, err)
		}
		if hints, err := DeliveryDue(ctx, pool); err != nil || len(hints) != 0 {
			t.Fatal("expired task kept waking transfer", hints, err)
		}
		exec("update tasks set deadline=now()+interval '1 hour' where id='live'")
		job, err := claim(ctx, time.Minute)
		if err != nil || job == nil || job.TaskID != "live" || job.Lease != 1 {
			t.Fatal("expired head blocked or consumed live lease", job, err)
		}
	}
	// A newly registered tenant is not in the lab's allowlist. Its delivery
	// must still be claimed and guarded by the customer transfer station.
	const ownerID = "f0f107a7-af16-4900-9c40-b7077fcf21db"
	exec("update tasks set tenant_id='" + ownerID + "' where id='live'")
	exec("update app_delivery set retry_at=now() where attempt_id='live'")
	if job, err := station.ClaimDelivery(ctx, time.Minute); err != nil || job != nil {
		t.Fatal("lab claimed a nonlab tenant", job, err)
	}
	customers := NewCustomerStation(pool, "node", "key")
	job, err := customers.ClaimDelivery(ctx, time.Minute)
	if err != nil || job == nil || job.TenantID != ownerID {
		t.Fatal("customer station lost delivery owner", job, err)
	}
	forged := *job
	forged.TenantID = "85dc65c7-0d8c-4f31-9a5d-dbe1757a35af"
	if err := customers.RenewDelivery(ctx, forged, time.Minute); !errors.Is(err, errLeaseLost) {
		t.Fatal("wrong tenant extended lease", err)
	}
	if err := customers.RetryDelivery(ctx, forged, time.Minute); err != nil {
		t.Fatal(err)
	}
	forged = *job
	forged.TaskID = "expired"
	if err := customers.RenewDelivery(ctx, forged, time.Minute); !errors.Is(err, errLeaseLost) {
		t.Fatal("wrong task extended lease", err)
	}
	if err := customers.RenewDelivery(ctx, *job, time.Minute); err != nil {
		t.Fatal("owner failed to extend lease", err)
	}
}
