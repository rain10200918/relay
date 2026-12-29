// Command capramp drives an isolated loopback Relay API at a fixed offered rate.
// A run is one stage. The private cache makes stages independent of SQL access.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type options struct {
	lab, ports, out, prefix, cache, model, faults         string
	duration, timeout, maxLag                             time.Duration
	workers, limit, orders, wall, seconds, tenants, heavy int
	queryBurst                                            int
	seed                                                  uint64
	create, query, cancel                                 float64
	active                                                bool
}

func parse() options {
	var o options
	flag.StringVar(&o.lab, "lab", "", "isolated lab.json with tenant keys")
	flag.StringVar(&o.ports, "ports", "12610", "comma-separated loopback API ports")
	flag.StringVar(&o.out, "out", "", "new stage directory for metrics")
	flag.StringVar(&o.cache, "cache", "", "private JSON task cache shared between stages (default OUT/cache.json)")
	flag.StringVar(&o.prefix, "prefix", "", "unique nonsecret idempotency prefix for create stages")
	flag.StringVar(&o.model, "model", "seedance-2.6", "seedance-2.6, seedance-2.5, happywan, or mixed")
	flag.StringVar(&o.faults, "faults", "off", "off, mixed, sparse, soak (one lost receipt), or one local fault tag")
	flag.DurationVar(&o.duration, "duration", 10*time.Second, "offered interval, excluding drain")
	flag.DurationVar(&o.timeout, "timeout", 10*time.Second, "per-request timeout")
	flag.DurationVar(&o.maxLag, "max-lag", 0, "bounded paced catch-up deadline per offer, 1ms..10s (0 preserves strict 100ms drop mode)")
	flag.Float64Var(&o.create, "create", 0, "POST /v1/videos requests per second")
	flag.Float64Var(&o.query, "query", 0, "GET /v1/tasks/:id requests per second")
	flag.IntVar(&o.queryBurst, "query-burst", 1, "GET catch-up bucket size 1..4 (1 legacy pacing, 2..4 require -max-lag)")
	flag.Float64Var(&o.cancel, "cancel", 0, "cancel requests per second, one sweep only")
	flag.IntVar(&o.workers, "workers", 256, "upper bound on simultaneous HTTP requests")
	flag.IntVar(&o.limit, "limit", 0, "cap on active, ambiguous and pending orders (0 unlimited)")
	flag.IntVar(&o.orders, "orders", 0, "maximum scheduled creates (0 unlimited)")
	flag.IntVar(&o.wall, "wall", 0, "0 no wall tag, -1 seeded distribution, or 30..600")
	flag.IntVar(&o.seconds, "seconds", 15, "video duration, 0 rotates 15,20,25,30")
	flag.IntVar(&o.tenants, "tenants", 0, "use the first N tenants for creates (0 all)")
	flag.IntVar(&o.heavy, "heavy", 0, "tenant zero gets this percent of offered creates, 0 for round robin")
	flag.Uint64Var(&o.seed, "seed", 71, "fixture seed")
	flag.BoolVar(&o.active, "active", false, "prefer nonterminal IDs for reads")
	flag.Parse()
	return o
}

