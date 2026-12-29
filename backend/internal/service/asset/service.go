// Package asset coordinates grants, file validation and publication. File
// persistence, object storage and signature operations are separate concerns.
package asset

import (
	"context"
	"errors"
	"io"
	"log"
	"time"

	"relay/internal/domain/identity"
	"relay/internal/domain/media"
	"relay/internal/fault"
	"relay/internal/signing"
)

type Repository interface {
	Register(context.Context, string, media.FileForm) (string, error)
	ClaimUpload(context.Context, string) (media.UploadLease, error)
	ReleaseUpload(context.Context, string, time.Time) error
	VerifyUpload(context.Context, string, time.Time, media.Meta) error
	Complete(context.Context, string) error
	Files(context.Context, string) ([]map[string]any, error)
	Object(context.Context, string) (media.Meta, error)
}

type Store interface {
	Put(context.Context, io.Reader, string, int64) (media.Meta, error)
	Open(context.Context, string) (io.ReadSeekCloser, error)
}

type Service struct {
	repo   Repository
	store  Store
	signer *signing.Signer
}

func New(repo Repository, store Store, signer *signing.Signer) *Service {
	return &Service{repo: repo, store: store, signer: signer}
}

type Grant struct {
	ID        string            `json:"file_id"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	URL       string            `json:"url"`
	ExpiresAt time.Time         `json:"expires_at"`
}

func (s *Service) Register(ctx context.Context, idem string, f media.FileForm) (Grant, error) {
	f.MIME = media.CanonicalMIME(f.MIME)
	if !identity.ValidIdem(idem) || !f.Valid() {
		return Grant{}, fault.New(422, "invalid_upload", "请核对文件名、类型、幂等键和大小，单文件上限 128 MiB")
	}
	id, err := s.repo.Register(ctx, idem, f)
	if err != nil {
		return Grant{}, err
	}
	end := time.Now().Add(15 * time.Minute)
	return Grant{ID: id, Method: "PUT", Headers: map[string]string{"Content-Type": f.MIME}, URL: s.signer.Link("PUT", id, end), ExpiresAt: end}, nil
}

func (s *Service) Verify(method, id, expires, sig string) bool {
	return s.signer.Verify(method, id, expires, sig)
}

// Upload finishes only after readback verification. Any cleanup uses the same
// lease stamp so a timed-out writer cannot reset another writer's upload.
func (s *Service) Upload(ctx context.Context, id string, body io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	lease, err := s.repo.ClaimUpload(ctx, id)
	if errors.Is(err, media.ErrUploadClosed) {
		return fault.New(409, "upload_closed", "文件已提交或正在上传")
	}
	if err != nil {
		return err
	}
	m, err := s.store.Put(ctx, body, media.Kind(lease.MIME), lease.Size)
	if err != nil {
		log.Printf("input validation/storage: %s", fault.Safe(err))
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		if resetErr := s.repo.ReleaseUpload(cleanup, id, lease.Stamp); resetErr != nil {
			log.Printf("release upload: %s", fault.Safe(resetErr))
		}
		if m.Key != "" || ctx.Err() != nil {
			return fault.New(502, "upload_unavailable", "文件暂未存储成功，请重试")
		}
		return fault.New(422, "invalid_media", "请检查文件内容、类型、时长和大小")
	}
	return s.repo.VerifyUpload(ctx, id, lease.Stamp, m)
}

func (s *Service) Open(ctx context.Context, id string) (io.ReadSeekCloser, media.Meta, error) {
	m, err := s.repo.Object(ctx, id)
	if err != nil {
		return nil, m, err
	}
	stream, err := s.store.Open(ctx, m.Key)
	if err != nil {
		return nil, m, fault.New(502, "storage_unavailable", "文件暂时不可读，请稍后重试")
	}
	return stream, m, nil
}

func (s *Service) Complete(ctx context.Context, id string) error {
	return s.repo.Complete(ctx, id)
}

func (s *Service) Files(ctx context.Context, id string) ([]map[string]any, error) {
	files, err := s.repo.Files(ctx, id)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(time.Hour)
	for _, file := range files {
		if file["status"] == "ready" {
			fileID, ok := file["id"].(string)
			if !ok {
				return nil, errors.New("file identity missing")
			}
			file["url"] = s.signer.Link("GET", fileID, until)
		}
	}
	return files, nil
}
