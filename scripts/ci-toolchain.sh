#!/bin/bash
# CI toolchain setup/validation for protoM clients.
#
#   bash scripts/ci-toolchain.sh check        # local, no network, no changes
#   bash scripts/ci-toolchain.sh install      # build job: apt + SDK/NDK + gomobile
#   bash scripts/ci-toolchain.sh sign-tools   # publish job: Android build-tools only
#
# Versions come from scripts/versions.env.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"
# shellcheck source=scripts/versions.env
source "$ROOT/scripts/versions.env"

MODE=${1:-}
case "$MODE" in
  check|install|sign-tools) ;;
  *) echo "usage: ci-toolchain.sh check | install | sign-tools" >&2; exit 2 ;;
esac

die() { echo "ci-toolchain: $*" >&2; exit 1; }

for var in ANDROID_MIN_SDK ANDROID_COMPILE_SDK ANDROID_TARGET_SDK ANDROID_BUILD_TOOLS ANDROID_NDK_VERSION GRADLE_VERSION MOBILE_VERSION; do
  [ -n "${!var:-}" ] || die "scripts/versions.env is missing $var"
done
grep -q "gradle-$GRADLE_VERSION-bin.zip" "$ROOT/android/gradle/wrapper/gradle-wrapper.properties" ||
  die "Gradle wrapper does not match GRADLE_VERSION=$GRADLE_VERSION from scripts/versions.env"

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
    die "JDK 21 is required, found: $(java -version 2>&1 | head -n 1)"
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

