package scheduling

import (
	"math"
	"testing"
)

func TestStrategyAndExhaustion(t *testing.T) {
	stations := []Option{}
	windows := map[Source]Window{}
	for i, s := range []string{"cheap", "fast", "mid"} {
		stations = append(stations, Option{Candidate: Candidate{Site: s, Model: "v", Cost: []int64{10, 30, 13}[i]},
			Scope: "account", Credential: s, Limit: 100, ServiceMS: []int64{30000, 10000, 13000}[i], SuccessPct: 100})
		windows[Source{"account", s}] = Window{Remaining: 60}
	}
	for k, win := range map[string]string{"cost": "cheap", "speed": "fast", "balanced": "mid"} {
		opts := Rank(k, stations, windows)
		if len(opts) != 3 || opts[0].Site != win || opts[0].Metrics.Policy != k {
			t.Fatalf("%s winner %+v", k, opts)
		}
	}
	if Rank("typo", stations, windows) != nil || relative(math.MaxInt64, 1) != 1<<62-1 {
		t.Fatal("strategy or cost overflow")
	}
	delete(windows, Source{"account", "mid"})
	windows[Source{"account", "cheap"}] = Window{WaitMS: 5000}
	if ranked := Rank("cost", stations, windows); len(ranked) != 1 || ranked[0].Site != "fast" {
		t.Fatal("legacy profile did not filter depleted window")
	}
	for i := range stations {
		stations[i].History = &Forecast{}
		stations[i].Keys = 3
	}
	if ranked := Rank("cost", stations, windows); len(ranked) != 2 || ranked[0].Site != "cheap" {
		t.Fatal("ordinary poll exhaustion stopped new jobs")
	}
	stations[0].Active = 8
	stations[0].Due = 8
	if ranked := Rank("cost", stations, windows); len(ranked) != 1 || ranked[0].Site != "fast" {
		t.Fatal("stale checks did not slow intake")
	}
	windows[Source{"account", "cheap"}] = Window{CooldownMS: 5000, WaitMS: 5000, Remaining: 50}
	stations[0].Active = 0
	if ranked := Rank("cost", stations, windows); len(ranked) != 1 || ranked[0].Site != "fast" {
		t.Fatal("explicit cooldown must override capacity")
	}
}

func TestMixedOfferRanking(t *testing.T) {
	windows := map[Source]Window{}
	options := []Option{}
	for i, code := range []string{"starcreate", "pokoo"} {
		seconds := []int64{42, 12}[i]
		options = append(options, Option{Candidate: Candidate{Site: code, Model: "v", Cost: []int64{550000, 6000000}[i]},
			Adapter: code, SaleMU: 15000000, Scope: code, Credential: code, Limit: 100, Keys: 1, ServiceMS: seconds * 1000, SuccessPct: 100,
			History: &Forecast{P50: seconds, P90: seconds, P95: seconds, Samples: 5}})
		windows[Source{code, code}] = Window{Remaining: 60}
	}
	for policy, want := range map[string]string{"balanced": "pokoo", "cost": "starcreate", "speed": "pokoo"} {
		got := Rank(policy, options, windows)
		if len(got) != 2 || got[0].Site != want || got[0].Metrics.SaleMU != 15000000 {
			t.Fatalf("%s %+v", policy, got)
		}
	}
	for i := range options {
		options[i].SaleMU = 7500000
	}
	if got := Rank("balanced", options, windows); got[0].Site != "starcreate" {
		t.Fatal("short clip needs cost control")
	}
	windows[Source{"starcreate", "starcreate"}] = Window{CooldownMS: 10000}
	if got := Rank("cost", options, windows); len(got) != 1 || got[0].Site != "pokoo" {
		t.Fatal("cooldown must remove a channel")
	}
}
