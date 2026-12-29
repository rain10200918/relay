package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func Open(ctx context.Context, root string, capacity int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig("port=58431 dbname=postgres user=relay sslmode=disable")
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Host = filepath.Join(root, "pgsocket")
	policy := os.Getenv("RELAY_POLICY_DB")
	demo := policy == "koko" || policy == "unified" || policy == "guarddemo" || policy == "costdemo"
	if os.Getenv("RELAY_MULTI_LAB") == "1" || demo {
		// The strategy labs share one private Unix-socket server on macOS.
		// Never accept arbitrary DSNs, hosts or database names from the lab.
		switch policy {
		case "cap":
			// Dedicated capacity fixture only. An untrusted DSN cannot
			// select another host, port, database or authentication mode.
			if filepath.Base(filepath.Dir(root)) != "cp" || filepath.Base(root) != ".run" {
				return nil, errors.New("invalid capacity fixture directory")
			}
			cfg.ConnConfig.Host = filepath.Join(root, "..", "pgsocket")
			const capacityDatabase = "relay_cap"
			cfg.ConnConfig.Database = capacityDatabase
			if os.Getenv("CAP_PG_TCP") == "1" {
				if os.Getenv("PGPASSWORD") == "" {
					return nil, errors.New("missing isolated PostgreSQL password")
				}
				cfg.ConnConfig.Host = "127.0.0.1"
				cfg.ConnConfig.Port = 58439
			}
		case "cost", "balanced", "speed", "dual", "octa", "dual2", "octa2", "events", "events2", "pokoo", "koko", "fusedcost", "fusedspeed", "fusedbalanced", "unified",
			"guardcost", "guardspeed", "guardbalanced", "guarddemo", "solo_cost", "solo_speed", "solo_balanced", "prev_cost", "prev_speed", "prev_balanced",
			"base_cost", "base_speed", "base_balanced", "next_cost", "next_speed", "next_balanced", "last_cost", "last_speed", "last_balanced", "costdemo":
			cfg.ConnConfig.Host = filepath.Join(root, "..", "..", "mpg", "pgsocket")
			shared := os.Getenv("RELAY_USE_EXISTING_LAB_PG") == "1"
			mixed := policy == "fusedcost" || policy == "fusedspeed" || policy == "fusedbalanced" ||
				policy == "guardcost" || policy == "guardspeed" || policy == "guardbalanced" ||
				policy == "solo_cost" || policy == "solo_speed" || policy == "solo_balanced" ||
				policy == "prev_cost" || policy == "prev_speed" || policy == "prev_balanced"
			long := policy == "base_cost" || policy == "base_speed" || policy == "base_balanced" ||
				policy == "next_cost" || policy == "next_speed" || policy == "next_balanced" ||
				policy == "last_cost" || policy == "last_speed" || policy == "last_balanced"
			if os.Getenv("RELAY_USE_BENCH_PG") == "1" && (long || policy == "costdemo") {
				cfg.ConnConfig.Host = filepath.Join(root, "..", "..", "b", ".run", "pgsocket")
				capacity = min(capacity, 2)
			} else if shared && (mixed || demo || policy == "pokoo") {
				cfg.ConnConfig.Host = filepath.Join(root, "..", "..", "m", ".run", "pgsocket")
			}
			cfg.ConnConfig.Database = "relay_" + policy
			// Five concurrent replay labs, eight processes each. Leave room
			// for migrations, diagnostics and rolling replacements.
			capacity = min(capacity, 6)
			if shared {
				switch {
				case mixed:
					// 3 x 8 processes share a private 140-slot development cluster.
					capacity = min(capacity, 2)
				case policy == "unified" || policy == "guarddemo" || policy == "costdemo":
					capacity = min(capacity, 3)
				}
			}
			cfg.MaxConnIdleTime = 45 * time.Second
			cfg.HealthCheckPeriod = 15 * time.Second
		case "":
		default:
			return nil, errors.New("invalid local policy database")
		}
	}
	cfg.ConnConfig.Fallbacks = nil
	cfg.MaxConns = capacity
	cfg.ConnConfig.RuntimeParams["search_path"] = "relay,pg_catalog"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	return pgxpool.NewWithConfig(ctx, cfg)
}

// Identity selects the single development tenant. The admin and execution
// roles read the local binding without requiring the customer's plaintext key.
type Identity struct {
	Tenant, APIKeyID, Node, Scope, Credential, Adapter, Endpoint, Bucket string
}

func Local(ctx context.Context, db *pgxpool.Pool, customerKey string) (Identity, error) {
	var id Identity
	rows, err := db.Query(ctx, `select k.tenant_id::text,k.id::text,n.id::text,p.id::text,cr.id::text,ch.adapter,n.endpoint,n.bucket
 from api_keys k cross join storage_nodes n cross join provider_scopes p
 join provider_credentials cr on cr.scope_id=p.id join accounts ac on ac.id=cr.account_id
 join channels ch on ch.id=ac.channel_id
 where k.key_prefix='local' and ($1::text='' or k.key_digest=decode($1,'hex')) and k.revoked_at is null
 and n.code='private' and p.external_ref='local' and ch.code='STC-01' and ac.alias='K-01'`, keyDigest(customerKey))
	if err != nil {
		return id, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		if err = rows.Scan(&id.Tenant, &id.APIKeyID, &id.Node, &id.Scope, &id.Credential, &id.Adapter, &id.Endpoint, &id.Bucket); err != nil {
			return Identity{}, err
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return Identity{}, err
	}
	if count != 1 {
		return Identity{}, errors.New("expected exactly one local binding, check the original .env and database")
	}
	return id, nil
}
func keyDigest(key string) string {
	if key == "" {
		return ""
	}
	return sum([]byte(key))
}
func (id Identity) StorageName() string {
	if id.Endpoint == "file://local" {
		return "本地私有存储"
	}
	return "SeaweedFS · S3"
}

// LocalPokoo resolves the installed local station even during a pause. In-flight
// jobs and previously issued download links stay bound to this credential.
func LocalPokoo(ctx context.Context, pool *pgxpool.Pool) (scope, credential string, installed bool, err error) {
	rows, err := pool.Query(ctx, `select s.id::text,c.id::text from provider_scopes s
      join provider_credentials c on c.scope_id=s.id join accounts a on a.id=c.account_id
      join channels ch on ch.id=a.channel_id where ch.code='POK-02' and a.alias='K-02'
      and s.provider_code='pokoo' and ch.adapter=s.provider_code and s.external_ref='local-POK-02'`)
	if err != nil {
		return "", "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		if installed {
			return "", "", false, errors.New("ambiguous Pokoo binding")
		}
		if err = rows.Scan(&scope, &credential); err != nil {
			return "", "", false, err
		}
		installed = true
	}
	return scope, credential, installed, rows.Err()
}
