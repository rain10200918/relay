#!/usr/bin/env bash
# Build a private, loopback-only sandbox. Does not restart the 8810 demo.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
topology="$(python3 scripts/multi_cluster.py topology)"
read -r lab_dir mq_name mq_port <<< "$topology"
base="$PWD/.run/$lab_dir"
if [[ -S "$base/.run/manager.sock" ]]; then echo "multi lab already running"; exit 1; fi
mkdir -p "$base/.run/"{pgsocket,redis,bin}
if [[ -x .run/go/bin/go ]]; then
 export PATH="$PWD/.run/go/bin:$PATH" GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
fi
source_dir=backend
if [[ "${MULTI_POLICY:-}" == base_* ]]; then
  source_dir=.run/real/baseline/relay/backend
  if [[ ! -f "$source_dir/db/25_reserve_config.sql" || ! -f .run/real/baseline/verified ]]; then
    echo "Stage migration-25 baseline with scripts/real_baseline.py"; exit 1
  fi
elif [[ "${MULTI_POLICY:-}" == next_* ]]; then
  source_dir=.run/real/pilot-backend
  if [[ ! -f "$source_dir/verified" ]]; then
    echo 'Use scripts/real_baseline.py --pilot to reproduce the intermediate version'; exit 1
  fi
elif [[ "${MULTI_POLICY:-}" == prev_* ]]; then
  # Only the prior release in the private sandbox, with the local DB name
  # allow-list overlaid. Do not silently benchmark the current binary twice.
  source_dir=.run/previous/relay/backend
  if [[ ! -f "$source_dir/db/23_unified.sql" || -f "$source_dir/db/24_failover.sql" ]]; then
    echo "Stage the V3.1 migration-23 baseline under .run/previous before running prev_*"; exit 1
  fi
fi
(cd "$source_dir" && go build -mod=readonly -o "$base/.run/bin/" ./cmd/... ./testkit/starcreate ./testkit/balancer ./testkit/load)
for dir in customer admin backend; do
 if [[ ! -L "$base/$dir" ]]; then ln -s "$PWD/$dir" "$base/$dir"; fi
done
if [[ ! -f "$base/.env" ]]; then
 if [[ "${MULTI_USE_SNAP:-0}" == 1 ]] && ! grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' .env; then
   echo 'Snap configuration missing in project .env'; exit 1
 fi
 for key in RELAY_API_KEY RELAY_ADMIN_KEY RELAY_MASTER_KEY; do
   echo "$key=$(openssl rand -hex 32)" >> "$base/.env"
 done
 if [[ "${MULTI_USE_SNAP:-0}" == 1 ]]; then
   grep -E '^(SNAP_STORAGE_FILE|S3_(ENDPOINT|BUCKET|REGION|ACCESS_KEY|SECRET_KEY|PREFIX))=' .env >> "$base/.env"
 fi
fi
if [[ "${MULTI_USE_SNAP:-0}" == 1 ]] && ! grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' "$base/.env"; then
  echo 'Existing lab uses local files. Refusing to switch storage on its database.'; exit 1
fi
if grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' "$base/.env"; then
 echo 'Using configured development S3 storage for real object reads and writes'
else
 echo 'Using private local file storage for this lab'
fi
pgroot="$base/.run"
connections=140
if [[ -n "${MULTI_POLICY:-}" ]]; then
 pgroot="$PWD/.run/mpg"
 connections=360
 mkdir -p "$pgroot/pgsocket"
fi
if [[ "${RELAY_USE_EXISTING_LAB_PG:-0}" == 1 && ( "${MULTI_POLICY:-}" == pokoo || "${MULTI_POLICY:-}" == koko || "${MULTI_POLICY:-}" == unified || "${MULTI_POLICY:-}" == fused* || "${MULTI_POLICY:-}" == guard* || "${MULTI_POLICY:-}" == solo_* || "${MULTI_POLICY:-}" == prev_* ) ]]; then
 pgroot="$PWD/.run/m/.run"
 pg_ctl -D "$pgroot/pg" status >/dev/null || { echo 'Relay lab postgres must be running'; exit 1; }
fi
if [[ "${RELAY_USE_BENCH_PG:-0}" == 1 && ( "${MULTI_POLICY:-}" == base_* || "${MULTI_POLICY:-}" == next_* || "${MULTI_POLICY:-}" == last_* || "${MULTI_POLICY:-}" == costdemo ) ]]; then
 pgroot="$PWD/.run/b/.run"
 pg_ctl -D "$pgroot/pg" status >/dev/null || { echo 'Relay bench postgres must be running'; exit 1; }
fi
if [[ ! -s "$pgroot/pg/PG_VERSION" ]]; then
 initdb -D "$pgroot/pg" --encoding=UTF8 --locale=C -U relay -A trust > "$pgroot/init.log"
fi
if ! pg_ctl -D "$pgroot/pg" status >/dev/null; then
 pg_ctl -D "$pgroot/pg" -l "$pgroot/pg.log" -o "-p 58431 -k '$pgroot/pgsocket' -c listen_addresses='' -c max_connections=$connections -c log_lock_waits=on -c deadlock_timeout=250ms -c shared_preload_libraries=pg_stat_statements" -w start
fi
unset PGHOSTADDR PGSERVICE PGSERVICEFILE PGPASSWORD PGOPTIONS
export PGHOST="$pgroot/pgsocket" PGPORT=58431 PGDATABASE=postgres PGUSER=relay
if [[ -n "${MULTI_POLICY:-}" ]]; then
 name="relay_$MULTI_POLICY"
 if [[ $(psql -XqAt -v ON_ERROR_STOP=1 -c "select count(*) from pg_database where datname='$name'") == 0 ]]; then
   createdb "$name"
 fi
 export PGDATABASE="$name"
fi
cd "$base"
psql -X -v ON_ERROR_STOP=1 -c 'create extension if not exists pg_stat_statements'
if [[ $(redis-cli -s "$PWD/.run/redis/redis.sock" ping 2>/dev/null || true) != PONG ]]; then
 redis-server --port 0 --unixsocket "$PWD/.run/redis/redis.sock" --unixsocketperm 700 --dir "$PWD/.run/redis" --daemonize yes --pidfile "$PWD/.run/redis/pid" --logfile "$PWD/.run/redis/log" --appendonly yes
 sleep .5
fi
redis-cli -s "$PWD/.run/redis/redis.sock" ping
if ! docker inspect -f '{{.State.Running}}' "$mq_name" 2>/dev/null | grep -q true; then
 docker run -d --pull=never --rm --name "$mq_name" -p "127.0.0.1:$mq_port:5672" -e RABBITMQ_DEFAULT_USER=relay -e RABBITMQ_DEFAULT_PASS=relay-local-only rabbitmq:4-alpine >.run/rabbit.id
fi
cd ../..
exec python3 -u scripts/multi_cluster.py run
