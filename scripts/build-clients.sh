#!/bin/bash
# Builds protoM client release artifacts for Linux amd64, Windows amd64, and
# Android arm64-v8a without overwriting existing CLI release archives in dist/.
#
#   bash scripts/build-clients.sh [output-dir]
#
# Outputs: protom-desktop-linux-amd64.tar.gz, protom-desktop-win-amd64.zip,
# standalone protom-gui.exe (Windows amd64 GUI), and (when Android toolchain is
# available) protom-android-arm64.aar and protom-android-arm64-debug.apk.
# Reads pinned toolchain versions from scripts/versions.env.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

# shellcheck source=scripts/versions.env
source "$ROOT/scripts/versions.env"

OUT="${1:-$ROOT/dist/clients}"
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/protom-client-build.XXXXXXXX")
trap 'rm -rf -- "$WORK"' EXIT

APP_VERSION="${PROTOM_VERSION_NAME:-dev}"
if [[ ! $APP_VERSION =~ ^[0-9A-Za-z][0-9A-Za-z.+-]*$ ]]; then
  echo "Invalid PROTOM_VERSION_NAME: $APP_VERSION" >&2
  exit 1
fi
APP_VERSION_LD="-X github.com/dracula-q/protoM-client/internal/appversion.Version=$APP_VERSION"

echo "== protoM client build (version=$APP_VERSION, minSdk=$ANDROID_MIN_SDK, mobile=$MOBILE_VERSION) =="

# Android adaptive-icon vectors are tracked XML generated from brand/protom-signal.svg.
python3 "$ROOT/scripts/generate-icons.py" android --check

# ---- 1. Linux amd64 (protom-desktop CGO_ENABLED=0 + protom-gui Gio EGL) ----
echo "[1/3] Building Linux amd64 desktop artifacts..."
LSTAGE="$WORK/protom-desktop-linux-amd64"
mkdir -p "$LSTAGE/share/applications" "$LSTAGE/share/icons/hicolor/scalable/apps"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid= $APP_VERSION_LD" \
  -o "$LSTAGE/protom-desktop" ./cmd/protom-desktop
LINUX_HELPER_SHA256=$(sha256sum -- "$LSTAGE/protom-desktop" | cut -d" " -f1)

GUI_LINUX_TAGS=""
if [ ! -f /usr/include/vulkan/vulkan.h ]; then
  GUI_LINUX_TAGS="-tags novulkan"
fi
# shellcheck disable=SC2086
CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build $GUI_LINUX_TAGS -trimpath \
  -ldflags="-s -w -buildid= $APP_VERSION_LD -X gioui.org/app.ID=dev.protom.client -X github.com/dracula-q/protoM-client/internal/desktopshared.bundledHelperSHA256=$LINUX_HELPER_SHA256" \
  -o "$LSTAGE/protom-gui" ./cmd/protom-gui

# Linux launcher identity: AppID = StartupWMClass = desktop file basename;
# the installed hicolor SVG is a verbatim copy of the vector master.
cp brand/protom-signal.svg "$LSTAGE/share/icons/hicolor/scalable/apps/dev.protom.client.svg"
cp brand/dev.protom.client.desktop "$LSTAGE/share/applications/dev.protom.client.desktop"
install -m 0755 scripts/install-linux.sh "$LSTAGE/install.sh"
cmp -s brand/protom-signal.svg "$LSTAGE/share/icons/hicolor/scalable/apps/dev.protom.client.svg"

cp configs/client.example.json LICENSE THIRD_PARTY_LICENSES.md "$LSTAGE/"
tar -C "$WORK" --owner=0 --group=0 --numeric-owner \
  -czf "$OUT/protom-desktop-linux-amd64.tar.gz" protom-desktop-linux-amd64
rm -rf "$LSTAGE"

# ---- 2. Windows amd64 (CGO_ENABLED=0 protom-desktop.exe + protom-gui.exe) ----
echo "[2/3] Building Windows amd64 desktop artifacts..."
WSTAGE="$WORK/protom-desktop-win-amd64"
mkdir -p "$WSTAGE"
WICONS="$WORK/windows-icons"
mkdir -p "$WICONS"
# Deterministically generate the multi-size ICO and Win64 .rsrc COFF objects
# from the tracked SVG master. Tracked syso files cover plain `go build`; the
# overlay below guarantees release builds embed icons freshly generated from
# brand/protom-signal.svg without modifying the working tree.
python3 "$ROOT/scripts/generate-icons.py" windows \
  --syso "$WICONS/rsrc_windows_amd64.syso" \
  --ico "$WICONS/protom.ico"
python3 - "$ROOT" "$WICONS/rsrc_windows_amd64.syso" "$WORK/windows-overlay.json" <<'PY'
import json, os, sys
root, syso, out = sys.argv[1:4]
repl = {
    os.path.join(root, "cmd", pkg, "rsrc_windows_amd64.syso"): syso
    for pkg in ("protom-gui", "protom-desktop")
}
with open(out, "w", encoding="utf-8") as f:
    json.dump({"Replace": repl}, f, sort_keys=True)
PY
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -overlay "$WORK/windows-overlay.json" \
  -trimpath -ldflags="-s -w -buildid= $APP_VERSION_LD" \
  -o "$WSTAGE/protom-desktop.exe" ./cmd/protom-desktop
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -overlay "$WORK/windows-overlay.json" \
  -trimpath -ldflags="-s -w -buildid= $APP_VERSION_LD -H=windowsgui -X gioui.org/app.ID=dev.protom.client" \
  -o "$WSTAGE/protom-gui.exe" ./cmd/protom-gui
