package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestClockReplayUsesFixedCalendarAndNoDebt(t *testing.T) {
	a := trial(8, 96, true)
	b := trial(8, 96, true)
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !slices.Equal(x, y) || len(a.Faults) == 0 {
		t.Fatal("replay must use fixed shocks")
	}
	for _, j := range a.Input {
		if j.Refuse[0] || j.Refuse[1] || j.Limited {
			t.Fatal("order-relative transport failures in clock replay")
		}
	}
	for i, p := range a.Strategies {
		for _, r := range []result{p.Before, p.After} {
			if len(r.Records) != 96 || r.Purchase < 1 || r.Sales != a.Strategies[0].Before.Sales || r.Expired > 0 || !r.Reconciled || r.Delivery.P95 > r.Delivery.P99 || r.Delivery.P99 > r.Delivery.Max {
				t.Fatalf("policy %d: fixture not verified", i)
			}
		}
	}
}

func TestSerialRegression669(t *testing.T) {
	in := workload(115, 720)
	before := execute(in, "speed", false, experiment{frozen: true})
	after := execute(in, "speed", false, experiment{current: true})
	if before.switched[669] != 95040 {
		t.Fatalf("serial comparator drifted %d", before.switched[669])
	}
	if after.switched[669] <= 0 || after.switched[669] >= before.switched[669] || !after.Reconciled || after.Expired != 0 || after.Delivered != before.Delivered {
		t.Fatal("recovery did not improve")
	}
	t.Logf("before/after #669 switch in ms: %d / %d, worst switch %.2f / %.2f, p95 %.2f / %.2f, p99 %.2f / %.2f", before.switched[669], after.switched[669], before.Failover.Max, after.Failover.Max, before.Delivery.P95, after.Delivery.P95, before.Delivery.P99, after.Delivery.P99)
}

func TestObservationWindow(t *testing.T) {
	var r reliability
	for i := range 129 {
		// A slow first result, then alternating 30s successes and failures.
		elapsed := 30
		if i == 0 {
			elapsed = 600
		}
		now := (i + 600) * second
		r.observe(now, now-elapsed*second, i%2 != 0)
	}
	now := 728 * second
	h, p := r.view(now)
	if h.Samples != 64 || h.P95 != 30 || p != 52 {
		t.Fatal(h, p)
	}
	h, p = r.view(now + 24*60*minute)
	if h.Samples != 1 || p != 90 {
		t.Fatal(h, p)
	}
	h, p = r.view(now + 24*60*minute + 1)
	if h.Samples != 0 || p != 90 {
		t.Fatal(h, p)
	}
}

func TestRefusalSignalExpiresAndIsModelLocal(t *testing.T) {
	f := fleet{now: 30 * second}
	f.refusals[1] = []*entry{
		{rejectedAt: 0, originalSite: 0, attempts: 1},
		{rejectedAt: 1, originalSite: 0, attempts: 2, accepted: true},
		{rejectedAt: 2, originalSite: 0, attempts: 1},
		{rejectedAt: 3, originalSite: 1, attempts: 2, terminal: true},
	}
	r, p := f.rejectionWindow(1)
	if r != [2]int{2, 1} || p != [2]int{1, 0} {
		t.Fatal("consumed, recent and pending evidence conflated", r, p)
	}
	if r, p := f.rejectionWindow(0); r != [2]int{} || p != [2]int{} {
		t.Fatal("different model suppressed")
	}
	f.now += 30 * second
	if r, p := f.rejectionWindow(1); r != [2]int{} || p != [2]int{} {
		t.Fatal("idle window did not decay")
	}
}
