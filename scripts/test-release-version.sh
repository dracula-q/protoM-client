#!/bin/bash
# Pure metadata checks; do not contact GitHub, sign an APK or publish anything.
set -euo pipefail
helper="$(dirname "$0")/ci-release.sh"
expect_version() {
  local run=$1 name=$2 code=$3 expected actual
  expected=$(printf 'PROTOM_VERSION_NAME=%s\nPROTOM_VERSION_CODE=%s\nPROTOM_RELEASE_TAG=v%s' "$name" "$code" "$name")
  actual=$(bash "$helper" version "$run")
  [[ $actual == "$expected" ]] || { echo "unexpected metadata for run $run: $actual" >&2; exit 1; }
}
expect_version 15 1.0.15 16
expect_version 16 1.1.0 17
GITHUB_RUN_ATTEMPT=2 expect_version 16 1.1.0 17
expect_version 17 1.1.1 18
expect_version 26 1.1.10 27
expect_version 2099999999 1.1.2099999983 2100000000
for bad in '' 0 -1 016 '16+1' x 2100000000 99999999999999999999; do
  if bash "$helper" version "$bad" >/dev/null 2>&1; then
    echo "invalid run number accepted: $bad" >&2
    exit 1
  fi
done

# The publisher must accept the build tag and independently reject mismatches.
# Empty GH_TOKEN stops the positive cases before gh, files, keys or networking.
check_publish_guard() {
  local run=$1 tag=$2 reason=$3 message
  if message=$(GITHUB_REPOSITORY=example/client GITHUB_RUN_NUMBER="$run" GH_TOKEN= \
      bash "$helper" publish "$tag" 1111111111111111111111111111111111111111 main unused 2>&1); then
    echo "publisher unexpectedly passed credential guard" >&2
    exit 1
  fi
  [[ $message == *"$reason"* ]] || { echo "$message" >&2; exit 1; }
}
check_publish_guard 15 v1.0.15 "GH_TOKEN is required"
check_publish_guard 16 v1.1.0 "GH_TOKEN is required"
check_publish_guard 17 v1.1.1 "GH_TOKEN is required"
check_publish_guard 16 v1.0.16 "expected v1.1.0"
check_publish_guard 17 v1.1.0 "expected v1.1.1"
echo "Release version and publish guard checks passed."
