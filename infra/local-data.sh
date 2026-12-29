#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .run/{pgsocket,redis,objects}
chmod 700 .run .run/{pgsocket,redis,objects}
export PGHOST="$PWD/.run/pgsocket" PGPORT=58431 PGUSER=relay PGDATABASE=postgres
if [[ ${1:-} == stop ]]; then
  redis-cli -s "$PWD/.run/redis/redis.sock" shutdown || true
  pg_ctl -D .run/pg stop -m fast
  exit
fi
if [[ ! -s .run/pg/PG_VERSION ]]; then
  initdb -D .run/pg --encoding=UTF8 --locale=C --username=relay -A trust > .run/init.log
fi
if ! pg_ctl -D .run/pg status >/dev/null; then
  pg_ctl -D .run/pg -l "$PWD/.run/pg.log" -o "-p $PGPORT -k '$PGHOST' -c listen_addresses='' " start
fi
if [[ $(redis-cli -s "$PWD/.run/redis/redis.sock" ping 2>/dev/null || true) != PONG ]]; then
  redis-server --port 0 --unixsocket "$PWD/.run/redis/redis.sock" --unixsocketperm 700 --dir "$PWD/.run/redis" --daemonize yes --pidfile "$PWD/.run/redis/pid" --logfile "$PWD/.run/redis/log" --appendonly yes
  sleep .5
fi
redis-cli -s "$PWD/.run/redis/redis.sock" ping
psql -X -tAc 'SELECT version()'
