package customercatalog

import (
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

func TestAdminOfferSources(t *testing.T) {
	pub := video("AB", "available")
	lower := video("ab", "maintenance")
	lower.Resolutions = []string{"1080P"}
	lower.MaxVideos = new(0)
	star := video("flash", "unknown")
	star.Resolutions = nil
	star.VideoRequired = true
	star.CatalogAvailable = new(true)
	star.Prices = []publicstatus.Price{
		{Label: "720p", Amount: 31, Unit: "豆 / 次"},
		{Label: "720p · 参考视频附加费", Amount: 0.8, Unit: "豆 / 秒"},
	}
	first := video("ab", "available")
	first.Resolutions, first.Durations = nil, nil
	first.Prices = []publicstatus.Price{
		{Label: "专属价", Amount: 35, Unit: "积分 / 条"},
		{Label: "专属价", Amount: 3.5, Decimal: "3.500000000001", Unit: "元 / 条"},
	}
	now := time.Now().UTC()
	a := channelkeys.Account{Provider: "pokoo", ID: "id-one", Name: "alias-one", Mask: "sensitive", CheckedAt: now,
		Snapshot: accountread.Snapshot{
			Authenticated: true, CatalogSource: "account", Items: []publicstatus.Item{first},
			Warnings: []string{"sensitive"}, Errors: []string{"sensitive"},
			Balance: &accountread.Balance{Amount: "888123", Unit: "积分", PointsPerYuan: "10.0"},
		},
	}
	second := first
	second.Prices = nil
	b := a
	b.ID, b.Name, b.Balance, b.Items = "id-two", "alias-two", nil, []publicstatus.Item{second}
	c := a
	c.ID, c.Provider, c.CatalogSource, c.Items = "star", "starcreate", "public", []publicstatus.Item{star}
	svc := New(public{"pokoo": {pub, lower}, "starcreate": {star}}, bindings{a, b, c, c}).WithPricing(bookReader{})
	models, err := svc.Pricing(t.Context())
	if err != nil || len(models) != 4 || len(models[0].Offers) != 3 || models[1].Offers == nil {
		t.Fatalf("missing offers %v %+v", err, models)
	}
	x, y, z := models[0].Offers[0], models[0].Offers[1], models[0].Offers[2]
	if x.Provider != "pokoo" || x.Source != "account" || x.AccountID != a.ID || x.AccountName != a.Name || x.UpstreamID != "ab" ||
		!x.ObservedAt.Equal(now) || x.UnitsPerYuan != "10.0" || x.Status != "maintenance" ||
		!slices.Equal(x.Durations, []int{4, 10}) || !slices.Equal(x.Resolutions, lower.Resolutions) || x.MaxVideos == nil || *x.MaxVideos != 0 ||
		len(x.Prices) != 2 || x.Prices[0].Currency != "point" || x.Prices[1].Amount != "3.500000000001" || x.Prices[1].Currency != "cny" || x.Prices[1].Resolution != "*" {
		t.Fatalf("wrong account mapping %+v", x)
	}
	if y.AccountID != b.ID || len(y.Prices) != 0 || y.Prices == nil || y.UnitsPerYuan != "" {
		t.Fatalf("filled missing private prices %+v", y)
	}
	if z.Provider != "starcreate" || z.Source != "public" || z.AccountID != "" || z.Status != "listed" || !z.VideoRequired ||
		!slices.Equal(z.Resolutions, []string{"720p"}) || len(z.Prices) != 2 || z.Prices[1].Kind != "reference_extra" {
		t.Fatal(z)
	}
	if len(first.Resolutions) != 0 || first.Status != "available" {
		t.Fatal("mutated account snapshot")
	}
	admin, _ := json.Marshal(models)
	customer, _ := json.Marshal(svc.Read(t.Context()))
	for _, str := range []string{"sensitive", "888123", `"balance"`, `"mask"`} {
		if strings.Contains(string(admin), str) {
			t.Fatalf("unnecessary credential metadata in price editor: %s", str)
		}
	}
	for _, str := range []string{`"offers"`, `"prices"`, "units_per_yuan", "account_id", "alias-one", "id-one", "upstream_id", "888123", "专属价", "参考视频附加费", "3.500000000001"} {
		if strings.Contains(string(customer), str) {
			t.Fatalf("purchase detail disclosed to customer: %s", str)
		}
	}
}

func TestAdminOfferFreshness(t *testing.T) {
	now := time.Now().UTC()
	p := video("exact", "available")
	f := feed{provider: "pokoo", report: publicstatus.Report{Items: []publicstatus.Item{p}, FetchedAt: now, UpdatedAt: new(now.Add(-time.Minute))}}
	a := channelkeys.Account{Provider: "pokoo", ID: "private", CheckedAt: now, Snapshot: accountread.Snapshot{Authenticated: true, CatalogSource: "account", Items: []publicstatus.Item{p}}}
	for _, invalidate := range []func(*channelkeys.Account){
		func(a *channelkeys.Account) { a.Syncing = true },
		func(a *channelkeys.Account) { a.Authenticated = false },
		func(a *channelkeys.Account) { a.CheckedAt = now.Add(-7 * time.Minute) },
		func(a *channelkeys.Account) { a.CheckedAt = now.Add(2 * time.Minute) },
		func(a *channelkeys.Account) { a.CatalogSource = "public" },
	} {
		b := a
		invalidate(&b)
		models := purchaseOffers([]feed{f}, bindings{b}, now)[p.Platform]
		if len(models) != 1 || models[0].Source != "public" || models[0].AccountID != "" || !models[0].ObservedAt.Equal(now) {
			t.Fatal(models)
		}
	}
	f.err = errors.New("private error")
	if got := purchaseOffers([]feed{f}, nil, now)[p.Platform]; len(got) != 0 {
		t.Fatal("public outage retained a price")
	}
	if got := purchaseOffers([]feed{f}, bindings{a}, now)[p.Platform]; len(got) != 1 || got[0].Source != "account" {
		t.Fatal("valid account lost during public outage")
	}
}

func TestOfferPriceKinds(t *testing.T) {
	rates := purchasePrices([]publicstatus.Price{
		{Label: "4K / 2k", Unit: "豆 / 次", Amount: 0},
		{Label: "720p · 含参考视频", Unit: "豆 · 单位未公示", Amount: 8},
		{Label: "720p · 生成与参考视频总时长", Unit: "豆 / 秒", Amount: 1.54},
		{Label: "1080p · 含参考视频", Unit: "豆 / 秒", Amount: 3.5},
		{Label: "10 秒", Unit: "积分 / 条", Amount: 56},
		{Label: "公示单价", Unit: "积分 / 秒", Amount: 2.31},
		{Label: "任意文字", Unit: "豆 / 次", Amount: 1},
		{Label: "720p", Unit: "其他", Amount: 1},
		{Label: "其他 · 参考视频附加费", Unit: "豆 / 秒", Amount: 1},
	})
	if len(rates) != 7 || rates[0].Resolution != "4K" || rates[0].Amount != "0" || rates[1].Resolution != "2k" ||
		rates[2].Kind != "with_video" || rates[2].Unit != "unknown" || rates[3].Kind != "total_seconds" || rates[4].Unit != "second" ||
		rates[5].Seconds != 10 || rates[5].Unit != "request" || rates[6].Currency != "point" || rates[6].Resolution != "*" {
		t.Fatal(rates)
	}
}
