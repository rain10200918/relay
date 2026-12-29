#!/bin/bash
# Go/SQL acceptance tests. Execute from the relay tree against the private capacity container only.
set -euo pipefail
cd "$(dirname "$0")"/..
umask 077
root="$PWD/.run/cp"
test "$(cat "$root/pg.cid") local" = "$(docker inspect -f '{{.Id}} {{index .Config.Labels "relay.capacity"}}' relay31-cp-pg)"
unset PGHOSTADDR PGSERVICE PGSERVICEFILE PGOPTIONS
export PGHOST=127.0.0.1 PGPORT=58439 PGUSER=relay PGPASSWORD="$(cat "$root/pgpass")" PGDATABASE="cp_test_$(date +%s)"
export RELAY_TURNS_TEST_SOCKET="$root" RELAY_RECOVERY_TEST_SOCKET="$root"
export PATH=$PWD/.run/go/bin:$PATH GOCACHE=$PWD/.run/gocache GOMODCACHE=$PWD/.run/mod GOPATH=$PWD/.run/gopath GOPROXY=off
work="$root/$PGDATABASE"
mkdir "$work"
createdb "$PGDATABASE"
cd backend/dbtests
for f in ../db/*.sql test_*.sql; do
    echo "$f"
    psql -qX -v ON_ERROR_STOP=1 -f "$f" >>"$work/sql.txt"
done
cd ..
python3 - <<'PY'
from pathlib import Path
import json,os
a={}
out=Path(os.environ["RELAY_TURNS_TEST_SOCKET"])/os.environ["PGDATABASE"]
for file,db in [('turn','turns'),('recovery_postgres','recovery')]:
 p=Path('internal/repository/execution/'+file+'_test.go')
 dest=out/p.name
 dest.write_text(p.read_text().replace('dbname=relay_test_'+db,'dbname='+os.environ['PGDATABASE']).replace('cfg.ConnConfig.Host = dir','cfg.ConnConfig.Host = "127.0.0.1"'))
 a[str(p.resolve())]=str(dest.resolve())
(out/'overlay.json').write_text(json.dumps(dict(Replace=a)))
PY
go test -p 2 -overlay "$work/overlay.json" -race -mod=readonly -count=1 -json ./... > "$work/go.jsonl"
go vet -mod=readonly ./...
echo "$PGDATABASE PASS"
