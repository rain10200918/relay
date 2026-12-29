package starcreate

import (
	"container/heap"
	"io"
	"net/http"
	"time"
)

// MockReadyPath is a local simulator extension, not a StarCreate API contract.
const MockReadyPath = api + "/mock-ready"

// Each credential has one heap shared by all of its connected workers. No
// goroutines, timers or status requests are allocated per upstream order.
// All queue operations run under mockServer.mu, never during network I/O.
type readyQueue struct {
	pending readyHeap
	wake    chan struct{}
	issued  map[string]uint64 // unacknowledged ID -> stream number
	streams uint64
}

type readyEvent struct {
	id string
	at int64
}

type readyHeap []readyEvent

func (h readyHeap) Len() int           { return len(h) }
func (h readyHeap) Less(i, j int) bool { return h[i].at < h[j].at }
func (h readyHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *readyHeap) Push(x any)        { *h = append(*h, x.(readyEvent)) }
func (h *readyHeap) Pop() any {
	n := len(*h) - 1
	x := (*h)[n]
	(*h)[n] = readyEvent{}
	*h = (*h)[:n]
	return x
}

func (s *mockServer) queue(account [32]byte) *readyQueue {
	q := s.events[account]
	if q == nil {
		q = &readyQueue{wake: make(chan struct{}, 1), issued: make(map[string]uint64)}
		s.events[account] = q
	}
	return q
}

func (q *readyQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *readyQueue) schedule(t *mockTask) {
	heap.Push(&q.pending, readyEvent{t.id, t.readyAt})
	if q.pending[0].id == t.id {
		q.signal()
	}
}

func (t *mockTask) awaitingResult() bool {
	switch t.state() {
	case "PENDING", "RUNNING", "RECONCILING":
		return true
	}
	return false
}

// Both durable commits and process startup restore through this path. Writes
// to a socket are never treated as confirmation that the result was read.
func (s *mockServer) install(t mockTask) {
	first := s.tasks[t.id] == nil
	s.tasks[t.id] = &t
	if s.events == nil {
		return
	}
	if !t.awaitingResult() {
		if q := s.events[t.account]; q != nil {
			delete(q.issued, t.id)
		}
	} else if first {
		s.queue(t.account).schedule(&t)
	}
}

func (s *mockServer) releaseStream(q *readyQueue, stream uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, owner := range q.issued {
		if owner == stream {
			delete(q.issued, id)
			q.schedule(s.tasks[id])
		}
	}
}

func (s *mockServer) nextReady(q *readyQueue, stream uint64) (id string, wait time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storageFailed {
		return "", 0, false
	}
	for len(q.pending) != 0 {
		first := q.pending[0]
		if delay := time.Until(time.UnixMilli(first.at)); delay > 0 {
			return "", delay, true
		}
		heap.Pop(&q.pending)
		if !s.tasks[first.id].awaitingResult() {
			continue // a fallback status query already finished it
		}
		q.issued[first.id] = stream
		if len(q.pending) > 0 {
			q.signal() // another worker may handle the next ready item
		}
		return first.id, 0, true
	}
	return "", 0, true
}

func (s *mockServer) readyStream(w http.ResponseWriter, r *http.Request, account [32]byte) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	if s.storageFailed {
		s.mu.Unlock()
		mockError(w, 503, "STORAGE_UNAVAILABLE")
		return
	}
	q := s.queue(account)
	q.streams++
	stream := q.streams
	s.mu.Unlock()
	defer s.releaseStream(q, stream)

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if rc.Flush() != nil {
		return
	}
	const keepalive = 10 * time.Second
	timer := time.NewTimer(keepalive)
	defer timer.Stop()
	for r.Context().Err() == nil {
		id, delay, ok := s.nextReady(q, stream)
		if !ok {
			return
		}
		var frame string
		if id == "" {
			heartbeat := delay == 0 || delay > keepalive
			if heartbeat {
				delay = keepalive
			}
			timer.Reset(delay)
			select {
			case <-r.Context().Done():
				return
			case <-q.wake:
				continue
			case <-timer.C:
				if !heartbeat {
					continue
				}
				frame = ": keepalive\n\n"
			}
		} else {
			frame = "data: " + id + "\n\n"
		}
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(w, frame); err != nil || rc.Flush() != nil {
			return
		}
		_ = rc.SetWriteDeadline(time.Time{})
	}
}
