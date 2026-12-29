package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"relay/internal/domain/media"
	"relay/internal/service/asset"
	"relay/internal/signing"
)

type gateway struct {
	asset.Repository
	asset.Store
	opened int
}

type stream struct{ *bytes.Reader }

func (stream) Close() error { return nil }

func (g *gateway) Object(context.Context, string) (media.Meta, error) {
	return media.Meta{Key: "example", MIME: "video/mp4", Duration: 5000}, nil
}
func (g *gateway) Open(context.Context, string) (io.ReadSeekCloser, error) {
	g.opened++
	return stream{bytes.NewReader([]byte("abcdef"))}, nil
}

func TestSignedEndpoint(t *testing.T) {
	fake := &gateway{}
	signer := signing.New("http://127.0.0.1:8810", make([]byte, 32))
	router := gin.New()
	New(asset.New(fake, fake, signer)).Register(router.Group("/v1"), router)
	link := signer.Link(http.MethodGet, "aa2cf40f-2d4b-478a-ab43-70054e17f9c7", time.Now().Add(time.Minute))
	for _, test := range []struct {
		method, url, span, body string
		status                  int
	}{
		{"GET", link + "0", "", "", 403},
		{"PUT", link, "", "", 403},
		{"HEAD", link, "", "", 200},
		{"GET", link, "", "abcdef", 200},
		{"GET", link, "bytes=1-3", "bcd", 206},
	} {
		req := httptest.NewRequest(test.method, test.url, nil)
		if test.span != "" {
			req.Header.Set("Range", test.span)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != test.status || out.Body.String() != test.body {
			t.Fatalf("%s: got %d %q", test.method, out.Code, out.Body.String())
		}
		if test.status < 400 && out.Header().Get("X-Duration-Ms") != "5000" {
			t.Fatal("provider input meter missing")
		}
	}
	if fake.opened != 3 {
		t.Fatal("invalid signature reached object store")
	}
}
