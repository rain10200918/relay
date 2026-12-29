// Package identity describes subjects and public projections. Only Customer
// principals carry a tenant. Service keys never receive a session digest.
package identity

import "time"

const (
	Customer = "customer"
	Admin    = "admin"
)

type Principal struct {
	UserID, TenantID, Role, KeyID string
	Session                       []byte
}
type User struct {
	ID             string    `json:"id"`
	Role           string    `json:"role"`
	Email          string    `json:"email"`
	Name           string    `json:"name"`
	TenantID       string    `json:"tenant_id"`
	Enabled        bool      `json:"enabled"`
	MaxOutstanding int       `json:"max_outstanding"`
	Available      int64     `json:"available_mu"`
	Held           int64     `json:"held_mu"`
	Spent          int64     `json:"spent_mu"`
	Keys           int       `json:"key_count"`
	Created        time.Time `json:"created_at"`
}
type Credential struct {
	ID, Role, TenantID, Name, Email string
	Salt, Hash, Recovery            []byte
	Revision                        int64
	Enabled                         bool
}
type KeySpec struct {
	Name    string     `json:"name"`
	Scopes  []string   `json:"scopes"`
	Expires *time.Time `json:"expires_at"`
	Daily   int64      `json:"daily_limit"`
	Limit   int64      `json:"limit_mu"`
	Enabled bool       `json:"enabled"`
}
type Key struct {
	KeySpec
	ID       string     `json:"id"`
	Prefix   string     `json:"prefix"`
	Created  time.Time  `json:"created_at"`
	Last     *time.Time `json:"last_used_at"`
	Requests int64      `json:"requests"`
	Today    int64      `json:"today_requests"`
	Spent    int64      `json:"spent_mu"`
}
type Adjustment struct {
	Delta     int64  `json:"delta_mu"`
	Reason    string `json:"reason"`
	RequestID string `json:"request_id"`
}
type Policy struct {
	Enabled        *bool `json:"enabled"`
	MaxOutstanding int   `json:"max_outstanding"`
}
type Entry struct {
	Seq       int64     `json:"seq"`
	Kind      string    `json:"kind"`
	Amount    int64     `json:"amount_mu"`
	Available int64     `json:"after_available_mu"`
	Created   time.Time `json:"created_at"`
	TaskID    *string   `json:"task_id"`
	Reason    string    `json:"reason,omitempty"`
}
