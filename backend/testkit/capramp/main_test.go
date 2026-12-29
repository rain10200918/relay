package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConstrainedDriver(t *testing.T) {
	o := options{ports: "12620,12630", model: models[0], faults: "off", duration: time.Second, timeout: time.Second, workers: 5, queryBurst: 1, lab: "file", out: "folder", prefix: "safe", create: .2}
	endpoints, err := o.validate()
	if err != nil || len(endpoints) != 2 || endpoints[1] != "http://127.0.0.1:12630" {
		t.Fatal(err, endpoints)
	}
	for _, burst := range []int{0, 3, 5} {
		bad := o
		bad.queryBurst = burst
		if _, err := bad.validate(); err == nil {
			t.Fatalf("accepted invalid strict burst %d", burst)
		}
		bad.maxLag = time.Second
		if _, err := bad.validate(); (err == nil) != (burst == 3) {
			t.Fatalf("bounded burst %d: %v", burst, err)
		}
	}
	for _, p := range []string{"", "80", "12610,", "127.0.0.1", "9000/admin", "5555@other", "65536", "+8192"} {
		o.ports = p
		if _, err = o.validate(); err == nil {
			t.Fatal("unsafe target", p)
		}
	}
}
func TestOfferedSchedule(t *testing.T) {
	for _, tc := range []struct {
		q      float64
		n, cap int
		want   time.Duration
	}{
		{.2, 0, 0, 0}, {.2, 1, 0, 5 * time.Second}, {500, 50, 0, 100 * time.Millisecond}, {3000, 3, 0, time.Millisecond},
		{100, 50, 50, 10 * time.Second}, {1e-200, 1, 0, 10 * time.Second}, {0, 0, 0, 10 * time.Second},
	} {
		l := lane{"create", tc.q, tc.n, tc.cap}
		if got := l.next(10 * time.Second); got != tc.want {
			t.Fatalf("%+v got %v", tc, got)
		}
	}
}
func TestOrderFixtureAndSkew(t *testing.T) {
	o := options{tenants: 101, heavy: 60, wall: -1, seed: 72, model: "mixed", faults: "mixed"}
	count := make([]int, o.tenants)
	for i := range 1000 {
		count[o.tenant(i)]++
		f := o.fixture(i)
		if f != o.fixture(i) || f.Wall < 30 || f.Wall > 600 || !json.Valid(f.body()) {
			t.Fatal(i, f)
		}
	}
	for i, n := range count {
		if i == 0 && n != 600 || i > 0 && n != 4 {
			t.Fatalf("tenant %d got %d", i, n)
		}
	}
	o.heavy = 0
	for i := range 202 {
		if o.tenant(i) != i%101 {
			t.Fatal(i)
		}
	}
}

type mockRoundTrip func(*http.Request) (*http.Response, error)

func (m mockRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

const uid = "11111111-2222-4333-8444-555555555555"

func TestPreflightAndNoReplay(t *testing.T) {
	o := options{workers: 1, timeout: time.Second}
	a := makeClient(o, []string{"http://127.0.0.1:12610"}, []tenant{{Name: "t", Key: "testkey"}})
	if a.http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("unsafe proxy")
	}
	calls := 0
	a.http.Transport = mockRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Path {
		case "/healthz":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("secret in preflight")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"ok","service":"api","mode":"live"}`))}, nil
		case "/v1/videos":
			if r.GetBody != nil || r.Header.Get("Idempotency-Key") != "one" {
				t.Fatal("replayable create")
			}
			return nil, errors.New("dropped")
		case "/v1/tasks/" + uid:
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"service_unavailable","message":"discard me"}}`))}, nil
		default:
			t.Fatal(r.URL.Path)
		}
		return nil, nil
	})
	if a.preflight(t.Context()) == nil {
		t.Fatal("live mode accepted")
	}
	r := a.call(t.Context(), request{op: "create", owner: task{Idem: "one"}}, time.Now())
	if r.failure != "transport" || calls != 2 {
		t.Fatal(r.failure, calls)
	}
	r = a.call(t.Context(), request{op: "query", owner: task{ID: uid}}, time.Now())
	if r.failure != "service_unavailable" || r.code != 503 || calls != 3 {
		t.Fatal(r.failure, r.code, calls)
	}
}

func TestCacheAndResults(t *testing.T) {
	dir := t.TempDir()
	tokens := []tenant{{Name: "T1", Key: "must-not-appear"}}
	path := filepath.Join(dir, "cache.json")
	state, err := loadCache(path, tokens)
	if err != nil {
		t.Fatal(err)
	}
	r := result{request: request{op: "create", owner: task{Idem: "order-0"}}, code: 202, start: time.Millisecond, end: 2 * time.Millisecond}
	r.row.ID, r.row.Status = uid, "queued"
	state.finish(&r)
	if state.live != 1 || len(state.Tasks) != 1 {
		t.Fatal("missing accepted order")
	}
	log, err := newRecorder(dir)
	if err != nil {
		t.Fatal(err)
	}
	log.record(r, time.Second)
	r.seq++
	state.finish(&r)
	if r.failure != "duplicate_id" || state.live != 1 || len(state.Unknown) != 1 {
		t.Fatal(r.failure)
	}
	r.end = 5 * time.Millisecond
	log.record(r, time.Second)
	log.skip(request{op: "create"}, "client_busy")
	report := log.stats["create"].report(3, time.Second, time.Second)
	if report["scheduled"] != 3 || report["sent"] != 2 || report["ok"] != 1 || report["p95_ms"] != 4.0 || report["ok_p95_ms"] != 1.0 {
		t.Fatal(report)
	}
	if err := log.close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "events.csv"))
	if err != nil || strings.Contains(string(b), uid) || strings.Contains(string(b), "order-0") {
		t.Fatal("private data exposed")
	}
	if rows, err := csv.NewReader(strings.NewReader(string(b))).ReadAll(); err != nil || len(rows) != 4 || len(rows[0]) != 16 {
		t.Fatal(err)
	}
	if err := writeJSON(path, state); err != nil {
		t.Fatal(err)
	}
	if b, err = os.ReadFile(path); err != nil || strings.Contains(string(b), tokens[0].Key) {
		t.Fatal("invalid cache")
	}
	state, err = loadCache(path, tokens)
	if err != nil || state.live != 1 || len(state.Unknown) != 1 {
		t.Fatal(err)
	}
	r = result{request: request{op: "query", index: 0}}
	r.row.Status = "succeeded"
	state.finish(&r)
	r.row.Status = "queued"
	state.finish(&r)
	if state.live != 0 || state.Tasks[0].Status != "succeeded" {
		t.Fatal("stale read resurrected order")
	}
	r.row.Status = "failed"
	state.finish(&r)
	if r.failure != "conflicting_terminal" {
		t.Fatal(r.failure)
	}
}

func TestSparseFaults(t *testing.T) {
	o := options{faults: "sparse", wall: -1, seed: 311, model: "seedance-2.6"}
	normal := o
	normal.faults = "off"
	total := 0
	for i := 0; i < 422; i++ {
		f := o.fixture(i)
		if f.Wall != normal.fixture(i).Wall {
			t.Fatal("workload changed")
		}
		if f.Fault != "off" {
			total++
		}
		if f.Fault != o.fixture(i+211).Fault {
			t.Fatal("period")
		}
	}
	if total != 10 {
		t.Fatal(total)
	}
}
