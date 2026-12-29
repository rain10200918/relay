package main

import (
	"slices"
)

type latency struct {
	N      int     `json:"n"`
	Mean   float64 `json:"mean_s"`
	Median float64 `json:"p50_s"`
	P95    float64 `json:"p95_s"`
	P99    float64 `json:"p99_s"`
	Max    float64 `json:"max_s"`
}

func describe(data []int) latency {
	if len(data) == 0 {
		return latency{}
	}
	slices.Sort(data)
	var sum int64
	for _, x := range data {
		sum += int64(x)
	}
	p := func(n int) float64 { return float64(data[(n*len(data)-1)/100]) / second }
	return latency{len(data), float64(sum) / float64(len(data)*second), p(50), p(95), p(99), p(100)}
}

type result struct {
	Records           []record `json:"records,omitempty"`
	Elapsed           int      `json:"elapsed_ms"`
	Accepted          int      `json:"accepted"`
	Delivered         int      `json:"delivered"`
	BySite            [2]int   `json:"delivered_by_site"`
	Failed            int      `json:"failed"`
	Expired           int      `json:"expired"`
	Rejected          int      `json:"refused_attempts"`
	Switches          [2]int   `json:"successful_switches_by_origin"`
	Failover          latency  `json:"switch"`
	Wait              latency  `json:"acceptance_wait"`
	Delivery          latency  `json:"delivery"`
	Throughput        float64  `json:"delivered_per_minute"`
	Polls             int      `json:"polls"`
	Limited           int      `json:"http_429"`
	PeakActive        [2]int   `json:"peak_active"`
	PeakQuota         [3]int   `json:"poll_peak_account_min_key_min_key_sec"`
	DuplicatePosts    int      `json:"duplicate_posts_ignored"`
	DuplicateReceipts int      `json:"duplicate_receipts_ignored"`
	Sales             int64    `json:"charged_mu"`
	Released          int64    `json:"released_mu"`
	Purchase          int64    `json:"purchase_mu"`
	Reconciled        bool     `json:"reconciled"`
	wait, delivery    []int
	switched          map[int]int
}

func (f *fleet) audit() {
	var tenant [tenants]wallet
	var sites [2]wallet
	r := &f.stats
	r.Failed = len(f.jobs) - r.Delivered
	must(r.DuplicatePosts == len(f.jobs) && r.DuplicateReceipts == len(f.jobs), "idempotency")
	must(len(r.switched) == r.Switches[0]+r.Switches[1], "switch mismatch")
	for _, j := range f.jobs {
		must(j.terminal && j.attempts <= 2, "dangling order")
		must(j.expired || j.success == (!j.Failed && !(j.Refuse[0] && j.Refuse[1])), "missing result")
		must(!j.success || (j.accepted && j.polls > 0 && j.lastPoll-j.sent >= j.RuntimeS*second), "premature delivery")
		t := &tenant[j.customer()]
		if j.success {
			t.spent += int64(j.Duration) * 500000
		} else {
			t.released += int64(j.Duration) * 500000
		}
		must(len(j.bills) == j.attempts, "missing or duplicate supplier bill")
		for index, a := range j.bills {
			must(a.paid == (j.success && index == j.attempts-1), "paid rejected or failed attempt")
			must(index == 0 || j.bills[index-1].site != a.site, "repeated same-site submit")
			amount := invoice(a.code, j.Duration)
			if a.paid {
				sites[a.site].spent += amount
			} else {
				sites[a.site].released += amount
			}
		}
	}
	for i, t := range tenant {
		must(f.customers[i] == t, "tenant wallet drift")
		r.Sales += t.spent
		r.Released += t.released
	}
	for i, w := range sites {
		must(f.suppliers[i] == w && f.activeScope[i] == 0, "shared funding mismatch")
		r.Purchase += w.spent
		r.PeakQuota[0] = max(r.PeakQuota[0], f.budget.account[i].peak)
	}
	for k := range sources {
		must(f.activeKey[k] == 0, "credential slots leaked")
		r.PeakQuota[1] = max(r.PeakQuota[1], f.budget.minute[k].peak)
		r.PeakQuota[2] = max(r.PeakQuota[2], f.budget.second[k].peak)
	}
	var delays []int
	for _, ms := range r.switched {
		delays = append(delays, ms)
	}
	r.Failover = describe(delays)
	r.Wait = describe(r.wait)
	r.Delivery = describe(r.delivery)
	r.Throughput = float64(r.Delivered*minute) / float64(r.Elapsed)
	r.Reconciled = true
}

type pair struct {
	Policy        string  `json:"policy"`
	Before        result  `json:"before"`
	After         result  `json:"after"`
	MatchedBefore latency `json:"matched_switch_before"`
	MatchedAfter  latency `json:"matched_switch_after"`
}

func compare(in []order, policy string) pair {
	return paired(policy, simulate(in, policy, true), simulate(in, policy, false))
}
func paired(policy string, a1, b1 result) pair {
	p := pair{Policy: policy, Before: a1, After: b1}
	var a, b []int
	for id, ms := range p.Before.switched {
		if newer, ok := p.After.switched[id]; ok {
			a = append(a, ms)
			b = append(b, newer)
		}
	}
	p.MatchedBefore, p.MatchedAfter = describe(a), describe(b)
	return p
}
