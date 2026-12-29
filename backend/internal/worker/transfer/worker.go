// Package transfer moves verified provider artifacts into private storage.
// It has no provider submission capability or customer API dependency.
package transfer

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"io"
	"time"

	"relay/internal/domain/media"
)

const (
	leaseTTL     = 10 * time.Second
	renewEvery   = 3 * time.Second
	renewTimeout = 2 * time.Second
)

type Repository interface {
	ClaimDelivery(context.Context, time.Duration) (*media.Delivery, error)
	RenewDelivery(context.Context, media.Delivery, time.Duration) error
	RetryDelivery(context.Context, media.Delivery, time.Duration) error
	Deliver(context.Context, media.Delivery, media.Meta) error
}

type Store interface {
	PutDelivery(ctx context.Context, src io.Reader, kind, attemptID string, retry bool) (media.Meta, error)
}

type Downloader interface {
	Download(context.Context, string) (io.ReadCloser, error)
}

type Worker struct {
	repo       Repository
	store      Store
	vault      cipher.AEAD
	downloader Downloader
}

func New(repo Repository, store Store, vault cipher.AEAD, downloader Downloader) *Worker {
	return &Worker{repo: repo, store: store, vault: vault, downloader: downloader}
}

func (w *Worker) RunOnce(ctx context.Context) error {
	job, err := w.repo.ClaimDelivery(ctx, leaseTTL)
	if err != nil || job == nil {
		return err
	}
	// Wait for the heartbeat to stop before changing the lease to a retry
	// or settling. An uncertain renewal must leave recovery to the database.
	work, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		heartbeatErr := w.keepAlive(work, *job, done)
		if heartbeatErr != nil {
			cancel()
		}
		stopped <- heartbeatErr
	}()
	m, err := w.fetch(work, *job)
	close(done)
	if heartbeatErr := <-stopped; heartbeatErr != nil {
		return fmt.Errorf("renew transfer: %w", heartbeatErr)
	}
	if err == nil {
		err = work.Err()
	}
	if err != nil {
		// Graceful shutdown should not leave valid tasks stuck until the full lease expires.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		delay := time.Duration(min(60, 5*job.Lease)) * time.Second
		return errors.Join(fmt.Errorf("transfer: %w", err), w.repo.RetryDelivery(cleanup, *job, delay))
	}
	// A database error may be an uncertain commit. The lease protects the next attempt.
	return w.repo.Deliver(ctx, *job, m)
}

func (w *Worker) keepAlive(ctx context.Context, job media.Delivery, done <-chan struct{}) error {
	ticker := time.NewTicker(renewEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			return nil
		case <-ticker.C:
			renew, cancel := context.WithTimeout(ctx, renewTimeout)
			err := w.repo.RenewDelivery(renew, job, leaseTTL)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

func (w *Worker) fetch(ctx context.Context, job media.Delivery) (media.Meta, error) {
	link, err := w.vault.Open(nil, nil, job.EncryptedURL, []byte("url/"+job.AttemptID))
	if err != nil {
		return media.Meta{}, err
	}
	stream, err := w.downloader.Download(ctx, string(link))
	if err != nil {
		return media.Meta{}, err
	}
	defer stream.Close()
	return w.store.PutDelivery(ctx, stream, job.Kind, job.AttemptID, job.Lease > 1)
}
