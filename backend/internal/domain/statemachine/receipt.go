// Package statemachine translates provider facts into durable task transitions.
// Database procedures additionally validate the attempt, lease and prior state.
package statemachine

import (
	"math"
	"time"

	"relay/internal/provider"
)

func Submitted(r provider.Result, err error) provider.Result {
	// A transport failure is never evidence of rejection, even on HTTP 429.
	switch {
	case err != nil || r.Status == "" || r.Code == "RATE_LIMITED":
		r.Status = "unknown"
	case r.Status == "refunded":
		// The create protocol only accepts failed as its refund terminal.
		r.Status = "failed"
	case (r.Status == "running" || r.Status == "accepted") && r.ID == "":
		r.Status = "unknown"
	case r.Status == "succeeded" && r.URL == "":
		r.Status = "unknown"
	}
	return r
}

// RetryDelay cannot wrap to a short or negative duration, even when an
// adapter passes an oversized number of seconds. Missing delays use 1s.
func RetryDelay(seconds int) time.Duration {
	return time.Duration(max(1, min(int64(seconds), int64(math.MaxInt64/time.Second)))) * time.Second
}

func NeedsPoll(status string) bool {
	return status == "unknown" || status == "accepted" || status == "running"
}

type Observation struct {
	Result provider.Result
	Wait   time.Duration
}

// Deferred consumes no external polling budget and must not be counted as a
// supplier response. Redis unavailability is handled by the same safe path.
func Deferred(id string, wait time.Duration) Observation {
	return Observation{
		Result: provider.Result{ID: id, Status: "defer"},
		Wait:   max(100*time.Millisecond, wait),
	}
}

func Polled(id string, r provider.Result, err error) Observation {
	var delay time.Duration
	switch {
	case err != nil || r.Status == "" || r.Status == "succeeded" && r.URL == "":
		r.Status = "transient"
	case r.Status == "throttled":
		r.Status = "limited"
		delay = RetryDelay(r.RetryAfter)
	case r.Code == "UNAUTHORIZED":
		r.Status = "invalid_key"
	case r.Code == "NOT_FOUND":
		r.Status = "missing"
	case r.ID != id:
		// A mismatched receipt must not settle or deliver another task.
		r = provider.Result{Status: "transient", ID: id, Code: "TASK_MISMATCH"}
	}
	return Observation{Result: r, Wait: delay}
}

// MockInvoice is exclusively the local fixture's cumulative invoice policy.
// A live provider's price estimate cannot confirm the supplier bill.
func MockInvoice(r provider.Result) (debit, refund string, ok bool) {
	switch r.Status {
	case "failed", "rejected":
		return "0", "0", true
	case "succeeded":
		return r.Beans, "0", r.Beans != ""
	case "refunded":
		return r.Beans, r.Beans, r.Beans != ""
	default:
		return "", "", false
	}
}
