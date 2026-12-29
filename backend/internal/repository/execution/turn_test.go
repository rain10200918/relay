package execution

import (
	"context"
	"os"
	"path/filepath"
	"relay/db"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTurnsDisabled(t *testing.T) {
	r := New(nil, nil)
	if ok, err := r.mayDispatch(t.Context(), nil); ok != anyTurn || err != nil {
		t.Fatal(ok, err)
	}
	if err := r.didDispatch(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterWorker(t.Context(), "worker3"); err == nil {
		t.Fatal("expected unknown worker error")
	}
}

func TestTurnGrace(t *testing.T) {
	w := new(turnRegistration)
	start := time.Now()
	if w.waited(1, start) || w.waited(1, start.Add(49*time.Millisecond)) ||
		!w.waited(1, start.Add(50*time.Millisecond)) || w.waited(2, start.Add(time.Second)) {
		t.Fatal("grace must be bounded and reset when a new permit is issued")
	}
}

// Opt in with an isolated Unix socket and an empty relay_test_turns database.
func TestTurnsPostgres(t *testing.T) {
	dir := os.Getenv("RELAY_TURNS_TEST_SOCKET")
	if dir == "" {
		t.Skip("requires a private temporary PostgreSQL cluster")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("expected private socket directory")
	}
	cfg, err := pgxpool.ParseConfig("dbname=relay_test_turns sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = dir
	cfg.ConnConfig.Fallbacks = nil
	schema := pgx.Identifier{"turn_" + uuid.NewString()}.Sanitize()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",pg_catalog"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "250ms"
	cfg.MaxConns = 3
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("create schema " + schema)
	defer exec("drop schema " + schema + " cascade")
	exec(`create table dispatch_groups(group_key text primary key);
		insert into dispatch_groups values('main');
		create table dispatch_queue(group_key text, due_at timestamptz, failover boolean default false);
		create table provider_scopes(scope_bucket int);
		insert into provider_scopes values(1);
		create table quota_buckets(id int, occupied int, max_active int);
		insert into quota_buckets values(1, 1, 1)`)
	ddl := string(db.Asset("18_scheduling.sql"))
	exec(ddl[strings.Index(ddl, "CREATE TABLE"):strings.Index(ddl, "CREATE OR REPLACE")])
	fixture, err := os.ReadFile("../../../testkit/multi/turn.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(fixture))
	a, b := New(pool, nil), New(pool, nil)
	if err := a.RegisterWorker(ctx, "worker1"); err != nil {
		t.Fatal(err)
	}
	if err := b.RegisterWorker(ctx, "worker2"); err != nil {
		t.Fatal(err)
	}
	check := func(r *Repository, allow, commit bool) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		turn, err := r.mayDispatch(ctx, tx)
		if err != nil || turn == recoveryOnly || (turn == anyTurn) != allow {
			t.Fatalf("%s: turn=%v, allow=%t, err=%v", r.turns.id, turn, allow, err)
		}
		if turn == anyTurn {
			if err := r.didDispatch(ctx, tx); err != nil {
				t.Fatal(err)
			}
		}
		if commit {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(a, false, true)
	exec("insert into dispatch_queue values('main', now())")
	check(b, false, true)
	exec("update quota_buckets set occupied=0")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if ok, err := a.mayDispatch(ctx, tx); ok != anyTurn || err != nil {
		t.Fatal(ok, err)
	}
	check(b, false, true) // competing lock must be skipped, not waited on
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	check(a, true, false) // rolled back permit must not count
	for range 8 {
		check(a, true, true)
		check(a, false, true)
		check(b, true, true)
		check(b, false, true)
	}
	exec("update dispatch_workers set seen_at=now()-interval '2 seconds' where worker_id='worker1'")
	for range 5 {
		check(b, true, true)
	}
	if err := a.Heartbeat(ctx); err != nil {
		t.Fatal(err)
	}
	check(a, true, true)
	check(a, true, true)
	check(a, false, true) // catch-up bounded after downtime
	var issued, lead int
	if err := pool.QueryRow(ctx, "select issued,lead from dispatch_turn").Scan(&issued, &lead); err != nil || issued != 23 || lead != 0 {
		t.Fatalf("issued=%d lead=%d err=%v", issued, lead, err)
	}
	// Worker A has just taken the normal turn. A *due* retry may immediately
	// try pick_fair, but a future retry must not wake up the leading worker.
	for _, tc := range []struct {
		due  string
		want dispatchTurn
	}{
		{"now()+interval '1 minute'", noTurn},
		{"now()", recoveryOnly},
	} {
		exec("insert into dispatch_queue values('main'," + tc.due + ",true)")
		exec("update dispatch_turn set issued=issued+1")
		if err := b.Heartbeat(ctx); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			turn, err := a.mayDispatch(ctx, tx)
			if err == nil && turn != tc.want {
				t.Errorf("due %s: turn %v, want %v", tc.due, turn, tc.want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		exec("delete from dispatch_queue where failover")
	}
}
