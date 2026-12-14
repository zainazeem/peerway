#!/bin/sh
# Run with the native Docker image on the developer machine.
set -eu
name=peerway-test-$$
state=peerway-test-state-$$
image=${1:-peerway:local}
docker volume create "$state" >/dev/null
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker volume rm "$state" >/dev/null
}
trap cleanup EXIT
docker run --name "$name" -d --read-only --network none --tmpfs /tmp --cap-drop ALL \
  --security-opt no-new-privileges -v "$state:/state" "$image" --local >/dev/null
cli() { docker exec "$name" peerway "$@"; }
ready(){
  for i in $(seq 1 30); do
    if cli status 2>/dev/null; then return; fi
    sleep 1
  done
  docker logs "$name"
  exit 1
}
ready
docker exec "$name" sh -ec 'test "$(id -u)" = 1000; test "$(stat -c %a /state/runtime.json)" = 600; ! command -v node'
cli service add --name Demo --tcp 127.0.0.1:43210
docker restart "$name" >/dev/null
ready
cli service list | grep 'Demo'
cli diagnostics
