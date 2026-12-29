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
	origin string
	key    []byte
}

func New(origin string, master []byte) *Signer {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("relay-object-v1"))
	return &Signer{origin: origin, key: mac.Sum(nil)}
}
func (s *Signer) signature(method, id, expiry string) string {
	h := hmac.New(sha256.New, s.key)
	fmt.Fprintf(h, "%s\n%s\n%s", method, id, expiry)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Signer) Link(method, id string, until time.Time) string {
	ex := strconv.FormatInt(until.Unix(), 10)
	return s.origin + "/objects/" + id + "?expires=" + ex + "&sig=" + s.signature(method, id, ex)
}
func (s *Signer) Verify(method, id, expires, sig string) bool {
	if method == "HEAD" {
		method = "GET"
	}
	sec, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && uuid.Validate(id) == nil && sec > time.Now().Unix() && hmac.Equal([]byte(s.signature(method, id, expires)), []byte(sig))
}
