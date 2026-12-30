#!/bin/bash
# CI release helper for dracula-q/protoM-client.
#
#   bash scripts/ci-release.sh version <workflow-run-number>
#   bash scripts/ci-release.sh collect <cli-dir> <clients-dir> <unsigned-apk> <staging-dir>
#   bash scripts/ci-release.sh stage <build-dir> <signed-apk> <release-dir>
#   bash scripts/ci-release.sh verify-release <release-dir>
#   bash scripts/ci-release.sh branch-tip <branch>
#   bash scripts/ci-release.sh publish <tag> <sha> <branch> <release-dir>
#
# Release versions are derived solely from the workflow run number; retries are stable.
# The release ships the signed arm64 APK, a standalone Windows GUI
# (protom-gui.exe), the desktop bundles, the CLI archives, the Android AAR and
# one SHA256SUMS manifest. Publication creates an unpublished draft through the
# API, addresses it by its returned id, tolerates eventual consistency while
# assets and publication status propagate, uploads all assets, verifies remote
# checksums, verifies the default branch is still at <sha>, and only then
# publishes and marks the release as latest.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
TAG_RE='^v1\.(0|1)\.(0|[1-9][0-9]*)$'
POLL_ATTEMPTS=10
POLL_DELAY=1
FIND_ATTEMPTS=5
MANIFEST=SHA256SUMS
UNSIGNED_APK=protom-android-arm64-release-unsigned.apk
SIGNED_APK=protom-android-arm64-release.apk
WINDOWS_EXE=protom-gui.exe
CLI_FILES=(
  protom-client-linux-amd64.tar.gz
  protom-client-linux-arm64.tar.gz
  protom-client-win-amd64.zip
  protom-client-win-arm64.zip
  protom-client-android-arm64.zip
)
CLIENT_FILES=(
  protom-desktop-linux-amd64.tar.gz
  protom-desktop-win-amd64.zip
  "$WINDOWS_EXE"
  protom-android-arm64.aar
)
REQUIRED_RELEASE=("${CLI_FILES[@]}" "${CLIENT_FILES[@]}" "$SIGNED_APK")

TMP_DIR=""
cleanup_tmp() {
  if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
    rm -rf -- "$TMP_DIR"
  fi
  TMP_DIR=""
}
trap cleanup_tmp EXIT
trap 'cleanup_tmp; exit 130' INT TERM HUP

die() { echo "ci-release: $*" >&2; exit 1; }
usage() {
  echo "usage: ci-release.sh version <workflow-run-number>" >&2
  echo "       ci-release.sh collect <cli-dir> <clients-dir> <unsigned-apk> <staging-dir>" >&2
  echo "       ci-release.sh stage <build-dir> <signed-apk> <release-dir>" >&2
  echo "       ci-release.sh verify-release <release-dir> | branch-tip <branch>" >&2
  echo "       ci-release.sh publish <tag> <sha> <branch> <release-dir>" >&2
  exit 2
}

# Used by both build metadata and the publisher's independent tag guard.
# Keep Android versionCode monotonic across the 1.0 -> 1.1 release train.
set_client_version() {
  local n=$1 first_1_1_run=16
  [[ $n =~ ^[1-9][0-9]{0,9}$ ]] && (( n < 2100000000 )) ||
    die "invalid workflow run number for Android versionCode: $n"
  if (( n < first_1_1_run )); then
    PROTOM_VERSION_NAME="1.0.$n"
  else
    PROTOM_VERSION_NAME="1.1.$((n - first_1_1_run))"
  fi
  PROTOM_VERSION_CODE=$((n + 1))
  PROTOM_RELEASE_TAG="v$PROTOM_VERSION_NAME"
}

cmd_version() {
  [ $# -eq 1 ] || usage
  set_client_version "$1"
  printf 'PROTOM_VERSION_NAME=%s\nPROTOM_VERSION_CODE=%s\nPROTOM_RELEASE_TAG=%s\n' \
    "$PROTOM_VERSION_NAME" "$PROTOM_VERSION_CODE" "$PROTOM_RELEASE_TAG"
}

validate_repo() {
  [ -n "${GITHUB_REPOSITORY:-}" ] || die "GITHUB_REPOSITORY is required"
  [[ $GITHUB_REPOSITORY =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] ||
    die "invalid GITHUB_REPOSITORY: $GITHUB_REPOSITORY"
}

reset_dir() {
  local dir=$1
  [ -n "$dir" ] || die "empty directory argument"
  case "$dir" in
    /|.|..) die "refusing to reset unsafe directory: $dir" ;;
  esac
  rm -rf -- "$dir"
  mkdir -p -- "$dir"
}

is_forbidden_name() {
  local name=$1
  case "$name" in
    *debug*|*Debug*|*unsigned*|*Unsigned*) return 0 ;;
  esac
  return 1
}

