package ratelimit

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"relay/db"
	"relay/internal/domain/scheduling"
)

// Lose the response after execution so the test also catches unsafe replay
// of an already committed permission or use of a partial snapshot.
type loseReply struct {
	reads, writes atomic.Int64
	afterFirst    func(context.Context) error
}

func (*loseReply) DialHook(f redis.DialHook) redis.DialHook { return f }
func (h *loseReply) ProcessHook(f redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if err := f(ctx, cmd); err != nil {
			return err
		}
		if cmd.Name() == "evalsha" || cmd.Name() == "eval" {
			h.writes.Add(1)
			return os.ErrDeadlineExceeded
		}
		return nil
	}
}
func (h *loseReply) ProcessPipelineHook(f redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		if err := f(ctx, cmds); err != nil {
			return err
		}
		if len(cmds) == 0 || cmds[0].Name() != "evalsha" || cmds[0].Args()[1] != snapshotScript.Hash() {
			return nil
		}
		n := h.reads.Add(1)
		if n == 1 && h.afterFirst != nil {
			if err := h.afterFirst(ctx); err != nil {
				return err
			}
		}
		if n == 2 {
			return nil
		}
		return os.ErrDeadlineExceeded
	}
}

func TestRetryFreshSnapshotsOnly(t *testing.T) {
	ctx := t.Context()
	c := snapshotRedis(t)
	b := New(c, string(db.Asset("poll_budget.lua")))
	if err := b.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	src := scheduling.Source{Scope: "s", Credential: "a"}
	job := scheduling.Poll{Scope: src.Scope, Credential: src.Credential, AttemptID: "test"}
	h := &loseReply{afterFirst: func(ctx context.Context) error {
		return c.Set(ctx, keys(job)[4], "paused", time.Minute).Err()
	}}
	c.AddHook(h)
	// The first reply would incorrectly allow dispatch. A second process
	// sets a cooldown before the sole retry.
	if w, err := b.Snapshot(ctx, src.Scope, src.Credential); err != nil || w.CooldownMS <= 0 || h.reads.Load() != 2 {
		t.Fatalf("reused timed-out read: %+v %v", w, err)
	}
	if rows, err := b.Snapshots(ctx, []scheduling.Source{src}); !errors.Is(err, os.ErrDeadlineExceeded) || len(rows) != 0 || h.reads.Load() != 4 {
		t.Fatalf("persistent failure leaked windows or retried repeatedly: %+v %v", rows, err)
	}
	if err := c.Del(ctx, keys(job)[4]).Err(); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := b.Take(ctx, job); ok || !errors.Is(err, os.ErrDeadlineExceeded) || h.writes.Load() != 1 {
		t.Fatalf("ambiguous permit was replayed or granted: %v %v", ok, err)
	}
	if n, err := c.ZCard(ctx, keys(job)[0]).Result(); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if err := b.Block(ctx, job, time.Minute); !errors.Is(err, os.ErrDeadlineExceeded) || h.writes.Load() != 2 {
		t.Fatal("ambiguous block was replayed", err)
	}
	if d, err := c.PTTL(ctx, keys(job)[4]).Result(); d <= 0 || err != nil {
		t.Fatal(d, err)
	}
}
