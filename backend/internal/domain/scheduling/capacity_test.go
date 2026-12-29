package scheduling

import "testing"

func TestCapacity(t *testing.T) {
	for _, tt := range []struct {
		name                   string
		limit, active, quality int
		window                 Window
		target                 int
		eta                    int64
	}{
		{"empty", 8, 0, 100, Window{Remaining: 60}, 8, 6000},
		{"busy", 8, 4, 100, Window{Remaining: 60}, 8, 9000},
		{"degraded", 8, 3, 75, Window{Remaining: 60}, 6, 12000},
		{"score floor", 8, 0, 0, Window{Remaining: 60}, 4, 12000},
		{"disabled", 0, 0, 100, Window{Remaining: 60}, 0, 6000},
		{"cooldown", 8, 0, 100, Window{Remaining: 60, WaitMS: 500}, 0, 6500},
		{"full window", 8, 3, 100, Window{WaitMS: 10000, RefillMS: 10000}, 0, 22000},
		{"late refill", 8, 1, 100, Window{Remaining: 3, RefillMS: 20000}, 1, 26000},
		{"early refill", 8, 1, 100, Window{Remaining: 3, RefillMS: 6000}, 2, 9000},
		{"first permit", 8, 0, 0, Window{Remaining: 1, RefillMS: 20000}, 1, 26000},
		{"no speculative dispatch", 8, 0, 100, Window{RefillMS: 1}, 0, 6000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, eta := Capacity(tt.limit, tt.active, 6000, tt.quality, tt.window)
			if got != tt.target || eta != tt.eta {
				t.Fatalf("got target=%d eta=%d, want target=%d eta=%d", got, eta, tt.target, tt.eta)
			}
		})
	}
}

func TestCapacityRecovery(t *testing.T) {
	for _, limit := range []int{1, 6, 12, 60} {
		for quality := 0; quality <= 100; quality++ {
			last := 0
			for permits := 1; permits <= 60; permits++ {
				got, _ := Capacity(limit, 0, 8000, quality, Window{Remaining: permits})
				if got < 1 || got < last || got > limit || got > max(1, permits/2) {
					t.Fatalf("target=%d last=%d limit=%d remaining=%d quality=%d", got, last, limit, permits, quality)
				}
				last = got
			}
		}
	}
}
