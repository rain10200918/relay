package dto

type Reference struct {
	ID   string `json:"file_id"`
	Type string `json:"type"`
	Role string `json:"role"`
}
type Input struct {
	Model      string      `json:"model"`
	Prompt     string      `json:"prompt"`
	Duration   int         `json:"duration,omitempty"`
	Count      int         `json:"count,omitempty"`
	Ratio      string      `json:"aspect_ratio,omitempty"`
	Resolution string      `json:"resolution"`
	Route      string      `json:"route_class,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	Refs       []Reference `json:"references,omitempty"`
	Max        *int64      `json:"max_charge_mu,omitempty"`
}
