package starcreate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"relay/internal/config"
)

func localReference(link string) bool {
	objects := config.LocalObjectPrefix()
	if objects == "" || !strings.HasPrefix(link, objects) || unsafeURL.MatchString(link) {
		return false
	}
	u, err := url.Parse(link)
	if err != nil || u.RawPath != "" || !uuid.MatchString(strings.TrimPrefix(u.Path, "/objects/")) {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(q) == 2 && len(q["expires"]) == 1 && q.Get("expires") != "" && len(q["sig"]) == 1 && q.Get("sig") != ""
}

// The local object endpoint verifies the signature and deadline. Its response
// is consumed, not just probed with HEAD. No provider credential is forwarded.
func readReference(ctx context.Context, client *http.Client, link string) (durationMS int64, ok bool) {
	if !localReference(link) {
		return 0, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return 0, false
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > maxDownloadBytes {
		return 0, false
	}
	if fields := res.Header.Values("X-Duration-Ms"); len(fields) == 1 {
		if d, err := strconv.ParseInt(fields[0], 10, 32); err == nil && d > 0 {
			durationMS = d
		}
	}
	n, err := io.Copy(io.Discard, io.LimitReader(res.Body, maxDownloadBytes+1))
	return durationMS, err == nil && n > 0 && n <= maxDownloadBytes
}

type mockModel struct {
	Model, ModelType, BillingMode, PriceUnit, Currency               string
	MinDuration, MaxDuration, MaxPromptLength, OutputCount           int
	MinImages, MinVideos, MinAudios, MaxImages, MaxVideos, MaxAudios int
	MaxReferenceImages                                               *int
	ImageRequired, VideoRequired, AudioRequired                      bool
	Durations                                                        []int
	AspectRatios, Resolutions                                        []string
	AspectRatiosByResolution                                         map[string][]string
	PriceBeans                                                       json.RawMessage
	ResolutionPrices                                                 map[string]json.RawMessage
}

func (m mockModel) batch(media string, q request) int {
	if (m.ModelType != "" && m.ModelType != media) || (m.ModelType == "" && media != "video") ||
		(m.MaxPromptLength > 0 && utf8.RuneCountInString(q.Prompt) > m.MaxPromptLength) {
		return 0
	}
	validCount := func(n, lo, hi int, required bool) bool { return n >= lo && n <= hi && (!required || n > 0) }
	if !validCount(len(q.Images), m.MinImages, m.MaxImages, m.ImageRequired) ||
		!validCount(len(q.Videos), m.MinVideos, m.MaxVideos, m.VideoRequired) ||
		!validCount(len(q.Audios), m.MinAudios, m.MaxAudios, m.AudioRequired) ||
		m.MaxReferenceImages != nil && len(q.Images) > *m.MaxReferenceImages {
		return 0
	}
	ratios, ok := m.AspectRatiosByResolution[q.Resolution]
	if !ok {
		ratios = m.AspectRatios
	}
	if !slices.Contains(ratios, q.Aspect) || (len(m.Resolutions) > 0 && !slices.Contains(m.Resolutions, q.Resolution)) ||
		(len(m.Resolutions) == 0 && q.Resolution != "") {
		return 0
	}
	count := m.OutputCount
	if media == "video" {
		if len(m.Durations) > 0 && !slices.Contains(m.Durations, q.Duration) ||
			len(m.Durations) == 0 && (q.Duration < m.MinDuration || q.Duration > m.MaxDuration) {
			return 0
		}
		count = 1
	}
	if count < 1 || count > 128 || m.Currency != "HAPPY_BEANS" {
		return 0
	}
	return count
}

func (m mockModel) quote(q request, inputSeconds int64) json.Number {
	withVideo := q.Resolution + "_with_video"
	if m.Model == "SEEDANCE_25_PER_SECOND" && len(q.Videos) > 0 {
		if inputSeconds <= 0 || m.ResolutionPrices[withVideo] == nil || m.BillingMode != "PER_SECOND" {
			return ""
		}
	} else {
		inputSeconds = 0
	}
	price := m.PriceBeans
	if len(m.ResolutionPrices) > 0 {
		price = m.ResolutionPrices[q.Resolution]
		if special, ok := m.ResolutionPrices[withVideo]; ok && len(q.Videos) > 0 {
			price = special
		}
	}
	n, ok := new(big.Rat).SetString(decimal(price))
	if !ok || n.Sign() <= 0 {
		return ""
	}
	if m.BillingMode == "PER_SECOND" && m.PriceUnit == "SECOND" && q.Duration > 0 {
		n.Mul(n, big.NewRat(int64(q.Duration)+inputSeconds, 1))
	} else if m.BillingMode != "PER_REQUEST" || m.PriceUnit != "REQUEST" {
		return ""
	}
	return json.Number(strings.TrimRight(strings.TrimRight(n.FloatString(18), "0"), "."))
}

type mockTask struct {
	id, media, model, scenario string
	account, wire              [32]byte
	beans                      json.Number
	count, polls               int
	readyAt                    int64
	seenAt                     int64
}

// Derive terminal status from the durable scenario and poll count. There is
// no independent "complete" flag that could disagree after a restart.
func (t mockTask) state() string {
	if t.polls == 0 {
		if t.scenario == "202" {
			return "RECONCILING"
		}
		return "PENDING"
	}
	step := t.polls
	if t.scenario == "429" {
		step--
	}
	// A simulated first 429 is not a terminal observation, even if the first
	// query only arrived after wall-clock completion.
	if (t.readyAt == 0 && step < 2) || (t.readyAt > 0 && (step < 1 || t.seenAt < t.readyAt)) {
		return "RUNNING"
	}
	switch t.scenario {
	case "fail":
		return "FAILED"
	case "refund":
		return "REFUNDED"
	default:
		return "SUCCEEDED"
	}
}

func (t mockTask) receipt(status string) map[string]any {
	row := map[string]any{"taskId": t.id, "model": t.model, "priceBeans": t.beans, "status": status}
	if status == "SUCCEEDED" {
		links := make([]string, t.count)
		for i := range links {
			links[i] = api + "/mock-content/" + t.id + "/" + strconv.Itoa(i)
		}
		if t.media == "video" {
			row["contentUrl"] = links[0]
		} else {
			row["imageUrls"] = links
		}
	}
	return row
}

type mockServer struct {
	mu             sync.Mutex
	limit          int
	firstPollDelay time.Duration
	wall           bool
	dir            string
	storageFailed  bool
	samples        map[string]string
	tasks          map[string]*mockTask
	events         map[[32]byte]*readyQueue
	models         map[string]mockModel
	files          map[string][]byte
	refs           *http.Client
}

func jsonReply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func mockError(w http.ResponseWriter, status int, code string) {
	jsonReply(w, status, map[string]string{"code": code})
}

func scenario(prompt string) string {
	for _, flag := range []string{"timeout", "202", "429", "fail", "refund", "reject", "submit429"} {
		if strings.Contains(prompt, "["+flag+"]") {
			return flag
		}
	}
	return ""
}

func (s *mockServer) submit(w http.ResponseWriter, r *http.Request, media string, account [32]byte) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil || !uniqueJSON(data) {
		mockError(w, 400, "INVALID_JSON")
		return
	}
	q, err := parseBody(media, data, true)
	if err != nil {
		mockError(w, 422, "INVALID_PARAMETERS")
		return
	}
	sum := sha256.Sum256(append(account[:], q.ID...))
	id := "local_" + hex.EncodeToString(sum[:16])
	digest := sha256.Sum256(data)
	// The identity includes account + request ID, never the prompt. A
	// conflicting replay cannot turn an existing task into a rejection.
	replyExisting := func() bool {
		s.mu.Lock()
		if s.storageFailed {
			s.mu.Unlock()
			mockError(w, 503, "STORAGE_UNAVAILABLE")
			return true
		}
		old, ok := s.tasks[id]
		var snapshot mockTask
		if ok {
			snapshot = *old
		}
		s.mu.Unlock()
		if !ok {
			return false
		}
		if snapshot.wire != digest || snapshot.media != media {
			mockError(w, 409, "CONFLICT")
			return true
		}
		status := snapshot.state()
		code := 201
		if status == "RECONCILING" {
			code = 202
		}
		jsonReply(w, code, snapshot.receipt(status))
		return true
	}
	if replyExisting() {
		return
	}
	m, ok := s.models[q.Model]
	count := m.batch(media, q)
	flag := scenario(q.Prompt)
	if !ok || count == 0 || flag == "reject" {
		mockError(w, 422, "INVALID_PARAMETERS")
		return
	}
	if strings.Contains(q.Prompt, "[stc-reject]") {
		mockError(w, 402, "INSUFFICIENT_BALANCE")
		return
	}
	if flag == "submit429" {
		w.Header().Set("Retry-After", "2")
		mockError(w, 429, "RATE_LIMITED")
		return
	}
	var inputSeconds int64
	for i, group := range [][]string{q.Images, q.Videos, q.Audios} {
		for _, link := range group {
			ms, ok := readReference(r.Context(), s.refs, link)
			chargeClip := i == 1 && m.Model == "SEEDANCE_25_PER_SECOND"
			if !ok || chargeClip && ms <= 0 {
				mockError(w, 422, "INVALID_PARAMETERS")
				return
			}
			// This specific tariff rounds each reference before summing.
			if chargeClip {
				inputSeconds += (ms + 999) / 1000
			}
		}
	}
	price := m.quote(q, inputSeconds)
	if price == "" {
		mockError(w, 422, "INVALID_PARAMETERS")
		return
	}
	task := mockTask{id: id, media: media, model: q.Model, scenario: flag, account: account, wire: digest, beans: price, count: count}
	if s.wall {
		seconds := 30
		if _, tail, ok := strings.Cut(q.Prompt, "[wall="); ok {
			value, _, _ := strings.Cut(tail, "]")
			n, err := strconv.Atoi(value)
			if err != nil || n < 30 || n > 600 {
				mockError(w, 422, "INVALID_WALL_TIME")
				return
			}
			seconds = n
		}
		task.readyAt = time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()
	}
	initial := task.receipt("PENDING")
	s.mu.Lock()
	if s.tasks[id] != nil {
		s.mu.Unlock()
		replyExisting()
		return
	}
	// Count durable nonterminal tasks, not HTTP requests. A replay handled
	// above never consumes a second slot, including after a process restart.
	if s.limit > 0 {
		active := 0
		for _, t := range s.tasks {
			switch t.state() {
			case "PENDING", "RUNNING", "RECONCILING":
				active++
			}
		}
		if active >= s.limit {
			s.mu.Unlock()
			mockError(w, 429, "STATION_FULL")
			return
		}
	}
	if !s.commit(task) {
		s.mu.Unlock()
		mockError(w, 503, "STORAGE_UNAVAILABLE")
		return
	}
	s.mu.Unlock()
	switch flag {
	case "timeout":
		panic(http.ErrAbortHandler) // creation committed, receipt lost
	case "202":
		initial["status"] = "RECONCILING"
		jsonReply(w, 202, initial)
	default:
		jsonReply(w, 201, initial)
	}
}

func (s *mockServer) poll(w http.ResponseWriter, r *http.Request, media string, account [32]byte) {
	s.mu.Lock()
	if s.storageFailed {
		s.mu.Unlock()
		mockError(w, 503, "STORAGE_UNAVAILABLE")
		return
	}
	t := s.tasks[r.PathValue("id")]
	if t == nil || t.account != account || t.media != media {
		s.mu.Unlock()
		mockError(w, 404, "NOT_FOUND")
		return
	}
	snapshot := *t
	switch snapshot.state() {
	case "PENDING", "RUNNING", "RECONCILING":
		snapshot.polls++
		if snapshot.readyAt > 0 {
			snapshot.seenAt = time.Now().UnixMilli()
		}
		if !s.commit(snapshot) {
			s.mu.Unlock()
			mockError(w, 503, "STORAGE_UNAVAILABLE")
			return
		}
	}
	s.mu.Unlock()
	if s.firstPollDelay > 0 && snapshot.polls == 1 {
		select {
		case <-time.After(s.firstPollDelay):
		case <-r.Context().Done():
			return
		}
	}
	if snapshot.scenario == "429" && snapshot.polls == 1 {
		w.Header().Set("Retry-After", "2")
		mockError(w, 429, "RATE_LIMITED")
		return
	}
	jsonReply(w, 200, snapshot.receipt(snapshot.state()))
}

func (s *mockServer) content(w http.ResponseWriter, r *http.Request, account [32]byte) {
	idx, err := strconv.Atoi(r.PathValue("idx"))
	s.mu.Lock()
	t := s.tasks[r.PathValue("id")]
	if s.storageFailed || err != nil || t == nil || t.state() != "SUCCEEDED" || t.account != account || idx < 0 || idx >= t.count {
		s.mu.Unlock()
		mockError(w, 404, "NOT_FOUND")
		return
	}
	data := s.files[t.media]
	s.mu.Unlock()
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// Mock is an in-memory development upstream. Mount it only on loopback.
// Data is scoped to the nonempty mock Bearer token and lost on restart.
func Mock(catalog []byte, video, image []byte) http.Handler {
	return mockWithTransport(catalog, video, image, &http.Transport{IdleConnTimeout: 30 * time.Second, DisableCompression: true})
}

func mockWithTransport(catalog, video, image []byte, transport http.RoundTripper) http.Handler {
	return newMockServer(video, image, transport).handler(catalog)
}

func newMockServer(video, image []byte, transport http.RoundTripper) *mockServer {
	s := &mockServer{tasks: make(map[string]*mockTask), models: make(map[string]mockModel),
		files: map[string][]byte{"video": video, "image": image},
		refs:  &http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: noRedirect}}
	return s
}

func (s *mockServer) handler(catalog []byte) http.Handler {
	var models []mockModel
	if uniqueJSON(catalog) && json.Unmarshal(catalog, &models) == nil {
		for _, m := range models {
			s.models[m.Model] = m
		}
	}
	mux := http.NewServeMux()
	type endpoint func(http.ResponseWriter, *http.Request, [32]byte)
	handle := func(pattern string, f endpoint) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			k, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || strings.TrimSpace(k) == "" {
				mockError(w, 401, "UNAUTHORIZED")
				return
			}
			f(w, r, sha256.Sum256([]byte(k)))
		})
	}
	handle("GET "+api+"/models", func(w http.ResponseWriter, r *http.Request, _ [32]byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(catalog)
	})
	for _, media := range []string{"image", "video"} {
		path := api + "/" + media + "s/tasks"
		handle("POST "+path, func(w http.ResponseWriter, r *http.Request, key [32]byte) { s.submit(w, r, media, key) })
		handle("GET "+path+"/{id}", func(w http.ResponseWriter, r *http.Request, key [32]byte) { s.poll(w, r, media, key) })
	}
	handle("GET "+api+"/mock-content/{id}/{idx}", s.content)
	if s.events != nil {
		handle("GET "+MockReadyPath, s.readyStream)
	}
	return mux
}
