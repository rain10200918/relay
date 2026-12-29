package scheduling

import (
	"cmp"
	"math/big"
	"slices"
)

// Metrics contains only non-secret evidence necessary to replay a decision.
type Metrics struct {
	Alias            string    `json:"alias,omitempty"`
	Due              int       `json:"due,omitempty"`
	Keys             int       `json:"keys,omitempty"`
	History          *Forecast `json:"forecast,omitempty"`
	Policy           string    `json:"policy"`
	Active           int       `json:"active"`
	Limit            int       `json:"limit"`
	Target           int       `json:"target"`
	Remaining        int       `json:"remaining"`
	WaitMS           int64     `json:"wait_ms"`
	RefillMS         int64     `json:"refill_ms"`
	ServiceMS        int64     `json:"service_ms"`
	SuccessPct       int       `json:"success_pct"`
	ETA              int64     `json:"eta_ms"`
	Score            int64     `json:"score"`
	SaleMU           int64     `json:"sale_mu,omitempty"`
	NormalTarget     int       `json:"normal_target"`
	Reserve          int       `json:"reserve"`
	Failover         bool      `json:"failover"`
	RejectedAdapter  string    `json:"rejected_adapter,omitempty"`
	ScopeActive      int       `json:"scope_active"`
	ScopeLimit       int       `json:"scope_limit"`
	QueueMS          int64     `json:"queue_ms,omitempty"`
	DeadlineMS       int64     `json:"deadline_ms,omitempty"`
	Flow             bool      `json:"flow,omitempty"`
	Cheaper          bool      `json:"cheaper,omitempty"`
	AdmissionVersion int       `json:"admission_version,omitempty"`
	BlockedPrice     int64     `json:"blocked_price_mu,omitempty"`
	SpillLimit       int       `json:"spill_limit,omitempty"`
	ShortReserve     bool      `json:"short_reserve,omitempty"`
	PollReserve      int       `json:"poll_reserve,omitempty"`
	DeliveryMS       int64     `json:"delivery_ms,omitempty"`
}

type Option struct {
	Candidate
	Adapter         string
	RejectedAdapter string `json:"rejected_adapter"`
	RecentRejects   int    `json:"recent_rejects"`
	PendingRetries  int    `json:"pending_retries"`
	DeliveryMS      int64  `json:"delivery_ms"`
	QueueMS         int64  `json:"queue_ms"`
	DeadlineMS      int64  `json:"deadline_ms"`
	ScopeActive     int    `json:"scope_active"`
	ScopeLimit      int    `json:"scope_limit"`
	ReserveMax      int    `json:"reserve_max"`
	Failover        bool   `json:"failover"`
	SaleMU          int64  `json:"sale_mu"`
	Alias           string
	Keys, Due       int
	FreshDue        bool      `json:"fresh_due"`
	History         *Forecast `json:"forecast"`
	Scope           string
	Credential      string
	Version         string
	Active, Limit   int
	ServiceMS       int64 `json:"service_ms"`
	SuccessPct      int   `json:"success_pct"`
}

