// Frozen serial-release scheduling code, testkit only.
package serial

// Window is a point-in-time estimate, never a permit. Remaining is the smaller
// of the account and credential minute balances. WaitMS also includes the
// per-second limit and account cooldown. RefillMS describes the oldest live
// credential minute entry, or zero when there are no live entries.
type Window struct {
	CooldownMS int64
	Remaining  int
	WaitMS     int64
	RefillMS   int64
}

// Capacity estimates a total in-flight ceiling and time to an upstream result.
// A caller admits new work only when active < target. A lower target never
// revokes a reservation. Pass 100 for successPct until there are observations.
func Capacity(limit, active int, serviceMS int64, successPct int, w Window) (target int, etaMS int64) {
	const pollsPerTask = 2 // initial status and terminal check
	active = max(active, 0)
	serviceMS = max(serviceMS, 1)
	quality := min(100, max(50, successPct))

	// Credit only one known expiring permit within one service cycle. The
	// first expiry says nothing about the rest of a potentially bursty window.
	budget := w.Remaining
	if w.RefillMS > 0 && w.RefillMS <= serviceMS {
		budget++
	}
	if limit > 0 && w.Remaining > 0 && w.WaitMS == 0 {
		base := min(limit, max(1, budget/pollsPerTask))
		// Keep one probe possible on a recovering station even after failures.
		target = (base*quality + 99) / 100
	}

	// Price a full target as one extra service cycle; cap the effect when
	// the window shrinks beneath committed work. Round up to milliseconds.
	slots := int64(max(1, target))
	busy := min(int64(active), slots)
	denom := slots * int64(quality)
	etaMS = (serviceMS*(slots+busy)*100 + denom - 1) / denom
	delay := max(int64(0), w.WaitMS)
	if active >= budget/pollsPerTask {
		// Net delay beyond the expected service period for a scarce permit.
		delay = max(delay, w.RefillMS-serviceMS)
	}
	return target, etaMS + delay
}
