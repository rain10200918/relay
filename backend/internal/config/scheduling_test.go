package config

import (
	"strconv"
	"strings"
	"testing"
)

func TestStandaloneSchedule(t *testing.T) {
	for _, c := range []struct {
		policy, limit string
		valid         bool
	}{
		{"", "", true}, {"", "96", true}, {"cost", "17", true}, {"speed", "1", true},
		{"cost", "", true}, {"speed", "", true}, {"balanced", "", true},
		{"balanced", "10000", true}, {"bad", "1", false}, {"cost", "-1", false}, {"balanced", "10001", false},
	} {
		t.Setenv("RELAY_DISPATCH_POLICY", c.policy)
		t.Setenv("RELAY_MAX_INFLIGHT", c.limit)
		policy, limit, err := SingleSchedule()
		if (err == nil) != c.valid {
			t.Fatalf("%+v %v", c, err)
		}
		if !c.valid {
			continue
		}
		want := c.policy
		if want == "" {
			want = "cost"
		}
		wantLimit, _ := strconv.Atoi(c.limit)
		if policy != want || limit != wantLimit || SingleAdaptive() != (c.limit != "" || c.policy != "") {
			t.Fatalf("%+v got policy %s, limit %d, adaptive %v", c, policy, limit, SingleAdaptive())
		}
	}
}
func TestCredentialIsolation(t *testing.T) {
	a := Station{Code: "STC-04", Key: strings.Repeat("a", 64), Extra: []LabCredential{{Alias: "K-04-02", Wallet: "dedicated", Key: strings.Repeat("b", 64)}}}
	keys := a.Credentials()
	if len(keys) != 2 || keys[0].Alias != "K-04" || keys[0].Wallet != "shared" || keys[1].Wallet != "dedicated" {
		t.Fatal("incorrect primary binding")
	}
	keys[1].Key = "changed"
	if a.Extra[0].Key == "changed" {
		t.Fatal("credential list not copied")
	}
}
