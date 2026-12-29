package accountread

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReadBoundaries(t *testing.T) {
	c := New()
	count := 0
	c.http.Transport = pokooTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.URL.Host != "starcreateai.com" || r.Method != "GET" || r.URL.Path != "/api/open/v1/account" {
			t.Fatal("credential left approved GET origin")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://pokoo.wiki/v1/models"}}, Body: io.NopCloser(strings.NewReader("redirect"))}, nil
	})
	ctx := context.WithValue(t.Context(), attemptKey{}, &attempt{provider: "starcreate"})
	for _, url := range []string{"https://pokoo.wiki/v1/models", "http://starcreateai.com/api/open/v1/account", starAccountURL + "?redirect=x", "https://starcreateai.com/api/open/v1/videos/tasks", starAccountURL} {
		if _, err := c.get(ctx, url, "Authorization", "Bearer offline-only"); err == nil {
			t.Fatal("invalid request succeeded")
		}
	}
	if count != 1 {
		t.Fatal("request escaped allowlist")
	}
	now := time.Now().UTC().Truncate(time.Second)
	later := now.Add(time.Hour)
	if got := retryAt(http.Header{"Retry-After": {"1", later.Format(http.TimeFormat)}}, now); !got.Equal(later) {
		t.Fatal("wrong retry deadline")
	}
}
func TestDroppedEcho(t *testing.T) {
	s := pokooReadTest(t, []int{200, 200}, `{"object":"list","data":[{"id":"sk-unit-test-offline","category":"video","engine_family":"happywan"}]}`, `{"balance_points":34}`)
	if len(s.Items) > 0 || s.Authenticated || len(s.Errors) == 0 {
		t.Fatal("echoed secret made visible")
	}
}
