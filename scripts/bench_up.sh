#!/usr/bin/env bash
# Build a private, loopback-only sandbox. Does not restart the 8810 demo.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
base="$PWD/.run/b"
if [[ -S "$base/.run/manager.sock" ]]; then echo "bench already running"; exit 1; fi
mkdir -p "$base/.run/"{pgsocket,redis,bin}
if [[ -x .run/go/bin/go ]]; then
 export PATH="$PWD/.run/go/bin:$PATH" GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
fi
(cd backend && go build -mod=readonly -o "$base/.run/bin/" ./cmd/... ./testkit/starcreate ./testkit/balancer ./testkit/load)
for dir in customer admin backend; do
 if [[ ! -L "$base/$dir" ]]; then ln -s "$PWD/$dir" "$base/$dir"; fi
done
if [[ ! -f "$base/.env" ]]; then
 if [[ "${BENCH_USE_SNAP:-0}" == 1 ]] && ! grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' .env; then
   echo 'Snap configuration missing in project .env'; exit 1
 fi
 for key in RELAY_API_KEY RELAY_ADMIN_KEY RELAY_MASTER_KEY; do
   echo "$key=$(openssl rand -hex 32)" >> "$base/.env"
 done
 if [[ "${BENCH_USE_SNAP:-0}" == 1 ]]; then
   grep -E '^(SNAP_STORAGE_FILE|S3_(ENDPOINT|BUCKET|REGION|ACCESS_KEY|SECRET_KEY|PREFIX))=' .env >> "$base/.env"
 fi
fi
if [[ "${BENCH_USE_SNAP:-0}" == 1 ]] && ! grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' "$base/.env"; then
  echo 'Existing lab uses local files. Refusing to switch storage on its database.'; exit 1
fi
if grep -Eq '^(SNAP_STORAGE_FILE|S3_ENDPOINT)=.' "$base/.env"; then
 echo 'Using configured development S3 storage for real object reads and writes'
else
 echo 'Using private local file storage for this lab'
fi
cd "$base"
if [[ ! -s .run/pg/PG_VERSION ]]; then
 initdb -D .run/pg --encoding=UTF8 --locale=C -U relay -A trust > .run/init.log
fi
if ! pg_ctl -D .run/pg status >/dev/null; then
 pg_ctl -D .run/pg -l "$PWD/.run/pg.log" -o "-p 58431 -k '$PWD/.run/pgsocket' -c listen_addresses='' -c max_connections=140 -c log_lock_waits=on -c deadlock_timeout=250ms -c shared_preload_libraries=pg_stat_statements" -w start
fi
export PGHOST="$PWD/.run/pgsocket" PGPORT=58431 PGDATABASE=postgres PGUSER=relay
psql -X -v ON_ERROR_STOP=1 -c 'create extension if not exists pg_stat_statements'
if [[ $(redis-cli -s "$PWD/.run/redis/redis.sock" ping 2>/dev/null || true) != PONG ]]; then
 redis-server --port 0 --unixsocket "$PWD/.run/redis/redis.sock" --unixsocketperm 700 --dir "$PWD/.run/redis" --daemonize yes --pidfile "$PWD/.run/redis/pid" --logfile "$PWD/.run/redis/log" --appendonly yes
 sleep .5
fi
redis-cli -s "$PWD/.run/redis/redis.sock" ping
if ! docker inspect -f '{{.State.Running}}' relay31-bench-mq 2>/dev/null | grep -q true; then
 docker run -d --pull=never --rm --name relay31-bench-mq -p 127.0.0.1:56832:5672 -e RABBITMQ_DEFAULT_USER=relay -e RABBITMQ_DEFAULT_PASS=relay-local-only rabbitmq:4-alpine >.run/rabbit.id
fi
cd ../..
exec python3 -u scripts/bench_cluster.py run
