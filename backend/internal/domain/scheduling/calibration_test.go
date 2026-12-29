package scheduling

import "testing"

func readyOptions() ([]Option, map[Source]Window) {
	opts, w := flowFixture()
	for i := range opts {
		opts[i].DeliveryMS = 3600000
		opts[i].SuccessPct = 99
		opts[i].History = &Forecast{P50: 75, P90: 100, P95: 140, Samples: 28}
	}
	return opts, w
}

func TestCalibratedDeadlineAndTail(t *testing.T) {
	opts, w := readyOptions()
	opts[0].History.P95 = 160
	// A twenty-second reduction in P95 must not be discarded because
	// the account with the better tail is also more expensive.
	for policy, winner := range map[string]string{"cost": "a", "balanced": "a", "speed": "b"} {
		got := Rank(policy, opts, w)
		if len(got) != 2 || got[0].Site != winner || got[0].Metrics.AdmissionVersion != 3 {
			t.Fatalf("%s: unexpected route: %+v", policy, got)
		}
	}
	fast := Rank("speed", opts, w)[0]
	for i := range opts {
		opts[i].DeliveryMS = fast.Metrics.ETA + 15000
	}
	if got := Rank("cost", opts, w); len(got) != 1 || got[0].Site != "b" {
		t.Fatal("selected cheaper late route")
	}
	for i := range opts {
		opts[i].DeliveryMS = 1000
	}
	if got := Rank("cost", opts, w); len(got) != 2 || got[0].Site != "b" {
		t.Fatal("should try fastest as last resort")
	}
}

func TestCalibratedBalancedUsesQualityAndHeadroom(t *testing.T) {
	opts, w := readyOptions()
	opts[1].Cost = opts[0].Cost
	for _, kind := range []string{"reliability", "pressure"} {
		opts[0].SuccessPct = 99
		if kind == "reliability" {
			opts[0].SuccessPct = 70
		} else {
			w[Source{"a", "a"}] = Window{Remaining: 8, RefillMS: 2000}
		}
		got := Rank("balanced", opts, w)
		if len(got) != 2 || got[0].Site != "b" || got[0].Metrics.Score >= got[1].Metrics.Score {
			t.Fatal(kind)
		}
	}
}

func TestCalibratedPollReserveAndSafety(t *testing.T) {
	opts, w := readyOptions()
	o := opts[0]
	o.History = &Forecast{P50: 300, P90: 540, P95: 600, Samples: 25}
	for _, n := range []int{9, 10, 11, 12, 13} {
		o.Active, o.ScopeActive = n, n
		for _, credit := range []int{1, 4, 8, 12} {
			w[Source{"a", "a"}] = Window{Remaining: credit, RefillMS: 1000}
			o.Failover = true
			got := Rank("speed", []Option{o}, w)
			if len(got) != 1 && (n < 13 || credit >= 2) {
				t.Fatalf("missing recovery: active=%d credit=%d", n, credit)
			}
			if len(got) != 0 {
				m := got[0].Metrics
				if m.Target > 15 || m.Reserve > 3 || m.PollReserve > 12 || m.PollReserve < 6 {
					t.Fatal(m)
				}
			}
		}
	}
	o.Active, o.ScopeActive = 12, 12
	for _, kind := range []string{"closed", "due", "expired", "key", "scope", "no-reserve", "ordinary"} {
		view := Window{Remaining: 3, RefillMS: 1500}
		a := o
		switch kind {
		case "closed":
			view.CooldownMS = 2000
		case "due":
			a.Due = 1
		case "expired":
			view.Remaining = 0
		case "key":
			a.Limit = 12
		case "scope":
			a.ScopeLimit = 12
		case "no-reserve":
			a.ReserveMax = 0
		case "ordinary":
			a.Failover = false
		}
		w[Source{"a", "a"}] = view
		if len(Rank("speed", []Option{a}, w)) != 0 {
			t.Fatalf("escaped protection: %s", kind)
		}
	}
}

