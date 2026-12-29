package admin

import (
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	boot "relay/internal/bootstrap/access"
	"relay/internal/config"
	"relay/internal/handler/access"
	"relay/internal/middleware"
	"relay/internal/provider/publicstatus"
	"relay/internal/router"
	"relay/internal/service/customercatalog"
)

// Optional full UI check against anonymous read-only feeds. Only the temporary
// DB is accessible. There is no account vault or worker.
func TestPricingBrowser(t *testing.T) {
	if os.Getenv("RELAY_RETAIL_BROWSER") != "1" {
		t.Skip("requires built consoles, Chrome, and public catalog access")
	}
	store := priceTestDB(t)
	t.Chdir("../../../..")
	if os.Getenv("RELAY_STAGED_UI") == "1" {
		t.Chdir(".run/portal-qa")
	}
	api, admin := httptest.NewUnstartedServer(nil), httptest.NewUnstartedServer(nil)
	defer admin.Close()
	defer api.Close()
	ports := config.Topology{API: api.Listener.Addr().String(), Admin: admin.Listener.Addr().String()}
	feeds := publicstatus.New()
	svc := customercatalog.New(feeds, nil).WithPricing(store)
	accounts := boot.New(store.DB)
	password := uuid.NewString()
	insertTestAdmin(t, store.DB, "管理员", "admin@example.org", password)
	ops := router.AdminWithAuth(ports, middleware.Admin(accounts), "test", func(g *gin.RouterGroup) {
		registerAvailability(g, feeds)
		RegisterPricing(g, svc)
		RegisterConversions(g, store)
	})
	access.RegisterAdmin(ops, accounts)
	RegisterCatalogWithAuth(ops, middleware.Customer(accounts), svc)
	admin.Config.Handler = ops
	admin.Start()
	gateway := portalAPI(ports, store.DB)
	marker := uuid.NewString()
	gateway.GET("/isolated-pricing-check", func(c *gin.Context) { c.String(200, marker) })
	api.Config.Handler = gateway
	api.Start()
	target, _ := url.Parse(api.URL)
	for _, file := range []string{"portal", "users", "pricing"} {
		cmd := exec.CommandContext(t.Context(), "node", "admin/tests/"+file+".browser.mjs", api.URL, marker)
		cmd.Env = append(os.Environ(), "RELAY_TEST_ADMIN_EMAIL=admin@example.org", "RELAY_TEST_ADMIN_PASSWORD="+password, "RELAY_DEMO_PORT="+target.Port())
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		t.Log(string(output))
	}
}
