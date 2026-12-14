#!/bin/sh
set -eu

cd "$(dirname "$0")/../.."
mkdir -p tmp/hybrid
identity=$(mktemp -d)/client.seed
key=$(bin/hybrid-client --identity "$identity" --init)
bootstrap_log=tmp/hybrid/bootstrap.log
host_log=tmp/hybrid/host.log
client_log=tmp/hybrid/client.log

cleanup() {
  rm "$identity" && rmdir "$(dirname "$identity")"
  test -z "${host_pid:-}" || kill "$host_pid" 2>/dev/null || true
  test -z "${bootstrap_pid:-}" || kill "$bootstrap_pid" 2>/dev/null || true
}
trap cleanup EXIT
trap "exit 1" INT TERM

# The background WAN agent may already own HyperDHT's default port.
port=$(node -e 'const s=require("node:dgram").createSocket("udp4");s.bind(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')
node -e 'require("hyperdht").bootstrapper(Number(process.argv[1]),"127.0.0.1",{host:"127.0.0.1"}).ready().then(()=>console.log("Fully started"))' "$port" >"$bootstrap_log" 2>&1 &
bootstrap_pid=$!

i=0
while test "$i" -lt 100; do
  grep -q 'Fully started' "$bootstrap_log" 2>/dev/null && break
  kill -0 "$bootstrap_pid" 2>/dev/null || { cat "$bootstrap_log"; exit 1; }
  i=$((i + 1))
  sleep 0.1
done
grep -q 'Fully started' "$bootstrap_log" || { cat "$bootstrap_log"; echo "bootstrap timed out" >&2; exit 1; }

bin/hybrid-host --local --allow-client "$key" --dht-bootstrap "127.0.0.1:$port" >"$host_log" 2>&1 &
host_pid=$!

host_key=
i=0
while test "$i" -lt 150; do
  host_key=$(sed -n 's/^HOST_PUBLIC_KEY=//p' "$host_log" | tail -1)
  test -z "$host_key" || break
  kill -0 "$host_pid" 2>/dev/null || { cat "$host_log"; exit 1; }
  i=$((i + 1))
  sleep 0.1
done
test -n "$host_key" || { cat "$host_log"; echo "host route announcement timed out" >&2; exit 1; }

for mode in shared separate shared; do
  set -- --streams 3
  if test "$mode" = separate; then set -- --separate; fi
  sleep 1
  if ! bin/hybrid-client --local --identity "$identity" --bytes 1048576 "$@" --dht-bootstrap "127.0.0.1:$port" --host-key "$host_key" >"$client_log" 2>&1; then
    cat "$host_log"
    cat "$client_log"
    exit 1
  fi
  cat "$client_log"
  grep -q '^SPIKE PASS$' "$client_log"
done