func TestCalibratedWaitBound(t *testing.T) {
	opts, w := readyOptions()
	opts[0].Active, opts[0].ScopeActive = 14, 14
	opts[1].Active, opts[1].ScopeActive = 11, 11
	for _, age := range []int64{1000, 45000, 119999, 120000, 600000} {
		opts[1].QueueMS = age
		got := Rank("cost", opts, w)
		if (len(got) == 0) != (age < 120000) {
			t.Fatalf("unexpected deferral at %d", age)
		}
	}
}

func TestBurstFilterOnlyAffectsNewIntake(t *testing.T) {
	opts, w := readyOptions()
	opts[0].RecentRejects = 1
	if got := Rank("cost", opts, w); len(got) != 2 || got[0].Site != "a" {
		t.Fatal("single refusal suppressed ordinary traffic")
	}
	opts[0].RecentRejects = 2
	opts[0].PendingRetries = 2
	got := Rank("cost", opts, w)
	if len(got) != 1 || got[0].Site != "b" {
		t.Fatal("did not dampen correlated rejections")
	}
	n := got[0].Metrics.Target - 1
	opts[1].Active, opts[1].ScopeActive = n, n
	if len(Rank("cost", opts, w)) != 0 {
		t.Fatal("ordinary request filled last backup slot")
	}
	for _, kind := range []string{"retry", "age", "deadline", "delivery", "disabled"} {
		o := append([]Option(nil), opts...)
		for i := range o {
			switch kind {
			case "retry":
				o[i].Failover = true
			case "age":
				o[i].QueueMS = 60000
			case "deadline":
				o[i].DeadlineMS = 1500
			case "delivery":
				o[i].DeliveryMS = 1500
			case "disabled":
				o[i].ReserveMax = 0
			}
		}
		if len(Rank("cost", o, w)) == 0 {
			t.Fatal("suppressed", kind)
		}
	}
	// Consumed refusal evidence must not hold spare capacity on a good site.
	opts[0].PendingRetries = 0
	if got := Rank("cost", opts, w); len(got) != 1 || got[0].Site != "b" {
		t.Fatal("consumed ticket still claimed capacity on healthy alternative")
	}
	opts[0].PendingRetries = 2
	third := opts[1]
	third.Site, third.Scope, third.Credential = "c", "c", "c"
	w[Source{"c", "c"}] = Window{Remaining: 60}
	if n := len(Rank("cost", append(opts, third), w)); n != 2 {
		t.Fatalf("suppressed multiple independent alternatives: %d", n)
	}
}

func TestLastRetryUsesDifferentAdapterWhenViable(t *testing.T) {
	for _, policy := range []string{"speed", "balanced", "cost"} {
		o, w := readyOptions()
		for i := range o {
			o[i].Failover = true
			o[i].RejectedAdapter = "a"
		}
		if got := Rank(policy, o, w); len(got) != 1 || got[0].Adapter != "b" || got[0].Metrics.RejectedAdapter != "a" {
			t.Fatalf("%s: expected independent outlet: %+v", policy, got)
		}
		w[Source{"b", "b"}] = Window{Remaining: 60, CooldownMS: 9000}
		if got := Rank(policy, o, w); len(got) != 1 || got[0].Adapter != "a" {
			t.Fatalf("%s: cannot override cooldown", policy)
		}
		w[Source{"b", "b"}] = Window{Remaining: 60}
		o[1].History = &Forecast{P50: 300, P90: 550, P95: 600, Samples: 25}
		for i := range o {
			o[i].DeliveryMS = 230000
		}
		if got := Rank(policy, o, w); len(got) != 1 || got[0].Adapter != "a" {
			t.Fatalf("%s: late alternative must not displace on-time fallback: %+v", policy, got)
		}
		for i := range o {
			o[i].Failover = false
			o[i].DeliveryMS = 3600000
		}
		if got := Rank(policy, o, w); len(got) != 2 || got[0].Adapter != "a" || got[0].Metrics.RejectedAdapter != "" {
			t.Fatalf("%s: ordinary ranking changed: %+v", policy, got)
		}
	}
}
