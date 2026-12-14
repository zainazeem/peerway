#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $(uname -m) == arm64 ]] || { echo "Build the Apple silicon package on arm64." >&2; exit 1; }
dir=bin/release
mkdir -p "$dir"
archive="$dir/Peerway-macOS-arm64.zip"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
ditto -c -k --norsrc --noextattr --keepParent bin/Peerway.app "$archive"
ditto -x -k "$archive" "$stage"
codesign --verify --deep --strict "$stage/Peerway.app"
"$stage/Peerway.app/Contents/Resources/runtime/bin/peerwayd" --version
