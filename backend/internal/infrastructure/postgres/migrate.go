package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	schema "relay/db"
)

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Migrate is run once by the local bootstrap command before starting any listeners.
func Migrate(ctx context.Context, pool *pgxpool.Pool, customerKey, endpoint, bucket string) error {
	c, e := pool.Acquire(ctx)
	if e != nil {
		return e
	}
	defer c.Release()
	if _, e = c.Exec(ctx, "select pg_advisory_lock(2881731)"); e != nil {
		return e
	}
	defer c.Exec(context.Background(), "select pg_advisory_unlock(2881731)")
	var installed bool
	if e = c.QueryRow(ctx, "select to_regclass('relay.app_delivery') is not null").Scan(&installed); e != nil {
		return e
	}
	if !installed {
		tx, e := c.Begin(ctx)
		if e != nil {
			return e
		}
		defer tx.Rollback(ctx)
		names, _ := schema.Files.ReadDir(".")
		for _, f := range names {
			if !strings.HasSuffix(f.Name(), ".sql") || f.Name() >= "12_" {
				continue
			}
			sql := string(schema.Asset(f.Name()))
			// 每个 V3.1 文件自带事务边界，首次安装合为单一事务。
			start, end := strings.Index(sql, "BEGIN;"), strings.LastIndex(sql, "COMMIT;")
			if start < 0 || end < start {
				return fmt.Errorf("migration boundaries: %s", f.Name())
			}
			if _, e = tx.Exec(ctx, sql[start+6:end]); e != nil {
				return fmt.Errorf("%s: %w", f.Name(), e)
			}
		}
		_, e = tx.Exec(ctx, "select init_local($1::jsonb,decode($2,'hex'),$3,$4)", schema.Asset("catalog.json"), sum([]byte(customerKey)), endpoint, bucket)
		if e != nil {
			return e
		}
		if e = tx.Commit(ctx); e != nil {
			return e
		}
	}
	// 01–11 是首装基线。后续脚本逐个原子升级，禁止改写已安装脚本。
	if _, e = c.Exec(ctx, "create table if not exists relay.app_migrations (name text primary key, digest text not null, applied_at timestamptz default now())"); e != nil {
		return e
	}
	names, err := schema.Files.ReadDir(".")
	if err != nil {
		return err
	}
	for _, file := range names {
		name := file.Name()
		if name < "12_" || !strings.HasSuffix(name, ".sql") {
			continue
		}
		sql := string(schema.Asset(name))
		hash := sum([]byte(sql))
		var applied string
		err := c.QueryRow(ctx, "select digest from relay.app_migrations where name=$1", name).Scan(&applied)
		if err == nil {
			if applied != hash {
				return fmt.Errorf("migration changed: %s", name)
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		start, end := strings.Index(sql, "BEGIN;"), strings.LastIndex(sql, "COMMIT;")
		if start < 0 || end < start {
			return fmt.Errorf("migration boundaries: %s", name)
		}
		if err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
			if _, e := tx.Exec(ctx, sql[start+6:end]); e != nil {
				return e
			}
			_, e := tx.Exec(ctx, "insert into relay.app_migrations(name,digest) values($1,$2)", name, hash)
			return e
		}); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}
