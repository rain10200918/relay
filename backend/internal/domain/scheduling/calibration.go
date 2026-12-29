package scheduling

// A snapshot never grants a poll. Redis Take still checks the account,
// key, per-second and same-request windows immediately before each GET.
func (f Forecast) NextWithPressure(elapsed int64, activeKey, activeAccount int) int64 {
	delay := f.Next(elapsed)
	// Above 11 active requests a 10-12 s interval can consume the
	// entire next minute. Four probes/job/minute leave headroom for
	// recovery. This also dephases long tasks from the P90 burst.
	if activeKey >= 12 || activeAccount >= 24 {
		return 15
	}
	if activeKey >= 10 || activeAccount >= 20 {
		return max(delay, 13)
	}
	return delay
}

func (o Option) calibrated() bool { return o.flowEnabled() && o.DeliveryMS > 0 }

// Reserve poll capacity by limiting the number of ordinary generators
// that can create future poll work. Never withhold an already-due probe.
// Rate is in probes per minute. The longest normal gap is 15s. Divide
// 120/min across the account and also respect the key's 60/min limit.
func (o Option) pollPlan(normal int, w Window) (int, int) {
	if !o.calibrated() || o.ReserveMax <= 0 {
		return normal, 0
	}
	share := max(2, o.Keys)
	budget := 120 / share
	_, probes := o.History.workloadBounded()
	// One backup order normally needs 3-4 probes in its first minute.
	// Increase the buffer as the rolling balance drops. Preserve an
	// additional position for a second recovery if history is long.
	reserved := min(4, probes)
	if probes >= 9 {
		reserved += 2
	}
	if w.Remaining < 16 {
		reserved += 2
	}
	if w.Remaining < 8 || o.Due > 0 {
		reserved += 2
	}
	reserved = min(reserved, 4*o.ReserveMax, budget/3)
	capacity := max(1, (budget-reserved)/4)
	if o.Failover {
		// The projected reserve belongs to confirmed retries. Restore
		// the dispatch reference when the minute is nearly spent. At
		// most one next probe is credited and only if it precedes every
		// normal first poll. Never borrow under backlog or cooldown.
		if o.Due == 0 && w.WaitMS == 0 && w.Remaining > 0 && w.RefillMS > 0 && w.RefillMS <= 10000 && w.CooldownMS == 0 {
			normal = max(normal, min(o.Limit, capacity))
		}
		return normal, reserved
	}
	// A short period of pressure should close ordinary slots first.
	return min(normal, capacity), reserved
}

// Empty or sparse histories use the same prior as Inflight.
func (f Forecast) workloadBounded() (int, int) {
	f, _ = f.normalized()
	service, n := f.workload()
	return int(service), int(n)
}

// Shrink small samples toward the prior to avoid promoting an unobserved
// route over a warm one after a single unusually fast or slow result.
func (f Forecast) tailMS() int64 {
	if f.Samples < 1 || f.P50 < 1 || f.P50 > f.P90 || f.P90 > f.P95 || f.P95 > 86400 {
		return 180000
	}
	confidence := int64(min(f.Samples, 20))
	return (confidence*f.P95 + (20-confidence)*180) * 50
}

// Rank delivery by tail time as well as measured service and contention.
// A failing account is less attractive even if its successes are quick.
func (o Option) tailETA(eta int64) int64 {
	success := int64(max(50, min(100, o.SuccessPct)))
	return (eta + 2*o.History.tailMS()) * 100 / (3 * success)
}

func (o Option) pressure() int64 {
	m := o.Metrics
	key := int64(m.Active) * 10000 / int64(max(1, m.Target))
	account := int64(m.ScopeActive) * 10000 / int64(max(1, m.ScopeLimit))
	headroom := int64(10000 - min(60, m.Remaining)*10000/60)
	return (max(key, account) + headroom) / 2
}

func (o Option) balancedScore(minETA int64) int64 {
	m := o.Metrics
	spend := min(int64(10000), relative(o.Cost, max(1, o.SaleMU)))
	latency := relative(m.ETA-minETA, max(1, m.ETA))
	fail := int64(100-min(100, max(0, m.SuccessPct))) * 100
	return (4*spend + 3*latency + 2*fail + o.pressure()) / 10
}

// Do not price-hold a late request, or an order whose forecast leaves
// no transfer buffer. Attempt the lowest tail ETA if all routes are late.
func (o Option) urgent() bool {
	return o.calibrated() && (o.QueueMS >= 120000 || o.DeadlineMS < 30000 || o.DeliveryMS <= o.Metrics.ETA+15000)
}

func (o Option) clearance() bool {
	return !o.calibrated() || o.DeliveryMS >= o.Metrics.ETA+15000
}

// Only ordinary requests younger than one minute can yield.
// A "site" is a channel, never a model, API key, tariff or adapter family.
// Keep up to two positions on the last alternative for the pending tickets.
// This veto cannot authorize an alternate retry or touch an accepted job.
func avoidRefusalBurst(available []Option, waiting int) []Option {
	var alternative string
	several := false
	for _, o := range available {
		if o.RecentRejects < 2 {
			if alternative != "" && alternative != o.Site {
				several = true
				break
			}
			alternative = o.Site
		}
	}
	out := available[:0]
	for _, o := range available {
		if o.calibrated() && o.ReserveMax > 0 && !o.Failover && o.QueueMS < 60000 && !o.urgent() &&
			(o.RecentRejects >= 2 || !several && o.Metrics.Target-o.Active <= min(2, o.ReserveMax, waiting)) {
			continue
		}
		out = append(out, o)
	}
	return out
}
