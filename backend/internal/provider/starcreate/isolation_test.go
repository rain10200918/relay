package starcreate

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadPolicy(t *testing.T) {
	const origin = "https://starcreateai.com"
	const query = "?b=2&a=1&sig=x%2By"
	for _, bad := range []string{origin + ".example", "https://user@starcreateai.com", "https://127.0.0.1", "http://starcreateai.com", "http://127.0.0.1:8811"} {
		if _, err := New(bad+api, "secret", nil, false); err == nil {
			t.Fatal(bad)
		}
	}
	c, err := New(origin+api, "secret", []string{"cdn.example.com", "starcreateai.com"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ url, auth string }{
		{"/api/open/v1/content/t" + query, "Bearer secret"},
		{origin + "/api/open/v1/content/t" + query, ""},
		{"https://cdn.example.com/output.mp4" + query, ""},
	} {
		var calls int
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "GET" || r.Header.Get("Authorization") != item.auth || "?"+r.URL.RawQuery != query {
				t.Fatal("credential or signature mismatch")
			}
			w := httptest.NewRecorder()
			_, _ = w.WriteString("file")
			return w.Result(), nil
		})
		rc, err := c.Download(t.Context(), item.url)
		if err != nil {
			t.Fatal(err)
		}
		rc.Close()
		if calls != 1 {
			t.Fatal(calls)
		}
	}
	calls := 0
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		calls++
		w := httptest.NewRecorder()
		w.Header().Set("Location", "https://cdn.example.com/moved")
		w.WriteHeader(http.StatusTemporaryRedirect)
		return w.Result(), nil
	})
	for _, bad := range []string{"/api/../admin", "/api/%2f%2fevil", "//evil.test/a", "/api/x#fragment", "/api/x\\a",
		"https://u@cdn.example.com/a", "https://cdn.example.com.evil.test/a", "https://cdn.example.com:443/a",
		"https://cdn.example.com/a\nb", "http://cdn.example.com/output", "https://127.0.0.1/a"} {
		if _, err := c.Download(t.Context(), bad); err == nil {
			t.Fatal(bad)
		}
	}
	if calls != 0 {
		t.Fatal("unsafe URL reached transport")
	}
	if _, err := c.Download(t.Context(), "/api/redirect"); err == nil || calls != 1 {
		t.Fatal("redirect was followed")
	}
}

func TestReferenceReadsAndRoundedPrice(t *testing.T) {
	const model = "SEEDANCE_25_PER_SECOND"
	const catalog = `[{"model":"SEEDANCE_25_PER_SECOND","minDuration":4,"maxDuration":30,"aspectRatios":["16:9"],"resolutions":["720p"],"maxImages":1,"maxVideos":2,"maxAudios":1,"currency":"HAPPY_BEANS","billingMode":"PER_SECOND","priceUnit":"SECOND","priceBeans":3.96,"resolutionPrices":{"720p":3.96,"720p_with_video":2.42}}]`
	t.Setenv("RELAY_API_PORT", "8810")
	const objects = "http://127.0.0.1:8810/objects/"
	const prefix = objects + requestID + "?expires=2000000000&sig="
	for _, tc := range []struct {
		sig, status, beans string
		calls              int32
	}{
		{"first", "accepted", "41.14", 4},
		{"missing", "rejected", "", 2},
		{"redirect", "rejected", "", 2},
		{"expired", "rejected", "", 2},
		{"empty", "rejected", "", 2},
	} {
		t.Run(tc.sig, func(t *testing.T) {
			var calls atomic.Int32
			rt := transport(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.URL.Host != "127.0.0.1:8810" {
					t.Error("credential leak or unexpected host")
				}
				w := httptest.NewRecorder()
				switch r.URL.Query().Get("sig") {
				case "first":
					w.Header().Set("X-Duration-Ms", "2100")
				case "second":
					w.Header().Set("X-Duration-Ms", "3200")
				case "redirect":
					w.Header().Set("Location", "http://127.0.0.1:8810/admin")
					w.WriteHeader(302)
				case "expired":
					w.WriteHeader(403)
				case "empty":
					return w.Result(), nil
				}
				_, _ = io.WriteString(w, "object")
				return w.Result(), nil
			})
			c := local(t, mockWithTransport([]byte(catalog), nil, nil, rt))
			b, err := Build("video", model, requestID, "test", "720p", "16:9", 10, []string{prefix + "image"}, []string{prefix + tc.sig, prefix + "second"}, []string{prefix + "audio"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseBody("video", b, false); err == nil {
				t.Fatal("production accepted loopback references")
			}
			out, err := c.Submit(t.Context(), "video", b)
			if err != nil || out.Status != tc.status || out.Beans != tc.beans || calls.Load() != tc.calls {
				t.Fatal(out, calls.Load(), err)
			}
			if tc.status == "accepted" {
				if _, err := c.Submit(t.Context(), "video", b); err != nil || calls.Load() != tc.calls {
					t.Fatal("duplicate re-read references")
				}
			}
		})
	}
	for _, bad := range []string{objects + requestID, strings.Replace(prefix, "8810", "8811", 1) + "x", prefix + "x&sig=y", objects + "../" + requestID + "?expires=123&sig=x", prefix + "x#y"} {
		if localReference(bad) {
			t.Fatal(bad)
		}
	}
}

func TestLocalReferencesOnlyUseSharedOrigin(t *testing.T) {
	t.Setenv("RELAY_API_PORT", "8910")
	t.Setenv("RELAY_LISTEN_PORT", "18910")
	const path = "/objects/" + requestID + "?expires=2000000000&sig=x"
	if !localReference("http://127.0.0.1:8910" + path) {
		t.Fatal("shared object origin not accepted")
	}
	for _, host := range []string{"127.0.0.1:8810", "127.0.0.1:18910", "127.0.0.1:8910@evil.invalid", "localhost:8910", "127.0.0.1:8910.evil.invalid"} {
		if localReference("http://" + host + path) {
			t.Fatalf("accepted %s", host)
		}
	}
}
