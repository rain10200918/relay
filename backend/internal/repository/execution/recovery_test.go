package execution

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type recoveryRows struct {
	t     *testing.T
	seen  int
	limit int
	when  time.Time
	prev  string
	end   error
}

func (s *recoveryRows) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if _, ok := ctx.Deadline(); !ok {
		s.t.Fatal("missing collection deadline")
	}
	ts, id := args[0].(*time.Time), args[1].(*string)
	if s.seen == 0 {
		if ts != nil || id != nil {
			s.t.Fatal("cursor leaked between passes")
		}
	} else if ts == nil || id == nil || *ts != s.when || *id != s.prev {
		s.t.Fatal("did not preserve both cursor fields")
	}
	return row(func(dest ...any) error {
		if s.seen == s.limit {
			return s.end
		}
		s.seen++
		s.prev = uuid.NewString()
		*dest[0].(**time.Time) = &s.when
		*dest[1].(**string) = &s.prev
		return nil
	})
}

func TestRecoveryBatchLimitsAndCursor(t *testing.T) {
	for _, query := range []string{recoverOne, expireOne, requeueOne} {
		for _, n := range []int{0, 2, 56} {
			s := &recoveryRows{t: t, limit: n, when: time.Now(), end: pgx.ErrNoRows}
			if err := recoverBatch(t.Context(), s, query); err != nil || s.seen != min(50, n) {
				t.Fatal(n, s.seen, err)
			}
		}
	}
}

func TestRecoveryBatchCancellationAndDatabaseError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := &recoveryRows{t: t, limit: 1, end: errors.New("database down")}
	if err := recoverBatch(ctx, s, expireOne); !errors.Is(err, context.Canceled) || s.seen != 0 {
		t.Fatal(err, s.seen)
	}
	if err := recoverBatch(t.Context(), s, expireOne); !errors.Is(err, s.end) || s.seen != 1 {
		t.Fatal(err, s.seen)
	}
}
