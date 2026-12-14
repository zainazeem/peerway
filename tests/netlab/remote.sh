#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
target=${1:-peerway-lab}
shift || true
jobs=${LAB_JOBS:-1}
[[ $jobs =~ ^[1-4]$ ]] || { echo "LAB_JOBS must be 1 through 4" >&2; exit 2; }
for arg in "$@"; do
  [[ $arg =~ ^[a-z0-9-]+$ ]] || { echo "Invalid lab argument" >&2; exit 2; }
  if [[ $jobs -gt 1 && $arg == --slot ]]; then
    echo "Parallel runs assign their own slots" >&2
    exit 2
  fi
done
mkdir -p tmp/netlab
prefix=tmp/netlab/$(date -u +%Y%m%dT%H%M%SZ)-$$
runner="cd .local/share/peerway/netlab && python3 -u run.py peerway-netlab:local"
if [[ $jobs == 1 ]]; then
  echo "Writing $prefix.jsonl" >&2
  ssh "$target" "$runner $*" | tee "$prefix.jsonl"
  exit 0
fi

mkdir "$prefix"
echo "Writing $prefix/" >&2
pids=()
trap 'for child in "${pids[@]}"; do kill "$child" 2>/dev/null || true; done; exit 130' INT TERM HUP
for ((i=0; i<jobs; i++)); do
  ssh -n "$target" "$runner --slot $i $*" >"$prefix/$i.jsonl" &
  pids+=("$!")
done
rc=0
for child in "${pids[@]}"; do
  wait "$child" || rc=1
done
trap - INT TERM HUP
grep -H '"summary"' "$prefix"/*.jsonl || rc=1
exit "$rc"
