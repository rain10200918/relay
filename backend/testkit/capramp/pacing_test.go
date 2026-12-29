package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPlannedOffers(t *testing.T) {
	for _, tc := range []struct {
		rate      float64
		duration  time.Duration
		cap, want int
	}{
		{0, time.Second, 0, 0},
		{0.1, 6 * time.Hour, 0, 2160},
		{3, 840 * time.Second, 0, 2520},
		{25, 840 * time.Second, 0, 21000},
		{3, 840 * time.Second, 1, 1},
		{3000, time.Millisecond, 0, 3},
		{3000, time.Millisecond + 1, 0, 4},
		{1e-200, time.Second, 0, 1},
	} {
		l := lane{op: "create", n: 73, rate: tc.rate, cap: tc.cap}
		if n := l.planned(tc.duration); n != tc.want {
			t.Fatalf("%+v got %d", tc, n)
		}
	}
}

func TestReplayDelayedScheduling(t *testing.T) {
	// Simulate a stalled driver at the original confirm/rate3 timestamps.
	// Advancing the clock here never waits for or issues a real request.
	const window = 840 * time.Second
	start := 720*time.Second + 666666666*time.Nanosecond + 796286*time.Microsecond
	for _, lag := range []time.Duration{0, 2 * time.Second} {
		lanes := []lane{{op: "create", rate: 3, n: 2162}}
		gates := []pacer{newPacer(3, window)}
		now := start
		var last time.Duration
		var skipped, sent, late int
		for {
			f := nextOffer(lanes, gates, [3]string{}, window, lag)
			if f.lane < 0 {
				break
			}
			now = max(now, f.at)
			if reason := f.skip(now, window, lag); reason != "" {
				if reason != "scheduler_late" {
					t.Fatal(reason)
				}
				skipped++
			} else {
				if lag > 0 && (now-f.due >= lag || sent > 0 && now-last < gates[0].interval) {
					t.Fatalf("release outside bound at %s, previous %s, due %s", now, last, f.due)
				}
				if now-f.due > 100*time.Millisecond {
					late++
				}
				sent++
				last = now
				gates[0].release(now)
			}
			lanes[0].n++
		}
		if sent+skipped != 2520-2162 || lag == 0 && skipped != 3 || lag != 0 && (skipped != 0 || late < 3) {
			t.Fatal(lag, sent, skipped, late)
		}
	}
}

func TestQueryBurstAfterStall(t *testing.T) {
	const window = 4 * time.Second
	for _, rate := range []float64{25, 3000} {
		for _, op := range []string{"create", "query", "cancel"} {
			l := lane{op: op, rate: rate}
			legacy := newPacer(rate, window)
			for burst := 1; burst <= 4; burst++ {
				p := lanePacer(l, window, burst)
				if op != "query" || burst == 1 {
					if p != legacy {
						t.Fatal("changed legacy pacing", op, rate, burst)
					}
					continue
				}
				if rate == 25 && p.interval != 32*time.Millisecond {
					t.Fatal("unexpected refill rate")
				}
				for i := 0; i < burst; i++ {
					if p.next-p.slack > time.Second {
						t.Fatal("short bucket", i, burst)
					}
					p.release(time.Second)
				}
				for i := 1; i <= 10; i++ {
					ready := time.Second + time.Duration(i)*p.interval
					if p.next-p.slack != ready {
						t.Fatal("release exceeded bucket or failed to refill", p, ready)
					}
					p.release(ready)
				}
			}
		}
	}
}

func TestPacedLaneExpiryAndIsolation(t *testing.T) {
	const win = time.Second
	const lag = 200 * time.Millisecond
	lanes := []lane{{op: "create", rate: 3}, {op: "query", rate: 25}}
	gates := []pacer{newPacer(3, win), newPacer(25, win)}
	f := nextOffer(lanes, gates, [3]string{"outstanding_limit"}, win, lag)
	if f.lane != 1 || f.at != 0 {
		t.Fatal(f)
	}
	f = nextOffer(lanes, gates, [3]string{"", "no_ids"}, win, lag)
	if f.lane != 0 || f.at != 0 {
		t.Fatal(f)
	}
	f = nextOffer(lanes, gates, [3]string{"client_busy", "client_busy"}, win, lag)
	if f.at != lag || f.skip(f.at, win, lag) != "client_busy" {
		t.Fatal(f)
	}
	// A late first launch cannot authorize an unlimited catch-up burst.
	gates[0].release(time.Second)
	f = nextOffer(lanes[:1], gates[:1], [3]string{}, win, lag)
	if f.at != lag || f.skip(f.at, win, lag) != "scheduler_late" {
		t.Fatal(f)
	}
	if (offer{}).skip(100*time.Millisecond, win, 0) != "" || (offer{}).skip(lag, win, lag) != "scheduler_late" {
		t.Fatal("incorrect deadline inclusivity")
	}
	p := newPacer(3000, win)
	n := 0
	for p.next-p.slack <= time.Second {
		p.release(time.Second)
		n++
	}
	if n != 4 {
		t.Fatal("burst after 1s stall", n)
	}
}

func TestPacedSampleVisibility(t *testing.T) {
	log, err := newRecorder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer log.close()
	for seq, start := range []time.Duration{100 * time.Millisecond, 120 * time.Millisecond} {
		rec := result{request: request{op: "query", seq: seq}, start: start, end: start + time.Millisecond, code: 200}
		rec.row.Status = "queued"
		log.record(rec, 110*time.Millisecond)
	}
	m := log.stats["query"].report(2, time.Second, 110*time.Millisecond)
	if m["late_100ms"] != 1 || m["post_window_sent"] != 1 || m["planned_p99_ms"] != 121.0 || m["start_lag_max_ms"] != 120.0 || m["p99_ms"] != 1.0 || m["window_ok"] != 1 {
		t.Fatal(m)
	}
}

func TestBoundedNoIDWaitAndNoDuplicateHTTP(t *testing.T) {
	// An in-memory transport with one worker forces a query to wait both
	// for an available HTTP slot and the creation of the first ID.
	opts := options{duration: 10 * time.Millisecond, workers: 1, maxLag: 2 * time.Second,
		create: 1, query: 1, prefix: "test", tenants: 1, model: models[0], seconds: 15, faults: "off"}
	a := makeClient(opts, []string{"http://127.0.0.1:12610"}, []tenant{{Name: "test", Key: "fixture"}})
	a.http.Transport = mockRoundTrip(func(req *http.Request) (*http.Response, error) {
		code := 200
		if req.Method == "POST" {
			code = 202
			if req.Header.Get("Idempotency-Key") != "test-0" {
				t.Error("unexpected idempotency key")
			}
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"id":"` + uid + `","status":"queued"}`))}, nil
	})
	for _, interrupted := range []bool{false, true} {
		log, err := newRecorder(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if interrupted {
			cancel()
		}
		s := exercise(ctx, opts, &cache{seen: map[string]bool{}}, a, log)
		cancel()
		if err := log.close(); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"create", "query"} {
			m := s[op].(map[string]any)
			if m["planned"] != 1 || m["dropped"] != 0 || !interrupted && (m["ok"] != 1 || m["missed"] != 0) || interrupted && (m["missed"] != 1 || m["unprocessed"] != 1) {
				t.Fatal(op, m)
			}
		}
	}
}
