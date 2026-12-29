package ratelimit

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"relay/db"
	"relay/internal/domain/scheduling"
)

// One disposable Redis process, no TCP port or access to the development DB.
func snapshotRedis(t *testing.T) *redis.Client {
	t.Helper()
	exe, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server unavailable")
	}
	dir, err := os.MkdirTemp("", "relay-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "r.sock")
	cmd := exec.CommandContext(t.Context(), exe, "--port", "0", "--save", "", "--appendonly", "no", "--unixsocket", socket)
	cmd.Dir = dir
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() { <-done })
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, MaxRetries: -1, DialerRetries: 1})
	t.Cleanup(func() { client.Close() })
	for range 100 {
		select {
		case <-done:
			if bytes.Contains(logs.Bytes(), []byte("bind: Operation not permitted")) {
				t.Skip("Unix sockets blocked by sandbox")
			}
			t.Fatalf("Redis startup: %s", logs.String())
		case <-time.After(20 * time.Millisecond):
			if _, err = os.Stat(socket); err == nil {
				if err = client.Ping(t.Context()).Err(); err == nil {
					return client
				}
			}
		}
	}
	t.Fatalf("Redis startup: %v", err)
	return nil
}

func TestSnapshot(t *testing.T) {
	ctx := t.Context()
	c := snapshotRedis(t)
	b := New(c, string(db.Asset("poll_budget.lua")))
	job := scheduling.Poll{Scope: "account", Credential: "a", AttemptID: "job"}
	k := keys(job)
	read := func(credential string) scheduling.Window {
		t.Helper()
		w, err := b.Snapshot(ctx, job.Scope, credential)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	if w := read("a"); w != (scheduling.Window{Remaining: 60}) {
		t.Fatal(w)
	}
	if ok, _, err := b.Take(ctx, job); err != nil || !ok {
		t.Fatalf("initial permit: %t %v", ok, err)
	}
	now, err := c.Time(ctx).Result()
	if err != nil {
		t.Fatal(err)
	}
	add := func(key string, n int, age time.Duration) {
		t.Helper()
		rows := make([]redis.Z, n)
		for i := range rows {
			rows[i] = redis.Z{Score: float64(now.Add(-age).UnixMicro()), Member: fmt.Sprintf("%d-%d", age, i)}
		}
		if err := c.ZAdd(ctx, key, rows...).Err(); err != nil {
			t.Fatal(err)
		}
	}
	add(k[1], 1, 61*time.Second)
	for range 4 {
		if w := read("a"); w.Remaining != 59 || w.WaitMS != 0 || w.RefillMS <= 0 {
			t.Fatalf("per-task spacing should not block dispatch: %+v", w)
		}
	}
	if n, err := c.ZCard(ctx, k[1]).Result(); n != 2 || err != nil {
		t.Fatalf("read changed permit set: %d %v", n, err)
	}
	add(k[2], 9, 0)
	if w := read("a"); w.WaitMS <= 0 || w.WaitMS > 1000 || w.Remaining != 59 {
		t.Fatalf("second window: %+v", w)
	}
	add(k[0], 115, 30*time.Second)
	if w := read("b"); w != (scheduling.Window{Remaining: 4}) {
		t.Fatalf("shared account balance: %+v", w)
	}
	add(k[0], 4, 20*time.Second)
	add(k[1], 59, 42*time.Second)
	if w := read("a"); w.Remaining != 0 || w.WaitMS <= 25000 || w.WaitMS > 30000 || w.RefillMS <= 13000 || w.RefillMS > 18000 {
		t.Fatalf("longest block and earliest credential refill: %+v", w)
	}
	if err := b.Block(ctx, job, 45*time.Second); err != nil {
		t.Fatal(err)
	}
	if w := read("b"); w.WaitMS <= 40000 || w.WaitMS > 45000 {
		t.Fatalf("shared cooldown: %+v", w)
	}
	if err := c.Persist(ctx, k[4]).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Snapshot(ctx, job.Scope, "b"); err == nil {
		t.Fatal("expected unbounded cooldown rejection")
	}
	if err := c.Del(ctx, k[4]).Err(); err != nil {
		t.Fatal(err)
	}
	add(k[1], 1, -time.Minute)
	if _, err := b.Snapshot(ctx, job.Scope, "a"); err == nil {
		t.Fatal("expected clock regression rejection")
	}
}
