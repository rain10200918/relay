package asset

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/domain/media"
)

// Station binds a transfer loop to one simulator credential. Routing is by
// the immutable attempt account, even after a new route has been published.
type Station struct {
	*Repository
	credential    string
	tenants       []string
	owners        map[string]*Repository
	customerTasks bool
}

func NewStation(pool *pgxpool.Pool, node, credential string, owners map[string]*Repository) *Station {
	s := &Station{Repository: New(pool, "", node), credential: credential, owners: owners}
	for id := range owners {
		s.tenants = append(s.tenants, id)
	}
	return s
}

// NewCustomerStation accepts newly registered tenants without restarting the
// transfer process. The persisted attempt and task determine the owner. A
// missing or empty lab allowlist never opts in to this behavior.
func NewCustomerStation(pool *pgxpool.Pool, node, credential string) *Station {
	return &Station{Repository: New(pool, "", node), credential: credential, customerTasks: true}
}

func (s *Station) ClaimDelivery(ctx context.Context, ttl time.Duration) (*media.Delivery, error) {
	var job media.Delivery
	err := s.db.QueryRow(ctx, `with candidate as (
		select d.attempt_id,a.task_id,t.tenant_id,m.media,t.deadline
		from app_delivery d join attempts a on a.id=d.attempt_id
		join tasks t on t.id=a.task_id join models m on m.id=a.model_id
		join provider_bindings b on b.version_id=a.version_id
		where b.credential_id=$1 and ($4::boolean or t.tenant_id::text=any($2::text[]))
		  and `+deliveryReady+`
		order by d.retry_at,d.attempt_id limit 1 for update of d skip locked)
	update app_delivery d set tries=tries+1,retry_at=clock_timestamp()+make_interval(secs=>$3),last_error=null
	from candidate c where d.attempt_id=c.attempt_id and c.deadline>clock_timestamp()
	returning d.attempt_id::text,c.task_id::text,c.tenant_id::text,c.media,d.sealed_url,d.tries`, s.credential, s.tenants, ttl.Seconds(), s.customerTasks).
		Scan(&job.AttemptID, &job.TaskID, &job.TenantID, &job.Kind, &job.EncryptedURL, &job.Lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *Station) owner(job media.Delivery) (*Repository, error) {
	if s.customerTasks && uuid.Validate(job.TenantID) == nil {
		return New(s.db, job.TenantID, s.node), nil
	}
	owner, ok := s.owners[job.TenantID]
	if !ok || owner == nil || owner.tenant != job.TenantID {
		return nil, errors.New("unbound delivery owner")
	}
	return owner, nil
}

func (s *Station) RenewDelivery(ctx context.Context, job media.Delivery, ttl time.Duration) error {
	owner, err := s.owner(job)
	if err != nil {
		return err
	}
	return owner.RenewDelivery(ctx, job, ttl)
}

func (s *Station) RetryDelivery(ctx context.Context, job media.Delivery, delay time.Duration) error {
	owner, err := s.owner(job)
	if err != nil {
		return err
	}
	return owner.RetryDelivery(ctx, job, delay)
}

func (s *Station) Deliver(ctx context.Context, job media.Delivery, m media.Meta) error {
	owner, err := s.owner(job)
	if err != nil {
		return err
	}
	return owner.Deliver(ctx, job, m)
}
