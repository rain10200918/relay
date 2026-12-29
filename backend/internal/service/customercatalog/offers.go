package customercatalog

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"relay/internal/domain/pricing"
	"relay/internal/provider/publicstatus"
	"relay/internal/service/channelkeys"
)

// PurchaseOffer belongs exclusively to the operator's price editor. Never
// embed a full provider observation, credential or balance in this view.
type PurchaseOffer struct {
	Provider      string          `json:"provider"`
	Source        string          `json:"source"`
	AccountID     string          `json:"account_id,omitempty"`
	AccountName   string          `json:"account_name,omitempty"`
	UnitsPerYuan  string          `json:"units_per_yuan,omitempty"`
	UpstreamID    string          `json:"upstream_id"`
	Name          string          `json:"name"`
	Status        string          `json:"status"`
	ObservedAt    time.Time       `json:"observed_at"`
	Resolutions   []string        `json:"resolutions"`
	Durations     []int           `json:"durations,omitempty"`
	MinDuration   int             `json:"min_duration,omitempty"`
	MaxDuration   int             `json:"max_duration,omitempty"`
	MaxVideos     *int            `json:"max_videos,omitempty"`
	VideoRequired bool            `json:"video_required,omitempty"`
	Prices        []PurchasePrice `json:"prices"`
}

type PurchasePrice struct {
	Resolution string `json:"resolution"`
	Seconds    int    `json:"seconds,omitempty"`
	Currency   string `json:"currency"`
	Unit       string `json:"unit"`
	Kind       string `json:"kind"`
	Amount     string `json:"amount"`
	Label      string `json:"label,omitempty"`
}

// Normalize only the explicit price shapes emitted by the provider adapters.
// Unknown labels must not accidentally turn a restricted tier into a flat rate.
func purchasePrices(prices []publicstatus.Price) []PurchasePrice {
	out := []PurchasePrice{}
	for _, p := range prices {
		if p.Amount < 0 || math.IsNaN(p.Amount) || math.IsInf(p.Amount, 0) {
			continue
		}
		q := PurchasePrice{Kind: "base", Resolution: "*", Amount: p.Decimal, Label: p.Label}
		if q.Amount == "" || strings.ContainsAny(q.Amount, "Ee") {
			q.Amount = strconv.FormatFloat(p.Amount, 'f', -1, 64)
		}
		switch p.Unit {
		case "豆 / 次":
			q.Currency, q.Unit = "bean", "request"
		case "豆 / 秒":
			q.Currency, q.Unit = "bean", "second"
		case "豆 · 单位未公示":
			q.Currency, q.Unit = "bean", "unknown"
		case "积分 / 条":
			q.Currency, q.Unit = "point", "request"
		case "积分 / 秒":
			q.Currency, q.Unit = "point", "second"
		case "元 / 条":
			q.Currency, q.Unit = "cny", "request"
		case "元 / 秒":
			q.Currency, q.Unit = "cny", "second"
		default:
			continue
		}
		switch p.Label {
		case "", "公示单价", "账号单价", "活动价", "专属价":
			out = append(out, q)
			continue
		}
		if value, ok := strings.CutSuffix(p.Label, " 秒"); ok {
			if n, err := strconv.Atoi(value); err == nil && n >= 1 && n <= 3600 {
				q.Seconds = n
				out = append(out, q)
			}
			continue
		}
		tiers, extra, _ := strings.Cut(p.Label, " · ")
		switch extra {
		case "":
		case "含参考视频":
			q.Kind = "with_video"
		case "参考视频附加费":
			q.Kind = "reference_extra"
		case "生成与参考视频总时长":
			q.Kind = "total_seconds"
		default:
			continue
		}
		for _, r := range options(strings.Split(tiers, " / "), pricing.Resolution) {
			q.Resolution = r
			out = append(out, q)
		}
	}
	return out
}

func offer(provider string, m publicstatus.Item, at time.Time, account *channelkeys.Account) PurchaseOffer {
	source := "public"
	if account != nil {
		source = "account"
	}
	if provider == "starcreate" {
		m.Status = "unknown"
	}
	profile := project(m, source, at)
	result := PurchaseOffer{
		Provider: provider, Source: source, UpstreamID: m.ID, Name: m.Name, Status: profile.Status, ObservedAt: at,
		Resolutions: profile.Resolutions, Durations: profile.Durations, MinDuration: profile.MinDuration, MaxDuration: profile.MaxDuration,
		MaxVideos: profile.MaxVideos, VideoRequired: m.VideoRequired, Prices: purchasePrices(m.Prices),
	}
	if account != nil {
		result.AccountID, result.AccountName = account.ID, account.Name
		if account.Balance != nil {
			result.UnitsPerYuan = account.Balance.PointsPerYuan
		}
	}
	if len(result.Resolutions) == 0 {
		var tiers []string
		for _, rate := range result.Prices {
			tiers = append(tiers, rate.Resolution)
		}
		result.Resolutions = options(tiers, pricing.Resolution)
		slices.SortFunc(result.Resolutions, compareResolution)
	}
	return result
}

// Only specs may be completed from an exact public match. Never borrow a
// quotation or use a published point tier to scale a private CNY price.
func fillSpecs(item *publicstatus.Item, p publicstatus.Item) {
	if item.ID != p.ID || item.Platform != p.Platform || item.Media != p.Media {
		return
	}
	if len(item.Resolutions) == 0 {
		item.Resolutions = p.Resolutions
	}
	if len(item.Durations) == 0 && item.MinDuration == 0 && item.MaxDuration == 0 {
		item.Durations, item.MinDuration, item.MaxDuration = p.Durations, p.MinDuration, p.MaxDuration
	}
	if item.MaxVideos == nil {
		item.MaxVideos = p.MaxVideos
	}
	if item.Status == "available" {
		switch p.Status {
		case "maintenance", "soldout", "unavailable", "flaky":
			item.Status = p.Status
		}
	}
}

func purchaseOffers(feeds []feed, accounts []channelkeys.Account, now time.Time) map[string][]PurchaseOffer {
	out := map[string][]PurchaseOffer{}
	for _, f := range families {
		out[f.id] = []PurchaseOffer{}
	}
	add := func(provider string, m publicstatus.Item, at time.Time, account *channelkeys.Account) {
		if m.ID == "" {
			return
		}
		for _, f := range families {
			if m.Platform == f.id && m.Media == f.media {
				out[f.id] = append(out[f.id], offer(provider, m, at, account))
				return
			}
		}
	}
	for _, f := range feeds {
		if f.provider == "pokoo" {
			catalog := map[string]publicstatus.Item{}
			if f.err == nil {
				for _, item := range f.report.Items {
					catalog[item.ID] = item
				}
			}
			hasPrivate := false
			for _, a := range accounts {
				age := now.Sub(a.CheckedAt)
				if a.Provider != f.provider || a.ID == "" || a.Syncing || !a.Authenticated || a.CatalogSource != "account" || age < -time.Minute || age > 6*time.Minute || len(a.Items) == 0 {
					continue
				}
				hasPrivate = true
				for _, item := range a.Items {
					fillSpecs(&item, catalog[item.ID])
					add(f.provider, item, a.CheckedAt, &a)
				}
			}
			if hasPrivate {
				continue
			}
		}
		// StarCreate authenticates only the balance, so its published prices
		// appear once regardless of the number of credentials in the vault.
		if f.err == nil {
			for _, item := range f.report.Items {
				add(f.provider, item, f.report.FetchedAt, nil)
			}
		}
	}
	return out
}
