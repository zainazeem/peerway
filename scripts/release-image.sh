#!/usr/bin/env bash
set -euo pipefail
echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
tag="$IMAGE:${GITHUB_REF_NAME#v}"
refs=()
for arch in amd64 arm64; do
  docker load -i "staging/image-$arch.tar"
  src="peerway:release-$arch"
  [[ $(docker image inspect "$src" --format '{{.Architecture}}') == "$arch" ]]
  docker tag "$src" "$tag-$arch"
  docker push "$tag-$arch" | tee "$RUNNER_TEMP/push-$arch"
  digest=$(sed -nE 's/.*digest: (sha256:[0-9a-f]{64}).*/\1/p' "$RUNNER_TEMP/push-$arch")
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
  refs+=("$IMAGE@$digest")
done
docker buildx imagetools create -t "$tag" "${refs[@]}"
docker buildx imagetools inspect "$tag" --raw > "$RUNNER_TEMP/index.json"
jq -e '[.manifests[].platform.architecture] | contains(["amd64","arm64"])' "$RUNNER_TEMP/index.json"
digest="sha256:$(sha256sum "$RUNNER_TEMP/index.json" | cut -d' ' -f1)"
docker buildx imagetools inspect "$IMAGE@$digest"
"$RUNNER_TEMP/cosign" sign --yes "$IMAGE@$digest"
"$RUNNER_TEMP/cosign" verify --certificate-identity "https://github.com/$GITHUB_WORKFLOW_REF" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com "$IMAGE@$digest"
echo "$IMAGE@$digest" > release/containers.txt
echo "digest=$digest" >> "$GITHUB_OUTPUT"
