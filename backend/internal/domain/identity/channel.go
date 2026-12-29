package identity

import "time"

// ChannelCredential is private vault data, never part of the HTTP projection.
type ChannelCredential struct {
	ID, Provider, Name, Key string
	RetryAt                 time.Time
}
