package main

import (
	"reflect"
	"testing"
)

func TestRollingWindows(t *testing.T) {
	var b budget
	for now := range 6 {
		for key := range 2 {
			for range 10 {
				if !b.take(now, key, &job{}) {
					t.Fatal("lost legal permit", now, key)
				}
			}
			if b.take(now, key, &job{}) {
				t.Fatal("eleventh permit in a second")
			}
		}
	}
	if w := b.snapshot(59, 1); w.WaitMS != 1000 || w.Remaining != 0 {
		t.Fatal(w)
	}
	if w := b.snapshot(60, 1); w.WaitMS != 0 || w.Remaining != 10 || w.RefillMS != 1000 {
		t.Fatal(w)
	}
	j := &job{}
	if !b.take(60, 1, j) || b.take(64, 1, j) || !b.take(65, 1, j) {
		t.Fatal("task spacing")
	}
}

func TestCooldownAndHistory(t *testing.T) {
	s := station{mode: adaptive, book: newBooks(1), stats: &result{}}
	s.requests = []request{{Length: 5, Runtime: 30}}
	s.start(3)
	s.b.cooldown = 15
	s.tick(14)
	if len(s.active) != 0 || s.h[0].get(14).Samples != 0 {
		t.Fatal("cooldown did not stop dispatch")
	}
	s.tick(15)
	// The first successful observation is delayed until t=90. Only the
	// observable 75s, never the hidden 30s, is available to future requests.
	s.tick(90)
	f := s.h[0].get(100)
	if f.Samples != 1 || f.P50 != 75 || s.h[1].get(100).Samples != 0 {
		t.Fatal("hidden runtime leaked or model mismatch", f)
	}
	if s.h[0].get(86501).Samples != 0 {
		t.Fatal("expired sample retained")
	}
	for i := 1; i <= 150; i++ {
		s.h[0].add(87000+i, i)
	}
	f = s.h[0].get(88000)
	if f.Samples != 128 || f.P50 != 86 || f.P90 != 138 || f.P95 != 144 {
		t.Fatal("quantiles", f)
	}
}

func TestRunReconcilesAndReplays(t *testing.T) {
	c := compare(4, 600, 3)
	if !reflect.DeepEqual(c, compare(4, 600, 3)) {
		t.Fatal("nondeterministic replay")
	}
	for _, r := range c.Runs {
		if !r.Reconciled || r.QueueDeadline != 0 || r.Throttled != 20 || r.OutagePolls == 0 || r.Failed != 64 || r.Success != 2336 || r.Cost != 829285 || r.Sales != 12170500 {
			t.Fatalf("inconsistent totals %s cost=%d sales=%d failed=%d delivered=%d late=%d 429=%d outage=%d", r.Mode, r.Cost, r.Sales, r.Failed, r.Success, r.QueueDeadline, r.Throttled, r.OutagePolls)
		}
		if len(r.Wallets) != 14 || r.Submits != 2400 || r.DuplicateCreates != 2400 || r.DuplicateReceipts != 2400 || r.PeakAccountMinute > 120 || r.PeakKeyMinute > 60 || r.PeakKeySecond > 10 {
			t.Fatal("wallet pool, replay or rate limit violation", r.Mode)
		}
		if r.Mode == legacy && (r.PeakActive > 8 || r.SubmitWhilePollBlocked > 0) {
			t.Fatal("legacy gating")
		}
	}
}
