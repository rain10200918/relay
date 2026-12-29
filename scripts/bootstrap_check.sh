#!/usr/bin/env bash
# Verify the actual compiled entry point twice on a clean, isolated database.
set -euo pipefail
cd "$(dirname "$0")/.."
transfer="${TRANSFER_BIN:-$PWD/.run/bin/transfer}"
[[ -x "$transfer" ]] || { echo "build transfer first"; exit 1; }
base="$(mktemp -d /private/tmp/relay-bootstrap.XXXXXXXX 2>/dev/null || mktemp -d /tmp/relay-bootstrap.XXXXXXXX)"
cd "$base"
echo "独立首装目录 $base"
umask 077
unset PGHOSTADDR PGSERVICE PGSERVICEFILE PGOPTIONS PGPASSWORD SNAP_STORAGE_FILE
unset S3_ENDPOINT S3_REGION S3_BUCKET S3_PREFIX S3_ACCESS_KEY S3_SECRET_KEY
unset RELAY_API_KEY RELAY_ADMIN_KEY RELAY_MASTER_KEY
export PGHOST="$base/.run/pgsocket" PGPORT=58431 PGUSER=relay PGDATABASE=postgres
mkdir -p "$PGHOST"
for key in RELAY_API_KEY RELAY_ADMIN_KEY RELAY_MASTER_KEY; do
  echo "$key=$(openssl rand -hex 32)" >> .env
done
initdb -D .run/pg -A trust -E UTF8 --locale=C -U relay > .run/init.log
pg_ctl -D .run/pg -l "$base/.run/pg.log" -o "-c listen_addresses='' -k $PGHOST -p $PGPORT" -w start
trap 'pg_ctl -D .run/pg -w stop' EXIT
for round in 1 2; do
  "$transfer" -migrate
  data="$(psql -X -qAt -v ON_ERROR_STOP=1 -c 'set search_path=relay,pg_catalog;select (select count(*) from app_migrations), (select count(*) from models), (select count(*) from routes), (select count(*) from app_catalog), (select count(*) from tenants), (select sum(available_mu) from wallets)')"
  [[ "$data" == "11|4|6|17|1|1000000000" ]] || { echo "unexpected install result $data"; exit 1; }
  echo "PASS migration run $round, one wallet and no duplicate fixtures"
done
