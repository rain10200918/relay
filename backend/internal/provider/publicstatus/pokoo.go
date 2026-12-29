package publicstatus

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Pokoo's availability feed owns the public status and timestamp. Bootstrap
// only enriches matching rows, never creating a listing or enabling a route.
type pokooListing struct {
	ID, Name, Category, GroupTag, BillingMode string
	CustomerPrice                             *json.Number
}

type pokooObservation struct {
	pokooListing
	Maintenance, SoldOut, HasSample            bool
	IsBusy, IsHighQueue, IsPeakCongested       bool
	HealthStatus, MaintenanceNote, WindowLabel string
	SuccessRate, FailRate, AvgDurationSec      *float64
	Buckets                                    []struct {
		Status, StartISO, EndISO string
		HasSample                bool
		SuccessRate, AvgSec      *float64
	}
}

type pokooDetail struct {
	pokooListing
	DurationPrices map[string]json.RawMessage
	Capabilities   *struct {
		Ratios, Resolutions                      []string
		Durations                                []int
		MinDuration, MaxDuration                 int
		MaxRefImages, MaxRefVideos, MaxRefAudios *int
	}
}

var pokooSeedance = regexp.MustCompile(`^seedance\s*2\.([56])([^0-9.]|$)`)

func (m pokooListing) platform() string {
	if m.Category != "video" {
		return ""
	}
	tag := strings.ToLower(strings.TrimSpace(m.GroupTag))
	if match := pokooSeedance.FindStringSubmatch(tag); match != nil {
		return "seedance-2." + match[1]
	}
	// The broad Wan group contains non-HappyWan products as well.
	if strings.HasPrefix(tag, "happywan") ||
		(strings.HasPrefix(tag, "wan") && strings.Contains(strings.ToLower(m.ID+" "+m.Name), "happywan")) {
		return "happywan"
	}
	return ""
}

func pokooStatus(status string) string {
	switch status {
	case "ok":
		return "available"
	case "warn":
		return "flaky"
	case "err":
		return "unavailable"
	case "maintenance":
		return "maintenance"
	case "soldout", "sold_out":
		return "soldout"
	default:
		return "unknown"
	}
}

func pokooRate(r *float64) *float64 {
	if r == nil || *r < 0 || *r > 100 {
		return nil
	}
	return r
}

func pokooSeconds(s *float64) *float64 {
	if s == nil || *s <= 0 {
		return nil
	}
	return s
}

func (m pokooObservation) item(platform string) Item {
	item := Item{ID: m.ID, Platform: platform, Name: m.Name, Media: "video", Status: pokooStatus(m.HealthStatus), WindowLabel: m.WindowLabel}
	if item.Name == "" {
		item.Name = m.ID
	}
	switch {
	case m.Maintenance:
		item.Status = "maintenance"
	case m.SoldOut:
		item.Status = "soldout"
	}
	switch {
	case item.Status == "maintenance":
		item.Note = m.MaintenanceNote
	case m.IsPeakCongested:
		item.Note = "高峰拥堵"
	case m.IsHighQueue:
		item.Note = "排队较长"
	case m.IsBusy:
		item.Note = "繁忙"
	}
	// A 24h aggregate can coexist with twelve entirely idle 10m buckets.
	if m.HasSample {
		item.SuccessRate, item.FailRate = pokooRate(m.SuccessRate), pokooRate(m.FailRate)
		item.AvgSeconds = pokooSeconds(m.AvgDurationSec)
	}
	for _, b := range m.Buckets {
		bucket := Bucket{Start: b.StartISO, End: b.EndISO, Status: "unknown"}
		if b.HasSample {
			bucket.Status = pokooStatus(b.Status)
			bucket.SuccessRate, bucket.AvgSeconds = pokooRate(b.SuccessRate), pokooSeconds(b.AvgSec)
		}
		item.Buckets = append(item.Buckets, bucket)
	}
	return item
}

func pokooDetails(catalog []byte) map[string]pokooDetail {
	var feed struct{ Models []json.RawMessage }
	if json.Unmarshal(catalog, &feed) != nil {
		return nil
	}
	result := make(map[string]pokooDetail)
	for _, raw := range feed.Models {
		var d pokooDetail
		if json.Unmarshal(raw, &d) != nil || d.Category != "video" || d.ID == "" {
			continue
		}
		// Case matters: KOKO-seedance-2.6 and koko-seedance-2.6 have different prices.
		if _, duplicate := result[d.ID]; duplicate {
			return nil
		}
		result[d.ID] = d
	}
	return result
}

var pokooResolution = regexp.MustCompile(`(?i)^[0-9]{1,5}(\.[0-9]+)?[pk]$`)

