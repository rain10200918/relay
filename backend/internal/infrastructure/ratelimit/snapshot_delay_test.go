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

// Real read deadlines against an isolated redis-server. There is no endpoint
// parameter: CLIENT PAUSE is only ever sent to the private test Unix socket.
type countReads struct{ attempts atomic.Int32 }

func (*countReads) DialHook(f redis.DialHook) redis.DialHook          { return f }
func (*countReads) ProcessHook(f redis.ProcessHook) redis.ProcessHook { return f }
func (h *countReads) ProcessPipelineHook(f redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		if len(cmds) > 0 && cmds[0].Name() == "evalsha" && cmds[0].Args()[1] == snapshotScript.Hash() {
			h.attempts.Add(1)
		}
		return f(ctx, cmds)
	}
}

func TestRedisReadDeadlineAndRecovery(t *testing.T) {
	ctx := t.Context()
	server := snapshotRedis(t)
	c := redis.NewClient(&redis.Options{
		Network: "unix", Addr: server.Options().Addr, MaxRetries: -1, DialerRetries: 1,
		ReadTimeout: time.Second, WriteTimeout: time.Second, ContextTimeoutEnabled: true,
		PipelinePoolSize: 2, PoolTimeout: 250 * time.Millisecond,
	})
	t.Cleanup(func() { c.Close() })
	h := &countReads{}
	c.AddHook(h)
	b := New(c, string(db.Asset("poll_budget.lua")))
	if err := b.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	keys := []scheduling.Source{{Scope: "acct", Credential: "one"}, {Scope: "acct", Credential: "two"}}
	if rows, err := b.Snapshots(ctx, keys); err != nil || len(rows) != 2 {
		t.Fatalf("warmup: %v %d", err, len(rows))
	}
	for _, duration := range []int{1100, 2200} {
		h.attempts.Store(0)
		if err := server.Do(ctx, "CLIENT", "PAUSE", duration).Err(); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		rows, err := b.Snapshots(ctx, keys)
		elapsed := time.Since(start)
		t.Logf("pause_ms=%d elapsed_ms=%d reads=%d keys=%d error=%v", duration, elapsed.Milliseconds(), h.attempts.Load(), len(rows), err != nil)
		if h.attempts.Load() != 2 {
			t.Fatalf("expected a single re-observation, got %d reads", h.attempts.Load())
		}
		if duration < 1500 {
			if err != nil || len(rows) != 2 {
				t.Fatalf("fresh observations missing: %v", err)
			}
		} else if err == nil || len(rows) != 0 || elapsed > 2*time.Second {
			t.Fatalf("persistent delay leaked a window or exceeded deadline: %v, %v", rows, elapsed)
		}
		if err := server.Ping(ctx).Err(); err != nil {
			t.Fatal(err)
		}
		if rows, err := b.Snapshots(ctx, keys); err != nil || len(rows) != 2 {
			t.Fatalf("did not recover: %v", err)
		}
	}
}
