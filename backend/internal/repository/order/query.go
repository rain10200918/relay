package order

import (
	"context"
	"relay/internal/infrastructure/postgres"
)

func (r *Repository) Cancel(ctx context.Context, id string) (string, error) {
	if err := r.enter(ctx); err != nil {
		return "", err
	}
	defer r.leave()
	var status string
	err := r.db.QueryRow(ctx, "select request_cancel(id) from tasks where tenant_id=$1 and id=$2", r.tenant, id).Scan(&status)
	return status, err
}

const taskProjection = `select ` + postgres.TaskFields + `||jsonb_build_object(
        'prompt',t.params->>'prompt','outputs',coalesce((
            select jsonb_agg(jsonb_build_object('file_id',f.id,'content_type',f.mime) order by f.ordinal)
            from media_files f where f.task_id=t.id and f.tenant_id=t.tenant_id and t.status='succeeded'
              and f.state='ready' and f.expires_at>now()),'[]'))
        from tasks t join models m on m.id=t.model_id join holds h on h.task_id=t.id and h.tenant_id=t.tenant_id
        where t.tenant_id=$1`

func (r *Repository) Tasks(ctx context.Context, id string) ([]map[string]any, error) {
	if id != "" {
		return postgres.List(ctx, r.db, taskProjection+` and t.id=$2::uuid`, r.tenant, id)
	}
	return postgres.List(ctx, r.db, taskProjection+` order by t.created_at desc limit 100`, r.tenant)
}

func (r *Repository) Balance(ctx context.Context) (int64, int64, error) {
	var available, held int64
	err := r.db.QueryRow(ctx, "select available_mu,held_mu from wallets where tenant_id=$1", r.tenant).Scan(&available, &held)
	return available, held, err
}

func (r *Repository) Usage(ctx context.Context, after int64) ([]map[string]any, error) {
	return postgres.List(ctx, r.db, `select jsonb_build_object('entry_id',x.id::text,
        'seq',x.seq::text,'task_id',x.task_id,'model',m.code,
        'kind',case x.kind when 'capture' then 'charge' else x.kind end,
        'amount_mu',x.amount_mu,'posted_at',x.created_at)
        from wallet_entries x left join tasks t on t.id=x.task_id and t.tenant_id=x.tenant_id left join models m on m.id=t.model_id
        where x.tenant_id=$1 and x.kind in ('capture','refund','credit','debit') and x.amount_mu>0 and x.seq>$2::bigint
        order by x.seq limit 100`, r.tenant, after)
}
