package scheduling

import "testing"

func flowFixture() ([]Option, map[Source]Window) {
	var options []Option
	windows := make(map[Source]Window)
	for i, site := range []string{"a", "b"} {
		options = append(options, Option{
			Candidate: Candidate{Site: site, Model: "v", Cost: []int64{600000, 6000000}[i]},
			Adapter:   site, Credential: site, Scope: site, History: &Forecast{}, ServiceMS: 47000,
			Limit: 96, ScopeLimit: 96, Keys: 1, ReserveMax: 3, SaleMU: 10000000,
			DeadlineMS: 900000,
		})
		windows[Source{site, site}] = Window{Remaining: 60}
	}
	return options, windows
}

func TestWaitForLowerPriceHasHardStop(t *testing.T) {
	for _, tc := range []struct {
		policy string
		wait   int64
	}{{"cost", 10000}, {"balanced", 3000}, {"speed", 0}} {
		o, w := flowFixture()
		o[0].Active, o[0].ScopeActive = 14, 14
		if tc.wait > 0 {
			o[1].QueueMS = tc.wait - 1
			if rows := Rank(tc.policy, o, w); len(rows) != 0 {
				t.Fatalf("premature spill %s: %+v", tc.policy, rows)
			}
		}
		o[1].QueueMS = tc.wait
		if rows := Rank(tc.policy, o, w); len(rows) != 1 || rows[0].Site != "b" {
			t.Fatal("did not release queue", tc.policy)
		}
	}
}

func TestNoWaitOnRecoveryRiskOrUnavailableProvider(t *testing.T) {
	for _, kind := range []string{"urgent", "retry", "due", "429", "no-window", "exhausted", "price", "capacity", "unhealthy"} {
		o, w := flowFixture()
		o[0].Active, o[0].ScopeActive = 14, 14
		src := Source{"a", "a"}
		switch kind {
		case "urgent":
			o[1].DeadlineMS = 10000
		case "retry":
			o[1].Failover = true
		case "due":
			o[0].Due = 1
		case "429":
			w[src] = Window{Remaining: 59, CooldownMS: 6000, WaitMS: 6000}
		case "no-window":
			delete(w, src)
		case "exhausted":
			w[src] = Window{}
		case "price":
			o[1].Cost = 1199999
		case "capacity":
			o[0].ScopeLimit = 14
		case "unhealthy":
			o = o[1:]
		}
		if rows := Rank("cost", o, w); len(rows) == 0 || rows[0].Site != "b" {
			t.Fatal("blocked healthy fallback", kind)
		}
	}
}

func TestLongRecoveryUsesMinuteBudget(t *testing.T) {
	o, w := flowFixture()
	a := o[0]
	a.History = &Forecast{300, 500, 600, 40}
	a.Failover = true
	a.Active, a.ScopeActive = 12, 12
	src := Source{"a", "a"}
	opts := []Option{a}
	w[src] = Window{Remaining: 12, RefillMS: 2000}
	if rows := Rank("cost", opts, w); len(rows) != 1 || rows[0].Metrics.Reserve != 1 || rows[0].Metrics.Target != 13 {
		t.Fatalf("lost recovery headroom: %+v", rows)
	}
	for _, bad := range []Window{{Remaining: 6, RefillMS: 1000}, {Remaining: 60, CooldownMS: 1}, {Remaining: 12, WaitMS: 4000}} {
		w[src] = bad
		if len(Rank("cost", opts, w)) > 0 {
			t.Fatal("window bypass", bad)
		}
	}
	w[src] = Window{Remaining: 12, RefillMS: 2000}
	opts[0].Due = 1
	if len(Rank("cost", opts, w)) > 0 {
		t.Fatal("overdue polls ignored")
	}
}

func TestSpeedStillPrefersMaterialGain(t *testing.T) {
	opts, w := flowFixture()
	for _, tc := range []struct {
		seconds int64
		want    string
	}{{99, "a"}, {60, "b"}} {
		opts[0].History = &Forecast{100, 100, 100, 40}
		opts[1].History = &Forecast{tc.seconds, tc.seconds, tc.seconds, 40}
		if got := Rank("speed", opts, w); len(got) != 2 || got[0].Site != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestRollingRecoveryAfterBurst(t *testing.T) {
	opts, w := flowFixture()
	src := Source{"a", "a"}
	o := opts[0]
	o.History = &Forecast{300, 500, 600, 40}
	o.Active, o.ScopeActive = 14, 14
	o.Failover = true
	for _, tc := range []struct {
		name      string
		budget    int
		remaining int
		refill    int64
		want      bool
	}{
		{"refill", 3, 12, 10000, true},
		{"one-protected", 1, 12, 10000, false},
		{"disabled", 0, 12, 10000, false},
		{"scarce", 3, 11, 10000, false},
		{"late", 3, 12, 10001, false},
	} {
		o.ReserveMax = tc.budget
		w[src] = Window{Remaining: tc.remaining, RefillMS: tc.refill}
		got := Rank("cost", []Option{o}, w)
		if (len(got) > 0) != tc.want {
			t.Fatal(tc, got)
		}
		if tc.want && (got[0].Metrics.Target != 15 || got[0].Metrics.Reserve != 3) {
			t.Fatal(got)
		}
	}
}

func TestRollingBudgetRespectsConfiguredReserve(t *testing.T) {
	for keys := 1; keys <= 5; keys++ {
		for _, maxReserve := range []int{0, 1, 2, 3, 6} {
			for active := 0; active < 24; active++ {
				for _, remaining := range []int{0, 6, 7, 11, 12, 20, 30, 60} {
					o := Option{History: &Forecast{300, 500, 600, 40}, Keys: keys, DeadlineMS: 5000, ScopeLimit: 48, Limit: 24, ReserveMax: maxReserve, Active: active, ScopeActive: active}
					w := Window{Remaining: remaining, RefillMS: 2000}
					n, _ := Inflight(o.Limit, active, 0, keys, *o.History, w)
					o.Failover = true
					normal := o.flowTarget(n, w, false)
					limit, r, _ := o.guardedLimit(normal, w)
					if r < 0 || r > maxReserve || limit > normal+r || limit > o.Limit || remaining <= 6 && r > 0 ||
						r > 0 && limit > 30/max(2, keys) {
						t.Fatalf("option %+v window %+v normal %d limit %d reserve %d", o, w, normal, limit, r)
					}
				}
			}
		}
	}
}
