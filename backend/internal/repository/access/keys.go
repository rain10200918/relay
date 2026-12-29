package access

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"relay/internal/domain/identity"
	"relay/internal/fault"
)

const day = "(now() at time zone 'UTC')::date"

func (s Store) Bearer(ctx context.Context, digest []byte, scope string) (p identity.Principal, err error) {
	// PostgreSQL rechecks the predicate on the locked version after a competing
	// update. The last remaining request of the day can only be consumed once.
	const eligible = ` from portal_users u join tenants t on u.tenant_id=t.id and t.enabled
 where k.tenant_id=t.id and u.role='customer' and k.name is not null and k.key_digest=$1
 and k.enabled and k.revoked_at is null and (k.expires_at is null or k.expires_at>clock_timestamp())`
	err = s.DB.QueryRow(ctx, `update api_keys k set requests=k.requests+1,last_used_at=clock_timestamp(),usage_day=`+day+`,
  today_requests=case when k.usage_day=`+day+` then k.today_requests+1 else 1 end`+eligible+`
  and $2=any(k.scopes) and (k.daily_limit=0 or k.usage_day is distinct from `+day+` or k.today_requests<k.daily_limit)
  returning u.id::text,k.tenant_id::text,k.id::text,u.role`, digest, scope).Scan(&p.UserID, &p.TenantID, &p.KeyID, &p.Role)
	if !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	var allowed bool
	err = s.DB.QueryRow(ctx, `select $2=any(k.scopes) from api_keys k, lateral (select 1`+eligible+`) active`, digest, scope).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, denied()
	}
	if err != nil {
		return
	}
	if !allowed {
		return p, fault.New(403, "scope_denied", "此密钥没有对应权限")
	}
	return p, fault.New(429, "daily_limit", "已达到 API Key 当日请求上限")
}

const keySelect = `select k.id::text,k.name,k.key_prefix,k.enabled,k.scopes,k.created_at,k.expires_at,k.last_used_at,k.requests,k.daily_limit,
 case when k.usage_day=` + day + ` then k.today_requests else 0 end,k.limit_mu,
 coalesce((select sum(h.captured_mu-h.refunded_mu) from tasks t join holds h on h.task_id=t.id and h.tenant_id=t.tenant_id
 where t.tenant_id=k.tenant_id and t.key_id=k.id),0)::bigint
 from api_keys k where k.tenant_id=$1 and k.name is not null and k.revoked_at is null`

func scanKey(row pgx.Row) (k identity.Key, e error) {
	e = row.Scan(&k.ID, &k.Name, &k.Prefix, &k.Enabled, &k.Scopes, &k.Created, &k.Expires, &k.Last, &k.Requests, &k.Daily, &k.Today, &k.Limit, &k.Spent)
	return
}
func (s Store) Keys(ctx context.Context, tenant string) ([]identity.Key, error) {
	rows, e := s.DB.Query(ctx, keySelect+" order by k.created_at desc", tenant)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (identity.Key, error) { return scanKey(r) })
}
func (s Store) Save(ctx context.Context, p identity.Principal, id string, spec identity.KeySpec, prefix string, digest []byte) (k identity.Key, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Recheck the session after the row lock. Recovery revokes all old keys,
		// including a creation that raced the reset.
		var ok bool
		e := tx.QueryRow(ctx, `select true from portal_users u where u.id=$1 and u.tenant_id=$2 for update`, p.UserID, p.TenantID).Scan(&ok)
		if e != nil {
			return e
		}
		if e = tx.QueryRow(ctx, "select exists(select from portal_sessions where user_id=$1 and digest=$2 and expires_at>now())", p.UserID, p.Session).Scan(&ok); e != nil {
			return e
		}
		if !ok {
			return denied()
		}
		action := "key.update"
		if id == "" {
			action = "key.create"
			var count int
			if e = tx.QueryRow(ctx, "select count(*) from api_keys where tenant_id=$1 and revoked_at is null", p.TenantID).Scan(&count); e != nil {
				return e
			}
			if count >= 100 {
				return fault.New(409, "key_limit", "请先吊销不用的密钥，每个账号最多保留 100 把")
			}
			e = tx.QueryRow(ctx, `insert into api_keys(tenant_id,name,key_prefix,key_digest,scopes,limits,expires_at,daily_limit,limit_mu)
     values($1,$2,$3,$4,$5,'{}',$6,$7,$8) returning id::text`, p.TenantID, spec.Name, prefix, digest, spec.Scopes, spec.Expires, spec.Daily, spec.Limit).Scan(&id)
		} else {
			_, e = tx.Exec(ctx, `update api_keys set name=$3,scopes=$4,expires_at=$5,daily_limit=$6,limit_mu=$7,enabled=$8
    where tenant_id=$1 and id=$2 and revoked_at is null and name is not null`, p.TenantID, id, spec.Name, spec.Scopes, spec.Expires, spec.Daily, spec.Limit, spec.Enabled)
		}
		if e != nil {
			return e
		}
		k, e = scanKey(tx.QueryRow(ctx, keySelect+" and k.id=$2", p.TenantID, id))
		if e != nil {
			return e
		}
		return audit(ctx, tx, p.UserID, action, "api_key", id, spec)
	})
	return
}
func (s Store) Revoke(ctx context.Context, p identity.Principal, user, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		result, e := tx.Exec(ctx, `update api_keys k set enabled=false,revoked_at=now() from portal_users u
   where u.id=$1 and u.role='customer' and k.tenant_id=u.tenant_id and k.id=$2 and k.name is not null and k.revoked_at is null`, user, id)
		if e != nil {
			return e
		}
		if result.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		return audit(ctx, tx, p.UserID, "key.revoke", "api_key", id, map[string]string{"user": user})
	})
}
