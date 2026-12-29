// Frozen serial-release scheduling code, testkit only.
package serial

// Source binds a budget scope to the single credential that may send and
// poll this route. It never contains the plaintext key.
type Source struct{ Scope, Credential string }

type Candidate struct {
	Site    string   `json:"site"`
	Model   string   `json:"model"`
	Cost    int64    `json:"cost"`
	Metrics *Metrics `json:"metrics,omitempty"`
}
