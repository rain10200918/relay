package due

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestScanBatchesAndBoundsHints(t *testing.T) {
	var snapshot map[string]int
	var fault error
	scans := 0
	g := New(func(context.Context) (map[string]int, error) {
		scans++
		return snapshot, fault
	})
	for i := range 200 {
		g.Bind(fmt.Sprint(i), "poll", 3, nil, nil)
	}
	scan := func() {
		t.Helper()
		if err := g.Scan(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	if scans != 1 {
		t.Fatal("expected one read across 200 credentials")
	}
	for k, ch := range g.wake {
		if len(ch) != 0 {
			t.Fatalf("woke idle credential %q", k)
		}
	}
	snapshot = map[string]int{"0": 5000, "1": 1, "unbound": 10}
	fault = errors.New("database unavailable")
	if !errors.Is(g.Scan(t.Context()), fault) || len(g.wake["0"]) != 0 {
		t.Fatal("partial snapshot produced hints")
	}
	fault = nil
	scan()
	if len(g.wake) != 200 || len(g.wake["0"]) != 3 || len(g.wake["1"]) != 1 || len(g.wake["2"]) != 0 {
		t.Fatal("invalid, unbounded or missing hint")
	}
	for range 5 {
		scan()
	}
	if len(g.wake["0"]) != 3 {
		t.Fatal("pending backlog exceeded parallelism")
	}
}

func TestBlockedConsumerDoesNotBlockOtherKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		g := New(func(context.Context) (map[string]int, error) {
			return map[string]int{"slow": 99, "fast": 1}, nil
		})
		slow, fast := 0, 0
		blocked := g.Bind("slow", "transfer", 1, nil, func(ctx context.Context) error {
			slow++
			<-ctx.Done()
			return ctx.Err()
		})
		active := g.Bind("fast", "transfer", 1, nil, func(context.Context) error {
			fast++
			return nil
		})
		go blocked[0](ctx)
		go active[0](ctx)
		for range 5 {
			if err := g.Scan(ctx); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if slow != 1 || fast != 5 || len(g.wake["slow"]) != 1 {
			t.Fatalf("blocked key leaked capacity or serialized peers, slow=%d fast=%d", slow, fast)
		}
		stop()
		synctest.Wait()
		if slow != 1 {
			t.Fatal("pending wake re-ran after cancellation")
		}
	})
}

func TestEventAndScheduledRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	g := New(func(context.Context) (map[string]int, error) {
		return map[string]int{"active": 1}, nil
	})
	events := make(chan struct{}, 1)
	ran := make(chan struct{}, 2)
	jobs := g.Bind("active", "test", 3, events, func(ctx context.Context) error {
		select {
		case ran <- struct{}{}:
		case <-ctx.Done():
		}
		return nil
	})
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() { job(ctx) })
	}
	events <- struct{}{}
	select {
	case <-ran:
	case <-ctx.Done():
		t.Fatal("event waited for a scheduled scan")
	}
	close(events)
	if err := g.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
	case <-ctx.Done():
		t.Fatal("closed event feed disabled scheduled polling")
	}
	cancel()
	wg.Wait()
	if len(ran) != 0 {
		t.Fatal("closed event feed caused extra claims")
	}
}
