package pokoo

import (
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Mock simulates a local vendor with isolated balances and task IDs per
// bearer token. State lives only for the lifetime of this process. No body,
// prompt, secret or signed URL is returned by its test-only stats endpoint.
func Mock(catalog, video []byte, keys ...string) http.Handler {
	h, err := newMock(catalog, video, "", keys...)
	if err != nil {
		return http.NotFoundHandler()
	}
	return h
}

func newMock(catalog, video []byte, dir string, keys ...string) (http.Handler, error) {
	s := &simulator{video: video, refs: transport(true),
		accounts: map[string]*account{}, catalog: map[string]entry{}}
	s.refs.Timeout = 10 * time.Second
	for _, key := range keys {
		if !mockKey.MatchString(key) || s.accounts["Bearer "+key] != nil {
			return nil, errConfig
		}

		s.accounts["Bearer "+key] = &account{tasks: map[string]*task{}, balance: big.NewRat(100000, 1)}
	}
	var entries []entry
	if !uniqueJSON(catalog) || json.Unmarshal(catalog, &entries) != nil {
		return nil, errCatalog
	}
	for _, e := range entries {
		if _, ok := s.catalog[e.Model]; ok || !e.valid() {
			return nil, errCatalog
		}
		s.catalog[e.Model] = e
		s.models = append(s.models, e.native())
	}
	if len(s.catalog) == 0 || len(s.accounts) == 0 || len(video) == 0 {
		return nil, errConfig
	}
	if dir != "" {
		if err := s.restore(dir); err != nil {
			return nil, err
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		for _, a := range s.accounts {
			if !a.lock(w) {
				return
			}
			a.Unlock()
		}
		reply(w, 200, map[string]string{"service": "mock", "mode": "mock", "status": "ok"})
	})
	auth := func(path string, f func(http.ResponseWriter, *http.Request, *account)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			a := s.accounts[r.Header.Get("Authorization")]
			if a == nil || len(r.Header.Values("Authorization")) != 1 {
				reject(w, 401)
				return
			}
			f(w, r, a)
		})
	}
	auth("GET /v1/models", func(w http.ResponseWriter, _ *http.Request, a *account) {
		if !a.lock(w) {
			return
		}
		a.Unlock()
		reply(w, 200, map[string]any{"object": "list", "data": s.models})
	})
	auth("GET /v1/balance", func(w http.ResponseWriter, _ *http.Request, a *account) {
		if !a.lock(w) {
			return
		}
		b := Balance{Points: format(a.balance), CNY: format(new(big.Rat).Quo(a.balance, big.NewRat(10, 1))), PointsPerYuan: 10, Spendable: a.balance.Sign() > 0}
		a.Unlock()
		reply(w, 200, b)
	})
	auth("GET /mock-stats", func(w http.ResponseWriter, _ *http.Request, a *account) {
		if !a.lock(w) {
			return
		}
		tasks := make([]task, 0, len(a.tasks))
		for _, t := range a.tasks {
			snapshot := *t
			snapshot.Times = slices.Clone(t.Times)
			tasks = append(tasks, snapshot)
		}
		stats := map[string]any{"submits": a.submits, "downloads": a.downloads, "tasks": tasks}
		a.Unlock()
		reply(w, 200, stats)
	})
	auth("POST /v1/videos", s.create)
	auth("GET /v1/videos/{id}", s.poll)
	auth("GET /v1/videos/{id}/content", s.download)
	auth("GET /api/media/{id}", s.download)
	return mux, nil
}

type simulator struct {
	video    []byte
	refs     *http.Client
	accounts map[string]*account
	models   []Model
	catalog  map[string]entry
}

type account struct {
	sync.Mutex
	store              *journal
	tasks              map[string]*task
	balance            *big.Rat
	submits, downloads int
}

type task struct {
	ID         string      `json:"id"`
	Model      string      `json:"model"`
	Media      string      `json:"media"`
	Scenario   string      `json:"scenario"`
	Polls      int         `json:"polls"`
	Times      []int64     `json:"poll_ms"`
	References int         `json:"references"`
	Points     json.Number `json:"points"`
	State      string      `json:"state"`
	// Only tagged simulations use wall time. Omit these fields for existing
	// tasks so version-1 snapshots retain their original encoding and checksum.
	CreatedMS int64 `json:"created_ms,omitempty"`
	ReadyMS   int64 `json:"ready_ms,omitempty"`
}

func (e entry) valid() bool {
	if e.Model == "" || e.Count != 1 || e.Currency != "KOKO_POINTS" || !positive(e.Price) || len(e.Resolutions) == 0 || len(e.Ratios) == 0 ||
		!reviewed(e.Model) || e.Type != "video" || e.Images < 0 || e.Videos < 0 || e.Audios < 0 {
		return false
	}
	for _, res := range e.Resolutions {
		if e.Prices[res] != e.Price {
			return false
		}
	}
	return e.Billing == "PER_REQUEST" && e.Unit == "REQUEST"
}

