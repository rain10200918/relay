package asset

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"relay/internal/domain/media"
	"relay/internal/fault"
	"relay/internal/signing"
)

const fileID = "c5a03934-f7d7-4534-9c8a-1bb4e42ab5b0"

// Only the repository methods exercised by each use case are implemented.
type upload struct {
	Repository
	Store
	claimErr                  error
	putErr                    error
	recorded                  media.FileForm
	stored                    media.Meta
	stamp, verified, released time.Time
}

func (u *upload) Register(ctx context.Context, key string, form media.FileForm) (string, error) {
	u.recorded = form
	return fileID, nil
}
func (u *upload) ClaimUpload(ctx context.Context, id string) (media.UploadLease, error) {
	return media.UploadLease{Stamp: u.stamp, MIME: "image/jpeg", Size: 256}, u.claimErr
}
func (u *upload) ReleaseUpload(ctx context.Context, id string, stamp time.Time) error {
	u.released = stamp
	return nil
}
func (u *upload) VerifyUpload(ctx context.Context, id string, stamp time.Time, m media.Meta) error {
	if m != u.stored {
		return errors.New("wrong metadata")
	}
	u.verified = stamp
	return nil
}
func (u *upload) Put(ctx context.Context, src io.Reader, kind string, size int64) (media.Meta, error) {
	if _, ok := ctx.Deadline(); !ok || kind != "image" || size != 256 {
		return media.Meta{}, errors.New("wrong upload contract")
	}
	return u.stored, u.putErr
}
func (u *upload) Files(ctx context.Context, id string) ([]map[string]any, error) {
	return []map[string]any{{"id": fileID, "status": "ready"}, {"id": "pending", "status": "verifying"}}, nil
}
func TestUploadLease(t *testing.T) {
	for _, test := range []struct {
		name, code       string
		claimErr, putErr error
		key              string
	}{
		{"pass", "", nil, nil, "verified-key"},
		{"closed", "upload_closed", media.ErrUploadClosed, nil, ""},
		{"invalid", "invalid_media", nil, errors.New("invalid file"), ""},
		{"storage", "upload_unavailable", nil, errors.New("storage I/O"), "unverified-key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			u := &upload{claimErr: test.claimErr, putErr: test.putErr, stored: media.Meta{Key: test.key}, stamp: time.Now()}
			s := New(u, u, nil)
			err := s.Upload(context.Background(), fileID, strings.NewReader("example"))
			if test.code == "" {
				if err != nil || !u.verified.Equal(u.stamp) || !u.released.IsZero() {
					t.Fatalf("verification failed: %v", err)
				}
				return
			}
			var e *fault.Error
			if !errors.As(err, &e) || e.Code != test.code || !u.verified.IsZero() {
				t.Fatalf("unexpected failure %v", err)
			}
			if u.released.Equal(u.stamp) != (test.putErr != nil) {
				t.Fatal("must only release a lease after acquiring it")
			}
		})
	}
}
func TestGrantAndReadAvailability(t *testing.T) {
	u := &upload{}
	s := New(u, u, signing.New("http://127.0.0.1:8810", make([]byte, 32)))
	ctx := context.Background()
	form := media.FileForm{Filename: "a.wav", MIME: "audio/wave", Bytes: 65}
	if _, err := s.Register(ctx, "", form); err == nil {
		t.Fatal("empty key accepted")
	}
	g, err := s.Register(ctx, "key-1", form)
	if err != nil || g.ID != fileID || g.Headers["Content-Type"] != "audio/wav" || u.recorded.MIME != "audio/wav" || !strings.Contains(g.URL, "/objects/"+fileID+"?") {
		t.Fatalf("bad grant: %v", err)
	}
	files, err := s.Files(ctx, "")
	if err != nil || files[0]["url"] == nil || files[1]["url"] != nil {
		t.Fatal("invalid read grant")
	}
}
