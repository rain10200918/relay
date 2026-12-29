package publicstatus

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func pokooFeed(items string) []byte {
	return []byte(`{"updatedAt":"2026-12-29T02:43:46.521Z","windowMinutes":10,"bucketMinutes":10,"items":[` + items + `]}`)
}

func TestPokooFamiliesExactIDsAndSamples(t *testing.T) {
	// Two different public products currently differ only by case. Also
	// exercise future models without expanding a hard-coded ID allowlist.
	feed := pokooFeed(`
		{"id":"KOKO-seedance-2.6","category":"video","groupTag":"Seedance 2.6 满血","customerPrice":60,"billingMode":"per_task","healthStatus":"ok","hasSample":true,"windowLabel":"近24小时","successRate":95.65,"failRate":4.35,"avgDurationSec":597,
		"buckets":[{"startIso":"2026-12-29T02:33:46.521Z","endIso":"2026-12-29T02:43:46.521Z","status":"idle","hasSample":false,"successRate":0,"avgSec":0}]},
		{"id":"koko-seedance-2.6","category":"video","groupTag":"Seedance 2.6 Flash","customerPrice":37,"billingMode":"per_task","healthStatus":"ok","hasSample":false,"successRate":100,"failRate":0,"avgDurationSec":0},
		{"id":"new-model","category":"video","groupTag":"Seedance 2.5 满血","healthStatus":"warn","hasSample":true,"successRate":0,"failRate":100,"buckets":[{"hasSample":true,"status":"err","successRate":0}]},
		{"id":"KOKO-EE-wan4-super","name":"EEhappywan-4.0特惠","category":"video","groupTag":"Wan 万相系列","maintenance":true,"soldOut":true,"healthStatus":"ok"},
		{"id":"KOKO-happywan-FLQZ-480p","category":"video","groupTag":"Wan 万相系列","soldOut":true},
		{"id":"koko-wan4-pro-sec","name":"JJwan4官方旗舰版","category":"video","groupTag":"Wan 万相系列"},
		{"id":"no-1","category":"video","groupTag":"Seedance 2.60"},
		{"id":"no-2","category":"image","groupTag":"Seedance 2.6 满血"}`)
	report, err := parsePokoo(feed, nil)
	if err != nil || len(report.Items) != 5 || report.Warning == "" || report.UpdatedAt == nil || report.WindowMinutes != 10 || report.BucketMinutes != 10 {
		t.Fatalf("unexpected report %+v, %v", report, err)
	}
	a, b, c := report.Items[0], report.Items[1], report.Items[2]
	if a.Platform != "seedance-2.6" || a.Status != "available" || a.WindowLabel != "近24小时" ||
		a.SuccessRate == nil || *a.SuccessRate != 95.65 || a.FailRate == nil || *a.FailRate != 4.35 || a.AvgSeconds == nil || *a.AvgSeconds != 597 ||
		len(a.Buckets) != 1 || a.Buckets[0].Status != "unknown" || a.Buckets[0].SuccessRate != nil || a.Buckets[0].AvgSeconds != nil || a.Buckets[0].Start == "" {
		t.Fatalf("aggregate and bucket windows mixed: %+v", a)
	}
	if a.ID == b.ID || a.Prices[0].Amount != 60 || b.Prices[0].Amount != 37 || b.SuccessRate != nil || b.FailRate != nil || b.AvgSeconds != nil {
		t.Fatalf("lost IDs, fallback price or sample flags: %+v %+v", a, b)
	}
	if c.Platform != "seedance-2.5" || c.Status != "flaky" || c.SuccessRate == nil || *c.SuccessRate != 0 || c.Buckets[0].Status != "unavailable" || c.Buckets[0].SuccessRate == nil {
		t.Fatalf("sampled zero was lost: %+v", c)
	}
	if report.Items[3].Platform != "happywan" || report.Items[3].Status != "maintenance" || report.Items[4].Status != "soldout" {
		t.Fatalf("wrong Wan product or gate status: %+v", report.Items[3:])
	}
}

