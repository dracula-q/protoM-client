#!/bin/bash
# CI Android helpers. Gradle never receives signing secrets: build-unsigned
# runs before signing, and sign is an isolated step that aligns, signs with
# apksigner and verifies the release APK.
#
#   bash scripts/ci-android.sh build-unsigned <out-unsigned.apk>
#   bash scripts/ci-android.sh sign <unsigned.apk> <signed.apk>
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
# shellcheck source=scripts/versions.env
source "$ROOT/scripts/versions.env"

TMP_DIR=""
cleanup_tmp() {
  if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
    rm -rf -- "$TMP_DIR"
  fi
  TMP_DIR=""
}
trap cleanup_tmp EXIT
trap 'cleanup_tmp; exit 130' INT TERM HUP

die() { echo "ci-android: $*" >&2; exit 1; }
usage() {
  echo "usage: ci-android.sh build-unsigned <out.apk> | sign <unsigned.apk> <signed.apk>" >&2
  exit 2
}

ensure_java() {
  local fallback="${PROTOM_TOOLCHAIN_DIR:-$HOME/.local/share/protom-toolchain}/jdk21"
  if [ -z "${JAVA_HOME:-}" ] || [ ! -x "$JAVA_HOME/bin/java" ]; then
    if [ -x "$fallback/bin/java" ]; then
      export JAVA_HOME="$fallback"
    fi
  fi
  if [ -n "${JAVA_HOME:-}" ] && [ -x "$JAVA_HOME/bin/java" ]; then
    export PATH="$JAVA_HOME/bin:$PATH"
  fi
  command -v java >/dev/null 2>&1 || die "JDK 21 not found (set JAVA_HOME)"
  if ! java -version 2>&1 | head -n 3 | grep -Eq 'version "21([."]|$)'; then
    die "JDK 21 is required"
  fi
}

find_sdk() {
  local d
  local candidates=()
  [ -n "${ANDROID_HOME:-}" ] && candidates+=("$ANDROID_HOME")
  [ -n "${ANDROID_SDK_ROOT:-}" ] && candidates+=("$ANDROID_SDK_ROOT")
  candidates+=(
    "${PROTOM_TOOLCHAIN_DIR:-$HOME/.local/share/protom-toolchain}/android-sdk"
    "$HOME/Android/Sdk"
    "/usr/local/lib/android/sdk"
  )
  for d in "${candidates[@]}"; do
    if [ -d "$d" ]; then
      (cd "$d" && pwd -P)
      return 0
    fi
  done
  return 1
}

build_unsigned() {
  local out=$1
  [ -n "${PROTOM_VERSION_CODE:-}" ] || die "PROTOM_VERSION_CODE is required"
  [ -n "${PROTOM_VERSION_NAME:-}" ] || die "PROTOM_VERSION_NAME is required"
  [[ $PROTOM_VERSION_CODE =~ ^[1-9][0-9]*$ ]] ||
    die "invalid PROTOM_VERSION_CODE: $PROTOM_VERSION_CODE"
  [[ $PROTOM_VERSION_NAME =~ ^[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$ ]] ||
    die "invalid PROTOM_VERSION_NAME: $PROTOM_VERSION_NAME"

  local var
  while IFS= read -r var; do
    [ -n "$var" ] || continue
    case "$var" in
      ANDROID_KEYSTORE_*|ANDROID_KEY_*)
        if [ -n "${!var:-}" ]; then
          die "refusing to run Gradle with signing variable present: $var"
        fi
        ;;
    esac
  done < <(compgen -e || true)

  [ -f "$ROOT/android/gradlew" ] || die "android/gradlew is missing"
  [ -s "$ROOT/android/app/libs/protom.aar" ] ||
    die "android/app/libs/protom.aar is missing; run build-clients first"

  export PROTOM_VERSION_CODE PROTOM_VERSION_NAME
  echo "ci-android: Gradle assembleRelease versionName=$PROTOM_VERSION_NAME versionCode=$PROTOM_VERSION_CODE"
  (cd "$ROOT" && bash android/gradlew -p android :app:assembleRelease --no-daemon --console=plain)

  local unsigned="$ROOT/android/app/build/outputs/apk/release/app-release-unsigned.apk"
  [ -s "$unsigned" ] ||
    die "Gradle did not produce the unsigned release APK at $unsigned"
  mkdir -p "$(dirname "$out")"
  cp -- "$unsigned" "$out"
  [ -s "$out" ] || die "failed to copy unsigned release APK"
  echo "ci-android: unsigned release APK written to $out"
}

