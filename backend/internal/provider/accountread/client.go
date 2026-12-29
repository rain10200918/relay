// Package accountread is an admin-only, read-only client. It has no task API,
// URL override, browser cookies, simulator adapters or write methods.
package accountread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"relay/internal/provider/publicstatus"
)

type Balance struct {
	Amount        string `json:"amount"`
	Unit          string `json:"unit"`
	CNY           string `json:"cny,omitempty"`
	PointsPerYuan string `json:"pointsPerYuan,omitempty"`
}

type Snapshot struct {
	Authenticated bool                `json:"authenticated"`
	Balance       *Balance            `json:"balance,omitempty"`
	Items         []publicstatus.Item `json:"items,omitempty"`
	CatalogSource string              `json:"catalogSource,omitempty"`
	Warnings      []string            `json:"warnings,omitempty"`
	Errors        []string            `json:"errors,omitempty"`
	RetryAt       time.Time           `json:"-"`
}

type Client struct {
	http   *http.Client
	public interface {
		Read(context.Context, string) (publicstatus.Report, error)
	}
}

func New() *Client {
	return WithPublic(publicstatus.New())
}

func WithPublic(feeds *publicstatus.Client) *Client {
	return &Client{
		public: feeds,
		http: &http.Client{
			Timeout:       12 * time.Second,
			Transport:     &http.Transport{Proxy: nil, MaxConnsPerHost: 4, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 5 * time.Second, ForceAttemptHTTP2: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type attemptKey struct{}
type attempt struct {
	provider string
	retry    time.Time
}

func (c *Client) Read(ctx context.Context, provider, key string) Snapshot {
	a := &attempt{provider: provider}
	ctx = context.WithValue(ctx, attemptKey{}, a)
	var s Snapshot
	switch provider {
	case "pokoo":
		s = c.pokoo(ctx, key)
	case "starcreate":
		s = c.starcreate(ctx, key)
	default:
		return Snapshot{Errors: []string{"不支持此渠道"}}
	}
	// A compromised endpoint could echo a credential in an otherwise valid
	// model name. Drop the entire observation in that case, never log the body.
	raw, err := json.Marshal(s)
	needle, _ := json.Marshal(key)
	if err != nil || bytes.Contains(raw, needle[1:len(needle)-1]) {
		s = Snapshot{Errors: []string{"渠道返回异常，已隐藏本次结果"}}
	}
	s.RetryAt = a.retry
	return s
}

var errLimited = errors.New("上游限流，等待重试窗口")

func retryAt(h http.Header, now time.Time) time.Time {
	var after time.Time
	for _, v := range h.Values("Retry-After") {
		v = strings.TrimSpace(v)
		t, err := http.ParseTime(v)
		if err != nil {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				continue
			}
			t = now.Add(time.Duration(min(n, uint64((1<<63-1)/time.Second))) * time.Second)
		}
		if t.After(after) {
			after = t
		}
	}
	if !after.After(now) {
		return now.Add(time.Minute)
	}
	return after
}

func (c *Client) get(ctx context.Context, endpoint, authName, authValue string) ([]byte, error) {
	var owner string
	switch endpoint {
	case starAccountURL:
		owner = "starcreate"
	case "https://pokoo.wiki/v1/balance", "https://pokoo.wiki/v1/models":
		owner = "pokoo"
	default:
		return nil, errors.New("此接口不在只读清单内")
	}
	a, _ := ctx.Value(attemptKey{}).(*attempt)
	if (a != nil && a.provider != owner) || authName != "Authorization" || !strings.HasPrefix(authValue, "Bearer ") {
		return nil, errors.New("渠道或认证方式不匹配")
	}
	if a != nil && time.Now().Before(a.retry) {
		return nil, errLimited
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("读取请求无效")
	}
	req.Header.Set(authName, authValue)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	r, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("连接上游失败或超时")
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("上游拒绝访问，请检查 Key 及查询权限")
	case http.StatusTooManyRequests:
		if a != nil {
			a.retry = retryAt(r.Header, time.Now())
		}
		return nil, errLimited
	case http.StatusOK:
	default:
		return nil, errors.New("上游返回 HTTP " + strconv.Itoa(r.StatusCode))
	}
	const maxBody = 8 << 20
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(b) > maxBody || !json.Valid(b) {
		return nil, errors.New("上游响应无效或过大")
	}
	return b, nil
}
