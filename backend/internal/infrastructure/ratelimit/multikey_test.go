package ratelimit

import (
	"fmt"
	"testing"
	"time"

	"relay/db"
	"relay/internal/domain/scheduling"
)

func TestSharedAccountPermitRace(t *testing.T) {
	ctx := t.Context()
	b := New(snapshotRedis(t), string(db.Asset("poll_budget.lua")))
	type result struct {
		allowed bool
		wait    time.Duration
		err     error
	}
	// Each credential stays within 10/s. Only the shared minute may deny.
	start := make(chan struct{})
	done := make(chan result, 130)
	for i := range 130 {
		go func() {
			job := scheduling.Poll{Scope: "shared", Credential: fmt.Sprint(i / 10), AttemptID: fmt.Sprint(i)}
			<-start
			ok, wait, err := b.Take(ctx, job)
			done <- result{ok, wait, err}
		}()
	}
	close(start)
	granted := 0
	for range 130 {
		r := <-done
		if r.err != nil || (!r.allowed && r.wait <= 0) {
			t.Errorf("unexpected result: %+v", r)
		}
		if r.allowed {
			granted++
		}
	}
	if granted != 120 {
		t.Fatalf("granted %d of 130, want 120", granted)
	}
	for _, credential := range []string{"0", "12", "unused"} {
		w, err := b.Snapshot(ctx, "shared", credential)
		if err != nil || w.Remaining != 0 || w.WaitMS <= 0 {
			t.Fatalf("shared account did not throttle %q: %+v %v", credential, w, err)
		}
	}
	for _, scope := range []string{"shared", "unrelated"} {
		job := scheduling.Poll{Scope: scope, Credential: "unused", AttemptID: "new"}
		if ok, _, err := b.Take(ctx, job); err != nil || ok != (scope == "unrelated") {
			t.Fatalf("scope=%s allowed=%t err=%v", scope, ok, err)
		}
	}
}

func TestCredentialWindowRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("uses five real one-second windows")
	}
	ctx := t.Context()
	b := New(snapshotRedis(t), string(db.Asset("poll_budget.lua")))
	job := scheduling.Poll{Scope: "shared", Credential: "a"}
	// Let Redis age out second windows naturally. Do not edit scores or TTLs.
	throttles := 0
	for i := range 60 {
		job.AttemptID = fmt.Sprint(i)
		for {
			ok, wait, err := b.Take(ctx, job)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				break
			}
			throttles++
			if i < 10 || wait <= 0 || wait > time.Second || throttles > 120 {
				t.Fatalf("permit %d: unexpected wait %s", i, wait)
			}
			time.Sleep(wait)
		}
	}
	if throttles == 0 {
		t.Fatal("credential never hit its 10-per-second limit")
	}
	job.AttemptID = "extra"
	if ok, wait, err := b.Take(ctx, job); err != nil || ok || wait <= time.Second {
		t.Fatalf("credential exceeded 60/min: allowed=%t wait=%s err=%v", ok, wait, err)
	}
	if w, err := b.Snapshot(ctx, job.Scope, "b"); err != nil || w != (scheduling.Window{Remaining: 60}) {
		t.Fatalf("unused credential must have 60 account permits left: %+v %v", w, err)
	}
	job.Credential = "b"
	if ok, _, err := b.Take(ctx, job); err != nil || !ok {
		t.Fatalf("sibling credential was blocked: allowed=%t err=%v", ok, err)
	}
	if err := b.Block(ctx, job, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	job.Credential = "c"
	if ok, wait, err := b.Take(ctx, job); err != nil || ok || wait <= time.Second {
		t.Fatalf("account cooldown did not propagate: allowed=%t wait=%s err=%v", ok, wait, err)
	}
}