sign_apk() {
  local input=$1 output=$2
  [ -s "$input" ] || die "unsigned APK not found: $input"
  [ -n "${ANDROID_KEYSTORE_BASE64:-}" ] || die "ANDROID_KEYSTORE_BASE64 is required"
  [ -n "${ANDROID_KEYSTORE_PASSWORD:-}" ] || die "ANDROID_KEYSTORE_PASSWORD is required"
  ensure_java
  local sdk
  sdk=$(find_sdk) || die "Android SDK not found (set ANDROID_HOME)"
  local zipalign_bin="$sdk/build-tools/$ANDROID_BUILD_TOOLS/zipalign"
  local apksigner_bin="$sdk/build-tools/$ANDROID_BUILD_TOOLS/apksigner"
  [ -x "$zipalign_bin" ] || die "zipalign $ANDROID_BUILD_TOOLS not found"
  [ -f "$apksigner_bin" ] || die "apksigner $ANDROID_BUILD_TOOLS not found"

  local temp_root
  temp_root=$(cd "${RUNNER_TEMP:-${TMPDIR:-/tmp}}" && pwd -P)
  local old_umask
  old_umask=$(umask)
  umask 077
  TMP_DIR=$(mktemp -d "$temp_root/protom-sign.XXXXXX")
  umask "$old_umask"
  local keystore="$TMP_DIR/release.p12"
  local aligned="$TMP_DIR/aligned.apk"
  local signed="$TMP_DIR/signed.apk"

  printf '%s' "$ANDROID_KEYSTORE_BASE64" | tr -d '\r\n' | base64 --decode >"$keystore" ||
    die "failed to decode ANDROID_KEYSTORE_BASE64"
  chmod 600 "$keystore"
  [ -s "$keystore" ] || die "decoded keystore is empty"

  "$zipalign_bin" -P 16 -f 4 "$input" "$aligned"
  bash "$apksigner_bin" sign \
    --ks "$keystore" \
    --ks-type PKCS12 \
    --ks-key-alias protom \
    --ks-pass env:ANDROID_KEYSTORE_PASSWORD \
    --key-pass env:ANDROID_KEYSTORE_PASSWORD \
    --v4-signing-enabled false \
    --out "$signed" \
    "$aligned"
  bash "$apksigner_bin" verify --verbose "$signed"
  "$zipalign_bin" -c -P 16 4 "$signed"

  python3 - "$signed" <<'PY'
import sys
import zipfile

with zipfile.ZipFile(sys.argv[1]) as z:
    names = z.namelist()
if "lib/arm64-v8a/libgojni.so" not in names:
    raise SystemExit("signed APK is missing lib/arm64-v8a/libgojni.so")
other_abis = sorted({
    name.split("/")[1]
    for name in names
    if name.startswith("lib/") and not name.startswith("lib/arm64-v8a/")
})
if other_abis:
    raise SystemExit(f"signed APK contains unexpected ABIs: {other_abis}")
mascot_assets = sorted(n for n in names if n == "assets/mascot" or n.startswith("assets/mascot/"))
if mascot_assets:
    raise SystemExit(f"signed APK must not contain mascot assets: {mascot_assets[:5]}")
print("ci-android: verified arm64-v8a native library in signed release APK; no mascot assets")
PY

  mkdir -p "$(dirname "$output")"
  install -m 0644 "$signed" "$output"
  [ -s "$output" ] || die "failed to write signed APK"
  echo "ci-android: signed release APK written to $output"
}

[ $# -gt 0 ] || usage
case "$1" in
  build-unsigned) [ $# -eq 2 ] || usage; build_unsigned "$2" ;;
  sign) [ $# -eq 3 ] || usage; sign_apk "$2" "$3" ;;
  *) usage ;;
esac
