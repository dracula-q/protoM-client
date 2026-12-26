#!/bin/bash
# CI helper for the private protoM Go SDK pinned in clients/go.mod.
#
#   bash scripts/ci-sdk.sh version
#   bash scripts/ci-sdk.sh configure <clean-sdk-checkout> <version>
#   bash scripts/ci-sdk.sh verify
#   bash scripts/ci-sdk.sh check
#   bash scripts/ci-sdk.sh cleanup
#
# The deploy key is never read or stored here. A clean SDK checkout made by
# actions/checkout (ssh-key + persist-credentials:false) is exposed to Go/Git
# through a temporary GIT_CONFIG_GLOBAL file with a local file:// insteadOf
# mapping. GOPRIVATE is limited to the protoM module and go.sum stays enforced.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
MODULE="github.com/dracula-q/protoM"
REPO_URL="https://github.com/dracula-q/protoM"

die() { echo "ci-sdk: $*" >&2; exit 1; }
usage() {
  echo "usage: ci-sdk.sh version | configure <sdk-dir> <version> | verify | check | cleanup" >&2
  exit 2
}

read_version_raw() {
  local json
  json=$(GOWORK=off go mod edit -json) || die "failed to parse go.mod"
  python3 -c '
import json
import re
import sys

mod = sys.argv[1]
data = json.load(sys.stdin)
reqs = [r for r in data.get("Require", []) if r.get("Path") == mod]
if len(reqs) != 1:
    raise SystemExit(f"go.mod must require {mod} exactly once")
for rep in data.get("Replace", []):
    old = rep.get("Old", {})
    if old.get("Path") == mod:
        raise SystemExit(f"go.mod must not replace {mod} in release builds")
version = (reqs[0].get("Version") or "").strip()
if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?", version):
    raise SystemExit(f"unsupported pinned SDK version: {version!r}")
print(version)
' "$MODULE" <<<"$json"
}

check_go_sum() {
  local version=$1
  python3 - "$MODULE" "$version" go.sum <<'PY'
import re
import sys

mod, version, sum_path = sys.argv[1:]
expected = (version, version + "/go.mod")
found = {}
try:
    lines = open(sum_path, encoding="utf-8").read().splitlines()
except FileNotFoundError:
    raise SystemExit("go.sum is missing")
for line in lines:
    parts = line.split()
    if len(parts) == 3 and parts[0] == mod and parts[1] in expected:
        if parts[1] in found:
            raise SystemExit(f"duplicate go.sum entry for {mod} {parts[1]}")
        if not re.fullmatch(r"h1:[A-Za-z0-9+/]+=*", parts[2]):
            raise SystemExit(f"malformed go.sum hash for {mod} {parts[1]}")
        found[parts[1]] = parts[2]
for key in expected:
    if key not in found:
        raise SystemExit(f"go.sum has no entry for {mod} {key}")
PY
}

cmd_version() {
  [ $# -eq 0 ] || usage
  local version
  version=$(read_version_raw)
  check_go_sum "$version"
  printf '%s\n' "$version"
}

sanitize_sdk_git_config() {
  local sdk_dir=$1
  local key lower
  while IFS= read -r key; do
    [ -n "$key" ] || continue
    lower=$(printf '%s' "$key" | tr '[:upper:]' '[:lower:]')
    case "$lower" in
      core.sshcommand|credential.*|http.*extraheader|url.*insteadof)
        git -C "$sdk_dir" config --local --unset-all "$key" >/dev/null 2>&1 || true
        ;;
    esac
  done < <(git -C "$sdk_dir" config --local --name-only --list 2>/dev/null || true)
  if git -C "$sdk_dir" remote get-url origin >/dev/null 2>&1; then
    git -C "$sdk_dir" remote set-url origin "$REPO_URL"
  fi
  if [ -f "$sdk_dir/.git/config" ] &&
    grep -Eiq 'PRIVATE KEY|sshcommand|ssh -i|[a-z]+://[^/@[:space:]]+:[^/@[:space:]]+@' "$sdk_dir/.git/config"; then
    die "secret-like material remains in the SDK checkout git config"
  fi
}

