package scheduling

// Inflight estimates the total in-flight ceiling for a credential. Dispatch
// checks active < target. Shrinking this target never cancels accepted work or
// grants a poll permit. Only the atomic Redis Take can authorize a poll.
func Inflight(maximum, active, due, keys int, model Forecast, w Window) (target int, etaMS int64) {
	if maximum <= 0 || keys <= 0 {
		return 0, 0
	}
	active = max(0, active)
	due = min(active, max(0, due))
	f, _ := model.normalized()
	// Tail observations affect capacity without letting P95 alone dictate it.
	// Use the account's 120/min divided among enabled keys, capped at 60/min.
	// Budget the entire job, not just three probes on a 600s generation.
	// 13s models normal 10-15s probes. The cold-start horizon admits a
	// bounded burst; actual window pressure and overdue checks taper it.
	// A 45s minimum horizon also accommodates a burst of short tasks.
	k := int64(max(2, keys))
	service, probes := f.workload()
	base := min(int64(maximum), 1+(2*max(45, service)-1)/(probes*k))

	// Start tapering below half a minute's fair share. Keep at most 12s of
	// future work (four tasks on one key) if the window is empty, or just
	// one probe if Redis won't reopen before the first scheduled check.
	buffer := min(base, 1+7/k)
	if w.WaitMS > model.Next(0)*1000 {
		buffer = 1
	}
	credit := min(60, k*int64(max(0, w.Remaining)))
	if w.WaitMS > 1000 { // longer than a per-second burst, e.g. account cooldown
		credit = 0
	}
	ceiling := buffer + ((base-buffer)*credit+59)/60
	target = max(1, int(ceiling)-due)

	// Estimate result time with up to half a service period of contention.
	// Each overdue check needs one fair-share permit every 500*k ms.
	wait := w.WaitMS
	if wait == 0 && due >= w.Remaining {
		wait = w.RefillMS
	}
	busy, slots := int64(min(active, target)), int64(target)
	// Keep conservative cold-start capacity, but let a handful of real
	// completions inform ranking. Blend in at most four samples with a
	// single cold prior. Do not change the polling interval.
	if model.Samples > 0 && model.Samples < 20 && model.P50 > 0 && model.P90 >= model.P50 && model.P95 >= model.P90 && model.P95 <= 86400 {
		measured := (6*model.P50 + 3*model.P90 + model.P95 + 9) / 10
		n := int64(min(4, model.Samples))
		service = (service + n*measured + n) / (n + 1)
	}
	etaMS = service*1000 + (service*500*busy+slots-1)/slots + int64(due)*500*k + wait
	return target, etaMS
}

// workload uses the conservative cold-start prior for capacity, independent of
// the smoothed estimate used for ranking. Each extra slot needs a full job of
// poll headroom. This does not pre-allocate (or grant) actual Redis permits.
func (f Forecast) workload() (service, probes int64) {
	service = (6*f.P50 + 3*f.P90 + f.P95 + 9) / 10
	probes = max(int64(3), (service+12)/13)
	return
}

// Ordinary work cannot occupy the last protected slots on small hard limits.
// With a larger account, protect a bounded slice of the headroom between the
// adaptive intake target and the hard ceiling. Multiple tariff lanes use the
// same key counters. Scope and key buckets are both locked at reservation.
func (o Option) guardedLimit(normal int, w Window) (limit, reserve int, shortUsed bool) {
	if o.ScopeLimit <= 0 || o.History == nil || o.ReserveMax <= 0 || normal <= 0 {
		return normal, 0, false
	}
	if o.ScopeActive < o.Active || o.ScopeActive >= o.ScopeLimit || o.Keys < 1 || w.CooldownMS > 0 {
		return 0, 0, false
	}
	// Keep at least one ordinary slot even when a hard cap is only one.
	protected := min(o.ReserveMax, max(1, normal/4), o.Limit-1)
	scopeProtected := min(protected*o.Keys, o.ScopeLimit/4)
	if o.ScopeLimit >= 2 && protected > 0 {
		scopeProtected = max(1, scopeProtected)
	}
	base := min(normal, o.Limit-protected)
	scopeRoom := o.ScopeLimit - o.ScopeActive
	if o.Due == 0 && w.WaitMS <= 1000 {
		f, _ := o.History.normalized()
		_, probes := f.workload()
		if o.flowEnabled() {
			// Count at most the six possible regular polls in the next
			// minute. Later windows are governed by the same gate.
			probes = min(probes, 6)
			// A refill before the next probe can cover one of these.
			if w.RefillMS > 0 && w.RefillMS <= 10000 {
				probes--
			}
		}
		reserve = min(protected, int(int64(max(0, w.Remaining-6))/probes))
		if o.flowEnabled() {
			reserve = min(reserve, max(0, 30/max(2, o.Keys)-normal))
		}
	}
	if o.Failover {
		// Even with no burst credit, recovery can use the portion carved
		// out of an already-safe target. Never relax the physical quotas.
		// A rejected route disappears from the quote, so the fallback
		// can still be carrying a prior low-cost burst. When necessary
		// fund one more admission on 30s of probes (3 less one refill).
		// Preserve the configured protection, fair share and safety floor.
		if o.flowEnabled() && reserve > 0 && o.Active >= normal+reserve &&
			w.Remaining >= 12 && w.RefillMS > 0 && w.RefillMS <= 10000 {
			reserve = min(protected, 30/max(2, o.Keys)-normal, (w.Remaining-6)/2, o.Active+1-normal)
		}
		// If the next expiry falls beyond 10s, charge all three probes
		// in the next 30s to current credit. No speculative refill here.
		if o.flowEnabled() && o.Due == 0 && w.WaitMS == 0 && w.Remaining >= 12 &&
			w.RefillMS > 10000 && w.RefillMS <= 15000 && o.Active >= normal+reserve {
			reserve = max(reserve, min(protected, 30/max(2, o.Keys)-normal, (w.Remaining-6)/3, o.Active+1-normal))
		}
		// A healthy credential carrying 12 jobs can drop to a soft
		// target of 11. With a refill before the earliest regular poll,
		// fund the first probe for each protected job from CURRENT credit.
		// Cap this short horizon at 13 per key (scaled by account share).
		// The six-probe floor, actual Redis Take and hard caps still apply.
		if o.flowEnabled() && o.Due == 0 && w.WaitMS == 0 && w.Remaining >= 7 && w.Remaining < 12 &&
			w.RefillMS > 0 && w.RefillMS <= 10000 && o.Active >= normal+reserve {
			short := min(protected, 26/max(2, o.Keys)-normal, w.Remaining-6, o.Active+1-normal)
			shortUsed = short > reserve
			reserve = max(reserve, short)
		}
		// No regular probe is due, and the first scheduled check will
		// follow a known refill. A confirmed retry may use one of the
		// positions withheld by pollPlan. Redis still authorizes the GET.
		if o.calibrated() && o.Due == 0 && w.WaitMS == 0 && w.Remaining > 0 &&
			w.RefillMS > 0 && w.RefillMS <= 10000 && o.Active >= normal+reserve {
			loan := min(protected, 28/max(2, o.Keys)-normal, o.Active+1-normal, w.Remaining)
			shortUsed = shortUsed || loan > reserve
			reserve = max(reserve, loan)
		}
		return min(o.Limit, normal+reserve, o.Active+scopeRoom), reserve, shortUsed
	}
	return min(base, o.Active+max(0, scopeRoom-scopeProtected)), reserve, false
}
