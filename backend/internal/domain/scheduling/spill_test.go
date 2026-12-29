package scheduling

import "testing"

func TestRecoveryAtTwelveActive(t *testing.T) {
	opts, w := flowFixture()
	o := opts[0]
	o.Active, o.ScopeActive, o.Failover = 12, 12, true
	o.History = &Forecast{P50: 300, P90: 500, P95: 600, Samples: 40}
	src := Source{"a", "a"}
	for _, remaining := range []int{6, 7, 8, 9, 10, 11, 12} {
		w[src] = Window{Remaining: remaining, RefillMS: 1000}
		r := Rank("speed", []Option{o}, w)
		if (len(r) > 0) != (remaining >= 8) {
			t.Fatal(remaining, r)
		}
		if len(r) > 0 && (r[0].Metrics.Target != 13 || r[0].Metrics.Reserve > remaining-6) {
			t.Fatal(remaining, r)
		}
	}
	for _, kind := range []string{"normal", "stale", "disabled", "protected", "scope", "hard", "due", "cooling", "per-second", "share", "already-13"} {
		a := o
		view := Window{Remaining: 10, RefillMS: 3000}
		switch kind {
		case "normal":
			a.Failover = false
		case "stale":
			view.RefillMS = 10001
		case "disabled":
			a.ReserveMax = 0
		case "protected":
			a.ReserveMax = 1
		case "scope":
			a.ScopeLimit = a.ScopeActive
		case "hard":
			a.Limit = a.Active
		case "due":
			a.Due = 1
		case "cooling":
			view.CooldownMS = 500
		case "per-second":
			view.WaitMS = 100
		case "share":
			a.Keys = 3
		case "already-13":
			a.Active, a.ScopeActive = 13, 13
		}
		w[src] = view
		if len(Rank("cost", []Option{a}, w)) != 0 {
			t.Fatalf("recovery escaped %s", kind)
		}
	}
}

func TestCostSpillAgeAndExceptions(t *testing.T) {
	o, w := flowFixture()
	o[0].Active, o[0].ScopeActive = 14, 14
	for _, tc := range []struct {
		age     int64
		ceiling int
	}{
		{10000, 6}, {59999, 6}, {60000, 8}, {119999, 8}, {120000, 10}, {179999, 10}, {180000, 12},
	} {
		o[1].QueueMS = tc.age
		for load := 0; load < 12; load++ {
			o[1].Active, o[1].ScopeActive = load, load
			got := Rank("cost", o, w)
			if (len(got) > 0) != (load < tc.ceiling) {
				t.Fatal(tc, load, got)
			}
			if len(got) > 0 && (got[0].Metrics.BlockedPrice != o[0].Cost || got[0].Cost != 6000000) {
				t.Fatal("price changed")
			}
		}
	}
	for _, kind := range []string{"urgent", "recovery", "down", "absent", "no credit", "overdue", "below four", "same provider", "speed", "balanced"} {
		options, view := flowFixture()
		options[0].Active, options[0].ScopeActive = 14, 14
		options[1].QueueMS, options[1].Active, options[1].ScopeActive = 45000, 11, 11
		source := Source{"a", "a"}
		p := "cost"
		switch kind {
		case "urgent":
			options[1].DeadlineMS = 29000
		case "recovery":
			options[1].Failover = true
		case "down":
			view[source] = Window{CooldownMS: 2000, Remaining: 50}
		case "absent":
			delete(view, source)
		case "no credit":
			view[source] = Window{}
		case "overdue":
			options[0].Due = 3
		case "below four":
			options[1].Cost = 2399999
		case "same provider":
			options[0].Adapter = options[1].Adapter
		case "speed", "balanced":
			p = kind
		}
		got := Rank(p, options, view)
		if len(got) == 0 || got[0].Site != "b" {
			t.Fatalf("unnecessary hold %s", kind)
		}
	}
}

func TestCostPreservesRefillForRecovery(t *testing.T) {
	opts, w := flowFixture()
	opts[0].Active, opts[0].ScopeActive = 12, 12
	opts[1].QueueMS = 26000
	for _, remaining := range []int{8, 11, 12, 13, 14, 15, 16} {
		w[Source{"a", "a"}] = Window{Remaining: remaining, RefillMS: 5000}
		got := Rank("cost", opts, w)
		if len(got) == 0 || (got[0].Site == "a") != (remaining >= 16) {
			t.Fatal(remaining, got)
		}
	}
}

func TestDifferentSupplierPrice(t *testing.T) {
	var b blockedOffers
	for _, item := range []struct {
		supplier string
		price    int64
	}{
		{"a", 140}, {"a", 120}, {"b", 160}, {"a", 200}, {"c", 190}, {"b", 80}, {"c", 100}, {"d", 110}, {"a", 170},
	} {
		b.record(item.supplier, item.price)
	}
	if b.other("b") != 100 || b.other("c") != 80 || b.other("a") != 80 {
		t.Fatal(b)
	}
}

