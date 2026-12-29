#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .run
chmod 700 .run
if [[ -S .run/manager.sock ]] && python3 scripts/services.py status 2>/dev/null; then
  echo "本地管理进程已启动，单独启停请用 python3 scripts/services.py start|stop|restart 服务名"
  exit 0
fi
if [[ -x .run/go/bin/go ]]; then
 export PATH="$PWD/.run/go/bin:$PATH" GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
fi
for tool in python3 go ffmpeg ffprobe initdb pg_ctl psql redis-server redis-cli openssl; do
 command -v "$tool" >/dev/null || { echo "missing $tool"; exit 1; }
done
if [[ ! -f .env ]];then
 umask 077
 cp .env.example .env
 if [[ -r "$HOME/IdeaProjects/kachasnap/config/storage-dev.yaml" && -z "${S3_ENDPOINT:-}" && -z "${SNAP_STORAGE_FILE:-}" ]]; then
  printf 'SNAP_STORAGE_FILE="%s"\n' "$HOME/IdeaProjects/kachasnap/config/storage-dev.yaml" >> .env
  echo '使用本机咔嚓 Snap 开发存储，写入 relay-local/v1/ 前缀'
 fi
fi
for key in RELAY_API_KEY RELAY_ADMIN_KEY RELAY_MASTER_KEY;do
 if ! grep -q "^$key=" .env;then echo "$key=$(openssl rand -hex 32)" >> .env;fi
done
chmod 600 .env
bash infra/local-data.sh
if [[ -z "${RABBITMQ_URL:-}" ]] && ! grep -q '^RABBITMQ_URL=' .env;then
 command -v docker >/dev/null || { echo '启动本地 RabbitMQ 需要 Docker'; exit 1; }
 if docker inspect -f '{{.State.Running}}' relay31-lab-mq >/dev/null 2>&1;then
  docker start relay31-lab-mq >/dev/null
 else
  docker run -d --name relay31-lab-mq -p 127.0.0.1:56831:5672 -e RABBITMQ_DEFAULT_USER=relay -e RABBITMQ_DEFAULT_PASS=relay-local-only rabbitmq:4-alpine
 fi
fi
if [[ ${SKIP_UI_BUILD:-0} != 1 ]]; then
 (cd admin && npm ci && npm run build)
 (cd customer && npm ci && npm run generate)
fi
test -f admin/dist/index.html && test -f customer/.output/public/index.html || { echo '请先完成两个前端构建'; exit 1; }
mkdir -p .run/bin
(cd backend && go build -mod=readonly -o ../.run/bin/ ./cmd/... ./testkit/starcreate)
.run/bin/transfer -migrate
exec python3 -u scripts/services.py run
