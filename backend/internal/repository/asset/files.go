// Package asset persists file registrations, upload leases and delivery receipts.
package asset

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/domain/media"
	"relay/internal/fault"
	"relay/internal/infrastructure/postgres"
)

type Repository struct {
	db           *pgxpool.Pool
	tenant, node string
}

func New(pool *pgxpool.Pool, tenant, node string) *Repository {
	return &Repository{db: pool, tenant: tenant, node: node}
}

// Register creates one idempotent file grant. The original request metadata
// stays immutable even when validation adds measured dimensions to expected.
func (r *Repository) Register(ctx context.Context, idem string, form media.FileForm) (string, error) {
	var id string
	digest := form.Digest()
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "select 1 from tenants where id=$1 and enabled for no key update", r.tenant).Scan(nil); err != nil {
			return err
		}
		var old string
		err := tx.QueryRow(ctx, "select file_id::text,request_digest from upload_requests where tenant_id=$1 and idem_key=$2", r.tenant, idem).Scan(&id, &old)
		if err == nil {
			if old != digest {
				return fault.Conflict
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id = uuid.NewString()
		if _, err = tx.Exec(ctx, `insert into media_files(id,tenant_id,node_id,object_key,purpose,state,expires_at)
    values($1,$2,$3,$4,'input','pending',now()+interval '7 days')`, id, r.tenant, r.node, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `insert into upload_requests(tenant_id,idem_key,request_digest,file_id,temp_key,expected)
    values($1,$2,$3,$4,$5,$6)`, r.tenant, idem, digest, id, id, form)
		return err
	})
	return id, err
}

func (r *Repository) ClaimUpload(ctx context.Context, id string) (media.UploadLease, error) {
	var lease media.UploadLease
	err := r.db.QueryRow(ctx, `update media_files f set state='uploading',updated_at=now()
 from upload_requests u where u.file_id=f.id and u.tenant_id=f.tenant_id and f.id=$1 and f.tenant_id=$2
 and f.node_id=$3 and f.purpose='input' and f.expires_at>now()
 and (f.state='pending' or (f.state='uploading' and f.updated_at<now()-interval '3 minutes'))
 returning u.expected->>'content_type',(u.expected->>'size_bytes')::bigint,f.updated_at`, id, r.tenant, r.node).
		Scan(&lease.MIME, &lease.Size, &lease.Stamp)
	if errors.Is(err, pgx.ErrNoRows) {
		return lease, media.ErrUploadClosed
	}
	return lease, err
}

func (r *Repository) ReleaseUpload(ctx context.Context, id string, stamp time.Time) error {
	_, err := r.db.Exec(ctx, `update media_files set state='pending' where id=$1 and state='uploading'
 and updated_at=$2 and tenant_id=$3 and node_id=$4 and purpose='input'`, id, stamp, r.tenant, r.node)
	return err
}

// Publish metadata atomically. A stale uploader cannot replace a newer object
// or rewrite its measured dimensions, even if a prior process was interrupted.
func (r *Repository) VerifyUpload(ctx context.Context, id string, stamp time.Time, m media.Meta) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		row, err := tx.Exec(ctx, `update media_files set object_key=$2,state='verifying',mime=$3,bytes=$4,sha256=$5,
   duration_ms=nullif($6::bigint,0) where id=$1 and state='uploading' and updated_at=$7
   and tenant_id=$8 and node_id=$9 and purpose='input'`,
			id, m.Key, m.MIME, m.Size, m.SHA, m.Duration, stamp, r.tenant, r.node)
		if err != nil {
			return err
		}
		if row.RowsAffected() != 1 {
			return fault.Conflict
		}
		row, err = tx.Exec(ctx, `update upload_requests set expected=expected||jsonb_build_object('width',$2::int,'height',$3::int)
   where file_id=$1 and tenant_id=$4`, id, m.Width, m.Height, r.tenant)
		if err == nil && row.RowsAffected() != 1 {
			return fault.Conflict
		}
		return err
	})
}

