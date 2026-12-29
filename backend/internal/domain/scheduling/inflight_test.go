package scheduling

import "testing"

func TestInflight(t *testing.T) {
	cold := Forecast{}
	long := Forecast{P50: 300, P90: 600, P95: 1200, Samples: 20}
	full := Window{Remaining: 60}
	for _, tt := range []struct {
		name                       string
		maximum, active, due, keys int
		model                      Forecast
		w                          Window
		target                     int
		etaMS                      int64
	}{
		{"disabled", 0, 0, 0, 1, cold, full, 0, 0},
		{"no credentials", 100, 0, 0, 0, cold, full, 0, 0},
		{"cold", 100, 0, 0, 1, cold, full, 12, 47000},
		{"short burst", 100, 3, 0, 1, Forecast{12, 20, 30, 50}, full, 15, 18700},
		{"long pipeline", 500, 0, 0, 1, long, full, 13, 480000},
		{"two independent key budgets", 500, 0, 0, 2, long, full, 13, 480000},
		{"four share account", 500, 0, 0, 4, long, full, 7, 480000},
		{"hard ceiling", 5, 0, 0, 4, long, full, 5, 480000},
		{"backlog", 500, 30, 20, 4, long, full, 1, 760000},
		{"near depletion", 100, 0, 0, 1, cold, Window{Remaining: 5}, 6, 47000},
		{"near refill", 100, 0, 0, 1, cold, Window{WaitMS: 10000}, 4, 57000},
		{"far refill", 100, 0, 0, 1, cold, Window{WaitMS: 20000}, 1, 67000},
		{"second throttle", 100, 0, 0, 1, cold, Window{Remaining: 45, WaitMS: 850}, 12, 47850},
		{"cooldown", 100, 0, 0, 1, cold, Window{Remaining: 45, WaitMS: 20000}, 1, 67000},
		{"congested refill", 100, 2, 2, 1, cold, Window{Remaining: 2, RefillMS: 5000}, 3, 69667},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, eta := Inflight(tt.maximum, tt.active, tt.due, tt.keys, tt.model, tt.w)
			if got != tt.target || eta != tt.etaMS {
				t.Fatalf("got target=%d eta=%d, want target=%d eta=%d", got, eta, tt.target, tt.etaMS)
			}
		})
	}
}

func TestInflightGradualRecovery(t *testing.T) {
	model := Forecast{P50: 300, P90: 420, P95: 480, Samples: 40}
	for _, keys := range []int{1, 2, 3, 7, 32, 128} {
		last, _ := Inflight(100, 0, 0, keys, model, Window{WaitMS: 10000})
		if last < 1 || last > 4 {
			t.Fatalf("unbounded exhausted window buffer: %d", last)
		}
		for count := 1; count <= 60; count++ {
			got, eta := Inflight(100, 0, 0, keys, model, Window{Remaining: count})
			if got < last || got > 100 || eta <= 0 {
				t.Fatalf("keys=%d permits=%d last=%d target=%d eta=%d", keys, count, last, got, eta)
			}
			last = got
		}
	}
}
