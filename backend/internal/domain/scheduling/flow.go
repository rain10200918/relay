package scheduling

// A long generation spans many rolling windows. Counting every future poll
// against the current minute causes intake to oscillate even at a sustainable
// cadence. Restore only a bounded share when observed usage is rolling off.
// Everything here is advisory. Only Take and the SQL hard limits grant capacity.
func (o Option) flowTarget(target int, w Window, cheaper bool) int {
	if !o.flowEnabled() || o.Due != 0 || w.CooldownMS > 0 || w.WaitMS > 1000 || w.Remaining <= 6 {
		return target
	}
	// At most 12 jobs per Key at a 12s cadence, 10 near depletion.
	// Only count rolling credit when the oldest probe is about to leave.
	share := max(2, o.Keys)
	if w.RefillMS > 0 && w.RefillMS <= 10000 {
		floor := min(12, 9+w.Remaining/4)
		target = max(target, 2*floor/share)
	}
	// Keep the ordinary 12-slot reference on recovery when the next
	// refill lies in the 10-15s poll band, or when the present balance
	// can fund two full six-poll jobs above the floor. Do not count a late
	// refill as credit. guardedLimit must fund all probes from current
	// balance, and the new request must consume a protected slot.
	if o.Failover && o.ReserveMax > 0 && w.WaitMS == 0 && w.Remaining >= 12 &&
		w.RefillMS > 10000 && (w.RefillMS <= 15000 || w.Remaining >= 18) && o.Active >= 24/share {
		target = max(target, 24/share)
	}
	// A cheaper provider may use one or two extra positions out of a
	// healthy burst. Leave at least one spot at 15 for transfer traffic.
	if cheaper && !o.Failover && w.Remaining >= 16 {
		burst := min(14, 12+w.Remaining/16)
		if w.RefillMS > 0 && w.RefillMS <= 10000 && w.Remaining >= 20 {
			burst = 14
		}
		target = max(target, 2*burst/share)
	}
	return min(o.Limit, target)
}

func (o Option) flowEnabled() bool {
	return o.DeadlineMS > 0 && o.History != nil && o.Keys > 0 && o.ScopeLimit > 0
}

// Wait only for a live, materially cheaper alternative near its soft limit.
// No extra hold, ticket, network request or sleeping under a lock. QueueMS is
// measured from durable creation, so retries and restarts cannot reset it.
func deferPremium(policy string, best Option, pending int64) bool {
	if !best.flowEnabled() || best.Failover || pending <= 0 || best.Cost/2 < pending ||
		best.DeadlineMS < 30000 || best.QueueMS < 0 {
		return false
	}
	switch policy {
	case "cost":
		return best.QueueMS < 10000
	case "balanced":
		return best.QueueMS < 3000
	default:
		return false
	}
}

// Track the two cheapest different providers, not two keys or two tariffs
// of the same provider. The best alternative can then be found in O(1).
type blockedOffers struct {
	first, second string
	low, next     int64
}

func (b *blockedOffers) record(adapter string, cost int64) {
	if cost <= 0 || adapter == "" {
		return
	}
	switch adapter {
	case b.first:
		b.low = min(b.low, cost)
	case b.second:
		b.next = min(b.next, cost)
	default:
		if b.low == 0 {
			b.first, b.low = adapter, cost
			return
		}
		if b.next > 0 && cost >= b.next {
			return
		}
		b.second, b.next = adapter, cost
	}
	if b.next > 0 && b.next < b.low {
		b.first, b.second = b.second, b.first
		b.low, b.next = b.next, b.low
	}
}

func (b blockedOffers) other(adapter string) int64 {
	if adapter == b.first {
		return b.next
	}
	return b.low
}

// A fixed short delay alone does not protect a busy queue: old requests
// immediately backfill every high-priced slot. For large premiums let the
// costly credential fill progressively as a function of durable queue age.
// This is an admission hint only. It never changes price or allows a retry.
func spillLimit(policy string, best Option, floor int64) int {
	if policy != "cost" || !best.flowEnabled() || best.Failover || best.Metrics == nil ||
		floor <= 0 || best.Cost/4 < floor || best.DeadlineMS < 30000 || best.QueueMS < 0 {
		return 0
	}
	target := best.Metrics.Target
	if best.calibrated() {
		if best.urgent() {
			return 0
		}
		if best.QueueMS < 60000 {
			return max(1, target/3)
		}
		return max(1, target*2/3)
	}
	switch {
	case best.QueueMS < 60000:
		return max(1, target/2)
	case best.QueueMS < 120000:
		return max(1, target-target/3)
	case best.QueueMS < 180000:
		return max(1, target-target/6)
	default:
		return 0
	}
}

// A price reference cannot create a permit. Do not allow a short-lived
// compression of the soft ceiling to bypass the ordinary premium limit.
// Under a sustained backlog, missing timestamps or inadequate budget,
// retain the existing escape to a healthy, more expensive site.
func (o Option) transientPressure(w Window) bool {
	if o.Active > 30/max(2, o.Keys) || w.Remaining < 7 || w.WaitMS > 1000 || w.CooldownMS > 0 {
		return false
	}
	return o.Due == 0 || o.FreshDue && o.Due <= min(6, w.Remaining-6)
}
