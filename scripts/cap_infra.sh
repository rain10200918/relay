#!/bin/bash
# Provision a dedicated, loopback-only local test stack from already available images.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
root=$PWD/.run/cp
mkdir -p "$root"/{logs,results,.run/redis}
if [[ ! -e "$root/pgpass" ]]; then openssl rand -hex 32 > "$root/pgpass"; fi
export POSTGRES_PASSWORD="$(cat "$root/pgpass")"
start_owned() {
  local role=$1
  shift
  local cname=relay31-cp-$role
  if [[ -s "$root/$role.cid" ]]; then
    local id="$(cat "$root/$role.cid")"
    [[ "$id" == "$(docker inspect -f '{{.Id}}' "$cname")" ]] || return 1
    if [[ $(docker inspect -f '{{.State.Running}}' "$id") != true ]]; then docker start "$id" >/dev/null; fi
  else
    docker run --pull=never --cidfile "$root/$role.cid" --label relay.capacity=local -d --name "$cname" "$@" >/dev/null
  fi
}
start_owned pg -p 127.0.0.1:58439:5432 -e POSTGRES_USER=relay -e POSTGRES_DB=relay_cap -e POSTGRES_PASSWORD --shm-size=256m postgres:16-alpine  postgres -c max_connections=224 -c shared_buffers=256MB -c shared_preload_libraries=pg_stat_statements -c pg_stat_statements.track=all -c log_lock_waits=on -c deadlock_timeout=200ms -c log_min_duration_statement=500 -c track_io_timing=on
start_owned mq -p 127.0.0.1:56890:5672 -e RABBITMQ_DEFAULT_USER=relay -e RABBITMQ_DEFAULT_PASS=relay-local-only -e 'RABBITMQ_SERVER_ADDITIONAL_ERL_ARGS=+S 2:2' rabbitmq:4-alpine
redis_dir="$root/.run/redis"
if ! redis-cli -s "$redis_dir/redis.sock" ping >/dev/null 2>&1; then
  redis-server --port 0 --unixsocket "$redis_dir/redis.sock" --unixsocketperm 700 --dir "$redis_dir" --daemonize yes --pidfile "$redis_dir/pid" --logfile "$redis_dir/log" --appendonly yes
fi
export PGHOST=127.0.0.1 PGPORT=58439 PGDATABASE=relay_cap PGUSER=relay PGPASSWORD="$POSTGRES_PASSWORD"
for i in {1..40};do if pg_isready -q;then break;fi;sleep 1;done
psql -XqAt -v ON_ERROR_STOP=1 -c 'create extension if not exists pg_stat_statements' -c "select current_database(), version()"
redis-cli -s "$redis_dir/redis.sock" ping
for i in {1..45};do if nc -z 127.0.0.1 56890; then echo 'mq ready';exit 0; fi;sleep 1;done
exit 1
