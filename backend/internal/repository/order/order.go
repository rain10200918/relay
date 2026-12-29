// Package order stores customer orders in the PostgreSQL ledger. A repository
// instance is scoped to one authenticated tenant and customer API key.
package order

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/domain/pricing"
	"relay/internal/dto"
	"relay/internal/infrastructure/postgres"
)

type Repository struct {
	db            *pgxpool.Pool
	tenant, apiID string
	writer        chan struct{}
}

func New(pool *pgxpool.Pool, tenant, apiID string) *Repository {
	return &Repository{db: pool, tenant: tenant, apiID: apiID, writer: make(chan struct{}, 1)}
}

const online = `exists(
    select from routes r join channels ch on ch.id=r.channel_id
    join provider_bindings b on b.version_id=r.current_version
    join provider_model_gate g on g.catalog_id=b.catalog_id
    join accounts ac on ac.id=r.account_id
    join provider_credentials cr on cr.id=b.credential_id
    join route_health rh on rh.version_id=r.current_version
    join purchase_accounts pa on pa.account_id=r.account_id
    join funding_pools fp on fp.id=pa.pool_id
    where r.model_id=m.id and r.state='active' and ch.enabled
      and g.state='enabled' and g.valid_until>now() and not fp.paused
      and ac.enabled and cr.enabled and rh.breaker='closed'
      and rh.observed_at>=now()-interval '2 minutes' and rh.price_checked_at>=now()-interval '30 minutes'
      and (fp.external_until is null or fp.external_until>now()))`

// Same tenant > group > public precedence as accept_order in 04_billing.sql.
const sales = ` from models m join lateral (
    select s.price_id from sales_bindings s join tenants t on t.id=$1
    where s.model_id=m.id and s.plan='standard'
      and (s.tenant_id=t.id or s.group_id=t.group_id or (s.tenant_id is null and s.group_id is null))
    order by (s.tenant_id is not null) desc,(s.group_id is not null) desc limit 1
  ) sale on true join price_versions p on p.id=sale.price_id `

func (r *Repository) Models(ctx context.Context) ([]map[string]any, error) {
	return postgres.List(ctx, r.db, `select m.capabilities||p.terms||jsonb_build_object(
        'media',m.media,'available',`+online+`,
        'operations',jsonb_build_array(case when m.media='video' then 'video' else 'image_generation' end),
        'route_classes',jsonb_build_array('standard'))`+sales+`
      where m.enabled and m.listed order by case m.code when 'seedance-2.6' then 0
        when 'seedance-2.5' then 1 when 'happywan' then 2 else 3 end`, r.tenant)
}

func (r *Repository) Product(ctx context.Context, code, resolution, ratio string) (pricing.Product, error) {
	var p pricing.Product
	err := r.db.QueryRow(ctx, `select m.id::text,m.media,capabilities->>'default_aspect_ratio',
        (capabilities->'resolutions' ? $3) and ($4::text='' or capabilities->'aspect_ratios' ? $4),
        m.listed and m.enabled and `+online+`,(capabilities->>'min_duration')::int,(capabilities->>'max_duration')::int,
        (capabilities->>'max_images')::int,(capabilities->>'max_videos')::int,(capabilities->>'max_audios')::int,
        coalesce((capabilities->>'max_references')::int,0),coalesce(capabilities->'durations','[]'::jsonb),p.terms->>'billing',(p.terms->>'unit_mu')::bigint,coalesce((p.terms->>'step_ms')::bigint,1000),
        coalesce((p.terms->>'min_ms')::bigint,0),coalesce((p.terms->>'input_video_mu')::bigint,0),
        coalesce((p.terms->>'input_step_ms')::bigint,1000)`+sales+`where m.code=$2`,
		r.tenant, code, resolution, ratio).Scan(
		&p.ID, &p.Media, &p.Ratio, &p.Supported, &p.Available,
		&p.MinSeconds, &p.MaxSeconds, &p.MaxImages, &p.MaxVideos, &p.MaxAudios, &p.MaxReferences, &p.Durations,
		&p.Billing, &p.Unit, &p.StepMS, &p.MinMS, &p.InputUnit, &p.InputStepMS)
	return p, err
}

// HasOffer verifies the actual reference durations and the customer's sale
// price, independently of how many credentials the route has. Admission
// repeats the check under the billing transaction.
func (r *Repository) HasOffer(ctx context.Context, id string, in dto.Input, sale int64, videoMS []int64) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, "select has_offer($1,$2::jsonb,$3,$4::bigint[])", id, in, sale, videoMS).Scan(&ok)
	return ok, err
}

// One lookup regardless of the number of references. Preserve repeated file
// IDs and client order; a missing row causes a length mismatch in Quote.
func (r *Repository) Durations(ctx context.Context, refs []dto.Reference) ([]int64, error) {
	data, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	var durations []int64
	err = r.db.QueryRow(ctx, `select coalesce(array_agg(coalesce(b.duration_ms,0)::bigint order by x.pos),'{}'::bigint[])
        from jsonb_array_elements($1::jsonb) with ordinality as x(ref,pos)
        join media_files f on f.id=(x.ref->>'file_id')::uuid
        join media_blobs b on b.id=f.blob_id and b.tenant_id=f.tenant_id
        where f.tenant_id=$2 and f.state='ready' and f.purpose='input' and b.kind=x.ref->>'type'
          and b.state='live' and f.expires_at>now()+interval '3 hours'`, data, r.tenant).Scan(&durations)
	return durations, err
}

// Replay never takes the write permit. A miss does not authorize a new order.
func (r *Repository) Replay(ctx context.Context, idem, modelID, operation string, in dto.Input, cap *int64) (string, error) {
	var id *string
	err := r.db.QueryRow(ctx, "select replay_local($1,$2,$3,$4,$5,$6,$7)::text",
		r.tenant, r.apiID, idem, modelID, operation, in, cap).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

// The repository is tenant-scoped. Its writers serialize on the same ledger
// row anyway, so let callers queue here before they occupy a pool connection.
// PostgreSQL still enforces all limits across replicas, including cancellations.
func (r *Repository) enter(ctx context.Context) error {
	select {
	case r.writer <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Repository) leave() { <-r.writer }

func (r *Repository) Accept(ctx context.Context, idem, modelID, operation string, in dto.Input, cap *int64) (string, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	for n := 0; ; n++ {
		if err := r.enter(ctx); err != nil {
			return "", err
		}
		var id *string
		err = r.db.QueryRow(ctx, "select admit_local($1,$2,$3,$4,$5,$6,$7)::text",
			r.tenant, r.apiID, idem, modelID, operation, data, cap).Scan(&id)
		r.leave()
		if err == nil {
			if id == nil {
				return "", pricing.ErrUnavailable
			}
			return *id, nil
		}
		if n >= 2 || !retryable(err) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(15<<n) * time.Millisecond):
		}
	}
}

// Retry only a confirmed database rollback, never a lost commit receipt.
func retryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001")
}
