package signing

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestTenantSignaturesAreIndependentOfWorkerLinks(t *testing.T) {
	const (
		tenant = "7532d7aa-0d0f-4562-ac8f-f4f32c3c507f"
		fileID = "06787b69-9418-4d58-be39-6439017c9b7b"
	)
	master := []byte("test-only")
	worker := New("http://127.0.0.1:8810", master)
	issuer := worker.ForTenant(tenant)
	reader := New("http://localhost:8810", master).ForTenant(tenant)
	other := worker.ForTenant("acc433f9-06b6-4333-9856-3cf5a6fdc142")
	end := time.Now().Add(time.Minute)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		link, err := url.Parse(issuer.Link(method, fileID, end))
		if err != nil || link.IsAbs() || link.Path != "/v1/files/"+fileID+"/content" {
			t.Fatalf("invalid same-origin file link: %v %v", link, err)
		}
		exp, sig := link.Query().Get("expires"), link.Query().Get("sig")
		if !reader.Verify(method, fileID, exp, sig) ||
			reader.Verify(http.MethodHead, fileID, exp, sig) != (method == http.MethodGet) {
			t.Fatal("same-tenant GET, HEAD or PUT verification failed")
		}
		if other.Verify(method, fileID, exp, sig) || worker.Verify(method, fileID, exp, sig) ||
			reader.Verify(method, tenant, exp, sig) || reader.Verify(method, fileID, exp+"0", sig) {
			t.Fatal("mismatched tenant, path, file or expiry verified")
		}
		expired, _ := url.Parse(issuer.Link(method, fileID, time.Now().Add(-time.Second)))
		if reader.Verify(method, fileID, expired.Query().Get("expires"), expired.Query().Get("sig")) {
			t.Fatal("expired link accepted")
		}
		legacy, _ := url.Parse(worker.Link(method, fileID, end))
		if !legacy.IsAbs() || legacy.Path != "/objects/"+fileID ||
			reader.Verify(method, fileID, exp, legacy.Query().Get("sig")) {
			t.Fatal("worker link was changed or is a customer capability")
		}
	}
}
