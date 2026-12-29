package media

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"relay/internal/domain/media"
	"relay/internal/service/asset"
	"relay/internal/signing"
)

type customerFiles struct {
	gateway
	file, idem string
	writes     int
}

func (g *customerFiles) Register(_ context.Context, idem string, _ media.FileForm) (string, error) {
	g.idem = idem
	return g.file, nil
}

func (g *customerFiles) ClaimUpload(context.Context, string) (media.UploadLease, error) {
	return media.UploadLease{MIME: "video/mp4", Size: 6}, nil
}

func (g *customerFiles) Put(context.Context, io.Reader, string, int64) (media.Meta, error) {
	g.writes++
	return media.Meta{}, nil
}

func (g *customerFiles) VerifyUpload(context.Context, string, time.Time, media.Meta) error {
	return nil
}

func (g *customerFiles) Files(_ context.Context, id string) ([]map[string]any, error) {
	if id != "" && id != g.file {
		return nil, nil
	}
	return []map[string]any{{"id": g.file, "status": "ready"}}, nil
}

func TestCustomerFileRoutes(t *testing.T) {
	const (
		alice = "6eaaa9f6-9a38-45eb-a501-a475653d72be"
		bob   = "2b2221dd-58d2-48ac-b5b1-8750d1fb9e34"
		body  = `{"filename":"video.mp4","content_type":"video/mp4","size_bytes":6}`
	)
	files := map[string]*customerFiles{
		alice: {file: "89261467-10f3-4701-b557-0d7edaae78cc"},
		bob:   {file: "ae7bf512-69d4-4ca0-b94c-9afc28d5af4c"},
	}
	worker := &gateway{}
	signer := signing.New("http://127.0.0.1:8810", []byte("test-only"))
	var authenticated string
	r := gin.New()
	register := RegisterCustomers(func(*gin.Context) string { return authenticated }, func(tenant string) *asset.Service {
		return asset.New(files[tenant], files[tenant], signer.ForTenant(tenant))
	}, asset.New(worker, worker, signer))
	register(r.Group("/v1"), r)
	request := func(tenant, method, target, payload string, status int) string {
		t.Helper()
		authenticated = tenant
		req := httptest.NewRequest(method, target, strings.NewReader(payload))
		req.Header.Set("Idempotency-Key", "same-key")
		req.Header.Set("X-Tenant-ID", alice)
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: got %d, expected %d", method, target, out.Code, status)
		}
		return out.Body.String()
	}
	request("", "POST", "/v1/files", body, http.StatusUnauthorized)
	grant := func(tenant string) asset.Grant {
		t.Helper()
		var g asset.Grant
		raw := request(tenant, "POST", "/v1/files", body, http.StatusCreated)
		if err := json.Unmarshal([]byte(raw), &g); err != nil || g.ID != files[tenant].file || files[tenant].idem != "same-key" {
			t.Fatalf("wrong tenant registration: %q %v", raw, err)
		}
		return g
	}
	a, b := grant(alice), grant(bob)
	if a.ID == b.ID || a.ID != grant(alice).ID {
		t.Fatal("idempotency crossed tenants")
	}
	request("", "PUT", a.URL, "abcdef", 401)
	request(bob, "PUT", a.URL, "abcdef", 403)
	request(alice, "GET", a.URL, "", 403)
	request(alice, "PUT", a.URL, "abcdef", 200)
	request(bob, "GET", "/v1/files/"+a.ID+"?tenant_id="+alice, "", 404)
	if listing := request(bob, "GET", "/v1/files", "", 200); !strings.Contains(listing, b.ID) || strings.Contains(listing, a.ID) {
		t.Fatalf("leaked listing: %s", listing)
	}
	var file struct{ URL string }
	if err := json.Unmarshal([]byte(request(alice, "GET", "/v1/files/"+a.ID, "", 200)), &file); err != nil {
		t.Fatal(err)
	}
	request("", "GET", file.URL, "", 401)
	request(bob, "GET", file.URL, "", 403)
	request(bob, "HEAD", file.URL, "", 403)
	request(alice, "PUT", file.URL, "", 403)
	request(alice, "HEAD", file.URL, "", 200)
	request(alice, "GET", file.URL, "", 200)
	path := "/v1/files/" + a.ID + "/content"
	public := "/objects/" + a.ID
	request("", "GET", strings.Replace(file.URL, path, public, 1), "", 403)
	request("", "PUT", strings.Replace(a.URL, path, public, 1), "abcdef", 404)
	input := signer.Link("GET", a.ID, time.Now().Add(time.Minute))
	request(alice, "GET", strings.Replace(input, public, path, 1), "", 403)
	request("", "GET", input, "", 200)
	if files[alice].writes != 1 || files[bob].writes != 0 || files[alice].opened != 2 ||
		files[bob].opened != 0 || worker.opened != 1 {
		t.Fatal("wrong customer or worker storage accessed")
	}
}