func TestPokooCatalogWhitelistedPrices(t *testing.T) {
	feed := pokooFeed(`
		{"id":"KOKO-sd26-prime","groupTag":"Seedance 2.6 满血","category":"video","billingMode":"per_second","customerPrice":3.8,"buckets":[{"status":"idle"}]},
		{"id":"MMseedance2.5-max","groupTag":"Seedance 2.5 满血","category":"video","billingMode":"per_task","customerPrice":60,"buckets":[{"status":"idle"}]},
		{"id":"variant","groupTag":"HappyWan","category":"video","billingMode":"per_task","customerPrice":35,"buckets":[{"status":"idle"}],"platform":"ignored","approved":true}`)
	catalog := []byte(`{"unrelated":"ignored","models":[
		{"id":"KOKO-sd26-prime","category":"video","billingMode":"per_second","customerPrice":3.8,"durationPrices":{"resolutionRates":{"720P":3.8,"1080P":10.1,"4K":15.2,"ignored":88}},"capabilities":{"resolutions":["720P","1080P","4K"],"ratios":["16:9"],"maxRefImages":30,"maxRefVideos":0,"promoLabel":"ignored"}},
		{"id":"MMseedance2.5-max","category":"video","billingMode":"per_task","customerPrice":60,"durationPrices":{"resolutionPrices":{"720P":60,"1080P":68.5}},"capabilities":{"durations":[5,6,10,12,15],"minDuration":5,"maxDuration":15}},
		{"id":"variant","category":"video","billingMode":"per_task","customerPrice":35,"durationPrices":{"5":35,"10":60,"ignored":123,"20":null},"capabilities":{"resolutions":["720P"]}}
	]}`)
	report, err := parsePokoo(feed, catalog)
	if err != nil || len(report.Items) != 3 || report.Warning != "" {
		t.Fatalf("unexpected report: %+v, %v", report, err)
	}
	a, b, c := report.Items[0], report.Items[1], report.Items[2]
	if len(a.Prices) != 3 || a.Prices[1] != (Price{"1080P", 10.1, "积分 / 秒", "10.1"}) || len(a.Resolutions) != 3 || a.MaxVideos == nil || *a.MaxVideos != 0 || a.MaxAudios != nil {
		t.Fatalf("unexpected rates or capability limits: %+v", a)
	}
	if len(b.Prices) != 2 || b.Prices[1] != (Price{"1080P", 68.5, "积分 / 条", "68.5"}) || !slices.Equal(b.Durations, []int{5, 6, 10, 12, 15}) {
		t.Fatalf("unexpected per-task pricing: %+v", b)
	}
	if len(c.Prices) != 2 || c.Prices[1] != (Price{"10 秒", 60, "积分 / 条", "60"}) {
		t.Fatalf("unexpected duration prices: %+v", c)
	}
	encoded, _ := json.Marshal(report)
	if strings.Contains(string(encoded), "ignored") || strings.Contains(string(encoded), "approved") {
		t.Fatal("copied fields outside the allowlist")
	}
}

func TestPokooMismatchesNeverOverwriteAvailability(t *testing.T) {
	row := `{"id":"A","groupTag":"HappyWan","category":"video","healthStatus":"ok","billingMode":"per_task","customerPrice":55,"buckets":[{"status":"idle"}]}`
	for _, catalog := range []string{
		"bad json",
		`{"models":[{"id":"a","category":"video","billingMode":"per_task","customerPrice":55}]}`,
		`{"models":[{"id":"A","category":"video","billingMode":"per_task","customerPrice":60,"durationPrices":{"5":70},"capabilities":{"maxRefImages":10}}]}`,
		`{"models":[{"id":"A","category":"video","billingMode":"per_second","customerPrice":55,"durationPrices":{"5":99}}]}`,
	} {
		got, err := parsePokoo(pokooFeed(row), []byte(catalog))
		if err != nil || got.Warning == "" || len(got.Items) != 1 {
			t.Fatalf("invalid fallback: %+v, %v", got, err)
		}
		m := got.Items[0]
		if m.Note == "" || m.Status != "available" || m.MaxImages != nil || len(m.Prices) != 1 || m.Prices[0].Amount != 55 || m.Prices[0].Unit != "积分 / 条" {
			t.Fatalf("mixed stale catalog with observations: %+v", m)
		}
	}
	for _, invalid := range [][]byte{nil, []byte("{}"), pokooFeed(""), pokooFeed(row + "," + row)} {
		if _, err := parsePokoo(invalid, nil); err == nil {
			t.Fatal("accepted invalid availability")
		}
	}
}

func TestPokooTierPrecisionAndNoInvalidFallback(t *testing.T) {
	base := json.Number("3.800")
	m := pokooListing{BillingMode: "per_second", CustomerPrice: &base}
	if !samePrice(base, "3.8") || samePrice(base, "3.80000000000000001") {
		t.Fatal("rounded price comparison")
	}
	for _, raw := range []string{`{"resolutionRates":{"720P":null}}`, `{"resolutionRates":{"720P":-2}}`, `{"5":null}`} {
		var tiers map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &tiers); err != nil {
			t.Fatal(err)
		}
		if len(pokooPrices(m, tiers)) != 0 {
			t.Fatal("missing tier became generic public price", raw)
		}
	}
	rates := pokooPrices(m, map[string]json.RawMessage{"resolutionRates": []byte(`{"720P":123456.123456789012}`)})
	if len(rates) != 1 || rates[0].Decimal != "123456.123456789012" {
		t.Fatal("rounded tier", rates)
	}
}
