package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"relay/internal/domain/scheduling"
	"relay/testkit/fleetreplay/internal/serial"
)

// Reuse the exact workload from the serial release for diagnosing id 669.
// For paired evaluation the shocks use absolute event time, not submission
// order. Delays and the generation failure flag are fixed before routing.
type interruption struct {
	Site  int    `json:"site"`
	Begin int    `json:"start_ms"`
	End   int    `json:"end_ms"`
	Kind  string `json:"kind"`
}

func calendar(until int) []interruption {
	var events []interruption
	for start := 0; start < until; start += 420 * second {
		for s := range 2 {
			begin := start + (60+s*180)*second
			events = append(events, interruption{s, begin, begin + 40*second, "reject"})
			begin += 100 * second
			events = append(events, interruption{s, begin, begin + 15*second, "429"})
		}
	}
	return events
}

type experiment struct {
	frozen, current bool
	events          []interruption
}

func (f *fleet) outage(s int, kind string) int {
	for _, e := range f.events {
		if e.Begin > f.now {
			break
		}
		if e.Site == s && e.End > f.now && e.Kind == kind {
			return e.End - f.now
		}
	}
	return 0
}

// Only include terminal upstream generation events, excluding refusals
// and the customer's queue. This mirrors the dispatch-side 24h sample.
type observed struct {
	finishedMS, elapsedS int
}

type reliability struct {
	terminal []observed
	forecast scheduling.Forecast
}

func (r *reliability) observe(now, sent int, failed bool) {
	event := observed{finishedMS: now}
	if !failed {
		event.elapsedS = (now - sent + second - 1) / second
	}
	r.terminal = append(r.terminal, event)
	r.update(now)
}

func (r *reliability) update(now int) {
	for len(r.terminal) > 128 || len(r.terminal) > 0 && r.terminal[0].finishedMS < now-24*60*minute {
		r.terminal = r.terminal[1:]
	}
	// Dispatch quantiles sample successes among 128 terminal attempts.
	// Normal polling separately uses the last 128 successes.
	h := history{}
	for _, obs := range r.terminal {
		if obs.elapsedS > 0 {
			h.times = append(h.times, obs.finishedMS)
			h.seconds = append(h.seconds, obs.elapsedS)
		}
	}
	h.update(now)
	r.forecast = h.forecast
}

func (r *reliability) view(now int) (scheduling.Forecast, int) {
	if len(r.terminal) > 0 && r.terminal[0].finishedMS < now-24*60*minute {
		r.update(now)
	}
	return r.forecast, 100 * (r.forecast.Samples + 9) / (len(r.terminal) + 10)
}

func (f *fleet) reference(opts []scheduling.Option, windows map[scheduling.Source]scheduling.Window) (string, string) {
	frozen := make([]serial.Option, 0, len(opts))
	ws := make(map[serial.Source]serial.Window, len(windows))
	for src, w := range windows {
		ws[serial.Source(src)] = serial.Window(w)
	}
	for _, o := range opts {
		h := serial.Forecast(*o.History)
		frozen = append(frozen, serial.Option{
			Candidate: serial.Candidate{Site: o.Site, Model: o.Model, Cost: o.Cost},
			Adapter:   o.Adapter, QueueMS: o.QueueMS, DeadlineMS: o.DeadlineMS, ScopeActive: o.ScopeActive, ScopeLimit: o.ScopeLimit, ReserveMax: o.ReserveMax, Failover: o.Failover, SaleMU: o.SaleMU,
			Scope: o.Scope, Credential: o.Credential, Alias: o.Alias, Version: o.Version, Keys: o.Keys, Due: o.Due, History: &h, Active: o.Active, Limit: o.Limit, ServiceMS: o.ServiceMS, SuccessPct: 100,
		})
	}
	ranked := serial.Rank(f.policy, frozen, ws)
	if len(ranked) == 0 {
		return "", ""
	}
	w := ranked[0]
	must(w.Active < w.Metrics.Target, "frozen capacity")
	return w.Alias, w.Model
}

type record struct {
	ID       int    `json:"i"`
	Key      int    `json:"key"`
	Count    int    `json:"attempts"`
	Accepted bool   `json:"accepted"`
	Success  bool   `json:"success"`
	Wait     int    `json:"wait_ms"`
	Delivery int    `json:"delivery_ms"`
	Switch   int    `json:"switch_ms"`
	Contract string `json:"contract"`
	Paid     int64  `json:"purchase_mu"`
}

func (f *fleet) logRow(j *entry) {
	r := record{ID: j.Index, Key: j.key, Count: j.attempts, Accepted: j.accepted, Success: j.success, Delivery: f.now - j.CreatedMS, Contract: j.contract.code}
	if j.accepted {
		r.Wait = j.sent - j.CreatedMS
	}
	if j.attempts == 2 {
		r.Switch = j.sent - j.rejectedAt
	}
	if j.success {
		r.Paid = invoice(j.contract.code, j.Duration)
	}
	f.stats.Records = append(f.stats.Records, r)
}
func trial(seed uint64, count int, clock bool) round {
	in := workload(seed, count)
	r := round{Seed: seed, Orders: count, InjectionSeconds: in[len(in)-1].CreatedMS / second}
	if clock {
		r.Faults = calendar(in[len(in)-1].CreatedMS + queueDeadline + 60*minute)
		for i := range in {
			in[i].Refuse = [2]bool{}
			in[i].Limited = false
		}
	}
	r.Input = in
	data, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	r.InputDigest = fmt.Sprintf("%x", sha256.Sum256(data))
	for _, policy := range []string{"cost", "speed", "balanced"} {
		a := execute(in, policy, false, experiment{frozen: true, events: r.Faults})
		b := execute(in, policy, false, experiment{current: true, events: r.Faults})
		r.Strategies = append(r.Strategies, paired(policy, a, b))
	}
	return r
}

// Like attempts_recent_rejections, the last 32 first-attempt refusals per
// model are visible even after a retry consumes the corresponding ticket.
// Only those still queued can claim extra room at the backup station.
func (f *fleet) rejectionWindow(model int) (recent, pending [2]int) {
	for _, j := range f.refusals[model] {
		if f.now-j.rejectedAt >= 30*second {
			continue
		}
		recent[j.originalSite]++
		if j.attempts == 1 && !j.terminal && !j.accepted {
			pending[j.originalSite]++
		}
	}
	return recent, pending
}
