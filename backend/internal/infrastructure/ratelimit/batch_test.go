package ratelimit

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"relay/db"
	"relay/internal/domain/scheduling"
)

type pipelineCount struct{ n, scripts atomic.Int64 }

func (*pipelineCount) DialHook(f redis.DialHook) redis.DialHook          { return f }
func (*pipelineCount) ProcessHook(f redis.ProcessHook) redis.ProcessHook { return f }
func (c *pipelineCount) ProcessPipelineHook(f redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, commands []redis.Cmder) error {
		// Exclude connection initialization and the single-command Take.
		if len(commands) > 0 && commands[0].Name() == "evalsha" && commands[0].Args()[1] == snapshotScript.Hash() {
			c.n.Add(1)
			c.scripts.Add(int64(len(commands)))
		}
		return f(ctx, commands)
	}
}

func TestBatchRoundTripAndCredentialIsolation(t *testing.T) {
	c := snapshotRedis(t)
	ctx := t.Context()
	b := New(c, string(db.Asset("poll_budget.lua")))
	if err := b.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	hook := new(pipelineCount)
	c.AddHook(hook)
	sources := []scheduling.Source{{Scope: "a", Credential: "1"}, {Scope: "a", Credential: "2"}, {Scope: "b", Credential: "1"}}
	job := scheduling.Poll{Scope: "a", Credential: "1", AttemptID: "task"}
	if ok, _, err := b.Take(ctx, job); !ok || err != nil {
		t.Fatal(err)
	}
	w, err := b.Snapshots(ctx, sources)
	if n := hook.scripts.Load(); n != 2 {
		t.Fatalf("expected one Lua read per account, got %d", n)
	}
	if err != nil || len(w) != 3 || w[sources[0]].Remaining != 59 || w[sources[1]].Remaining != 60 || w[sources[2]].Remaining != 60 || hook.n.Load() != 1 {
		t.Fatalf("unexpected snapshots or round trips: %v %d %v", w, hook.n.Load(), err)
	}
	if ok, d, err := b.Take(ctx, job); err != nil || ok || d <= 0 {
		t.Fatal("snapshot bypassed spacing")
	}
	if err := b.Block(ctx, job, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := c.ScriptFlush(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	w, err = b.Snapshots(ctx, sources)
	if err != nil || w[sources[0]].CooldownMS < 1000 || w[sources[1]].CooldownMS < 1000 || w[sources[2]].CooldownMS != 0 {
		t.Fatalf("blocked wrong scopes after script cache loss: %v %v", w, err)
	}
	if err := c.Persist(ctx, keys(job)[4]).Err(); err != nil {
		t.Fatal(err)
	}
	w, err = b.Snapshots(ctx, sources)
	if err == nil || len(w) != 1 || w[sources[2]].Remaining != 60 {
		t.Fatalf("bad cooldown must not authorize that scope: %v %v", w, err)
	}
	if err := c.Del(ctx, keys(job)[4]).Err(); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(ctx, keys(job)[1], "wrong type", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	w, err = b.Snapshots(ctx, sources)
	if _, bad := w[sources[0]]; bad || err == nil || len(w) != 2 || w[sources[1]].Remaining != 60 || w[sources[2]].Remaining != 60 {
		t.Fatalf("one corrupt key affected a sibling: %v %v", w, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if rows, err := b.Snapshots(canceled, sources); err == nil || len(rows) != 0 {
		t.Fatalf("canceled read returned windows: %v %v", rows, err)
	}
}
