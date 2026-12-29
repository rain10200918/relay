package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestReproducible(t *testing.T) {
	a, _ := json.Marshal(run(42, 64))
	b, _ := json.Marshal(run(42, 64))
	if !slices.Equal(a, b) {
		t.Fatal("nonrepeatable event stream")
	}
}

func TestWindow(t *testing.T) {
	q := quota{}
	for i := range 6 {
		for k := range 2 {
			for range 10 {
				if q.take(i*1000, &entry{key: k}) != 0 {
					t.Fatal("premature throttle")
				}
			}
			if q.take(i*1000, &entry{key: k}) == 0 {
				t.Fatal("per-second limit")
			}
		}
	}
	if q.take(59999, &entry{}) == 0 || q.take(60000, &entry{}) != 0 {
		t.Fatal("minute limits")
	}
	j := entry{key: 2}
	if q.take(60000, &j) != 0 || q.take(64999, &j) == 0 || q.take(65000, &j) != 0 {
		t.Fatal("task spacing")
	}
	q.blockedUntil[1] = 82000
	if q.take(81999, &j) == 0 || q.take(82000, &j) != 0 {
		t.Fatal("Retry-After")
	}
}

func TestComparison(t *testing.T) {
	r := run(1, 80)
	for _, p := range r.Strategies {
		for _, s := range []result{p.Before, p.After} {
			if s.Failover.N == 0 || s.Limited == 0 || s.Expired != 0 || s.Failed != 4 || !s.Reconciled || s.Purchase <= 0 {
				t.Fatalf("policy=%s bad terminal accounting", p.Policy)
			}
		}
		if p.Before.Sales != p.After.Sales || p.Before.Released != p.After.Released {
			t.Fatal("customer price changed")
		}
	}
}
