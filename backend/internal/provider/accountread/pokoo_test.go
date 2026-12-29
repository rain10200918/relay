package accountread

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type pokooTransport func(*http.Request) (*http.Response, error)

func (f pokooTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

const pokooTestKey = "sk-unit-test-offline"

func pokooReadTest(t *testing.T, codes []int, bodies ...string) Snapshot {
	t.Helper()
	client := New()
	calls := 0
	client.http.Transport = pokooTransport(func(r *http.Request) (*http.Response, error) {
		paths := []string{"https://pokoo.wiki/v1/models", "https://pokoo.wiki/v1/balance"}
		if calls >= len(codes) || r.Method != "GET" || r.URL.String() != paths[calls] || r.Body != nil || r.Header.Get("Authorization") != "Bearer "+pokooTestKey {
			t.Fatal("unexpected Pokoo request")
		}
		resp := &http.Response{StatusCode: codes[calls], Body: io.NopCloser(strings.NewReader(bodies[calls])), Header: http.Header{"Retry-After": {"60"}}}
		calls++
		return resp, nil
	})
	got := client.Read(t.Context(), "pokoo", pokooTestKey)
	if calls != len(codes) {
		t.Fatalf("got %d calls", calls)
	}
	return got
}

func TestPokooAccountRead(t *testing.T) {
	got := pokooReadTest(t, []int{200, 200}, `{"object":"list","data":[
		{"id":"KOKO-seedance-2.6","name":"Seedance","category":"video","engine_family":"seedance-2.6","available":true,"status":"online","billing_mode":"per_task","points":45,"price_cny":4.5,"pricing_type":"fixed_exclusive","spec_summary":{"resolutions":["720P"],"max_ref_videos":0,"min_duration":4}},
		{"id":"koko-seedance-2.6","category":"video","engine_family":"seedance-2.6-flash","available":false,"status":"maintenance","billing_mode":"per_second","points":"2.56","price_cny":"0.256"},
		{"id":"KOKO-SD25","category":"video","engine_family":"seedance-2.5","available":false,"billing_mode":"per_task","price_cny":2.5},
		{"id":"KOKO-happywan-720p","category":"video","engine_family":"wan-4.0","available":true,"billing_mode":"per_task","points":52},
		{"id":"other-wan","category":"video","engine_family":"wan-4.0"},
		{"id":"outside","category":"video","engine_family":"seedance-2.65"},
		{"id":"unsupported","category":"image","engine_family":"seedance-2.5"}
	]}`, `{"balance":0,"balance_points":"0.00","balance_cny":0,"points_per_yuan":10,"spendable":true}`)
	if !got.Authenticated || got.CatalogSource != "account" || len(got.Items) != 4 || len(got.Errors) > 0 || len(got.Warnings) > 0 ||
		got.Balance == nil || got.Balance.Amount != "0.00" || got.Balance.Unit != "积分" || got.Balance.CNY != "0" || got.Balance.PointsPerYuan != "10" {
		t.Fatalf("account response %+v", got)
	}
	a, b, c, d := got.Items[0], got.Items[1], got.Items[2], got.Items[3]
	if a.ID != "KOKO-seedance-2.6" || b.ID != "koko-seedance-2.6" || a.Platform != "seedance-2.6" || b.Platform != a.Platform || c.Platform != "seedance-2.5" || d.Platform != "happywan" ||
		a.Status != "available" || b.Status != "maintenance" || c.Status != "unavailable" || a.MaxVideos == nil || *a.MaxVideos != 0 || a.MinDuration != 4 || len(a.Resolutions) != 1 {
		t.Fatalf("wrong account model mapping %+v", got.Items)
	}
	if len(a.Prices) != 2 || a.Prices[0].Amount != 45 || a.Prices[1].Amount != 4.5 || a.Prices[1].Unit != "元 / 条" || a.Prices[1].Label != "专属价" ||
		len(b.Prices) != 2 || b.Prices[0].Unit != "积分 / 秒" || b.Prices[1].Amount != 0.256 ||
		len(c.Prices) != 1 || c.Prices[0].Unit != "元 / 条" || len(d.Prices) != 1 || d.Prices[0].Amount != 52 {
		t.Fatalf("wrong price or invented conversion %+v", got.Items)
	}
}

func TestPokooIncompleteData(t *testing.T) {
	const model = `{"id":"m","category":"video","engine_family":"happywan","billing_mode":"mystery","points":12}`
	got := pokooReadTest(t, []int{200, 502}, `{"object":"list","data":[`+model+`]}`, pokooTestKey)
	if !got.Authenticated || got.Balance != nil || len(got.Errors) != 1 || len(got.Warnings) == 0 ||
		len(got.Items) != 1 || len(got.Items[0].Prices) != 0 || got.Items[0].Status != "unknown" {
		t.Fatalf("partial catalog %+v", got)
	}
	got = pokooReadTest(t, []int{200, 200}, `{"object":"list","data":[`+model+`,`+model+`]}`, `{"balance_points":55,"spendable":false}`)
	if !got.Authenticated || got.Balance == nil || got.Balance.CNY != "" || len(got.Items) != 0 || len(got.Errors) == 0 || len(got.Warnings) == 0 {
		t.Fatalf("duplicate catalog / restricted balance %+v", got)
	}
	got = pokooReadTest(t, []int{200, 200}, `{"error":"unauthorized"}`, `{"balance":0}`)
	if got.Authenticated || got.Balance != nil || len(got.Errors) != 2 {
		t.Fatalf("invalid response %+v", got)
	}
}

func TestPokooRejectAndLimit(t *testing.T) {
	got := pokooReadTest(t, []int{401, 403}, pokooTestKey, pokooTestKey)
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), pokooTestKey) || got.Authenticated || len(got.Errors) == 0 {
		t.Fatal("unexpected authentication response")
	}
	got = pokooReadTest(t, []int{429}, "")
	if got.Authenticated || got.RetryAt.IsZero() || len(got.Errors) == 0 {
		t.Fatalf("limit response %+v", got)
	}
}

func TestPokooAccountBroadFamily(t *testing.T) {
	got := pokooReadTest(t, []int{200, 200}, `{"object":"list","data":[
 {"id":"KOKO-seedance-2.6","category":"video","engine_family":"seedance"},
 {"id":"stable-ID","category":"video","engine_family":"seedance_2_5"},
 {"id":"other","category":"image","engine_family":"seedance_2_5"},
 {"id":"KOKO-seedance-2.6.1","category":"video","engine_family":"seedance"}
 ]}`, `{"balance_points":10}`)
	if len(got.Items) != 2 || got.Items[0].Platform != "seedance-2.6" || got.Items[1].Platform != "seedance-2.5" {
		t.Fatal("versioned ID or family misread")
	}
}

func TestPokooIndependentConversion(t *testing.T) {
	for _, raw := range []string{`0`, `"0.000"`, `-1`, `null`, `"unknown"`, `{}`} {
		var s Snapshot
		pokooBalance([]byte(`{"balance_points":120,"balance_cny":12,"points_per_yuan":`+raw+`}`), &s)
		if s.Balance == nil || s.Balance.PointsPerYuan != "" || s.Balance.Amount != "120" {
			t.Fatal("inferred conversion or rejected valid balance", raw)
		}
	}
	var s Snapshot
	pokooBalance([]byte(`{"balance_points":0,"balance_cny":0,"points_per_yuan":"12.123456789012"}`), &s)
	if s.Balance == nil || s.Balance.PointsPerYuan != "12.123456789012" {
		t.Fatal("lost supplied decimal conversion")
	}
}
