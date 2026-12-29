#!/usr/bin/env bash
# Stop only the dedicated pressure-test services. Keep the database and files.
set -euo pipefail
cd "$(dirname "$0")/.."
topology="$(python3 scripts/multi_cluster.py topology)"
read -r lab_dir mq_name mq_port <<< "$topology"
base="$PWD/.run/$lab_dir/.run"
if [[ -S "$base/manager.sock" ]]; then python3 scripts/multi_cluster.py shutdown; fi
if [[ -S "$base/redis/redis.sock" ]]; then redis-cli -s "$base/redis/redis.sock" shutdown; fi
pgroot="$base"
if [[ -n "${MULTI_POLICY:-}" ]]; then
 pgroot="$PWD/.run/mpg"
 for other in mc ms mb md mo md2 mo2 me me2 mpk mko mf1 mf2 mf3 mfu mg1 mg2 mg3 mgd mi1 mi2 mi3 mj1 mj2 mj3 ml1 ml2 ml3 mn1 mn2 mn3 mnd mz1 mz2 mz3; do
   if [[ -S "$PWD/.run/$other/.run/manager.sock" ]]; then pgroot=""; fi
 done
fi
if [[ "${RELAY_USE_EXISTING_LAB_PG:-0}" == 1 && ( "${MULTI_POLICY:-}" == pokoo || "${MULTI_POLICY:-}" == koko || "${MULTI_POLICY:-}" == unified || "${MULTI_POLICY:-}" == fused* || "${MULTI_POLICY:-}" == guard* || "${MULTI_POLICY:-}" == solo_* || "${MULTI_POLICY:-}" == prev_* ) ]]; then pgroot=""; fi
if [[ "${RELAY_USE_BENCH_PG:-0}" == 1 && ( "${MULTI_POLICY:-}" == base_* || "${MULTI_POLICY:-}" == next_* || "${MULTI_POLICY:-}" == last_* || "${MULTI_POLICY:-}" == costdemo ) ]]; then pgroot=""; fi
if [[ -n "$pgroot" && -f "$pgroot/pg/PG_VERSION" ]] && pg_ctl -D "$pgroot/pg" status >/dev/null; then
 pg_ctl -D "$pgroot/pg" -m fast -w stop
fi
if [[ -f "$base/rabbit.id" ]]; then
 id="$(cat "$base/rabbit.id")"
 if [[ "$id" =~ ^[a-f0-9]{64}$ ]] && [[ "$(docker inspect -f '{{.Name}}' "$id" 2>/dev/null || true)" == "/$mq_name" ]]; then
   docker stop "$id"
 fi
fi
