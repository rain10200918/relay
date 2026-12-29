package main

import (
	"relay/internal/domain/scheduling"
	"slices"
)

type limiter struct {
	times []int
	peak  int
}

func (l *limiter) add(now, ceiling int) {
	l.times = append(l.times, now)
	l.peak = max(l.peak, len(l.times))
	must(l.peak <= ceiling, "poll ceiling exceeded")
}

func (l *limiter) remaining(now, span, ceiling int) (credit, refill int) {
	for len(l.times) > 0 && l.times[0] <= now-span {
		l.times = l.times[1:]
	}
	if len(l.times) > 0 {
		refill = l.times[0] + span - now
	}
	return ceiling - len(l.times), refill
}

type quota struct {
	account        [2]limiter
	minute, second [3]limiter
	blockedUntil   [2]int
}

var sources = [3]scheduling.Source{
	{Scope: "STC-01", Credential: "K-01"},
	{Scope: "STC-01", Credential: "K-01-02"},
	{Scope: "POK-02", Credential: "K-02"},
}

func site(key int) int { return key / 2 }

func (q *quota) view(now, key int) scheduling.Window {
	s := site(key)
	m, refill := q.minute[key].remaining(now, minute, 60)
	a, am := q.account[s].remaining(now, minute, 120)
	n, ns := q.second[key].remaining(now, second, 10)
	cool := max(0, q.blockedUntil[s]-now)
	wait := cool
	if m == 0 {
		wait = max(wait, refill)
	}
	if a == 0 {
		wait = max(wait, am)
	}
	if n == 0 {
		wait = max(wait, ns)
	}
	return scheduling.Window{Remaining: min(a, m), CooldownMS: int64(cool), WaitMS: int64(wait), RefillMS: int64(refill)}
}

// All windows must allow the poll together. Denials consume nothing.
func (q *quota) take(now int, j *entry) int {
	w := q.view(now, j.key)
	wait := int(w.WaitMS)
	if j.polls > 0 {
		wait = max(wait, j.lastPoll+5*second-now)
	}
	if wait > 0 {
		return wait
	}
	s := site(j.key)
	must(now >= q.blockedUntil[s], "Retry-After bypass")
	q.account[s].add(now, 120)
	q.minute[j.key].add(now, 60)
	q.second[j.key].add(now, 10)
	j.lastPoll = now
	j.polls++
	return 0
}

// Same observed-success history as poll_forecast: no failed samples, hidden
// simulator completion times or cross-station information.
type history struct {
	times, seconds []int
	forecast       scheduling.Forecast
}

func (h *history) observe(now, sent int) {
	h.times = append(h.times, now)
	h.seconds = append(h.seconds, (now-sent+second-1)/second)
	h.update(now)
}

func (h *history) view(now int) scheduling.Forecast {
	if len(h.times) > 0 && h.times[0] < now-24*60*minute {
		h.update(now)
	}
	return h.forecast
}

func (h *history) update(now int) {
	for len(h.times) > 128 || (len(h.times) > 0 && h.times[0] < now-24*60*minute) {
		h.times, h.seconds = h.times[1:], h.seconds[1:]
	}
	f := scheduling.Forecast{Samples: len(h.times)}
	if f.Samples > 0 {
		d := slices.Clone(h.seconds)
		slices.Sort(d)
		f.P50 = int64(d[(50*len(d)-1)/100])
		f.P90 = int64(d[(90*len(d)-1)/100])
		f.P95 = int64(d[(95*len(d)-1)/100])
	}
	h.forecast = f
}
