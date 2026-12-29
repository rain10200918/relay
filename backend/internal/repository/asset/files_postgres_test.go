package asset

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"relay/internal/domain/media"
	"relay/internal/fault"
)

func TestFileTenantBoundariesPostgres(t *testing.T) {
	ctx, pool := isolatedPool(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`create temp table tenants(id text primary key,enabled boolean);
	create temp table media_files(id uuid primary key,tenant_id text,node_id text,purpose text,
		object_key text,state text,bytes bigint,sha256 text,mime text,duration_ms bigint,blob_id uuid,
		expires_at timestamptz,created_at timestamptz default now(),updated_at timestamptz default now());
	create temp table upload_requests(tenant_id text,idem_key text,request_digest text,file_id uuid,
		temp_key text,expected jsonb,primary key (tenant_id,idem_key));
	create temp table media_blobs(id uuid default gen_random_uuid(),tenant_id text,node_id text,object_key text,
		generation text,sha256 text,bytes bigint,kind text,mime text,duration_ms bigint,width int,height int,
		scope_key text,state text default 'live',unique (tenant_id,scope_key,sha256,bytes));
	create temp table media_variants(tenant_id text,blob_id uuid,recipe_digest text,node_id text,object_key text,
		generation text,metadata jsonb,verified_at timestamptz);
	create temp table tasks(id text,tenant_id text,terminal_at timestamptz,deadline timestamptz);
	create temp table attempts(id text,task_id text,state text);
	create temp table task_inputs(task_id text,tenant_id text,file_id uuid,blob_id uuid,ordinal int,released_at timestamptz);
	create temp table attempt_inputs(attempt_id text,task_id text,tenant_id text,blob_id uuid,ordinal int,transport text);
	insert into tenants values('a',true),('b',true),('disabled',false)`)
	a, b := New(pool, "a", "node"), New(pool, "b", "node")
	form := media.FileForm{MIME: "image/png", Filename: "a.png", Bytes: 8}
	id, err := a.Register(ctx, "same", form)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := a.Register(ctx, "same", form); err != nil || retry != id {
		t.Fatal("non-idempotent registration", err)
	}
	if other, err := b.Register(ctx, "same", form); err != nil || other == id {
		t.Fatal("cross-tenant registration", err)
	}
	if _, err := New(pool, "disabled", "node").Register(ctx, "same", form); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("disabled tenant registered an upload", err)
	}
	if _, err := b.ClaimUpload(ctx, id); !errors.Is(err, media.ErrUploadClosed) {
		t.Fatal("foreign upload claimed", err)
	}
	lease, err := a.ClaimUpload(ctx, id)
	if err != nil || lease.Size != form.Bytes {
		t.Fatal("owner upload failed", lease, err)
	}
	m := media.Meta{Key: "private-a", MIME: form.MIME, Size: form.Bytes, Width: 3, Height: 4, SHA: "digest"}
	if err := b.ReleaseUpload(ctx, id, lease.Stamp); err != nil {
		t.Fatal(err)
	}
	if err := b.VerifyUpload(ctx, id, lease.Stamp, m); !errors.Is(err, fault.Conflict) {
		t.Fatal("foreign upload verified", err)
	}
	if err := a.VerifyUpload(ctx, id, lease.Stamp, m); err != nil {
		t.Fatal(err)
	}
	if err := b.Complete(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("foreign upload completed", err)
	}
	if err := a.Complete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.Files(ctx, ""); err != nil || len(rows) != 1 || rows[0]["id"] != id {
		t.Fatal("owner cannot see upload", rows, err)
	}
	for _, other := range []*Repository{b, New(pool, "a", "wrong-node")} {
		if rows, err := other.Files(ctx, id); err != nil || len(rows) != 0 {
			t.Fatal("foreign upload visible", rows, err)
		}
		if _, err := other.Object(ctx, id); !errors.Is(err, media.ErrUnavailable) {
			t.Fatal("foreign object visible", err)
		}
	}
	inputs := NewWorkerInputs(pool, "node")
	denied := func() {
		t.Helper()
		if _, err := inputs.Object(ctx, id); !errors.Is(err, media.ErrUnavailable) {
			t.Fatal("unbound supplier fetch", err)
		}
	}
	denied()
	exec(`insert into tasks values ('task','a',null,now()+interval '5 minutes');
		insert into attempts values ('attempt','task','submitting');
		insert into task_inputs select 'task',tenant_id,id,blob_id,1,null from media_files where state='ready';
		insert into attempt_inputs select 'attempt','task',tenant_id,blob_id,1,'url' from task_inputs`)
	if input, err := inputs.Object(ctx, id); err != nil || input.Key != m.Key {
		t.Fatal("cannot read active worker input", input, err)
	}
	exec("update attempts set state='rejected'")
	denied()
	exec("update attempts set state='running'; update task_inputs set released_at=now()")
	denied()
}
