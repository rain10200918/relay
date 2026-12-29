package recovery

import (
	"context"
	"errors"
	"testing"
)

type store struct {
	steps     string
	expiryErr error
}

func (s *store) RecoverDispatch(context.Context) error { s.steps += "recover "; return nil }
func (s *store) ExpireOrders(context.Context) error    { s.steps += "expire "; return s.expiryErr }
func (s *store) RequeueWaiting(context.Context) error  { s.steps += "requeue"; return nil }

func TestRecoveryPrecedesRequeue(t *testing.T) {
	s := &store{}
	if err := New(s).RunOnce(t.Context()); err != nil || s.steps != "recover expire requeue" {
		t.Fatal(s.steps, err)
	}
	s = &store{expiryErr: errors.New("database unavailable")}
	if err := New(s).RunOnce(t.Context()); !errors.Is(err, s.expiryErr) || s.steps != "recover expire " {
		t.Fatal(s.steps, err)
	}
}
