package scheduling

import (
	"math"
	"testing"
)

func TestForecastColdStart(t *testing.T) {
	for _, f := range []Forecast{{}, {100, 200, 250, 19}, {0, 1, 2, 24}, {12, 5, 7, 30}, {10, 20, 19, 40}} {
		if f.Next(0) != 12 || f.Next(12) != 15 || f.Next(72) != 15 || f.Next(180) != 15 {
			t.Errorf("bad cold schedule: %+v", f)
		}
	}
}

func TestForecastQuantilesAndBackoff(t *testing.T) {
	f := Forecast{P50: 101, P90: 202, P95: 303, Samples: 20}
	for elapsed, want := range map[int64]int64{
		0: 15, 90: 11, 100: 10, 101: 12, 200: 10, 202: 10,
		299: 10, 303: 15, 318: 15, 348: 15, 408: 15, math.MaxInt64: 15,
	} {
		if got := f.Next(elapsed); got != want {
			t.Errorf("Next(%d)=%d want %d", elapsed, got, want)
		}
	}
	for _, p := range []int64{1, 2, 5, 10, 11, 1000, math.MaxInt64} {
		f := Forecast{p, p, p, 100}
		if f.Next(0) < 10 || f.Next(0) > 15 || f.Next(p) != 15 {
			t.Errorf("equal quantiles: %+v", f)
		}
	}
	if got := (Forecast{1, 600, 700, 100}).Next(1); got != 12 {
		t.Errorf("phase not capped: %d", got)
	}
}
