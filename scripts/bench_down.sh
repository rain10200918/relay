#!/usr/bin/env bash
# Stop only the dedicated pressure-test services. Keep the database and files.
set -euo pipefail
cd "$(dirname "$0")/.."
base="$PWD/.run/b/.run"
if [[ -S "$base/manager.sock" ]]; then python3 scripts/bench_cluster.py shutdown; fi
if [[ -S "$base/redis/redis.sock" ]]; then redis-cli -s "$base/redis/redis.sock" shutdown; fi
if [[ -f "$base/pg/PG_VERSION" ]] && pg_ctl -D "$base/pg" status >/dev/null; then
 pg_ctl -D "$base/pg" -m fast -w stop
fi
if [[ -f "$base/rabbit.id" ]]; then
 id="$(cat "$base/rabbit.id")"
 if [[ "$id" =~ ^[a-f0-9]{64}$ ]] && [[ "$(docker inspect -f '{{.Name}}' "$id" 2>/dev/null || true)" == /relay31-bench-mq ]]; then
   docker stop "$id"
 fi
fi
