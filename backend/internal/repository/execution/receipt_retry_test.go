package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestReceiptRetryClassification(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF, &pgconn.PgError{Code: "40001"}, &pgconn.PgError{Code: "40P01"}, &pgconn.PgError{Code: "08006"}} {
		if !transientReceiptFailure(fmt.Errorf("save: %w", err)) {
			t.Fatal(err)
		}
	}
	for _, err := range []error{context.Canceled, errors.New("conflict"), &pgconn.PgError{Code: "23505"}, &pgconn.PgError{Code: "P0001"}} {
		if transientReceiptFailure(err) {
			t.Fatal(err)
		}
	}
}
