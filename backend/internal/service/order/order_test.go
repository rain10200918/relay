package order

import (
	"context"
	"errors"
	"testing"

	"relay/internal/domain/pricing"
	"relay/internal/dto"
	"relay/internal/fault"
)

type ledger struct {
	Repository              // unexpected operations fail the test
	online, replay, blocked bool
	durations               []int64
	reads, writes           int
	submitted               dto.Input
	cap                     *int64
	acceptErr               error
}

func (l *ledger) Product(context.Context, string, string, string) (pricing.Product, error) {
	return pricing.Product{ID: "model", Media: "video", Supported: true, Available: l.online, Ratio: "16:9",
		MinSeconds: 4, MaxSeconds: 30, MaxVideos: 2, Billing: "per_second", Unit: 500000, StepMS: 1000, InputUnit: 100000, InputStepMS: 1000}, nil
}

func (l *ledger) Replay(_ context.Context, key, model, op string, in dto.Input, cap *int64) (string, error) {
	if !l.replay {
		return "", nil
	}
	if key != "req-1" || model != "model" || op != pricing.Video {
		return "", errors.New("replay changed identity")
	}
	l.submitted, l.cap = in, cap
	if l.acceptErr != nil {
		return "", l.acceptErr
	}
	return "order-id", nil
}
func (l *ledger) HasOffer(context.Context, string, dto.Input, int64, []int64) (bool, error) {
	return !l.blocked, nil
}
func TestNoCompatibleOffer(t *testing.T) {
	l := &ledger{online: true, blocked: true, durations: []int64{2100, 3200}}
	svc := New(l, nil)
	if _, err := svc.Quote(t.Context(), admission()); !errors.Is(err, pricing.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := svc.Submit(t.Context(), "req-1", pricing.Video, admission()); !errors.Is(err, pricing.ErrUnavailable) || l.writes != 0 {
		t.Fatal(err)
	}
}
func (l *ledger) Durations(context.Context, []dto.Reference) ([]int64, error) {
	l.reads++
	return l.durations, nil
}
func (l *ledger) Accept(_ context.Context, key, model, op string, in dto.Input, cap *int64) (string, error) {
	l.writes++
	l.submitted = in
	l.cap = cap
	if key != "req-1" || model != "model" || op != pricing.Video {
		return "", errors.New("caller changed identity")
	}
	if l.acceptErr != nil {
		return "", l.acceptErr
	}
	return "order-id", nil
}

func admission() dto.Input {
	ref := dto.Reference{Type: "video", Role: "reference_video", ID: "fc0be9df-2244-4d89-b581-53e46afb9790"}
	cap := int64(5700000)
	return dto.Input{Model: "seedance-2.6", Prompt: "demo", Route: "standard", Mode: "generate", Duration: 10, Resolution: "720p",
		Refs: []dto.Reference{ref, ref}, Max: &cap}
}

func TestQuoteIsReadOnlyAndSubmissionUsesOriginalCap(t *testing.T) {
	l := &ledger{online: true, durations: []int64{2100, 3200}}
	s := New(l, nil)
	in := admission()
	quote, err := s.Quote(t.Context(), in)
	if err != nil || quote.Authorized != *in.Max || l.reads != 1 || l.writes != 0 {
		t.Fatalf("quote %+v %v ledger %+v", quote, err, l)
	}
	id, err := s.Submit(t.Context(), "req-1", pricing.Video, in)
	if err != nil || id != "order-id" || l.reads != 2 || l.writes != 1 || l.cap != in.Max {
		t.Fatalf("id %s %v ledger %+v", id, err, l)
	}
	if l.submitted.Max != nil || l.submitted.Route != "" || l.submitted.Mode != "" || l.submitted.Ratio != "" || len(l.submitted.Refs) != 2 {
		t.Fatalf("changed digest input %+v", l.submitted)
	}
}

func TestReplayWhilePausedStillVerifiesDigest(t *testing.T) {
	in := admission()
	l := &ledger{}
	s := New(l, nil)
	if _, err := s.Submit(t.Context(), "req-1", pricing.Video, in); !errors.Is(err, pricing.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.Quote(t.Context(), in); !errors.Is(err, pricing.ErrUnavailable) {
		t.Fatal(err)
	}
	if l.reads != 0 || l.writes != 0 {
		t.Fatalf("paused route accepted new order %+v", l)
	}
	l.replay = true
	id, err := s.Submit(t.Context(), "req-1", pricing.Video, in)
	if err != nil || id != "order-id" || l.reads != 0 || l.writes != 0 || l.cap != in.Max {
		t.Fatalf("replay %s %v %+v", id, err, l)
	}
	in.Prompt = "changed"
	l.acceptErr = fault.Conflict
	if _, err := s.Submit(t.Context(), "req-1", pricing.Video, in); !errors.Is(err, fault.Conflict) {
		t.Fatal(err)
	}
	if l.submitted.Prompt != "changed" || l.writes != 0 {
		t.Fatal("replay bypassed digest verification")
	}
}

func TestInvalidLastReferenceAndNoWrites(t *testing.T) {
	l := &ledger{online: true}
	s := New(l, nil)
	in := admission()
	for _, durations := range [][]int64{{2100, 15001}, {2100}} {
		l.durations = durations
		if _, err := s.Submit(t.Context(), "req-1", pricing.Video, in); !errors.Is(err, pricing.ErrFile) {
			t.Fatalf("%v got %v", durations, err)
		}
	}
	in.Refs = append(in.Refs, in.Refs[0])
	if _, err := s.Submit(t.Context(), "req-1", pricing.Video, in); !errors.Is(err, pricing.ErrReference) {
		t.Fatal(err)
	}
	if l.reads != 2 || l.writes != 0 {
		t.Fatalf("unexpected work %+v", l)
	}
}

func TestPauseRaceAtAdmission(t *testing.T) {
	l := &ledger{online: true, durations: []int64{15000, 15000}, acceptErr: pricing.ErrUnavailable}
	s := New(l, nil)
	_, err := s.Submit(t.Context(), "req-1", pricing.Video, admission())
	if !errors.Is(err, pricing.ErrUnavailable) || l.writes != 1 {
		t.Fatalf("admission %v %+v", err, l)
	}
}
