package order

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestAdmissionRetriesOnlyKnownRollbacks(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{context.DeadlineExceeded, false},
		{errors.New("unexpected EOF"), false},
		{&pgconn.PgError{Code: "23505"}, false},
		{&pgconn.PgError{Code: "40003"}, false},
		{&pgconn.PgError{Code: "40P01"}, true},
		{fmt.Errorf("admit: %w", &pgconn.PgError{Code: "40001"}), true},
	} {
		if got := retryable(tc.err); got != tc.want {
			t.Errorf("retryable(%v)=%t", tc.err, got)
		}
	}
}

func TestTenantWritePermitHonorsCancellationAndIsIndependent(t *testing.T) {
	repo := New(nil, "customer1", "key")
	if err := repo.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := repo.enter(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting: %v", err)
	}
	other := New(nil, "customer2", "key")
	if err := other.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	other.leave()
	repo.leave()
	if err := repo.enter(t.Context()); err != nil {
		t.Fatal(err)
	}
	repo.leave()
}
