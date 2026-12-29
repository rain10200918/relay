package scheduling

import "testing"

func TestPriorityReserve(t *testing.T) {
	src := Source{"pool", "key"}
	o := Option{Candidate: Candidate{Site: "mock", Model: "m", Cost: 1}, Scope: src.Scope, Credential: src.Credential,
		History: &Forecast{}, Keys: 2, Limit: 96, ScopeLimit: 96, ReserveMax: 3, ServiceMS: 12000, Active: 12, ScopeActive: 24}
	rank := func(w Window) []Option { return Rank("cost", []Option{o}, map[Source]Window{src: w}) }
	full := Window{Remaining: 60}
	if len(rank(full)) != 0 {
		t.Fatal("ordinary job stole emergency headroom")
	}
	o.Failover = true
	got := rank(full)
	if len(got) != 1 || got[0].Metrics.NormalTarget != 12 || got[0].Metrics.Target != 15 ||
		!got[0].Metrics.Failover || got[0].Metrics.Reserve != 3 {
		t.Fatalf("%+v", got)
	}
	for _, w := range []Window{{Remaining: 60, CooldownMS: 5}, {Remaining: 6}, {Remaining: 60, WaitMS: 2000}} {
		if len(rank(w)) != 0 {
			t.Fatalf("credit exhausted %+v", w)
		}
	}
	o.Due = 1
	if len(rank(full)) > 0 {
		t.Fatal("due actions take precedence")
	}
	o.Due = 0
	o.Active = 15
	if len(rank(full)) > 0 {
		t.Fatal("overrun")
	}
	o.Active = 12
	o.ReserveMax = 0
	if len(rank(full)) > 0 {
		t.Fatal("disabled reserve")
	}
	o.ReserveMax = 3
	o.Active, o.ScopeActive, o.Limit, o.ScopeLimit = 3, 7, 5, 8
	o.Failover = false
	if len(rank(full)) > 0 {
		t.Fatal("small shared pool was not protected")
	}
	o.Failover = true
	if len(rank(full)) != 1 {
		t.Fatal("spare denied")
	}
	o.ScopeActive = 8
	if len(rank(full)) != 0 {
		t.Fatal("pool limit bypassed")
	}
	o.Failover = false
	o.Active, o.ScopeActive, o.Limit, o.ScopeLimit = 0, 0, 1, 1
	if len(rank(full)) != 1 {
		t.Fatal("single-slot channel starved")
	}
}

func TestNoWindowExpansionWhenInArrears(t *testing.T) {
	for _, history := range []Forecast{{}, {600, 600, 600, 25}} {
		for n := 1; n <= 96; n++ {
			for active := 0; active < n; active++ {
				o := Option{History: &history, Keys: 2, Limit: n, ScopeLimit: n, ReserveMax: 3, Active: active, ScopeActive: active}
				for _, w := range []Window{{Remaining: 0}, {Remaining: 32}, {Remaining: 60}} {
					normal, _ := Inflight(n, active, 0, 2, history, w)
					regular, _, _ := o.guardedLimit(normal, w)
					o.Failover = true
					recovery, extra, _ := o.guardedLimit(normal, w)
					o.Failover = false
					if regular > normal || recovery < regular || recovery > n || recovery > normal+extra ||
						extra > 3 || (w.Remaining == 0 && extra != 0) {
						t.Fatalf("n=%d normal=%d regular=%d recovery=%d extra=%d", n, normal, regular, recovery, extra)
					}
				}
			}
		}
	}
}
