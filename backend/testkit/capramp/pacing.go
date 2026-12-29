package main

import (
	"math"
	"time"
)

// Keep the offered clock and the actual release clock independent. A delayed
// offer does not shift a later due time, change its sequence, or add offers.
func (l lane) planned(window time.Duration) int {
	if l.rate == 0 {
		return 0
	}
	l.n = int(math.Ceil(float64(window) * l.rate / 1e9))
	if l.cap > 0 {
		l.n = min(l.n, l.cap)
	}
	// Use the same boundary as next even at fractional-rate rounding edges.
	for l.next(window) < window {
		l.n++
	}
	for l.n > 0 {
		l.n--
		if l.next(window) < window {
			return l.n + 1
		}
	}
	return 0
}

// Pacing applies only to unsent offers, never to HTTP retries. Advance the
// release clock from the worker's actual start, so an arbitrarily long pause
// cannot accumulate arbitrary burst credit. High-rate lanes allow at most
// one millisecond of timer coalescing; ordinary video lanes allow none.
type pacer struct {
	interval, slack, next time.Duration
}

func newPacer(rate float64, window time.Duration) pacer {
	if rate == 0 {
		return pacer{}
	}
	p := pacer{interval: time.Duration(math.Ceil(min(float64(window), 8e8/rate)))}
	if rate >= 500 {
		p.slack = time.Millisecond
	}
	return p
}

// Allow up to burst overdue client GETs together. The virtual clock advances
// one full interval for each release, even if several starts coincide. The
// bucket replaces (never adds to) the high-rate timer coalescing allowance.
func lanePacer(l lane, window time.Duration, burst int) pacer {
	p := newPacer(l.rate, window)
	if l.op == "query" && burst > 1 {
		p.slack = time.Duration(burst-1) * p.interval
	}
	return p
}

func (p *pacer) release(start time.Duration) {
	p.next = max(p.next, start) + p.interval
}

type offer struct {
	lane    int
	at, due time.Duration
	blocked string
}

// At most one implicit head per lane. A query with no ID can wait for a
// create, and a blocked creation can wait while queries release capacity.
func nextOffer(lanes []lane, gates []pacer, blocked [3]string, window, maxLag time.Duration) offer {
	first := offer{lane: -1, at: window}
	for i := range lanes {
		due := lanes[i].next(window)
		if due == window {
			continue
		}
		at := due
		reason := blocked[i]
		if maxLag > 0 {
			ready := gates[i].next - gates[i].slack
			deadline := due + maxLag
			switch {
			case reason != "":
				at = deadline
			case ready >= deadline:
				at, reason = deadline, "scheduler_late"
			default:
				at = max(due, ready)
			}
		}
		if first.lane < 0 || at < first.at || at == first.at && due < first.due {
			first = offer{lane: i, at: at, due: due, blocked: reason}
		}
	}
	return first
}

func (f offer) skip(now, window, maxLag time.Duration) string {
	if maxLag == 0 && (now >= window || now-f.due > 100*time.Millisecond) {
		return "scheduler_late"
	}
	if f.blocked != "" {
		return f.blocked
	}
	if maxLag > 0 && now >= f.due+maxLag {
		return "scheduler_late"
	}
	return ""
}
