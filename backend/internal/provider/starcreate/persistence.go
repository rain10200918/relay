package starcreate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errSnapshot = errors.New("starcreate: invalid local task snapshot")

// Keep the on-disk schema independent of the HTTP request. Neither the user
// prompt, reference links, credentials nor sample bytes belong in this file.
type savedTask struct {
	ID, Media, Model, Scenario        string
	AccountHash, WireHash, SampleHash string
	Beans                             json.Number
	Count, Polls                      int
	ReadyAt                           int64 `json:",omitempty"`
	SeenAt                            int64 `json:",omitempty"`
}

type snapshot struct {
	Version  int
	Record   savedTask
	Checksum string
}

func digestText(data []byte) string {
	d := sha256.Sum256(data)
	return hex.EncodeToString(d[:])
}

// PersistentMock is the single-process loopback upstream with restart support.
// Its dedicated state directory must not be shared by concurrent servers.
// Reject corrupt records instead of silently losing the idempotency ledger.
func PersistentMock(catalog, video, image []byte, dir string) (http.Handler, error) {
	return PersistentStation(catalog, video, image, dir, 0)
}

// PersistentStation optionally enforces the upstream's independent task cap.
func PersistentStation(catalog, video, image []byte, dir string, limit int) (http.Handler, error) {
	return TimedStation(catalog, video, image, dir, limit, 0)
}

// TimedStation models heterogeneous first status response times in the lab.
func TimedStation(catalog, video, image []byte, dir string, limit int, delay time.Duration) (http.Handler, error) {
	return Simulation(catalog, video, image, dir, limit, delay, false)
}

// Simulation can use durable wall-clock completion rather than number of polls.
func Simulation(catalog, video, image []byte, dir string, limit int, delay time.Duration, wall bool) (http.Handler, error) {
	return simulation(catalog, video, image, dir, limit, delay, wall, false)
}

// EventSimulation is a wall-clock mock with optional notification delivery.
// Only a subsequent authenticated status query can produce a terminal receipt.
func EventSimulation(catalog, video, image []byte, dir string, delay time.Duration) (http.Handler, error) {
	return simulation(catalog, video, image, dir, 0, delay, true, true)
}

func simulation(catalog, video, image []byte, dir string, limit int, delay time.Duration, wall, events bool) (http.Handler, error) {
	if dir == "" || delay < 0 || delay > 4*time.Second {
		return nil, errSnapshot
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return nil, errSnapshot
	}
	s := newMockServer(video, image, &http.Transport{IdleConnTimeout: 30 * time.Second, DisableCompression: true})
	s.wall = wall
	if events {
		s.events = make(map[[32]byte]*readyQueue)
	}
	s.limit = limit
	s.firstPollDelay = delay
	s.dir = dir
	s.samples = map[string]string{"video": digestText(video), "image": digestText(image)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "local_") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
			return nil, errSnapshot
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		t, ok := s.restore(entry.Name(), data)
		if !ok {
			return nil, errSnapshot
		}
		s.install(t)
	}
	return s.handler(catalog), nil
}

func (s *mockServer) restore(filename string, data []byte) (mockTask, bool) {
	var snap snapshot
	if !uniqueJSON(data) || json.Unmarshal(data, &snap) != nil || snap.Version != 1 {
		return mockTask{}, false
	}
	r := snap.Record
	raw, err := json.Marshal(r)
	if err != nil || digestText(raw) != snap.Checksum || filename != r.ID+".json" || len(r.ID) != 38 || !taskID.MatchString(r.ID) ||
		r.SampleHash == "" || r.SampleHash != s.samples[r.Media] || r.Model == "" || !amount.MatchString(string(r.Beans)) ||
		r.Count < 1 || r.Count > 128 || (r.Media == "video" && r.Count != 1) || r.Polls < 0 || r.ReadyAt < 0 || r.SeenAt < 0 || (r.ReadyAt > 0) != s.wall || r.ReadyAt == 0 && r.Polls > 2 && !(r.Scenario == "429" && r.Polls == 3) {
		return mockTask{}, false
	}
	switch r.Scenario {
	case "", "timeout", "202", "429", "fail", "refund":
	default:
		return mockTask{}, false
	}
	var account, wire [32]byte
	if len(r.AccountHash) != 64 || len(r.WireHash) != 64 {
		return mockTask{}, false
	}
	if _, err = hex.Decode(account[:], []byte(r.AccountHash)); err != nil {
		return mockTask{}, false
	}
	if _, err = hex.Decode(wire[:], []byte(r.WireHash)); err != nil {
		return mockTask{}, false
	}
	return mockTask{id: r.ID, media: r.Media, model: r.Model, scenario: r.Scenario, account: account, wire: wire,
		beans: r.Beans, count: r.Count, polls: r.Polls, readyAt: r.ReadyAt, seenAt: r.SeenAt}, true
}

// Called under s.mu. Do not expose an accepted request or poll transition
// until the replacement and directory entry are durable. A failed fsync may
// be ambiguous, so stop advancing state until the next verified startup.
func (s *mockServer) commit(t mockTask) bool {
	if s.storageFailed {
		return false
	}
	if s.dir != "" {
		record := savedTask{ID: t.id, Media: t.media, Model: t.model, Scenario: t.scenario,
			AccountHash: hex.EncodeToString(t.account[:]), WireHash: hex.EncodeToString(t.wire[:]),
			SampleHash: s.samples[t.media], Beans: t.beans, Count: t.count, Polls: t.polls, ReadyAt: t.readyAt, SeenAt: t.seenAt}
		raw, err := json.Marshal(record)
		if err != nil || len(s.files[t.media]) == 0 || s.persist(snapshot{1, record, digestText(raw)}) != nil {
			s.storageFailed = true
			return false
		}
	}
	s.install(t)
	return true
}

func (s *mockServer) persist(snap snapshot) error {
	data, err := json.Marshal(snap)
	if err != nil || len(data) > 8192 {
		return errSnapshot
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(s.dir, snap.Record.ID+".json")); err != nil {
		return err
	}
	return dir.Sync()
}
