package main

import (
	"slices"

	"relay/internal/domain/scheduling"
)

// Integer-second timestamps, open left edge, as in db/poll_budget.lua.
// A blocked attempt does not take a permit. A provider error does.
type window struct {
	stamps []int
	peak   int
}

func (w *window) expire(now, width int) {
	for len(w.stamps) > 0 && w.stamps[0] <= now-width {
		w.stamps = w.stamps[1:]
	}
}

func (w *window) next(now, width int) int {
	if len(w.stamps) == 0 {
		return 0
	}
	return w.stamps[0] + width - now
}

func (w *window) add(now, limit int) {
	w.stamps = append(w.stamps, now)
	must(len(w.stamps) <= limit, "poll budget exceeded")
	w.peak = max(w.peak, len(w.stamps))
}

type budget struct {
	account        window
	minute, second [2]window
	cooldown       int
}

func (b *budget) snapshot(now, key int) scheduling.Window {
	b.account.expire(now, 60)
	m, s := &b.minute[key], &b.second[key]
	m.expire(now, 60)
	s.expire(now, 1)
	wait := max(0, b.cooldown-now)
	if len(b.account.stamps) >= 120 {
		wait = max(wait, b.account.next(now, 60))
	}
	if len(m.stamps) >= 60 {
		wait = max(wait, m.next(now, 60))
	}
	if len(s.stamps) >= 10 {
		wait = max(wait, s.next(now, 1))
	}
	return scheduling.Window{Remaining: min(120-len(b.account.stamps), 60-len(m.stamps)), WaitMS: int64(wait) * 1000, RefillMS: int64(m.next(now, 60)) * 1000}
}

func (b *budget) take(now, key int, j *job) bool {
	if b.snapshot(now, key).WaitMS > 0 || (j.polls > 0 && now-j.last < 5) {
		return false
	}
	b.account.add(now, 120)
	b.minute[key].add(now, 60)
	b.second[key].add(now, 10)
	j.last = now
	j.polls++
	return true
}

type observation struct{ at, seconds int }
type history struct {
	recent []observation
	f      scheduling.Forecast
}

// Only successful, observed receipts enter the history. The hidden generation
// time is unavailable here. Match percentile_disc and the 128-row/24h horizon.
func (h *history) get(now int) scheduling.Forecast {
	if len(h.recent) > 0 && h.recent[0].at < now-86400 {
		h.update(now)
	}
	return h.f
}
func (h *history) add(now, elapsed int) {
	h.recent = append(h.recent, observation{now, elapsed})
	h.update(now)
}
func (h *history) update(now int) {
	for len(h.recent) > 128 || (len(h.recent) > 0 && h.recent[0].at < now-86400) {
		h.recent = h.recent[1:]
	}
	h.f = scheduling.Forecast{Samples: len(h.recent)}
	if len(h.recent) == 0 {
		return
	}
	var values [128]int
	for i, o := range h.recent {
		values[i] = o.seconds
	}
	a := values[:len(h.recent)]
	slices.Sort(a)
	h.f.P50 = int64(quantile(a, 50))
	h.f.P90 = int64(quantile(a, 90))
	h.f.P95 = int64(quantile(a, 95))
}

func quantile(sorted []int, p int) int {
	return sorted[(p*len(sorted)-1)/100]
}
