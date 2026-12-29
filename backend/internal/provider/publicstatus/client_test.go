package publicstatus

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Exercise the real http.Client redirect policy, without opening sockets.
func testReader(t *testing.T, reply func(string) *http.Response) *Client {
	t.Helper()
	c := New()
	c.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Body != nil || r.URL.User != nil ||
			len(r.Header) != 1 || r.Header.Get("Accept") != "application/json" {
			t.Error("expected anonymous JSON GET with no additional headers")
		}
		switch r.URL.String() {
		case starModels, pokooCatalog, pokooStatusURL:
			return reply(r.URL.String()), nil
		default:
			t.Error("unexpected outbound destination")
			return nil, ErrRead
		}
	})
	return c
}

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

const catalogBody = `[{"model":"SEEDANCE_26_V3"}]`

func statusBody(at time.Time) string {
	return `{"updatedAt":"` + at.UTC().Format(time.RFC3339Nano) + `","windowMinutes":10,"bucketMinutes":10,
	"items":[{"id":"demo","category":"video","groupTag":"Seedance 2.6","healthStatus":"ok"}]}`
}

func checkRead(t *testing.T, c *Client, provider string, want error) Report {
	t.Helper()
	r, err := c.Read(t.Context(), provider)
	if err != want || want != nil && (len(r.Items) != 0 || !r.FetchedAt.IsZero()) ||
		want == nil && (len(r.Items) != 1 || r.Provider != provider || r.FetchedAt.IsZero()) {
		t.Fatalf("%s: got %d items, err=%v; expected err=%v", provider, len(r.Items), err, want)
	}
	return r
}

func TestClientCacheNeverReplaysExpiredSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		c := testReader(t, func(string) *http.Response {
			switch calls.Add(1) {
			case 2:
				return response(503, "")
			case 3:
				return response(200, "not JSON")
			default:
				return response(200, catalogBody)
			}
		})
		first := checkRead(t, c, "starcreate", nil)
		time.Sleep(lifetime - time.Nanosecond)
		if !checkRead(t, c, "starcreate", nil).FetchedAt.Equal(first.FetchedAt) {
			t.Error("cache hit changed fetch time")
		}
		time.Sleep(time.Nanosecond)
		checkRead(t, c, "starcreate", ErrRead)
		checkRead(t, c, "starcreate", ErrRead)
		time.Sleep(8 * time.Second)
		checkRead(t, c, "starcreate", ErrFormat)
		time.Sleep(8 * time.Second)
		if !checkRead(t, c, "starcreate", nil).FetchedAt.Equal(time.Now()) || calls.Load() != 4 {
			t.Error("unexpected recovery or refresh count")
		}
	})
}

func TestClientCoalescesEvenWhenFirstReaderLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		c := testReader(t, func(string) *http.Response {
			calls.Add(1)
			<-release
			return response(200, catalogBody)
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		leader := make(chan error, 1)
		go func() { _, err := c.Read(ctx, "starcreate"); leader <- err }()
		synctest.Wait()
		for range 24 {
			go func() {
				r, err := c.Read(t.Context(), "starcreate")
				if err != nil || len(r.Items) != 1 {
					t.Errorf("shared read: %v", err)
				}
			}()
		}
		synctest.Wait()
		cancel()
		if <-leader != context.Canceled {
			t.Error("first reader did not leave")
		}
		close(release)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("got %d upstream calls", calls.Load())
		}
	})
}

func TestClientRejectsStaleAndFuturePokooStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		c := testReader(t, func(url string) *http.Response {
			if url == pokooCatalog {
				return response(200, "{}")
			}
			offset := []time.Duration{0, -5*time.Minute - time.Second, 2*time.Minute + time.Second}[calls.Add(1)-1]
			return response(200, statusBody(time.Now().Add(offset)))
		})
		checkRead(t, c, "pokoo", nil)
		time.Sleep(lifetime)
		checkRead(t, c, "pokoo", ErrStale)
		time.Sleep(8 * time.Second)
		checkRead(t, c, "pokoo", ErrStale)
	})
}

func TestClientRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name, limitedURL, retry string
		delay                   time.Duration
	}{
		{"longest header", pokooStatusURL, "45", 90 * time.Second},
		{"optional feed cools entire provider", pokooCatalog, "45", 45 * time.Second},
		{"invalid header", pokooStatusURL, "not a date", time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				start := time.Now()
				c := testReader(t, func(url string) *http.Response {
					if url == starModels {
						return response(200, catalogBody)
					}
					calls.Add(1)
					if url == tc.limitedURL && time.Now().Equal(start) {
						r := response(429, "")
						if tc.delay > time.Minute {
							r.Header.Add("Retry-After", start.Add(tc.delay).UTC().Format(http.TimeFormat))
						}
						r.Header.Add("Retry-After", tc.retry)
						return r
					}
					if url == pokooCatalog {
						return response(200, "{}")
					}
					return response(200, statusBody(time.Now()))
				})
				checkRead(t, c, "pokoo", ErrLimited)
				checkRead(t, c, "starcreate", nil)
				time.Sleep(tc.delay - time.Nanosecond)
				checkRead(t, c, "pokoo", ErrLimited)
				if calls.Load() != 2 {
					t.Error("called provider during cooldown")
				}
				time.Sleep(time.Nanosecond)
				checkRead(t, c, "pokoo", nil)
				if calls.Load() != 4 {
					t.Error("missing refresh after cooldown")
				}
			})
		})
	}
}

func TestClientRefusesRedirectsAndArbitraryURLs(t *testing.T) {
	var calls atomic.Int32
	c := testReader(t, func(string) *http.Response {
		calls.Add(1)
		r := response(302, "")
		r.Header.Set("Location", "https://other.invalid/next")
		return r
	})
	checkRead(t, c, "https://other.invalid/", ErrUnknown)
	checkRead(t, c, "starcreate", ErrRead)
	if calls.Load() != 1 {
		t.Errorf("expected one anonymous GET, got %d", calls.Load())
	}
}
