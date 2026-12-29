package cache

import (
	"testing"
	"time"
)

func TestRedisConnectionLimitsAndNoAutomaticReplay(t *testing.T) {
	o := options("local")
	if o.Network != "unix" || !o.ContextTimeoutEnabled || o.MaxRetries != -1 || o.DialerRetries != 1 ||
		o.PipelineMinIdleConns < 1 || o.PipelinePoolSize < 2 || o.MaxActiveConns < o.PoolSize ||
		o.MaxConcurrentDials < 1 || o.MaxConcurrentDials > o.MaxActiveConns || o.PoolTimeout <= 0 || o.PoolTimeout >= time.Second {
		t.Fatal("unsafe limiter connection settings")
	}
}
