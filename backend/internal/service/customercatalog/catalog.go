// Package customercatalog projects current provider observations into a
// customer catalog with independent sale rates. It cannot dispatch an order.
package customercatalog

import (
	"context"
	"slices"
	"sync"
	"time"

	"relay/internal/domain/pricing"
	"relay/internal/provider/publicstatus"
	"relay/internal/service/availability"
	"relay/internal/service/channelkeys"
)

type Accounts interface {
	List() []channelkeys.Account
}
type Service struct {
	feeds    availability.Source
	accounts Accounts
	prices   PriceStore
}

func New(feeds availability.Source, accounts Accounts) *Service {
	if a, ok := accounts.(*channelkeys.Service); ok && a == nil {
		accounts = nil
	}
	return &Service{feeds: feeds, accounts: accounts}
}

type Report struct {
	Data      []Model   `json:"data"`
	FetchedAt time.Time `json:"fetched_at"`
	Warnings  []string  `json:"warnings"`
}

type Model struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Media              string         `json:"media"`
	Resolutions        []string       `json:"resolutions"`
	AspectRatios       []string       `json:"aspect_ratios"`
	DefaultAspectRatio string         `json:"default_aspect_ratio"`
	MinDuration        int            `json:"min_duration"`
	MaxDuration        int            `json:"max_duration"`
	Durations          []int          `json:"durations,omitempty"`
	MaxImages          *int           `json:"max_images,omitempty"`
	MaxVideos          *int           `json:"max_videos,omitempty"`
	MaxAudios          *int           `json:"max_audios,omitempty"`
	Available          bool           `json:"available"`
	Status             string         `json:"status"`
	Source             string         `json:"source"`
	SalePrices         []pricing.Rate `json:"sale_prices"`
	Metrics            *Metrics       `json:"metrics,omitempty"`
	Variants           int            `json:"variants"`
	ObservedAt         time.Time      `json:"observed_at,omitzero"`
}

// Platform identity is independent of the current raw model names, channels,
// credentials and offers. Missing families never produce placeholder rows.
var families = []struct{ id, name, media string }{
	{"seedance-2.6", "Seedance 2.6", "video"},
	{"seedance-2.5", "Seedance 2.5", "video"},
	{"happywan", "HappyWan", "video"},
	{"gpt-image-2.6", "GPT Image 2.6", "image"},
}

type feed struct {
	provider string
	report   publicstatus.Report
	err      error
}

func (r *Report) warn(message string) {
	if !slices.Contains(r.Warnings, message) {
		r.Warnings = append(r.Warnings, message)
	}
}

func (s *Service) observations(ctx context.Context) []feed {
	feeds := []feed{{provider: "pokoo"}, {provider: "starcreate"}}
	var wg sync.WaitGroup
	for i := range feeds {
		wg.Go(func() {
			f := &feeds[i]
			f.report, f.err = s.feeds.Read(ctx, f.provider)
		})
	}
	wg.Wait()
	return feeds
}

func (s *Service) Read(ctx context.Context) Report {
	feeds := s.observations(ctx)
	// Take the account snapshot after I/O so a removed or rotated binding is
	// not held across a potentially slow public feed refresh.
	var accounts []channelkeys.Account
	if s.accounts != nil {
		accounts = s.accounts.List()
	}
	var prices pricing.Book
	var err error
	if s.prices != nil {
		prices, err = s.prices.Load(ctx)
	}
	if err != nil {
		prices = nil
	}
	r := s.selectModels(feeds, accounts, prices)
	if err != nil {
		r.warn("平台售价暂时无法读取，请稍后刷新。")
	}
	return r
}