// Only accept recognized resolution tiers or explicit numeric duration keys.
// Descriptions, promotional metadata and arbitrary JSON keys stay upstream.
func pokooPrices(m pokooListing, tiers map[string]json.RawMessage) []Price {
	var unit, field string
	switch m.BillingMode {
	case "per_task":
		unit, field = "积分 / 条", "resolutionPrices"
	case "per_second":
		unit, field = "积分 / 秒", "resolutionRates"
	default:
		return nil
	}
	var prices []Price
	add := func(label string, v *json.Number) {
		if v != nil {
			if amount, err := v.Float64(); err == nil && amount >= 0 {
				prices = append(prices, Price{Label: label, Amount: amount, Unit: unit, Decimal: v.String()})
			}
		}
	}
	var resolutions map[string]*json.Number
	if raw, ok := tiers[field]; ok && json.Unmarshal(raw, &resolutions) == nil {
		for k, v := range resolutions {
			if pokooResolution.MatchString(k) {
				add(k, v)
			}
		}
	}
	_, tiered := tiers[field]
	for k, raw := range tiers {
		seconds, err := strconv.ParseUint(k, 10, 32)
		var v *json.Number
		if err == nil && seconds > 0 {
			tiered = true
			if json.Unmarshal(raw, &v) != nil {
				continue
			}
			add(k+" 秒", v)
		}
	}
	if !tiered {
		add("公示单价", m.CustomerPrice)
	}
	slices.SortFunc(prices, func(a, b Price) int {
		if a.Amount < b.Amount {
			return -1
		}
		if a.Amount > b.Amount {
			return 1
		}
		return strings.Compare(a.Label, b.Label)
	})
	return prices
}

// Treat 10 and 10.0 as equal without merging distinct high-precision prices.
func samePrice(a, b json.Number) bool {
	norm := func(n json.Number) string {
		if strings.Contains(n.String(), ".") && !strings.ContainsAny(n.String(), "eE") {
			return strings.TrimSuffix(strings.TrimRight(n.String(), "0"), ".")
		}
		return n.String()
	}
	return norm(a) == norm(b)
}

func parsePokoo(availability, catalog []byte) (Report, error) {
	var feed struct {
		UpdatedAt                    time.Time
		WindowMinutes, BucketMinutes int
		Items                        []json.RawMessage
	}
	if json.Unmarshal(availability, &feed) != nil || feed.UpdatedAt.IsZero() || feed.WindowMinutes <= 0 ||
		feed.WindowMinutes > 1440 || feed.BucketMinutes <= 0 || feed.WindowMinutes%feed.BucketMinutes != 0 {
		return Report{}, errors.New("Pokoo 公示时间或统计窗口无效")
	}
	report := Report{UpdatedAt: &feed.UpdatedAt, WindowMinutes: feed.WindowMinutes, BucketMinutes: feed.BucketMinutes}
	details := pokooDetails(catalog)
	seen := make(map[string]bool)
	for _, raw := range feed.Items {
		var m pokooObservation
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		platform := m.platform()
		if platform == "" {
			continue
		}
		if strings.TrimSpace(m.ID) == "" || seen[m.ID] {
			return Report{}, errors.New("Pokoo 公示模型 ID 缺失或重复")
		}
		seen[m.ID] = true
		item := m.item(platform)
		var notes []string
		if len(item.Buckets) != feed.WindowMinutes/feed.BucketMinutes {
			notes = append(notes, "公示分时数据不完整")
		}
		d, found := details[m.ID]
		var tiers map[string]json.RawMessage
		switch {
		case !found:
			notes = append(notes, "目录详情未获取")
		case d.BillingMode != m.BillingMode || d.CustomerPrice == nil || m.CustomerPrice == nil || !samePrice(*m.CustomerPrice, *d.CustomerPrice):
			notes = append(notes, "目录与状态页报价未能核对，仅采用状态页数据")
		default:
			tiers = d.DurationPrices
			if c := d.Capabilities; c != nil {
				item.Resolutions, item.Ratios, item.Durations = c.Resolutions, c.Ratios, c.Durations
				item.MinDuration, item.MaxDuration = c.MinDuration, c.MaxDuration
				item.MaxImages, item.MaxVideos, item.MaxAudios = c.MaxRefImages, c.MaxRefVideos, c.MaxRefAudios
			} else {
				notes = append(notes, "目录规格未提供")
			}
		}
		item.Prices = pokooPrices(m.pokooListing, tiers)
		if len(item.Prices) == 0 {
			notes = append(notes, "公示单价未提供")
		}
		if len(notes) > 0 {
			report.Warning = "部分公示数据不完整，请查看模型说明。"
			if item.Note != "" {
				notes = append([]string{item.Note}, notes...)
			}
			item.Note = strings.Join(notes, "。")
		}
		report.Items = append(report.Items, item)
	}
	if len(report.Items) == 0 {
		return Report{}, errors.New("Pokoo 公示未返回目标视频模型")
	}
	return report, nil
}
