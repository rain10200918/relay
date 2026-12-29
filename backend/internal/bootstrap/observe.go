package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Cumulative per process, just like pgxpool.Stat. Include time waiting
// before pgx acquisition so a local concurrency bound cannot hide queues.
type pollWait struct {
	count atomic.Uint64
	ns    atomic.Uint64
}

var claimWait, finishWait pollWait

func RecordPollWait(finishing bool, elapsed time.Duration) {
	stats := &claimWait
	if finishing {
		stats = &finishWait
	}
	stats.ns.Add(uint64(elapsed))
	stats.count.Add(1)
}

// Only the isolated capacity harness enables this local sink. No HTTP endpoint,
// connection strings, task IDs, credentials or customer data are exported.
func observe(ctx context.Context, role, root string, pool *pgxpool.Pool) {
	if os.Getenv("CAP_PG_TCP") != "1" || os.Getenv("RELAY_CAP_OBSERVE") != "1" {
		return
	}
	f, err := os.OpenFile(filepath.Join(root, fmt.Sprintf("cap_%s_%d.jsonl", role, os.Getpid())), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		defer f.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-t.C:
				var mem runtime.MemStats
				runtime.ReadMemStats(&mem)
				stat := pool.Stat()
				if err := json.NewEncoder(f).Encode(map[string]any{
					"ms": at.UnixMilli(), "gc": mem.NumGC, "pause_ns": mem.PauseTotalNs, "gc_pct": mem.GCCPUFraction * 100,
					"heap": mem.HeapAlloc, "alloc": mem.TotalAlloc, "goroutines": runtime.NumGoroutine(),
					"pool": stat.TotalConns(), "active": stat.AcquiredConns(), "max": stat.MaxConns(),
					"waits": stat.EmptyAcquireCount(), "acquires": stat.AcquireCount(), "acquire_ns": stat.AcquireDuration().Nanoseconds(), "cancel": stat.CanceledAcquireCount(),
					"poll_claim_waits": claimWait.count.Load(), "poll_claim_wait_ns": claimWait.ns.Load(),
					"poll_finish_waits": finishWait.count.Load(), "poll_finish_wait_ns": finishWait.ns.Load(),
				}); err != nil {
					return
				}
			}
		}
	}()
}
