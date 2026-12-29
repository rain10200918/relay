package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"relay/internal/config"
	"relay/internal/domain/pricing"
	"relay/internal/provider/publicstatus"
	"relay/internal/router"
	"relay/internal/service/customercatalog"
)

type priceFeed struct{}

func (priceFeed) Read(_ context.Context, provider string) (publicstatus.Report, error) {
	if provider != "pokoo" {
		return publicstatus.Report{}, nil
	}
	return publicstatus.Report{Items: []publicstatus.Item{
		{Platform: "happywan", ID: "internal", Media: "video", Status: "available", Resolutions: []string{"720P", "1080P"}, Prices: []publicstatus.Price{{Amount: 181, Unit: "积分 / 秒"}}},
		{Platform: "gpt-image-2.6", ID: "internal-image", Media: "image", Status: "available", Resolutions: []string{"1k", "4k"}},
	}}, nil
}

type pricingClient func(method, path, token, body string) *httptest.ResponseRecorder

func testPrices(t *testing.T, store customercatalog.PriceStore) pricingClient {
	t.Helper()
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	svc := customercatalog.New(priceFeed{}, nil).WithPricing(store)
	host := router.Admin(ports, "operator", "test", func(g *gin.RouterGroup) { RegisterPricing(g, svc) })
	RegisterCustomerCatalog(host, "customer", svc)
	return func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+ports.Admin+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		host.ServeHTTP(w, r)
		return w
	}
}

func TestPricePermissionsAndValidation(t *testing.T) {
	// A valid write would need a store. Every invalid request must stop earlier.
	send := testPrices(t, nil)
	for _, method := range []string{"GET", "POST"} {
		if send(method, "/control/pricing", "customer", `{"model":"happywan","version":0,"rates":[]}`).Code != 401 {
			t.Fatal("customer had price management access")
		}
	}
	for _, body := range []string{
		`{"model":"happywan","version":0}`,
		`{"model":"happywan","version":0,"rates":null}`,
		`{"model":"happywan","rates":[]}`,
		`{"model":"happywan","version":-1,"rates":[]}`,
		`{"model":"upstream-raw-id","version":0,"rates":[]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second"}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":null}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":0.5}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":-1}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":1000000000001}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"*","billing":"per_image","unit_mu":1}]}`,
		`{"model":"gpt-image-2.6","version":0,"rates":[{"resolution":"*","billing":"per_second","unit_mu":1}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"720P","billing":"per_video","unit_mu":0},{"resolution":"720p","billing":"per_second","unit_mu":1}]}`,
		`{"model":"happywan","version":0,"rates":[{"resolution":"bad","billing":"per_video","unit_mu":1}]}`,
		`{"model":"happywan","version":0,"rates":[],"cost":200}`,
	} {
		if got := send("POST", "/control/pricing", "operator", body); got.Code != 400 {
			t.Errorf("invalid request %s: %d", body, got.Code)
		}
	}
}

// Decode the actual customer payload and also check for forbidden fields
// that a typed decoder alone would ignore.
func (send pricingClient) salePrices(t *testing.T) map[string][]pricing.Rate {
	t.Helper()
	got := send("GET", "/v1/catalog", "customer", "")
	var report customercatalog.Report
	if got.Code != 200 || got.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(got.Body.Bytes(), &report) != nil || len(report.Data) != 2 {
		t.Fatal("catalog failed", got.Body.String())
	}
	for _, word := range []string{`"prices"`, `"offers"`, `"cost"`, `"profit"`, `"margin"`, `"conversions"`, `"account_name"`, `"upstream_id"`, `"rates"`, `"version"`, `"amount"`, `"*"`, "积分", "internal"} {
		if strings.Contains(got.Body.String(), word) {
			t.Fatalf("customer payload contained %s", word)
		}
	}
	out := map[string][]pricing.Rate{}
	for _, m := range report.Data {
		if m.SalePrices == nil {
			t.Fatal("null sale prices")
		}
		out[m.ID] = m.SalePrices
	}
	return out
}