// Rank computes a soft ceiling first. A shrinking target never cancels a
// previously admitted job. Missing snapshots cannot authorize a dispatch.
func Rank(policy string, options []Option, windows map[Source]Window) []Option {
	if policy != "cost" && policy != "speed" && policy != "balanced" {
		return nil
	}
	available := make([]Option, 0, len(options))
	var price, eta int64
	var near, busy blockedOffers
	bursts, waiting := false, 0
	// Compare the best price of each healthy provider, never two tariffs
	// of the same account. Avoid a quadratic scan over many credentials.
	offers := make(map[string]int64)
	for _, o := range options {
		w, ok := windows[Source{o.Scope, o.Credential}]
		if !ok || w.CooldownMS > 0 || o.Cost < 1 || o.Adapter == "" || !o.flowEnabled() {
			continue
		}
		if o.calibrated() && !o.Failover && o.ReserveMax > 0 && o.RecentRejects >= 2 {
			bursts = true
			waiting = max(waiting, o.PendingRetries)
		}
		if v := offers[o.Adapter]; v == 0 || o.Cost < v {
			offers[o.Adapter] = o.Cost
		}
	}
	var highest int64
	for _, cost := range offers {
		highest = max(highest, cost)
	}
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
		cheaper := len(offers) > 1 && o.Cost <= highest/2
		normal := o.flowTarget(target, w, cheaper)
		normal, reservedPolls := o.pollPlan(normal, w)
		target, spare, short := o.guardedLimit(normal, w)
		if o.Active >= target {
			if cheaper && o.flowEnabled() && !o.Failover && o.Active < o.Limit && o.ScopeActive < o.ScopeLimit &&
				w.WaitMS <= 1000 && w.Remaining >= 7 && target > 0 {
				if o.Due == 0 && o.Active-target <= 1 {
					near.record(o.Adapter, o.Cost)
				}
				// One or more probes reaching their due time can collapse the
				// soft target for a few milliseconds. Keep the price reference
				// separate from dispatch capacity during that transient dip.
				if o.Due <= 1 && o.Active-target <= 3 ||
					policy == "cost" && o.transientPressure(w) {
					busy.record(o.Adapter, o.Cost)
				}
			}
			continue
		}
		o.Metrics = &Metrics{QueueMS: o.QueueMS, DeadlineMS: o.DeadlineMS, Flow: o.flowEnabled(), Cheaper: cheaper, NormalTarget: normal, Reserve: spare, Failover: o.Failover, ScopeActive: o.ScopeActive, ScopeLimit: o.ScopeLimit, Alias: o.Alias, Due: o.Due, Keys: o.Keys, History: o.History, Policy: policy, Active: o.Active, Limit: o.Limit, Target: target,
			Remaining: w.Remaining, WaitMS: w.WaitMS, RefillMS: w.RefillMS,
			ServiceMS: o.ServiceMS, SuccessPct: o.SuccessPct, ETA: d}
		if o.flowEnabled() {
			o.Metrics.AdmissionVersion = 2
		}
		if o.calibrated() {
			d = o.tailETA(d)
			o.Metrics.ETA = d
			o.Metrics.AdmissionVersion = 3
			o.Metrics.PollReserve = reservedPolls
			o.Metrics.DeliveryMS = o.DeliveryMS
		}
		if o.Failover {
			o.Metrics.RejectedAdapter = o.RejectedAdapter
		}
		o.Metrics.ShortReserve = short
		if len(available) == 0 {
			price, eta = o.Cost, d
			adapter = o.Adapter
		}
		price, eta = min(price, o.Cost), min(eta, d)
		mixed = mixed || adapter != o.Adapter
		available = append(available, o)
	}
	if bursts {
		available = avoidRefusalBurst(available, waiting)
	}
	// Only exclude a route over its delivery budget if an eligible
	// alternative is expected to finish within it.
	fits := slices.ContainsFunc(available, func(o Option) bool { return o.clearance() })
	// Only one retry is safe after a confirmed zero-cost refusal. A
	// different outlet of the same adapter can share the original outage.
	// Prefer an independent adapter only if one has passed all checks and
	// can still meet the deadline. Keep same-adapter outlets as fallback.
	diverse := slices.ContainsFunc(available, func(o Option) bool {
		return o.Failover && o.RejectedAdapter != "" && o.Adapter != o.RejectedAdapter && o.clearance()
	})
	if len(available) > 0 && (bursts || diverse || fits && slices.ContainsFunc(available, func(o Option) bool { return !o.clearance() })) {
		if fits {
			available = slices.DeleteFunc(available, func(o Option) bool {
				return !o.clearance() || (diverse && o.Failover && o.RejectedAdapter != "" && o.Adapter == o.RejectedAdapter)
			})
		}
		price, eta = available[0].Cost, available[0].Metrics.ETA
		adapter, mixed = available[0].Adapter, false
		for _, o := range available {
			price, eta = min(price, o.Cost), min(eta, o.Metrics.ETA)
			mixed = mixed || adapter != o.Adapter
		}
	}
	for _, o := range available {
		m := o.Metrics
		if mixed || o.calibrated() {
			m.SaleMU = o.SaleMU
		}
		if o.calibrated() && !fits {
			m.Score = m.ETA
			continue
		}
		switch policy {
		case "cost":
			m.Score = o.Cost
		case "speed":
			m.Score = m.ETA
			// At near-identical ETAs avoid a large premium. A material
			// latency gain still wins under the speed policy.
			if !o.calibrated() && mixed && m.Flow && o.Cost/2 >= price {
				if o.Cost/4 >= price {
					m.Score += min(int64(45000), eta/4)
				} else {
					m.Score += min(int64(30000), eta/8)
				}
			}
		case "balanced":
			// With independently denominated tariffs, relative-to-cheapest
			// alone can swamp even a several-fold improvement in ETA. Compare
			// the sale fraction spent with the fraction of latency avoidable.
			if o.calibrated() && o.SaleMU > 0 {
				m.Score = o.balancedScore(eta)
			} else if mixed && o.SaleMU > 0 {
				spend := relative(o.Cost, o.SaleMU)
				if m.Flow && o.Cost/2 >= price {
					// Spend an extra quarter of the sale fraction in the
					// score when a much cheaper adapter is also healthy.
					spend += spend / 4
				}
				m.Score = spend + relative(m.ETA-eta, m.ETA)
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
	// Check equally priced siblings before queueing. Do not pay still
	// more simply because the first premium credential hit its budget.
	for i, best := range available {
		if policy == "cost" && fits && best.Cost != price {
			break
		}
		if best.urgent() {
			return available[i:]
		}
		if deferPremium(policy, best, near.other(best.Adapter)) {
			continue
		}
		floor := busy.other(best.Adapter)
		if limit := spillLimit(policy, best, floor); limit > 0 {
			if best.Active >= limit {
				continue
			}
			best.Metrics.SpillLimit = limit
		}
		if floor > 0 && floor < best.Cost {
			best.Metrics.BlockedPrice = floor
		}
		return available[i:]
	}
	return nil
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
