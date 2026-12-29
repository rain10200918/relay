package main

import (
	"math/rand/v2"
)

const (
	tenants       = 8
	star          = 0
	pok           = 1
	second        = 1000
	minute        = 60 * second
	capacity      = 96
	queueDeadline = 15 * minute
)

type order struct {
	Index, Model, Duration, CreatedMS, RuntimeS int
	Refuse                                      [2]bool
	Failed, Limited                             bool
}

func (o order) customer() int { return o.Index % tenants }
func (o order) price() int64  { return int64(o.Duration) * 500_000 }

// Fixed open-loop arrivals. Both simulators use the same hidden service time
// for one request. In particular, routing cannot change the input stream.
func workload(seed uint64, count int) []order {
	rng := rand.New(rand.NewPCG(20261224, seed))
	in := make([]order, count)
	for i := range in {
		m := rng.IntN(3)
		base := []int{50, 75, 30}[m]
		runtime := base + rng.IntN([]int{136, 146, 71}[m])
		if rng.IntN(10) == 0 {
			runtime = 300 + rng.IntN(301)
		}
		if i == 0 {
			runtime = 30
		}
		if i == 1 {
			runtime = 600
		}
		o := order{Index: i, Model: m, Duration: 15 + 5*rng.IntN(4), CreatedMS: max(0, i/tenants-3) * 40 * second, RuntimeS: runtime}
		// Single-site failures only trigger if routing actually chooses that site.
		// A double refusal must release every hold. Never retry after acceptance.
		switch i % 37 {
		case 3, 17, 27:
			o.Refuse[star] = true
		case 6, 14, 19:
			o.Refuse[pok] = true
		case 11:
			o.Failed = true
		case 25:
			o.Limited = true
		case 33:
			o.Refuse = [2]bool{true, true}
		}
		in[i] = o
	}
	return in
}

// The mock stations quote in whole points and hundredths of a bean. Reconcile
// the debits independently of the micro-yuan values used in route ranking.
type tariff struct {
	model, site int
	code        string
	unitMU      int64
	timed       bool
}

var contracts = []tariff{
	{0, star, "SEEDANCE_26_V3", 550_000, false},
	{0, star, "SEEDANCE_26_SECONDS", 35_000, true},
	{1, star, "SEEDANCE_25_PER_SECOND", 39_600, true},
	{2, star, "WAN_HAPPYWAN_45_PRIME", 400_000, false},
	{2, star, "WAN_HAPPYWAN_SECONDS", 20_000, true},
	{0, pok, "KOKO-seedance-2.6", 6_000_000, false},
	{1, pok, "KOKO-seedance-2.5-full", 5_300_000, false},
	{2, pok, "KOKO-happywan-FLQZ-720p", 5_500_000, false},
}

func (t tariff) quote(seconds int) int64 {
	if t.timed {
		return t.unitMU * int64(seconds)
	}
	return t.unitMU
}
func invoice(code string, seconds int) int64 {
	n := int64(seconds)
	switch code {
	case "SEEDANCE_26_V3":
		return 5500 * 100
	case "SEEDANCE_26_SECONDS":
		return 350 * n * 100
	case "SEEDANCE_25_PER_SECOND":
		return 396 * n * 100
	case "WAN_HAPPYWAN_45_PRIME":
		return 4000 * 100
	case "WAN_HAPPYWAN_SECONDS":
		return 200 * n * 100
	case "KOKO-seedance-2.6":
		return 60 * 100_000
	case "KOKO-seedance-2.5-full":
		return 53 * 100_000
	case "KOKO-happywan-FLQZ-720p":
		return 55 * 100_000
	}
	panic("unrecognized supplier contract")
}

type bill struct {
	code string
	site int
	paid bool
}
type entry struct {
	bills []bill
	order
	originalSite, rejectedAt                           int
	attempts                                           int
	key, sent, nextDispatch, nextPoll, lastPoll, polls int
	contract                                           tariff
	accepted, terminal, expired, success               bool
}
type wallet struct{ held, spent, released int64 }

func (w *wallet) freeze(amount int64) {
	w.held += amount
	must(amount > 0 && w.held+w.spent <= 10_000_000_000, "wallet budget")
}
func (w *wallet) post(amount int64, paid bool) {
	w.held -= amount
	must(w.held >= 0, "negative hold")
	if paid {
		w.spent += amount
	} else {
		w.released += amount
	}
}
func must(ok bool, msg string) {
	if !ok {
		panic("fleet replay: " + msg)
	}
}
