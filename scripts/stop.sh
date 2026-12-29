#!/usr/bin/env bash
# 只停止当前项目中的服务，保留对象、账户、数据和模拟回执。
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -S .run/manager.sock ]]; then
  python3 scripts/services.py shutdown
fi
if [[ ${1:-} == --all ]]; then
  if [[ -s .run/pg/PG_VERSION ]] && pg_ctl -D .run/pg status >/dev/null; then
    bash infra/local-data.sh stop
  elif [[ -S .run/redis/redis.sock ]]; then
    redis-cli -s "$PWD/.run/redis/redis.sock" shutdown
  fi
  if [[ -z "${RABBITMQ_URL:-}" ]] && ! grep -qs '^RABBITMQ_URL=' .env && docker inspect relay31-lab-mq >/dev/null 2>&1; then
    docker stop relay31-lab-mq
  fi
fi
