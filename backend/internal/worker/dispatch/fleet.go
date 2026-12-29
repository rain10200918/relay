package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"relay/internal/domain/scheduling"
)

// Every batch contains only the stations that passed health and budget
// checks before reservation. Keep all transport and credentials out of SQL.
type Station struct {
	Code   string
	Client Client
}

type FleetRepository interface {
	Recorder
	ReserveFrom(context.Context, []string, scheduling.Prepare) (scheduling.Send, error)
}

// DispatchOne selects a station for the head of the shared fair queue. Even
// identical provider model names on two stations use distinct transports.
func DispatchOne(ctx context.Context, repo FleetRepository, clients map[scheduling.Source]Station, link func(string, string, time.Time) string, mediaReady bool) (bool, error) {
	if len(clients) == 0 {
		return false, nil
	}
	var station Station
	var routes []scheduling.Candidate
	scopes := make([]string, 0, len(clients))
	for src := range clients {
		scopes = append(scopes, src.Scope)
	}
	send, err := repo.ReserveFrom(ctx, scopes, func(route scheduling.Route) (scheduling.Plan, error) {
		if len(route.Input.Refs) > 0 && !mediaReady {
			return scheduling.Plan{}, errors.New("reference gateway offline, deferring dispatch")
		}
		station = clients[route.Source]
		routes = route.Candidates
		if station.Client == nil || len(routes) == 0 || station.Code != routes[0].Site || route.Model != routes[0].Model {
			return scheduling.Plan{}, errors.New("station binding mismatch")
		}
		return scheduling.PreparePlan(route, time.Now(), link, station.Client.Build)
	})
	if err != nil || send.AttemptID == "" {
		return false, err
	}
	if station.Client == nil {
		return false, errors.New("no client for committed dispatch")
	}
	summary, _ := json.Marshal(routes)
	log.Printf("route attempt=%s site=%s model=%s cost=%d candidates=%s", send.AttemptID, station.Code, routes[0].Model, routes[0].Cost, summary)
	return true, submit(ctx, repo, station.Client, send)
}
