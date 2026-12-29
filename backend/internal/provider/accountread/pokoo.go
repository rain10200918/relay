package accountread

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"relay/internal/provider/publicstatus"
)

// GET /v1/models reports what this Key can buy. Do not replace missing fields
// with prices, sample statistics, or availability from the public website.
type pokooOffer struct {
	ID, Name, Category, Status string
	Family                     string      `json:"engine_family"`
	Available                  *bool       `json:"available"`
	Billing                    string      `json:"billing_mode"`
	Points                     json.Number `json:"points"`
	CNY                        json.Number `json:"price_cny"`
	Pricing                    string      `json:"pricing_type"`
	Spec                       struct {
		Resolutions []string `json:"resolutions"`
		Ratios      []string `json:"aspect_ratios"`
		Durations   []int    `json:"durations"`
		Min         int      `json:"min_duration"`
		Max         int      `json:"max_duration"`
		Images      *int     `json:"max_ref_images"`
		Videos      *int     `json:"max_ref_videos"`
		Audios      *int     `json:"max_ref_audios"`
	} `json:"spec_summary"`
}

var pokooSeedanceFamily = regexp.MustCompile(`(?:^|[^a-z0-9])seedance[-_ ]?2[._]?([56])([^0-9.]|$)`)
var pokooDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,12})?$`)

func (m pokooOffer) platform() string {
	if m.Category != "video" {
		return ""
	}
	family := strings.ToLower(strings.TrimSpace(m.Family))
	// A broad family such as "seedance" may carry its version only in the
	// upstream ID or name. Never normalize the ID stored on the item.
	fields := []string{family}
	if family == "" || family == "seedance" {
		fields = []string{strings.ToLower(m.ID), strings.ToLower(m.Name)}
	}
	for _, field := range fields {
		if match := pokooSeedanceFamily.FindStringSubmatch(field); match != nil {
			return "seedance-2." + match[1]
		}
	}
	// The standard Wan family also contains products outside HappyWan.
	if strings.HasPrefix(family, "happywan") || ((family == "" || strings.HasPrefix(family, "wan")) &&
		strings.Contains(strings.ToLower(m.ID+" "+m.Name), "happywan")) {
		return "happywan"
	}
	return ""
}

func (m pokooOffer) item(platform string) publicstatus.Item {
	i := publicstatus.Item{
		ID: m.ID, Name: m.Name, Media: m.Category, Platform: platform, Status: "unknown",
		Resolutions: m.Spec.Resolutions, Ratios: m.Spec.Ratios, Durations: m.Spec.Durations,
		MinDuration: m.Spec.Min, MaxDuration: m.Spec.Max,
		MaxImages: m.Spec.Images, MaxVideos: m.Spec.Videos, MaxAudios: m.Spec.Audios,
	}
	if i.Name == "" {
		i.Name = i.ID
	}
	switch {
	case m.Status == "maintenance":
		i.Status = "maintenance"
	case m.Status == "soldout" || m.Status == "sold_out":
		i.Status = "soldout"
	case m.Available != nil && *m.Available:
		i.Status = "available"
	case m.Available != nil:
		i.Status = "unavailable"
	}

	var unit string
	switch m.Billing {
	case "per_task":
		unit = " / 条"
	case "per_second":
		unit = " / 秒"
	default:
		i.Note = "上游未返回已识别的计费方式"
		return i
	}
	label := "账号单价"
	switch m.Pricing {
	case "fixed_exclusive":
		label = "专属价"
	case "limited_promo":
		label = "活动价"
	}
	for _, p := range []struct {
		amount   json.Number
		currency string
	}{{m.Points, "积分"}, {m.CNY, "元"}} {
		if pokooDecimal.MatchString(p.amount.String()) {
			v, _ := p.amount.Float64()
			i.Prices = append(i.Prices, publicstatus.Price{Label: label, Amount: v, Unit: p.currency + unit, Decimal: p.amount.String()})
		}
	}
	if len(i.Prices) == 0 {
		i.Note = "上游未提供有效账号单价"
	}
	return i
}

func pokooCatalog(body []byte, s *Snapshot) {
	var list struct {
		Object string
		Data   []json.RawMessage
	}
	if json.Unmarshal(body, &list) != nil || list.Object != "list" || list.Data == nil {
		s.Errors = append(s.Errors, "Pokoo 模型目录格式异常")
		return
	}
	s.Authenticated = true
	seen := make(map[string]bool)
	var items []publicstatus.Item
	incomplete := false
	for _, raw := range list.Data {
		var m pokooOffer
		if json.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.ID) == "" || m.Category == "" {
			incomplete = true
			continue
		}
		platform := m.platform()
		if platform == "" {
			if m.Category == "video" && m.Family == "" {
				incomplete = true
			}
			continue
		}
		if seen[m.ID] {
			s.Errors = append(s.Errors, "Pokoo 模型 ID 重复，未采用该目录")
			return
		}
		seen[m.ID] = true
		item := m.item(platform)
		if len(item.Prices) == 0 || item.Status == "unknown" {
			incomplete = true
		}
		items = append(items, item)
	}
	s.Items, s.CatalogSource = items, "account"
	if incomplete {
		s.Warnings = append(s.Warnings, "Pokoo 部分型号、单价或可接单状态缺失")
	}
	if len(items) == 0 {
		s.Warnings = append(s.Warnings, "Pokoo 账号目录未匹配到已支持的视频模型")
	}
}

func pokooBalance(body []byte, s *Snapshot) {
	var b struct {
		Points        json.Number     `json:"balance_points"`
		CNY           json.Number     `json:"balance_cny"`
		PointsPerYuan json.RawMessage `json:"points_per_yuan"`
		Spendable     *bool           `json:"spendable"`
	}
	if json.Unmarshal(body, &b) != nil || !pokooDecimal.MatchString(b.Points.String()) {
		s.Errors = append(s.Errors, "Pokoo 余额格式异常")
		return
	}
	s.Authenticated = true
	s.Balance = &Balance{Amount: b.Points.String(), Unit: "积分"}
	if pokooDecimal.MatchString(b.CNY.String()) {
		s.Balance.CNY = b.CNY.String()
	}
	// Never derive a conversion from two rounded account balances.
	var rate json.Number
	if json.Unmarshal(b.PointsPerYuan, &rate) == nil && pokooDecimal.MatchString(rate.String()) && strings.Trim(rate.String(), "0.") != "" {
		s.Balance.PointsPerYuan = rate.String()
	}
	if b.Spendable != nil && !*b.Spendable {
		s.Warnings = append(s.Warnings, "Pokoo 账号余额当前不可消费")
	}
}

func (c *Client) pokoo(ctx context.Context, key string) Snapshot {
	var s Snapshot
	auth := "Bearer " + key
	models, err := c.get(ctx, "https://pokoo.wiki/v1/models", "Authorization", auth)
	if err != nil {
		s.Errors = append(s.Errors, "Pokoo 模型目录读取失败，"+err.Error())
		if errors.Is(err, errLimited) || ctx.Err() != nil {
			return s
		}
	} else {
		pokooCatalog(models, &s)
	}
	balance, err := c.get(ctx, "https://pokoo.wiki/v1/balance", "Authorization", auth)
	if err != nil {
		s.Errors = append(s.Errors, "Pokoo 余额读取失败，"+err.Error())
	} else {
		pokooBalance(balance, &s)
	}
	return s
}
