package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"relay/db"
	"relay/internal/domain/scheduling"
	"relay/internal/pokoodata"
	"relay/internal/provider"
)

// Opt in with RELAY_RECOVERY_TEST_SOCKET pointing at an isolated Unix socket.
// Use an empty relay_test_recovery database with the migrations already installed.
func TestRecoveryPostgres(t *testing.T) {
	dir := os.Getenv("RELAY_RECOVERY_TEST_SOCKET")
	if dir == "" {
		t.Skip("requires a private temporary PostgreSQL cluster")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("expected private socket directory")
	}
	cfg, err := pgxpool.ParseConfig("dbname=relay_test_recovery sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host = dir
	cfg.ConnConfig.Fallbacks = nil
	cfg.ConnConfig.RuntimeParams["search_path"] = "relay,pg_catalog"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "1500ms"
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: got %d want %d, err=%v", query, n, want, err)
		}
	}
	count("select count(*) from tenants", 0)
	exec("select init_local($1,uuid_send(gen_random_uuid()),'file://local','local')", db.Asset("catalog.json"))
	t.Run("replayed local acceptance is fenced by the original receipt", func(t *testing.T) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, `do $$
		declare tid uuid; aid uuid; gen bigint; vid uuid;
		begin
		 select admit_local(k.tenant_id,k.id,'receipt-persist',m.id,'video',
		   '{"prompt":"local","duration":15,"resolution":"720p"}',7500000)
		 into strict tid from api_keys k cross join models m where m.code='seedance-2.6';
		 delete from dispatch_queue where task_id=tid;
		 select id into strict vid from route_versions where upstream_model='SEEDANCE_26_V3';
		 aid:=reserve_dispatch(tid,vid,550000,repeat('a',64));
		 gen:=claim_send(aid,'worker');
		 perform seal_provider_request(aid,'worker',gen,repeat('a',64),repeat('b',64),'vault://test/sealed');
		 perform consume_dispatch(authorize_dispatch(aid,'worker',gen),repeat('b',64));
		end $$`)
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err = tx.QueryRow(ctx, "select id::text from attempts").Scan(&id); err != nil {
			t.Fatal(err)
		}
		res := provider.Result{Status: "accepted", ID: "local_123"}
		proof, err := evidence("post", res)
		if err != nil {
			t.Fatal(err)
		}
		if found, e := receivedSubmit(ctx, tx, id, res, proof); e != nil || found {
			t.Fatal(found, e)
		}
		if _, err = tx.Exec(ctx, "select converge_dispatch($1,'submit','accepted',$2,$3,false)", id, proof, res.ID); err != nil {
			t.Fatal(err)
		}
		if found, e := receivedSubmit(ctx, tx, id, res, proof); e != nil || !found {
			t.Fatal(found, e)
		}
		// Both offers on the same Key must see the one due attempt, not
		// one per tariff. A future poll must not remove an idle lane.
		var probe, scope string
		if err = tx.QueryRow(ctx, `select admit_local(k.tenant_id,k.id,'pressure-probe',m.id,'video',
			'{"prompt":"pressure","duration":5,"resolution":"720p"}',null)::text,s.id::text
			from api_keys k cross join models m cross join provider_scopes s where m.code='seedance-2.6'`).Scan(&probe, &scope); err != nil {
			t.Fatal(err)
		}
		for _, delta := range []int{-60, 60} {
			if _, err = tx.Exec(ctx, `update attempts set next_poll_at=clock_timestamp()+make_interval(secs=>$2::int) where id=$1`, id, delta); err != nil {
				t.Fatal(err)
			}
			var expected int
			if err = tx.QueryRow(ctx, "select due_count from poll_pressure where scope_id=$1", scope).Scan(&expected); err != nil || (delta < 0) != (expected == 1) {
				t.Fatalf("poll_pressure delta=%d due=%d err=%v", delta, expected, err)
			}
			var options []scheduling.Option
			if err = tx.QueryRow(ctx, adaptiveRoute, probe, []string{scope}).Scan(nil, nil, nil, &options); err != nil || len(options) != 2 {
				t.Fatalf("due probe offers=%d err=%v", len(options), err)
			}
			for _, o := range options {
				if o.Due != expected || o.FreshDue {
					t.Fatalf("pressure mismatch: %+v, expected %d due", o, expected)
				}
			}
		}
		if found, e := receivedSubmit(ctx, tx, id, res, proof+"-changed"); e == nil || found {
			t.Fatal("conflict accepted")
		}
		res.ID = "different"
		if found, e := receivedSubmit(ctx, tx, id, res, proof); e == nil || found {
			t.Fatal("identity changed")
		}
	})
	t.Run("confirmed rejection survives station shutdown", func(t *testing.T) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "select init_pokoo_local($1::jsonb,96)", pokoodata.Catalog); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `do $$
		declare tid uuid; aid uuid; gen bigint; version_id uuid; acct uuid;
		begin
		 select admit_local(k.tenant_id,k.id,'closed-origin',m.id,'video',
		   '{"prompt":"local","duration":15,"resolution":"720p"}',7500000)
		 into strict tid from api_keys k cross join models m where m.code='seedance-2.6';
		 delete from dispatch_queue where task_id=tid;
		 select id,account_id into strict version_id,acct from route_versions where upstream_model='SEEDANCE_26_V3';
		 aid:=reserve_dispatch(tid,version_id,550000,repeat('a',64));
		 gen:=claim_send(aid,'worker');
		 perform seal_provider_request(aid,'worker',gen,repeat('a',64),repeat('b',64),'vault://test/sealed');
		 perform consume_dispatch(authorize_dispatch(aid,'worker',gen),repeat('b',64));
		 perform confirm_native(aid,acct,0,0,1,'no-charge');
		 perform converge_dispatch(aid,'submit','rejected','mock:declined',null,true);
		 update channels set enabled=false where code='STC-01';
		 update quota_buckets set occupied=12 where id in (
		   select unnest(array[s.scope_bucket,c.key_bucket]) from provider_scopes s
		   join provider_credentials c on c.scope_id=s.id where s.provider_code='pokoo');
		end $$`); err != nil {
			t.Fatal(err)
		}
		var src scheduling.Source
		var order string
		if err = tx.QueryRow(ctx, `select s.id::text,c.id::text,t.id::text from provider_scopes s
		 join provider_credentials c on c.scope_id=s.id cross join tasks t
		 where t.idem_key='closed-origin' and s.provider_code='pokoo'`).Scan(&src.Scope, &src.Credential, &order); err != nil {
			t.Fatal(err)
		}
		s := &Smart{Repository: New(pool, nil), Policy: "cost", Windows: map[scheduling.Source]scheduling.Window{src: {Remaining: 60}}}
		s.SetAdaptive(true)
		scopes := []string{src.Scope}
		route, _, cost, _, err := s.choose(ctx, tx, order, scopes)
		if err != nil || route.Source != src || cost != 6000000 || len(route.Candidates) != 1 ||
			!route.Candidates[0].Metrics.Failover || route.Candidates[0].Metrics.RejectedAdapter != "starcreate" || route.Candidates[0].Metrics.Target != 15 {
			t.Fatalf("expected recovery slot: %+v, %v", route, err)
		}
		if _, err = tx.Exec(ctx, "update provider_scopes set failover_slots=0 where provider_code='pokoo'"); err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, err = s.choose(ctx, tx, order, scopes); !errors.Is(err, errWindowFull) {
			t.Fatalf("disabled recovery capacity ignored: %v", err)
		}
		// Exercise the short retry window and its decay against one real,
		// confirmed refusal. Use explicit timestamps instead of sleeping.
		for _, tc := range []struct {
			offset string
			wantMS int64
		}{
			{"1 minute", RetryPulse.Milliseconds()},
			{"-1 minute", 80},
		} {
			if _, err = tx.Exec(ctx, "update attempts set finished_at=clock_timestamp()+$1::text::interval where task_id=$2", tc.offset, order); err != nil {
				t.Fatal(err)
			}
			var queued bool
			var ms int64
			if err = tx.QueryRow(ctx, requeueWindow, order, RetryPulse.Milliseconds()).Scan(&queued, &ms); err != nil || !queued || ms != tc.wantMS {
				t.Fatalf("recovery requeue=%t delay=%d want=%d error=%v", queued, ms, tc.wantMS, err)
			}
			if _, err = tx.Exec(ctx, "update dispatch_queue set due_at=now() where task_id=$1", order); err != nil {
				t.Fatal(err)
			}
			if id, err := pickTurn(ctx, tx, scopes, recoveryOnly); err != nil || id != order {
				t.Fatalf("confirmed recovery order=%s err=%v", id, err)
			}
		}
	})
	exec(`select admit_local(k.tenant_id,k.id,'case-'||i,m.id,'video',
           '{"duration":5,"prompt":"test","resolution":"720p","references":[]}',null)
           from api_keys k cross join models m cross join generate_series(1,55) i where m.code='seedance-2.6'`)
	// Verify pgx's array and typed JSON decoding in the production route
	// query without consuming a ticket from the recovery fixture.
	t.Run("station selection", func(t *testing.T) {
		src, err := New(pool, nil).Station(ctx, "STC-01", 8)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var id string
		if err = tx.QueryRow(ctx, readyOrder, []string{"00000000-0000-0000-0000-000000000000"}).Scan(&id); err != nil || id != "" {
			t.Fatalf("unconfigured station consumed queue item: %s, %v", id, err)
		}
		scopes := []string{src.Scope}
		// Simulate a stale recovery hint. An ordinary order and its cursor
		// must both survive even though pick_fair already consumed a ticket.
		err = pgx.BeginFunc(ctx, tx, func(nested pgx.Tx) error {
			_, err := pickTurn(ctx, nested, scopes, recoveryOnly)
			return err
		})
		if !errors.Is(err, errYieldTurn) {
			t.Fatalf("unexpected ordinary turn: %v", err)
		}
		var left int
		if err := tx.QueryRow(ctx, "select count(*) from dispatch_queue").Scan(&left); err != nil || left != 55 {
			t.Fatalf("queue after recovery yield=%d error=%v", left, err)
		}
		if err = tx.QueryRow(ctx, readyOrder, scopes).Scan(&id); err != nil || id == "" {
			t.Fatalf("no queue ticket: %v", err)
		}
		var route scheduling.Route
		var version string
		var cost int64
		var manifest []byte
		if err = tx.QueryRow(ctx, bestRoute, id, scopes).Scan(&route.Input, &route.Media, &route.Model, &version, &cost, &manifest,
			&route.Source.Scope, &route.Source.Credential, &route.Candidates); err != nil {
			t.Fatal(err)
		}
		if route.Source != src || len(route.Candidates) != 2 || route.Candidates[0].Site != "STC-01" || route.Candidates[0].Model != route.Model ||
			route.Candidates[0].Cost != cost || cost != 175000 || route.Candidates[1].Cost != 550000 {
			t.Fatalf("invalid ordered candidates: %+v", route.Candidates)
		}
		// Both tariffs use the same order evidence and active credential.
		// Deduplicating budget and scope arguments must keep both candidates.
		s := &Smart{Repository: New(pool, nil), Policy: "cost", Windows: map[scheduling.Source]scheduling.Window{src: {Remaining: 60}}}
		s.SetAdaptive(true)
		smart, selected, quote, _, err := s.choose(ctx, tx, id, scopes)
		if err != nil || selected != version || quote != cost || smart.Source != src || len(smart.Candidates) != 2 {
			t.Fatalf("adaptive quote differs from ordinary quote: %+v, %v", smart, err)
		}
		for _, candidate := range smart.Candidates {
			if candidate.Metrics == nil || candidate.Metrics.Keys != 1 {
				t.Fatal("enabled keys multiplied by tariffs", candidate)
			}
		}
		// Compare the set-based quote against the sealed quote, including
		// a repeated scope and the per-video vs per-second price branches.
		var total, matching int
		err = tx.QueryRow(ctx, pricedRoutes+`
			select count(*),count(*) filter(where
				e.cost=(preview_native(v.price_id,t.params,t.ds)->>'cap_mu')::bigint
				and route_fits(v.id,t.params)
				and route_margin_ok(v.id,e.cost,b.floor_mu,b.prior_mu)
				and e.enabled_keys=1)
			from eligible e join route_versions v on v.id=e.version::uuid
			cross join request t cross join order_budget b`, id, []string{src.Scope, src.Scope}).Scan(&total, &matching)
		if err != nil || total != 2 || matching != total {
			t.Fatalf("snapshot candidates=%d sealed matches=%d error=%v", total, matching, err)
		}
		if _, err = tx.Exec(ctx, "savepoint margin_change"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `update routes set policy=policy || '{"margin_bps":10000}'
			where current_version=$1`, version); err != nil {
			t.Fatal(err)
		}
		alt, altVersion, altCost, _, err := s.choose(ctx, tx, id, scopes)
		if err != nil || altVersion == version || altCost != 550000 || len(alt.Candidates) != 1 {
			t.Fatalf("live margin change ignored: %+v, %v", alt, err)
		}
		if _, err = tx.Exec(ctx, "rollback to savepoint margin_change"); err != nil {
			t.Fatal(err)
		}
		// The unaffordable lane should never enter margin evaluation.
		if _, err = tx.Exec(ctx, `update funding_pools set approved_mu=200000;
			update routes set policy=policy || '{"margin_bps":"invalid"}' where lane='SEEDANCE_26_V3'`); err != nil {
			t.Fatal(err)
		}
		only, selected, quote, _, err := s.choose(ctx, tx, id, scopes)
		if err != nil || selected != version || quote != cost || len(only.Candidates) != 1 {
			t.Fatalf("unaffordable lane blocked an eligible offer: %+v, %v", only, err)
		}
		if _, err = tx.Exec(ctx, "rollback to savepoint margin_change"); err != nil {
			t.Fatal(err)
		}
		// Publish a real revision covering only the reference-video tier.
		// The catalog still supports 720p. Ordinary orders must skip this
		// price without mutating the sealed tariff or substituting a tier.
		if _, err = tx.Exec(ctx, `do $$
		declare prev route_versions%rowtype; buy uuid; ver uuid;
		begin
		 select v.* into strict prev from route_versions v join routes r on r.current_version=v.id
		   where v.upstream_model='SEEDANCE_26_SECONDS';
		 insert into price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
		   select model_id,side,rule_code,revision+1,terms,valid_from,source from price_versions
		   where id=prev.price_id returning id into buy;
		 insert into native_tariffs(price_id,account_id,upstream_model,catalog_digest,rate_id,billing,tiers,tick)
		   select buy,account_id,upstream_model,catalog_digest,rate_id,billing,tiers-'720p',tick
		   from native_tariffs where price_id=prev.price_id;
		 insert into route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id,evidence)
		   values(prev.route_id,prev.model_id,prev.revision+1,prev.upstream_model,prev.endpoint,
		          prev.adapter_revision,prev.features,buy,prev.evidence) returning id into ver;
		 insert into provider_bindings(version_id,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref)
		   select ver,credential_id,scope_id,catalog_id,upstream_model,read_window_s,approval_ref
		   from provider_bindings where version_id=prev.id;
		 insert into route_limits select ver,bucket_id from route_limits where version_id=prev.id;
		 insert into route_health(version_id,breaker,observed_at,price_checked_at,stats) values(ver,'closed',now(),now(),'{}');
		 update routes set current_version=ver where id=prev.route_id;
		end $$`); err != nil {
			t.Fatal(err)
		}
		only, selected, quote, _, err = s.choose(ctx, tx, id, scopes)
		if err != nil || selected != altVersion || quote != altCost || len(only.Candidates) != 1 {
			t.Fatalf("missing tier blocked the approved offer: %+v, %v", only, err)
		}
		if _, err = tx.Exec(ctx, "rollback to savepoint margin_change"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, "savepoint open_hold"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `select reserve_dispatch($1,$2,$3,repeat('c',64),'[]')`, id, version, cost); err != nil {
			t.Fatal(err)
		}
		var allowed bool
		if err = tx.QueryRow(ctx, `select exists(select from route_order_budget($1)) or route_affordable($1,$2,$3)`, id, version, cost).Scan(&allowed); err != nil || allowed {
			t.Fatalf("unresolved provider hold authorized dispatch: %t, %v", allowed, err)
		}
		if _, err = tx.Exec(ctx, "rollback to savepoint open_hold"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, "update funding_pools set approved_mu=1"); err != nil {
			t.Fatal(err)
		}
		if err = tx.QueryRow(ctx, bestRoute, id, scopes).Scan(nil, nil, nil, nil, nil, nil, nil, nil, nil); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("exhausted procurement allowed: %v", err)
		}
	})
	exec(`select reserve_dispatch(pick_fair('main'),v.id,175000,'test','[]')
          from route_versions v where upstream_model='SEEDANCE_26_SECONDS'`)
	// An aged reservation with a still-live send permit must remain unresolved.
	exec("update attempts set created_at=now()-interval '40 seconds'")
	exec("update tasks set queue_deadline=now()-interval '1 second' where idem_key<>'case-55'")
	exec("delete from dispatch_queue where task_id=(select id from tasks where idem_key='case-55')")
	repo := New(pool, nil)
	if err := repo.RecoverDispatch(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from attempts where state='reserved'", 1)
	// Simulate a cancellation that has locked one order but not the ledger.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var locked string
	err = tx.QueryRow(ctx, `select id::text from tasks where idem_key<>'case-55' and id not in
            (select task_id from attempts) order by deadline,id limit 1 for update`).Scan(&locked)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.ExpireOrders(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from tasks where status='failed'", 50)
	if err = repo.ExpireOrders(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from tasks where status='failed'", 52)
	if _, err = tx.Exec(ctx, "select request_cancel($1)", locked); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from tasks where status='canceled'", 1)
	exec("update dispatch_tickets set reserve_until=now()-interval '1 second'")
	if err = repo.RecoverDispatch(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from attempts where state='voided'", 1)
	count("select count(*) from tasks where status='failed'", 53)
	if err = repo.RequeueWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from dispatch_queue q join tasks t on t.id=q.task_id where t.idem_key='case-55'", 1)
	count("select count(*) from wallet_entries where kind='release'", 54)
	count("select count(*) from wallet_entries where kind='capture'", 0)
	count("select count(*) from holds where state='open'", 1)
	// Reuse the last order. Crash after consuming a permit, before RecordSubmit.
	exec(`do $$
	declare a uuid; gen bigint; ticket uuid;
	begin
	  select reserve_dispatch(pick_fair('main'),v.id,175000,repeat('a',64),'[]') into a
	     from route_versions v where upstream_model='SEEDANCE_26_SECONDS';
	  gen:=claim_send(a,'lost');
	  perform seal_provider_request(a,'lost',gen,repeat('a',64),repeat('b',64),'vault://test/lost');
	  ticket:=authorize_dispatch(a,'lost',gen);
	  perform consume_dispatch(ticket,repeat('b',64));
	  update attempts set created_at=now()-interval '40 seconds',next_poll_at=now()-interval '1 second' where id=a;
	end $$`)
	for range 2 {
		if err = repo.RecoverDispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count("select count(*) from exception_cases where reason='no_provider_id' and risk_mu=175000 and closed_at is null", 1)
	count("select count(*) from attempts where state='unknown' and upstream_id is null", 1)
	count("select count(*) from dispatch_tickets where consumed_at is not null", 1)
	count("select count(*) from provider_replays", 0)
	count("select count(*) from holds where state='open'", 1)
	count("select count(*) from dispatch_queue", 0)
	// Simulate an old installation that had no case. Reconcile the orphan,
	// expire customer liability only, and keep unresolved supplier exposure.
	exec("delete from exception_cases where reason='no_provider_id'")
	if err = repo.RecoverDispatch(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from exception_cases where reason='no_provider_id' and closed_at is null", 1)
	exec("update tasks set deadline=now()-interval '1 second',queue_deadline=now()-interval '2 seconds' where idem_key='case-55'")
	if err = repo.ExpireOrders(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from wallet_entries where kind='release'", 55)
	count("select count(*) from wallet_entries where kind='capture'", 0)
	count("select count(*) from quota_buckets where occupied=1", 2)
	count("select count(*) from funding_pools where held_mu=175000", 1)
	exec("select converge_dispatch(id,'late','succeeded','evidence:late','vid_late') from attempts where state='unknown'")
	exec("insert into app_delivery(attempt_id,sealed_url) select id,'test' from attempts where state='succeeded'")
	if err = repo.ExpireOrders(ctx); err != nil {
		t.Fatal(err)
	}
	count("select count(*) from app_delivery where done_at is not null and last_error='order_closed'", 1)
	count("select count(*) from wallet_entries where kind='capture'", 0)
	count("select count(*) from quota_buckets where occupied<>0", 0)
	count("select count(*) from funding_pools where held_mu=175000", 1)
	for _, view := range []string{"wallet_drift", "admission_drift", "quota_drift", "funding_drift"} {
		count("select count(*) from "+view, 0)
	}
}
