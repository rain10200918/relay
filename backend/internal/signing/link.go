// Package signing is shared by the issuer and the media gateway.
package signing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
)

type Signer struct {
	origin  string
	key     []byte
	private bool
}

func New(origin string, master []byte) *Signer {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("relay-object-v1"))
	return &Signer{origin: origin, key: mac.Sum(nil)}
}

// ForTenant issues same-origin links for the authenticated file API. Their
// signatures cannot be used as the worker's standalone /objects capabilities,
// even if the file ID, HTTP method and expiration are identical.
func (s *Signer) ForTenant(tenant string) *Signer {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("relay-private-file-v1\x00"))
	mac.Write([]byte(tenant))
	return &Signer{key: mac.Sum(nil), private: true}
}

func (s *Signer) signature(method, id, expiry string) string {
	h := hmac.New(sha256.New, s.key)
	fmt.Fprintf(h, "%s\n%s\n%s", method, id, expiry)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Signer) Link(method, id string, until time.Time) string {
	ex := strconv.FormatInt(until.Unix(), 10)
	path := s.origin + "/objects/" + id
	if s.private {
		path = "/v1/files/" + id + "/content"
	}
	return path + "?expires=" + ex + "&sig=" + s.signature(method, id, ex)
}
func (s *Signer) Verify(method, id, expires, sig string) bool {
	if method == "HEAD" {
		method = "GET"
	}
	sec, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && uuid.Validate(id) == nil && sec > time.Now().Unix() && hmac.Equal([]byte(s.signature(method, id, expires)), []byte(sig))
}
