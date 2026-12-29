package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalEndpointOnly(t *testing.T) {
	for _, addr := range []string{"https://localhost:8888", "http://127.0.0.1:1@example.com", "http://example.org", "http://127.0.0.1:8888/api"} {
		o := options{base: addr, mode: "submit", prefix: "test", n: 1, c: 1, repeat: 1}
		if _, _, err := o.request("key"); err == nil {
			t.Fatalf("unexpected endpoint %s", addr)
		}
	}
}

func TestMockModeRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Header.Get("Authorization") != "" {
			t.Error("sent request before preflight")
		}
		fmt.Fprintln(w, `{"mode":"live","status":"ok"}`)
	}))
	defer srv.Close()
	if _, err := run(options{base: srv.URL, mode: "balance", prefix: "test", n: 1, c: 1, repeat: 1}, "key"); err == nil {
		t.Fatal("non-mock target accepted")
	}
}

func TestLocalScenarios(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, `{"mode":"mock","status":"ok"}`) })
	mux.HandleFunc("POST /v1/videos", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model    string
			Duration int
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != "seedance-2.6" || payload.Duration != 5 || r.Header.Get("Authorization") != "Bearer local" {
			t.Errorf("invalid request %#v: %v", payload, err)
		}
		w.WriteHeader(202)
		fmt.Fprintf(w, `{"id":%q}`, r.Header.Get("Idempotency-Key"))
	})
	mux.HandleFunc("POST /v1/quotes", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprintln(w, `{"error":{"code":"queue_full"}}`)
	})
	mux.HandleFunc("GET /v1/balance", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, `{"available_mu":0}`) })
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, `{}`) })
	mux.HandleFunc("GET /control/overview", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, `{"channel":{"active":2}}`) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	o := options{base: srv.URL, mode: "submit", prefix: "test", n: 67, c: 24, repeat: 4, model: "seedance-2.6", seconds: 5}
	result, err := run(o, "local")
	if err != nil || result["ok"] != 67 || result["unique_ids"] != 17 || result["missing_keys"] != 0 || result["id_conflicts"] != 0 {
		t.Fatalf("unexpected submit %v: %v", result, err)
	}
	o.n, o.c, o.repeat = 3, 2, 1
	for mode, reason := range map[string]string{"quote": "http_429:queue_full", "models": "invalid_response", "balance": "", "overview": ""} {
		o.mode = mode
		r, err := run(o, "local")
		if err != nil {
			t.Fatal(err)
		}
		if reason == "" && r["ok"] != o.n || reason != "" && r["errors"].(map[string]int)[reason] != o.n {
			t.Fatal(r)
		}
	}
}

func TestConflictsAndLatency(t *testing.T) {
	o := options{mode: "submit", c: 4, n: 4, repeat: 2}
	s := []sample{{id: "A", duration: 2 * time.Millisecond}, {id: "A", duration: time.Millisecond}, {id: "B", duration: 4 * time.Millisecond}, {failure: "transport", duration: 3 * time.Millisecond}}
	r := summarize(o, s, 2*time.Second)
	if r["id_conflicts"] != 2 || r["ok"] != 3 || r["unique_ids"] != 2 || r["p50_ms"] != 2.0 || r["p99_ms"] != 4.0 || r["rps"] != 2.0 || r["ok_rps"] != 1.5 {
		t.Fatal(r)
	}
}