var prefixRE = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,80}$`)
var models = []string{"seedance-2.6", "seedance-2.5", "happywan"}

func (o options) validate() ([]string, error) {
	var targets []string
	for _, s := range strings.Split(o.ports, ",") {
		p, err := strconv.Atoi(s)
		if err != nil || p < 1024 || p > 65535 || strconv.Itoa(p) != s {
			return nil, errors.New("invalid local API port")
		}
		targets = append(targets, "http://127.0.0.1:"+s)
	}
	for _, rate := range []float64{o.create, o.query, o.cancel} {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 20000 {
			return nil, errors.New("invalid rate")
		}
	}
	if o.create+o.query+o.cancel == 0 || o.cancel > 0 && (o.create > 0 || o.query > 0) {
		return nil, errors.New("choose create and/or query, or cancel alone")
	}
	if o.duration <= 0 || o.duration > 48*time.Hour || o.timeout <= 0 || o.timeout > 5*time.Minute || o.workers < 1 || o.workers > 8192 || o.limit < 0 || o.orders < 0 || o.tenants < 0 || o.heavy < 0 || o.heavy > 100 {
		return nil, errors.New("invalid duration, timeout, count, or skew")
	}
	if o.maxLag != 0 && (o.maxLag < time.Millisecond || o.maxLag > 10*time.Second || o.maxLag%time.Microsecond != 0) {
		return nil, errors.New("max-lag must be zero or 1ms..10s in whole microseconds")
	}
	if o.queryBurst < 1 || o.queryBurst > 4 || o.queryBurst > 1 && o.maxLag == 0 {
		return nil, errors.New("query-burst must be 1..4 and requires positive max-lag above 1")
	}
	if o.out == "" || o.lab == "" || (o.create > 0 || o.prefix != "") && !prefixRE.MatchString(o.prefix) {
		return nil, errors.New("provide -out, -lab and a fresh -prefix for creates")
	}
	if o.wall != -1 && o.wall != 0 && (o.wall < 30 || o.wall > 600) || o.seconds < 0 || o.seconds > 30 {
		return nil, errors.New("invalid duration or wall time")
	}
	switch o.model {
	case "mixed", "seedance-2.6", "seedance-2.5", "happywan":
	default:
		return nil, errors.New("invalid model")
	}
	switch o.faults {
	case "off", "mixed", "sparse", "soak", "429", "fail", "timeout", "stc-reject", "pok-reject", "202", "submit429", "reject", "refund", "both":
	default:
		return nil, errors.New("invalid fault mode")
	}
	return targets, nil
}

type tenant struct{ Name, Key string }
type lab struct{ Tenants []tenant }

func getTenants(path string) ([]tenant, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l lab
	if json.Unmarshal(raw, &l) != nil || len(l.Tenants) == 0 {
		return nil, errors.New("missing lab tenants")
	}
	names, keys := map[string]bool{}, map[string]bool{}
	for _, t := range l.Tenants {
		if t.Name == "" || t.Key == "" || names[t.Name] || keys[t.Key] {
			return nil, errors.New("missing or repeated tenant name or token")
		}
		names[t.Name], keys[t.Key] = true, true
	}
	return l.Tenants, nil
}

func run(ctx context.Context, o options) error {
	targets, err := o.validate()
	if err != nil {
		return err
	}
	tenants, err := getTenants(o.lab)
	if err != nil {
		return err
	}
	if o.tenants == 0 {
		o.tenants = len(tenants)
	}
	if o.tenants > len(tenants) || o.heavy > 0 && o.tenants < 2 {
		return errors.New("invalid tenant subset")
	}
	if o.cache == "" {
		o.cache = filepath.Join(o.out, "cache.json")
	}
	state, err := loadCache(o.cache, tenants)
	if err != nil {
		return err
	}
	if o.create > 0 && state.Prefixes[o.prefix] {
		return errors.New("prefix already attempted in this cache, reconcile instead of resubmitting")
	}
	if o.create == 0 && len(state.Tasks) == 0 {
		return errors.New("query or cancel requires cached task IDs")
	}
	client := makeClient(o, targets, tenants)
	defer client.http.CloseIdleConnections()
	if err := client.preflight(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(o.out), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(o.out, 0700); err != nil {
		return fmt.Errorf("require a new -out directory: %w", err)
	}
	if o.create > 0 {
		state.Prefixes[o.prefix] = true
	}
	if err := writeJSON(o.cache, state); err != nil {
		return err
	}
	log, err := newRecorder(o.out)
	if err != nil {
		return err
	}
	summary := exercise(ctx, o, state, client, log)
	if err := errors.Join(log.close(), writeJSON(o.cache, state), writeJSON(filepath.Join(o.out, "summary.json"), summary)); err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(summary); err != nil {
		return err
	}
	return ctx.Err()
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(ctx, parse()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
