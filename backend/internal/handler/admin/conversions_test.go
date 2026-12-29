package admin

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"relay/internal/config"
	"relay/internal/domain/pricing"
	"relay/internal/router"
)

func conversionClient(t *testing.T, store conversionStore) func(method, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	host := router.Admin(ports, "operator", "test", func(g *gin.RouterGroup) { RegisterConversions(g, store) })
	return func(method, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+ports.Admin+"/control/pricing/conversions", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		host.ServeHTTP(w, r)
		return w
	}
}

func TestPricingConversionsPermissions(t *testing.T) {
	send := conversionClient(t, nil)
	for _, method := range []string{"GET", "POST"} {
		if send(method, "customer", `{"version":0,"bean":"","point":""}`).Code != 401 {
			t.Fatalf("customer allowed to %s conversions", method)
		}
	}
	for _, body := range []string{
		`{"bean":"10","point":""}`,
		`{"version":0,"point":"10"}`,
		`{"version":0,"bean":"10"}`,
		`{"version":0,"bean":null,"point":""}`,
		`{"version":0,"bean":"10","point":null}`,
		`{"version":0,"bean":"10","point":10}`,
		`{"version":-1,"bean":"10","point":""}`,
		`{"version":9007199254740991,"bean":"10","point":""}`,
		`{"version":0,"bean":"10","point":"0"}`,
		`{"version":0,"bean":"1.1234567","point":"10"}`,
		`{"version":0,"bean":"10","point":"","rates":[]}`,
	} {
		if code := send("POST", "operator", body).Code; code != 400 {
			t.Errorf("invalid conversions %s returned %d", body, code)
		}
	}
}

func TestPricingConversionsPostgres(t *testing.T) {
	store := priceTestDB(t)
	send := conversionClient(t, store)
	check := func(w *httptest.ResponseRecorder, want pricing.Conversions) {
		t.Helper()
		var got pricing.Conversions
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &got) != nil || got != want {
			t.Fatalf("unexpected version %d %s", w.Code, w.Body.String())
		}
	}
	check(send("GET", "operator", ""), pricing.Conversions{})
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Go(func() {
			codes[i] = send("POST", "operator", `{"version":0,"bean":"0.000001","point":"12345.670000"}`).Code
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409, 409, 409, 409, 409}) {
		t.Fatalf("concurrent writes %v", codes)
	}
	check(send("GET", "operator", ""), pricing.Conversions{Version: 1, Bean: "0.000001", Point: "12345.670000"})
	check(send("POST", "operator", `{"version":1,"bean":"","point":"0.001"}`), pricing.Conversions{Version: 2, Point: "0.001"})
	check(send("POST", "operator", `{"version":2,"bean":"","point":""}`), pricing.Conversions{Version: 3})
	check(conversionClient(t, store)("GET", "operator", ""), pricing.Conversions{Version: 3})
	if book, err := store.Load(t.Context()); err != nil || len(book) != 0 {
		t.Fatal("conversion write affected customer pricing", err)
	}
}
