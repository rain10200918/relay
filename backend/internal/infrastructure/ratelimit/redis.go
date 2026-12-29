// Package ratelimit issues atomic four-window polling permits in Redis.
package ratelimit

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"relay/internal/domain/scheduling"
)

type Budget struct {
	client *redis.Client
	script *redis.Script
}

func New(client *redis.Client, lua string) *Budget {
	return &Budget{client: client, script: redis.NewScript(lua)}
}

// All keys share the account's cluster slot and the existing monitor's prefix.
func keys(job scheduling.Poll) []string {
	scope := "relay:{" + job.Scope + "}:"
	key := scope + job.Credential + ":"
	return []string{scope + "minute", key + "minute", key + "second", key + "task:" + job.AttemptID, scope + "cool"}
}

var errResponse = errors.New("invalid poll budget response")

func decision(values []int64) (bool, time.Duration, error) {
	if len(values) != 3 || values[1] < 0 || values[1] > (1<<63-1)/int64(time.Millisecond) {
		return false, 0, errResponse
	}
	if values[0] == 1 && values[1] == 0 && values[2] == 0 {
		return true, 0, nil
	}
	if values[0] == 0 && values[2] >= 1 && values[2] <= 6 {
		return false, time.Millisecond * time.Duration(values[1]), nil
	}
	return false, 0, errResponse
}

func (b *Budget) Take(ctx context.Context, job scheduling.Poll) (bool, time.Duration, error) {
	fields, err := b.script.Run(ctx, b.client, keys(job), "take", uuid.NewString()).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	return decision(fields)
}

func (b *Budget) Block(ctx context.Context, job scheduling.Poll, wait time.Duration) error {
	return b.script.Run(ctx, b.client, keys(job), "block", wait.Milliseconds()).Err()
}

// Peek is an advisory signal, never a substitute for atomic Take after claim.
func (b *Budget) Peek(ctx context.Context, scope, credential string) (time.Duration, error) {
	job := scheduling.Poll{Scope: scope, Credential: credential, AttemptID: "preview"}
	fields, err := b.script.Run(ctx, b.client, keys(job), "peek", "budget").Int64Slice()
	if err != nil {
		return 0, err
	}
	_, wait, err := decision(fields)
	return wait, err
}
