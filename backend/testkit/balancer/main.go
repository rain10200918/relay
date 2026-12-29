// Local-only round-robin proxy for the two-replica test. No application retries.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

type replica struct {
	addr    string
	up      atomic.Bool
	calls   atomic.Uint64
	handler *httputil.ReverseProxy
}

func addr(n int) string { return "127.0.0.1:" + strconv.Itoa(n) }

func start(base int, name string) []*replica {
	var pair []*replica
	for _, offset := range []int{10, 20} {
		target := &url.URL{Scheme: "http", Host: addr(base + offset)}
		r := &replica{addr: target.Host}
		r.handler = &httputil.ReverseProxy{
			Rewrite:      func(p *httputil.ProxyRequest) { p.SetURL(target); p.Out.Host = p.In.Host },
			Transport:    &http.Transport{MaxIdleConnsPerHost: 256, IdleConnTimeout: 30 * time.Second, DisableCompression: true, ResponseHeaderTimeout: 95 * time.Second},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(503) },
		}
		pair = append(pair, r)
		go func() {
			c := &http.Client{Timeout: 750 * time.Millisecond, Transport: &http.Transport{IdleConnTimeout: 5 * time.Second}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
			for {
				resp, err := c.Get(target.String() + "/healthz")
				ok := false
				if err == nil {
					var data struct{ Service, Mode, Status string }
					ok = resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&data) == nil && data.Mode == "mock" && data.Service == name && data.Status == "ok"
					resp.Body.Close()
				}
				r.up.Store(ok)
				time.Sleep(200 * time.Millisecond)
			}
		}()
	}
	var rr atomic.Uint64
	go func() {
		s := http.Server{Addr: addr(base), ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Host != addr(base) && req.Host != "localhost:"+strconv.Itoa(base) {
				w.WriteHeader(403)
				return
			}
			index := rr.Add(1)
			for i := range 2 {
				r := pair[(index+uint64(i))%2]
				if r.up.Load() {
					if req.URL.Path != "/healthz" {
						r.calls.Add(1)
					}
					r.handler.ServeHTTP(w, req)
					return
				}
			}
			w.WriteHeader(503)
		})}
		log.Fatal(s.ListenAndServe())
	}()
	return pair
}
func main() {
	port := flag.Int("base", 8910, "first loopback port for the test cluster")
	onlyAPI := flag.Bool("api-only", false, "only balance customer API replicas")
	flag.Parse()
	if os.Getenv("RELAY_MULTI_LAB") == "1" {
		switch base := os.Getenv("RELAY_API_PORT"); base {
		case "", "9010":
			*port = 9010
		case "9110", "9210", "9310", "9410", "9510", "9610", "9710", "9810", "9910", "10010", "10210", "10310", "10410", "10610", "10710", "10810", "11010", "11110", "11210", "11310", "11410", "11510", "11610", "11710", "11810", "11910", "12010", "12110", "12310", "12410", "12510":
			*port, _ = strconv.Atoi(base)
		default:
			log.Fatal("invalid multi-lab API port")
		}
	}
	if *port < 1024 || *port > 65512 {
		log.Fatal("invalid base port")
	}
	services := map[int]string{*port: "api"}
	if !*onlyAPI {
		services[*port+2] = "admin"
		services[*port+3] = "transfer"
	}
	var all []*replica
	for base, role := range services {
		all = append(all, start(base, role)...)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		result := map[string]any{"service": "balancer", "mode": "mock", "status": "ok"}
		for _, p := range all {
			result[p.addr] = map[string]any{"ready": p.up.Load(), "calls": p.calls.Load()}
		}
		json.NewEncoder(w).Encode(result)
	})
	server := http.Server{Addr: addr(*port + 5), Handler: mux, ReadHeaderTimeout: 4 * time.Second}
	log.Fatal(server.ListenAndServe())
}
