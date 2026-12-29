// Package starcreate implements StarCreate's native asynchronous protocol.
// The caller owns routing, catalog approval, request durability and settlement.
package starcreate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	errWire    = errors.New("starcreate: invalid request")
	errJSON    = errors.New("starcreate: invalid response")
	uuid       = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
	taskID     = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
	amount     = regexp.MustCompile("^(0|[1-9][0-9]{0,14})([.][0-9]{1,18})?$")
	scientific = regexp.MustCompile("^[0-9]{1,15}([.][0-9]{1,18})?[Ee][+-]?[0-9]{1,2}$")
	hostname   = regexp.MustCompile("^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.])+[a-z]{2,63}$")
	apiPath    = regexp.MustCompile("^/api/[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$")
	unsafeURL  = regexp.MustCompile(`[\x00-\x20\x7f\\#]`)
)

const maxRequestBytes = 2 << 20

// Some catalog prices use exponent notation (e.g. 4E+1). Normalize
// without binary floats; reject values that would require rounding.
func decimal(raw []byte) string {
	if amount.Match(raw) {
		return string(raw)
	}
	if !scientific.Match(raw) {
		return ""
	}
	n, ok := new(big.Rat).SetString(string(raw))
	if !ok {
		return ""
	}
	scale, exact := n.FloatPrec()
	if !exact || scale > 18 {
		return ""
	}
	s := n.FloatString(scale)
	if !amount.MatchString(s) {
		return ""
	}
	return s
}

// Keep fields sorted to give frozen requests the same deterministic ordering
// as the V3.1 reference. Internal prices, callbacks and count never go upstream.
type request struct {
	Aspect     string   `json:"aspect_ratio"`
	Audios     []string `json:"audios,omitempty"`
	ID         string   `json:"client_request_id"`
	Duration   int      `json:"duration,omitempty"`
	Images     []string `json:"images,omitempty"`
	Model      string   `json:"model"`
	Prompt     string   `json:"prompt"`
	Resolution string   `json:"resolution,omitempty"`
	Videos     []string `json:"videos,omitempty"`
}

// Build accepts only reviewed model parameters and platform-issued reference
// URLs. Check the catalog, owner and expiry of each reference before calling.
func Build(media, model, requestID, prompt, resolution, aspect string, duration int, images, videos, audios []string) ([]byte, error) {
	if media == "image" && resolution == "base" {
		resolution = ""
	}
	q := request{Aspect: aspect, Audios: audios, ID: requestID, Duration: duration, Images: images, Model: model,
		Prompt: prompt, Resolution: resolution, Videos: videos}
	if !q.valid(media, true) {
		return nil, errWire
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(q) != nil || buf.Len() > maxRequestBytes {
		return nil, errWire
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func (q request) valid(media string, allowLocal bool) bool {
	if !uuid.MatchString(q.ID) || q.ID == "00000000-0000-0000-0000-000000000000" ||
		len(q.Images)+len(q.Videos)+len(q.Audios) > 128 || q.Resolution == "base" {
		return false
	}
	for _, val := range []string{q.Model, q.Prompt, q.Aspect} {
		if !utf8.ValidString(val) || strings.TrimSpace(val) == "" {
			return false
		}
	}
	if media == "image" {
		if q.Duration != 0 || len(q.Videos)+len(q.Audios) > 0 {
			return false
		}
	} else if media != "video" || q.Duration <= 0 || strings.TrimSpace(q.Resolution) == "" {
		return false
	}
	for _, group := range [][]string{q.Images, q.Videos, q.Audios} {
		for _, link := range group {
			if httpsHost(link) == "" && !(allowLocal && localReference(link)) {
				return false
			}
		}
	}
	return true
}

func parseBody(media string, data []byte, mock bool) (request, error) {
	var q request
	if len(data) > maxRequestBytes || !uniqueJSON(data) {
		return q, errWire
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || !q.valid(media, mock) {
		return request{}, errWire
	}
	// Go's JSON decoder folds case. Reject alternate spellings and keys
	// absent from this operation even when their values are null or zero.
	var keys map[string]json.RawMessage
	if json.Unmarshal(data, &keys) != nil {
		return request{}, errWire
	}
	for key, value := range keys {
		if string(value) == "null" {
			return request{}, errWire
		}
		switch key {
		case "aspect_ratio", "client_request_id", "images", "model", "prompt", "resolution":
		case "duration", "videos", "audios":
			if media != "video" {
				return request{}, errWire
			}
		default:
			return request{}, errWire
		}
	}
	return q, nil
}

func httpsHost(link string) string {
	if !strings.HasPrefix(link, "https://") || unsafeURL.MatchString(link) {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil || u.User != nil || !hostname.MatchString(u.Host) || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	return u.Host
}

// Detect duplicate keys (including escaped equivalents) before decoding an
// untrusted receipt. A last-key-wins decoder could turn ambiguity into a refund.
func uniqueJSON(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		token, err := d.Token()
		if err != nil || depth > 64 {
			return false
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for d.More() {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok || seen[key] || !value(depth+1) {
					return false
				}
				seen[key] = true
			}
		case json.Delim('['):
			for d.More() {
				if !value(depth + 1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = d.Token()
		return err == nil
	}
	if !value(0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
