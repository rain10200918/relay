// Frozen serial-release scheduling code, testkit only.
package serial

// Forecast uses integer seconds from upstream send to observed success for
// one provider scope and platform model. It never overrides a rate limit.
type Forecast struct {
	P50, P90, P95 int64
	Samples       int
}

func (f Forecast) normalized() (Forecast, bool) {
	cold := f.Samples < 20 || f.P50 < 1 || f.P90 < f.P50 || f.P95 < f.P90
	if cold {
		f.P50, f.P90, f.P95 = 12, 72, 180
	}
	return f, cold
}

// Next returns seconds until the next normal poll. Completion is observed
// only on a GET, so a late first probe biases the next P50 upwards. Bound
// every normal gap, including the first one and the >P95 tail. An explicit
// Retry-After and the distributed windows always take precedence.
func (f Forecast) Next(elapsed int64) int64 {
	f, cold := f.normalized()
	if cold {
		if elapsed <= 0 {
			return 12
		}
		return 15
	}
	switch {
	case elapsed < f.P50:
		return clampGap(f.P50-max(0, elapsed), 15)
	case elapsed < f.P90:
		return clampGap(f.P90-elapsed, 12)
	case elapsed < f.P95:
		return 10
	default:
		return 15
	}
}
func clampGap(toBoundary, ceiling int64) int64 {
	return max(10, min(toBoundary, ceiling))
}
