package starcreate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const requestID = "1573b89b-998c-4973-b747-a06ac57b474a"
const catalogFixture = `[
{"model":"SEEDANCE_26_V3","minDuration":4,"maxDuration":30,"aspectRatios":["16:9"],"resolutions":["720p"],"maxImages":2,"maxVideos":1,"maxAudios":1,"currency":"HAPPY_BEANS","billingMode":"PER_REQUEST","priceUnit":"REQUEST","priceBeans":55},
{"model":"gpt-image-2.6","modelType":"image","resolutions":["1k","4k"],"aspectRatios":["1:1","16:9"],"aspectRatiosByResolution":{"4k":["16:9"]},"outputCount":1,"currency":"HAPPY_BEANS","billingMode":"PER_REQUEST","priceUnit":"REQUEST","priceBeans":1,"resolutionPrices":{"1k":1,"4k":2}},
{"model":"mj-v8.2","modelType":"image","aspectRatios":["1:1"],"outputCount":4,"currency":"HAPPY_BEANS","billingMode":"PER_REQUEST","priceUnit":"REQUEST","priceBeans":12}
]`

func wireVideo(t *testing.T, prompt string) []byte {
	t.Helper()
	b, err := Build("video", "SEEDANCE_26_V3", requestID, prompt, "720p", "16:9", 5, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func local(t *testing.T, h http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	c, err := New(server.URL+api, "mock-key", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNativeHTTP(t *testing.T) {
	for _, tc := range []struct {
		media, model, res, aspect, price string
		duration, count                  int
	}{
		{"video", "SEEDANCE_26_V3", "720p", "16:9", "55", 5, 1},
		{"image", "gpt-image-2.6", "4k", "16:9", "2", 0, 1},
		{"image", "mj-v8.2", "base", "1:1", "12", 0, 4},
	} {
		t.Run(tc.model, func(t *testing.T) {
			ctx := t.Context()
			c := local(t, Mock([]byte(catalogFixture), []byte("video"), []byte("image")))
			rows, err := c.Catalog(ctx)
			if err != nil || len(rows) != 3 {
				t.Fatalf("catalog %d %v", len(rows), err)
			}
			body, err := Build(tc.media, tc.model, requestID, "沿海岸飞行。", tc.res, tc.aspect, tc.duration, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.res == "base" && bytes.Contains(body, []byte("resolution")) || tc.media == "image" && bytes.Contains(body, []byte("duration")) || bytes.Contains(body, []byte("count")) {
				t.Fatalf("internal field: %s", body)
			}
			initial, err := c.Submit(ctx, tc.media, body)
			if err != nil || initial.Status != "accepted" || initial.ID == "" || initial.Beans != tc.price {
				t.Fatal(initial, err)
			}
			repeated, err := c.Submit(ctx, tc.media, body)
			if err != nil || repeated.ID != initial.ID {
				t.Fatal(repeated, err)
			}
			changed := bytes.ReplaceAll(body, []byte("海岸"), []byte("河岸"))
			conflict, err := c.Submit(ctx, tc.media, changed)
			if err != nil || conflict.Code != "CONFLICT" || conflict.Status != "unknown" {
				t.Fatal(conflict, err)
			}
			running, err := c.Poll(ctx, tc.media, initial.ID)
			if err != nil || running.Status != "running" {
				t.Fatal(running, err)
			}
			// Recreate the worker to drop all cached task and catalog state.
			next, err := New(c.base, c.key, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			done, err := next.PollFor(ctx, tc.media, initial.ID, tc.model, tc.count)
			if err != nil || done.Status != "succeeded" || len(done.URLs) != tc.count || (tc.count == 1) != (done.URL != "") {
				t.Fatal(done, err)
			}
			other, err := New(c.base, "different-account", nil, true)
			if err != nil {
				t.Fatal(err)
			}
			wrongAccount, err := other.PollFor(ctx, tc.media, initial.ID, tc.model, tc.count)
			if err != nil || wrongAccount.Status != "unknown" || wrongAccount.Beans != "" {
				t.Fatal(wrongAccount, err)
			}
			for _, link := range done.URLs {
				rc, err := next.Download(ctx, link)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(rc)
				rc.Close()
				if err != nil || string(data) != tc.media {
					t.Fatal(string(data), err)
				}
				if _, err := other.Download(ctx, link); err == nil {
					t.Fatal("cross-account download")
				}
			}
		})
	}
}

// Keep the six enabled upstream routes in sync with the approved local
// catalog. A directory update must not quietly change these fixture costs.
func TestLocalCatalogRoutes(t *testing.T) {
	catalog, err := os.ReadFile("../../../db/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	c := local(t, Mock(catalog, nil, nil))
	if _, err := c.Catalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, route := range []struct{ model, beans string }{
		{"SEEDANCE_26_V3", "55"},
		{"SEEDANCE_26_SECONDS", "35"},
		{"SEEDANCE_25_PER_SECOND", "39.6"},
		{"WAN_HAPPYWAN_45_PRIME", "40"},
		{"WAN_HAPPYWAN_SECONDS", "20"},
		{"gpt-image-2.6", "1"},
	} {
		t.Run(route.model, func(t *testing.T) {
			media, res, ratio, seconds := "video", "720p", "16:9", 10
			if route.model == "gpt-image-2.6" {
				media, res, ratio, seconds = "image", "1k", "1:1", 0
			}
			// Different attempts must not share a provider request ID.
			id := requestID[:len(requestID)-1] + strconv.Itoa(i)
			b, err := Build(media, route.model, id, "海岸", res, ratio, seconds, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			out, err := c.Submit(t.Context(), media, b)
			if err != nil || out.Status != "accepted" || out.Beans != route.beans {
				t.Fatal(out, err)
			}
		})
	}
}

func TestHTTPRecoveryDecisions(t *testing.T) {
	for _, tc := range []struct{ flag, initial, final string }{
		{"202", "unknown", "succeeded"}, {"429", "accepted", "succeeded"},
		{"fail", "accepted", "failed"}, {"refund", "accepted", "refunded"},
		{"timeout", "unknown", ""}, {"submit429", "unknown", ""}, {"reject", "rejected", ""},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			ctx := t.Context()
			h := Mock([]byte(catalogFixture), nil, nil)
			var posts atomic.Int32
			c := local(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts.Add(1)
				}
				h.ServeHTTP(w, r)
			}))
			initial, err := c.Submit(ctx, "video", wireVideo(t, "海边 ["+tc.flag+"]"))
			if (err != nil) != (tc.flag == "timeout") || initial.Status != tc.initial || posts.Load() != 1 {
				t.Fatal(initial, err, posts.Load())
			}
			if tc.final == "" {
				if initial.ID != "" || initial.Beans != "" || tc.flag == "submit429" && initial.RetryAfter != 2 {
					t.Fatal(initial)
				}
				return
			}
			if initial.ID == "" {
				t.Fatal(initial)
			}
			if tc.flag == "429" {
				throttled, err := c.Poll(ctx, "video", initial.ID)
				if err != nil || throttled.Status != "throttled" || throttled.RetryAfter != 2 || throttled.ID != initial.ID {
					t.Fatal(throttled, err)
				}
			}
			for _, want := range []string{"running", tc.final} {
				out, err := c.Poll(ctx, "video", initial.ID)
				if err != nil || out.ID != initial.ID || out.Status != want || posts.Load() != 1 {
					t.Fatal(out, err)
				}
			}
		})
	}
}

func TestConcurrentIdempotency(t *testing.T) {
	c := local(t, Mock([]byte(catalogFixture), nil, nil))
	body := wireVideo(t, "test")
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	for range cap(ids) {
		wg.Go(func() {
			out, err := c.Submit(t.Context(), "video", body)
			if err != nil || out.Status != "accepted" {
				t.Error(out, err)
			}
			ids <- out.ID
		})
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		if id != first || id == "" {
			t.Fatal("duplicate purchase")
		}
	}
}

func TestWire(t *testing.T) {
	const one = "https://read.example.com/ref.mp4?b=2&a=1&sig=x%2By"
	const two = "https://read.example.com/ref.jpg?sig=y"
	body, err := Build("video", "m", requestID, "原文 & <示例>", "720p", "16:9", 10, []string{two, one}, []string{one}, []string{one})
	if err != nil || !strings.Contains(string(body), one) || !strings.Contains(string(body), "原文 & <示例>") {
		t.Fatal(err, string(body))
	}
	q, err := parseBody("video", body, false)
	if err != nil || q.Images[0] != two || q.Images[1] != one {
		t.Fatal(q, err)
	}
	for _, field := range []string{`"count":2`, `"prompt":"second"`, `"PROMPT":"other"`, `"channel":"buyer"`, `"webhook_id":"secret"`} {
		b := append(bytes.Clone(body[:len(body)-1]), []byte(","+field+"}")...)
		if _, err := parseBody("video", b, false); err == nil {
			t.Fatal(field)
		}
	}
	for _, id := range []string{"invalid", "00000000-0000-0000-0000-000000000000", strings.ToUpper(requestID)} {
		if _, err := Build("image", "m", id, "test", "base", "1:1", 0, nil, nil, nil); err == nil {
			t.Fatal(id)
		}
	}
	if _, err := Build("image", "m", requestID, "test", "base", "1:1", 0, nil, []string{one}, nil); err == nil {
		t.Fatal("image accepted video")
	}
}

func TestBadCatalog(t *testing.T) {
	for _, bad := range []string{`[]`, `{}`, `null`, `[{"model":"a","model":"b"}]`, `[{"model":"a"},{"model":"a"}]`, `[{"model":"a","modelType":"image"}]`, `[{"model":"m"}]{}`} {
		c := local(t, Mock([]byte(bad), nil, nil))
		if _, err := c.Catalog(t.Context()); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestReceiptEvidence(t *testing.T) {
	c := &Client{}
	want := expectation{"video", "m", 1}
	for _, tc := range []struct {
		http                                int
		id, body, status, expectedID, beans string
	}{
		{201, "", `{"taskId":"t","status":"RUNNING","model":"m","priceBeans":41.140}`, "running", "t", "41.140"},
		{202, "", `{"taskId":"t","status":"FAILED","model":"m"}`, "unknown", "t", ""},
		{202, "", `{"status":"RECONCILING","model":"m"}`, "unknown", "", ""},
		{422, "", `{"code":"INVALID_PARAMETERS","status":null}`, "unknown", "", ""},
		{422, "", `{"code":"INVALID_PARAMETERS","taskId":"x"}`, "unknown", "", ""},
		{400, "", `{"code":"INVALID_JSON"}`, "rejected", "", ""},
		{402, "", `{"code":"INSUFFICIENT_BALANCE"}`, "rejected", "", ""},
		{402, "", `{"code":"KEY_QUOTA_EXCEEDED"}`, "rejected", "", ""},
		{401, "", `{"code":"INVALID_JSON"}`, "unknown", "", ""},
		{409, "", `{"code":"INVALID_PARAMETERS"}`, "unknown", "", ""},
		{503, "", `{"taskId":"t","status":"FAILED","model":"m"}`, "unknown", "", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"CANCELLED"}`, "failed", "t", ""},
		{200, "t", `{"taskId":"t","model":"changed","status":"REFUNDED","priceBeans":4}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"other","model":"m","status":"FAILED","priceBeans":4}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"RUNNING","status":"FAILED"}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"RUNNING","priceBeans":"55"}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"RUNNING","priceBeans":-1}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"RUNNING","priceBeans":true}`, "unknown", "t", ""},
		{200, "t", `{"taskId":"t","model":"m","status":"RUNNING","priceBeans":1000000000000000}`, "unknown", "t", ""},
	} {
		got := c.decision(response{status: tc.http, body: []byte(tc.body)}, want, tc.id)
		if got.Status != tc.status || got.ID != tc.expectedID || got.Beans != tc.beans {
			t.Errorf("%+v got %+v", tc, got)
		}
	}
	for _, bad := range []string{"-1", "+42", "123.45", "8s"} {
		if retrySeconds(bad, time.Now()) != 0 {
			t.Error(bad)
		}
	}
	for _, links := range [][]string{{"/api/a"}, {"/api/a", "/api/a"}, {"/api/a", "http://other.test/x"}} {
		payload, _ := json.Marshal(map[string]any{"taskId": "t", "model": "m", "status": "SUCCEEDED", "imageUrls": links})
		got := c.decision(response{status: 200, body: payload}, expectation{"image", "m", 2}, "t")
		if got.Status != "succeeded" || len(got.URLs) != 0 || got.URL != "" || got.Code == "" {
			t.Fatal(got)
		}
	}
}

func TestRetryAfterSecondsAndHTTPDate(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 850_000_000, time.UTC)
	for value, want := range map[string]int{
		"1234567890": 1234567890, " 00072 ": 72,
		now.Add(35 * time.Second).Format(http.TimeFormat): 35,
		now.Add(-time.Minute).Format(http.TimeFormat):     0,
	} {
		if got := retrySeconds(value, now); got != want {
			t.Errorf("%q: %d, want %d", value, got, want)
		}
	}
	huge := retrySeconds(strings.Repeat("9", 100), now)
	if huge < 1234567890 || time.Duration(huge)*time.Second <= 0 {
		t.Fatalf("duration wrapped or truncated: %d", huge)
	}
}

func TestCreate429PreservesLongestDelayWithoutReplaying(t *testing.T) {
	var calls atomic.Int32
	c := local(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Add("Retry-After", "75")
		w.Header().Add("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	got, err := c.Submit(t.Context(), "video", wireVideo(t, "quota"))
	if err != nil || calls.Load() != 1 || got.Status != "unknown" || got.Code != "RATE_LIMITED" || got.RetryAfter != 75 {
		t.Fatalf("unexpected POST outcome: %+v calls=%d err=%v", got, calls.Load(), err)
	}
}

func TestNoConnectToInternalNetworks(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:80", "10.1.2.3:443", "100.64.1.1:443", "169.254.169.254:80", "[::ffff:127.0.0.1]:80", "[fc00::1]:443", "[64:ff9b::7f00:1]:443"} {
		if publicOnly(context.Background(), "tcp", addr, nil) == nil {
			t.Fatal(addr)
		}
	}
}
