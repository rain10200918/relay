package customercatalog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"relay/internal/provider/accountread"
	"relay/internal/provider/publicstatus"
	"relay/internal/service/channelkeys"
)

type public map[string][]publicstatus.Item

func (f public) Read(_ context.Context, name string) (publicstatus.Report, error) {
	rows, ok := f[name]
	if !ok {
		return publicstatus.Report{}, errors.New("sensitive provider diagnostics")
	}
	return publicstatus.Report{Provider: name, FetchedAt: time.Now().UTC(), Items: rows}, nil
}

type bindings []channelkeys.Account

func (b bindings) List() []channelkeys.Account { return b }

func video(id, status string) publicstatus.Item {
	return publicstatus.Item{ID: id, Platform: "seedance-2.6", Media: "video", Status: status, Resolutions: []string{"720P"}, Ratios: []string{"16:9", "1:1"}, MaxImages: new(0), Durations: []int{10, 4, 4}, Prices: []publicstatus.Price{{Label: "公示单价", Amount: 60, Unit: "积分 / 条"}}}
}

func TestPublicProjection(t *testing.T) {
	a, b := video("Ab", "available"), video("ab", "unavailable")
	b.Resolutions = []string{"4K"}
	b.MaxImages = new(20)
	b.Durations = []int{60}
	b.Prices[0].Amount = 999
	img := publicstatus.Item{ID: "unpublished-name", Platform: "gpt-image-2.6", Media: "image", CatalogAvailable: new(true), Status: "unknown", Resolutions: []string{"1k", "2k"}, Ratios: []string{"1:1"}, Prices: []publicstatus.Price{{Label: "1k", Amount: 1, Unit: "豆 / 次"}, {Label: "2k", Amount: 2, Unit: "豆 / 次"}}}
	got := New(public{"pokoo": {b, a}, "starcreate": {img}}, bindings{}).Read(t.Context())
	if len(got.Data) != 2 || len(got.Warnings) > 0 || got.FetchedAt.IsZero() {
		t.Fatal("missing public listing")
	}
	m, i := got.Data[0], got.Data[1]
	if m.ID != "seedance-2.6" || m.Source != "public" || m.Status != "available" || !m.Available || m.Variants != 2 || !slices.Equal(m.Durations, []int{4, 10}) || m.MinDuration != 4 || m.MaxDuration != 10 || m.MaxImages == nil || *m.MaxImages != 0 || m.MaxAudios != nil || !slices.Equal(m.Resolutions, a.Resolutions) || m.SalePrices == nil || len(m.SalePrices) != 0 {
		t.Fatalf("wrong representative variant %+v", m)
	}
	if i.ID != "gpt-image-2.6" || i.Status != "listed" || !i.Available || i.Source != "public" || i.SalePrices == nil || len(i.SalePrices) != 0 || i.ObservedAt.IsZero() {
		t.Fatalf("wrong public image %+v", i)
	}
	if !slices.Equal(a.Durations, []int{10, 4, 4}) {
		t.Fatal("source mutated")
	}
}

func TestAuthenticatedProjectionAndDisclosure(t *testing.T) {
	x, y := video("Ab", "available"), video("ab", "available")
	x.Prices[0].Amount = 33
	p := video("ab", "available")
	p.Ratios = []string{"16:9", "sensitive"}
	p.Resolutions = []string{"1080p", "sensitive"}
	p.Prices = []publicstatus.Price{{Label: "公示单价", Amount: 666, Unit: "积分 / 条"}}
	p.Name, p.Note = "sensitive", "sensitive"
	at := time.Now().UTC()
	a := channelkeys.Account{ID: "sensitive", Provider: "pokoo", Mask: "sensitive", Name: "sensitive", CheckedAt: at, Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "account", Balance: &accountread.Balance{Amount: "888"}, Items: []publicstatus.Item{p}, Warnings: []string{"sensitive"}, Errors: []string{"sensitive"}}}
	blocked := a
	blocked.Items = []publicstatus.Item{video("ab", "maintenance")}
	got := New(public{"pokoo": {x, y}}, bindings{blocked, a, a}).Read(t.Context())
	if len(got.Data) != 1 || len(got.Warnings) == 0 {
		t.Fatal("missing partial feed result")
	}
	m := got.Data[0]
	if m.Variants != 1 || m.Source != "account" || !m.Available || m.Status != "available" || !m.ObservedAt.Equal(at) || !slices.Equal(m.Resolutions, []string{"1080p"}) || m.SalePrices == nil || len(m.SalePrices) != 0 {
		t.Fatalf("bad public matching %+v", m)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"sensitive", "pokoo", "starcreate", "\"amount\":666", "\"888\"", "\"ab\"", "\"Ab\"", "balance", "mask", `"prices"`, `"amount"`, "积分", "豆"} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("private information escaped: %s", word)
		}
	}
}

