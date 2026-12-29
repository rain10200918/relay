package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"relay/internal/config"
	"relay/internal/domain/scheduling"
	"relay/internal/dto"
	"relay/internal/worker/dispatch"
)

type reservation struct {
	dispatch.Repository
	route  scheduling.Route
	leases int
}

func (r *reservation) Reserve(ctx context.Context, scope string, prepare scheduling.Prepare) (scheduling.Send, error) {
	r.leases++
	_, err := prepare(r.route)
	return scheduling.Send{}, err
}
func TestGuardBlocksOnlyRiskySubmission(t *testing.T) {
	repo := &reservation{}
	g := guarded(repo, config.Topology{})
	g.checked = time.Now().Add(time.Minute)
	ready := errors.New("reached preparation")
	try := func() error {
		_, err := g.Reserve(t.Context(), "local", func(scheduling.Route) (scheduling.Plan, error) { return scheduling.Plan{}, ready })
		return err
	}
	if err := try(); err != nil || repo.leases != 0 {
		t.Fatal("spent permit while upstream was offline")
	}
	g.upstream = true
	if !errors.Is(try(), ready) {
		t.Fatal("text-only request shouldn't require media gateway")
	}
	repo.route.Input.Refs = []dto.Reference{{Type: "image"}}
	if err := try(); err == nil || errors.Is(err, ready) {
		t.Fatal("reference request reached unavailable gateway")
	}
	g.media = true
	if !errors.Is(try(), ready) {
		t.Fatal("reference still blocked after recovery")
	}
}
