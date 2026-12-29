// Package router exposes the same local origins as the single-process version.
// Each destination owns its authentication; the API only forwards a fixed set of routes.
package router

import (
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"relay/internal/config"
	"relay/internal/lifecycle"
	"relay/internal/middleware"
	"relay/internal/web"
)

func engine(ports config.Topology, addr, role, driver string) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, recovered any) {
		// Let net/http close a partially written stream instead of appending JSON.
		if recovered == http.ErrAbortHandler || c.Writer.Written() {
			panic(http.ErrAbortHandler)
		}
		web.Fail(c, 500, "unexpected", "服务内部异常")
	}), middleware.Local(ports.API, addr, ports.Bind(addr)))
	r.GET("/healthz", gin.WrapF(lifecycle.Health(role, driver)))
	return r
}
func preview(file string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.File(file)
	}
}
func forward(addr string) gin.HandlerFunc {
	target := &url.URL{Scheme: "http", Host: addr}
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{Proxy: nil, IdleConnTimeout: 45 * time.Second, MaxIdleConnsPerHost: 32, ResponseHeaderTimeout: 100 * time.Second, DisableCompression: true},
		Rewrite:   func(req *httputil.ProxyRequest) { req.SetURL(target) },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"service_unavailable","message":"服务暂不可用，请稍后重试"}}`)
		},
	}
	return gin.WrapH(proxy)
}
func notFound(c *gin.Context) { web.Fail(c, 404, "not_found", "接口未开放") }

type Register func(*gin.RouterGroup)

func API(ports config.Topology, key, driver string, register Register) *gin.Engine {
	return APIWithAuth(ports, middleware.LabBearer(key), driver, register)
}
func APIWithAuth(ports config.Topology, auth gin.HandlerFunc, driver string, register Register) *gin.Engine {
	const site = "customer/.output/public"
	r := engine(ports, ports.API, "api", driver)
	register(r.Group("/v1", auth))
	r.GET("/", preview(site+"/index.html"))
	r.Static("/_nuxt", site+"/_nuxt")
	r.GET("/admin", func(c *gin.Context) { c.Redirect(302, "/admin/") })
	admin, media := forward(ports.Admin), forward(ports.Transfer)
	r.Any("/admin/*path", admin)
	r.Any("/control/*path", admin)
	// Only this exact customer-scoped path is forwarded to the catalog
	// projection. No control-plane authorization is added by this proxy.
	r.GET("/v1/catalog", admin)
	r.Any("/objects/*path", media)
	r.Any("/v1/files", media)
	r.Any("/v1/files/*path", media)
	r.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path
		if c.Request.Method == "GET" && !strings.HasPrefix(path, "/v1") && !strings.HasPrefix(path, "/control") {
			http.FileServer(http.Dir(site)).ServeHTTP(c.Writer, c.Request)
			return
		}
		notFound(c)
	})
	return r
}
func Admin(ports config.Topology, key, driver string, register Register) *gin.Engine {
	return AdminWithAuth(ports, middleware.LabBearer(key), driver, register)
}
func AdminWithAuth(ports config.Topology, auth gin.HandlerFunc, driver string, register Register) *gin.Engine {
	const site = "admin/dist"
	r := engine(ports, ports.Admin, "admin", driver)
	register(r.Group("/control", auth))
	r.GET("/admin/", preview(site+"/index.html"))
	r.Static("/admin/assets", site+"/assets")
	r.NoRoute(func(c *gin.Context) {
		if c.Request.Method == "GET" && strings.HasPrefix(c.Request.URL.Path, "/admin/") {
			http.StripPrefix("/admin", http.FileServer(http.Dir(site))).ServeHTTP(c.Writer, c.Request)
			return
		}
		notFound(c)
	})
	return r
}
func Transfer(ports config.Topology, key, driver string, register func(*gin.RouterGroup, *gin.Engine)) *gin.Engine {
	return TransferWithAuth(ports, middleware.LabBearer(key), driver, register)
}
func TransferWithAuth(ports config.Topology, auth gin.HandlerFunc, driver string, register func(*gin.RouterGroup, *gin.Engine)) *gin.Engine {
	r := engine(ports, ports.Transfer, "transfer", driver)
	register(r.Group("/v1", auth), r)
	r.NoRoute(notFound)
	return r
}

// Both public model paths resolve to the same customer projection. The
// destination enforces credentials once, including the per-key daily counter.
func ForwardModels(r *gin.Engine, ports config.Topology) {
	r.GET("/v1/models", forward(ports.Admin))
}
