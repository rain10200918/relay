package transfer

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"relay/internal/domain/media"
)

// The fake records whether storage verification completed before settlement.
// It returns actual partial metadata on verification failure, as S3 can do.
type scenario struct {
	job                                             *media.Delivery
	failedStep                                      string
	downloaderCalls, putCalls, retries, settlements int
	retryAfter                                      time.Duration
	verified, closed                                bool
}

type receipt struct {
	io.Reader
	closed *bool
}

func (r receipt) Close() error { *r.closed = true; return nil }

func (s *scenario) RenewDelivery(context.Context, media.Delivery, time.Duration) error { return nil }
func (s *scenario) ClaimDelivery(context.Context, time.Duration) (*media.Delivery, error) {
	if s.failedStep == "claim" {
		return nil, errors.New("claim failed")
	}
	return s.job, nil
}
func (s *scenario) RetryDelivery(ctx context.Context, job media.Delivery, delay time.Duration) error {
	if ctx.Err() != nil || job.AttemptID != s.job.AttemptID || job.Lease != s.job.Lease {
		return errors.New("stale retry")
	}
	s.retries++
	s.retryAfter = delay
	return nil
}
func (s *scenario) Download(ctx context.Context, url string) (io.ReadCloser, error) {
	s.downloaderCalls++
	if s.failedStep == "download" {
		return nil, errors.New("download failed")
	}
	if _, bounded := ctx.Deadline(); !bounded || url != "/api/mock/receipt" {
		return nil, errors.New("unexpected provider download")
	}
	return receipt{Reader: strings.NewReader("test media"), closed: &s.closed}, nil
}
func (s *scenario) PutDelivery(_ context.Context, src io.Reader, kind, attemptID string, retry bool) (media.Meta, error) {
	s.putCalls++
	m := media.Meta{Key: "stored", MIME: "video/mp4"}
	if s.failedStep == "verify" {
		return m, errors.New("storage checksum mismatch")
	}
	b, err := io.ReadAll(src)
	if err != nil || string(b) != "test media" || kind != "video" || attemptID != s.job.AttemptID || retry != (s.job.Lease > 1) {
		return m, errors.New("invalid transfer")
	}
	s.verified = true
	return m, nil
}
func (s *scenario) Deliver(_ context.Context, job media.Delivery, m media.Meta) error {
	s.settlements++
	if !s.verified || m.Key != "stored" || job.Lease != s.job.Lease || job.TaskID != s.job.TaskID {
		return errors.New("unverified or stale delivery")
	}
	if s.failedStep == "commit" {
		return errors.New("commit uncertain")
	}
	return nil
}
func testWorker(t *testing.T, fail string) (*scenario, *Worker) {
	t.Helper()
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	vault, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	s := &scenario{failedStep: fail, job: &media.Delivery{
		AttemptID: "a1", TaskID: "o1", Kind: "video", Lease: 3,
		EncryptedURL: vault.Seal(nil, nil, []byte("/api/mock/receipt"), []byte("url/a1")),
	}}
	return s, New(s, s, vault, s)
}

func TestTransferRetriesBeforeSettlement(t *testing.T) {
	for _, stage := range []string{"download", "verify"} {
		t.Run(stage, func(t *testing.T) {
			fake, w := testWorker(t, stage)
			if err := w.RunOnce(context.Background()); err == nil {
				t.Fatal("failure hidden")
			}
			if fake.settlements != 0 || fake.retries != 1 || fake.retryAfter != 15*time.Second {
				t.Fatalf("failed delivery settled or not retried %+v", fake)
			}
			if stage == "verify" && !fake.closed {
				t.Fatal("download stream leaked")
			}
			fake.failedStep = ""
			fake.job.Lease++
			fake.closed = false
			if err := w.RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			if fake.settlements != 1 || fake.retries != 1 || !fake.verified || !fake.closed {
				t.Fatalf("unexpected retry outcome %+v", fake)
			}
		})
	}
}

func TestTransferUncertainCommitDoesNotResubmit(t *testing.T) {
	fake, w := testWorker(t, "commit")
	if err := w.RunOnce(context.Background()); err == nil || fake.settlements != 1 || fake.retries != 0 || fake.putCalls != 1 {
		t.Fatal("uncertain commit must be resolved by durable lease")
	}
}
func TestTransferLeaseAndReceiptIdentity(t *testing.T) {
	fake, w := testWorker(t, "")
	fake.job.AttemptID = "different"
	fake.job.Lease = 18
	if err := w.RunOnce(context.Background()); err == nil || fake.retryAfter != time.Minute || fake.downloaderCalls != 0 || fake.settlements != 0 {
		t.Fatal("tampered receipt was used")
	}
	fake.job = nil
	if err := w.RunOnce(context.Background()); err != nil || fake.downloaderCalls != 0 {
		t.Fatal("empty queue should be idle")
	}
	fake.failedStep = "claim"
	if err := w.RunOnce(context.Background()); err == nil || fake.downloaderCalls != 0 {
		t.Fatal("claim failure ignored")
	}
}

// Simulated time lets the transfer span multiple full leases without sleeps
// on the real clock or flakiness on loaded build hosts.
type slowWrite struct {
	*scenario
	renewals int
	mode     string
}

var errRenewal = errors.New("lease lost")

func (s *slowWrite) RenewDelivery(ctx context.Context, job media.Delivery, ttl time.Duration) error {
	if ttl != leaseTTL || job.Lease != s.job.Lease || job.AttemptID != s.job.AttemptID {
		return errors.New("unexpected renewal")
	}
	s.renewals++
	switch s.mode {
	case "lost":
		return errRenewal
	case "timeout":
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (s *slowWrite) PutDelivery(ctx context.Context, src io.Reader, kind, attemptID string, retry bool) (media.Meta, error) {
	// A slow object server may still acknowledge a write after cancellation.
	select {
	case <-ctx.Done():
	case <-time.After(2 * leaseTTL):
	}
	return s.scenario.PutDelivery(ctx, src, kind, attemptID, retry)
}

func TestLeaseRenewalProtectsSlowStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, w := testWorker(t, "")
		s := &slowWrite{scenario: fake}
		w.repo, w.store = s, s
		if err := w.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s.renewals != 6 || s.settlements != 1 || s.retries != 0 || !s.closed {
			t.Fatalf("wrong lease outcome: renewals=%d scenario=%+v", s.renewals, fake)
		}
		time.Sleep(leaseTTL)
		if s.renewals != 6 {
			t.Fatal("renewal continued after settlement")
		}
	})
}

func TestLeaseLossCancelsStorageAndFencesLateSuccess(t *testing.T) {
	for _, mode := range []string{"lost", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, w := testWorker(t, "")
				fake.job.Lease = 1
				s := &slowWrite{scenario: fake, mode: mode}
				w.repo, w.store = s, s
				begin := time.Now()
				err := w.RunOnce(t.Context())
				if mode == "lost" && !errors.Is(err, errRenewal) || mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("unexpected renewal error", err)
				}
				if time.Since(begin) > renewEvery+renewTimeout || s.renewals != 1 || s.settlements != 0 || s.retries != 0 || !s.verified || !s.closed {
					t.Fatalf("late success must be ignored: renewals=%d scenario=%+v", s.renewals, fake)
				}
				time.Sleep(leaseTTL)
				fake.job.Lease++
				w.repo, w.store = fake, fake
				if err := w.RunOnce(t.Context()); err != nil || fake.putCalls != 2 || fake.settlements != 1 {
					t.Fatal("retry must use the original attempt and settle once", err)
				}
			})
		})
	}
}
