package main

import (
	"fmt"
	"math/rand/v2"
)

const tenants = 8
const seed = 20261223

// All amounts are integer milli-yuan. 100 beans = ¥1.
var tariffs = [4]struct{ perSecond, flat int }{{35, 550}, {32, 620}, {41, 500}, {38, 570}}

type request struct {
	Tenant, Sequence, Model, Length, Runtime int
	Failed, Throttle                         bool
}

func workload(scope, count int) []request {
	rng := rand.New(rand.NewPCG(seed, uint64(scope+1)))
	orders := make([]request, count)
	for i := range orders {
		r := request{Tenant: i % tenants, Sequence: i / tenants, Length: 5, Failed: i%37 == 11, Throttle: i%137 == 5}
		if rng.IntN(2) == 1 {
			r.Length = 16
		}
		if rng.IntN(10) < 6 {
			r.Runtime = 30 + rng.IntN(91)
		} else {
			r.Model = 1
			r.Runtime = 121 + rng.IntN(480)
		}
		if i == 0 {
			r.Model = 0
			r.Runtime = 30
		}
		if i == 1 {
			r.Model = 1
			r.Runtime = 600
		}
		orders[i] = r
	}
	return orders
}

type job struct {
	request
	id, created, sent, key, next, last, polls int
	terminal                                  bool
}

func must(ok bool, what string) {
	if !ok {
		panic("longrun invariant: " + what)
	}
}

type wallet struct {
	ID        string `json:"id"`
	Open      int    `json:"opening"`
	Available int    `json:"available"`
	Held      int    `json:"held"`
	Paid      int    `json:"paid"`
	Released  int    `json:"released"`
}

func (w *wallet) apply(value int, reserve, success bool) {
	if reserve {
		w.Available -= value
		w.Held += value
	} else {
		w.Held -= value
		if success {
			w.Paid += value
		} else {
			w.Available += value
			w.Released += value
		}
	}
	must(w.Available >= 0 && w.Held >= 0 && w.Available+w.Held+w.Paid == w.Open, "wallet "+w.ID)
}

type books struct {
	wallets                        []wallet
	pools                          [4][2]int
	expectedPaid, expectedReleased []int
}

func newBooks(scopes int) *books {
	b := &books{}
	add := func(id string, start int) int {
		b.wallets = append(b.wallets, wallet{ID: id, Open: start, Available: start})
		return len(b.wallets) - 1
	}
	for i := range tenants {
		add(fmt.Sprintf("tenant-%02d", i+1), 5000000)
	}
	for i := range scopes {
		if i%2 == 0 {
			p := add(fmt.Sprintf("STC-%02d-shared", i+1), 1000000)
			b.pools[i] = [2]int{p, p}
		} else {
			for k := range 2 {
				b.pools[i][k] = add(fmt.Sprintf("STC-%02d-key-%d", i+1, k+1), 1000000)
			}
		}
	}
	b.expectedPaid = make([]int, len(b.wallets))
	b.expectedReleased = make([]int, len(b.wallets))
	return b
}

func price(scope, length int) (int, bool) {
	t := tariffs[scope]
	return min(length*t.perSecond, t.flat), length*t.perSecond <= t.flat
}

// Rebuild obligations from the input sample and the immutable routing record,
// independent of the incremental freeze/settle/release lifecycle.
func (b *books) audit(scope int, jobs []*job) {
	for _, j := range jobs {
		must(j != nil && j.terminal && j.polls > 0, "missing terminal result")
		want := b.expectedPaid
		if j.Failed {
			want = b.expectedReleased
		}
		want[j.Tenant] += j.Length * 500
		t := tariffs[scope]
		amount := t.flat
		if j.Length*t.perSecond < amount {
			amount = j.Length * t.perSecond
		}
		want[b.pools[scope][j.key]] += amount
	}
}

func (b *books) reconcile(out *result) {
	out.Wallets = b.wallets
	for i, w := range b.wallets {
		must(w.Paid == b.expectedPaid[i] && w.Released == b.expectedReleased[i] && w.Held == 0 && w.Open-w.Available == w.Paid, "reconciliation "+w.ID)
		if i < tenants {
			out.Sales += w.Paid
		} else {
			out.Cost += w.Paid
		}
	}
	out.Reconciled = true
}
