package customercatalog

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"relay/internal/domain/pricing"
	"relay/internal/fault"
	"relay/internal/service/channelkeys"
)

type PriceStore interface {
	Load(context.Context) (pricing.Book, error)
	Publish(context.Context, string, int64, []pricing.Rate) (pricing.Revision, error)
}

func (s *Service) WithPricing(store PriceStore) *Service {
	s.prices = store
	return s
}

type AdminModel struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Media       string          `json:"media"`
	Resolutions []string        `json:"resolutions"`
	Visible     []string        `json:"customer_resolutions,omitempty"`
	Offers      []PurchaseOffer `json:"offers"`
	pricing.Revision
}

// The operator can pre-price any observed variant, even when it is not the
// current customer-facing selection. Keep existing rules across feed outages.
func (s *Service) Pricing(ctx context.Context) ([]AdminModel, error) {
	feeds := s.observations(ctx)
	var accounts []channelkeys.Account
	if s.accounts != nil {
		accounts = s.accounts.List()
	}
	offers := purchaseOffers(feeds, accounts, time.Now().UTC())
	book, err := s.prices.Load(ctx)
	if err != nil {
		return nil, err
	}
	visible := map[string][]string{}
	for _, m := range s.selectModels(feeds, accounts, book).Data {
		visible[m.ID] = m.Resolutions
	}
	models := make([]AdminModel, 0, len(families))
	for _, f := range families {
		m := AdminModel{ID: f.id, Name: f.name, Media: f.media, Revision: book[f.id], Visible: visible[f.id], Offers: offers[f.id]}
		var specs []string
		for _, o := range m.Offers {
			specs = append(specs, o.Resolutions...)
		}
		if m.Rates == nil {
			m.Rates = []pricing.Rate{}
		}
		for _, p := range m.Rates {
			specs = append(specs, p.Resolution)
		}
		m.Resolutions = options(specs, pricing.Resolution)
		slices.SortFunc(m.Resolutions, compareResolution)
		models = append(models, m)
	}
	return models, nil
}

func compareResolution(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)
	// Group P before K and sort each set by its numeric value.
	if ap, bp := strings.HasSuffix(a, "p"), strings.HasSuffix(b, "p"); ap != bp {
		if ap {
			return -1
		}
		return 1
	}
	x, _ := strconv.ParseFloat(a[:len(a)-1], 64)
	y, _ := strconv.ParseFloat(b[:len(b)-1], 64)
	return cmp.Or(cmp.Compare(x, y), strings.Compare(a, b))
}

// Publishing is local. An unavailable supplier cannot block a price change.
func (s *Service) Publish(ctx context.Context, id string, version int64, rates []pricing.Rate) (AdminModel, error) {
	if version < 0 || version >= 1<<53-1 {
		return AdminModel{}, fault.New(400, "invalid_version", "请重新加载最新售价。")
	}
	for _, f := range families {
		if f.id != id {
			continue
		}
		normalized, err := pricing.NormalizeRates(f.media, rates)
		if err != nil {
			return AdminModel{}, err
		}
		v, err := s.prices.Publish(ctx, id, version, normalized)
		if err != nil {
			return AdminModel{}, err
		}
		m := AdminModel{ID: f.id, Name: f.name, Media: f.media, Revision: v, Resolutions: []string{}, Offers: []PurchaseOffer{}}
		for _, p := range v.Rates {
			if p.Resolution != "*" {
				m.Resolutions = append(m.Resolutions, p.Resolution)
			}
		}
		return m, nil
	}
	return AdminModel{}, fault.New(400, "unknown_model", "请使用平台模型 ID。")
}
