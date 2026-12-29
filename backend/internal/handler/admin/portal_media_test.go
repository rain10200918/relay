package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relay/internal/bootstrap/access"
	"relay/internal/bootstrap/transfer"
	"relay/internal/config"
	"relay/internal/domain/identity"
	"relay/internal/infrastructure/storage"
	"relay/internal/middleware"
	"relay/internal/service/asset"
	"relay/internal/signing"
)

// Exercise actual customer credentials, upload validation and storage against
// a fresh database and a private temporary directory. No workers or providers.
func TestPortalMediaPostgres(t *testing.T) {
	ctx := t.Context()
	pool := priceTestDB(t).DB
	for _, key := range []string{"SNAP_STORAGE_FILE", "S3_ENDPOINT", "S3_PREFIX"} {
		t.Setenv(key, "")
	}
	store, err := storage.New(t.TempDir())
	if err != nil || store.Endpoint() != "file://local" {
		t.Fatal("expected isolated local storage", err)
	}
	var node string
	if err := pool.QueryRow(ctx, "select id::text from storage_nodes where code='private'").Scan(&node); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Ports:  config.Topology{API: config.API, Transfer: config.Transfer},
		Master: []byte("private test media signing secret"),
	}
	handler := transfer.FileHandler(cfg, pool, store, node)
	auth := access.New(pool)
	register := func(name string) string {
		t.Helper()
		r, err := auth.RegisterCustomer(ctx, name, name+"@example.org", "local-test-password")
		if err != nil || r.Session == "" || r.User.TenantID == "" {
			t.Fatal("customer registration failed", err)
		}
		return r.Session
	}
	alice, bob := register("alice"), register("bob")
	p, err := auth.Authenticate(ctx, identity.Customer, alice, "", "files")
	if err != nil {
		t.Fatal(err)
	}
	key, fileKey, err := auth.Save(ctx, p, "", identity.KeySpec{Name: "media", Scopes: []string{"files"}})
	if err != nil {
		t.Fatal(err)
	}
	_, catalogKey, err := auth.Save(ctx, p, "", identity.KeySpec{Name: "models", Scopes: []string{"catalog"}})
	if err != nil {
		t.Fatal(err)
	}
	request := func(session, bearer, method, path string, body []byte, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, cfg.Ports.Origin()+path, bytes.NewReader(body))
		req.Header.Set("Idempotency-Key", "shared-idempotency-key")
		req.Header.Set("X-Tenant-ID", p.TenantID)
		if session != "" {
			req.AddCookie(&http.Cookie{Name: middleware.SessionCookie(identity.Customer), Value: session})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if method == "PUT" {
			req.Header.Set("Content-Type", "image/png")
		} else if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, req.URL.Path, out.Code, status)
		}
		return out.Body.Bytes()
	}

	var content bytes.Buffer
	if err := png.Encode(&content, image.NewGray(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	form := []byte(fmt.Sprintf(`{"filename":"reference.png","content_type":"image/png","size_bytes":%d}`, content.Len()))
	request("", "", "POST", "/v1/files", form, 401)
	request(alice, catalogKey, "POST", "/v1/files", form, 403)
	grant := func(session, bearer string) asset.Grant {
		t.Helper()
		var g asset.Grant
		raw := request(session, bearer, "POST", "/v1/files", form, 201)
		if err := json.Unmarshal(raw, &g); err != nil || g.ID == "" || !strings.HasPrefix(g.URL, "/v1/files/"+g.ID+"/content?") {
			t.Fatal("invalid upload grant", err)
		}
		return g
	}
	a, b := grant(alice, ""), grant(bob, "")
	if a.ID == b.ID || a.ID != grant("", fileKey).ID {
		t.Fatal("idempotency was not scoped by authenticated tenant")
	}
	file := "/v1/files/" + a.ID
	request("", "", "PUT", a.URL, content.Bytes(), 401)
	request(bob, "", "PUT", a.URL, content.Bytes(), 403)
	request("", fileKey, "PUT", a.URL, content.Bytes(), 200)
	request(bob, "", "POST", file+"/complete", nil, 404)
	var ready struct{ URL, Status string }
	if err := json.Unmarshal(request(alice, "", "POST", file+"/complete", nil, 200), &ready); err != nil || ready.Status != "ready" || ready.URL == "" {
		t.Fatal("owner could not complete a validated upload", err)
	}
	request(bob, "", "GET", file, nil, 404)
	if bytes.Contains(request(bob, "", "GET", "/v1/files", nil, 200), []byte(a.ID)) {
		t.Fatal("foreign media listed")
	}
	request("", "", "GET", ready.URL, nil, 401)
	request(bob, "", "GET", ready.URL, nil, 403)
	request(bob, "", "HEAD", ready.URL, nil, 403)
	request(alice, "", "HEAD", ready.URL, nil, 200)
	request("", catalogKey, "GET", ready.URL, nil, 403)
	for _, credentials := range [][2]string{{alice, ""}, {"", fileKey}} {
		if !bytes.Equal(request(credentials[0], credentials[1], "GET", ready.URL, nil, 200), content.Bytes()) {
			t.Fatal("download differed from uploaded bytes")
		}
	}
	request("", "", "GET", strings.Replace(ready.URL, file+"/content", "/objects/"+a.ID, 1), nil, 403)
	worker := signing.New("", cfg.Master).Link("GET", a.ID, time.Now().Add(time.Minute))
	request("", "", "GET", worker, nil, 404) // no active generation references this upload
	if err := auth.Revoke(ctx, p, "", key.ID); err != nil {
		t.Fatal(err)
	}
	request(alice, fileKey, "GET", ready.URL, nil, 401)
	if err := auth.Logout(ctx, p); err != nil {
		t.Fatal(err)
	}
	request(alice, "", "GET", ready.URL, nil, 401)
}