func TestShortWindowCountOnlyWhenIncremental(t *testing.T) {
	opts, w := flowFixture()
	o := opts[0]
	o.Failover = true
	w[Source{"a", "a"}] = Window{Remaining: 10, RefillMS: 1000}
	for _, n := range []int{11, 12} {
		o.Active, o.ScopeActive = n, n
		got := Rank("speed", []Option{o}, w)
		if len(got) != 1 || got[0].Metrics.ShortReserve != (n == 12) {
			t.Fatal("incorrect accounting for recovery budget", n, got)
		}
	}
}

func TestCostTriesSiblingsButNeverBidsUp(t *testing.T) {
	opts, w := flowFixture()
	opts[0].Active, opts[0].ScopeActive = 14, 14
	a := opts[1]
	a.Keys, a.QueueMS, a.Active, a.ScopeActive = 2, 15000, 6, 10
	a.History = &Forecast{P50: 30, P90: 30, P95: 30, Samples: 10}
	b := a
	b.Active, b.Credential, b.Alias = 4, "b2", "second"
	b.History = &Forecast{P50: 120, P90: 120, P95: 120, Samples: 10}
	w[Source{"b", "b2"}] = Window{Remaining: 60}
	dearer := b
	dearer.Cost++
	got := Rank("cost", []Option{opts[0], a, b, dearer}, w)
	if len(got) == 0 || got[0].Credential != "b2" || got[0].Cost != a.Cost {
		t.Fatal("missed equal-price sibling")
	}
	b.Active = 6
	b.ScopeActive, a.ScopeActive = 12, 12
	if len(Rank("cost", []Option{opts[0], a, b, dearer}, w)) > 0 {
		t.Fatal("raised price when both keys are busy")
	}
}

func TestRecoveryAfterTenSecondsNeedsFullCredit(t *testing.T) {
	opts, windows := flowFixture()
	a := opts[0]
	a.Failover = true
	a.History = &Forecast{300, 500, 600, 40}
	src := Source{"a", "a"}
	for _, tc := range []struct {
		active, remaining, protected int
		refill                       int64
		want                         bool
	}{
		{12, 14, 3, 11360, true},
		{13, 17, 3, 11518, true},
		{13, 12, 3, 15000, true},
		{14, 12, 3, 10001, false},
		{14, 14, 3, 15000, false},
		{14, 15, 3, 15000, true},
		{13, 17, 1, 11518, false},
		{12, 14, 0, 11360, false},
		{12, 14, 3, 15001, false},
		{13, 18, 3, 21000, true},
		{12, 11, 3, 11000, false},
	} {
		a.Active, a.ScopeActive, a.ReserveMax = tc.active, tc.active, tc.protected
		windows[src] = Window{Remaining: tc.remaining, RefillMS: tc.refill}
		got := Rank("speed", []Option{a}, windows)
		if (len(got) > 0) != tc.want {
			t.Fatalf("case %+v, got %v", tc, got)
		}
		if tc.want {
			m := got[0].Metrics
			if m.Reserve*3 > tc.remaining-6 || m.NormalTarget > m.Active || m.Target <= m.Active {
				t.Fatalf("credit violation %+v", m)
			}
		}
	}
}

func TestCostKeepsPriceReferenceAcrossDueBurst(t *testing.T) {
	for _, tc := range []struct {
		name                string
		due, credit, active int
		fresh, wantWait     bool
	}{
		{"one just due", 1, 12, 12, true, true},
		{"two just due", 2, 12, 14, true, true},
		{"later refill", 0, 12, 14, false, true},
		{"sustained backlog", 3, 14, 14, false, false},
		{"insufficient budget", 3, 8, 14, true, false},
		{"contracted capacity", 2, 14, 18, true, false},
	} {
		o, w := flowFixture()
		o[0].Due, o[0].FreshDue, o[0].Active, o[0].ScopeActive = tc.due, tc.fresh, tc.active, tc.active
		w[Source{"a", "a"}] = Window{Remaining: tc.credit, RefillMS: 11000}
		o[1].Active, o[1].ScopeActive, o[1].QueueMS = 11, 11, 45000
		for _, p := range []string{"cost", "speed", "balanced"} {
			got := Rank(p, o, w)
			if (len(got) == 0) != (tc.wantWait && p == "cost") {
				t.Fatalf("%s %s: got %+v", tc.name, p, got)
			}
		}
		o[1].QueueMS = 180000
		if rows := Rank("cost", o, w); len(rows) == 0 || rows[0].Site != "b" {
			t.Fatal("price hold outlived hard cutoff")
		}
	}
}
