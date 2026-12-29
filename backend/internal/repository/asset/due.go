package asset

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DeliveryDue gives a read-only wake-up hint. No owner information, payload
// or URL is exposed here. Station.ClaimDelivery rechecks the current status,
// retry/lease time and tenant allow-list while acquiring the actual job.
func DeliveryDue(ctx context.Context, pool *pgxpool.Pool) (map[string]int, error) {
	rows, err := pool.Query(ctx, `select distinct b.credential_id::text
		from app_delivery d join attempts a on a.id=d.attempt_id
		join tasks t on t.id=a.task_id
		join provider_bindings b on b.version_id=a.version_id
		where `+deliveryReady)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out[key] = 1
	}
	return out, rows.Err()
}
