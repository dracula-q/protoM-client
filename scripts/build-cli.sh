#!/bin/bash
# Build the standalone clients without the desktop or Android SDK.
# Usage: bash scripts/build-cli.sh [output-dir]
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
OUT="${1:-$ROOT/dist/cli}"
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/protom-cli-build.XXXXXXXX")
trap 'rm -rf -- "$WORK"' EXIT

artifacts=()
for target in linux/amd64 linux/arm64 windows/amd64 windows/arm64 android/arm64; do
  os=${target%/*}
  arch=${target#*/}
  package_os=$os
  exe=protom-client
  if [[ $os == windows ]]; then
    package_os=win
    exe=protom-client.exe
  fi
  name="protom-client-$package_os-$arch"
  stage="$WORK/$name"
  mkdir "$stage"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath \
    -ldflags="-s -w -buildid=" -o "$stage/$exe" ./cmd/protom-client
  cp configs/client.example.json LICENSE THIRD_PARTY_LICENSES.md "$stage/"
  if [[ $os == linux ]]; then
    artifact="$name.tar.gz"
    tar -C "$WORK" --owner=0 --group=0 --numeric-owner -czf "$WORK/$artifact" "$name"
  else
    artifact="$name.zip"
    (cd "$WORK" && python3 -m zipfile -c "$artifact" "$name")
  fi
  mv -- "$WORK/$artifact" "$OUT/"
  artifacts+=("$artifact")
done
(cd "$OUT" && sha256sum -- "${artifacts[@]}" > SHA256SUMS)
