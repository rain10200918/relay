package main

import (
	"relay/internal/domain/scheduling"
	"relay/testkit/fleetreplay/internal/baseline"
	"relay/testkit/fleetreplay/internal/serial"
)

type decision struct {
	key      int
	contract tariff
}

func (f *fleet) nextPoll(j *entry) int {
	forecast := f.history[site(j.key)][j.Model].view(f.now)
	elapsed := int64((f.now - j.sent) / second)
	if f.old {
		return int(baseline.Forecast(forecast).Next(elapsed)) * second
	}
	if f.frozen {
		return int(serial.Forecast(forecast).Next(elapsed)) * second
	}
	if f.current {
		return int(forecast.NextWithPressure(elapsed, f.activeKey[j.key], f.activeScope[site(j.key)])) * second
	}
	return int(forecast.Next(elapsed)) * second
}

func (f *fleet) choose(j *entry) (decision, bool) {
	var opts []scheduling.Option
	windows := make(map[scheduling.Source]scheduling.Window, 3)
	candidates := make([]decision, 0, 5)
	for k, src := range sources {
		s := site(k)
		if f.activeScope[s] >= capacity || f.activeKey[k] >= capacity || (j.attempts > 0 && j.originalSite == s) {
			continue
		}
		w := f.budget.view(f.now, k)
		windows[src] = w
		h := f.history[s][j.Model].view(f.now)
		successPct := 100
		if f.current {
			h, successPct = f.quality[s][j.Model].view(f.now)
		}
		for _, t := range contracts {
			if t.model != j.Model || s != t.site {
				continue
			}
			opts = append(opts, scheduling.Option{
				Candidate: scheduling.Candidate{Site: src.Scope, Model: t.code, Cost: t.quote(j.Duration)},
				Adapter:   []string{"starcreate", "pokoo"}[s], SaleMU: j.price(), Scope: src.Scope, Credential: src.Credential, Alias: src.Credential, Version: t.code,
				Active: f.activeKey[k], Limit: capacity, ScopeActive: f.activeScope[s], ScopeLimit: capacity, Keys: 2 - s, Due: f.due[k],
				FreshDue: f.current && f.due[k] > 0 && f.now-f.oldestDue[k] < second,
				History:  &h, ReserveMax: 3, Failover: j.attempts > 0, SuccessPct: successPct, ServiceMS: max(h.P50, 12) * second,
			})
			candidates = append(candidates, decision{k, t})
		}
	}
	if len(opts) == 0 {
		return decision{}, false
	}
	var alias, model string
	if f.old {
		// Use the frozen v25 implementation and the exact same per-key observations.
		ws := make(map[baseline.Source]baseline.Window, len(windows))
		for k, v := range windows {
			ws[baseline.Source(k)] = baseline.Window(v)
		}
		old := make([]baseline.Option, 0, len(opts))
		for _, o := range opts {
			h := baseline.Forecast(*o.History)
			old = append(old, baseline.Option{
				Candidate: baseline.Candidate{Site: o.Site, Model: o.Model, Cost: o.Cost},
				Adapter:   o.Adapter, SaleMU: o.SaleMU, Scope: o.Scope, Credential: o.Credential, Alias: o.Alias, Version: o.Version,
				Active: o.Active, Limit: o.Limit, ScopeActive: o.ScopeActive, ScopeLimit: o.ScopeLimit, Keys: o.Keys, Due: o.Due,
				History: &h, ReserveMax: o.ReserveMax, Failover: o.Failover, SuccessPct: o.SuccessPct, ServiceMS: o.ServiceMS,
			})
		}
		ranked := baseline.Rank(f.policy, old, ws)
		if len(ranked) == 0 {
			return decision{}, false
		}
		winner := ranked[0]
		must(winner.Active < winner.Metrics.Target, "v25 over capacity")
		alias, model = winner.Alias, winner.Model
	} else {
		// Admission time is immutable across requeues, including cross-site retries.
		for i := range opts {
			opts[i].QueueMS = int64(f.now - j.CreatedMS)
			opts[i].DeadlineMS = int64(queueDeadline - (f.now - j.CreatedMS))
			if f.current {
				opts[i].DeliveryMS = int64(60*minute - (f.now - j.CreatedMS))
			}
		}
		if f.current && j.attempts == 0 {
			recent, pending := f.rejectionWindow(j.Model)
			for i := range opts {
				s := site(candidates[i].key)
				opts[i].RecentRejects = recent[s]
				opts[i].PendingRetries = pending[s]
			}

		}
		if f.frozen {
			alias, model = f.reference(opts, windows)
			if alias == "" {
				return decision{}, false
			}
		} else {
			ranked := scheduling.Rank(f.policy, opts, windows)
			if len(ranked) == 0 {
				return decision{}, false
			}
			winner := ranked[0]
			src := scheduling.Source{Scope: winner.Scope, Credential: winner.Credential}
			target, _ := scheduling.Inflight(winner.Limit, winner.Active, winner.Due, winner.Keys, *winner.History, windows[src])
			must(winner.Active < winner.Metrics.Target && target > 0, "production over capacity")
			alias, model = winner.Alias, winner.Model
		}
	}
	for _, c := range candidates {
		if sources[c.key].Credential == alias && c.contract.code == model {
			must(f.now >= f.budget.blockedUntil[site(c.key)], "dispatch under cooldown")
			return c, true
		}
	}
	panic("ranked candidate outside original set")
}
