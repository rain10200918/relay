package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMultiLabRequiresDistinctBindings(t *testing.T) {
	dir := t.TempDir()
	k := func(s string) string { return strings.Repeat(s, 64) }
	lab := Lab{Stations: []Station{{false, nil, "STC-01", k("a"), 9011, 8, 3.5, 55}, {false, nil, "STC-02", k("b"), 9016, 6, 3.2, 62}}, Tenants: []LabTenant{{"T01", k("c")}, {"T02", k("d")}}}
	check := func(l Lab, valid bool) {
		raw, _ := json.Marshal(l)
		if err := os.WriteFile(filepath.Join(dir, "lab.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		val, err := LoadLab(dir)
		if (err == nil && val != nil) != valid {
			t.Fatal("invalid lab validation")
		}
	}
	t.Setenv("RELAY_MULTI_LAB", "")
	if l, err := LoadLab(dir); err != nil || l != nil {
		t.Fatal("lab is opt-in")
	}
	t.Setenv("RELAY_MULTI_LAB", "1")
	check(lab, true)
	for _, policy := range []string{"", "cost", "speed", "balanced"} {
		adaptive := lab
		adaptive.Adaptive, adaptive.Policy = true, policy
		check(adaptive, true)
		got, err := LoadLab(dir)
		want := policy
		if want == "" {
			want = "cost"
		}
		if err != nil || got.Policy != want {
			t.Fatalf("policy %q expected %q, got %v, err %v", policy, want, got, err)
		}
	}
	check(Lab{Adaptive: true, Policy: "invalid", Stations: lab.Stations, Tenants: lab.Tenants}, false)
	lab.Stations[1].Port = 9011
	check(lab, false)
	lab.Stations[1].Port = 9016
	lab.Stations[1].Key = k("c")
	check(lab, false)
	lab.Stations[1].Key = k("a")
	check(lab, false)
}
