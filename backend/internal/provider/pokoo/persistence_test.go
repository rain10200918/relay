package pokoo

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"relay/internal/pokoodata"
)

func persistentServer(t *testing.T, dir string) (*Client, func()) {
	t.Helper()
	h, err := PersistentMock(pokoodata.Catalog, []byte("mp4"), dir, keyA)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(s.URL+"/v1", keyA)
	if err != nil {
		t.Fatal(err)
	}
	return c, s.Close
}
func TestDurableMockReceipts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pokoo")
	a, closeA := persistentServer(t, dir)
	q := video("KOKO-seedance-2.6", "[429] private-user-input")
	accepted := send(t, a, q)
	q.Prompt = "[fail]"
	failed := send(t, a, q)
	first, err := a.PollFor(t.Context(), "video", accepted.ID, q.Model, 1)
	if err != nil || first.Status != "throttled" {
		t.Fatal(first, err)
	}
	closeA()
	b, closeB := persistentServer(t, dir)
	if x, err := b.Balance(t.Context()); err != nil || x.Points != "99880" {
		t.Fatal(x, err)
	}
	second, err := b.PollFor(t.Context(), "video", accepted.ID, q.Model, 1)
	if err != nil || second.Status != "succeeded" || second.Beans != "60" {
		t.Fatal(second, err)
	}
	download(t, b, second.URL, "mp4")
	if x, err := b.PollFor(t.Context(), "video", failed.ID, q.Model, 1); err != nil || x.Status != "refunded" {
		t.Fatal(x, err)
	}
	closeB()
	c, closeC := persistentServer(t, dir)
	if x, err := c.PollFor(t.Context(), "video", failed.ID, q.Model, 1); err != nil || x.Status != "refunded" {
		t.Fatal(x, err)
	}
	if x, err := c.Balance(t.Context()); err != nil || x.Points != "99940" {
		t.Fatal(x, err)
	}
	download(t, c, "/v1/videos/"+accepted.ID+"/content", "mp4")
	req, _ := http.NewRequestWithContext(t.Context(), "GET", c.origin+"/mock-stats", nil)
	req.Header.Set("Authorization", "Bearer "+keyA)
	r, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r.Body)
	r.Body.Close()
	var stats struct {
		Submits, Downloads int
		Tasks              []task
	}
	if err != nil || json.Unmarshal(raw, &stats) != nil || stats.Submits != 2 || stats.Downloads != 2 || len(stats.Tasks) != 2 {
		t.Fatal(string(raw))
	}
	for _, item := range stats.Tasks {
		if item.Polls != 2 || len(item.Times) != 2 {
			t.Fatal(item)
		}
	}
	closeC()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	path := filepath.Join(dir, files[0].Name())
	raw, err = os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private-user-input")) || bytes.Contains(raw, []byte(keyA)) || bytes.Contains(raw, []byte("http")) {
		t.Fatal("sensitive snapshot", err)
	}
	if _, err := PersistentMock(pokoodata.Catalog, []byte("mp4"), dir, keyB); err == nil {
		t.Fatal("credential drift")
	}
	if err := os.WriteFile(path, raw[:len(raw)/2], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PersistentMock(pokoodata.Catalog, []byte("mp4"), dir, keyA); err == nil {
		t.Fatal("corrupt file accepted")
	}
}

func TestDurableMockRejectsStaleWriter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "station")
	first, closeFirst := persistentServer(t, dir)
	stale, closeStale := persistentServer(t, dir)
	q := video("KOKO-seedance-2.6", "sample")
	origin := send(t, first, q)
	if r := send(t, stale, q); r.Status != "unknown" || r.ID != "" {
		t.Fatal(r)
	}
	if _, err := stale.Balance(t.Context()); err == nil {
		t.Fatal("quarantine not enforced")
	}
	closeFirst()
	closeStale()
	c, _ := persistentServer(t, dir)
	if x, err := c.PollFor(t.Context(), "video", origin.ID, q.Model, 1); err != nil || x.Status != "succeeded" {
		t.Fatal(x, err)
	}
	if b, err := c.Balance(t.Context()); err != nil || b.Points != "99940" {
		t.Fatal(b, err)
	}
}
