#!/usr/bin/env bash
# On a fresh checkout. Run "up" in the foreground; use another terminal for "run".
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
modes=(cost speed balanced)
dirs=(mc ms mb)
jobs=()
case "${1:-}" in
 up)
   # First launch initializes the private PG cluster exactly once.
   for i in 0 1 2; do
     mode="${modes[$i]}"
     path=".run/${dirs[$i]}"
     mkdir -p "$path"
     MULTI_POLICY="$mode" bash scripts/multi_up.sh >"$path/up.log" 2>&1 &
     pid=$!
     jobs+=("$pid")
     for n in {1..150}; do
       if ! kill -0 "$pid" 2>/dev/null; then tail -18 "$path/up.log"; exit 1; fi
       if [[ -S "$path/.run/manager.sock" ]] && MULTI_POLICY="$mode" python3 -c 'import sys;sys.path.insert(0,"scripts");import multi_cluster as m;assert all(x["ready"] for x in m.command("status").values())' 2>/dev/null; then
         echo "$mode ready"
         break
       fi
       if [[ "$n" == 150 ]]; then echo "$mode startup timeout"; exit 1; fi
       sleep 1
     done
   done
   ;;
 run|verify)
   for i in 0 1 2; do
     mode="${modes[$i]}"
     path=".run/${dirs[$i]}"
     MULTI_POLICY="$mode" python3 -u "scripts/multi_$1.py" "${@:2}" >"$path/$1.log" 2>&1 &
     jobs+=("$!")
   done
   ;;
 down)
   for mode in "${modes[@]}"; do MULTI_POLICY="$mode" bash scripts/multi_down.sh; done
   exit 0
   ;;
 *) echo "Usage: bash scripts/policy_matrix.sh up|run|verify|down"; exit 2;;
esac
rc=0
for i in 0 1 2; do
 if ! wait "${jobs[$i]}"; then rc=1; fi
 tail -4 ".run/${dirs[$i]}/$1.log"
done
exit "$rc"
