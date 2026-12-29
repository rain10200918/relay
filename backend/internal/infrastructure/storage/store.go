// Package storage stores private media under isolated keys and validates bytes on readback.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"go.yaml.in/yaml/v3"

	"relay/internal/domain/media"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

type Store struct {
	local, endpoint, bucket, prefix string
	s3                              *minio.Client
	validation                      chan struct{}
}

func New(root string) (*Store, error) {
	snap := map[string]string{}
	if path := os.Getenv("SNAP_STORAGE_FILE"); path != "" {
		b, e := os.ReadFile(path)
		if e != nil {
			return nil, e
		}
		if yaml.Unmarshal(b, &snap) != nil {
			return nil, errors.New("invalid Snap config")
		}
	}
	s := &Store{local: filepath.Join(root, "objects"), endpoint: env("S3_ENDPOINT", snap["STORAGE_LOCAL_ENDPOINT"]), bucket: env("S3_BUCKET", "seedance"), prefix: env("S3_PREFIX", "relay-local")}
	s.validation = make(chan struct{}, inspectionSlots(runtime.GOMAXPROCS(0)))
	if !regexp.MustCompile("^relay-[a-z0-9_-]{1,48}$").MatchString(s.prefix) {
		return nil, errors.New("S3_PREFIX must be relay-xxx")
	}
	if s.endpoint == "" {
		if os.Getenv("SNAP_STORAGE_FILE") != "" {
			return nil, errors.New("Snap S3 endpoint missing")
		}
		s.endpoint = "file://local"
		s.bucket = "local"
		return s, os.MkdirAll(s.local, 0700)
	}
	u, e := url.Parse(s.endpoint)
	ak, sk := env("S3_ACCESS_KEY", snap["STORAGE_LOCAL_ACCESS_KEY"]), env("S3_SECRET_KEY", snap["STORAGE_LOCAL_SECRET_KEY"])
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || strings.Trim(u.Path, "/") != "" || ak == "" || sk == "" {
		return nil, errors.New("incomplete S3 configuration")
	}
	s.s3, e = minio.New(u.Host, &minio.Options{Secure: true, Region: env("S3_REGION", "us-east-1"), BucketLookup: minio.BucketLookupPath, Creds: credentials.NewStaticV4(ak, sk, "")})
	return s, e
}

// Budget three two-thread decoders per eight CPUs. Reserve CPU for
// the spool, lease renewals and S3. This limit is per replica.
func inspectionSlots(cpus int) int { return min(4, max(1, 3*cpus/8)) }

func (s *Store) InspectionSlots() int { return cap(s.validation) }

func (s *Store) Driver() string {
	if s.s3 != nil {
		return "SeaweedFS · S3"
	}
	return "本地私有存储"
}
func (s *Store) path(id string) string { return s.prefix + "/v1/" + id }

func (s *Store) Open(ctx context.Context, id string) (io.ReadSeekCloser, error) {
	if uuid.Validate(id) != nil {
		return nil, errors.New("object id")
	}
	if s.s3 == nil {
		return os.Open(filepath.Join(s.local, id))
	}
	return s.s3.GetObject(ctx, s.bucket, s.path(id), minio.GetObjectOptions{})
}

func (s *Store) Endpoint() string { return s.endpoint }
func (s *Store) Bucket() string   { return s.bucket }

// 对象键由服务端生成，签名 PUT 不能覆盖经过验真的原件。写后从同一存储读回比对摘要。
func (s *Store) Put(ctx context.Context, src io.Reader, kind string, size int64) (media.Meta, error) {
	return s.put(ctx, src, kind, size, uuid.Nil, false)
}

// PutDelivery names output bytes by the durable attempt, never by its lease.
// Every retry still downloads, decodes and hashes the provider's actual file.
func (s *Store) PutDelivery(ctx context.Context, src io.Reader, kind, attemptID string, retry bool) (media.Meta, error) {
	attempt, err := uuid.Parse(attemptID)
	if err != nil || attempt == uuid.Nil {
		return media.Meta{}, errors.New("invalid delivery attempt")
	}
	return s.put(ctx, src, kind, 0, attempt, retry)
}

func (s *Store) put(ctx context.Context, src io.Reader, kind string, size int64, attempt uuid.UUID, retry bool) (media.Meta, error) {
	delivery := attempt != uuid.Nil
	dir := ""
	if delivery && s.s3 == nil {
		dir = s.local // same filesystem for atomic, create-only publication
	}
	f, e := os.CreateTemp(dir, "relay-media-")
	if e != nil {
		return media.Meta{}, e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, media.MaxBytes+1))
	if e != nil || n <= 0 || n > media.MaxBytes || size > 0 && n != size {
		return media.Meta{}, errors.New("invalid media size")
	}
	select {
	case s.validation <- struct{}{}:
	case <-ctx.Done():
		return media.Meta{}, ctx.Err()
	}
	m, e := inspect(ctx, f.Name(), kind)
	<-s.validation
	if e != nil {
		return m, e
	}
	m.Size = n
	digest := h.Sum(nil)
	m.SHA = hex.EncodeToString(digest)
	if delivery {
		m.Key = uuid.NewHash(sha256.New(), attempt, digest, 8).String()
	} else {
		m.Key = uuid.NewString()
	}
	if _, e = f.Seek(0, 0); e != nil {
		return m, e
	}
	if s.s3 != nil {
		opts := minio.PutObjectOptions{ContentType: m.MIME, DisableMultipart: true}
		if delivery {
			// On retries read first even on S3 implementations that silently
			// ignore conditional PUT. Only an explicit missing key permits a write.
			if retry {
				err := s.verify(ctx, m)
				if code := minio.ToErrorResponse(err).Code; code != "NoSuchKey" && code != "NotFound" {
					return m, err
				}
			}
			opts.SetMatchETagExcept("*")
		}
		_, e = s.s3.PutObject(ctx, s.bucket, s.path(m.Key), f, m.Size, opts)
		if delivery && e != nil {
			if code := minio.ToErrorResponse(e).Code; code == "PreconditionFailed" || code == "ConditionalRequestConflict" {
				return m, s.verify(ctx, m)
			}
		}
	} else if delivery {
		e = os.Link(f.Name(), filepath.Join(s.local, m.Key))
		if errors.Is(e, os.ErrExist) {
			return m, s.verify(ctx, m)
		}
	} else {
		var target *os.File
		target, e = os.OpenFile(filepath.Join(s.local, m.Key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, e = io.Copy(target, f)
			if ce := target.Close(); e == nil {
				e = ce
			}
		}
	}
	if e != nil {
		return m, e
	}
	return m, s.verify(ctx, m)
}

func (s *Store) verify(ctx context.Context, m media.Meta) error {
	r, e := s.Open(ctx, m.Key)
	if e != nil {
		return e
	}
	defer r.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(r, m.Size+1))
	if e != nil {
		return e
	}
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA {
		return errors.New("storage checksum mismatch")
	}
	return nil
}