find_sdkmanager() {
  local sdk=$1 p
  if command -v sdkmanager >/dev/null 2>&1; then
    command -v sdkmanager
    return 0
  fi
  for p in "$sdk/cmdline-tools/latest/bin/sdkmanager" "$sdk"/cmdline-tools/*/bin/sdkmanager "$sdk/tools/bin/sdkmanager"; do
    if [ -f "$p" ] && [ -x "$p" ]; then
      printf '%s\n' "$p"
      return 0
    fi
  done
  return 1
}

install_system_deps() {
  command -v apt-get >/dev/null 2>&1 || die "apt-get is required in install mode"
  local apt_cmd
  if [ "$(id -u)" -eq 0 ]; then
    apt_cmd=(apt-get)
  elif command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
    apt_cmd=(sudo -n apt-get)
  else
    die "root or passwordless sudo is required for apt-get"
  fi
  env DEBIAN_FRONTEND=noninteractive "${apt_cmd[@]}" update -qq

  local packages=(
    build-essential pkg-config gcc g++ make
    python3 ca-certificates curl git tar gzip xz-utils zip unzip file
    libwayland-dev libxkbcommon-dev libxkbcommon-x11-dev
    libx11-dev libx11-xcb-dev libxcb1-dev libxcb-randr0-dev libxcb-shm0-dev
    libxcb-xfixes0-dev libxcb-xinput-dev libxcb-keysyms1-dev libxcb-xkb-dev
    libxcursor-dev libxrandr-dev libxinerama-dev libxi-dev libxxf86vm-dev
    libxfixes-dev libgl1-mesa-dev libvulkan-dev
    binutils-mingw-w64-x86-64
    librsvg2-bin imagemagick
  )
  if apt-cache show libegl1-mesa-dev >/dev/null 2>&1; then
    packages+=(libegl1-mesa-dev)
  else
    packages+=(libegl-dev)
  fi
  if apt-cache show libgles2-mesa-dev >/dev/null 2>&1; then
    packages+=(libgles2-mesa-dev)
  else
    packages+=(libgles-dev)
  fi

  local missing=() p
  for p in "${packages[@]}"; do
    if ! dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -qx 'install ok installed'; then
      missing+=("$p")
    fi
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    env DEBIAN_FRONTEND=noninteractive "${apt_cmd[@]}" install -y --no-install-recommends "${missing[@]}"
  fi
}

check_system_deps() {
  local cmd
  for cmd in python3 pkg-config gcc convert rsvg-convert x86_64-w64-mingw32-windres; do
    command -v "$cmd" >/dev/null 2>&1 || die "missing system tool: $cmd"
  done
  local header
  for header in \
    /usr/include/EGL/egl.h \
    /usr/include/GLES2/gl2.h \
    /usr/include/X11/Xlib.h \
    /usr/include/X11/Xlib-xcb.h \
    /usr/include/X11/Xcursor/Xcursor.h \
    /usr/include/X11/extensions/Xfixes.h \
    /usr/include/wayland-client.h \
    /usr/include/wayland-cursor.h \
    /usr/include/wayland-egl.h \
    /usr/include/xkbcommon/xkbcommon.h \
    /usr/include/xkbcommon/xkbcommon-x11.h \
    /usr/include/vulkan/vulkan.h; do
    [ -f "$header" ] || die "missing development header: $header"
  done
}

ensure_android_packages() {
  local sdk=$1
  local missing=()
  if [ "$MODE" = install ]; then
    [ -f "$sdk/platforms/android-$ANDROID_COMPILE_SDK/android.jar" ] ||
      missing+=("platforms;android-$ANDROID_COMPILE_SDK")
    [ -x "$sdk/platform-tools/adb" ] || missing+=("platform-tools")
    [ -d "$sdk/ndk/$ANDROID_NDK_VERSION" ] || missing+=("ndk;$ANDROID_NDK_VERSION")
  fi
  if [ ! -x "$sdk/build-tools/$ANDROID_BUILD_TOOLS/zipalign" ] ||
    [ ! -f "$sdk/build-tools/$ANDROID_BUILD_TOOLS/apksigner" ]; then
    missing+=("build-tools;$ANDROID_BUILD_TOOLS")
  fi
  if [ "${#missing[@]}" -gt 0 ]; then
    if [ "$MODE" = check ]; then
      die "missing Android SDK packages: ${missing[*]}"
    fi
    local sdkmanager
    sdkmanager=$(find_sdkmanager "$sdk") ||
      die "sdkmanager not found under $sdk (GitHub runner Android SDK cmdline-tools is required)"
    yes | bash "$sdkmanager" --sdk_root="$sdk" --licenses >/dev/null 2>&1 || true
    bash "$sdkmanager" --sdk_root="$sdk" "${missing[@]}"
  fi
  if [ "$MODE" = install ]; then
    [ -f "$sdk/platforms/android-$ANDROID_COMPILE_SDK/android.jar" ] ||
      die "Android platform android-$ANDROID_COMPILE_SDK is missing after install"
    [ -x "$sdk/platform-tools/adb" ] || die "Android platform-tools are missing after install"
    [ -d "$sdk/ndk/$ANDROID_NDK_VERSION" ] || die "Android NDK $ANDROID_NDK_VERSION is missing after install"
  fi
  [ -x "$sdk/build-tools/$ANDROID_BUILD_TOOLS/zipalign" ] ||
    die "zipalign $ANDROID_BUILD_TOOLS is missing"
  [ -f "$sdk/build-tools/$ANDROID_BUILD_TOOLS/apksigner" ] ||
    die "apksigner $ANDROID_BUILD_TOOLS is missing"
}

ensure_java

SDK=$(find_sdk) || die "Android SDK not found (set ANDROID_HOME)"

if [ "$MODE" = install ]; then
  install_system_deps
  check_system_deps
elif [ "$MODE" = check ]; then
  check_system_deps
fi

ensure_android_packages "$SDK"

TOOLCHAIN_DIR="${PROTOM_TOOLCHAIN_DIR:-$HOME/.local/share/protom-toolchain}"
if [ "$MODE" != sign-tools ]; then
  if [ "$MODE" = install ]; then
    mkdir -p "$TOOLCHAIN_DIR/gobin"
    GOBIN="$TOOLCHAIN_DIR/gobin" GOWORK=off go install "golang.org/x/mobile/cmd/gomobile@$MOBILE_VERSION"
    GOBIN="$TOOLCHAIN_DIR/gobin" GOWORK=off go install "golang.org/x/mobile/cmd/gobind@$MOBILE_VERSION"
  fi
  for local_bin in gomobile gobind; do
    [ -x "$TOOLCHAIN_DIR/gobin/$local_bin" ] ||
      die "missing $local_bin in $TOOLCHAIN_DIR/gobin"
  done
fi

export ANDROID_HOME="$SDK"
export ANDROID_SDK_ROOT="$SDK"
export PROTOM_TOOLCHAIN_DIR="$TOOLCHAIN_DIR"
export PATH="$SDK/build-tools/$ANDROID_BUILD_TOOLS:$SDK/platform-tools:$PATH"
if [ -n "${JAVA_HOME:-}" ]; then export PATH="$JAVA_HOME/bin:$PATH"; fi
if [ "$MODE" != sign-tools ]; then
  export ANDROID_NDK_HOME="$SDK/ndk/$ANDROID_NDK_VERSION"
  export ANDROID_NDK_ROOT="$ANDROID_NDK_HOME"
  export GOBIN="$TOOLCHAIN_DIR/gobin"
  export PATH="$TOOLCHAIN_DIR/gobin:$PATH"
fi

if [ -n "${GITHUB_ENV:-}" ]; then
  {
    echo "ANDROID_HOME=$SDK"
    echo "ANDROID_SDK_ROOT=$SDK"
    echo "PROTOM_TOOLCHAIN_DIR=$TOOLCHAIN_DIR"
    if [ "$MODE" != sign-tools ]; then
      echo "ANDROID_NDK_HOME=$SDK/ndk/$ANDROID_NDK_VERSION"
      echo "ANDROID_NDK_ROOT=$SDK/ndk/$ANDROID_NDK_VERSION"
      echo "GOBIN=$TOOLCHAIN_DIR/gobin"
    fi
    if [ -n "${JAVA_HOME:-}" ]; then echo "JAVA_HOME=$JAVA_HOME"; fi
  } >>"$GITHUB_ENV"
fi
if [ -n "${GITHUB_PATH:-}" ]; then
  {
    echo "$SDK/build-tools/$ANDROID_BUILD_TOOLS"
    echo "$SDK/platform-tools"
    if [ "$MODE" != sign-tools ]; then echo "$TOOLCHAIN_DIR/gobin"; fi
    if [ -n "${JAVA_HOME:-}" ]; then echo "$JAVA_HOME/bin"; fi
  } >>"$GITHUB_PATH"
fi

echo "ci-toolchain: $MODE ok (SDK=$SDK, build-tools=$ANDROID_BUILD_TOOLS, NDK=$ANDROID_NDK_VERSION, gomobile=$MOBILE_VERSION)"
