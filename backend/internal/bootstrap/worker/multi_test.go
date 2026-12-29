package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/worker/dispatch"
)

func TestStationHealthAndBudgetIsolation(t *testing.T) {
	now, old := time.Now(), time.Now().Add(-2*time.Second)
	station := func(code string, wait time.Duration, err error) *outlet {
		site := &outlet{station: dispatch.Station{Code: code}, source: scheduling.Source{Scope: code, Credential: "key-" + code},
			health: &probe{}, budget: &gate{check: func(context.Context) (time.Duration, error) { return wait, err }}}
		site.health.lastOK.Store(&now)
		return site
	}
	offline := station("a", 0, nil)
	offline.health.lastOK.Store(nil)
	stale := station("b", 0, nil)
	stale.health.lastOK.Store(&old)
	full := station("c", time.Second, nil)
	timeout := errors.New("budget unavailable")
	broken := station("d", 0, timeout)
	live := station("e", 0, nil)
	sites := []*outlet{offline, stale, full, broken, live}
	matches, err := candidates(t.Context(), sites)
	if !errors.Is(err, timeout) || len(matches) != 1 || matches[live.source].Code != "e" {
		t.Fatalf("unhealthy or blocked site admitted: %v, %v", matches, err)
	}
	offline.health.lastOK.Store(&now)
	matches, _ = candidates(t.Context(), sites)
	if len(matches) != 2 || matches[offline.source].Code != "a" {
		t.Fatal("healthy station failed to return to candidate set")
	}
	live.health.lastOK.Store(nil)
	matches, _ = candidates(t.Context(), sites)
	if len(matches) != 1 || matches[offline.source].Code != "a" {
		t.Fatal("failed station still eligible for new orders")
	}
}

func TestStationProbeSharedButKeyGatesIndependent(t *testing.T) {
	health := &probe{}
	now := time.Now()
	health.lastOK.Store(&now)
	key := func(id string, wait time.Duration) *outlet {
		return &outlet{
			station: dispatch.Station{Code: "STC-01"},
			source:  scheduling.Source{Scope: "account", Credential: id},
			health:  health,
			budget:  &gate{check: func(context.Context) (time.Duration, error) { return wait, nil }},
		}
	}
	blocked, ready := key("blocked", time.Second), key("ready", 0)
	sites := []*outlet{blocked, ready}
	got, err := candidates(t.Context(), sites)
	if err != nil || len(got) != 1 || got[ready.source].Code != "STC-01" {
		t.Fatal("one blocked key affected its sibling", got, err)
	}
	health.lastOK.Store(nil)
	if got, err := candidates(t.Context(), sites); err != nil || len(got) != 0 {
		t.Fatal("offline endpoint was still available", got, err)
	}
}
