package asset

import (
	"relay/internal/domain/media"
	"testing"
)

func TestStationRejectsUnknownOrMismatchedOwner(t *testing.T) {
	s := NewStation(nil, "node", "STC-01", map[string]*Repository{"alice": New(nil, "bob", "node")})
	for _, tenant := range []string{"", "carol", "alice"} {
		if err := s.Deliver(t.Context(), media.Delivery{TenantID: tenant}, media.Meta{}); err == nil {
			t.Fatalf("unbound tenant %q accepted", tenant)
		}
	}
}
