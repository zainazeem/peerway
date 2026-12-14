#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $(uname) == Darwin ]] || { echo "Build on macOS 13 or later"; exit 1; }
app="$PWD/bin/Peerway.app"
resources="$app/Contents/Resources"
sidecar="$resources/runtime/lib/peerway"
rm -rf "$app"
mkdir -p "$sidecar" "$resources/runtime/bin" "$app/Contents/MacOS" bin/Peerway.iconset
(cd desktop/frontend && pnpm install --frozen-lockfile && pnpm build)
(cd desktop && CGO_ENABLED=1 go build -buildvcs=false -trimpath -tags desktop,production -ldflags="-s -w" -o "$app/Contents/MacOS/Peerway" .)
cp LICENSE THIRD_PARTY_NOTICES.txt "$resources/"
cp desktop/Info.plist "$app/Contents/"
swift desktop/icon.swift bin/Peerway.iconset
iconutil -c icns bin/Peerway.iconset -o "$resources/Peerway.icns"
cp bin/peerwayd "$resources/runtime/bin/"
cp sidecar/hyperdht-sidecar.mjs sidecar/path-wait.mjs "$sidecar/"
# A developer checkout can retain stale runtime versions and old DHT patches.
# Copy fresh dependency files so signing never modifies the shared pnpm store.
deps=$(mktemp -d)
trap 'rm -rf "$deps"' EXIT
cp package.json pnpm-lock.yaml "$deps/"
cp -R patches "$deps/"
(cd "$deps" && pnpm install --prod --frozen-lockfile)
cp -R "$deps/node_modules" "$sidecar/"
# pnpm launchers contain absolute paths. The daemon starts Bare directly.
find "$sidecar/node_modules" -type d -name .bin -prune -exec rm -rf {} +
rm -f "$sidecar/node_modules/.modules.yaml"
rm -rf "$deps"
trap - EXIT
xattr -cr "$app"
codesign --force --deep --sign - "$app"
codesign --verify --deep --strict "$app"
if [[ ${1:-} == install ]]; then
  backup=""
  dest="$HOME/Applications/Peerway.app"
  mkdir -p "$HOME/Applications"
  if [[ -e "$dest" ]]; then
    [[ $(plutil -extract CFBundleIdentifier raw "$dest/Contents/Info.plist") == app.peerway.desktop ]] || exit 1
    if pgrep -x Peerway >/dev/null; then echo 'Quit Peerway before reinstalling.'; exit 1; fi
    backup=$(mktemp -d "$HOME/Applications/.peerway-previous.XXXXXX")
    mv "$dest" "$backup/previous"
    trap 'mv "$dest" "$backup/incomplete" 2>/dev/null || true; mv "$backup/previous" "$dest"' ERR
  fi
  ditto "$app" "$dest"
  codesign --verify --deep --strict "$dest"
  trap - ERR
  if [[ -n "$backup" ]]; then rm -rf "$backup"; fi
fi
