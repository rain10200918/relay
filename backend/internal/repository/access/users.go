package access

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"relay/internal/domain/identity"
	"relay/internal/fault"
)

const projection = `select u.id::text,u.email,u.name,u.role,coalesce(u.tenant_id::text,''),coalesce(t.enabled,u.role='admin'),
 coalesce(t.max_outstanding,0),coalesce(w.available_mu,0),coalesce(w.held_mu,0),
 coalesce((select sum(h.captured_mu-h.refunded_mu) from holds h where h.tenant_id=t.id and h.state='captured'),0)::bigint,
 (select count(*) from api_keys k where k.tenant_id=t.id and k.name is not null and k.revoked_at is null),
 u.created_at from portal_users u left join tenants t on u.tenant_id=t.id left join wallets w on w.tenant_id=t.id `

func scanUser(r pgx.Row) (u identity.User, e error) {
	e = r.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.TenantID, &u.Enabled, &u.MaxOutstanding, &u.Available, &u.Held, &u.Spent, &u.Keys, &u.Created)
	return
}
func (s Store) User(ctx context.Context, role, id string) (identity.User, error) {
	return scanUser(s.DB.QueryRow(ctx, projection+"where u.role=$1 and u.id=$2", role, id))
}
func (s Store) Users(ctx context.Context, q string, offset int) ([]identity.User, int, error) {
	const where = `where u.role='customer' and ($1='' or strpos(lower(u.email),lower($1))>0 or strpos(lower(u.name),lower($1))>0 or u.id::text=$1 or u.tenant_id::text=$1)`
	var n int
	if e := s.DB.QueryRow(ctx, "select count(*) from portal_users u "+where, q).Scan(&n); e != nil {
		return nil, 0, e
	}
	rows, e := s.DB.Query(ctx, projection+where+" order by u.created_at desc,u.id limit 20 offset $2", q, offset)
	if e != nil {
		return nil, 0, e
	}
	users, e := pgx.CollectRows(rows, func(row pgx.CollectableRow) (identity.User, error) { return scanUser(row) })
	return users, n, e
}
func (s Store) Update(ctx context.Context, actor, id string, policy identity.Policy) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var tenant string
		e := tx.QueryRow(ctx, `update portal_users set revision=revision+1 where id=$1 and role='customer' returning tenant_id::text`, id).Scan(&tenant)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "update tenants set enabled=$2,max_outstanding=$3 where id=$1", tenant, *policy.Enabled, policy.MaxOutstanding); e != nil {
			return e
		}
		if !*policy.Enabled {
			if _, e = tx.Exec(ctx, "delete from portal_sessions where user_id=$1", id); e != nil {
				return e
			}
		}
		return audit(ctx, tx, actor, "user.update", "user", id, policy)
	})
}
func (s Store) Adjust(ctx context.Context, actor, id string, in identity.Adjustment) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var tenant string
		var available int64
		e := tx.QueryRow(ctx, `select w.tenant_id::text,w.available_mu from wallets w join portal_users u on w.tenant_id=u.tenant_id
   where u.id=$1 and u.role='customer' for update of w`, id).Scan(&tenant, &available)
		if e != nil {
			return e
		}
		ref := "adjust:" + in.RequestID
		var same bool
		e = tx.QueryRow(ctx, `select delta_available_mu=$3 and reason=$4 and actor_id=$5 from wallet_entries where tenant_id=$1 and ref=$2`, tenant, ref, in.Delta, in.Reason, actor).Scan(&same)
		if e == nil {
			if !same {
				return fault.Conflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if available < -in.Delta {
			return fault.New(409, "insufficient_balance", "可用余额不足，不能扣减预冻结金额")
		}
		_, e = tx.Exec(ctx, `with changed as (
   update wallets set available_mu=available_mu+$2::bigint,seq=seq+1 where tenant_id=$1 returning *)
   insert into wallet_entries(tenant_id,ref,kind,amount_mu,delta_available_mu,delta_held_mu,after_available_mu,after_held_mu,seq,reason,actor_id)
   select tenant_id,$3,case when $2>0 then 'credit' else 'debit' end,abs($2),$2,0,available_mu,held_mu,seq,$4,$5 from changed`, tenant, in.Delta, ref, in.Reason, actor)
		if e != nil {
			return e
		}
		return audit(ctx, tx, actor, "wallet.adjust", "user", id, in)
	})
}
func (s Store) Entries(ctx context.Context, tenant string) ([]identity.Entry, error) {
	rows, e := s.DB.Query(ctx, `select seq,kind,amount_mu,after_available_mu,created_at,task_id::text,coalesce(reason,'')
 from wallet_entries where tenant_id=$1 order by seq desc limit 100`, tenant)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (v identity.Entry, e error) {
		e = r.Scan(&v.Seq, &v.Kind, &v.Amount, &v.Available, &v.Created, &v.TaskID, &v.Reason)
		return
	})
}
