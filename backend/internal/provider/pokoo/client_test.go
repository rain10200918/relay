package pokoo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/pokoodata"
	"relay/internal/provider"
	"relay/internal/signing"
)

var keyA = strings.Repeat("a", 64)
var keyB = strings.Repeat("b", 64)

func fixture(t *testing.T) (*Client, *Client, []byte) {
	t.Helper()
	raw := pokoodata.Catalog
	server := httptest.NewServer(Mock(raw, []byte("mp4"), keyA, keyB))
	t.Cleanup(server.Close)
	a, err := New(server.URL+"/v1", keyA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(server.URL+"/v1", keyB)
	if err != nil {
		t.Fatal(err)
	}
	return a, b, raw
}

func video(model, prompt string) provider.Request {
	return provider.Request{RequestID: "local-ticket", Media: "video", Model: model, Prompt: prompt, Aspect: "16:9", Resolution: "720p", Duration: 7}
}

func send(t *testing.T, c *Client, q provider.Request) provider.Result {
	t.Helper()
	raw, err := c.Build(q)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("client_request_id")) || bytes.Contains(raw, []byte("price")) || bytes.Contains(raw, []byte("local-ticket")) {
		t.Fatal("internal field on wire")
	}
	result, err := c.Submit(t.Context(), q.Media, raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func download(t *testing.T, c *Client, link, want string) {
	t.Helper()
	r, err := c.Download(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || string(got) != want {
		t.Fatalf("download: %q %v", got, err)
	}
}

func TestNativeCatalogAndCredentialIsolation(t *testing.T) {
	c, other, source := fixture(t)
	rows, err := c.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(rows)
	var left, right any
	if err != nil || json.Unmarshal(source, &left) != nil || json.Unmarshal(actual, &right) != nil || !reflect.DeepEqual(left, right) {
		t.Fatalf("catalog mismatch %s", actual)
	}
	models, err := c.Models(t.Context())
	if err != nil || len(models) != 3 {
		t.Fatalf("models: %+v %v", models, err)
	}
	for _, m := range models {
		if !m.Available || m.SpecHash == "" || !matches(m.Points, m.PriceCNY) {
			t.Fatalf("bad native model %+v", m)
		}
	}
	ctx := t.Context()
	q := video("KOKO-seedance-2.6", "[429]")
	accepted := send(t, c, q)
	if accepted.Status != "accepted" || !strings.HasPrefix(accepted.ID, "tsk_") {
		t.Fatalf("submit: %+v", accepted)
	}
	poll := func(client *Client) provider.Result {
		r, err := client.PollFor(ctx, "video", accepted.ID, q.Model, 1)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := poll(other); r.Code != "NOT_FOUND" {
		t.Fatalf("wrong credential recovered %+v", r)
	}
	if r := poll(c); r.Status != "throttled" || r.RetryAfter != 2 {
		t.Fatalf("throttle: %+v", r)
	}
	final := poll(c)
	if final.Status != "succeeded" || final.Beans != "60" {
		t.Fatalf("poll: %+v", final)
	}
	download(t, c, final.URL, "mp4")
	if _, err := other.Download(ctx, final.URL); err == nil {
		t.Fatal("cross-key download")
	}
	if b, err := other.Balance(ctx); err != nil || b.Points != "100000" {
		t.Fatalf("other balance: %+v %v", b, err)
	}
}

func TestBillingAndRefund(t *testing.T) {
	c, _, _ := fixture(t)
	ctx := t.Context()
	q := video("KOKO-happywan-FLQZ-720p", "[running]")
	q.Duration = 45
	done := send(t, c, q)
	if done.Status != "accepted" {
		t.Fatal(done)
	}
	r, err := c.PollFor(ctx, "video", done.ID, q.Model, 1)
	if err != nil || r.Status != "running" {
		t.Fatal(r, err)
	}
	r, err = c.PollFor(ctx, "video", done.ID, q.Model, 1)
	if err != nil || r.Status != "succeeded" || r.Beans != "55" {
		t.Fatalf("per-task: %+v %v", r, err)
	}
	q.Prompt = "[fail]"
	failed := send(t, c, q)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			r, err := c.PollFor(ctx, "video", failed.ID, q.Model, 1)
			if err != nil || r.Status != "refunded" || r.Beans != "55" {
				t.Errorf("refund: %+v %v", r, err)
			}
		})
	}
	wg.Wait()
	if b, err := c.Balance(ctx); err != nil || b.Points != "99945" || b.CNY != "9994.5" || !b.Spendable {
		t.Fatalf("net: %+v %v", b, err)
	}
	q = video("KOKO-seedance-2.5-full", "[noinvoice]")
	q.Duration = 6
	accepted := send(t, c, q)
	if r, err := c.PollFor(ctx, "video", accepted.ID, q.Model, 1); err != nil || r.Status != "succeeded" || r.Beans != "" {
		t.Fatalf("missing invoice: %+v", r)
	}
}

func TestUnknownAndRefusedPOST(t *testing.T) {
	c, _, _ := fixture(t)
	q := video("KOKO-seedance-2.6", "[submit429]")
	if r := send(t, c, q); r.Status != "unknown" || r.Code != "RATE_LIMITED" || r.RetryAfter != 2 {
		t.Fatal(r)
	}
	for _, prompt := range []string{"[reject]", "[balance]"} {
		q.Prompt = prompt
		if r := send(t, c, q); r.Status != "rejected" {
			t.Fatal(r)
		}
	}
	q.Prompt = "[timeout]"
	body, err := c.Build(q)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.Submit(t.Context(), "video", body); err == nil || r.Status != "unknown" || r.ID != "" {
		t.Fatal(r, err)
	}
	if b, err := c.Balance(t.Context()); err != nil || b.Points != "99940" {
		t.Fatalf("lost response must not resend: %+v %v", b, err)
	}
}

func TestSignedReferenceReads(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.Query().Get("sig") == "" {
			t.Error("credential forwarded or signature missing")
		}
		n.Add(1)
		fmt.Fprint(w, "ref")
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	t.Setenv("RELAY_API_PORT", u.Port())
	signer := signing.New(server.URL, []byte("test"))
	link := signer.Link("GET", "f09c8de0-3642-45b0-98f8-d98598d599ac", time.Now().Add(time.Hour))
	c, _, _ := fixture(t)
	q := video("KOKO-seedance-2.6", "reference")
	q.Images, q.Videos, q.Audios = []string{link}, []string{link}, []string{link}
	if r := send(t, c, q); r.Status != "accepted" || n.Load() != 3 {
		t.Fatal(r, n.Load())
	}
	q.Model = "KOKO-happywan-FLQZ-720p"
	q.Images = slices.Repeat([]string{link}, 50)
	q.Videos = slices.Repeat([]string{link}, 10)
	if _, err := c.Build(q); err == nil {
		t.Error("more than 60 references accepted")
	}
	q.Audios = nil
	if _, err := c.Build(q); err != nil {
		t.Error("60 references: ", err)
	}
	q.Images = []string{server.URL + "/admin"}
	if _, err := c.Build(q); err == nil {
		t.Error("non-reference URL allowed")
	}
}

func TestPinnedOriginsAndWire(t *testing.T) {
	for _, base := range []string{"http://pokoo.wiki/v1", "https://pokoo.wiki.other/v1", "http://user@127.0.0.1:9123/v1", "http://127.0.0.1:65536/v1", "http://127.0.0.1:9001/v1?target=localhost", "https://pokoo.wiki/v1"} {
		if _, err := New(base, keyA); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	c, err := New(origin+"/v1", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Catalog(t.Context()); err == nil {
		t.Fatal("unreviewed live catalog accepted")
	}
	for _, link := range []string{"https://other.invalid/api/media/tsk_1", origin + ".other/api/media/tsk_1", "//api/media/tsk_1", "/api/media/tsk_1#", "/api/media/tsk_1?next=redirect", "/v1/videos/tsk_1/content%2f..", "/v1/videos/tsk_2/content"} {
		if c.mediaURL(link, "tsk_1") != "" {
			t.Errorf("allowed %s", link)
		}
	}
	link := origin + "/v1/videos/tsk_1/content"
	for _, body := range []string{
		`{"status":"completed","id":"tsk_1","output":{"url":"/v1/videos/tsk_1/content"}}`,
		`{"status":"completed","id":"tsk_1","data":{"url":"/v1/videos/tsk_1/content"},"mock_charge_points":5,"points":4}`,
	} {
		r := c.receipt(response{status: 200, body: []byte(body)}, "video", "m", "tsk_1")
		if r.Status != "succeeded" || r.URL != link || r.Beans != "" {
			t.Fatalf("alias or live billing: %+v", r)
		}
	}
	for _, body := range []string{
		`{"status":"failed","id":"tsk_2"}`,
		`{"status":"failed","model":"other","id":"tsk_1"}`,
		`{"status":"failed","id":"tsk_1","\u0069d":"tsk_1"}`,
		`{"status":"completed","id":"tsk_1","url":"/api/media/tsk_2"}`,
		`{"status":"completed","id":"tsk_1","error":{"message":"unavailable"},"url":"/api/media/tsk_1"}`,
	} {
		r := c.receipt(response{status: 200, body: []byte(body)}, "video", "m", "tsk_1")
		if r.Status != "unknown" || r.URL != "" {
			t.Errorf("unsafe receipt: %+v", r)
		}
	}
	now := time.Now()
	if got := retrySeconds(now.Add(9*time.Second).UTC().Format(http.TimeFormat), now); got != 9 {
		t.Fatalf("retry after: %d", got)
	}
}

func TestOnlyReviewedVideoContracts(t *testing.T) {
	c, _, _ := fixture(t)
	for _, tc := range []struct {
		model    string
		min, max int
		allowed  []int
	}{
		{"KOKO-seedance-2.6", 4, 30, nil},
		{"KOKO-seedance-2.5-full", 5, 30, []int{5, 6, 8, 10, 12, 15, 20, 25, 30}},
		{"KOKO-happywan-FLQZ-720p", 4, 45, nil},
	} {
		for d := 0; d <= 46; d++ {
			q := video(tc.model, "test")
			q.Duration = d
			wire, err := c.Build(q)
			valid := d >= tc.min && d <= tc.max && (tc.allowed == nil || slices.Contains(tc.allowed, d))
			if valid != (err == nil) {
				t.Fatalf("%s at %ds: %v", tc.model, d, err)
			}
			if valid && !bytes.Contains(wire, []byte(`"resolution":"720P"`)) {
				t.Fatal("wire resolution")
			}
		}
	}
	q := video("KOKO-happywan-FLQZ-720p", "test")
	q.Media = "image"
	if _, err := c.Build(q); err == nil {
		t.Fatal("non-video request accepted")
	}
	q.Media = "video"
	q.Resolution = "1080p"
	if _, err := c.Build(q); err == nil {
		t.Fatal("unreviewed resolution accepted")
	}
	q.Resolution = "720p"
	q.Model = "unapproved-route"
	if _, err := c.Build(q); err == nil {
		t.Fatal("unreviewed model accepted")
	}
	q.Model = "KOKO-happywan-FLQZ-720p"
	wire, err := c.Build(q)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append(wire[:len(wire)-1], []byte(`,"extra":0}`)...)
	if _, err := c.Submit(t.Context(), "video", tampered); err == nil {
		t.Fatal("extra fields accepted")
	}
}

func TestNativeQuoteDriftAndThrottling(t *testing.T) {
	e := approved["KOKO-seedance-2.6"]
	for _, tc := range []struct {
		name   string
		change func(*Model)
	}{
		{"bad currency", func(m *Model) { m.PriceCNY = "5.9" }},
		{"old fingerprint", func(m *Model) { m.Points = "61"; m.PriceCNY = "6.1" }},
		{"missing fingerprint", func(m *Model) { m.SpecHash = "" }},
		{"conflicting availability", func(m *Model) { m.Available = false }},
		{"unapproved pricing mode", func(m *Model) { m.BillingMode = "per_second" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := e.native()
			tc.change(&m)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reply(w, 200, map[string]any{"object": "list", "data": []Model{m}})
			}))
			defer s.Close()
			c, err := New(s.URL+"/v1", keyA)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Catalog(t.Context()); err == nil {
				t.Fatal("unsafe quote accepted")
			}
		})
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Retry-After", "75")
		w.Header().Add("Retry-After", "2")
		w.WriteHeader(429)
		fmt.Fprint(w, "invalid error body")
	}))
	defer s.Close()
	c, err := New(s.URL+"/v1", keyA)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.PollFor(t.Context(), "video", "tsk_test", e.Model, 1)
	if err != nil || out.Status != "throttled" || out.RetryAfter != 75 {
		t.Fatalf("retry: %+v %v", out, err)
	}
}
