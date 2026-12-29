package channelkeys

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"relay/internal/domain/identity"
	"relay/internal/provider/accountread"
)

type memoryVault struct {
	data   []identity.ChannelCredential
	broken bool
}

func (m *memoryVault) Load() ([]identity.ChannelCredential, error) { return m.data, nil }
func (m *memoryVault) Save(data []identity.ChannelCredential) error {
	if m.broken {
		return errors.New("offline")
	}
	m.data = data
	return nil
}

type readFunc func(context.Context, string, string) accountread.Snapshot

func (f readFunc) Read(ctx context.Context, p, k string) accountread.Snapshot { return f(ctx, p, k) }

func TestPerKeyScheduling(t *testing.T) {
	vault := &memoryVault{}
	ctx := t.Context()
	calls := 0
	reader := readFunc(func(_ context.Context, p, k string) accountread.Snapshot {
		calls++
		if calls == 1 {
			return accountread.Snapshot{Authenticated: true, Balance: &accountread.Balance{Amount: "0", Unit: "豆"}}
		}
		return accountread.Snapshot{Errors: []string{"limited"}, RetryAt: time.Now().Add(time.Hour)}
	})
	s, _ := New(vault, reader)
	if err := s.Add("starcreate", "one", "offline-test-key-1234"); err != nil {
		t.Fatal(err)
	}
	id := s.List()[0].ID
	if !s.runOne(ctx) || s.runOne(ctx) {
		t.Fatal("initial sync should run once")
	}
	a := s.List()[0]
	if a.Syncing || !a.Authenticated || a.Balance.Amount != "0" || a.NextSyncAt.Sub(a.CheckedAt) != 5*time.Minute {
		t.Fatal("incorrect sync or balance")
	}
	s.entries[0].view.NextSyncAt = time.Now().Add(-1 * time.Second)
	if !s.runOne(ctx) || s.List()[0].Balance != nil || s.List()[0].Authenticated {
		t.Fatal("failed sync served stale data")
	}
	restarted, err := New(vault, reader)
	if err != nil || restarted.runOne(ctx) || restarted.Sync(id) == nil || calls != 2 {
		t.Fatal("lost Retry-After")
	}
	vault.broken = true
	if restarted.Rotate(id, "another-test-secret") == nil || restarted.Remove(id) == nil || restarted.List()[0].Mask != a.Mask {
		t.Fatal("failed write applied")
	}
}

func TestRotationFencesLateResultAndRemoveCancels(t *testing.T) {
	entered := make(chan struct{})
	late := make(chan struct{})
	reader := readFunc(func(ctx context.Context, p, k string) accountread.Snapshot {
		if k == "first-offline-key" {
			close(entered)
			<-ctx.Done()
			<-late
			return accountread.Snapshot{Authenticated: true, Balance: &accountread.Balance{Amount: "123", Unit: "积分"}}
		}
		return accountread.Snapshot{Authenticated: true, Balance: &accountread.Balance{Amount: "24", Unit: "积分"}}
	})
	s, _ := New(&memoryVault{}, reader)
	if err := s.Add("pokoo", "one", "first-offline-key"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	wg.Go(func() { s.runOne(ctx) })
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("read hung")
	}
	id := s.List()[0].ID
	if err := s.Sync(id); err != nil || s.runOne(ctx) {
		t.Fatal("duplicated read")
	}
	if err := s.Rotate(id, "new-offline-key"); err != nil {
		t.Fatal(err)
	}
	if !s.runOne(ctx) {
		t.Fatal("new key not refreshed")
	}
	close(late)
	wg.Wait()
	if a := s.List()[0]; a.Balance == nil || a.Balance.Amount != "24" {
		t.Fatal("late previous balance exposed")
	}
	if err := s.Remove(id); err != nil || s.runOne(ctx) || len(s.List()) != 0 {
		t.Fatal("removed key still active")
	}
}

func TestMultiKeyAndValidation(t *testing.T) {
	s, _ := New(&memoryVault{}, nil)
	for _, input := range [][3]string{
		{"custom", "x", "offline-secret-1"}, {"pokoo", "x", "bad"}, {"starcreate", "x", "Bearer offline-secret-1"},
		{"pokoo", "offline-secret-1", "offline-secret-1"}, {"starcreate", "", "offline-secret-2"},
	} {
		if err := s.Add(input[0], input[1], input[2]); err == nil {
			t.Fatal("invalid account accepted")
		}
	}
	if s.Add("starcreate", "key1", "offline-secret-1") != nil || s.Add("starcreate", "key2", "offline-secret-2") != nil || s.Add("pokoo", "key1", "offline-secret-3") != nil {
		t.Fatal("multiple keys not supported")
	}
	if s.Add("pokoo", "new", "offline-secret-1") == nil || s.Add("starcreate", "Key1", "offline-secret-4") == nil || s.Add("pokoo", "offline-secret-1", "offline-secret-4") == nil || len(s.List()) != 3 {
		t.Fatal("duplicate key, duplicate name or credential leak")
	}
}