func (r *Repository) Complete(ctx context.Context, id string) error {
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `select state from media_files
   where id=$1 and tenant_id=$2 and purpose='input' and node_id=$3 and expires_at>now() for update`,
			id, r.tenant, r.node).Scan(&state)
		if err != nil {
			return err
		}
		if state == "ready" {
			return nil
		}
		if state != "verifying" {
			return fault.Conflict
		}
		var blob string
		err = tx.QueryRow(ctx, `insert into media_blobs(tenant_id,node_id,object_key,generation,sha256,bytes,kind,mime,duration_ms,width,height,scope_key)
   select f.tenant_id,f.node_id,f.object_key,'1',f.sha256,f.bytes,split_part(f.mime,'/',1),f.mime,f.duration_ms,
    (u.expected->>'width')::int,(u.expected->>'height')::int,'private'
   from media_files f join upload_requests u on u.file_id=f.id and u.tenant_id=f.tenant_id
   where f.id=$1 and f.tenant_id=$2 and f.node_id=$3 on conflict do nothing returning id::text`, id, r.tenant, r.node).Scan(&blob)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `select b.id::text from media_files f join media_blobs b on b.tenant_id=f.tenant_id
    and b.sha256=f.sha256 and b.bytes=f.bytes and b.scope_key='private' and b.state='live'
    where f.id=$1 and f.tenant_id=$2 and f.node_id=$3`, id, r.tenant, r.node).Scan(&blob)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `insert into media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,generation,metadata,verified_at)
   select tenant_id,id,'original',node_id,object_key,generation,jsonb_build_object('duration_ms',duration_ms),now()
   from media_blobs where id=$1 and tenant_id=$2 on conflict do nothing`, blob, r.tenant)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "update media_files set state='ready',blob_id=$2 where id=$1 and tenant_id=$3 and node_id=$4", id, blob, r.tenant, r.node)
		return err
	})
}

func (r *Repository) Files(ctx context.Context, id string) ([]map[string]any, error) {
	return postgres.List(ctx, r.db, `select jsonb_build_object('id',f.id,'file_id',f.id,'filename',u.expected->>'filename',
  'content_type',f.mime,'size_bytes',f.bytes,'duration_ms',coalesce(f.duration_ms,0),'status',f.state,'created_at',f.created_at)
  from media_files f join upload_requests u on u.file_id=f.id and u.tenant_id=f.tenant_id
  where f.tenant_id=$1 and f.node_id=$3 and f.purpose='input' and f.expires_at>now()
  and ($2::text='' or f.id::text=$2) and (f.state='ready' or $2<>'') order by f.created_at desc limit 100`, r.tenant, id, r.node)
}

func (r *Repository) Object(ctx context.Context, id string) (media.Meta, error) {
	var m media.Meta
	err := r.db.QueryRow(ctx, `select object_key,mime,coalesce(duration_ms,0) from media_files
  where id=$1 and tenant_id=$2 and node_id=$3 and state='ready' and expires_at>now()`, id, r.tenant, r.node).
		Scan(&m.Key, &m.MIME, &m.Duration)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, media.ErrUnavailable
	}
	return m, err
}

// WorkerInputs is used only for signed supplier fetches. The task's persisted
// input manifest determines ownership, never the URL or a caller-provided ID.
// Unused uploads, outputs and inputs of finished tasks are not capabilities.
type WorkerInputs struct{ *Repository }

func NewWorkerInputs(pool *pgxpool.Pool, node string) *WorkerInputs {
	return &WorkerInputs{New(pool, "", node)}
}

func (r *WorkerInputs) Object(ctx context.Context, id string) (media.Meta, error) {
	var m media.Meta
	err := r.db.QueryRow(ctx, `select f.object_key,f.mime,coalesce(f.duration_ms,0)
  from media_files f where f.id=$1 and f.node_id=$2 and f.purpose='input'
  and f.state='ready' and f.expires_at>now() and exists (
    select 1 from task_inputs i join tasks t on t.id=i.task_id and t.tenant_id=i.tenant_id
    join attempts a on a.task_id=t.id and a.state in ('submitting','unknown','accepted','running')
    join attempt_inputs x on x.attempt_id=a.id and x.task_id=t.id and x.tenant_id=t.tenant_id
      and x.ordinal=i.ordinal and x.blob_id=i.blob_id and x.transport='url'
    where i.file_id=f.id and i.tenant_id=f.tenant_id and i.blob_id=f.blob_id and i.released_at is null
    and t.terminal_at is null and t.deadline>now())`, id, r.node).
		Scan(&m.Key, &m.MIME, &m.Duration)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, media.ErrUnavailable
	}
	return m, err
}
