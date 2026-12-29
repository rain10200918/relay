package main

import (
	"context"
	"strconv"
	"time"
)

type lane struct {
	op     string
	rate   float64
	n, cap int
}

func (l *lane) next(window time.Duration) time.Duration {
	if l.rate == 0 || (l.cap > 0 && l.n >= l.cap) {
		return window
	}
	due := float64(l.n) * 1e9 / l.rate
	if due >= float64(window) {
		return window
	}
	return time.Duration(due)
}

func (c *cache) finish(r *result) {
	if r.op == "create" {
		if r.failure == "" && c.seen[r.row.ID] {
			r.failure = "duplicate_id"
		}
		if r.failure != "" {
			if r.code < 400 || r.code >= 500 || r.code == 408 {
				c.Unknown = append(c.Unknown, r.owner.Idem)
			}
			return
		}
		r.index = len(c.Tasks)
		r.owner.ID, r.owner.Status = r.row.ID, r.row.Status
		c.seen[r.row.ID] = true
		c.Tasks = append(c.Tasks, r.owner)
		if !terminal(r.owner.Status) {
			c.live++
		}
	} else if r.failure == "" {
		t := &c.Tasks[r.index]
		if terminal(t.Status) {
			if terminal(r.row.Status) && t.Status != r.row.Status {
				r.failure = "conflicting_terminal"
			}
			return // Late reads cannot resurrect a terminal order.
		}
		t.Status = r.row.Status
		if terminal(t.Status) {
			c.live--
		}
	}
}

