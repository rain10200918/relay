package cache

import (
	"context"
	"path/filepath"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

func options(root string) *redis.Options {
	return &redis.Options{
		Network: "unix", Addr: filepath.Join(root, "redis", "redis.sock"),
		// A lost reply to a permit or cooldown must never trigger a
		// transparent replay. Only the snapshot reader may re-observe.
		ContextTimeoutEnabled: true, MaxRetries: -1, DialerRetries: 1,
		DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
		// Keep a warm pipeline connection for the coalesced reads and a
		// spare to replace a broken socket without starving permit calls.
		PipelinePoolSize: 2, PipelineMinIdleConns: 1,
		PoolSize: 16, MinIdleConns: 1, MaxActiveConns: 32, MaxConcurrentDials: 4,
		PoolTimeout: 250 * time.Millisecond,
	}
}

func Open(ctx context.Context, root string) (*redis.Client, error) {
	r := redis.NewClient(options(root))
	if err := r.Ping(ctx).Err(); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

type PollCounter struct{ Redis *redis.Client }

func (c PollCounter) Used(ctx context.Context, scope string) (int64, error) {
	now, err := c.Redis.Time(ctx).Result()
	if err != nil {
		return 0, err
	}
	since := "(" + strconv.FormatInt(now.Add(-time.Minute).UnixMicro(), 10)
	return c.Redis.ZCount(ctx, "relay:{"+scope+"}:minute", since, "+inf").Result()
}
