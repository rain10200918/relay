package media

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestFileContract(t *testing.T) {
	f := FileForm{Filename: "a.jpg", MIME: "image/jpeg", Bytes: MaxBytes}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"filename":"a.jpg","content_type":"image/jpeg","size_bytes":134217728}`)))
	if !f.Valid() || f.Digest() != digest {
		t.Fatal("existing idempotency digests must remain stable")
	}
	for _, invalid := range []FileForm{
		{Filename: "  ", MIME: "image/jpeg", Bytes: 12},
		{Filename: "a.jpg", MIME: "image/jpeg", Bytes: MaxBytes + 1},
		{Filename: "a.jpg", MIME: "text/html", Bytes: 10},
		{Filename: "a.jpg", MIME: "image/jpeg", Bytes: 0},
	} {
		if invalid.Valid() {
			t.Fatalf("accepted %+v", invalid)
		}
	}
	if Kind("video/mp4") != "video" || Kind("audio/wave") != "audio" || CanonicalMIME("audio/wave") != "audio/wav" {
		t.Fatal("media type changed")
	}
}
