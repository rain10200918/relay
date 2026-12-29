#!/usr/bin/env bash
# 仅使用新建的临时集群和 Unix 套接字，保留目录供复核。
set -euo pipefail
cd "$(dirname "$0")/../backend/dbtests"
unset PGHOSTADDR PGSERVICE PGSERVICEFILE PGOPTIONS PGPASSWORD REDISCLI_AUTH
base="$(mktemp -d /private/tmp/relay-v31.XXXXXXXX 2>/dev/null || mktemp -d /tmp/relay-v31.XXXXXXXX)"
echo "独立回归目录 $base"
export PGHOST="$base" PGPORT=54838 PGDATABASE=relay_test_v3 PGUSER=specowner PYTHONDONTWRITEBYTECODE=1
initdb -D "$base/data" -A trust -E UTF8 --locale=C -U "$PGUSER" > "$base/init.log"
pg_ctl -D "$base/data" -l "$base/pg.log" -o "-c listen_addresses='' -k $PGHOST -p $PGPORT" -w start
redis_pid=""
finish_lab(){
 if [[ -n "$redis_pid" ]]; then
    redis-cli -s "$base/cache.sock" shutdown nosave >/dev/null || true
    wait "$redis_pid" || true
 fi
 pg_ctl -D "$base/data" -w stop
}
trap finish_lab EXIT
createdb "$PGDATABASE"
for sql in ../db/*.sql test_*.sql; do
 echo "check $sql"
 psql -X -q -v ON_ERROR_STOP=1 -f "$sql"
done
python3 -B test_concurrency.py
python3 -B test_dispatch14.py
python3 -B test_progress17.py
python3 -B test_media.py
redis-server --port 0 --unixsocket "$base/cache.sock" --unixsocketperm 700 --dir "$base" --save '' --appendonly no --daemonize no >"$base/cache.log" 2>&1 &
redis_pid="$!"
for i in {1..100}; do [[ -S "$base/cache.sock" ]] && break; sleep 0.05; done
python3 -B test_poll_budget.py "$base/cache.sock"
if [[ "${CHECK_RECOVERY:-0}" == 1 ]]; then
 createdb relay_test_turns
 (cd .. && RELAY_TURNS_TEST_SOCKET="$base" go test -mod=readonly -race -count=1 -v -run '^TestTurnsPostgres$' ./internal/repository/execution)
 createdb relay_test_recovery
 for sql in ../db/*.sql; do
  psql -X -q -d relay_test_recovery -v ON_ERROR_STOP=1 -f "$sql"
 done
 (cd .. && RELAY_RECOVERY_TEST_SOCKET="$base" go test -mod=readonly -race -count=1 -v -run '^TestRecoveryPostgres$' ./internal/repository/execution)
fi
echo 'PASS 事务与并发回归'