copy_release_archives() {
  local src=$1 dest=$2
  [ -d "$src" ] || die "artifact directory not found: $src"
  shopt -s nullglob
  local paths=("$src"/*)
  shopt -u nullglob
  local path name
  for path in "${paths[@]}"; do
    [ -f "$path" ] || continue
    name=$(basename "$path")
    case "$name" in
      *.tar.gz|*.zip|*.aar|*.exe) ;;
      *) continue ;;
    esac
    if is_forbidden_name "$name"; then continue; fi
    [[ $name =~ ^[A-Za-z0-9._+-]+$ ]] || die "unsupported artifact filename: $name"
    [ -s "$path" ] || die "empty artifact: $path"
    [ ! -e "$dest/$name" ] || die "duplicate artifact name: $name"
    cp -- "$path" "$dest/$name"
  done
}

require_files() {
  local dir=$1
  shift
  local missing=() name
  for name in "$@"; do
    [ -s "$dir/$name" ] || missing+=("$name")
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    die "missing required release files: ${missing[*]}"
  fi
}

cmd_collect() {
  [ $# -eq 4 ] || usage
  local cli_dir=$1 clients_dir=$2 unsigned=$3 staging=$4
  [ -s "$unsigned" ] || die "unsigned release APK not found: $unsigned"
  reset_dir "$staging"
  copy_release_archives "$cli_dir" "$staging"
  copy_release_archives "$clients_dir" "$staging"
  require_files "$staging" "${CLI_FILES[@]}" "${CLIENT_FILES[@]}"
  cp -- "$unsigned" "$staging/$UNSIGNED_APK"
  require_files "$staging" "$UNSIGNED_APK"
  echo "ci-release: staged build artifacts:"
  (cd "$staging" && LC_ALL=C ls -1 -- *.tar.gz *.zip *.aar *.exe *.apk)
}

verify_release() {
  local dir=$1
  [ -d "$dir" ] || die "release directory not found: $dir"
  local path name
  local names=()
  shopt -s nullglob dotglob
  local entries=("$dir"/*)
  shopt -u nullglob dotglob
  for path in "${entries[@]}"; do
    name=$(basename "$path")
    [ -f "$path" ] || die "unexpected non-file entry in release directory: $name"
    [ -s "$path" ] || die "empty release file: $name"
    if is_forbidden_name "$name"; then
      die "debug/unsigned artifact must not be released: $name"
    fi
    case "$name" in
      *.tar.gz|*.zip|*.aar|"$WINDOWS_EXE"|"$SIGNED_APK"|"$MANIFEST") ;;
      *) die "unexpected release file: $name" ;;
    esac
    [[ $name =~ ^[A-Za-z0-9._+-]+$ ]] || die "unsupported release filename: $name"
    names+=("$name")
  done
  require_files "$dir" "${REQUIRED_RELEASE[@]}" "$MANIFEST"

  python3 - "$dir/$MANIFEST" "${names[@]}" <<'PY'
import re
import sys

manifest, *names = sys.argv[1:]
if "SHA256SUMS" not in names:
    raise SystemExit("SHA256SUMS is missing")
expected = set(names) - {"SHA256SUMS"}
seen = []
with open(manifest, encoding="utf-8") as f:
    for line in f.read().splitlines():
        m = re.fullmatch(r"([0-9a-f]{64}) [ *](.+)", line)
        if not m:
            raise SystemExit(f"malformed SHA256SUMS line: {line!r}")
        name = m.group(2)
        if name not in expected or name in seen:
            raise SystemExit(f"unexpected or duplicate SHA256SUMS entry: {name}")
        seen.append(name)
if set(seen) != expected or len(seen) != len(expected):
    raise SystemExit("SHA256SUMS does not cover every release file exactly once")
PY

  (cd "$dir" && sha256sum -c --strict "$MANIFEST" >/dev/null) ||
    die "SHA256SUMS verification failed in $dir"
}

cmd_stage() {
  [ $# -eq 3 ] || usage
  local build_dir=$1 signed=$2 release_dir=$3
  [ -d "$build_dir" ] || die "build artifact directory not found: $build_dir"
  [ -s "$signed" ] || die "signed release APK not found: $signed"
  reset_dir "$release_dir"
  copy_release_archives "$build_dir" "$release_dir"
  require_files "$release_dir" "${CLI_FILES[@]}" "${CLIENT_FILES[@]}"
  [ ! -e "$release_dir/$SIGNED_APK" ] || die "duplicate signed APK name"
  cp -- "$signed" "$release_dir/$SIGNED_APK"

  local files=() name
  while IFS= read -r name; do
    [ -n "$name" ] || continue
    files+=("$name")
  done < <(find "$release_dir" -maxdepth 1 -type f -printf '%f\n' | LC_ALL=C sort)
  (cd "$release_dir" && sha256sum -- "${files[@]}" >"$MANIFEST")
  verify_release "$release_dir"
  echo "ci-release: staged release files and unified $MANIFEST:"
  (cd "$release_dir" && LC_ALL=C ls -1)
}

branch_tip() {
  local repo=$1 branch=$2
  [[ $branch =~ ^[A-Za-z0-9._-]+$ ]] || die "invalid branch name: $branch"
  local tip
  tip=$(gh api "repos/$repo/commits/$branch" --jq .sha) ||
    die "failed to read tip of $branch"
  [[ $tip =~ ^[0-9a-f]{40}$ ]] || die "invalid branch tip returned for $branch"
  printf '%s\n' "$tip"
}

cmd_branch_tip() {
  [ $# -eq 1 ] || usage
  validate_repo
  [ -n "${GH_TOKEN:-}" ] || die "GH_TOKEN is required"
  command -v gh >/dev/null 2>&1 || die "gh CLI is required"
  branch_tip "$GITHUB_REPOSITORY" "$1"
}

assets_match() {
  python3 - "$@" <<'PY'
import hashlib
import json
import os
import sys

release_path, directory, *names = sys.argv[1:]
with open(release_path, encoding="utf-8") as f:
    release = json.load(f)
assets = release.get("assets") or []
by_name = {}
for asset in assets:
    name = asset.get("name")
    if name in by_name:
        raise SystemExit(f"duplicate remote asset: {name}")
    by_name[name] = asset
if set(by_name) != set(names):
    missing = sorted(set(names) - set(by_name))
    extra = sorted(set(by_name) - set(names))
    raise SystemExit(f"remote asset set mismatch: missing={missing} extra={extra}")
for name in names:
    path = os.path.join(directory, name)
    size = os.path.getsize(path)
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    asset = by_name[name]
    if asset.get("size") != size:
        raise SystemExit(f"remote size mismatch for {name}: {asset.get('size')} != {size}")
    digest = asset.get("digest")
    expected = "sha256:" + h.hexdigest()
    if digest != expected:
        raise SystemExit(f"remote digest mismatch for {name}: {digest!r} != {expected!r}")
PY
}

tag_commit() {
  local repo=$1 tag=$2
  gh api "repos/$repo/commits/$tag" --jq .sha 2>/dev/null
}

list_release_id() {
  local repo=$1 tag=$2 pages="$TMP_DIR/releases.json" rc=0 rel_id=""
  gh api --paginate "repos/$repo/releases?per_page=100" >"$pages" 2>/dev/null ||
    return 3
  rel_id=$(python3 - "$pages" "$tag" <<'PY'
import json
import sys

raw = open(sys.argv[1], encoding="utf-8").read()
tag = sys.argv[2]
decoder = json.JSONDecoder()
pos = 0
items = []
try:
    while True:
        while pos < len(raw) and raw[pos].isspace():
            pos += 1
        if pos >= len(raw):
            break
        obj, pos = decoder.raw_decode(raw, pos)
        if isinstance(obj, list):
            items.extend(obj)
        elif isinstance(obj, dict):
            items.append(obj)
except Exception:
    raise SystemExit(3)
matches = []
for release in items:
    if not isinstance(release, dict) or release.get("tag_name") != tag:
        continue
    rid = release.get("id")
    if isinstance(rid, int) and not isinstance(rid, bool) and rid > 0:
        matches.append(release)
if not matches:
    raise SystemExit(2)
matches.sort(key=lambda r: (bool(r.get("draft")), -int(r.get("id") or 0)))
print(matches[0]["id"])
PY
) || rc=$?
  if [ "$rc" -eq 2 ]; then
    return 1
  fi
  if [ "$rc" -eq 0 ] && [[ $rel_id =~ ^[1-9][0-9]*$ ]]; then
    printf '%s\n' "$rel_id"
    return 0
  fi
  return 3
}

find_existing_release_id() {
  local repo=$1 tag=$2 attempt rc rel_id
  FOUND_RELEASE_ID=""
  for ((attempt = 1; attempt <= FIND_ATTEMPTS; attempt++)); do
    rc=0
    rel_id=$(list_release_id "$repo" "$tag") || rc=$?
    if [ "$rc" -eq 0 ]; then
      FOUND_RELEASE_ID=$rel_id
      return 0
    fi
    [ "$rc" -eq 1 ] || die "failed to list releases for $tag"
    if [ "$attempt" -lt $FIND_ATTEMPTS ]; then sleep "$POLL_DELAY"; fi
  done
  return 1
}

read_release_by_id() {
  local repo=$1 id=$2 out=$3 tag=$4 tmp="$out.tmp" rc=0
  rm -f -- "$tmp"
  if ! gh api "repos/$repo/releases/$id" >"$tmp" 2>/dev/null; then
    rm -f -- "$tmp"
    return 1
  fi
  python3 - "$tmp" "$tag" "$id" >/dev/null 2>&1 <<'PY' || rc=$?
import json
import sys

path, tag, rel_id = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    release = json.load(f)
if not isinstance(release, dict):
    raise SystemExit("release response is not an object")
if release.get("tag_name") != tag or release.get("id") != int(rel_id):
    raise SystemExit("release response does not match exact tag/id")
PY
  if [ "$rc" -ne 0 ]; then
    rm -f -- "$tmp"
    return 1
  fi
  mv -f -- "$tmp" "$out"
}

wait_release_by_id() {
  local repo=$1 id=$2 tag=$3 out=$4 attempt
  for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
    if read_release_by_id "$repo" "$id" "$out" "$tag"; then
      return 0
    fi
    if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then sleep "$POLL_DELAY"; fi
  done
  return 1
}

created_release_id() {
  python3 - "$1" "$2" <<'PY'
import json
import sys

path, tag = sys.argv[1:]
try:
    with open(path, encoding="utf-8") as f:
        release = json.load(f)
except Exception as err:
    raise SystemExit(f"invalid create response: {err}")
if not isinstance(release, dict):
    raise SystemExit("create response is not an object")
rid = release.get("id")
if not isinstance(rid, int) or isinstance(rid, bool) or rid <= 0:
    raise SystemExit("create response has invalid release id")
if release.get("tag_name") != tag:
    raise SystemExit(f"create response tag mismatch: {release.get('tag_name')!r}")
if release.get("draft") is not True:
    raise SystemExit("newly created release is not a draft")
print(rid)
PY
}

release_is_published() {
  python3 - "$1" <<'PY'
import json
import sys

try:
    with open(sys.argv[1], encoding="utf-8") as f:
        release = json.load(f)
except Exception:
    raise SystemExit(2)
if not isinstance(release, dict):
    raise SystemExit(2)
raise SystemExit(0 if release.get("draft") is False else 1)
PY
}

upload_release_assets() {
  local repo=$1 tag=$2 attempt
  shift 2
  for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
    if gh release upload "$tag" "$@" --repo "$repo" --clobber; then
      return 0
    fi
    if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then
      echo "ci-release: release $tag is not ready for upload; retrying" >&2
      sleep "$POLL_DELAY"
    fi
  done
  return 1
}

wait_assets_ready() {
  local repo=$1 id=$2 tag=$3 out=$4 dir=$5 attempt
  shift 5
  for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
    if read_release_by_id "$repo" "$id" "$out" "$tag" &&
       assets_match "$out" "$dir" "$@" 2>/dev/null; then
      return 0
    fi
    if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then sleep "$POLL_DELAY"; fi
  done
  return 1
}

wait_published_release() {
  local repo=$1 id=$2 tag=$3 out=$4 dir=$5 attempt
  shift 5
  for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
    if read_release_by_id "$repo" "$id" "$out" "$tag" &&
       release_is_published "$out" &&
       assets_match "$out" "$dir" "$@" 2>/dev/null; then
      return 0
    fi
    if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then sleep "$POLL_DELAY"; fi
  done
  return 1
}

wait_latest() {
  local repo=$1 tag=$2 attempt latest=""
  for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
    latest=""
    if latest=$(gh api "repos/$repo/releases/latest" --jq .tag_name 2>/dev/null) &&
       [ "$latest" = "$tag" ]; then
      return 0
    fi
    if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then sleep "$POLL_DELAY"; fi
  done
  echo "ci-release: release $tag is not marked latest${latest:+ (latest=$latest)}" >&2
  return 1
}

cmd_publish() {
  [ $# -eq 4 ] || usage
  local tag=$1 sha=$2 branch=$3 dir=$4
  validate_repo
  local repo=$GITHUB_REPOSITORY
  [[ $tag =~ $TAG_RE ]] || die "invalid client release tag: $tag"
  if [ -n "${GITHUB_RUN_NUMBER:-}" ]; then
    set_client_version "$GITHUB_RUN_NUMBER"
    [ "$tag" = "$PROTOM_RELEASE_TAG" ] ||
      die "tag $tag does not match GITHUB_RUN_NUMBER=$GITHUB_RUN_NUMBER (expected $PROTOM_RELEASE_TAG)"
  fi
  [[ $sha =~ ^[0-9a-f]{40}$ ]] || die "invalid commit SHA: $sha"
  [ -n "${GH_TOKEN:-}" ] || die "GH_TOKEN is required in the publish job"
  command -v gh >/dev/null 2>&1 || die "gh CLI is required"
  verify_release "$dir"

  TMP_DIR=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/protom-client-release.XXXXXX")
  local release_json="$TMP_DIR/release.json"
  local create_json="$TMP_DIR/create.json"
  local notes="$TMP_DIR/notes.md"
  local files=() name
  while IFS= read -r name; do
    [ -n "$name" ] || continue
    if [ "$name" = "$MANIFEST" ]; then continue; fi
    files+=("$name")
  done < <(find "$dir" -maxdepth 1 -type f -printf '%f\n' | LC_ALL=C sort)
  files+=("$MANIFEST")
  local upload_paths=() path
  for path in "${files[@]}"; do upload_paths+=("$dir/$path"); done

  local tip
  tip=$(branch_tip "$repo" "$branch")
  if [ "$tip" != "$sha" ]; then
    echo "ci-release: stale build $sha ($branch is at $tip); skipping publication" >&2
    return 0
  fi

  local remote_commit="" attempt create_ok=false tag_ok=false
  if remote_commit=$(tag_commit "$repo" "$tag") && [ -n "$remote_commit" ]; then
    [[ $remote_commit =~ ^[0-9a-f]{40}$ ]] ||
      die "invalid commit SHA for tag $tag: $remote_commit"
    [ "$remote_commit" = "$sha" ] ||
      die "tag $tag points to $remote_commit, expected $sha; refusing to move it"
  else
    echo "Creating tag $tag at $sha"
    if gh api --method POST "repos/$repo/git/refs" \
        -f "ref=refs/tags/$tag" -f "sha=$sha" >/dev/null; then
      create_ok=true
    fi
    for ((attempt = 1; attempt <= POLL_ATTEMPTS; attempt++)); do
      remote_commit=""
      if remote_commit=$(tag_commit "$repo" "$tag") && [ -n "$remote_commit" ]; then
        [[ $remote_commit =~ ^[0-9a-f]{40}$ ]] ||
          die "invalid commit SHA for tag $tag: $remote_commit"
        [ "$remote_commit" = "$sha" ] ||
          die "tag $tag points to $remote_commit, expected $sha; refusing to move it"
        tag_ok=true
        break
      fi
      if [ "$attempt" -lt "$POLL_ATTEMPTS" ]; then sleep "$POLL_DELAY"; fi
    done
    if [ "$tag_ok" != true ]; then
      if [ "$create_ok" = true ]; then
        die "failed to verify tag $tag at $sha"
      fi
      die "failed to create tag $tag at $sha"
    fi
  fi

  local rel_id=""
  if find_existing_release_id "$repo" "$tag"; then
    rel_id=$FOUND_RELEASE_ID
  else
    {
      echo "Release $tag"
      echo
      echo "- Commit: \`$sha\`"
      echo "- Branch: \`$branch\`"
      if [ -n "${GITHUB_RUN_NUMBER:-}" ]; then
        echo "- Android: versionName \`$PROTOM_VERSION_NAME\`, versionCode \`$PROTOM_VERSION_CODE\`"
      fi
      echo "- Workflow: ${GITHUB_SERVER_URL:-https://github.com}/${repo}/actions/runs/${GITHUB_RUN_ID:-unknown}"
      echo
      echo "Recommended downloads:"
      echo '- Windows amd64 GUI: `protom-gui.exe` — standalone executable (optional `wintun.dll` beside it for TUN mode; local/system proxy need no extra files or admin rights).'
      echo '- Windows bundle: `protom-desktop-win-amd64.zip` — `protom-gui.exe`, `protom-desktop.exe`, example config, icon, license and Wintun notes; also used by in-app auto-update.'
      echo '- Linux amd64 GUI + CLI: `protom-desktop-linux-amd64.tar.gz` — run `./install.sh` inside (no root) to install `protom-gui`, `protom-desktop`, launcher and SVG icon.'
      echo '- Android arm64: `protom-android-arm64-release.apk` — signed release APK for Android 8.0+ (arm64-v8a).'
      echo
      echo "Other files:"
      echo '- `protom-client-*.tar.gz` / `protom-client-*.zip` — minimal static console SOCKS5/HTTP client for Linux/Windows and Android Termux.'
      echo '- `protom-android-arm64.aar` — Go mobile SDK bridge for embedding into custom Android apps.'
      echo "- \`$MANIFEST\` — SHA-256 checksums for every release file; verify with \`sha256sum -c $MANIFEST\`."
    } >"$notes"
    echo "Creating draft release $tag"
    if gh api --method POST "repos/$repo/releases" \
        -f "tag_name=$tag" \
        -f "target_commitish=$sha" \
        -F "draft=true" \
        -f "name=protoM client $tag" \
        -F "body=@$notes" >"$create_json"; then
      rel_id=$(created_release_id "$create_json" "$tag") ||
        die "failed to verify newly created draft release $tag"
    else
      # A concurrent run may have created the release first; adopt it if visible.
      if find_existing_release_id "$repo" "$tag"; then
        rel_id=$FOUND_RELEASE_ID
      else
        die "failed to create draft release $tag"
      fi
    fi
    [[ $rel_id =~ ^[1-9][0-9]*$ ]] || die "invalid release id for $tag: $rel_id"
  fi
  wait_release_by_id "$repo" "$rel_id" "$tag" "$release_json" ||
    die "failed to read release $rel_id for $tag"

  if assets_match "$release_json" "$dir" "${files[@]}" 2>/dev/null; then
    echo "Release assets already match for $tag"
  else
    if release_is_published "$release_json"; then
      die "published release $tag (id $rel_id) does not match local assets; refusing to modify it"
    fi
    echo "Uploading ${#files[@]} assets for $tag"
    upload_release_assets "$repo" "$tag" "${upload_paths[@]}" ||
      die "failed to upload assets for $tag"
    wait_assets_ready "$repo" "$rel_id" "$tag" "$release_json" "$dir" "${files[@]}" ||
      die "uploaded assets do not match local files for $tag"
  fi

  tip=$(branch_tip "$repo" "$branch")
  if [ "$tip" != "$sha" ]; then
    echo "ci-release: build $sha became stale ($branch is at $tip); leaving draft unpublished" >&2
    return 0
  fi

  if release_is_published "$release_json"; then
    echo "Release $tag is already published"
  else
    gh api --method PATCH "repos/$repo/releases/$rel_id" \
      -F draft=false -f make_latest=true >/dev/null ||
      die "failed to publish release $tag (id $rel_id)"
    wait_published_release "$repo" "$rel_id" "$tag" "$release_json" "$dir" "${files[@]}" ||
      die "release $tag did not become published with matching assets"
  fi
  wait_latest "$repo" "$tag" || die "failed to verify latest release"
  echo "Published $tag at $sha (latest)"
}

cmd=${1:-}
[ $# -gt 0 ] || usage
shift
case "$cmd" in
  version) cmd_version "$@" ;;
  collect) cmd_collect "$@" ;;
  stage) cmd_stage "$@" ;;
  verify-release) [ $# -eq 1 ] || usage; verify_release "$1" ;;
  branch-tip) cmd_branch_tip "$@" ;;
  publish) cmd_publish "$@" ;;
  *) usage ;;
esac
