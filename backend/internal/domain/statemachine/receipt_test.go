package statemachine

import (
	"context"
	"math"
	"testing"
	"time"

	"relay/internal/provider"
)

func TestCreateAmbiguity(t *testing.T) {
	rows := []struct {
		raw      provider.Result
		err      error
		state    string
		pollable bool
	}{
		{provider.Result{Status: "rejected"}, context.DeadlineExceeded, "unknown", true},
		{provider.Result{Status: "rejected", Code: "RATE_LIMITED", RetryAfter: 75}, nil, "unknown", true},
		{provider.Result{}, nil, "unknown", true},
		{provider.Result{Status: "accepted"}, nil, "unknown", true},
		{provider.Result{Status: "succeeded", ID: "x"}, nil, "unknown", true},
		{provider.Result{Status: "accepted", ID: "x"}, nil, "accepted", true},
		{provider.Result{Status: "running", ID: "x"}, nil, "running", true},
		{provider.Result{Status: "rejected"}, nil, "rejected", false},
		{provider.Result{Status: "refunded", ID: "x"}, nil, "failed", false},
	}
	for _, row := range rows {
		r := Submitted(row.raw, row.err)
		if r.ID != row.raw.ID || r.Status != row.state || NeedsPoll(r.Status) != row.pollable {
			t.Errorf("submit %+v => %+v", row.raw, r)
		}
	}
}

func TestHugeCooldownNeverWraps(t *testing.T) {
	if RetryDelay(math.MaxInt) < 1000000000*time.Second || RetryDelay(-1) != time.Second {
		t.Fatal("unsafe cooldown")
	}
}

func TestPollingDecisions(t *testing.T) {
	rows := []struct {
		raw     provider.Result
		err     error
		state   string
		seconds int
	}{
		{provider.Result{Status: "throttled", RetryAfter: 17}, nil, "limited", 17},
		{provider.Result{Status: "throttled"}, nil, "limited", 1},
		{provider.Result{Status: "unknown", Code: "UNAUTHORIZED"}, nil, "invalid_key", 0},
		{provider.Result{Status: "unknown", Code: "NOT_FOUND"}, nil, "missing", 0},
		{provider.Result{Status: "failed", ID: "old"}, nil, "transient", 0},
		{provider.Result{Status: "succeeded", ID: "x"}, nil, "transient", 0},
		{provider.Result{Status: "succeeded", ID: "x", URL: "artifact"}, context.Canceled, "transient", 0},
		{provider.Result{Status: "succeeded", ID: "x", URL: "artifact"}, nil, "succeeded", 0},
		{provider.Result{Status: "refunded", ID: "x"}, nil, "refunded", 0},
	}
	for _, row := range rows {
		obs := Polled("x", row.raw, row.err)
		if obs.Result.Status != row.state || obs.Wait != time.Duration(row.seconds)*time.Second {
			t.Errorf("poll %+v => %+v", row.raw, obs)
		}
	}
	if d := Deferred("x", 0); d.Wait != 100*time.Millisecond || d.Result.Status != "defer" || d.Result.ID != "x" {
		t.Errorf("bad deferral: %+v", d)
	}
}

func TestOnlyMockTerminalReceiptsCanSettlePurchases(t *testing.T) {
	rows := []struct {
		status, beans, debit, refund string
		confirmed                    bool
	}{
		{"running", "41.14", "", "", false},
		{"unknown", "41.14", "", "", false},
		{"failed", "", "0", "0", true},
		{"rejected", "5", "0", "0", true},
		{"refunded", "41.14", "41.14", "41.14", true},
		{"succeeded", "3.50", "3.50", "0", true},
		{"succeeded", "", "", "0", false},
	}
	for _, row := range rows {
		debit, refund, ok := MockInvoice(provider.Result{Status: row.status, Beans: row.beans})
		if ok != row.confirmed || debit != row.debit || refund != row.refund {
			t.Errorf("%s: %s %s %v", row.status, debit, refund, ok)
		}
	}
}
