package baseline

import (
	"cmp"
	"math/big"
	"slices"
)

// Metrics contains only non-secret evidence necessary to replay a decision.
type Metrics struct {
	Alias        string    `json:"alias,omitempty"`
	Due          int       `json:"due,omitempty"`
	Keys         int       `json:"keys,omitempty"`
	History      *Forecast `json:"forecast,omitempty"`
	Policy       string    `json:"policy"`
	Active       int       `json:"active"`
	Limit        int       `json:"limit"`
	Target       int       `json:"target"`
	Remaining    int       `json:"remaining"`
	WaitMS       int64     `json:"wait_ms"`
	RefillMS     int64     `json:"refill_ms"`
	ServiceMS    int64     `json:"service_ms"`
	SuccessPct   int       `json:"success_pct"`
	ETA          int64     `json:"eta_ms"`
	Score        int64     `json:"score"`
	SaleMU       int64     `json:"sale_mu,omitempty"`
	NormalTarget int       `json:"normal_target"`
	Reserve      int       `json:"reserve"`
	Failover     bool      `json:"failover"`
	ScopeActive  int       `json:"scope_active"`
	ScopeLimit   int       `json:"scope_limit"`
}

type Option struct {
	Candidate
	Adapter       string
	ScopeActive   int   `json:"scope_active"`
	ScopeLimit    int   `json:"scope_limit"`
	ReserveMax    int   `json:"reserve_max"`
	Failover      bool  `json:"failover"`
	SaleMU        int64 `json:"sale_mu"`
	Alias         string
	Keys, Due     int
	History       *Forecast `json:"forecast"`
	Scope         string
	Credential    string
	Version       string
	Active, Limit int
	ServiceMS     int64 `json:"service_ms"`
	SuccessPct    int   `json:"success_pct"`
}

// Rank computes a soft ceiling first. A shrinking target never cancels a
// previously admitted job. Missing snapshots cannot authorize a dispatch.
func Rank(policy string, options []Option, windows map[Source]Window) []Option {
	if policy != "cost" && policy != "speed" && policy != "balanced" {
		return nil
	}
	available := make([]Option, 0, len(options))
	var price, eta int64
	var adapter string
	mixed := false
	for _, o := range options {
		w, ok := windows[Source{o.Scope, o.Credential}]
		if !ok || w.CooldownMS > 0 || o.Cost <= 0 || o.Active < 0 || o.ServiceMS < 1 {
			continue
		}
		target, d := Capacity(o.Limit, o.Active, o.ServiceMS, o.SuccessPct, w)
		if o.History != nil {
			target, d = Inflight(o.Limit, o.Active, o.Due, o.Keys, *o.History, w)
		}
		normal := target
		target, spare := o.guardedLimit(normal, w)
		if o.Active >= target {
			continue
		}
		o.Metrics = &Metrics{NormalTarget: normal, Reserve: spare, Failover: o.Failover, ScopeActive: o.ScopeActive, ScopeLimit: o.ScopeLimit, Alias: o.Alias, Due: o.Due, Keys: o.Keys, History: o.History, Policy: policy, Active: o.Active, Limit: o.Limit, Target: target,
			Remaining: w.Remaining, WaitMS: w.WaitMS, RefillMS: w.RefillMS,
			ServiceMS: o.ServiceMS, SuccessPct: o.SuccessPct, ETA: d}
		if len(available) == 0 {
			price, eta = o.Cost, d
			adapter = o.Adapter
		}
		price, eta = min(price, o.Cost), min(eta, d)
		mixed = mixed || adapter != o.Adapter
		available = append(available, o)
	}
	for _, o := range available {
		m := o.Metrics
		if mixed {
			m.SaleMU = o.SaleMU
		}
		switch policy {
		case "cost":
			m.Score = o.Cost
		case "speed":
			m.Score = m.ETA
		case "balanced":
			// With independently denominated tariffs, relative-to-cheapest
			// alone can swamp even a several-fold improvement in ETA. Compare
			// the sale fraction spent with the fraction of latency avoidable.
			if mixed && o.SaleMU > 0 {
				m.Score = relative(o.Cost, o.SaleMU) + relative(m.ETA-eta, m.ETA)
			} else {
				m.Score = relative(o.Cost, price) + relative(m.ETA, eta)
			}
		}
	}
	slices.SortFunc(available, func(a, b Option) int {
		return cmp.Or(cmp.Compare(a.Metrics.Score, b.Metrics.Score), cmp.Compare(a.Cost, b.Cost),
			cmp.Compare(a.Metrics.ETA, b.Metrics.ETA), cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.Site, b.Site), cmp.Compare(a.Active, b.Active), cmp.Compare(a.Alias, b.Alias), cmp.Compare(a.Version, b.Version))
	})
	return available
}

// Avoid multiplying a bigint monetary amount in int64. Cap each component
// below half the signed range even for an extreme, but valid, price ratio.
func relative(n, base int64) int64 {
	x := new(big.Int).Mul(big.NewInt(n), big.NewInt(10000))
	x.Quo(x, big.NewInt(base))
	if x.BitLen() > 62 {
		return 1<<62 - 1
	}
	return x.Int64()
}
