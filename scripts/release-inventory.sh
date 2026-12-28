#!/usr/bin/env bash
set -euo pipefail
export SYFT_CHECK_FOR_APP_UPDATE=false
mkdir release
cp packaging/unraid/peerway.xml staging/Peerway-macOS-arm64.zip release/
mkdir -p staging/mac/frontend
unzip -q release/Peerway-macOS-arm64.zip -d staging/mac
# The web assets are compiled into the executable. Include their locked build inputs.
cp desktop/frontend/{package.json,pnpm-lock.yaml} staging/mac/frontend/
"$RUNNER_TEMP/syft" scan dir:staging/mac --select-catalogers +javascript-package-cataloger -o spdx-json=release/Peerway-macOS-arm64.spdx.json
for arch in amd64 arm64; do
  pkg="peerway-linux-$arch"
  cp "staging/$pkg.tar.gz" release/
  mkdir "staging/$pkg"
  tar xzf "release/$pkg.tar.gz" -C "staging/$pkg"
  "$RUNNER_TEMP/syft" scan "dir:staging/$pkg" --select-catalogers +javascript-package-cataloger -o "spdx-json=release/$pkg.spdx.json"
  "$RUNNER_TEMP/syft" scan "docker-archive:staging/image-$arch.tar" -o "spdx-json=release/peerway-image-$arch.spdx.json"
done
for sbom in release/*.spdx.json; do
  jq -e '[.packages[].name] | contains(["hyperdht","github.com/apernet/hysteria/core/v2"])' "$sbom"
done
