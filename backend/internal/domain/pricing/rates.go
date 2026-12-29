package pricing

import (
	"regexp"
	"strings"
	"time"

	"relay/internal/fault"
)

// Rate is a platform sale price, in millionths of one yuan. "*" applies to
// every output resolution without its own rate. Zero is explicitly free.
type Rate struct {
	Resolution string `json:"resolution"`
	Billing    string `json:"billing"`
	UnitMU     int64  `json:"unit_mu"`
}
type Revision struct {
	Version   int64      `json:"version"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Rates     []Rate     `json:"rates"`
}
type Book map[string]Revision

var Resolution = regexp.MustCompile(`(?i)^[0-9]{1,5}(\.[0-9]{1,3})?[pk]$`)

func NormalizeRates(media string, rates []Rate) ([]Rate, error) {
	if rates == nil || len(rates) > 128 {
		return nil, fault.New(400, "invalid_rates", "请提交完整的售价列表，最多 128 条规则。")
	}
	seen := make(map[string]bool)
	normalized := make([]Rate, 0, len(rates))
	for _, p := range rates {
		p.Resolution = strings.ToLower(strings.TrimSpace(p.Resolution))
		if p.Resolution != "*" && !Resolution.MatchString(p.Resolution) || seen[p.Resolution] {
			return nil, fault.New(400, "invalid_resolution", "分辨率格式有误或重复。")
		}
		seen[p.Resolution] = true
		if !(media == "video" && (p.Billing == "per_video" || p.Billing == "per_second") || media == "image" && p.Billing == "per_image") {
			return nil, fault.New(400, "invalid_billing", "视频支持按条或按秒计费，图片支持按张计费。")
		}
		if p.UnitMU < 0 || p.UnitMU > 1_000_000_000_000 {
			return nil, fault.New(400, "invalid_price", "单价需在 0 至 1,000,000 元之间。")
		}
		normalized = append(normalized, p)
	}
	return normalized, nil
}

// Effective returns only the concrete, currently selectable prices. Never
// leak unpublished specs or fall back to another resolution or supplier rate.
func (v Revision) Effective(resolutions []string) []Rate {
	rates := make(map[string]Rate, len(v.Rates))
	for _, p := range v.Rates {
		rates[strings.ToLower(p.Resolution)] = p
	}
	out := []Rate{}
	for _, res := range resolutions {
		p, ok := rates[strings.ToLower(res)]
		if !ok {
			p, ok = rates["*"]
		}
		if ok {
			p.Resolution = res
			out = append(out, p)
		}
	}
	return out
}
