package ratelimit

import (
	"reflect"
	"testing"
	"time"

	"relay/internal/domain/scheduling"
)

func TestFourWindowsShareScope(t *testing.T) {
	got := keys(scheduling.Poll{Scope: "A", Credential: "C", AttemptID: "T"})
	want := []string{"relay:{A}:minute", "relay:{A}:C:minute", "relay:{A}:C:second", "relay:{A}:C:task:T", "relay:{A}:cool"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestMalformedBudgetNeverGrantsPermit(t *testing.T) {
	for _, row := range [][]int64{nil, {1, 0}, {1, 0, 2}, {1, 1, 0}, {9, 0, 0}, {0, -2, 1}, {0, 10, 0}, {0, 1 << 62, 2}} {
		if ok, _, err := decision(row); ok || err == nil {
			t.Errorf("unexpected decision for %v", row)
		}
	}
	if ok, d, err := decision([]int64{1, 0, 0}); !ok || d != 0 || err != nil {
		t.Fatalf("permit: %v %v %v", ok, d, err)
	}
	if ok, d, err := decision([]int64{0, 280, 4}); ok || d != 280*time.Millisecond || err != nil {
		t.Fatalf("cooldown: %v %v %v", ok, d, err)
	}
}
