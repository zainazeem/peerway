#!/bin/bash
# Rotate each socket limit through each isolated subnet. No mid-run rebuilds.
set -euo pipefail
cd "$(dirname "$0")/../.."
target=${1:-peerway-lab}
jobs=${LAB_JOBS:-3}
trials=${LAB_TRIALS:-4}
[[ $jobs =~ ^(3|6|9|12)$ && $trials =~ ^[1-9][0-9]*$ ]] || {
  echo "Use LAB_JOBS=3, 6, 9 or 12 and a positive LAB_TRIALS." >&2
  exit 2
}
prefix=tmp/netlab/sweep-$(date -u +%Y%m%dT%H%M%SZ)-$$
mkdir -p "$prefix"/{256,384,512}
echo "Writing $prefix/"
limits=(256 384 512)
rc=0
for block in 0 1 2; do
  pids=()
  for ((slot=0; slot<jobs; slot++)); do
    limit=${limits[$(((slot+block)%3))]}
    file="$prefix/$limit/b$block-s$slot"
    ssh -n "$target" "cd .local/share/peerway/netlab && python3 -u run.py peerway-netlab:local --slot $slot --limit $limit --profiles random --trials $trials --timeout 90" >"$file.jsonl" 2>"$file.log" &
    pids+=("$!")
    trap 'for child in "${pids[@]}"; do kill "$child" 2>/dev/null || true; done; exit 130' INT TERM HUP
    sleep 1
  done
  for child in "${pids[@]}"; do
    wait "$child" || rc=1
  done
  trap - INT TERM HUP
  echo "Completed block $((block+1)) of 3"
  if [[ $rc != 0 ]]; then
    echo "Check trial failures and logs in $prefix" >&2
  fi
done
python3 -B tests/netlab/sweep.py "$prefix" --jobs "$jobs" --trials "$trials"
exit "$rc"
