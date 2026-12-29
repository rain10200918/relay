package control

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"relay/internal/domain/billing"
	"relay/internal/fault"
)

func (r *Repository) Reconcile(ctx context.Context, in billing.Statement) error {
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var account string
		var revision int64
		var terminal, valid bool
		err := tx.QueryRow(ctx, `select a.account_id::text,h.revision,
    t.terminal_at is not null and a.finished_at is not null and a.state in ('succeeded','failed','rejected','canceled')
    and d.consumed_at is not null and h.state<>'void', $4::text::numeric >= $5::text::numeric
    from attempts a join tasks t on t.id=a.task_id join provider_bindings b on b.version_id=a.version_id
    join funding_holds h on h.attempt_id=a.id join dispatch_tickets d on d.attempt_id=a.id
    where a.id=$1 and t.tenant_id=$2 and (b.scope_id=$3 or exists(select from provider_scopes ps where ps.id=b.scope_id
       and ps.provider_code='pokoo' and ps.external_ref='local-POK-02')) for update of t,a,h`,
			in.Attempt, r.tenant, r.scope, in.Debit, in.Refund).Scan(&account, &revision, &terminal, &valid)
		if err != nil {
			return err
		}
		if !terminal {
			return fault.New(409, "not_terminal", "仅可核对已终结且实际派发的采购记录")
		}
		if !valid {
			return fault.New(422, "invalid_refund", "原币累计退款不能超过累计扣款")
		}
		if in.Revision > revision+1 {
			return fault.New(409, "bill_revision", "账单版本不连续，请刷新后重新核对")
		}
		// Calls with an existing revision must match the original source and
		// cumulative amounts. confirm_native validates the identity atomically.
		if _, err = tx.Exec(ctx, `select confirm_native($1,$2,$3::text::numeric,$4::text::numeric,$5,$6)`,
			in.Attempt, account, in.Debit, in.Refund, in.Revision, in.Source); err != nil {
			return err
		}
		if in.Revision <= revision {
			return nil
		}
		return controlAudit(ctx, tx, "purchase.reconcile", "attempt", in.Attempt, map[string]any{
			"debit": in.Debit, "refund": in.Refund, "source": in.Source, "revision": in.Revision})
	})

	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch {
		case pe.Code == "22003":
			return fault.New(422, "amount_out_of_range", "折算金额超出可入账范围，请核对原币金额")
		case pe.Message == "native revision conflict":
			return fault.New(409, "bill_conflict", "该版本已经记账，请刷新后提交新版本")
		case pe.Message == "supplier source already assigned":
			return fault.New(409, "source_conflict", "该账单凭证号已用于其他采购记录")
		}
	}
	return err
}
