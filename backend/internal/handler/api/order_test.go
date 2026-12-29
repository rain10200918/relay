package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"relay/internal/domain/pricing"
	"relay/internal/dto"
	"relay/internal/service/order"
)

const taskID = "ae978220-6598-485e-9e7b-cd8e30d30d1c"

type testRepo struct {
	order.Repository
	available bool
	operation string
	delivered bool
}

func (r *testRepo) Product(_ context.Context, code, _, _ string) (pricing.Product, error) {
	if code == "image" {
		return pricing.Product{ID: "image", Media: "image", Available: r.available, Supported: true, Billing: "per_image", Unit: 200000, Ratio: "1:1"}, nil
	}
	return pricing.Product{ID: "test", Media: "video", Available: r.available, Supported: true, Billing: "per_second", StepMS: 1000, Unit: 500000, Ratio: "16:9", MaxSeconds: 30}, nil
}
func (r *testRepo) HasOffer(context.Context, string, dto.Input, int64, []int64) (bool, error) {
	return r.available, nil
}
func (r *testRepo) Replay(context.Context, string, string, string, dto.Input, *int64) (string, error) {
	return "", nil
}
func (r *testRepo) Accept(_ context.Context, _, _, op string, _ dto.Input, _ *int64) (string, error) {
	r.operation = op
	return taskID, nil
}
func (r *testRepo) Tasks(_ context.Context, _ string) ([]map[string]any, error) {
	outputs := []any{}
	if r.delivered {
		outputs = append(outputs, map[string]any{"file_id": "asset"})
	}
	return []map[string]any{{"id": taskID, "operation": r.operation, "outputs": outputs}}, nil
}
func (r *testRepo) Cancel(context.Context, string) (string, error) { return "succeeded", nil }
func (r *testRepo) Balance(context.Context) (int64, int64, error)  { return 2, 3, nil }
func (r *testRepo) Usage(context.Context, int64) ([]map[string]any, error) {
	return []map[string]any{}, nil
}
func (r *testRepo) Models(context.Context) ([]map[string]any, error) {
	return []map[string]any{{"id": "test"}}, nil
}

func TestCustomerHTTPContracts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := gin.New()
	r := &testRepo{available: true}
	signer := func(method, id string, _ time.Time) string {
		if method != "GET" || id != "asset" {
			t.Fatalf("wrong asset signature %s %s", method, id)
		}
		return "/objects/asset"
	}
	New(order.New(r, signer)).Register(g.Group("/v1"))
	invoke := func(method, path, body, key string, status int, contains string) http.Header {
		t.Helper()
		req := httptest.NewRequest(method, "/v1"+path, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Errorf("%s %s got %d %q, want %d containing %q", method, path, w.Code, w.Body.String(), status, contains)
		}
		return w.Header()
	}
	body := `{"model":"test","prompt":"sunset","duration":8}`
	invoke("GET", "/models", "", "", 200, `"data":[`)
	invoke("GET", "/balance", "", "", 200, `"currency":"CNY"`)
	invoke("GET", "/usage?after_seq=-1", "", "", 400, "invalid_cursor")
	invoke("GET", "/usage?after_seq=123", "", "", 200, `"data":[]`)
	invoke("POST", "/quotes", body, "", 200, `"authorized_mu":4000000`)
	invoke("POST", "/videos", body, "", 422, "invalid_request")
	invoke("POST", "/videos", `{"url":"bad"}`, "k", 400, "invalid_json")
	invoke("POST", "/images/generations", body, "k", 422, "unsupported_spec")
	invoke("POST", "/images/generations", `{"model":"image","prompt":"sunset"}`, "i", 202, "image_generation")
	invoke("GET", "/videos/"+taskID, "", "", 404, "")
	head := invoke("POST", "/videos", body, "k", 202, "video")
	if head.Get("Location") != "/v1/tasks/"+taskID || head.Get("Retry-After") != "2" {
		t.Errorf("submit headers %v", head)
	}
	invoke("GET", "/tasks", "", "", 200, `"data":[`)
	invoke("GET", "/tasks/x", "", "", 404, "")
	invoke("GET", "/videos/"+taskID+"/content", "", "", 409, "not_ready")
	r.delivered = true
	invoke("GET", "/tasks/"+taskID, "", "", 200, `"url":"/objects/asset"`)
	if h := invoke("GET", "/videos/"+taskID+"/content", "", "", 302, ""); h.Get("Location") != "/objects/asset" {
		t.Error(h)
	}
	invoke("POST", "/tasks/"+taskID+"/cancel", "", "", 409, "cancel_closed")
	r.available = false
	invoke("POST", "/quotes", body, "", 503, "route_unavailable")
	invoke("POST", "/videos", body, "k", 503, "route_unavailable")
}