python3 "$ROOT/scripts/generate-icons.py" verify-pe \
  "$WSTAGE/protom-gui.exe" "$WSTAGE/protom-desktop.exe"
cp "$WICONS/protom.ico" "$WSTAGE/protom.ico"

cp configs/client.example.json LICENSE THIRD_PARTY_LICENSES.md "$WSTAGE/"
cat > "$WSTAGE/WINTUN_INSTALL.txt" <<'EOF'
Windows TUN Mode (Wintun)
=========================
To use TUN mode on Windows amd64:
1. Download the official Wintun release from https://www.wintun.net/ (GPL-2.0, WireGuard LLC).
2. Extract wintun/bin/amd64/wintun.dll into the same folder as protom-desktop.exe / protom-gui.exe
   (or pass its full trusted path via -wintun-dll).
3. Run TUN mode from an elevated (Administrator) session or via the local helper service.
Local SOCKS5/HTTP proxy and Windows System Proxy modes work from a standard non-admin user account without Wintun.
EOF

(cd "$WORK" && python3 -m zipfile -c "$OUT/protom-desktop-win-amd64.zip" protom-desktop-win-amd64)
# Standalone Windows GUI binary for users. The name deliberately has no
# win/amd64 tokens so the in-app updater keeps selecting the versioned desktop
# zip (whose entry protom-gui.exe matches this executable for self-update).
cp -- "$WSTAGE/protom-gui.exe" "$OUT/protom-gui.exe"
chmod 0644 "$OUT/protom-gui.exe"
rm -rf "$WSTAGE"
# Only advertise files built by this invocation, even if OUT was reused.
artifacts=(protom-desktop-linux-amd64.tar.gz protom-desktop-win-amd64.zip protom-gui.exe)

# ---- 3. Android arm64-v8a (16 KB ELF aligned AAR + debug APK) ----
echo "[3/3] Building Android arm64-v8a AAR and debug APK..."
TOOLCHAIN_DIR="${PROTOM_TOOLCHAIN_DIR:-$HOME/.local/share/protom-toolchain}"
export JAVA_HOME="${JAVA_HOME:-$TOOLCHAIN_DIR/jdk21}"
export ANDROID_HOME="${ANDROID_HOME:-$TOOLCHAIN_DIR/android-sdk}"
export ANDROID_NDK_HOME="${ANDROID_NDK_HOME:-$ANDROID_HOME/ndk/$ANDROID_NDK_VERSION}"
export PATH="$TOOLCHAIN_DIR/gobin:$JAVA_HOME/bin:$ANDROID_HOME/build-tools/$ANDROID_BUILD_TOOLS:$ANDROID_HOME/platform-tools:$PATH"

if command -v gomobile >/dev/null 2>&1 && [ -d "$ANDROID_NDK_HOME" ] && [ -x "$JAVA_HOME/bin/java" ]; then
  mkdir -p "$ROOT/android/app/libs"
  CGO_LDFLAGS="-Wl,-z,max-page-size=16384" gomobile bind \
    -target=android/arm64 \
    -androidapi "$ANDROID_MIN_SDK" \
    -ldflags="-s -w -extldflags=-Wl,-z,max-page-size=16384" \
    -o "$ROOT/android/app/libs/protom.aar" ./mobile
  cp "$ROOT/android/app/libs/protom.aar" "$OUT/protom-android-arm64.aar"

  # Verify 16 KB ELF LOAD alignment on libgojni.so
  python3 - "$OUT/protom-android-arm64.aar" <<'PY'
import sys, zipfile, subprocess, tempfile, os
with zipfile.ZipFile(sys.argv[1]) as z:
    data = z.read("jni/arm64-v8a/libgojni.so")
with tempfile.NamedTemporaryFile(delete=False) as f:
    f.write(data)
    p = f.name
try:
    out = subprocess.check_output(["readelf", "-lW", p], text=True)
finally:
    os.unlink(p)
loads = [l for l in out.splitlines() if "LOAD" in l]
assert loads, "no LOAD segments found"
for l in loads:
    align = int(l.split()[-1], 16)
    assert align >= 0x4000, f"segment not 16 KB aligned: {l}"
print(f"Verified 16 KB ELF alignment ({len(loads)} LOAD segments >= 0x4000)")
PY

  (cd "$ROOT/android" && ./gradlew :app:testDebugUnitTest :app:lintDebug :app:assembleDebug)
  cp "$ROOT/android/app/build/outputs/apk/debug/app-debug.apk" "$OUT/protom-android-arm64-debug.apk"

  # Android packaging must not depend on or ship mascot assets (desktop-only).
  python3 - "$OUT/protom-android-arm64-debug.apk" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as z:
    banned = sorted(n for n in z.namelist() if n == "assets/mascot" or n.startswith("assets/mascot/"))
if banned:
    raise SystemExit("Android APK must not contain mascot assets: " + ", ".join(banned[:5]))
print("Verified Android APK contains no assets/mascot/")
PY

  if command -v zipalign >/dev/null 2>&1; then
    zipalign -c -P 16 4 "$OUT/protom-android-arm64-debug.apk"
    echo "Verified 16 KB zipalign on protom-android-arm64-debug.apk"
  fi
  artifacts+=(protom-android-arm64.aar protom-android-arm64-debug.apk)
else
  echo "SKIP: Android SDK/NDK/gomobile not found (set JAVA_HOME, ANDROID_HOME, ANDROID_NDK_HOME)" >&2
fi

(cd "$OUT" && sha256sum -- "${artifacts[@]}" > SHA256SUMS)
echo "== Build complete: $OUT/SHA256SUMS =="
cat "$OUT/SHA256SUMS"
