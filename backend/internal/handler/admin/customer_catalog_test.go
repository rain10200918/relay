package admin

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"relay/internal/config"
	"relay/internal/provider/publicstatus"
	"relay/internal/router"
	"relay/internal/service/customercatalog"
)

type emptyFeed struct{}

func (emptyFeed) Read(context.Context, string) (publicstatus.Report, error) {
	return publicstatus.Report{}, nil
}

func TestCatalogCustomerScope(t *testing.T) {
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	host := router.Admin(ports, "operator", "test", func(g *gin.RouterGroup) { RegisterAccounts(g, nil) })
	RegisterCustomerCatalog(host, "customer", customercatalog.New(emptyFeed{}, nil))
	for _, tc := range []struct {
		path, token string
		code        int
	}{
		{"/v1/catalog", "customer", 200}, {"/v1/catalog", "operator", 401}, {"/v1/catalog", "", 401},
		{"/control/accounts", "customer", 401}, {"/v1/catalog/accounts", "customer", 404},
	} {
		r := httptest.NewRequest("GET", "http://"+ports.Admin+tc.path, nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		host.ServeHTTP(w, r)
		if w.Code != tc.code || (w.Code == 200 && (w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"data":[]`))) {
			t.Errorf("unexpected catalog scope or cache, %s %d", tc.path, w.Code)
		}
	}
}
