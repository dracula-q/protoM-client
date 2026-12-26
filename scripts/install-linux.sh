#!/bin/sh
# Per-user Linux desktop installer for the protoM desktop package.
#
# No root privileges are needed. Files are copied into user-owned XDG
# directories (never symlinked to the unpacked build/package tree), replaced
# atomically on upgrade, and uninstall removes only files installed here while
# preserving profiles, settings and other user data.
#
# Usage: ./install.sh [--uninstall]
set -eu

APP_ID=dev.protom.client
DESKTOP_NAME="$APP_ID.desktop"
ICON_REL="icons/hicolor/scalable/apps/$APP_ID.svg"
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)

usage() {
    cat <<'EOF'
Usage: ./install.sh [--uninstall]

Installs protoM for the current user:
  binaries:  ${XDG_BIN_HOME:-$HOME/.local/bin}/protom-gui, protom-desktop
  launcher:  ${XDG_DATA_HOME:-$HOME/.local/share}/applications/dev.protom.client.desktop
  icon:      ${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/scalable/apps/dev.protom.client.svg

Options:
  --uninstall   remove the installed binaries, launcher entry and icon;
                user profiles, settings and state are left untouched
  -h, --help    show this help

Environment:
  HOME, XDG_DATA_HOME, XDG_BIN_HOME (optional; all must be absolute)
EOF
}

MODE=install
while [ "$#" -gt 0 ]; do
    case "$1" in
        --uninstall) MODE=uninstall ;;
        -h|--help) usage; exit 0 ;;
        *) echo "error: unknown argument: $1" >&2; usage >&2; exit 2 ;;
    esac
    shift
done

if [ -z "${HOME:-}" ]; then
    echo "error: HOME is not set" >&2
    exit 1
fi
case "$HOME" in
    /*) ;;
    *) echo "error: HOME must be an absolute path" >&2; exit 1 ;;
esac

if [ -n "${XDG_DATA_HOME:-}" ]; then
    case "$XDG_DATA_HOME" in
        /*) ;;
        *) echo "error: XDG_DATA_HOME must be an absolute path" >&2; exit 1 ;;
    esac
    DATA_DIR=$XDG_DATA_HOME
else
    DATA_DIR=$HOME/.local/share
fi

if [ -n "${XDG_BIN_HOME:-}" ]; then
    case "$XDG_BIN_HOME" in
        /*) ;;
        *) echo "error: XDG_BIN_HOME must be an absolute path" >&2; exit 1 ;;
    esac
    BIN_DIR=$XDG_BIN_HOME
else
    BIN_DIR=$HOME/.local/bin
fi

# Validate the constructed paths are absolute before touching anything.
case "$DATA_DIR" in /*) ;; *) echo "error: invalid data directory" >&2; exit 1 ;; esac
case "$BIN_DIR" in /*) ;; *) echo "error: invalid binary directory" >&2; exit 1 ;; esac

TMP_FILE=""
cleanup() {
    if [ -n "$TMP_FILE" ]; then
        rm -f -- "$TMP_FILE" 2>/dev/null || true
    fi
}
trap cleanup EXIT HUP INT TERM

refresh_caches() {
    if command -v gtk-update-icon-cache >/dev/null 2>&1 && [ -d "$DATA_DIR/icons/hicolor" ]; then
        gtk-update-icon-cache -q -t -f "$DATA_DIR/icons/hicolor" >/dev/null 2>&1 || true
    fi
}

desktop_exec_arg() {
    # Quote a single Exec argument per the Desktop Entry specification.
    case "$1" in
        *[!A-Za-z0-9_./+-]*)
            escaped=$(printf '%s' "$1" | sed -e 's/[\\"`$]/\\&/g')
            printf '"%s"' "$escaped"
            ;;
        *)
            printf '%s' "$1"
            ;;
    esac
}

remove_installed_file() {
    path=$1
    if [ -L "$path" ] || [ -e "$path" ]; then
        if [ -d "$path" ] && [ ! -L "$path" ]; then
            echo "warning: skipping directory at $path" >&2
            return 0
        fi
        rm -f -- "$path"
        echo "removed $path"
    fi
}

atomic_copy() {
    src=$1
    dst=$2
    mode=$3
    dir=$(dirname -- "$dst")
    TMP_FILE="$dir/.protom-install.$$.tmp"
    rm -f -- "$TMP_FILE"
    cp -- "$src" "$TMP_FILE"
    chmod "$mode" -- "$TMP_FILE"
    mv -f -- "$TMP_FILE" "$dst"
    TMP_FILE=""
}

if [ "$MODE" = uninstall ]; then
    remove_installed_file "$BIN_DIR/protom-gui"
    remove_installed_file "$BIN_DIR/protom-desktop"
    remove_installed_file "$DATA_DIR/applications/$DESKTOP_NAME"
    remove_installed_file "$DATA_DIR/$ICON_REL"
    refresh_caches
    echo "protoM desktop files removed; user profiles, settings and state were not touched."
    exit 0
fi

GUI_SRC="$SCRIPT_DIR/protom-gui"
DESKTOP_SRC="$SCRIPT_DIR/share/applications/$DESKTOP_NAME"
ICON_SRC="$SCRIPT_DIR/share/$ICON_REL"
for required in "$GUI_SRC" "$SCRIPT_DIR/protom-desktop" "$DESKTOP_SRC" "$ICON_SRC"; do
    if [ ! -f "$required" ]; then
        echo "error: package file missing: $required" >&2
        exit 1
    fi
done

mkdir -p -- "$BIN_DIR" "$DATA_DIR/applications" "$DATA_DIR/icons/hicolor/scalable/apps"

atomic_copy "$GUI_SRC" "$BIN_DIR/protom-gui" 0755
atomic_copy "$SCRIPT_DIR/protom-desktop" "$BIN_DIR/protom-desktop" 0755
atomic_copy "$ICON_SRC" "$DATA_DIR/$ICON_REL" 0644

# Render the launcher entry with the absolute installed GUI path so launchers
# such as Noctalia do not depend on ~/.local/bin being present in their PATH.
DESKTOP_DST="$DATA_DIR/applications/$DESKTOP_NAME"
TMP_FILE="$(dirname -- "$DESKTOP_DST")/.protom-install.$$.tmp"
rm -f -- "$TMP_FILE"
EXEC_LINE="Exec=$(desktop_exec_arg "$BIN_DIR/protom-gui")"
TRY_LINE="TryExec=$BIN_DIR/protom-gui"
while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in
        Exec=*) printf '%s\n' "$EXEC_LINE" ;;
        TryExec=*) printf '%s\n' "$TRY_LINE" ;;
        *) printf '%s\n' "$line" ;;
    esac
done < "$DESKTOP_SRC" > "$TMP_FILE"
chmod 0644 -- "$TMP_FILE"
mv -f -- "$TMP_FILE" "$DESKTOP_DST"
TMP_FILE=""

refresh_caches
echo "installed protoM desktop:"
echo "  $BIN_DIR/protom-gui"
echo "  $BIN_DIR/protom-desktop"
echo "  $DESKTOP_DST"
echo "  $DATA_DIR/$ICON_REL"
