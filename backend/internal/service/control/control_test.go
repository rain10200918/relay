package control

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"relay/internal/domain/billing"
	"relay/internal/fault"
)

type fake struct {
	Repository
	calls int
	rows  []json.RawMessage
	err   error
	bill  billing.Statement
}

func (f *fake) Catalog(context.Context) ([]json.RawMessage, error)            { return f.rows, f.err }
func (f *fake) SaveCatalog(ctx context.Context, rows []json.RawMessage) error { f.calls++; return nil }
func (f *fake) Reconcile(ctx context.Context, bill billing.Statement) error {
	f.bill = bill
	f.calls++
	return nil
}
func TestBrokenCatalogKeepsSnapshot(t *testing.T) {
	f := &fake{}
	s := New(f, nil, f, "local")
	if err := s.SyncCatalog(t.Context()); err == nil || f.calls != 0 {
		t.Fatal("empty catalog must not replace snapshot")
	}
	f.rows = []json.RawMessage{json.RawMessage(`{"model":"seedance"}`)}
	f.err = errors.New("partial upstream response")
	if err := s.SyncCatalog(t.Context()); err == nil || f.calls != 0 {
		t.Fatal("partial response persisted")
	}
	f.err = nil
	if err := s.SyncCatalog(t.Context()); err != nil || f.calls != 1 {
		t.Fatal(err)
	}
}
func TestReconcileChecksPrecisionAndSource(t *testing.T) {
	f := &fake{}
	s := New(f, nil, nil, "local")
	bill := billing.Statement{Attempt: "1554584d-6386-44f1-9a43-d17152684e09", Revision: 2, Source: " invoice-2 ", Debit: "2.42", Refund: "0.0000001"}
	var fe *fault.Error
	if !errors.As(s.Reconcile(t.Context(), bill), &fe) || fe.Code != "invalid_bill" || f.calls != 0 {
		t.Fatal("extra decimal was accepted")
	}
	bill.Refund = "0.000001"
	if err := s.Reconcile(t.Context(), bill); err != nil || f.calls != 1 || f.bill.Refund != bill.Refund || f.bill.Source != "invoice-2" {
		t.Fatal(err, f.bill)
	}
}