func exercise(ctx context.Context, o options, c *cache, a *api, log *recorder) map[string]any {
	lanes := []lane{{"create", o.create, 0, o.orders}, {"query", o.query, 0, 0}, {"cancel", o.cancel, 0, len(c.Tasks)}}
	var cancelIDs []int
	if o.cancel > 0 {
		for j, t := range c.Tasks {
			if !terminal(t.Status) {
				cancelIDs = append(cancelIDs, j)
			}
		}
		lanes[2].cap = len(cancelIDs)
		if len(cancelIDs) == 0 {
			lanes[2].rate = 0
		}
	}
	calls := make(chan request, o.workers)
	done := make(chan result, o.workers)
	started := make(chan time.Duration, 1)
	var gates [3]pacer
	for i, l := range lanes {
		gates[i] = lanePacer(l, o.duration, o.queryBurst)
	}
	ready := make(chan struct{})
	var begin time.Time
	for range o.workers {
		go func() {
			<-ready
			for j := range calls {
				if o.maxLag == 0 {
					done <- a.call(ctx, j, begin)
					continue
				}
				// There is exactly one unacknowledged launch at a time. A
				// descheduled worker must not start a stale request either.
				at := time.Since(begin)
				started <- at
				if at < j.due+o.maxLag {
					done <- a.callAt(ctx, j, begin, at)
				}
			}
		}()
	}
	sent, pending, active, peak, pendingPeak := 0, 0, 0, 0, 0
	knownAtStart := len(c.Tasks)
	high := c.live + len(c.Unknown)
	cursor := 0
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	lastTick := time.Duration(0)
	finish := func(r result) {
		active--
		if r.op == "create" {
			pending--
		}
		c.finish(&r)
		log.record(r, o.duration)
	}
	begin = time.Now()
	close(ready)
running:
	for ctx.Err() == nil {
		if o.maxLag > 0 {
			// One ready result is enough to free a slot. Under load, draining
			// every response first would starve the offered clock.
			select {
			case r := <-done:
				finish(r)
			default:
			}
		}
		now := time.Since(begin)
		if now-lastTick >= time.Second {
			log.progress(now, active, c.live, len(c.Unknown))
			lastTick = now.Truncate(time.Second)
			now = time.Since(begin)
		}
		var blocked [3]string
		if active >= o.workers {
			blocked = [3]string{"client_busy", "client_busy", "client_busy"}
		} else {
			if o.limit > 0 && c.live+pending+len(c.Unknown) >= o.limit {
				blocked[0] = "outstanding_limit"
			}
			if len(c.Tasks) == 0 {
				blocked[1] = "no_ids"
			}
		}
		f := nextOffer(lanes, gates[:], blocked, o.duration, o.maxLag)
		if now >= o.duration && f.lane < 0 {
			break
		}
		if now < f.at {
			timer.Reset(min(f.at-now, lastTick+time.Second-now))
			select {
			case r := <-done:
				finish(r)
			case <-ctx.Done():
				break running
			case <-timer.C:
			}
			continue
		}
		// Process ready responses before testing capacity to avoid false drops.
		if o.maxLag == 0 {
			select {
			case r := <-done:
				finish(r)
				continue
			default:
			}
		}
		todo := &lanes[f.lane]
		j := request{op: todo.op, seq: todo.n, due: f.due, target: sent % len(a.targets), index: -1}
		todo.n++
		if reason := f.skip(now, o.duration, o.maxLag); reason != "" {
			log.skip(j, reason)
			continue
		}
		switch j.op {
		case "create":
			j.owner = task{Tenant: o.tenant(j.seq), Idem: o.prefix + "-" + strconv.Itoa(j.seq)}
			j.input = o.fixture(j.seq)
		case "query":
			j.index = cursor % len(c.Tasks)
			if o.active && c.live > 0 {
				for terminal(c.Tasks[j.index].Status) {
					j.index = (j.index + 1) % len(c.Tasks)
				}
			}
			j.owner = c.Tasks[j.index]
		case "cancel":
			j.index = cancelIDs[j.seq]
			j.owner = c.Tasks[j.index]
		}
		calls <- j
		if o.maxLag > 0 {
			at := <-started
			if at >= j.due+o.maxLag {
				log.skip(j, "scheduler_late")
				continue
			}
			gates[f.lane].release(at)
		}
		if j.op == "create" {
			pending++
			high = max(high, c.live+pending+len(c.Unknown))
			pendingPeak = max(pendingPeak, pending)
		} else if j.op == "query" {
			cursor = j.index + 1
		}
		sent++
		active++
		peak = max(peak, active)
	}
	close(calls)
	for active > 0 {
		finish(<-done)
	}
	elapsed := time.Since(begin)
	log.progress(elapsed, 0, c.live, len(c.Unknown))
	summary := map[string]any{
		"start": begin.UTC().Format(time.RFC3339Nano), "duration_s": o.duration.Seconds(), "elapsed_s": elapsed.Seconds(),
		"workers": o.workers, "timeout_s": o.timeout.Seconds(), "max_creates": o.orders, "tenants": o.tenants, "heavy_pct": o.heavy, "order_limit": o.limit, "seed": o.seed, "prefix": o.prefix, "api_count": len(a.targets),
		"model": o.model, "seconds": o.seconds, "wall": o.wall, "faults": o.faults, "active_only_preferred": o.active,
		"known_before": knownAtStart, "known": len(c.Tasks), "unresolved": len(c.Unknown), "active": c.live,
		"peak_http": peak, "peak_creates": pendingPeak, "peak_outstanding_bound": high, "interrupted": ctx.Err() != nil,
		"timing_version": 2, "max_lag_us": o.maxLag.Microseconds(), "duration_ns": o.duration.Nanoseconds(), "cancel_cap": len(cancelIDs),
		"query_burst": max(1, o.queryBurst),
	}
	summary["pacing"] = "strict"
	if o.maxLag > 0 {
		summary["pacing"] = "bounded"
	}
	for _, l := range lanes {
		report := log.stats[l.op].report(l.rate, elapsed, o.duration)
		planned := l.planned(o.duration)
		report["planned"] = planned
		report["unprocessed"] = planned - l.n
		report["missed"] = planned - log.stats[l.op].Sent
		summary[l.op] = report
	}
	return summary
}
