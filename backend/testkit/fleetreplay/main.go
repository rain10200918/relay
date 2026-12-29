// Command fleetreplay compares the frozen v25 routing code to the deployed
// package using a shared synthetic event stream. No database or network I/O.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

type round struct {
	Input            []order        `json:"orders,omitempty"`
	Faults           []interruption `json:"faults,omitempty"`
	Seed             uint64         `json:"seed"`
	InputDigest      string         `json:"workload_sha256"`
	Orders           int            `json:"orders_per_policy"`
	InjectionSeconds int            `json:"last_arrival_s"`
	Strategies       []pair         `json:"strategies"`
}
type report struct {
	Mode        string    `json:"mode"`
	Description string    `json:"description"`
	Sites       [2]string `json:"sites"`
	Tenants     int       `json:"tenants"`
	Rounds      []round   `json:"rounds"`
}

func run(seed uint64, count int) round {
	in := workload(seed, count)
	raw, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	r := round{Seed: seed, InputDigest: fmt.Sprintf("%x", sha256.Sum256(raw)), Orders: count, InjectionSeconds: in[len(in)-1].CreatedMS / second}
	for _, policy := range []string{"cost", "speed", "balanced"} {
		r.Strategies = append(r.Strategies, compare(in, policy))
	}
	return r
}

func main() {
	seed := flag.Int("seed-start", 1, "first PCG stream, positive")
	rounds := flag.Int("rounds", 3, "number of deterministic fixtures")
	count := flag.Int("orders", 720, "orders per fixture")
	mode := flag.String("compare", "legacy", "legacy (migration 25), serial (serial-release task faults), clock (same inputs, wall-clock faults)")
	flag.Parse()
	if *mode != "legacy" && *mode != "serial" && *mode != "clock" {
		panic("invalid comparison mode")
	}
	if *seed < 1 || *seed > 1_000_000 {
		panic("seed-start must be 1..1000000")
	}
	if *rounds < 1 || *rounds > 100 || *count < 40 || *count > 4096 {
		panic("rounds must be 1..100, orders 40..4096")
	}
	out := report{Mode: "virtual_time_policy_replay", Description: "Projected throughput through drain. Terminal poll marks delivery. No network, DB, Redis, workers or object transfer. Replayed poll windows and in-memory wallets. Model-specific synthetic 30-600s generation times shared across sites.", Sites: [2]string{"STC-01", "POK-02"}, Tenants: tenants}
	for i := range *rounds {
		if *mode == "legacy" {
			out.Rounds = append(out.Rounds, run(uint64(i+*seed), *count))
		} else {
			out.Mode = "serial_calibration_" + *mode
			out.Rounds = append(out.Rounds, trial(uint64(i+*seed), *count, *mode == "clock"))
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		panic(err)
	}
}
