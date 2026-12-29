package control

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// RELAY_COSTDEMO_READONLY=1 go test -count=1 -v -run TestOverviewPostgres ./internal/repository/control
// Replay only the report clock. Never update timestamps, orders, or credentials.
func TestOverviewPostgres(t *testing.T) {
	if os.Getenv("RELAY_COSTDEMO_READONLY") != "1" {
		t.Skip("requires the local costdemo history")
	}
	ctx := t.Context()
	cfg, err := pgx.ParseConfig("dbname=relay_costdemo user=relay port=58431 sslmode=disable default_transaction_read_only=on search_path=relay,pg_catalog statement_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host, err = filepath.Abs("../../../../.run/b/.run/pgsocket")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Fallbacks = nil
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	var tenant, scope string
	var latest time.Time
	if err := tx.QueryRow(ctx, `select t.tenant_id::text,s.id::text,max(t.terminal_at)
		from tasks t cross join provider_scopes s
		where s.provider_code='starcreate' and s.external_ref='local' and t.status in ('succeeded','failed')
		group by t.tenant_id,s.id order by 3 desc limit 1`).Scan(&tenant, &scope, &latest); err != nil {
		t.Fatal(err)
	}
	// Independently identify the final attempt via MAX, and its channel via
	// the charged account (rather than the report's provider scope).
	rows, err := tx.Query(ctx, `select m.code,ch.code,v.upstream_model,t.terminal_at,
		t.status='succeeded',extract(epoch from t.terminal_at-t.created_at)::float8,a.attempt_no
		from tasks t join models m on m.id=t.model_id
		join attempts a on a.task_id=t.id join route_versions v on v.id=a.version_id
		join accounts ac on ac.id=a.account_id join channels ch on ch.id=ac.channel_id
		where t.tenant_id=$1 and t.status in ('succeeded','failed') and t.terminal_at>$2::timestamptz-interval '2 hours'
		and a.attempt_no=(select max(attempt_no) from attempts where task_id=t.id)`, tenant, latest)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		Platform, Channel, Upstream string
		At                          time.Time
		OK                          bool
		Seconds                     float64
		Attempt                     int
	}
	orders, err := pgx.CollectRows(rows, pgx.RowToStructByPos[outcome])
	if err != nil {
		t.Fatal(err)
	}
	successes, retried := 0, 0
	channels := map[string]bool{}
	for _, o := range orders {
		channels[o.Channel] = true
		if o.OK {
			successes++
		}
		if o.Attempt > 1 {
			retried++
		}
	}
	t.Logf("orders=%d success=%d failed=%d retried=%d channels=%d", len(orders), successes, len(orders)-successes, retried, len(channels))
	if !channels["STC-01"] || !channels["POK-02"] || retried == 0 || successes == 0 || successes == len(orders) {
		t.Fatal("fixture requires both channels, retries and mixed outcomes")
	}

	// Keep order details inside PostgreSQL. Check both interval edges, an
	// interior boundary, and the oldest visible slot with the same snapshot.
	query := `select x->'platform_models', x->'models', x->'pokoo_models' from (` +
		strings.ReplaceAll(controlOverviewSQL, "now()", "$5::timestamptz") + `) as report(x)`
	type metric struct {
		Code, Model            string
		Success, Failed, Total int
		Average                float64 `json:"avg_seconds"`
		History                []string
	}
	for _, offset := range []time.Duration{0, 10*time.Minute - time.Second, 110 * time.Minute, 120 * time.Minute} {
		at := latest.Add(offset)
		var platform, stc, pokoo []metric
		if err := tx.QueryRow(ctx, query, tenant, scope, 0, "test", at).Scan(&platform, &stc, &pokoo); err != nil {
			t.Fatal(err)
		}
		for channel, list := range map[string][]metric{"platform": platform, "STC-01": stc, "POK-02": pokoo} {
			seen, want := 0, 0
			for _, o := range orders {
				if (channel == "platform" || channel == o.Channel) && at.Sub(o.At) < 2*time.Hour {
					want++
				}
			}
			for _, row := range list {
				var ok, bad int
				var sum float64
				var bins [12]int
				for _, o := range orders {
					if channel == "platform" && row.Code != o.Platform || channel != "platform" && (channel != o.Channel || row.Model != o.Upstream) {
						continue
					}
					slot := 11 - int(at.Sub(o.At)/(10*time.Minute))
					if slot < 0 {
						continue
					}
					if o.OK {
						ok++
						sum += o.Seconds
						bins[slot] |= 1
					} else {
						bad++
						bins[slot] |= 2
					}
				}
				var history []string
				for _, bin := range bins {
					history = append(history, []string{"unknown", "available", "unavailable", "flaky"}[bin])
				}
				avg := math.Round(sum*10/float64(max(1, ok))) / 10
				if row.Total != ok+bad || row.Success != ok || row.Failed != bad || row.Average != avg || !slices.Equal(row.History, history) {
					t.Fatalf("%s offset=%s model=%s%s metrics mismatch", channel, offset, row.Code, row.Model)
				}
				seen += row.Total
			}
			if len(list) == 0 || seen != want {
				t.Fatalf("%s offset=%s: got %d orders, want %d", channel, offset, seen, want)
			}
		}
	}
}
