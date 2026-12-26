#!/bin/bash
# Builds the protoM CLI release archives for every supported client platform.
#
#   bash scripts/build.sh [version] [output-dir]
#
# Output goes to dist/ (or the given output directory): one archive per
# platform and SHA256SUMS for the current release. Builds are static (no cgo),
# stripped and path-independent, so the same source and Go version give the
# same binaries. Needs go, tar, gzip, python3 (for .zip) and sha256sum.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
VERSION=${1:-$(git describe --tags --always 2>/dev/null || echo dev)}
DIST="${2:-$ROOT/dist}"
if [[ ! $VERSION =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]; then
  echo "Invalid release version: $VERSION" >&2
  exit 1
fi
mkdir -p "$DIST"
DIST=$(cd "$DIST" && pwd)
WORK=$(mktemp -d "$DIST/.build.XXXXXXXX")
trap 'rm -rf -- "$WORK"' EXIT

for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 android/arm64; do
  os=${target%/*}
  arch=${target#*/}
  platform=$os
  exe=protom-client
  if [ "$os" = windows ]; then
    platform=win
    exe="$exe.exe"
  fi
  name="protom-client-$platform-$arch"
  stage="$WORK/$name"
  mkdir -p "$stage"
  echo "building $name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath -ldflags="-s -w -buildid=" \
    -o "$stage/$exe" ./cmd/protom-client
  cp configs/client.example.json LICENSE THIRD_PARTY_LICENSES.md "$stage/"
  if [[ $os == windows || $os == android ]]; then
    (cd "$WORK" && python3 -m zipfile -c "$name.zip" "$name")
  else
    # Owned by root in the archive so deployment on a host restores neutral
    # ownership; the builder's uid means nothing there.
    tar -C "$WORK" --owner=0 --group=0 --numeric-owner -czf "$WORK/$name.tar.gz" "$name"
  fi
  rm -rf "$stage"
done

(cd "$WORK" && sha256sum -- *.tar.gz *.zip > SHA256SUMS)
mv -- "$WORK"/*.tar.gz "$WORK"/*.zip "$DIST/"
mv -- "$WORK/SHA256SUMS" "$DIST/"
echo "Release $VERSION: $DIST/SHA256SUMS"
