package admin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/domain/pricing"
	"relay/internal/infrastructure/postgres"
	"relay/internal/repository/retail"
	"relay/internal/service/customercatalog"
)

// RELAY_RETAIL_POSTGRES=1 go test -count=1 -run TestPricingPostgres ./internal/handler/admin
// Create a fresh DB on the local test cluster. Never connect to the app DB.
func priceTestDB(t *testing.T) retail.Store {
	t.Helper()
	if os.Getenv("RELAY_RETAIL_POSTGRES") != "1" {
		t.Skip("requires the local benchmark PostgreSQL socket")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig("user=relay dbname=postgres port=58431 sslmode=disable pool_max_conns=6")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, err = filepath.Abs("../../../../.run/b/.run/pgsocket")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Fallbacks = nil
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	name := "retail_test_" + uuid.NewString()
	dbid := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+dbid+" TEMPLATE template0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(context.Background(), "DROP DATABASE "+dbid); err != nil {
			t.Error(err)
		}
	})
	cfg.ConnConfig.Database = name
	cfg.ConnConfig.RuntimeParams["search_path"] = "relay,pg_catalog"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = postgres.Migrate(ctx, pool, uuid.NewString(), "file://local", "private"); err != nil {
		t.Fatal(err)
	}
	return retail.Store{DB: pool}
}

func TestPricingPostgres(t *testing.T) {
	ctx := t.Context()
	store := priceTestDB(t)
	pool := store.DB
	send := testPrices(t, store)
	if len(send.salePrices(t)["happywan"]) != 0 {
		t.Fatal("non-empty initial sale prices")
	}
	publish := func(body string) int { return send("POST", "/control/pricing", "operator", body).Code }
	video := `{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":123456},{"resolution":"720P","billing":"per_video","unit_mu":0}]}`
	// Concurrent operators share one version. Only one can succeed.
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Go(func() { codes[i] = publish(video) })
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409, 409, 409, 409, 409}) {
		t.Fatal("concurrent writes", codes)
	}
	if publish(`{"model":"gpt-image-2.6","version":0,"rates":[{"resolution":"4K","billing":"per_image","unit_mu":1}]}`) != 200 {
		t.Fatal("image publish failed")
	}
	// Recreate both handlers with the persistent store, checking the read path.
	send = testPrices(t, retail.Store{DB: pool})
	got := send.salePrices(t)
	if !slices.Equal(got["happywan"], []pricing.Rate{{Resolution: "720P", Billing: "per_video", UnitMU: 0}, {Resolution: "1080P", Billing: "per_second", UnitMU: 123456}}) ||
		!slices.Equal(got["gpt-image-2.6"], []pricing.Rate{{Resolution: "4k", Billing: "per_image", UnitMU: 1}}) {
		t.Fatal(got)
	}
	// A rate insert error must roll back the new version as well.
	if _, err := store.Publish(ctx, "happywan", 1, []pricing.Rate{{Resolution: "*", Billing: "per_video", UnitMU: -1}}); err == nil {
		t.Fatal("unconstrained invalid price")
	}
	r := send("GET", "/control/pricing", "operator", "")
	var result struct {
		Models []customercatalog.AdminModel `json:"models"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil || len(result.Models) != 4 {
		t.Fatal("admin GET failed", r.Body.String())
	}
	for _, m := range result.Models {
		if m.ID == "happywan" && (m.Version != 1 || m.UpdatedAt == nil || len(m.Rates) != 2) {
			t.Fatal("lost edition", m)
		}
	}
	if publish(`{"model":"happywan","version":1,"rates":[]}`) != 200 || publish(video) != 409 {
		t.Fatal("withdrawal failed or stale overwrite")
	}
	got = send.salePrices(t)
	if len(got["happywan"]) != 0 || len(got["gpt-image-2.6"]) != 1 {
		t.Fatal("wrong withdrawal scope", got)
	}
}
