#!/bin/sh
# Smoke-test the extracted tarball without installing a service.
set -eu
archive=${1:?provide a Linux package}
stage=$(mktemp -d)
cleanup() {
  if [ -n "${pid:-}" ]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" || true
  fi
  rm -rf "$stage"
}
trap cleanup EXIT
trap 'exit 1' INT TERM HUP
tar xzf "$archive" -C "$stage"
cd "$stage"
test -f LICENSE && test -s THIRD_PARTY_NOTICES.txt
sh -n systemd/install.sh
export PEERWAY_STATE="$stage/state"
bin/peerwayd --version
bin/peerwayd --local >agent.log 2>&1 &
pid=$!
for i in $(seq 1 30); do
  if bin/peerway diagnostics 2>/dev/null | grep -q 'Host NAT socket limit 384'; then
    bin/peerway service add --name Example --tcp 127.0.0.1:43210
    bin/peerway service list | grep Example
    exit 0
  fi
  sleep 1
done
cat agent.log >&2
exit 1
