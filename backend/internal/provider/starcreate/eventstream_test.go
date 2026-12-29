package starcreate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func readyClient(t *testing.T, rt transport) *Client {
	t.Helper()
	c, err := New("http://127.0.0.1:8911"+api, "synthetic-stream", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = rt
	return c
}

func TestWatchReadyFrames(t *testing.T) {
	maxID := strings.Repeat("a", 128)
	frames := strings.Join([]string{
		": heartbeat\r\n\r\n",
		"data: A-1_2\r\n\r\n",
		"data: ../invalid\n\n",
		"data: two\ndata: fields\n\n",
		"data: " + maxID + "x\n\n",
		"data:  leading_space\n\n",
		"data: " + maxID + "\n\n",
		"data: truncated\n",
	}, "")
	c := readyClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:8911/api/open/v1/mock-ready" ||
			r.Header.Get("Authorization") != "Bearer synthetic-stream" || r.Header.Get("Accept") != "text/event-stream" {
			t.Fatal("invalid handshake")
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 30*time.Second {
			t.Fatal("missing stream expiry")
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteString(frames)
		return w.Result(), nil
	})
	var got []string
	err := c.WatchReady(t.Context(), func() { got = append(got, "opened") }, func(id string) { got = append(got, id) })
	if !errors.Is(err, io.EOF) || !slices.Equal(got, []string{"opened", "A-1_2", maxID}) {
		t.Fatalf("unexpected frames %v, err=%v", got, err)
	}
}

func TestWatchReadyRejectsUnsafeResponse(t *testing.T) {
	opened := func() { t.Fatal("invalid handshake accepted") }
	emit := func(string) { t.Fatal("unexpected hint") }
	live, err := New("https://starcreateai.com"+api, "synthetic", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	live.http.Transport = transport(func(*http.Request) (*http.Response, error) { t.Fatal("production transport used"); return nil, nil })
	if err := live.WatchReady(t.Context(), opened, emit); !errors.Is(err, errConfig) {
		t.Fatal(err)
	}

	for _, status := range []int{200, 307, 401, 429, 503} {
		calls := 0
		c := readyClient(t, func(r *http.Request) (*http.Response, error) {
			calls++
			w := httptest.NewRecorder()
			w.Header().Set("Location", "http://127.0.0.1:8912/redirect")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Add("Retry-After", "123")
			w.Header().Add("Retry-After", "2")
			w.WriteHeader(status)
			w.WriteString("synthetic-stream")
			return w.Result(), nil
		})
		err := c.WatchReady(t.Context(), opened, emit)
		if err == nil || calls != 1 || strings.Contains(err.Error(), "synthetic-stream") {
			t.Fatalf("unsafe error handling for %d", status)
		}
		var limited interface{ RetryAfter() time.Duration }
		if errors.As(err, &limited) != (status == 429) || status == 429 && limited.RetryAfter() != 123*time.Second {
			t.Fatalf("invalid cooldown for %d", status)
		}
	}
}

func TestWatchReadyCancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	c, err := New(server.URL+api, "synthetic", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- c.WatchReady(ctx, func() { close(opened) }, func(string) { t.Error("unexpected event") })
	}()
	select {
	case <-opened:
	case <-time.After(3 * time.Second):
		t.Fatal("handshake timed out")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked read survived cancellation")
	}
}
