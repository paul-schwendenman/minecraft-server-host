#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
pin=packer/unmined.auto.pkrvars.hcl
version=$(awk -F'"' '/version *=/ {print $2}' "$pin")
digest=$(awk -F'"' '/sha256 *=/ {print $2}' "$pin")
[[ -n "$version" && "$digest" =~ ^[a-f0-9]{64}$ ]]
stage=$(mktemp -d)
archive=$stage/unmined
trap 'rm -f "$archive"; rmdir "$stage"' EXIT
key=$(scripts/unmined-artifact.sh key "$version" "$digest")
aws s3 cp "s3://${ARTIFACTS_BUCKET:-minecraft-server-host-artifacts}/$key" "$archive" --only-show-errors
docker build --platform linux/amd64 -f map-builder/Dockerfile \
  --build-context "artifact=$stage" --build-arg "UNMINED_SHA256=$digest" \
  -t "${1:-minecraft-map-builder:local}" .
