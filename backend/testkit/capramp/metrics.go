package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type buckets map[int64]int

func (h buckets) percentiles() [3]float64 {
	keys := make([]int64, 0, len(h))
	n := 0
	for k, v := range h {
		keys = append(keys, k)
		n += v
	}
	slices.Sort(keys)
	var p [3]float64
	targets := [3]int{(50*n + 99) / 100, (95*n + 99) / 100, (99*n + 99) / 100}
	seen, i := 0, 0
	for _, k := range keys {
		seen += h[k]
		for i < len(p) && seen >= targets[i] {
			p[i] = float64(k) / 1000
			i++
		}
		if i == len(p) {
			break
		}
	}
	return p
}

type metrics struct {
	Sent                           int            `json:"sent"`
	OK                             int            `json:"ok"`
	WindowOK                       int            `json:"window_ok"`
	Skipped                        map[string]int `json:"skipped"`
	Status                         map[int]int    `json:"status"`
	Errors                         map[string]int `json:"errors"`
	States                         map[string]int `json:"states"`
	Late100ms                      int            `json:"late_100ms"`
	AfterWindow                    int            `json:"post_window_sent"`
	latency, success, lag, planned buckets
	maxLagUS                       int64
}

func newMetrics() *metrics {
	return &metrics{Skipped: map[string]int{}, Status: map[int]int{}, Errors: map[string]int{}, States: map[string]int{}, latency: buckets{}, success: buckets{}, lag: buckets{}, planned: buckets{}}
}
func (m *metrics) report(rate float64, elapsed, window time.Duration) map[string]any {
	all, ok, lag := m.latency.percentiles(), m.success.percentiles(), m.lag.percentiles()
	planned := m.planned.percentiles()
	drops := 0
	for _, n := range m.Skipped {
		drops += n
	}
	return map[string]any{
		"target_qps": rate, "scheduled": m.Sent + drops, "dropped": drops, "skipped": m.Skipped,
		"sent": m.Sent, "ok": m.OK, "window_ok": m.WindowOK, "status": m.Status, "errors": m.Errors, "states": m.States,
		"ok_qps": float64(m.OK) / elapsed.Seconds(), "window_ok_qps": float64(m.WindowOK) / window.Seconds(),
		"p50_ms": all[0], "p95_ms": all[1], "p99_ms": all[2], "ok_p50_ms": ok[0], "ok_p95_ms": ok[1], "ok_p99_ms": ok[2],
		"start_lag_p95_ms": lag[1], "start_lag_p99_ms": lag[2],
		"start_lag_max_ms": float64(m.maxLagUS) / 1000, "late_100ms": m.Late100ms, "post_window_sent": m.AfterWindow,
		"planned_p50_ms": planned[0], "planned_p95_ms": planned[1], "planned_p99_ms": planned[2],
		"error_pct": 100 * float64(m.Sent-m.OK) / math.Max(1, float64(m.Sent)),
	}
}

type recorder struct {
	events, seconds *os.File
	rows            *bufio.Writer
	encoder         *json.Encoder
	stats           map[string]*metrics
	err             error
}

func newRecorder(dir string) (*recorder, error) {
	open := func(name string) (*os.File, error) {
		return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	}
	f, err := open("events.csv")
	if err != nil {
		return nil, err
	}
	g, err := open("timeline.jsonl")
	if err != nil {
		f.Close()
		return nil, err
	}
	r := &recorder{events: f, seconds: g, rows: bufio.NewWriterSize(f, 128<<10), encoder: json.NewEncoder(g),
		stats: map[string]*metrics{"create": newMetrics(), "query": newMetrics(), "cancel": newMetrics()}}
	fmt.Fprintln(r.rows, "op,seq,due_us,start_us,end_us,latency_us,target,tenant,task,code,error,state,model,seconds,wall,fault")
	return r, nil
}
func (r *recorder) close() error {
	return errors.Join(r.err, r.rows.Flush(), r.events.Close(), r.seconds.Close())
}
func (r *recorder) record(v result, window time.Duration) {
	m := r.stats[v.op]
	m.Sent++
	m.Status[v.code]++
	us := (v.end - v.start).Microseconds()
	m.latency[us]++
	// Keep these differences identical to the exported CSV clock values.
	lag := v.start.Microseconds() - v.due.Microseconds()
	m.lag[lag]++
	m.maxLagUS = max(m.maxLagUS, lag)
	m.planned[v.end.Microseconds()-v.due.Microseconds()]++
	if lag > 100_000 {
		m.Late100ms++
	}
	if v.start >= window {
		m.AfterWindow++
	}
	state := ""
	if v.failure == "" {
		m.OK++
		m.success[us]++
		state = v.row.Status
		m.States[state]++
		if v.end <= window {
			m.WindowOK++
		}
	} else {
		m.Errors[v.failure]++
	}
	fmt.Fprintf(r.rows, "%s,%d,%d,%d,%d,%d,%d,%d,%d,%d,%s,%s,%s,%d,%d,%s\n", v.op, v.seq, v.due.Microseconds(), v.start.Microseconds(), v.end.Microseconds(),
		us, v.target, v.owner.Tenant, v.index, v.code, v.failure, state, v.input.Model, v.input.Seconds, v.input.Wall, v.input.Fault)
}
func (r *recorder) skip(j request, why string) {
	r.stats[j.op].Skipped[why]++
	fmt.Fprintf(r.rows, "%s,%d,%d,-1,-1,-1,-1,-1,-1,0,%s,,,0,0,\n", j.op, j.seq, j.due.Microseconds(), why)
}
func (r *recorder) progress(elapsed time.Duration, flight, live, unknown int) {
	if r.err != nil {
		return
	}
	if r.err = r.rows.Flush(); r.err != nil {
		return
	}
	r.err = r.encoder.Encode(map[string]any{"t": elapsed.Seconds(), "http_inflight": flight, "known_active": live, "unresolved": unknown, "cumulative": r.stats})
}
