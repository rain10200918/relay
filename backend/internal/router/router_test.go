package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"relay/internal/config"
)

func TestSeparateScopes(t *testing.T) {
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	bind := func(g *gin.RouterGroup) { g.GET("/ping", func(c *gin.Context) { c.Status(204) }) }
	api := API(ports, "customer", "test", bind)
	admin := Admin(ports, "operator", "test", bind)
	transfer := Transfer(ports, "customer", "test", func(g *gin.RouterGroup, _ *gin.Engine) { bind(g) })
	for _, v := range []struct {
		server                    http.Handler
		addr, path, token, origin string
		want                      int
	}{
		{api, ports.API, "/v1/ping", "customer", ports.Origin(), 204},
		{api, ports.API, "/v1/ping", "operator", "", 401},
		{admin, ports.Admin, "/control/ping", "customer", "", 401},
		{admin, ports.Admin, "/control/ping", "operator", ports.Origin(), 204},
		{admin, ports.Admin, "/v1/ping", "customer", "", 404},
		{transfer, ports.Transfer, "/v1/ping", "operator", "", 401},
		{transfer, ports.Transfer, "/v1/ping", "customer", ports.Origin(), 204},
		{transfer, ports.Transfer, "/control/ping", "operator", "", 404},
		{transfer, ports.Transfer, "/v1/ping", "customer", "https://example.invalid", 403},
		{admin, "example.invalid", "/control/ping", "operator", "", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+v.addr+v.path, nil)
		r.Header.Set("Origin", v.origin)
		r.Header.Set("Authorization", "Bearer "+v.token)
		w := httptest.NewRecorder()
		v.server.ServeHTTP(w, r)
		if w.Code != v.want {
			t.Errorf("%s %s expected %d, got %d", v.addr, v.path, v.want, w.Code)
		}
	}
}

func TestReplicaHosts(t *testing.T) {
	t.Setenv("RELAY_API_PORT", "8910")
	t.Setenv("RELAY_ADMIN_PORT", "8912")
	t.Setenv("RELAY_LISTEN_PORT", "18912")
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	admin := Admin(ports, "operator", "test", func(*gin.RouterGroup) {})
	for _, tc := range []struct {
		host, origin string
		status       int
	}{
		{"127.0.0.1:8910", "", 200},
		{"127.0.0.1:8912", "http://127.0.0.1:8910", 200},
		{"127.0.0.1:18912", "http://localhost:8910", 200},
		{"127.0.0.1:8810", "", 403},
		{"127.0.0.1:8910", "http://localhost:8810", 403},
		{"127.0.0.1:8910", "http://malicious.example:8910", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+tc.host+"/healthz", nil)
		r.Header.Set("Origin", tc.origin)
		out := httptest.NewRecorder()
		admin.ServeHTTP(out, r)
		if out.Code != tc.status {
			t.Errorf("%s %s got %d, want %d", tc.host, tc.origin, out.Code, tc.status)
		}
	}
}