func (e entry) native() Model {
	out := Model{ID: e.Model, Name: e.Name, Category: e.Type, EngineFamily: "mock-" + e.Type, Status: "online", Available: true,
		BillingMode: "per_task", Points: e.Price, PriceCNY: format(new(big.Rat).Quo(decimal(e.Price), big.NewRat(10, 1))),
		PricingType: "standard", SpecHash: e.fingerprint()}
	summary := spec{Durations: e.Durations, Min: e.Min, Max: e.Max, Images: e.Images, Videos: e.Videos, Audios: e.Audios, Ratios: e.Ratios}
	for _, r := range e.Resolutions {
		summary.Resolutions = append(summary.Resolutions, strings.ToUpper(r))
	}
	out.SpecSummary, _ = json.Marshal(summary)
	return out
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func reject(w http.ResponseWriter, status int) {
	if status == 429 {
		w.Header().Set("Retry-After", "2")
	}
	reply(w, status, map[string]any{"error": map[string]string{"message": http.StatusText(status)}})
}

// Only consume signed Relay reference URLs verified by parse. Never forward
// the upstream credential to the media gateway.
func (s *simulator) read(ctx context.Context, link string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return false
	}
	r, err := s.refs.Do(req)
	if err != nil {
		return false
	}
	defer r.Body.Close()
	if r.StatusCode != 200 || r.ContentLength > maxDownload {
		return false
	}
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, maxDownload+1))
	return err == nil && n > 0 && n <= maxDownload
}

func (s *simulator) create(w http.ResponseWriter, r *http.Request, a *account) {
	media := "video"
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		reject(w, 400)
		return
	}
	q, err := parse(media, data, true)
	e, ok := s.catalog[q.Model]
	if err != nil || !ok || !q.fits(e) {
		reject(w, 400)
		return
	}
	var seconds int
	if _, tail, set := strings.Cut(q.Prompt, "[wall="); set {
		v, _, closed := strings.Cut(tail, "]")
		seconds, err = strconv.Atoi(v)
		if !closed || err != nil || seconds < 30 || seconds > 600 {
			reject(w, 422)
			return
		}
	}
	if !a.lock(w) {
		return
	}
	a.submits++
	if !a.commit(w) {
		return
	}
	if strings.Contains(q.Prompt, "[pok-reject]") {
		reject(w, 402)
		return
	}
	var flag string
	for _, scenario := range []string{"fail", "429", "submit429", "reject", "timeout", "balance", "running", "noinvoice"} {
		if strings.Contains(q.Prompt, "["+scenario+"]") {
			flag = scenario
			break
		}
	}
	switch flag {
	case "submit429":
		reject(w, 429)
		return
	case "reject":
		reject(w, 400)
		return
	case "balance":
		reject(w, 402)
		return
	}
	for _, refs := range [][]string{q.Images, q.Videos, q.Audios} {
		for _, link := range refs {
			if !s.read(r.Context(), link) {
				reject(w, 400)
				return
			}
		}
	}
	cost := decimal(e.Price)
	t := task{ID: "tsk_" + uuid.NewString(), Model: q.Model, Media: media, Scenario: flag, State: "submitting", Points: format(cost),
		References: len(q.Images) + len(q.Videos) + len(q.Audios), Times: []int64{}}
	if !a.lock(w) {
		return
	}
	if a.balance.Cmp(cost) < 0 {
		a.Unlock()
		reject(w, 402)
		return
	}
	if seconds > 0 {
		t.CreatedMS = time.Now().UnixMilli()
		t.ReadyMS = t.CreatedMS + int64(seconds)*1000
	}
	a.balance.Sub(a.balance, cost)
	a.tasks[t.ID] = &t
	snapshot := t
	if !a.commit(w) {
		return
	}
	if flag == "timeout" {
		panic(http.ErrAbortHandler)
	}
	reply(w, 200, snapshot.response())
}

func (t task) response() map[string]any {
	result := map[string]any{"id": t.ID, "status": t.State, "model": t.Model}
	if t.Scenario != "noinvoice" {
		result["mock_charge_points"] = t.Points
	}
	if t.State == "completed" {
		result["download_url"] = "/v1/videos/" + t.ID + "/content?download=1"
	} else if t.State == "failed" {
		result["error"] = "simulated failure"
	}
	return result
}

func (s *simulator) poll(w http.ResponseWriter, r *http.Request, a *account) {
	if !a.lock(w) {
		return
	}
	t := a.tasks[r.PathValue("id")]
	if t == nil || t.Media != "video" {
		a.Unlock()
		reject(w, 404)
		return
	}
	now := time.Now().UnixMilli()
	if t.ReadyMS > 0 {
		// A wall-clock correction must never reopen a terminal task or
		// trigger a second refund. Keep this receipt's times monotonic.
		now = max(now, t.CreatedMS)
		if t.Polls > 0 {
			now = max(now, t.Times[t.Polls-1])
		}
	}
	t.Polls++
	t.Times = append(t.Times, now)
	if t.Scenario == "429" && t.Polls == 1 {
		if !a.commit(w) {
			return
		}
		reject(w, 429)
		return
	}
	next := t.expectedState()
	if next == "failed" && t.State != next {
		a.balance.Add(a.balance, decimal(t.Points))
	}
	t.State = next
	snapshot := *t
	if !a.commit(w) {
		return
	}
	reply(w, 200, snapshot.response())
}

func (s *simulator) download(w http.ResponseWriter, r *http.Request, a *account) {
	if !a.lock(w) {
		return
	}
	t := a.tasks[r.PathValue("id")]
	if t == nil || t.State != "completed" {
		a.Unlock()
		reject(w, 404)
		return
	}
	a.downloads++
	data := s.video
	if !a.commit(w) {
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	_, _ = w.Write(data)
}
