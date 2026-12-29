package execution

import "context"

// PollDue reads only credentials with due verification jobs. The result may
// include a disabled route or a competing worker's claim. claim_poll remains
// the authority for cooldowns, skip-locked ownership, priority and fencing.
func (r *Repository) PollDue(ctx context.Context) (map[string]int, error) {
	rows, err := r.db.Query(ctx, `select b.credential_id::text, count(*)
		from jobs j join attempts a on a.id=j.attempt_id
		join provider_bindings b on b.version_id=a.version_id
		where j.kind='verify' and j.done_at is null and j.due_at<=statement_timestamp()
		  and (j.lease_until is null or j.lease_until<=statement_timestamp())
		  and a.next_poll_at<=statement_timestamp() and a.upstream_id is not null
		  and a.state in ('accepted','running','unknown')
		group by b.credential_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}
