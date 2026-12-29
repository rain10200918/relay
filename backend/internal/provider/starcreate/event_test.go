package starcreate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the real handler without opening a listener. The virtual clock also
// lets us test minutes of inactivity, deadlines and reconnects deterministically.
type eventLab struct {
	t   *testing.T
	dir string
	h   http.Handler
}

func (l *eventLab) restore() {
	h, err := EventSimulation([]byte(catalogFixture), []byte("clip"), nil, l.dir, 0)
	if err != nil {
		l.t.Fatal(err)
	}
	l.h = h
}

type eventRecorder struct {
	*httptest.ResponseRecorder
	mu sync.Mutex
}

func (w *eventRecorder) WriteString(s string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseRecorder.WriteString(s)
}

func (w *eventRecorder) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ResponseRecorder.Flush()
}

func (w *eventRecorder) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Body.String()
}

func (l *eventLab) stream(key string) (*eventRecorder, context.CancelFunc) {
	ctx, cancel := context.WithCancel(l.t.Context())
	r := httptest.NewRequestWithContext(ctx, "GET", MockReadyPath, nil)
	r.Header.Set("Authorization", "Bearer "+key)
	w := &eventRecorder{ResponseRecorder: httptest.NewRecorder()}
	go l.h.ServeHTTP(w, r)
	synctest.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Code != 200 || !w.Flushed || w.Header().Get("Content-Type") != "text/event-stream" {
		cancel()
		l.t.Fatal("stream headers were not flushed")
	}
	return w, cancel
}

func (l *eventLab) post(key, prompt, id string) string {
	body := bytes.Replace(wireVideo(l.t, prompt), []byte(requestID), []byte(id), 1)
	r := httptest.NewRequest("POST", api+"/videos/tasks", bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	var result struct{ TaskID string }
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.TaskID == "" {
		l.t.Fatal(w.Code, w.Body.String())
	}
	return result.TaskID
}

func (l *eventLab) poll(key, id string, code int) {
	r := httptest.NewRequest("GET", api+"/videos/tasks/"+id, nil)
	r.Header.Set("Authorization", "Bearer "+key)
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	if w.Code != code || (code == 200 && !strings.Contains(w.Body.String(), "SUCCEEDED")) {
		l.t.Fatal(w.Code, w.Body.String())
	}
}

func TestMockEventsOptIn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		l := eventLab{t: t, dir: t.TempDir()}
		var want int
		if enabled {
			l.restore()
			want = 401
		} else {
			h, err := Simulation([]byte(catalogFixture), []byte("clip"), nil, l.dir, 0, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			l.h = h
			want = 404
		}
		w := httptest.NewRecorder()
		l.h.ServeHTTP(w, httptest.NewRequest("GET", MockReadyPath, nil))
		if w.Code != want {
			t.Fatal(w.Code)
		}
	}
}

func TestMockEventsCompetingStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := eventLab{t: t, dir: t.TempDir()}
		l.restore()
		a, closeA := l.stream("A")
		defer closeA()
		b, closeB := l.stream("A")
		defer closeB()
		c, closeC := l.stream("B")
		defer closeC()
		late := l.post("A", "[wall=120]", requestID)
		time.Sleep(time.Second)
		early := l.post("A", "[wall=30]", "17cd8149-f74e-43b4-8e65-71cb81914045")
		other := l.post("B", "[wall=30]", requestID)
		time.Sleep(29 * time.Second)
		synctest.Wait()
		all := func() string { return a.text() + b.text() + c.text() }
		if strings.Contains(all(), "data:") || !strings.Contains(all(), ": keepalive\n\n") {
			t.Fatal(all())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if strings.Count(all(), "data: ") != 2 || strings.Count(all(), "data: "+early+"\n\n") != 1 ||
			!strings.Contains(c.text(), "data: "+other+"\n\n") || strings.Contains(c.text(), early) {
			t.Fatal(all())
		}
		if strings.Contains(a.text(), early) {
			closeA()
		} else {
			closeB()
		}
		synctest.Wait()
		if strings.Count(all(), early) != 2 {
			t.Fatal("unobserved ID was not given to surviving stream", all())
		}
		l.poll("A", early, 200)
		l.poll("B", other, 200)
		time.Sleep(90 * time.Second)
		synctest.Wait()
		if strings.Count(all(), late) != 1 || strings.Count(all(), "data: ") != 4 {
			t.Fatal("duplicate or missing notification", all())
		}
	})
}

func TestMockEventsRestart429AndAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := eventLab{t: t, dir: t.TempDir()}
		l.restore()
		id := l.post("A", "[429]", requestID)
		time.Sleep(31 * time.Second)
		frame := "data: " + id + "\n\n"
		for _, code := range []int{0, 429, 200} {
			l.restore()
			w, cancel := l.stream("A")
			if w.text() != frame {
				cancel()
				t.Fatalf("expected replay after unobserved notification, got %q", w.text())
			}
			if code != 0 {
				l.poll("A", id, code)
			}
			cancel()
			synctest.Wait()
		}
		l.restore()
		w, cancel := l.stream("A")
		defer cancel()
		time.Sleep(time.Minute)
		synctest.Wait()
		if strings.Contains(w.text(), "data:") {
			t.Fatal("terminal replay", w.text())
		}
	})
}
