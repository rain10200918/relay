package starcreate

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStationCapacitySurvivesRestartAndHonorsReplay(t *testing.T) {
	dir := t.TempDir()
	launch := func() http.Handler {
		h, err := PersistentStation([]byte(catalogFixture), []byte("clip"), nil, dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := launch()
	post := func(body []byte, want int) {
		r := httptest.NewRequest("POST", api+"/videos/tasks", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer synthetic")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("want %d got %d", want, w.Code)
		}
	}
	body := wireVideo(t, "first")
	next := bytes.Replace(body, []byte(requestID), []byte("17cd8149-f74e-43b4-8e65-71cb81914045"), 1)
	post(body, 201)
	h = launch()
	post(next, 429)
	server := httptest.NewServer(h)
	defer server.Close()
	client, err := New(server.URL+api, "synthetic", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := client.Submit(t.Context(), "video", body)
	if err != nil || existing.ID == "" {
		t.Fatal(err, existing)
	}
	for _, status := range []string{"running", "succeeded"} {
		r, err := client.Poll(t.Context(), "video", existing.ID)
		if err != nil || r.Status != status {
			t.Fatal(err, r)
		}
	}
	post(next, 201)
}
