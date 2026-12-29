// Package lifecycle manages listeners and joins background jobs before pools close.
package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"relay/internal/fault"
)

type Background func(context.Context)

// Loop is sequential per instance. A slow attempt cannot create unbounded
// goroutines. SQL leases and fencing handle the case of a hard process exit.
func Loop(name string, interval time.Duration, wake <-chan struct{}, run func(context.Context) error) Background {
	return func(ctx context.Context) {
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-wake:
			}
			if ctx.Err() != nil {
				return
			}
			if err := run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("%s: %s", name, fault.Safe(err))
			}
		}
	}
}
func Health(role, driver string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out := map[string]string{"mode": "mock", "status": "ok", "service": role}
		if driver != "" {
			out["storage"] = driver
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}
func Serve(ctx context.Context, addr string, h http.Handler, jobs ...Background) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 90 * time.Second, IdleTimeout: 45 * time.Second}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() { job(child) })
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	log.Printf("ready http://%s · upstream=mock", addr)
	select {
	case err = <-done:
	case <-ctx.Done():
		deadline, stop := context.WithTimeout(context.Background(), 12*time.Second)
		defer stop()
		if err = server.Shutdown(deadline); err != nil {
			_ = server.Close()
		}
	}
	cancel()
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
