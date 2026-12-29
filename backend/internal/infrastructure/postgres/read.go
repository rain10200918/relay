package postgres

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"
)

func List(ctx context.Context, db *pgxpool.Pool, query string, args ...any) ([]map[string]any, error) {
	rows, e := db.Query(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var obj map[string]any
		if e = rows.Scan(&obj); e != nil {
			return nil, e
		}
		out = append(out, obj)
	}
	return out, rows.Err()
}

const TaskFields = `jsonb_build_object('id',t.id,'model',m.code,'operation',t.operation,'aspect_ratio',t.params->>'aspect_ratio','resolution',t.params->>'resolution','duration',coalesce((t.params->>'duration')::int,0),'status',t.status,'stage',coalesce(t.stage,''),'rev',t.rev::text,'created_at',t.created_at,'release_due_at',t.deadline,'authorized_mu',h.amount_mu,'held_mu',case when h.state='open' then h.amount_mu else 0 end,'charged_mu',h.captured_mu,'released_mu',case when h.state='open' then 0 else h.amount_mu-h.captured_mu end,'refunded_mu',h.refunded_mu,'cancel_requested',t.cancel_requested_at is not null,'failure',case when t.error_code is null then null else jsonb_build_object('code',t.error_code,'message',case when t.status='canceled' then '任务已取消' else '生成或交付失败，冻结金额已释放' end) end)`
