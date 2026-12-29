package publicstatus

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	starModels     = "https://starcreateai.com/api/open/v1/models"
	pokooStatusURL = "https://pokoo.wiki/api/public/model-availability"
	pokooCatalog   = "https://pokoo.wiki/api/public/bootstrap"
	maxBytes       = 8_000_000
	lifetime       = 25 * time.Second
)

var (
	ErrUnknown = errors.New("不支持的公示来源")
	ErrRead    = errors.New("上游公示读取失败")
	ErrFormat  = errors.New("上游数据格式异常")
	ErrStale   = errors.New("上游公示时间异常或数据已过期")
	ErrLimited = errors.New("上游限流，等待窗口恢复")
)

type snapshot struct {
	report  Report
	err     error
	expires time.Time
}

// The key space is limited to two fixed providers. No credentials, incoming
// request headers, user-supplied URLs or local fixtures enter this client.
type Client struct {
	http  *http.Client
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]snapshot
	group singleflight.Group
}

func New() *Client {
	return &Client{
		http: &http.Client{
			Transport:     &http.Transport{Proxy: nil, MaxConnsPerHost: 3, IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 5 * time.Second, ForceAttemptHTTP2: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now, cache: make(map[string]snapshot),
	}
}

type result struct {
	body  []byte
	retry time.Time
	err   error
}

func (c *Client) get(ctx context.Context, url string) result {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return result{err: ErrRead}
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return result{err: ErrRead}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		now := c.now()
		var retry time.Time
		for _, value := range res.Header.Values("Retry-After") {
			value = strings.TrimSpace(value)
			date, err := http.ParseTime(value)
			if err != nil {
				n, err := strconv.ParseUint(value, 10, 63)
				if err != nil {
					continue
				}
				date = now.Add(time.Duration(min(n, uint64((1<<63-1)/time.Second))) * time.Second)
			}
			if date.After(retry) {
				retry = date
			}
		}
		if !retry.After(now) {
			retry = now.Add(time.Minute)
		}
		return result{err: ErrLimited, retry: retry}
	}
	if res.StatusCode != http.StatusOK || res.ContentLength > maxBytes {
		return result{err: ErrRead}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return result{err: ErrRead}
	}
	return result{body: data}
}

func (c *Client) load(provider string) snapshot {
	// The caller may leave the page while another request is waiting on the same refresh.
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var primary, extra result
	var report Report
	var err error
	if provider == "pokoo" {
		details := make(chan result, 1)
		go func() { details <- c.get(ctx, pokooCatalog) }()
		primary = c.get(ctx, pokooStatusURL)
		extra = <-details
		report, err = parsePokoo(primary.body, extra.body)
	} else {
		primary = c.get(ctx, starModels)
		report, err = parseStarcreate(primary.body, nil)
	}
	now := c.now().UTC()
	if err != nil || (provider != "starcreate" && len(report.Items) == 0) {
		err = ErrFormat
	}
	if provider == "pokoo" && err == nil && (report.UpdatedAt == nil || report.UpdatedAt.Before(now.Add(-5*time.Minute)) || report.UpdatedAt.After(now.Add(2*time.Minute))) {
		err = ErrStale
	}
	if primary.err != nil {
		err = primary.err
	}
	expiry := now.Add(lifetime)
	if err != nil {
		expiry = now.Add(8 * time.Second)
		report = Report{}
	} else {
		report.FetchedAt = now
		report.Provider = provider
	}
	// A provider-wide cooldown also covers its optional price feed.
	for _, r := range []result{primary, extra} {
		if r.retry.After(expiry) {
			expiry = r.retry
		}
	}
	// Never extend the lifetime of a successful report to mask rate limiting.
	if expiry.After(now.Add(lifetime)) && err == nil {
		err = ErrLimited
		report = Report{}
	}
	return snapshot{report, err, expiry}
}

// Read coalesces concurrent requests and caches only newly fetched results.
// An expired success is replaced by a failure, never replayed as live data.
func (c *Client) Read(ctx context.Context, provider string) (Report, error) {
	if provider != "starcreate" && provider != "pokoo" {
		return Report{}, ErrUnknown
	}
	ch := c.group.DoChan(provider, func() (any, error) {
		c.mu.Lock()
		s := c.cache[provider]
		c.mu.Unlock()
		if !c.now().Before(s.expires) {
			s = c.load(provider)
			c.mu.Lock()
			c.cache[provider] = s
			c.mu.Unlock()
		}
		return s.report, s.err
	})
	select {
	case <-ctx.Done():
		return Report{}, ctx.Err()
	case v := <-ch:
		if v.Err != nil {
			return Report{}, v.Err
		}
		return v.Val.(Report), nil
	}
}
