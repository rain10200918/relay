package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"relay/internal/config"
	"relay/internal/lifecycle"
	"relay/internal/provider/pokoo"
	"relay/internal/provider/starcreate"
)

type responseCode struct {
	http.ResponseWriter
	status int
}

func (w *responseCode) WriteHeader(code int)        { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *responseCode) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Each process has only its own synthetic Key, catalog and receipt directory.
// A marker can disable new orders independently from polling existing ones.
func serveStation(ctx context.Context, p config.Topology, video, image []byte) error {
	addr := p.Bind(p.Mock)
	dir := filepath.Join(".run", "station-"+os.Getenv("RELAY_LISTEN_PORT"))
	data, err := os.ReadFile(filepath.Join(dir, "station.json"))
	if err != nil {
		return err
	}
	var st config.Station
	if json.Unmarshal(data, &st) != nil || !st.Valid() || addr != "127.0.0.1:"+strconv.Itoa(st.Port) {
		return errors.New("invalid station binding")
	}
	catalog, err := os.ReadFile(filepath.Join(dir, "catalog.json"))
	if err != nil {
		return err
	}
	if st.Adapter() == "pokoo" {
		mock, err := pokoo.PersistentMock(catalog, video, filepath.Join(dir, "pokoo-receipts"), st.Key)
		if err != nil {
			return err
		}
		return lifecycle.Serve(ctx, addr, mock)
	}
	delay := 0
	if raw := os.Getenv("RELAY_MOCK_FIRST_POLL_MS"); raw != "" {
		delay, err = strconv.Atoi(raw)
		if err != nil || delay < 0 || delay > 4000 {
			return errors.New("invalid mock poll delay")
		}
	}
	wall := os.Getenv("RELAY_MOCK_DURATION") == "wall"
	limit := st.Limit
	if wall {
		limit = 0
	} // StarCreate has no independent video generation cap.
	events := wall && os.Getenv("RELAY_MOCK_EVENTS") == "1"
	receipts := filepath.Join(dir, "receipts")
	firstPoll := time.Duration(delay) * time.Millisecond
	var fixture http.Handler
	if events {
		fixture, err = starcreate.EventSimulation(catalog, video, image, receipts, firstPoll)
	} else {
		fixture, err = starcreate.Simulation(catalog, video, image, receipts, limit, firstPoll, wall)
	}
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	unavailable := func(flag string) bool { _, err := os.Stat(filepath.Join(dir, flag)); return !os.IsNotExist(err) }
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if unavailable("unhealthy") || unavailable("reject") {
			http.Error(w, "degraded", 503)
			return
		}
		lifecycle.Health("mock", "")(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		valid := 0
		for _, cred := range st.Credentials() {
			valid |= subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+cred.Key))
		}
		if valid != 1 || len(r.Header.Values("Authorization")) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		if events && r.Method == http.MethodGet && r.URL.Path == starcreate.MockReadyPath {
			if unavailable("events-off") {
				http.Error(w, "events unavailable", http.StatusServiceUnavailable)
				return
			}
			// HTTP shutdown waits for live handlers. Cancel long-lived streams
			// on process shutdown as well as on a client disconnect.
			stream, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
			r = r.WithContext(stream)
		}
		if r.Method == "POST" && unavailable("reject") {
			log.Print("POST rejected during outage")
			http.Error(w, "unavailable", 503)
			return
		}
		rw := &responseCode{w, 200}
		fixture.ServeHTTP(rw, r)
		if r.Method == "POST" || rw.status >= 400 {
			log.Printf("station=%s method=%s status=%d", st.Code, r.Method, rw.status)
		}
	})
	return lifecycle.Serve(ctx, addr, mux)
}
