package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"relay/internal/config"
	"relay/internal/domain/media"
	"relay/internal/handler/api"
	mediaHandler "relay/internal/handler/media"
	"relay/internal/middleware"
	"relay/internal/service/asset"
	"relay/internal/service/order"
	"relay/internal/signing"
)

func TestLabMuxTenantIsolation(t *testing.T) {
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	m := &LabMux{}
	var revoked atomic.Bool
	for _, key := range []string{"alice", "bob"} {
		h := API(ports, key, "test", func(g *gin.RouterGroup) {
			g.GET("/whoami", func(c *gin.Context) { c.String(200, key) })
		})
		if m.Public == nil {
			m.Public = h
		}
		m.Bind(key, h, func(context.Context) (bool, error) { return key != "alice" || !revoked.Load(), nil })
	}
	m.Bind("offline", nil, func(context.Context) (bool, error) { return false, errors.New("database offline") })
	check := func(path string, auth []string, code int, want string) {
		r := httptest.NewRequest("GET", ports.Origin()+path, nil)
		r.AddCookie(&http.Cookie{Name: middleware.CustomerCookie, Value: "alice"})
		for _, v := range auth {
			r.Header.Add("Authorization", v)
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		if w.Code != code || want != "" && w.Body.String() != want || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s auth=%v got code %d body %q", path, auth, w.Code, w.Body.String())
		}
	}
	var group sync.WaitGroup
	for range 64 {
		for _, key := range []string{"alice", "bob"} {
			group.Go(func() { check("/v1/whoami", []string{"Bearer " + key}, 200, key) })
		}
	}
	group.Wait()
	revoked.Store(true)
	for _, bad := range [][]string{nil, {"Bearer alice"}, {"Bearer invalid"}, {"Basic bob"}, {"Bearer bob", "Bearer alice"}} {
		check("/v1/whoami", bad, 401, "")
	}
	check("/v1/whoami", []string{"Bearer bob"}, 200, "bob")
	check("/v1/whoami", []string{"Bearer offline"}, 503, "")
	check("/healthz", nil, 200, "")
	check("/", nil, 404, "")
	check("/control/orders", []string{"Bearer bob"}, 404, "")
}

type labOrders struct {
	order.Repository
	task, file string
}

func (o labOrders) Tasks(_ context.Context, id string) ([]map[string]any, error) {
	if id != o.task {
		return nil, nil
	}
	return []map[string]any{{"id": id, "operation": "video", "outputs": []any{map[string]any{"file_id": o.file}}}}, nil
}

type labFiles struct {
	asset.Repository
	asset.Store
	file string
}

func (s labFiles) Files(_ context.Context, id string) ([]map[string]any, error) {
	if id != s.file {
		return nil, nil
	}
	return []map[string]any{{"id": id, "status": "ready"}}, nil
}
func (s labFiles) Object(_ context.Context, id string) (media.Meta, error) {
	if id != s.file {
		return media.Meta{}, media.ErrUnavailable
	}
	return media.Meta{MIME: "video/mp4", Key: id}, nil
}

type labStream struct{ *strings.Reader }

func (labStream) Close() error { return nil }
func (s labFiles) Open(_ context.Context, key string) (io.ReadSeekCloser, error) {
	if key != s.file {
		return nil, media.ErrUnavailable
	}
	return labStream{strings.NewReader("fixture")}, nil
}

// The video endpoint authorizes the caller before it issues a download link.
// The object itself is a time-limited capability, not a second customer API.
func TestLabDownloadBoundary(t *testing.T) {
	ports, err := config.LocalTopology()
	if err != nil {
		t.Fatal(err)
	}
	signer := signing.New(ports.Origin(), make([]byte, 32))
	customer, gateway := &LabMux{}, &LabMux{}
	active := func(context.Context) (bool, error) { return true, nil }
	const task = "7026c0ff-3f97-4111-980b-6b78b0992f6a"
	const file = "b7961a0a-062d-404b-9880-69ba24f898fd"
	const other = "ca9b83ba-4166-4805-8f81-62f80a627176"
	var legacy http.Handler
	for _, entry := range []struct{ key, task, file string }{{"alice", task, file}, {"bob", other, other}} {
		orders := labOrders{task: entry.task, file: entry.file}
		ordersHTTP := API(ports, entry.key, "test", api.New(order.New(orders, signer.Link)).Register)
		customer.Bind(entry.key, ordersHTTP, active)
		files := labFiles{file: entry.file}
		transferHTTP := Transfer(ports, entry.key, "test", mediaHandler.New(asset.New(files, files, signer)).Register)
		gateway.Bind(entry.key, transferHTTP, active)
		if entry.key == "alice" {
			legacy = ordersHTTP
			// Only the signed object for this one owner is used in this fixture.
			gateway.Public = transferHTTP
		}
	}
	call := func(h http.Handler, method, url, key string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, url, nil)
		req.AddCookie(&http.Cookie{Name: middleware.CustomerCookie, Value: "alice"})
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("%s expected %d got %d", method, code, res.Code)
		}
		return res
	}
	content := ports.Origin() + "/v1/videos/" + task + "/content"
	metadata := ports.Origin() + "/v1/files/" + file
	// Retired raw cookies cannot authorize even a single-tenant receiver.
	if call(legacy, "GET", content, "", 401).Header().Get("Location") != "" {
		t.Fatal("a legacy cookie issued a signed link")
	}
	call(legacy, "GET", content, "alice", 302)
	call(customer, "GET", content, "", 401)
	call(gateway, "GET", metadata, "", 401)
	call(gateway, "GET", metadata, "alice", 200)
	call(gateway, "GET", metadata, "bob", 404)
	denied := call(customer, "GET", content, "bob", 404)
	if denied.Header().Get("Location") != "" {
		t.Fatal("issued cross-tenant link")
	}
	link := call(customer, "GET", content, "alice", 302).Header().Get("Location")
	if !strings.HasPrefix(link, ports.Origin()+"/objects/"+file+"?") {
		t.Fatal("unexpected download path")
	}
	if call(gateway, "GET", link, "", 200).Body.String() != "fixture" {
		t.Fatal("wrong object")
	}
	call(gateway, "HEAD", link, "", 200)
	call(gateway, "PUT", link, "alice", 403)
	call(gateway, "GET", strings.Replace(link, file, other, 1), "bob", 403)
	call(gateway, "GET", signer.Link("GET", file, time.Now().Add(-time.Second)), "alice", 403)
}
