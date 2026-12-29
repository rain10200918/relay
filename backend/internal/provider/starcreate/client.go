package starcreate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	api              = "/api/open/v1"
	maxResponseBytes = 4 << 20
	maxDownloadBytes = 512 << 20
)

var (
	errConfig   = errors.New("starcreate: invalid provider configuration")
	errNetwork  = errors.New("starcreate: upstream unavailable")
	errDownload = errors.New("starcreate: download blocked or unavailable")
)

type Client struct {
	base, origin, key string
	hosts             map[string]bool
	mock              bool
	http              *http.Client

	mu     sync.Mutex
	known  map[string]expectation
	counts map[string]int
}

type expectation struct {
	media, model string
	count        int
}

// New pins the native origin. Test mode is limited to IPv4 loopback and
// cannot be used to forward the mock credential to a remote service.
func New(base, key string, downloadHosts []string, mock bool) (*Client, error) {
	base = strings.TrimSuffix(base, "/")
	u, err := url.Parse(base)
	if err != nil || key == "" || strings.IndexFunc(key, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return nil, errConfig
	}
	if mock {
		if u.Hostname() != "127.0.0.1" || u.Port() == "" || base != "http://"+u.Host+api {
			return nil, errConfig
		}
	} else if base != "https://starcreateai.com"+api {
		return nil, errConfig
	}
	c := &Client{base: base, origin: strings.TrimSuffix(base, api), key: key, mock: mock,
		hosts: make(map[string]bool), known: make(map[string]expectation), counts: make(map[string]int)}
	for _, h := range downloadHosts {
		if h == "" {
			continue
		}
		if !hostname.MatchString(h) {
			return nil, errConfig
		}
		c.hosts[h] = true
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second}
	if !mock {
		dialer.ControlContext = publicOnly
	}
	// No ambient proxies/cookies, redirects, HTTP/2 stream retries or
	// transparent decompression. Check the resolved address at connect time.
	c.http = &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout: 30 * time.Second, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: noRedirect, Timeout: 3 * time.Minute}
	return c, nil
}

func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicOnly(_ context.Context, _, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return errNetwork
	}
	ip := ap.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && ip.As16()[0]&0xe0 != 0x20) {
		return errNetwork
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return errNetwork
		}
	}
	return nil
}

type response struct {
	status     int
	retryAfter int
	body       []byte
}

func (c *Client) call(ctx context.Context, endpoint string, body []byte) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	method := http.MethodGet
	var input io.Reader
	if body != nil {
		method = http.MethodPost
		input = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+endpoint, input)
	if err != nil {
		return response{}, errWire
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.GetBody = nil // the transport must never replay a purchase
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return response{}, errNetwork
	}
	defer res.Body.Close()
	out := response{status: res.StatusCode}
	if res.StatusCode == http.StatusTooManyRequests {
		// A slow or invalid error body must not turn a known cooldown into
		// a transport timeout. Keep the longest valid header.
		now := time.Now()
		for _, value := range res.Header.Values("Retry-After") {
			out.retryAfter = max(out.retryAfter, retrySeconds(value, now))
		}
		return out, nil
	}
	out.body, err = io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil || len(out.body) > maxResponseBytes {
		return response{}, errNetwork
	}
	return out, nil
}

func (c *Client) Catalog(ctx context.Context) ([]json.RawMessage, error) {
	res, err := c.call(ctx, "/models", nil)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if res.status != 200 || !uniqueJSON(res.body) || json.Unmarshal(res.body, &rows) != nil || len(rows) == 0 {
		return nil, errJSON
	}
	counts := make(map[string]int)
	for _, row := range rows {
		var entry struct {
			Model string `json:"model"`
			Type  string `json:"modelType"`
			Count int    `json:"outputCount"`
		}
		if json.Unmarshal(row, &entry) != nil || strings.TrimSpace(entry.Model) == "" || counts[entry.Model] != 0 {
			return nil, errJSON
		}
		switch entry.Type {
		case "", "video":
			counts[entry.Model] = 1
		case "image":
			if entry.Count < 1 || entry.Count > 128 {
				return nil, errJSON
			}
			counts[entry.Model] = entry.Count
		default:
			return nil, errJSON
		}
	}
	c.mu.Lock()
	c.counts = counts
	c.mu.Unlock()
	return rows, nil
}

