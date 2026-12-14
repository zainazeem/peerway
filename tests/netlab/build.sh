#!/bin/bash
# Compile the current checkout locally. Send only binaries and runtime inputs.
set -euo pipefail
cd "$(dirname "$0")/../.."
target=${1:-peerway-lab}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir -p "$stage/bin"
version=$(git describe --always --dirty)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-s -w -X peerway/internal/agent.version=$version" -o "$stage/bin/" ./cmd/...
tar_opts=(-czf -)
if [[ $(uname) == Darwin ]]; then tar_opts=(--no-xattrs -czf -); fi
COPYFILE_DISABLE=1 tar "${tar_opts[@]}" package.json pnpm-lock.yaml patches/hyperdht*.patch \
  sidecar/hyperdht-sidecar.mjs sidecar/path-wait.mjs \
  tests/netlab/{Dockerfile,run.py,check.py} -C "$stage" bin/peerway bin/peerwayd |
  ssh "$target" 'set -eu
    umask 077
    stage=$(mktemp -d)
    trap '\''rm -rf "$stage"'\'' EXIT
    cd "$stage"
    tar xzpf -
    docker build -q -t peerway-netlab:local -f tests/netlab/Dockerfile .
    dest="$HOME/.local/share/peerway/netlab"
    mkdir -p "$dest"
    install -m 600 tests/netlab/run.py tests/netlab/check.py "$dest/"
  '