func (s *Service) selectModels(feeds []feed, accounts []channelkeys.Account, prices pricing.Book) Report {
	r := Report{Data: []Model{}, Warnings: []string{}, FetchedAt: time.Now().UTC()}
	if s.accounts == nil {
		r.warn("账户目录暂不可用，仅展示公开信息。")
	}
	var options []Model
	for _, f := range feeds {
		if f.err != nil {
			r.warn("部分公开目录暂时无法获取。")
		}
		options = append(options, r.candidates(f, accounts)...)
	}
	for _, family := range families {
		var choice Model
		count := 0
		for _, m := range options {
			if m.ID != family.id || m.Media != family.media {
				continue
			}
			count++
			if choice.ID == "" || prefer(m, choice) {
				choice = m
			}
		}
		if count == 0 {
			continue
		}
		choice.Name = family.name
		choice.SalePrices = prices[family.id].Effective(choice.Resolutions)
		choice.Variants = count
		r.Data = append(r.Data, choice)
	}
	return r
}

func publicModel(f feed, p publicstatus.Item, observed time.Time) Model {
	if f.provider == "starcreate" {
		// Catalog membership can only establish listing, never execution health.
		p.Status = "unknown"
	}
	profile := project(p, "public", observed)
	if f.provider == "pokoo" {
		profile.Metrics = publicMetrics(f.report, p)
	}
	return profile
}

func (r *Report) candidates(f feed, accounts []channelkeys.Account) []Model {
	catalog := make(map[string]publicstatus.Item)
	if f.err == nil {
		for _, m := range f.report.Items {
			catalog[m.ID] = m
		}
	}
	observed := f.report.FetchedAt
	if f.report.UpdatedAt != nil {
		observed = *f.report.UpdatedAt
	}
	// Keep native IDs case sensitive internally, including IDs that differ only
	// by case. Multiple credentials exposing the same variant count once.
	positions := make(map[string]int)
	var items []Model
	add := func(id string, m Model) {
		if id == "" {
			return
		}
		if i, ok := positions[id]; ok {
			if prefer(m, items[i]) {
				items[i] = m
			}
			return
		}
		positions[id] = len(items)
		items = append(items, m)
	}
	bound := false
	for _, a := range accounts {
		if a.Provider != f.provider {
			continue
		}
		bound = true
		age := r.FetchedAt.Sub(a.CheckedAt)
		if a.Syncing || !a.Authenticated || age < -time.Minute || age > 6*time.Minute || len(a.Items) == 0 {
			r.warn("部分账户目录尚未同步或暂不可用。")
			continue
		}
		for _, m := range a.Items {
			p, matched := catalog[m.ID]
			matched = matched && m.Platform == p.Platform && m.Media == p.Media
			if f.provider == "starcreate" {
				// This provider authenticates balances only. The list is public and
				// removed listings must disappear even between account refreshes.
				if matched && a.CatalogSource == "public" {
					add(p.ID, publicModel(f, p, observed))
				}
				continue
			}
			if a.CatalogSource != "account" {
				continue
			}

			if matched {

				if m.Status == "available" {
					switch p.Status {
					case "maintenance", "soldout", "unavailable", "flaky":
						m.Status = p.Status
					}
				}
				// If the authenticated catalog omits all specs, the same public
				// variant can supply a complete draft profile. Do not combine variants.
				if len(m.Resolutions) == 0 && len(m.Ratios) == 0 && len(m.Durations) == 0 && m.MinDuration == 0 && m.MaxDuration == 0 && m.MaxImages == nil && m.MaxVideos == nil && m.MaxAudios == nil {
					p.Status = m.Status
					m = p
				}
			}
			profile := project(m, "account", a.CheckedAt)
			if matched {
				profile.Metrics = publicMetrics(f.report, p)
			}
			add(m.ID, profile)
		}
	}
	if !bound && f.err == nil {
		for _, p := range f.report.Items {
			add(p.ID, publicModel(f, p, observed))
		}
	}
	// Public feeds can reorder identical candidates on each refresh. Use a
	// stable native ID tie-breaker internally, without publishing those IDs.
	ids := make([]string, 0, len(positions))
	for id := range positions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ordered := make([]Model, 0, len(items))
	for _, id := range ids {
		ordered = append(ordered, items[positions[id]])
	}
	return ordered
}