// Submit sends exactly one initial request. It is not a replay API.
// A transport error is always an unknown outcome, even on context timeout.
func (c *Client) Submit(ctx context.Context, media string, body []byte) (Result, error) {
	q, err := parseBody(media, body, c.mock)
	if err != nil {
		return Result{Status: "unknown", Code: "INVALID_WIRE"}, err
	}
	c.mu.Lock()
	count := c.counts[q.Model]
	c.mu.Unlock()
	if media == "video" {
		count = 1
	}
	if count == 0 && media == "image" {
		// A restart may precede discovery; never infer multi-image delivery
		// from the number of links in the receipt.
		switch q.Model {
		case "gpt-image-2.6":
			count = 1
		case "mj-v8.2":
			count = 4
		}
	}
	want := expectation{media, q.Model, count}
	res, err := c.call(ctx, "/"+media+"s/tasks", body)
	if err != nil {
		return Result{Status: "unknown", Code: "NETWORK_ERROR"}, err
	}
	out := c.decision(res, want, "")
	if out.ID != "" {
		c.mu.Lock()
		// PollFor works without this bounded convenience cache.
		if len(c.known) >= 4096 {
			clear(c.known)
		}
		c.known[out.ID] = want
		c.mu.Unlock()
	}
	return out, nil
}

// Poll is for a task submitted by this instance. Durable workers use PollFor.
func (c *Client) Poll(ctx context.Context, media, id string) (Result, error) {
	c.mu.Lock()
	want, ok := c.known[id]
	c.mu.Unlock()
	if !ok || want.media != media {
		return Result{Status: "unknown", Code: "UNKNOWN_TASK"}, errWire
	}
	return c.PollFor(ctx, media, id, want.model, want.count)
}

// PollFor takes the original approved model and batch size, so an old task
// can be checked even after catalog changes or a process restart.
func (c *Client) PollFor(ctx context.Context, media, id, model string, count int) (Result, error) {
	if media == "video" {
		count = 1
	}
	if (media != "video" && media != "image") || !taskID.MatchString(id) || model == "" || count < 1 || count > 128 {
		return Result{Status: "unknown", Code: "INVALID_TASK"}, errWire
	}
	res, err := c.call(ctx, "/"+media+"s/tasks/"+id, nil)
	if err != nil {
		return Result{Status: "unknown", ID: id, Code: "NETWORK_ERROR"}, err
	}
	return c.decision(res, expectation{media, model, count}, id), nil
}

func (c *Client) target(link string) (target string, attachKey bool) {
	if strings.HasPrefix(link, "/api/") {
		path, _, _ := strings.Cut(link, "?")
		if apiPath.MatchString(path) && !unsafeURL.MatchString(link) {
			return c.origin + link, true
		}
	} else if !c.mock && c.hosts[httpsHost(link)] {
		return link, false
	}
	return "", false
}

// Download streams a bounded response. Even a fully-qualified link to the
// provider's own domain is treated as a signed URL and receives no API key.
func (c *Client) Download(ctx context.Context, link string) (io.ReadCloser, error) {
	target, auth := c.target(link)
	if target == "" {
		return nil, errDownload
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errDownload
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errDownload
	}
	if resp.StatusCode != 200 || resp.ContentLength == 0 || resp.ContentLength > maxDownloadBytes {
		resp.Body.Close()
		return nil, errDownload
	}
	return http.MaxBytesReader(nil, resp.Body, maxDownloadBytes), nil
}
