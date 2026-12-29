// Package publicstatus reads anonymous provider observations only. The results
// are never imported as purchase contracts, customer prices or order receipts.
package publicstatus

import "time"

type Report struct {
	Provider      string     `json:"provider"`            // set by transport
	FetchedAt     time.Time  `json:"fetchedAt"`           // set by transport
	UpdatedAt     *time.Time `json:"updatedAt,omitempty"` // upstream timestamp if supplied
	WindowMinutes int        `json:"windowMinutes,omitempty"`
	BucketMinutes int        `json:"bucketMinutes,omitempty"`
	Warning       string     `json:"warning,omitempty"` // brief safe Chinese text if data incomplete
	Items         []Item     `json:"items"`
}

type Item struct {
	ID               string   `json:"id"`
	Platform         string   `json:"platform"` // seedance-2.6, seedance-2.5, happywan, gpt-image-2.6
	Name             string   `json:"name"`
	Media            string   `json:"media"`  // video or image
	Status           string   `json:"status"` // available, flaky, unavailable, maintenance, soldout, unknown
	CatalogAvailable *bool    `json:"catalogAvailable,omitempty"`
	Note             string   `json:"note,omitempty"`
	WindowLabel      string   `json:"windowLabel,omitempty"`
	SuccessRate      *float64 `json:"successRate,omitempty"` // percent 0..100
	FailRate         *float64 `json:"failRate,omitempty"`
	AvgSeconds       *float64 `json:"avgSeconds,omitempty"`
	Buckets          []Bucket `json:"buckets,omitempty"`
	Prices           []Price  `json:"prices,omitempty"`
	Resolutions      []string `json:"resolutions,omitempty"`
	Ratios           []string `json:"ratios,omitempty"`
	Durations        []int    `json:"durations,omitempty"`
	MinDuration      int      `json:"minDuration,omitempty"`
	MaxDuration      int      `json:"maxDuration,omitempty"`
	MaxImages        *int     `json:"maxImages,omitempty"`
	VideoRequired    bool     `json:"videoRequired,omitempty"`
	MaxVideos        *int     `json:"maxVideos,omitempty"`
	MaxAudios        *int     `json:"maxAudios,omitempty"`
}

type Price struct {
	Label   string  `json:"label"` // e.g. 720p · 含参考视频
	Amount  float64 `json:"amount"`
	Unit    string  `json:"unit"` // e.g. 豆 / 秒, 积分 / 条
	Decimal string  `json:"-"`    // Original decimal retained for cost arithmetic.
}

type Bucket struct {
	Status      string   `json:"status"` // same as Item.Status
	Start       string   `json:"start,omitempty"`
	End         string   `json:"end,omitempty"`
	SuccessRate *float64 `json:"successRate,omitempty"`
	AvgSeconds  *float64 `json:"avgSeconds,omitempty"`
}
