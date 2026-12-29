package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"

	"relay/internal/domain/scheduling"
	"relay/internal/provider"
)

type fixture struct {
	t                  *testing.T
	idle, committed    bool
	commitErr, saveErr error
	sent               int
	recorded           string
	stop               context.CancelFunc
}

func (f *fixture) Reserve(_ context.Context, scope string, prepare scheduling.Prepare) (scheduling.Send, error) {
	if scope != "scope" {
		f.t.Fatal("wrong provider scope")
	}
	if f.idle {
		return scheduling.Send{}, nil
	}
	f.idle = true
	plan, err := prepare(scheduling.Route{Media: "video", Model: "up"})
	if err != nil {
		f.t.Fatal(err)
	}
	body, err := plan.Render("original")
	if err != nil {
		f.t.Fatal(err)
	}
	f.committed = f.commitErr == nil
	return scheduling.Send{AttemptID: "attempt", Media: "video", Body: body}, f.commitErr
}
func (f *fixture) Build(r provider.Request) ([]byte, error) {
	if r.Model != "up" || r.RequestID != "original" {
		f.t.Fatalf("wrong identity: %+v", r)
	}
	return []byte("frozen"), nil
}
func (f *fixture) Submit(_ context.Context, media string, body []byte) (provider.Result, error) {
	if !f.committed || media != "video" || string(body) != "frozen" {
		f.t.Fatal("uncommitted permit or mutable payload")
	}
	f.sent++
	if f.stop != nil {
		f.stop()
		return provider.Result{ID: "receipt", Status: "accepted"}, nil
	}
	return provider.Result{}, context.DeadlineExceeded
}
func (f *fixture) RecordSubmit(ctx context.Context, id string, r provider.Result) error {
	if id != "attempt" {
		f.t.Fatal(id)
	}
	limit := 4 * time.Second
	if r.ID != "" && r.Status == "accepted" {
		limit *= 2
	}
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > limit || ctx.Err() != nil {
		f.t.Fatal("receipt write must have its own bounded window")
	}
	if f.stop != nil && r.ID != "receipt" {
		f.t.Fatal("upstream identity was discarded")
	}
	f.recorded = r.Status
	return f.saveErr
}

func TestShutdownBetweenPostAndPersistence(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	f := &fixture{t: t, stop: stop}
	if err := New(f, f, nil, "scope").RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || f.sent != 1 || f.recorded != "accepted" {
		t.Fatalf("sent=%d, receipt=%s", f.sent, f.recorded)
	}
}

func TestNoSendOnUncertainCommit(t *testing.T) {
	f := &fixture{t: t, commitErr: errors.New("ambiguous commit")}
	err := New(f, f, nil, "scope").RunOnce(t.Context())
	if !errors.Is(err, f.commitErr) || f.sent != 0 || f.recorded != "" {
		t.Fatal("sent task despite uncertain commit")
	}
}

func TestNeverResubmitOnLostReceipt(t *testing.T) {
	f := &fixture{t: t, saveErr: errors.New("store unavailable")}
	w := New(f, f, nil, "scope")
	if err := w.RunOnce(t.Context()); !errors.Is(err, f.saveErr) {
		t.Fatal(err)
	}
	if err := w.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.sent != 1 || f.recorded != "unknown" {
		t.Fatalf("sent=%d, receipt=%s", f.sent, f.recorded)
	}
}
