package pokoo

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"relay/internal/config"
	"relay/internal/pokoodata"
	"relay/internal/provider"
)

// Use only documented fields. The platform's request UUID remains in the
// one-shot dispatch ticket; Pokoo makes no idempotency promise for it.
type request struct {
	Model      string   `json:"model"`
	Prompt     string   `json:"prompt"`
	Ratio      string   `json:"ratio"`
	Resolution string   `json:"resolution"`
	Duration   int      `json:"duration,omitempty"`
	Images     []string `json:"images,omitempty"`
	Videos     []string `json:"videos,omitempty"`
	Audios     []string `json:"audios,omitempty"`
}

var (
	refPath = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}\?expires=[1-9][0-9]{8,11}&sig=[a-f0-9]{64}$`)
)

func signedRef(link string, mock bool) bool {
	prefix := config.LocalObjectPrefix()
	if !mock {
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" {
			return false
		}
		prefix = "https://" + u.Host + "/objects/"
	}
	tail, ok := strings.CutPrefix(link, prefix)
	return prefix != "" && ok && refPath.MatchString(tail)
}

// The reviewed fixture is also the outbound allowlist. Public availability
// changes can never inject a new model, enable another operation or change
// the accepted duration/format of an in-flight request.
var approved = func() map[string]entry {
	var rows []entry
	if json.Unmarshal(pokoodata.Catalog, &rows) != nil {
		return nil
	}
	m := make(map[string]entry, len(rows))
	for _, e := range rows {
		if _, duplicate := m[e.Model]; duplicate || e.Type != "video" || e.Billing != "PER_REQUEST" {
			return nil
		}
		m[e.Model] = e
	}
	return m
}()

func reviewed(id string) bool { _, ok := approved[id]; return ok }

func (q request) fits(e entry) bool {
	return e.Model == q.Model && q.Duration >= e.Min && q.Duration <= e.Max &&
		(len(e.Durations) == 0 || slices.Contains(e.Durations, q.Duration)) &&
		slices.Contains(e.Resolutions, strings.ToLower(q.Resolution)) && slices.Contains(e.Ratios, q.Ratio) &&
		len(q.Images) <= e.Images && len(q.Videos) <= e.Videos && len(q.Audios) <= e.Audios &&
		len(q.Images)+len(q.Videos)+len(q.Audios) <= 60
}

func (q request) valid(media string, mock bool) bool {
	e, ok := approved[q.Model]
	if media != "video" || !ok || !q.fits(e) || q.Resolution != strings.ToUpper(q.Resolution) || strings.TrimSpace(q.Prompt) == "" ||
		!utf8.ValidString(q.Prompt) || utf8.RuneCountInString(q.Prompt) > 45000 {
		return false
	}
	for _, group := range [][]string{q.Images, q.Videos, q.Audios} {
		for _, link := range group {
			if !signedRef(link, mock) {
				return false
			}
		}
	}
	return true
}

func (c *Client) Build(in provider.Request) ([]byte, error) {
	q := request{Model: in.Model, Prompt: in.Prompt, Ratio: in.Aspect, Resolution: strings.ToUpper(in.Resolution),
		Duration: in.Duration, Images: in.Images, Videos: in.Videos, Audios: in.Audios}
	if in.RequestID == "" || !q.valid(in.Media, c.mock) {
		return nil, errWire
	}
	body, err := json.Marshal(q)
	if err != nil || len(body) > maxBody {
		return nil, errWire
	}
	return body, nil
}

// Require the exact canonical wire bytes from Build. This also rejects
// duplicate keys, nulls and outbound fields not part of the approved route.
func parse(media string, b []byte, mock bool) (request, error) {
	var q request
	if len(b) > maxBody || json.Unmarshal(b, &q) != nil || !q.valid(media, mock) {
		return request{}, errWire
	}
	canonical, err := json.Marshal(q)
	if err != nil || !bytes.Equal(canonical, b) {
		return request{}, errWire
	}
	return q, nil
}

// Reject duplicate fields before interpreting an untrusted financial
// receipt. Escaped equivalent keys count as duplicates as well.
func uniqueJSON(body []byte) bool {
	if !utf8.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var walk func(int) bool
	walk = func(depth int) bool {
		token, err := d.Token()
		if err != nil || depth > 48 {
			return false
		}
		switch token {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				raw, err := d.Token()
				k, ok := raw.(string)
				if err != nil || !ok || seen[k] || !walk(depth+1) {
					return false
				}
				seen[k] = true
			}
		case json.Delim('['):
			for d.More() {
				if !walk(depth + 1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = d.Token()
		return err == nil
	}
	if !walk(0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
