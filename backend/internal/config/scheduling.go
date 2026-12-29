package config

import (
	"errors"
	"os"
	"strconv"
)

const DefaultDispatchPolicy = "cost"

// SingleAdaptive preserves the standalone fixture's fast polling when no
// scheduling settings are present. Its legacy SQL also orders by cost first.
func SingleAdaptive() bool {
	return os.Getenv("RELAY_DISPATCH_POLICY") != "" || os.Getenv("RELAY_MAX_INFLIGHT") != ""
}

// SingleSchedule returns the effective policy, independent of polling mode.
func SingleSchedule() (string, int, error) {
	policy := os.Getenv("RELAY_DISPATCH_POLICY")
	raw := os.Getenv("RELAY_MAX_INFLIGHT")
	if policy == "" {
		policy = DefaultDispatchPolicy
	}
	switch policy {
	case "balanced", "cost", "speed":
	default:
		return "", 0, errors.New("unknown RELAY_DISPATCH_POLICY")
	}
	if raw == "" {
		return policy, 0, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 10000 {
		return "", 0, errors.New("RELAY_MAX_INFLIGHT must be 1..10000")
	}
	return policy, limit, nil
}
