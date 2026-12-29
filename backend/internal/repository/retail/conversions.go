package retail

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"relay/internal/domain/pricing"
	"relay/internal/fault"
)

func (s Store) LoadConversions(ctx context.Context) (pricing.Conversions, error) {
	var c pricing.Conversions
	err := s.DB.QueryRow(ctx, `
 SELECT version, COALESCE(beans_per_yuan::text,''), COALESCE(points_per_yuan::text,'')
 FROM relay.pricing_conversions ORDER BY version DESC LIMIT 1`).Scan(&c.Version, &c.Bean, &c.Point)
	if errors.Is(err, pgx.ErrNoRows) {
		return pricing.Conversions{}, nil
	}
	return c, err
}

func (s Store) SaveConversions(ctx context.Context, in pricing.Conversions) (pricing.Conversions, error) {
	var c pricing.Conversions
	// A single insert publishes both factors. Concurrent writes to the same
	// successor version conflict on the primary key, even on the first edit.
	err := s.DB.QueryRow(ctx, `
 INSERT INTO relay.pricing_conversions(version, beans_per_yuan, points_per_yuan)
 SELECT $1::bigint+1, NULLIF($2::text,'')::numeric, NULLIF($3::text,'')::numeric
 WHERE COALESCE((SELECT max(version) FROM relay.pricing_conversions),0)=$1
 ON CONFLICT DO NOTHING
 RETURNING version, COALESCE(beans_per_yuan::text,''), COALESCE(points_per_yuan::text,'')`,
		in.Version, in.Bean, in.Point).Scan(&c.Version, &c.Bean, &c.Point)
	if errors.Is(err, pgx.ErrNoRows) {
		return pricing.Conversions{}, fault.New(409, "conversion_version_conflict", "换算参数已被修改，请重新加载后再编辑。")
	}
	return c, err
}
