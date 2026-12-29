package publicstatus

import (
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Only decode documented catalog attributes. A listed model or a marketing
// claim in its description is not an observation of availability.
type starModel struct {
	Model, DisplayName, Family, ModelType string
	Resolutions, AspectRatios             []string
	MinDuration, MaxDuration              int
	MaxImages, MaxVideos, MaxAudios       *int
	VideoRequired                         bool
	BillingMode, PriceUnit, Currency      string
	PriceBeans                            json.Number
	ResolutionPrices                      map[string]json.Number
}

var (
	starSeedance = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])seedance[ ._-]*(?:sd)?2[ ._-]*([56])(?:$|[^0-9])`)
	starWan      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])happy[ ._-]*wan(?:$|[^a-z])`)
	starImage    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])gpt[ ._-]*image[ ._-]*2[ ._-]*6(?:$|[^0-9])`)
)

func (m starModel) platform() string {
	// Versions, flash variants and promotional names change independently.
	// Prefer the ID. Allow a family-matched display name for opaque IDs.
	for _, s := range []string{m.Model, m.DisplayName} {
		switch strings.ToUpper(m.Family) {
		case "", "SEEDANCE":
			if version := starSeedance.FindStringSubmatch(s); version != nil {
				return "seedance-2." + version[1]
			}
		}
		if (m.Family == "" || strings.EqualFold(m.Family, "WAN")) && starWan.MatchString(s) {
			return "happywan"
		}
		if (m.Family == "" || strings.EqualFold(m.Family, "GPT_IMAGE")) && starImage.MatchString(s) {
			return "gpt-image-2.6"
		}
	}
	if m.Model == "STARCREATE_V1" {
		return "seedance-2.5"
	}
	return ""
}

func parseStarcreate(catalog, _ []byte) (Report, error) {
	var entries []starModel
	if err := json.Unmarshal(catalog, &entries); err != nil || entries == nil {
		return Report{}, errors.New("星创公开目录无效")
	}
	out := Report{Warning: "星创仅列出目录可用的型号，运行状态和成功率需登录官方页面查看。", Items: []Item{}}
	for _, m := range entries {
		platform := m.platform()
		if platform == "" || m.Model == "" {
			continue
		}
		item := Item{
			ID: m.Model, Name: m.DisplayName, Platform: platform, Status: "unknown", CatalogAvailable: new(true),
			Media: "video", Resolutions: m.Resolutions, Ratios: m.AspectRatios,
			MinDuration: m.MinDuration, MaxDuration: m.MaxDuration,
			MaxImages: m.MaxImages, MaxVideos: m.MaxVideos, MaxAudios: m.MaxAudios,
			Prices: m.prices(), VideoRequired: m.VideoRequired,
		}
		if item.Name == "" {
			item.Name = item.ID
		}
		if platform == "gpt-image-2.6" {
			item.Media = "image"
		}
		if m.ModelType == "" || strings.EqualFold(m.ModelType, item.Media) {
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

func (m starModel) prices() []Price {
	if m.Currency != "" && m.Currency != "HAPPY_BEANS" {
		return nil
	}
	var unit string
	switch {
	case m.BillingMode == "PER_REQUEST" || m.BillingMode == "" && m.PriceUnit == "REQUEST":
		unit = "豆 / 次"
	case m.BillingMode == "PER_SECOND" || m.BillingMode == "" && m.PriceUnit == "SECOND":
		unit = "豆 / 秒"
	default:
		return nil
	}
	var prices []Price
	add := func(label string, value json.Number, unit string) {
		if amount, err := value.Float64(); err == nil && amount >= 0 {
			prices = append(prices, Price{Label: label, Amount: amount, Unit: unit, Decimal: value.String()})
		}
	}
	if len(m.ResolutionPrices) == 0 {
		add(strings.Join(m.Resolutions, " / "), m.PriceBeans, unit)
		return prices
	}
	// Preserve the catalog's resolution order and keep input pricing beside
	// each base rate. Include new tiers even if absent from resolutions.
	tiers := slices.Clone(m.Resolutions)
	for _, key := range slices.Sorted(maps.Keys(m.ResolutionPrices)) {
		res := strings.TrimSuffix(key, "_with_video")
		if !slices.Contains(tiers, res) {
			tiers = append(tiers, res)
		}
	}
	for _, res := range tiers {
		add(res, m.ResolutionPrices[res], unit)
		rate := m.ResolutionPrices[res+"_with_video"]
		// https://starcreateai.com/open-api/pricing/ distinguishes a
		// per-input-second surcharge from an alternative per-second rate.
		switch {
		case m.Model == "SEEDANCE_26_FLASH_V3":
			add(res+" · 参考视频附加费", rate, "豆 / 秒")
		case m.Model == "SEEDANCE_25_PER_SECOND":
			add(res+" · 生成与参考视频总时长", rate, unit)
		case unit == "豆 / 秒":
			add(res+" · 含参考视频", rate, unit)
		default:
			add(res+" · 含参考视频", rate, "豆 · 单位未公示")
		}
	}
	return prices
}
