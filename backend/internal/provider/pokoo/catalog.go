package pokoo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"regexp"
	"strings"
)

// Model is the per-credential quote, not the public availability card.
// The native specification and its fingerprint are preserved for approval.
type Model struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Category     string          `json:"category"`
	EngineFamily string          `json:"engine_family"`
	Available    bool            `json:"available"`
	Status       string          `json:"status"`
	BillingMode  string          `json:"billing_mode"`
	Points       json.Number     `json:"points"`
	PriceCNY     json.Number     `json:"price_cny"`
	SpecHash     string          `json:"spec_hash"`
	SpecSummary  json.RawMessage `json:"spec_summary"`
	PricingType  string          `json:"pricing_type"`
	Special      bool            `json:"is_special_price"`
	Permanent    bool            `json:"is_permanent_price"`
}

type Balance struct {
	Points        json.Number `json:"balance_points"`
	CNY           json.Number `json:"balance_cny"`
	Spendable     bool        `json:"spendable"`
	PointsPerYuan int         `json:"points_per_yuan"`
}

var amount = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,12})?$`)

func decimal(n json.Number) *big.Rat {
	if !amount.MatchString(string(n)) {
		return nil
	}
	x, _ := new(big.Rat).SetString(string(n))
	return x
}

func positive(n json.Number) bool { x := decimal(n); return x != nil && x.Sign() > 0 }
func matches(points, cny json.Number) bool {
	p, y := decimal(points), decimal(cny)
	return p != nil && y != nil && p.Cmp(y.Mul(y, big.NewRat(10, 1))) == 0
}

func format(x *big.Rat) json.Number {
	scale, _ := x.FloatPrec()
	return json.Number(x.FloatString(scale))
}

func (c *Client) Balance(ctx context.Context) (Balance, error) {
	r, err := c.call(ctx, "/balance", nil)
	if err != nil {
		return Balance{}, err
	}
	var b Balance
	if r.status != 200 || !uniqueJSON(r.body) || json.Unmarshal(r.body, &b) != nil || b.PointsPerYuan != 10 || !matches(b.Points, b.CNY) {
		return Balance{}, errCatalog
	}
	return b, nil
}

func (c *Client) Models(ctx context.Context) ([]Model, error) {
	r, err := c.call(ctx, "/models", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Object string  `json:"object"`
		Data   []Model `json:"data"`
	}
	if r.status != 200 || !uniqueJSON(r.body) || json.Unmarshal(r.body, &list) != nil || list.Object != "list" {
		return nil, errCatalog
	}
	seen := map[string]bool{}
	var models []Model
	for _, m := range list.Data {
		if m.Category != "video" || !reviewed(m.ID) {
			continue
		}
		if m.ID == "" || seen[m.ID] || m.SpecHash == "" || m.EngineFamily == "" || m.Status == "" || m.Available != (m.Status == "online") ||
			m.BillingMode != "per_task" ||
			!positive(m.Points) || !matches(m.Points, m.PriceCNY) || len(m.SpecSummary) < 2 || m.SpecSummary[0] != '{' {
			return nil, errCatalog
		}
		seen[m.ID] = true
		models = append(models, m)
	}
	if len(models) == 0 {
		return nil, errCatalog
	}
	return models, nil
}

// The simulator includes its reviewed aspect ratios in spec_summary. A live
// account needs a separate mapping and contract approval before publication.
type spec struct {
	Durations   []int    `json:"durations,omitempty"`
	Resolutions []string `json:"resolutions"`
	Ratios      []string `json:"aspect_ratios"`
	Min         int      `json:"min_duration"`
	Max         int      `json:"max_duration"`
	Images      int      `json:"max_ref_images"`
	Videos      int      `json:"max_ref_videos"`
	Audios      int      `json:"max_ref_audios"`
}

type entry struct {
	Durations   []int                  `json:"durations,omitempty"`
	Model       string                 `json:"model"`
	Type        string                 `json:"modelType"`
	Name        string                 `json:"displayName"`
	Currency    string                 `json:"currency"`
	Billing     string                 `json:"billingMode"`
	Unit        string                 `json:"priceUnit"`
	Price       json.Number            `json:"pricePoints"`
	Count       int                    `json:"outputCount"`
	Resolutions []string               `json:"resolutions"`
	Prices      map[string]json.Number `json:"resolutionPrices"`
	Ratios      []string               `json:"aspectRatios"`
	Images      int                    `json:"maxImages"`
	Videos      int                    `json:"maxVideos"`
	Audios      int                    `json:"maxAudios"`
	Min         int                    `json:"minDuration"`
	Max         int                    `json:"maxDuration"`
}

func (e entry) fingerprint() string {
	raw, _ := json.Marshal(e)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (c *Client) Catalog(ctx context.Context) ([]json.RawMessage, error) {
	if !c.mock {
		return nil, errCatalog
	}
	models, err := c.Models(ctx)
	if err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	for _, m := range models {
		if !m.Available {
			continue
		}
		var s spec
		if json.Unmarshal(m.SpecSummary, &s) != nil || len(s.Ratios) == 0 || len(s.Resolutions) == 0 {
			return nil, errCatalog
		}
		e := entry{Durations: s.Durations, Model: m.ID, Type: m.Category, Name: m.Name, Price: m.Points, Currency: "KOKO_POINTS", Count: 1,
			Billing: "PER_REQUEST", Unit: "REQUEST", Ratios: s.Ratios, Images: s.Images, Videos: s.Videos, Audios: s.Audios, Min: s.Min, Max: s.Max, Prices: map[string]json.Number{}}
		for _, res := range s.Resolutions {
			res = strings.ToLower(res)
			e.Resolutions = append(e.Resolutions, res)
			e.Prices[res] = m.Points
		}
		if m.SpecHash != e.fingerprint() {
			return nil, errCatalog
		}
		row, err := json.Marshal(e)
		if err != nil {
			return nil, errCatalog
		}
		rows = append(rows, row)
	}
	return rows, nil
}