assert_sdk_env() {
  local version=$1
  [ "${GOPRIVATE:-}" = "$MODULE" ] ||
    die "GOPRIVATE must be exactly $MODULE (got: ${GOPRIVATE:-})"
  [ "${GOSUMDB:-}" != "off" ] || die "GOSUMDB must not be disabled"
  [ -n "${GIT_CONFIG_GLOBAL:-}" ] && [ -f "$GIT_CONFIG_GLOBAL" ] ||
    die "GIT_CONFIG_GLOBAL is not configured (run configure first)"
  [ "$(GOWORK=off go env GOSUMDB)" != "off" ] || die "go env GOSUMDB is off"
  [ "$(GOWORK=off go env GONOSUMDB)" = "$MODULE" ] ||
    die "GONOSUMDB/GOPRIVATE scope must be only $MODULE"
  [ "$(GOWORK=off go env GONOPROXY)" = "$MODULE" ] ||
    die "GONOPROXY/GOPRIVATE scope must be only $MODULE"
  if [ -n "${PROTOM_SDK_VERSION:-}" ] && [ "$PROTOM_SDK_VERSION" != "$version" ]; then
    die "PROTOM_SDK_VERSION=$PROTOM_SDK_VERSION does not match go.mod ($version)"
  fi
}

verify_download_and_list() {
  local version=$1 dl_json=$2 list_json=$3 modcache=$4
  python3 - "$MODULE" "$version" go.sum "$dl_json" "$list_json" "$modcache" <<'PY'
import json
import os
import re
import sys

mod, version, sum_path, dl_path, list_path, modcache = sys.argv[1:]
sums = {}
for line in open(sum_path, encoding="utf-8").read().splitlines():
    parts = line.split()
    if len(parts) == 3 and parts[0] == mod and parts[1] in (version, version + "/go.mod"):
        sums[parts[1]] = parts[2]
if set(sums) != {version, version + "/go.mod"}:
    raise SystemExit("go.sum entries are incomplete for the pinned SDK")

dl = json.load(open(dl_path, encoding="utf-8"))
if dl.get("Error"):
    raise SystemExit(f"go mod download failed: {dl['Error']}")
if dl.get("Path") != mod or dl.get("Version") != version:
    raise SystemExit("go mod download returned an unexpected module")
if dl.get("Sum") != sums[version]:
    raise SystemExit("downloaded SDK zip hash does not match go.sum")
if dl.get("GoModSum") != sums[version + "/go.mod"]:
    raise SystemExit("downloaded SDK go.mod hash does not match go.sum")
for key in ("Dir", "Zip", "GoMod"):
    if not dl.get(key) or not os.path.exists(dl[key]):
        raise SystemExit(f"missing downloaded SDK path {key}")
if not os.path.isdir(dl["Dir"]):
    raise SystemExit("downloaded SDK Dir is not a directory")

lst = json.load(open(list_path, encoding="utf-8"))
if lst.get("Path") != mod or lst.get("Version") != version:
    raise SystemExit("go list selected an unexpected SDK module")
if lst.get("Sum") != sums[version]:
    raise SystemExit("go list SDK hash does not match go.sum")
if lst.get("Dir") != dl["Dir"] or not os.path.isdir(lst.get("Dir", "")):
    raise SystemExit("go list does not point at the downloaded SDK directory")

escaped = "".join("!" + c.lower() if c.isupper() else c for c in mod)
ziphash = os.path.join(modcache, "cache", "download", escaped, "@v", version + ".ziphash")
if not os.path.isfile(ziphash):
    raise SystemExit("module cache ziphash is missing for the pinned SDK")
if open(ziphash, encoding="utf-8").read().strip() != sums[version]:
    raise SystemExit("module cache ziphash does not match go.sum")
print(f"ci-sdk: verified {mod} {version} via go mod download/go list (go.sum + module cache)")
PY
}

