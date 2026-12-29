// Package pokoo implements KOKO's v1 protocol. There is no documented
// client_request_id deduplication. A consumed send permit is never replayed.
package pokoo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"relay/internal/provider"
)

const (
	origin      = "https://pokoo.wiki"
	maxBody     = 2 << 20
	maxResult   = 4 << 20
	maxDownload = 512 << 20
)

var (
	_           provider.Client = (*Client)(nil)
	errConfig                   = errors.New("pokoo: invalid client configuration")
	errWire                     = errors.New("pokoo: invalid request")
	errNetwork                  = errors.New("pokoo: invalid or missing response")
	errDownload                 = errors.New("pokoo: media unavailable or blocked")
	errCatalog                  = errors.New("pokoo: invalid or unreviewed catalog")
	mockKey                     = regexp.MustCompile("^[0-9a-f]{64}$")
	taskID                      = regexp.MustCompile("^[0-9A-Za-z_-]{1,128}$")
	mediaPath                   = regexp.MustCompile(`^/(?:v1/videos/([0-9A-Za-z_-]{1,128})/(?:content|download)|api/media/([0-9A-Za-z_-]{1,128}))(?:\?download=1)?$`)
)

type Client struct {
	origin, key string
	mock        bool
	http        *http.Client
}

// No third-party origins, environment proxies, cookies or redirects. Relay's
// lab registers only the loopback variant with a synthetic key.
func New(base, key string) (*Client, error) {
	base = strings.TrimSuffix(base, "/")
	host, ok := strings.CutSuffix(base, "/v1")
	if !ok {
		return nil, errConfig
	}
	mock := host != origin
	if mock {
		u, err := url.Parse(host)
		if err != nil || u.Hostname() != "127.0.0.1" || host != "http://"+u.Host || !mockKey.MatchString(key) {
			return nil, errConfig
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 || strconv.FormatUint(port, 10) != u.Port() {
			return nil, errConfig
		}
	} else if !strings.HasPrefix(key, "sk-") || len(key) <= 3 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return nil, errConfig
	}
	return &Client{origin: host, key: key, mock: mock, http: transport(mock)}, nil
}

func transport(mock bool) *http.Client {
	d := &net.Dialer{Timeout: 8 * time.Second}
	if !mock {
		d.ControlContext = func(_ context.Context, _, addr string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(addr)
			ip := ap.Addr().Unmap()
			if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || (ip.Is6() && ip.As16()[0]&0xe0 != 0x20) {
				return errNetwork
			}
			return nil
		}
	}
	return &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{
		DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10,
	}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

type response struct {
	status, retry int
	body          []byte
}

func retrySeconds(value string, now time.Time) int {
	value = strings.TrimSpace(value)
	const limit = min(int64(math.MaxInt), int64(math.MaxInt64/time.Second))
	if value != "" && value[0] >= '0' && value[0] <= '9' {
		var seconds int64
		for _, r := range value {
			if r < '0' || r > '9' {
				return 0
			}
			seconds = min(limit, seconds*10+int64(r-'0'))
		}
		return int(seconds)
	}
	until, err := http.ParseTime(value)
	if err != nil || !until.After(now) {
		return 0
	}
	return int(min(limit, until.Unix()-now.Unix()))
}

func (c *Client) call(ctx context.Context, path string, payload []byte) (response, error) {
	method, limit := http.MethodGet, 15*time.Second
	var body io.Reader
	if payload != nil {
		method, limit, body = http.MethodPost, time.Minute, bytes.NewReader(payload)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.origin+"/v1"+path, body)
	if err != nil {
		return response{}, errWire
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	res, err := c.http.Do(req)
	if err != nil {
		return response{}, errNetwork
	}
	defer res.Body.Close()
	out := response{status: res.StatusCode}
	if out.status == http.StatusTooManyRequests {
		now := time.Now()
		for _, v := range res.Header.Values("Retry-After") {
			out.retry = max(out.retry, retrySeconds(v, now))
		}
		return out, nil
	}
	out.body, err = io.ReadAll(io.LimitReader(res.Body, maxResult+1))
	if err != nil || len(out.body) > maxResult {
		return response{}, errNetwork
	}
	return out, nil
}

func (c *Client) Submit(ctx context.Context, media string, body []byte) (provider.Result, error) {
	q, err := parse(media, body, c.mock)
	if err != nil {
		return provider.Result{Status: "unknown", Code: "INVALID_WIRE"}, err
	}
	r, err := c.call(ctx, "/videos", body)
	if err != nil {
		return provider.Result{Status: "unknown", Code: "NETWORK_ERROR"}, err
	}
	return c.receipt(r, media, q.Model, ""), nil
}

func (c *Client) PollFor(ctx context.Context, media, id, model string, count int) (provider.Result, error) {
	if media != "video" || count != 1 || !taskID.MatchString(id) || !reviewed(model) {
		return provider.Result{Status: "unknown", Code: "INVALID_TASK"}, errWire
	}
	r, err := c.call(ctx, "/videos/"+id, nil)
	if err != nil {
		return provider.Result{Status: "unknown", ID: id, Code: "NETWORK_ERROR"}, err
	}
	return c.receipt(r, media, model, id), nil
}

// Accept only the documented same-origin download paths. An absolute
// untrusted URL never becomes an authenticated GET via suffix matching.
func (c *Client) mediaURL(raw, id string) string {
	path := strings.TrimPrefix(raw, c.origin)
	m := mediaPath.FindStringSubmatch(path)
	if m == nil || id != "" && m[1]+m[2] != id {
		return ""
	}
	return c.origin + path
}

func (c *Client) Download(ctx context.Context, link string) (io.ReadCloser, error) {
	target := c.mediaURL(link, "")
	if target == "" {
		return nil, errDownload
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errDownload
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errDownload
	}
	if res.StatusCode != 200 || res.ContentLength == 0 || res.ContentLength > maxDownload {
		res.Body.Close()
		return nil, errDownload
	}
	return http.MaxBytesReader(nil, res.Body, maxDownload), nil
}
