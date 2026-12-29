// Package retail persists independent, versioned customer sale prices.
package retail

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/domain/pricing"
	"relay/internal/fault"
)

type Store struct{ DB *pgxpool.Pool }

// A single snapshot, including versions with no rows (explicit withdrawal).
func (s Store) Load(ctx context.Context) (pricing.Book, error) {
	rows, err := s.DB.Query(ctx, `
 WITH latest AS (
   SELECT DISTINCT ON (model) model,version,updated_at
   FROM relay.model_sale_versions ORDER BY model,version DESC
 )
 SELECT v.model,v.version,v.updated_at,
  COALESCE(jsonb_agg(jsonb_build_object('resolution',r.resolution,'billing',r.billing,'unit_mu',r.unit_mu)
           ORDER BY r.resolution) FILTER (WHERE r.resolution IS NOT NULL),'[]'::jsonb)
 FROM latest v LEFT JOIN relay.model_sale_rates r USING(model,version)
 GROUP BY v.model,v.version,v.updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	book := pricing.Book{}
	for rows.Next() {
		var model string
		var rev pricing.Revision
		if err := rows.Scan(&model, &rev.Version, &rev.UpdatedAt, &rev.Rates); err != nil {
			return nil, err
		}
		book[model] = rev
	}
	return book, rows.Err()
}

func (s Store) Publish(ctx context.Context, model string, previous int64, rates []pricing.Rate) (pricing.Revision, error) {
	v := pricing.Revision{Version: previous + 1, Rates: rates}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Concurrent editors of the same revision race on its successor's PK.
		err := tx.QueryRow(ctx, `INSERT INTO relay.model_sale_versions(model,version)
   SELECT $1::text,$2::bigint+1
   WHERE COALESCE((SELECT max(version) FROM relay.model_sale_versions WHERE model=$1),0)=$2
   ON CONFLICT DO NOTHING RETURNING updated_at`, model, previous).Scan(&v.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return fault.New(409, "sale_version_conflict", "此模型的售价已被修改，请重新加载后再编辑。")
		}
		if err != nil {
			return err
		}
		if len(rates) == 0 {
			return nil
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"relay", "model_sale_rates"}, []string{"model", "version", "resolution", "billing", "unit_mu"},
			pgx.CopyFromSlice(len(rates), func(i int) ([]any, error) {
				p := rates[i]
				return []any{model, v.Version, p.Resolution, p.Billing, p.UnitMU}, nil
			}))
		return err
	})
	if err != nil {
		return pricing.Revision{}, err
	}
	return v, nil
}
