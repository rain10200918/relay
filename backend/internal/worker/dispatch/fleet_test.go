package dispatch

import (
	"context"
	"errors"
	"slices"
	"testing"

	"relay/internal/domain/scheduling"
)

type fleetTest struct {
	*fixture
	chosen scheduling.Source
}

func (r *fleetTest) ReserveFrom(ctx context.Context, scopes []string, prepare scheduling.Prepare) (scheduling.Send, error) {
	if len(scopes) != 2 || !slices.Contains(scopes, "a") || !slices.Contains(scopes, "b") {
		r.t.Fatalf("unknown scope set: %v", scopes)
	}
	if r.idle {
		return scheduling.Send{}, nil
	}
	r.idle = true
	plan, err := prepare(scheduling.Route{Media: "video", Model: "up", Source: r.chosen,
		Candidates: []scheduling.Candidate{{Site: "B", Model: "up", Cost: 1000}, {Site: "A", Model: "up", Cost: 2000}}})
	if err != nil {
		return scheduling.Send{}, err
	}
	body, err := plan.Render("original")
	if err != nil {
		return scheduling.Send{}, err
	}
	r.committed = r.commitErr == nil
	return scheduling.Send{AttemptID: "attempt", Media: "video", Body: body}, r.commitErr
}

func TestFleetBindsPermitToSelectedCredential(t *testing.T) {
	for _, test := range []struct {
		name               string
		badKey, commitLost bool
	}{
		{name: "unknown POST never switches sites"},
		{name: "unknown key blocks permit", badKey: true},
		{name: "unknown database commit blocks send", commitLost: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, b := scheduling.Source{Scope: "a", Credential: "ka"}, scheduling.Source{Scope: "b", Credential: "kb"}
			primary, secondary := &fixture{t: t}, &fixture{t: t}
			repo := &fleetTest{fixture: secondary, chosen: b}
			if test.badKey {
				repo.chosen.Credential = a.Credential
			}
			if test.commitLost {
				repo.commitErr = errors.New("ambiguous commit")
			}
			clients := map[scheduling.Source]Station{a: {Code: "A", Client: primary}, b: {Code: "B", Client: secondary}}
			sent, err := DispatchOne(t.Context(), repo, clients, nil, true)
			if test.badKey || test.commitLost {
				if sent || err == nil || primary.sent+secondary.sent != 0 {
					t.Fatalf("ambiguous state authorized a request: %v, %v", sent, err)
				}
				return
			}
			if !sent || err != nil || secondary.sent != 1 || primary.sent != 0 || repo.recorded != "unknown" {
				t.Fatalf("wrong transport or receipt: %v, %v", sent, err)
			}
			sent, err = DispatchOne(t.Context(), repo, clients, nil, true)
			if sent || err != nil || secondary.sent != 1 || primary.sent != 0 {
				t.Fatal("unknown POST retried across sites")
			}
		})
	}
}
