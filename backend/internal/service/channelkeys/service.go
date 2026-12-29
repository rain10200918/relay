// Package channelkeys manages admin-only observations. The service never
// publishes credentials or observed prices into the generation database.
package channelkeys

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"relay/internal/domain/identity"
	"relay/internal/fault"
	"relay/internal/provider/accountread"
)

type Reader interface {
	Read(context.Context, string, string) accountread.Snapshot
}

type Vault interface {
	Load() ([]identity.ChannelCredential, error)
	Save([]identity.ChannelCredential) error
}

type Account struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Provider   string    `json:"provider"`
	Mask       string    `json:"mask"`
	Syncing    bool      `json:"syncing"`
	CheckedAt  time.Time `json:"checkedAt,omitzero"`
	NextSyncAt time.Time `json:"nextSyncAt,omitzero"`
	accountread.Snapshot
}

type entry struct {
	credential identity.ChannelCredential
	view       Account
	cancel     context.CancelFunc
}

type Service struct {
	mu      sync.Mutex
	vault   Vault
	reader  Reader
	entries []*entry
	wake    chan struct{}
}

func newEntry(c identity.ChannelCredential) *entry {
	v := Account{ID: c.ID, Provider: c.Provider, Name: c.Name, Mask: "•••• " + c.Key[len(c.Key)-4:], Syncing: true}
	if time.Now().Before(c.RetryAt) {
		v.Syncing = false
		v.NextSyncAt = c.RetryAt
		v.Errors = []string{"上游限流，等待重试窗口"}
	}
	return &entry{credential: c, view: v}
}

var validKey = regexp.MustCompile("^[!-~]{12,512}$")

func validate(c identity.ChannelCredential) error {
	if c.Provider != "starcreate" && c.Provider != "pokoo" {
		return fault.New(422, "invalid_provider", "请选择星创或 Pokoo")
	}
	if !validKey.MatchString(c.Key) {
		return fault.New(422, "invalid_key", "请粘贴完整的 API Key，不带空格和 Bearer 前缀")
	}
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 40 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 || strings.Contains(c.Name, c.Key) {
		return fault.New(422, "invalid_name", "请填写 1 至 40 个字的别名，不要写入密钥")
	}
	return nil
}
func New(vault Vault, reader Reader) (*Service, error) {
	credentials, err := vault.Load()
	if err != nil {
		return nil, err
	}
	s := &Service{vault: vault, reader: reader, wake: make(chan struct{}, 1)}
	for _, c := range credentials {
		if validate(c) != nil || c.ID == "" {
			return nil, errors.New("invalid account vault")
		}
		s.entries = append(s.entries, newEntry(c))
	}
	return s, nil
}

func (s *Service) List() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e.view)
	}
	return out
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) persist(entries []*entry) error {
	rows := make([]identity.ChannelCredential, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, e.credential)
	}
	if s.vault.Save(rows) != nil {
		return fault.New(503, "key_store", "本地密钥库写入失败，未保存更改")
	}
	return nil
}

func (s *Service) Add(provider, name, key string) error {
	return s.replace("", identity.ChannelCredential{ID: uuid.NewString(), Provider: provider, Name: strings.TrimSpace(name), Key: strings.TrimSpace(key)})
}

func (s *Service) Rotate(id, key string) error {
	if id == "" {
		return notFound()
	}
	return s.replace(id, identity.ChannelCredential{ID: id, Key: strings.TrimSpace(key)})
}

func notFound() error {
	return fault.New(404, "missing_account", "该密钥已移除，请刷新列表")
}

func (s *Service) replace(id string, c identity.ChannelCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := append([]*entry(nil), s.entries...)
	var previous *entry
	index := len(next)
	if id != "" {
		for i, e := range next {
			if e.credential.ID == id {
				previous, index = e, i
				c.Provider, c.Name = e.credential.Provider, e.credential.Name
				break
			}
		}
		if previous == nil {
			return notFound()
		}
	}
	if err := validate(c); err != nil {
		return err
	}
	for _, e := range next {
		old := e.credential
		if old.Key == c.Key {
			return fault.New(409, "duplicate_key", "该密钥已配置，请直接同步")
		}
		if strings.Contains(c.Name, old.Key) || strings.Contains(old.Name, c.Key) {
			return fault.New(422, "invalid_name", "别名不能包含 API Key")
		}
		if old.ID != id && old.Provider == c.Provider && strings.EqualFold(old.Name, c.Name) {
			return fault.New(409, "duplicate_name", "该渠道已有同名密钥，请换个别名")
		}
	}
	if previous == nil {
		next = append(next, newEntry(c))
	} else {
		next[index] = newEntry(c)
	}
	if err := s.persist(next); err != nil {
		return err
	}
	if previous != nil && previous.cancel != nil {
		previous.cancel()
	}
	s.entries = next
	s.signal()
	return nil
}

func (s *Service) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.entries {
		if e.credential.ID != id {
			continue
		}
		next := append([]*entry(nil), s.entries[:i]...)
		next = append(next, s.entries[i+1:]...)
		if err := s.persist(next); err != nil {
			return err
		}
		if e.cancel != nil {
			e.cancel()
		}
		s.entries = next
		return nil
	}
	return notFound()
}

func (s *Service) Sync(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.credential.ID != id {
			continue
		}
		if e.view.Syncing {
			return nil
		}
		if time.Now().Before(e.credential.RetryAt) {
			return fault.New(429, "limited", "上游限流，请等到下次同步时间")
		}
		if time.Since(e.view.CheckedAt) < 5*time.Second {
			return fault.New(429, "too_soon", "刚刚已同步，请稍候再试")
		}
		e.view.Syncing = true
		s.signal()
		return nil
	}
	return notFound()
}

// Run is joined at admin shutdown. A fixed pool bounds work even if hundreds
// of keys are due after restart. No network I/O while holding the mutex.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for ctx.Err() == nil {
				if s.runOne(ctx) {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				case <-s.wake:
				}
			}
		})
	}
	wg.Wait()
}

func (s *Service) runOne(ctx context.Context) bool {
	s.mu.Lock()
	var selected *entry
	for _, e := range s.entries {
		if e.cancel == nil && (e.view.Syncing || !time.Now().Before(e.view.NextSyncAt)) {
			selected = e
			break
		}
	}
	if selected == nil {
		s.mu.Unlock()
		return false
	}
	e := selected
	child, cancel := context.WithTimeout(ctx, 26*time.Second)
	e.cancel = cancel
	e.view.Syncing = true
	c := e.credential
	s.mu.Unlock()

	defer cancel()
	report := s.reader.Read(child, c.Provider, c.Key)
	s.mu.Lock()
	defer s.mu.Unlock()
	// A successful rotate/remove cancels this context and replaces the entry.
	// An already delivered response can never overwrite the new configuration.
	if child.Err() == context.Canceled {
		return true
	}
	e.cancel = nil
	now := time.Now()
	e.view.Syncing = false
	e.view.Snapshot = report
	e.view.CheckedAt = now
	e.view.NextSyncAt = now.Add(5 * time.Minute)
	if report.RetryAt.After(now) {
		e.view.NextSyncAt = report.RetryAt
	}
	if !e.credential.RetryAt.Equal(report.RetryAt) {
		e.credential.RetryAt = report.RetryAt
		if s.persist(s.entries) != nil {
			e.view.Errors = append(e.view.Errors, "未能保存限流时间，请暂缓重启服务")
		}
	}
	return true
}
