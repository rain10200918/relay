// Package scheduling describes the durable handoff from selection to execution.
package scheduling

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"relay/internal/dto"
	"relay/internal/provider"
)

// Source binds a budget scope to the single credential that may send and
// poll this route. It never contains the plaintext key.
type Source struct{ Scope, Credential string }

type Candidate struct {
	Site    string   `json:"site"`
	Model   string   `json:"model"`
	Cost    int64    `json:"cost"`
	Metrics *Metrics `json:"metrics,omitempty"`
}

// Route is the compatible, approved version selected inside the reservation
// transaction. The customer-facing model in Input is not the provider model.
type Route struct {
	Source       Source
	Candidates   []Candidate
	Media, Model string
	Input        dto.Input
}

// A plan is built without I/O while the transaction owns the queue ticket.
// Render is called exactly once with the provider ID allocated by that transaction.
type Plan struct {
	Digest string
	Until  time.Time
	Render func(requestID string) ([]byte, error)
}

type Prepare func(Route) (Plan, error)

type Send struct {
	AttemptID, Media string
	Body             []byte
}

type Poll struct {
	Scope, Credential, AttemptID, UpstreamID string
	Owner, Model, Media                      string
	Fence                                    int64
}

func Digest(data []byte) string {
	d := sha256.Sum256(data)
	return hex.EncodeToString(d[:])
}

// PreparePlan freezes all signed links before computing the reservation digest.
// The canonical JSON order must stay compatible with envelopes already in the DB.
func PreparePlan(route Route, now time.Time, link func(string, string, time.Time) string, build func(provider.Request) ([]byte, error)) (Plan, error) {
	until := now.Add(3 * time.Hour)
	links := make(map[string][]string)
	p := route.Input
	for _, ref := range p.Refs {
		links[ref.Type] = append(links[ref.Type], link("GET", ref.ID, until))
	}
	canonical, err := json.Marshal([]any{route.Model, p, links})
	if err != nil {
		return Plan{}, err
	}
	req := provider.Request{
		Media: route.Media, Model: route.Model, Prompt: p.Prompt,
		Resolution: p.Resolution, Aspect: p.Ratio, Duration: p.Duration,
		Images: links["image"], Videos: links["video"], Audios: links["audio"],
	}
	return Plan{
		Digest: Digest(canonical), Until: until,
		Render: func(requestID string) ([]byte, error) {
			wire := req
			wire.RequestID = requestID
			return build(wire)
		},
	}, nil
}
