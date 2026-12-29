package customercatalog

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"relay/internal/domain/pricing"
	"relay/internal/provider/publicstatus"
)

// Disallow free-form text from provider names, promotional labels, upstream
// diagnostics or account metadata, including inside nominal spec fields.
var ratio = regexp.MustCompile(`(?i)^([1-9][0-9]{0,4}:[1-9][0-9]{0,4}|adaptive|auto)$`)

func options(in []string, valid *regexp.Regexp) []string {
	out := []string{}
	for _, s := range in {
		v := strings.TrimSpace(s)
		if valid.MatchString(v) && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(v, x) }) {
			out = append(out, v)
		}
	}
	return out
}

func limit(n *int) *int {
	if n == nil || *n < 0 {
		return nil
	}
	return new(*n)
}

func project(m publicstatus.Item, source string, at time.Time) Model {
	out := Model{ID: m.Platform, Media: m.Media, Status: "unknown", Source: source, ObservedAt: at,
		MaxImages: limit(m.MaxImages), MaxVideos: limit(m.MaxVideos), MaxAudios: limit(m.MaxAudios),
		Resolutions: options(m.Resolutions, pricing.Resolution), AspectRatios: options(m.Ratios, ratio)}
	if len(out.AspectRatios) > 0 {
		out.DefaultAspectRatio = out.AspectRatios[0]
		if m.Media == "video" && slices.Contains(out.AspectRatios, "16:9") {
			out.DefaultAspectRatio = "16:9"
		}
	}
	if m.Media == "video" {
		for _, d := range m.Durations {
			if d > 0 && d <= 3600 {
				out.Durations = append(out.Durations, d)
			}
		}
		if len(out.Durations) > 0 {
			slices.Sort(out.Durations)
			out.Durations = slices.Compact(out.Durations)
			out.MinDuration = out.Durations[0]
			out.MaxDuration = out.Durations[len(out.Durations)-1]
		} else if len(m.Durations) == 0 && m.MinDuration > 0 && m.MinDuration <= m.MaxDuration && m.MaxDuration <= 3600 {
			out.MinDuration, out.MaxDuration = m.MinDuration, m.MaxDuration
		}
	}
	switch m.Status {
	case "available", "flaky", "maintenance", "soldout", "unavailable":
		out.Status = m.Status
	default:
		if source == "public" && m.CatalogAvailable != nil && *m.CatalogAvailable {
			out.Status = "listed"
		}
	}
	out.Available = out.Status == "available" || out.Status == "flaky" || out.Status == "listed"
	return out
}

var priority = map[string]int{"available": 6, "flaky": 5, "listed": 4, "unknown": 3, "maintenance": 2, "soldout": 1, "unavailable": 0}

// Prefer an editable, account-observed profile with complete specs. Never
// construct a fictitious product by merging the limits of several variants.
func prefer(a, b Model) bool {
	if a.Available != b.Available {
		return a.Available
	}
	if a.Source != b.Source {
		return a.Source == "account"
	}
	if a.Status != b.Status {
		return priority[a.Status] > priority[b.Status]
	}
	complete := func(m Model) bool {
		return len(m.Resolutions) > 0 && len(m.AspectRatios) > 0 && (m.Media == "image" || m.MinDuration > 0)
	}
	if complete(a) != complete(b) {
		return complete(a)
	}
	// Prefer richer editable options within an equally healthy source.
	// Refresh timestamps belong to the observation, not the ranking.
	if len(a.Resolutions) != len(b.Resolutions) {
		return len(a.Resolutions) > len(b.Resolutions)
	}
	return len(a.AspectRatios) > len(b.AspectRatios)
}

// Published statistics are specific to the chosen native variant. A missing
// observation is not an outage, and a public success rate is not a tenant SLA.
type Metrics struct {
	Window      string   `json:"window,omitempty"`
	SuccessRate *float64 `json:"success_rate,omitempty"`
	AvgSeconds  *float64 `json:"avg_seconds,omitempty"`
	Minutes     int      `json:"minutes,omitempty"`
	Trend       []string `json:"trend,omitempty"`
}

var windowLabel = regexp.MustCompile(`^近\s*[1-9][0-9]{0,4}\s*(分钟|小时|天)$`)

func publicMetrics(r publicstatus.Report, p publicstatus.Item) *Metrics {
	m := Metrics{SuccessRate: p.SuccessRate, AvgSeconds: p.AvgSeconds}
	if windowLabel.MatchString(p.WindowLabel) {
		m.Window = p.WindowLabel
	}
	if len(p.Buckets) > 0 && len(p.Buckets) <= 120 && r.WindowMinutes > 0 && len(p.Buckets)*r.BucketMinutes == r.WindowMinutes {
		m.Minutes = r.WindowMinutes
		for _, point := range p.Buckets {
			status := point.Status
			if _, ok := priority[status]; !ok || status == "listed" {
				status = "unknown"
			}
			m.Trend = append(m.Trend, status)
		}
	}
	if m.SuccessRate == nil && m.AvgSeconds == nil && len(m.Trend) == 0 {
		return nil
	}
	return &m
}
