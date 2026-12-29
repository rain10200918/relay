package execution

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"relay/internal/domain/scheduling"
	"relay/internal/provider"
)

// These transaction doubles check statement order and the identity passed to
// side effects. The database suite exercises the actual PL/pgSQL functions.
type statement struct {
	sql  string
	args []any
}
type trace struct {
	pgx.Tx
	calls      []statement
	consumedID string
	t          *testing.T
}

type row func(...any) error

func (f row) Scan(dest ...any) error { return f(dest...) }

func (m *trace) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	m.calls = append(m.calls, statement{sql, args})
	return row(func(dest ...any) error {
		switch {
		case strings.Contains(sql, "claim_send"):
			*dest[0].(*int64) = 7
		case strings.Contains(sql, "provider_request_id"):
			*dest[0].(*string) = "request"
		case strings.Contains(sql, "authorize_dispatch"):
			*dest[0].(*string) = "permit"
		case strings.Contains(sql, "consume_dispatch"):
			*dest[0].(*string) = m.consumedID
		default:
			m.t.Fatalf("unhandled statement %q", sql)
		}
		return nil
	})
}
func (m *trace) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.calls = append(m.calls, statement{sql, args})
	return pgconn.CommandTag{}, nil
}

func (m *trace) checkOrder(parts ...string) {
	m.t.Helper()
	if len(m.calls) != len(parts) {
		m.t.Fatalf("got %d queries; want %v", len(m.calls), parts)
	}
	for i, p := range parts {
		if !strings.Contains(m.calls[i].sql, p) {
			m.t.Fatalf("query %d: want %q", i, p)
		}
	}
}

func repository(t *testing.T) *Repository {
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	vault, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	return New(nil, vault)
}

func TestAuthorizeBindsExactBytesToOneUsePermit(t *testing.T) {
	repo := repository(t)
	plan := scheduling.Plan{Digest: "template", Until: time.Now().Add(time.Hour), Render: func(id string) ([]byte, error) {
		if id != "request" {
			t.Fatal("unexpected original ID")
		}
		return []byte("wire"), nil
	}}
	for _, consumed := range []string{"request", "other"} {
		q := &trace{t: t, consumedID: consumed}
		body, err := repo.authorize(t.Context(), q, "attempt", plan)
		q.checkOrder("claim_send", "provider_request_id", "app_envelope", "seal_provider_request", "authorize_dispatch", "consume_dispatch")
		if consumed == "other" {
			if err == nil || len(body) > 0 {
				t.Fatal("mismatched permit returned a payload")
			}
			continue
		}
		if err != nil || string(body) != "wire" {
			t.Fatalf("wire not returned: %v", err)
		}
		frozen, err := repo.vault.Open(nil, nil, q.calls[2].args[1].([]byte), []byte("request/attempt"))
		if err != nil || string(frozen) != string(body) {
			t.Fatal("invalid persisted envelope")
		}
		digest := scheduling.Digest(body)
		if q.calls[3].args[4] != digest || q.calls[5].args[0] != "permit" || q.calls[5].args[1] != digest {
			t.Fatal("invalid wire identity")
		}
	}
}

func TestReceiptWritesOnlyExpectedSideEffects(t *testing.T) {
	repo := repository(t)
	q := &trace{t: t}
	record := func(r provider.Result) {
		t.Helper()
		q.calls = nil
		if err := repo.record(t.Context(), q, "A", "poll", r); err != nil {
			t.Fatal(err)
		}
	}
	record(provider.Result{Status: "unknown"})
	q.checkOrder("app_channel_events", "exception_cases")
	record(provider.Result{Status: "unknown", ID: "T"})
	q.checkOrder("app_channel_events")
	record(provider.Result{Status: "refunded", ID: "T", Beans: "12.34"})
	q.checkOrder("app_channel_events", "confirm_native")
	if !reflect.DeepEqual(q.calls[1].args, []any{"A", "12.34", "12.34", "mock-invoice-A"}) {
		t.Fatal("incorrect refund")
	}
	record(provider.Result{Status: "succeeded", ID: "T", URL: "artifact", Beans: "12.34"})
	q.checkOrder("app_channel_events", "app_delivery", "confirm_native")
	url, err := repo.vault.Open(nil, nil, q.calls[1].args[1].([]byte), []byte("url/A"))
	if err != nil || string(url) != "artifact" {
		t.Fatal("delivery handoff could not be read")
	}
	if !reflect.DeepEqual(q.calls[2].args, []any{"A", "12.34", "0", "mock-invoice-A"}) {
		t.Fatal("incorrect supplier debit")
	}
}

func TestSafeDeclineRequiresDefinitiveRejection(t *testing.T) {
	for _, code := range []string{"INSUFFICIENT_BALANCE", "KEY_QUOTA_EXCEEDED"} {
		r := provider.Result{Status: "rejected", Code: code}
		if !safeDecline(r) {
			t.Fatal(code)
		}
		r.ID = "accepted"
		if safeDecline(r) {
			t.Fatal("must verify existing task")
		}
	}
	for _, r := range []provider.Result{
		{Status: "unknown", Code: "INSUFFICIENT_BALANCE"}, {Status: "throttled", Code: "RATE_LIMITED"},
		{Status: "rejected", Code: "INVALID_PARAMETERS"}, {Status: "failed", Code: "INSUFFICIENT_BALANCE"},
		{Status: "rejected", Code: "INSUFFICIENT_BALANCE", Beans: "1"},
	} {
		if safeDecline(r) {
			t.Fatalf("unsafe retry: %+v", r)
		}
	}
}
