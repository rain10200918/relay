package access

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"relay/internal/domain/identity"
	"relay/internal/fault"
)

type Store struct{ DB *pgxpool.Pool }

func denied() error {
	return fault.New(401, "unauthorized", "凭据已失效或账号已停用，请重新登录")
}
func (s Store) Allow(ctx context.Context, bucket []byte, max int) error {
	var hits int
	e := s.DB.QueryRow(ctx, `insert into portal_throttles as p(bucket,hits,until_at) values($1,1,now()+interval '5 minutes')
 on conflict(bucket) do update set hits=case when p.until_at<=now() then 1 else p.hits+1 end,
 until_at=case when p.until_at<=now() then excluded.until_at else p.until_at end returning hits`, bucket).Scan(&hits)
	if e == nil && hits > max {
		return fault.New(429, "rate_limited", "尝试次数过多，请 5 分钟后重试")
	}
	return e
}
func (s Store) Prune(ctx context.Context) error {
	_, e := s.DB.Exec(ctx, `delete from portal_throttles where until_at<now();delete from portal_sessions where expires_at<=now()`)
	return e
}
func audit(ctx context.Context, tx pgx.Tx, actor, action, entity, target string, details any) error {
	_, e := tx.Exec(ctx, `insert into audit_log(actor,action,entity,entity_id,changes,trace_id) values($1,$2,$3,$4,$5::jsonb,gen_random_uuid()::text)`, actor, action, entity, target, details)
	return e
}
func issue(ctx context.Context, tx pgx.Tx, id string, session []byte) error {
	_, e := tx.Exec(ctx, `insert into portal_sessions(digest,user_id,expires_at) values($1,$2,now()+interval '24 hours')`, session, id)
	return e
}
func (s Store) CreateCustomer(ctx context.Context, c identity.Credential, session []byte) (string, error) {
	e := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if e := tx.QueryRow(ctx, "insert into tenants(name) values($1) returning id::text", c.Name).Scan(&c.TenantID); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "insert into wallets(tenant_id) values($1)", c.TenantID); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "insert into fair_clients(group_key,tenant_id,quantum) values('main',$1,10)", c.TenantID); e != nil {
			return e
		}
		e := tx.QueryRow(ctx, `insert into portal_users(role,tenant_id,name,email,salt,password_hash,recovery_hash)
   values('customer',$1,$2,$3,$4,$5,$6) returning id::text`, c.TenantID, c.Name, c.Email, c.Salt, c.Hash, c.Recovery).Scan(&c.ID)
		if e != nil {
			return e
		}
		if e = audit(ctx, tx, c.ID, "register", "user", c.ID, map[string]string{"role": identity.Customer}); e != nil {
			return e
		}
		return issue(ctx, tx, c.ID, session)
	})
	var p *pgconn.PgError
	if errors.As(e, &p) && p.Code == "23505" {
		return "", fault.New(409, "already_registered", "邮箱已注册")
	}
	return c.ID, e
}
func (s Store) Find(ctx context.Context, role, email string) (identity.Credential, error) {
	var c identity.Credential
	e := s.DB.QueryRow(ctx, `select u.id::text,u.role,coalesce(u.tenant_id::text,''),u.salt,u.password_hash,u.recovery_hash,u.revision,coalesce(t.enabled,u.role='admin')
 from portal_users u left join tenants t on t.id=u.tenant_id where u.role=$1 and u.email=$2`, role, email).
		Scan(&c.ID, &c.Role, &c.TenantID, &c.Salt, &c.Hash, &c.Recovery, &c.Revision, &c.Enabled)
	if errors.Is(e, pgx.ErrNoRows) {
		return identity.Credential{}, nil
	}
	return c, e
}
func (s Store) Issue(ctx context.Context, c identity.Credential, session []byte) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Serialize with disable and password rotation without holding locks during Argon2.
		var ok bool
		e := tx.QueryRow(ctx, `select true from portal_users u where u.id=$1 and u.revision=$2
   and (u.role='admin' or exists(select from tenants t where t.id=u.tenant_id and t.enabled)) for update`, c.ID, c.Revision).Scan(&ok)
		if errors.Is(e, pgx.ErrNoRows) {
			return denied()
		}
		if e != nil {
			return e
		}
		return issue(ctx, tx, c.ID, session)
	})
}
func (s Store) Rotate(ctx context.Context, c identity.Credential, reset bool) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		result, e := tx.Exec(ctx, `update portal_users set salt=$3,password_hash=$4,recovery_hash=$5,revision=revision+1 where id=$1 and revision=$2`, c.ID, c.Revision, c.Salt, c.Hash, c.Recovery)
		if e != nil {
			return e
		}
		if result.RowsAffected() != 1 {
			return denied()
		}
		if _, e = tx.Exec(ctx, "delete from portal_sessions where user_id=$1", c.ID); e != nil {
			return e
		}
		if reset && c.TenantID != "" {
			if _, e = tx.Exec(ctx, "update api_keys set revoked_at=now(),enabled=false where tenant_id=$1 and name is not null and revoked_at is null", c.TenantID); e != nil {
				return e
			}
		}
		return audit(ctx, tx, c.ID, "password", "user", c.ID, map[string]bool{"reset": reset})
	})
}
func (s Store) Session(ctx context.Context, digest []byte, role string) (p identity.Principal, e error) {
	e = s.DB.QueryRow(ctx, `select u.id::text,coalesce(u.tenant_id::text,''),u.role from portal_sessions s join portal_users u on u.id=s.user_id
 left join tenants t on t.id=u.tenant_id where s.digest=$1 and s.expires_at>now() and u.role=$2 and (u.role='admin' or t.enabled)`, digest, role).
		Scan(&p.UserID, &p.TenantID, &p.Role)
	if errors.Is(e, pgx.ErrNoRows) {
		e = denied()
	}
	p.Session = digest
	return
}
func (s Store) Logout(ctx context.Context, digest []byte) error {
	_, e := s.DB.Exec(ctx, "delete from portal_sessions where digest=$1", digest)
	return e
}
func (s Store) Rename(ctx context.Context, id, name string) error {
	_, e := s.DB.Exec(ctx, `with changed as (update portal_users set name=$2 where id=$1 returning tenant_id)
 update tenants set name=$2 from changed where id=changed.tenant_id`, id, name)
	return e
}
