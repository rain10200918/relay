// Package media defines the file contract shared by upload, storage and delivery.
package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const MaxBytes = 128 << 20

var (
	ErrUploadClosed = errors.New("upload closed")
	ErrUnavailable  = errors.New("file unavailable")
)

// FileForm must keep its field order and JSON tags stable for historical request digests.
type FileForm struct {
	Filename string `json:"filename"`
	MIME     string `json:"content_type"`
	Bytes    int64  `json:"size_bytes"`
}

func (f FileForm) Valid() bool {
	return f.Bytes > 0 && f.Bytes <= MaxBytes && Kind(f.MIME) != "" && strings.TrimSpace(f.Filename) != "" && len(f.Filename) <= 255
}

func (f FileForm) Digest() string {
	data, _ := json.Marshal(f)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func CanonicalMIME(mime string) string {
	if mime == "audio/wave" {
		return "audio/wav"
	}
	return mime
}

func Kind(mime string) string {
	switch CanonicalMIME(mime) {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return "image"
	case "video/mp4", "video/webm", "video/quicktime":
		return "video"
	case "audio/mpeg", "audio/mp4", "audio/wav", "audio/x-wav", "audio/ogg", "audio/flac":
		return "audio"
	}
	return ""
}

type UploadLease struct {
	MIME  string
	Size  int64
	Stamp time.Time
}

// Meta describes the stored bytes, measured duration in milliseconds, and readback digest.
type Meta struct {
	Size, Duration int64
	Width, Height  int
	SHA, MIME, Key string
}

// Delivery is fenced by the per-attempt claim count. Its URL remains encrypted at rest.
type Delivery struct {
	AttemptID, TaskID, TenantID, Kind string
	EncryptedURL                      []byte
	Lease                             int
}