cmd_configure() {
  [ $# -eq 2 ] || usage
  local input_dir=$1 version=$2
  [ -d "$input_dir" ] || die "SDK checkout not found: $input_dir"
  local expected
  expected=$(read_version_raw)
  check_go_sum "$expected"
  [ "$expected" = "$version" ] ||
    die "requested SDK tag $version does not match go.mod ($expected)"

  [[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] ||
    die "invalid SDK version/tag: $version"
  local sdk_dir
  sdk_dir=$(cd "$input_dir" && pwd -P) || die "cannot resolve SDK directory"
  [[ "$sdk_dir" != *'"'* && "$sdk_dir" != *\\* && "$sdk_dir" != *$'\n'* ]] ||
    die "unsupported characters in SDK path"
  git -C "$sdk_dir" rev-parse --is-inside-work-tree >/dev/null 2>&1 ||
    die "$sdk_dir is not a git checkout"
  local top
  top=$(git -C "$sdk_dir" rev-parse --show-toplevel)
  [ "$top" = "$sdk_dir" ] || die "SDK path must be a clean repository root"
  local head tag_commit
  head=$(git -C "$sdk_dir" rev-parse HEAD)
  tag_commit=$(git -C "$sdk_dir" rev-parse -q --verify "refs/tags/$version^{commit}" 2>/dev/null || true)
  if [ -z "$tag_commit" ]; then
    # actions/checkout already checked out refs/tags/<version>; keep the exact
    # local tag available for Go's file:// VCS lookup.
    git -C "$sdk_dir" tag "$version" "$head"
    tag_commit=$head
  fi
  [ "$tag_commit" = "$head" ] ||
    die "SDK checkout HEAD is not at tag $version"
  [ -z "$(git -C "$sdk_dir" status --porcelain --untracked-files=all)" ] ||
    die "SDK checkout is not clean"

  sanitize_sdk_git_config "$sdk_dir"

  local temp_root
  temp_root=$(cd "${RUNNER_TEMP:-${TMPDIR:-/tmp}}" && pwd -P)
  if [ -n "${GIT_CONFIG_GLOBAL:-}" ] &&
    [[ "$GIT_CONFIG_GLOBAL" == "$temp_root"/protom-sdk-gitconfig.* ]] &&
    [ -f "$GIT_CONFIG_GLOBAL" ]; then
    rm -f -- "$GIT_CONFIG_GLOBAL"
  fi
  local git_config old_umask
  old_umask=$(umask)
  umask 077
  git_config=$(mktemp "$temp_root/protom-sdk-gitconfig.XXXXXX")
  umask "$old_umask"
  {
    printf '[safe]\n\tdirectory = "%s"\n' "$sdk_dir"
    printf '[protocol "file"]\n\tallow = always\n'
    printf '[url "file://%s"]\n' "$sdk_dir"
    printf '\tinsteadOf = "%s"\n' "$REPO_URL"
    printf '\tinsteadOf = "%s.git"\n' "$REPO_URL"
    printf '\tinsteadOf = "git@github.com:dracula-q/protoM.git"\n'
    printf '\tinsteadOf = "ssh://git@github.com/dracula-q/protoM.git"\n'
    printf '\tinsteadOf = "git://github.com/dracula-q/protoM"\n'
  } >"$git_config"

  if [ -n "${GITHUB_ENV:-}" ]; then
    {
      echo "GIT_CONFIG_GLOBAL=$git_config"
      echo "GOPRIVATE=$MODULE"
      echo "PROTOM_SDK_VERSION=$version"
      echo "PROTOM_SDK_DIR=$sdk_dir"
    } >>"$GITHUB_ENV"
  fi
  echo "ci-sdk: configured pinned SDK $version from local checkout (temporary file:// git mapping)"
}

cmd_verify() {
  [ $# -eq 0 ] || usage
  local version
  version=$(read_version_raw)
  check_go_sum "$version"
  assert_sdk_env "$version"

  local tmp
  tmp=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/protom-sdk-verify.XXXXXX")
  local before after
  before=$(sha256sum go.mod go.sum)
  if ! GOWORK=off go mod download -json "$MODULE@$version" >"$tmp/download.json"; then
    rm -rf -- "$tmp"
    die "direct go mod download of $MODULE@$version failed"
  fi
  if ! GOWORK=off go list -m -json "$MODULE" >"$tmp/list.json"; then
    rm -rf -- "$tmp"
    die "go list -m failed for $MODULE"
  fi
  local modcache
  modcache=$(GOWORK=off go env GOMODCACHE)
  verify_download_and_list "$version" "$tmp/download.json" "$tmp/list.json" "$modcache" ||
    { rm -rf -- "$tmp"; exit 1; }
  rm -rf -- "$tmp"
  GOWORK=off go mod verify ||
    die "go mod verify failed"
  after=$(sha256sum go.mod go.sum)
  [ "$before" = "$after" ] || die "go.mod or go.sum changed during SDK verification"
  echo "ci-sdk: go.sum unchanged and verified for $MODULE $version"
}

cmd_check() {
  [ $# -eq 0 ] || usage
  local version
  version=$(read_version_raw)
  check_go_sum "$version"
  assert_sdk_env "$version"

  local tmp
  tmp=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/protom-sdk-check.XXXXXX")
  if ! GOWORK=off go list -m -json "$MODULE" >"$tmp/list.json"; then
    rm -rf -- "$tmp"
    die "go list -m failed for $MODULE"
  fi
  local modcache
  modcache=$(GOWORK=off go env GOMODCACHE)
  python3 - "$MODULE" "$version" go.sum "$tmp/list.json" "$modcache" <<'PY'
import json
import os
import sys

mod, version, sum_path, list_path, modcache = sys.argv[1:]
sums = {}
for line in open(sum_path, encoding="utf-8").read().splitlines():
    parts = line.split()
    if len(parts) == 3 and parts[0] == mod and parts[1] in (version, version + "/go.mod"):
        sums[parts[1]] = parts[2]
if set(sums) != {version, version + "/go.mod"}:
    raise SystemExit("go.sum entries are incomplete for the pinned SDK")
lst = json.load(open(list_path, encoding="utf-8"))
if lst.get("Path") != mod or lst.get("Version") != version:
    raise SystemExit("go list selected an unexpected SDK module")
if lst.get("Sum") != sums[version]:
    raise SystemExit("go list SDK hash does not match go.sum")
if not lst.get("Dir") or not os.path.isdir(lst["Dir"]):
    raise SystemExit("SDK module directory is missing from the module cache")
escaped = "".join("!" + c.lower() if c.isupper() else c for c in mod)
ziphash = os.path.join(modcache, "cache", "download", escaped, "@v", version + ".ziphash")
if not os.path.isfile(ziphash) or open(ziphash, encoding="utf-8").read().strip() != sums[version]:
    raise SystemExit("module cache ziphash does not match go.sum")
PY
  rm -rf -- "$tmp"
  echo "ci-sdk: cached SDK still matches go.sum and go list for $MODULE $version"
}

cmd_cleanup() {
  [ $# -eq 0 ] || usage
  local temp_root
  temp_root=$(cd "${RUNNER_TEMP:-${TMPDIR:-/tmp}}" && pwd -P)
  if [ -n "${GIT_CONFIG_GLOBAL:-}" ] &&
    [[ "$GIT_CONFIG_GLOBAL" == "$temp_root"/protom-sdk-gitconfig.* ]] &&
    [ -f "$GIT_CONFIG_GLOBAL" ]; then
    rm -f -- "$GIT_CONFIG_GLOBAL"
    echo "ci-sdk: removed temporary git config"
  fi
  if [ -n "${PROTOM_SDK_DIR:-}" ] && [ -f "$PROTOM_SDK_DIR/.git/config" ]; then
    if grep -Eiq 'PRIVATE KEY|sshcommand|ssh -i|[a-z]+://[^/@[:space:]]+:[^/@[:space:]]+@' "$PROTOM_SDK_DIR/.git/config"; then
      die "secret-like material found in SDK git config during cleanup"
    fi
  fi
}

cmd=${1:-}
[ $# -gt 0 ] || usage
shift
case "$cmd" in
  version) cmd_version "$@" ;;
  configure) cmd_configure "$@" ;;
  verify) cmd_verify "$@" ;;
  check) cmd_check "$@" ;;
  cleanup) cmd_cleanup "$@" ;;
  *) usage ;;
esac
