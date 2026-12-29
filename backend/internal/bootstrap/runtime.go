// Package bootstrap wires process-local resources. It holds no order or job state.
package bootstrap

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/config"
	"relay/internal/fault"
	"relay/internal/infrastructure/postgres"
)

type Start func(context.Context, config.Config, *pgxpool.Pool) error

func Main(role string, maxConns int32, start Start) {
	log.SetPrefix("relay-" + role + " ")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, role, maxConns, start); err != nil {
		log.Print(fault.Safe(err))
		os.Exit(1)
	}
}
func run(ctx context.Context, role string, capacity int32, start Start) error {
	cfg, err := config.Load(role)
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, cfg.Root, capacity)
	if err != nil {
		return err
	}
	defer pool.Close()
	observe(ctx, role, cfg.Root, pool)
	return start(ctx, cfg, pool)
}