func TestAccountFailuresAndFreshness(t *testing.T) {
	now := time.Now().UTC()
	p := video("a", "available")
	f := public{"pokoo": {p}, "starcreate": {}}
	for _, a := range []channelkeys.Account{
		{Provider: "pokoo", CheckedAt: now, Snapshot: accountread.Snapshot{CatalogSource: "account", Items: []publicstatus.Item{p}}},
		{Provider: "pokoo", Syncing: true, CheckedAt: now, Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "account", Items: []publicstatus.Item{p}}},
		{Provider: "pokoo", CheckedAt: now.Add(-time.Hour), Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "account", Items: []publicstatus.Item{p}}},
	} {
		r := New(f, bindings{a}).Read(t.Context())
		if len(r.Data) != 0 || len(r.Warnings) == 0 {
			t.Fatal("invalid binding made public data appear authenticated")
		}
	}
	a := channelkeys.Account{Provider: "pokoo", CheckedAt: now, Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "account", Items: []publicstatus.Item{p}}}
	r := New(public{}, bindings{a}).Read(t.Context())
	if len(r.Data) != 1 || len(r.Data[0].SalePrices) != 0 || r.Data[0].Source != "account" {
		t.Fatal("private quote escaped in public outage")
	}
	r = New(public{"pokoo": {video("a", "maintenance")}}, bindings{a}).Read(t.Context())
	if r.Data[0].Status != "maintenance" || r.Data[0].Available {
		t.Fatal("newer maintenance masked by credential")
	}
	var missing *channelkeys.Service
	r = New(f, missing).Read(t.Context())
	if len(r.Data) != 1 || len(r.Warnings) == 0 || r.Data[0].Source != "public" {
		t.Fatal("missing vault should only allow public data")
	}
}

func TestNoPublicData(t *testing.T) {
	got := New(public{}, bindings{}).Read(t.Context())
	if got.Data == nil || len(got.Data) > 0 || len(got.Warnings) == 0 {
		t.Fatal("missing data replaced by placeholders")
	}
}

func TestBoundPublicListingCannotProveHealth(t *testing.T) {
	p := video("a", "available")
	p.CatalogAvailable = new(true)
	p.Prices = []publicstatus.Price{{Label: "720p · 参考视频附加费", Amount: 0.8, Unit: "豆 / 秒"}}
	a := channelkeys.Account{Provider: "starcreate", CheckedAt: time.Now(), Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "public", Items: []publicstatus.Item{p}}}
	r := New(public{"pokoo": {}, "starcreate": {p}}, bindings{a}).Read(t.Context())
	if len(r.Data) != 1 || r.Data[0].Status != "listed" || !r.Data[0].Available || r.Data[0].Source != "public" || len(r.Data[0].SalePrices) != 0 {
		t.Fatal("listing misrepresented as health")
	}
	r = New(public{"pokoo": {}, "starcreate": {}}, bindings{a}).Read(t.Context())
	if len(r.Data) != 0 {
		t.Fatal("removed model retained after new public fetch")
	}
}

func TestPublicMetricsKeepMissingSamplesAndZero(t *testing.T) {
	p := video("variant", "available")
	p.WindowLabel = "近24小时"
	p.SuccessRate = new(0.0)
	p.Buckets = []publicstatus.Bucket{{Status: "unknown"}, {Status: "available"}, {Status: "untrusted"}}
	r := publicstatus.Report{BucketMinutes: 10, WindowMinutes: 30}
	m := publicMetrics(r, p)
	if m == nil || m.SuccessRate == nil || *m.SuccessRate != 0 || m.AvgSeconds != nil || m.Window != "近24小时" || !slices.Equal(m.Trend, []string{"unknown", "available", "unknown"}) {
		t.Fatal("wrong observation")
	}
	p.WindowLabel = "private"
	if publicMetrics(r, p).Window != "" {
		t.Fatal("unfiltered window label")
	}
	if publicMetrics(r, publicstatus.Item{}) != nil {
		t.Fatal("invented missing statistics")
	}
}

func TestStableVariantWhenFeedReorders(t *testing.T) {
	a, b := video("a", "available"), video("b", "available")
	a.MaxImages, b.MaxImages = new(5), new(7)
	a.Prices = nil
	for _, rows := range [][]publicstatus.Item{{b, a}, {a, b}} {
		got := New(public{"pokoo": rows, "starcreate": {}}, bindings{}).Read(t.Context())
		if len(got.Data) != 1 || *got.Data[0].MaxImages != 5 {
			t.Fatal("unstable variant when provider reordered catalog")
		}
	}
}
