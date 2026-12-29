// Command load exercises an isolated local Relay stack using fixed concurrency.
// A successful submit means HTTP acceptance only. Audit delivery separately.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type options struct {
	base, mode, prefix, model, prompt string
	n, c, repeat, seconds             int
}

func main() {
	var o options
	flag.StringVar(&o.base, "url", "http://127.0.0.1:8910", "local Relay origin")
	flag.IntVar(&o.n, "n", 100, "total HTTP requests, including replays")
	flag.IntVar(&o.c, "c", 10, "concurrent callers")
	flag.StringVar(&o.mode, "mode", "models", "models, balance, quote, submit or overview")
	flag.IntVar(&o.repeat, "repeat", 1, "requests per idempotency key for submit")
	flag.StringVar(&o.prefix, "prefix", fmt.Sprintf("bench-%d", time.Now().UnixNano()), "unique run label, reuse only to replay")
	flag.StringVar(&o.model, "model", "seedance-2.6", "platform model")
	flag.StringVar(&o.prompt, "prompt", "本地压测，山间日出", "generation prompt, accepts local scenario tags")
	flag.IntVar(&o.seconds, "seconds", 5, "requested output duration")
	flag.Parse()
	token := os.Getenv("RELAY_API_KEY")
	if o.mode == "overview" {
		token = os.Getenv("RELAY_ADMIN_KEY")
	}
	result, err := run(o, token)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type sample struct {
	duration    time.Duration
	status      int
	failure, id string
}

var paths = map[string]string{
	"models": "/v1/models", "balance": "/v1/balance", "overview": "/control/overview",
	"quote": "/v1/quotes", "submit": "/v1/videos",
}

func (o options) request(token string) (*http.Request, []byte, error) {
	if !regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]{1,5}/?$`).MatchString(o.base) || token == "" {
		return nil, nil, errors.New("require local 127.0.0.1 HTTP endpoint and matching RELAY_API_KEY or RELAY_ADMIN_KEY")
	}
	if paths[o.mode] == "" || o.n <= 0 || o.c <= 0 || o.repeat < 1 || (o.mode != "submit" && o.repeat != 1) ||
		!regexp.MustCompile(`^[A-Za-z0-9._:-]{1,107}$`).MatchString(o.prefix) {
		return nil, nil, errors.New("invalid mode, counts, or prefix")
	}
	path, method := paths[o.mode], "GET"
	var body []byte
	if o.mode == "submit" || o.mode == "quote" {
		method = "POST"
		input := map[string]any{"model": o.model, "prompt": o.prompt, "aspect_ratio": "16:9", "route_class": "standard", "duration": o.seconds, "resolution": "720p", "references": []string{}}
		if o.model == "gpt-image-2.6" {
			delete(input, "duration")
			input["count"], input["aspect_ratio"], input["resolution"] = 1, "1:1", "1k"
			if o.mode == "submit" {
				path = "/v1/images/generations"
			}
		}
		var err error
		if body, err = json.Marshal(input); err != nil {
			return nil, nil, err
		}
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(o.base, "/")+path, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, body, nil
}

// Interleave A B C A B C within a window of concurrent callers. The final
// incomplete window may send fewer than repeat requests per key.
func (o options) group(i int) int {
	width := max(1, o.c/o.repeat)
	first := i / (width * o.repeat) * width
	batch := min(width, 1+(o.n-1)/o.repeat-first)
	return first + (i-first*o.repeat)%batch
}

func run(o options, token string) (map[string]any, error) {
	base, body, err := o.request(token)
	if err != nil {
		return nil, err
	}
	o.c = min(o.c, o.n)
	// Never consult a proxy or follow redirects. Preflight the simulated stack
	// before sending credentials or any measured requests.
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: o.c, IdleConnTimeout: 30 * time.Second},
		Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Get(strings.TrimSuffix(o.base, "/") + "/healthz")
	if err != nil {
		return nil, err
	}
	var health struct{ Mode, Status string }
	err = json.NewDecoder(resp.Body).Decode(&health)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || health.Mode != "mock" || health.Status != "ok" {
		return nil, errors.New("target must report healthy mock mode")
	}
	results := make([]sample, o.n)
	var next atomic.Int64
	var ready, done sync.WaitGroup
	gate := make(chan struct{})
	ready.Add(o.c)
	for range o.c {
		done.Go(func() {
			ready.Done()
			<-gate
			for {
				i := int(next.Add(1) - 1)
				if i >= o.n {
					return
				}
				req := base.Clone(base.Context())
				if len(body) > 0 {
					req.Body = io.NopCloser(bytes.NewReader(body))
					req.ContentLength = int64(len(body))
					// Intentionally no GetBody. A lost POST response must be counted.
				}
				if o.mode == "submit" {
					req.Header.Set("Idempotency-Key", o.prefix+"-"+strconv.Itoa(o.group(i)))
				}
				start := time.Now()
				s := measure(client, req, o.mode)
				s.duration = time.Since(start)
				results[i] = s
			}
		})
	}
	ready.Wait()
	start := time.Now()
	close(gate)
	done.Wait()
	return summarize(o, results, time.Since(start)), nil
}

func measure(client *http.Client, req *http.Request, mode string) sample {
	resp, err := client.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return sample{failure: "timeout"}
		}
		return sample{failure: "transport"}
	}
	defer resp.Body.Close()
	s := sample{status: resp.StatusCode}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.failure = "short_body"
		return s
	}
	var result struct {
		ID         string
		Available  *int64 `json:"available_mu"`
		Authorized *int64 `json:"authorized_mu"`
		Channel    *struct{}
		Data       []struct{}
		Error      struct{ Code string }
	}
	err = json.Unmarshal(data, &result)
	expected := 200
	if mode == "submit" {
		expected = 202
	}
	if s.status != expected {
		s.failure = "http_" + strconv.Itoa(s.status)
		if result.Error.Code != "" {
			s.failure += ":" + result.Error.Code
		}
	} else if err != nil || (mode == "submit" && result.ID == "") || (mode == "balance" && result.Available == nil) ||
		(mode == "quote" && result.Authorized == nil) || (mode == "overview" && result.Channel == nil) ||
		(mode == "models" && len(result.Data) == 0) {
		s.failure = "invalid_response"
	} else if mode == "submit" {
		s.id = result.ID
	}
	return s
}

func summarize(o options, results []sample, elapsed time.Duration) map[string]any {
	latencies := make([]time.Duration, len(results))
	code, fail := map[int]int{}, map[string]int{}
	ids, keys := map[string]int{}, map[int]string{}
	ok, conflicts := 0, 0
	for i, s := range results {
		latencies[i] = s.duration
		code[s.status]++
		if s.failure != "" {
			fail[s.failure]++
			continue
		}
		ok++
		if o.mode == "submit" {
			k := o.group(i)
			prev, seen := ids[s.id]
			if (keys[k] != "" && keys[k] != s.id) || (seen && prev != k) {
				conflicts++
			}
			if !seen {
				ids[s.id] = k
			}
			if keys[k] == "" {
				keys[k] = s.id
			}
		}
	}
	slices.Sort(latencies)
	ms := func(p int) float64 { return float64(latencies[(p*len(latencies)-1)/100]) / float64(time.Millisecond) }
	t := elapsed.Seconds()
	out := map[string]any{"mode": o.mode, "n": o.n, "c": o.c, "repeat": o.repeat, "prefix": o.prefix, "elapsed_s": t,
		"rps": float64(o.n) / t, "ok": ok, "ok_rps": float64(ok) / t, "status": code, "errors": fail,
		"p50_ms": ms(50), "p95_ms": ms(95), "p99_ms": ms(99), "max_ms": ms(100)}
	if o.mode == "submit" {
		expected := 1 + (o.n-1)/o.repeat
		out["expected_keys"], out["missing_keys"], out["id_conflicts"] = expected, expected-len(keys), conflicts
		out["unique_ids"], out["unique_rps"] = len(ids), float64(len(ids))/t
	}
	return out
}
