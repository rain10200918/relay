#!/bin/bash
# Isolated-only workflow. The pressure source and target services run one case at a time.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
export CAP_PG_TCP=1 CAP_NEXT=1 PGUSER=relay PGHOST=127.0.0.1 PGPORT=58439 PGDATABASE=relay_cap
export PYTHONDONTWRITEBYTECODE=1 PYTHONPATH="$PWD/scripts" GOPROXY=off
export PATH="$PWD/.run/go/bin:$PATH" GOCACHE="$PWD/.run/gocache" GOMODCACHE="$PWD/.run/mod" GOPATH="$PWD/.run/gopath"
p=.run/cp/next
mkdir -p "$p"/{results,work,logs,bin}
if [[ "${1:-}" == setup ]]; then
  bash scripts/cap_infra.sh
  test ! -e .run/cp/.run/manager.sock
  bash scripts/through_media.sh
  (cd backend && go build -mod=readonly -o ../.run/cp/next/bin/ ./testkit/caps3 ./testkit/capramp ./testkit/capmq)
  bash scripts/through_seaweed.sh
  exit
fi
export PGPASSWORD="$(cat .run/cp/pgpass)"
check_idle(){
  python3 -B -c 'from through_run import *
with serial():
    require_stack()
    assert not (STATE/"lab.json").exists() and not (STATE/"manager.sock").exists()
    with contextlib.closing(db()) as c:
        assert not one(c,"select to_regclass($$relay.tasks$$) x")["x"]'
}
runseries(){
  local names=() arg
  for arg in "$@"; do names+=("${arg%%:*}"); done
  python3 -B scripts/through_cpu.py "${names[@]}" &
  local monitor=$!
  trap 'kill "$monitor" 2>/dev/null || true' EXIT
  caffeinate -i python3 -u scripts/through_run.py "$@"
  wait "$monitor"
  trap - EXIT
  python3 -B scripts/through_close.py "${names[@]}"
}
case "$1" in
  baseline)
    check_idle
    python3 -B scripts/cap_env.py build --backend "$p/origin/relay/backend"
    caffeinate -i python3 -u scripts/through_pause.py pause1
    python3 -B scripts/through_close.py pause1 --finish-s3
    runseries b50:50:steps b100:100:steps
    ;;
  repeat)
    check_idle
    python3 -B scripts/cap_env.py build --backend "$p/origin/relay/backend"
    runseries old50:50:steps old100:100:steps
    ;;
  validate)
    check_idle
    CHECK_RECOVERY=1 bash scripts/cap_test.sh > "$p/logs/test-final.log" 2>&1
    tail -1 "$p/logs/test-final.log"
    (cd backend/testkit/capramp && python3 -B -m unittest test_offline)
    (cd backend && go build -mod=readonly -o ../.run/cp/next/bin/ ./testkit/capramp ./testkit/caps3 ./testkit/capmq)
    python3 -B scripts/cap_env.py build
    python3 -B -c 'from through_run import *
with serial():
    require_stack()
    probe=json.loads(s3("retry","proof")[0])
    assert probe["sha256"]==digest(WORK/"720p.mp4") and probe["objects"]==2
    put(RESULT/"retry.json",probe)
    note("verified S3 conditional delivery",probe["calls"],probe["objects"])'
    ;;
  tuned)
    check_idle
    runseries h50:50:steps h100:100:steps
    ;;
  release)
    check_idle
    runseries r50:50:steps r100:100:steps
    ;;
  cpu)
    check_idle
    runseries cpu50:50:steps cpu100:100:steps
    ;;
  accepted)
    check_idle
    runseries v50:50:steps v100:100:steps
    ;;
  final)
    check_idle
    runseries final50:50:steps final100:100:steps
    ;;
  candidate)
    check_idle
    runseries n50:50:steps n100:100:steps
    ;;
  soak)
    [[ "$2" =~ ^[0-9]+([.][0-9]+)?$ ]]
    check_idle
    runseries "${3:-soak}:100:long$2"
    ;;
  *) echo 'setup | baseline | repeat | validate | candidate | final | accepted | cpu | release | tuned | soak <qps> [tag]' >&2;exit 2;;
esac
