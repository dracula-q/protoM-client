//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestLinuxParentWindowResolutionWaylandNiriAndX11(t *testing.T) {
	// Explicit Wayland exported handle preserved.
	if got := resolveLinuxParentWindow("wayland:niri-handle-abc123", nil); got != "wayland:niri-handle-abc123" {
		t.Fatalf("explicit wayland handle = %q", got)
	}
	// Explicit X11 hex with 0x normalized to bare lowercase hex per XDG Portal spec.
	if got := resolveLinuxParentWindow("x11:0x3A00004", nil); got != "x11:3a00004" {
		t.Fatalf("explicit x11 handle = %q, want x11:3a00004", got)
	}
	// Wayland / Niri session without exported handle must return "" even if XWayland WINDOWID is set!
	waylandEnv := map[string]string{
		"WAYLAND_DISPLAY":  "wayland-1",
		"XDG_SESSION_TYPE": "wayland",
		"DISPLAY":          ":0",
		"WINDOWID":         "60817412",
	}
	if got := resolveLinuxParentWindow("", func(k string) string { return waylandEnv[k] }); got != "" {
		t.Fatalf("Wayland/Niri session leaked XWayland WINDOWID: %q", got)
	}
	// Pure X11 session converts decimal WINDOWID to x11:<hex>.
	x11Env := map[string]string{
		"DISPLAY":  ":0",
		"WINDOWID": "60817412", // 0x3a00004
	}
	if got := resolveLinuxParentWindow("", func(k string) string { return x11Env[k] }); got != "x11:3a00004" {
		t.Fatalf("X11 WINDOWID = %q, want x11:3a00004", got)
	}
}

func TestPortalResponseSignalParsingAndFallbackChain(t *testing.T) {
	// 1. Portal user cancellation (code == 1) returns ErrDialogCancelled and MUST NOT invoke zenity!
	if _, err := parsePortalResponseSignal([]any{uint32(1), map[string]dbus.Variant{}}); !errors.Is(err, ErrDialogCancelled) {
		t.Fatalf("code 1 = %v, want ErrDialogCancelled", err)
	}

	// 2. Portal success (code == 0) decodes Cyrillic + spaces file:// URI.
	uri := "file:///tmp/%D0%A2%D0%B5%D1%81%D1%82%20%D0%BF%D1%80%D0%BE%D1%84%D0%B8%D0%BB%D1%8F.json"
	gotPath, err := parsePortalResponseSignal([]any{
		uint32(0),
		map[string]dbus.Variant{
			"uris": dbus.MakeVariant([]string{uri}),
		},
	})
	if err != nil || gotPath != "/tmp/Тест профиля.json" {
		t.Fatalf("parsePortalResponseSignal success: path=%q err=%v", gotPath, err)
	}

	// 3. Cancellation from portal does NOT trigger fallback zenity/kdialog.
	zenityCalled := false
	_, err = openLinuxFileDialogWithDeps(context.Background(), FileDialogOptions{Title: "Import"}, linuxFileDialogDeps{
		portalOpen: func(context.Context, string, string, []FileFilter) (string, error) {
			return "", ErrDialogCancelled
		},
		lookPath: func(name string) (string, error) {
			zenityCalled = true
			return "/usr/bin/" + name, nil
		},
		getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-1"
			}
			return ""
		},
	})
	if !errors.Is(err, ErrDialogCancelled) || zenityCalled {
		t.Fatalf("portal cancel triggered fallback: err=%v zenityCalled=%v", err, zenityCalled)
	}

	// 4. Portal unavailable -> falls back to zenity cleanly (preserving spaces & Cyrillic in path).
	tmpFile := filepath.Join(t.TempDir(), " Кириллица файл .json")
	if werr := os.WriteFile(tmpFile, []byte("{}"), 0o600); werr != nil {
		t.Fatalf("WriteFile: %v", werr)
	}
	fallbackPath, err := openLinuxFileDialogWithDeps(context.Background(), FileDialogOptions{
		Title:   "Open",
		Filters: DefaultProfileFileFilters(),
	}, linuxFileDialogDeps{
		portalOpen: func(context.Context, string, string, []FileFilter) (string, error) {
			return "", errPortalUnavailable
		},
		lookPath: func(name string) (string, error) {
			if name == "zenity" {
				return "/usr/bin/zenity", nil
			}
			return "", os.ErrNotExist
		},
		runCmd: func(_ context.Context, bin string, _ ...string) ([]byte, int, error) {
			if bin != "/usr/bin/zenity" {
				t.Fatalf("unexpected binary %q", bin)
			}
			return []byte(tmpFile + "\n"), 0, nil
		},
		getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-1"
			}
			return ""
		},
	})
	if err != nil || fallbackPath != tmpFile {
		t.Fatalf("zenity fallback mismatch: got=%q want=%q err=%v", fallbackPath, tmpFile, err)
	}

	// 5. Zenity missing, kdialog exit code 1 -> ErrDialogCancelled.
	_, err = openLinuxFileDialogWithDeps(context.Background(), FileDialogOptions{
		Title:   "Open",
		Filters: DefaultProfileFileFilters(),
	}, linuxFileDialogDeps{
		portalOpen: func(context.Context, string, string, []FileFilter) (string, error) {
			return "", errPortalUnavailable
		},
		lookPath: func(name string) (string, error) {
			if name == "kdialog" {
				return "/usr/bin/kdialog", nil
			}
			return "", os.ErrNotExist
		},
		runCmd: func(_ context.Context, _ string, _ ...string) ([]byte, int, error) {
			return nil, 1, errors.New("exit status 1")
		},
		getenv: func(k string) string {
			if k == "DISPLAY" {
				return ":0"
			}
			return ""
		},
	})
	if !errors.Is(err, ErrDialogCancelled) {
		t.Fatalf("kdialog cancel = %v, want ErrDialogCancelled", err)
	}
}

func TestLinuxSaveFileDialogPortalAndFallbackChain(t *testing.T) {
	opts := SaveFileDialogOptions{
		Title:        "Сохранить диагностический отчёт",
		DefaultName:  "protom-diag-20261219-120000.json",
		InitialDir:   "/tmp",
		DefaultExt:   "json",
		Filters:      DefaultDiagnosticSaveFilters(),
		ParentWindow: "x11:0x3A00004",
	}

	// 1. Portal cancel MUST NOT invoke zenity/kdialog fallback.
	fallbackInvoked := false
	_, err := saveLinuxFileDialogWithDeps(context.Background(), opts, linuxFileDialogDeps{
		portalSave: func(_ context.Context, parent string, o SaveFileDialogOptions) (string, error) {
			if parent != "x11:3a00004" {
				t.Fatalf("portal parentWindow = %q, want x11:3a00004", parent)
			}
			if o.DefaultName != opts.DefaultName {
				t.Fatalf("portal defaultName = %q", o.DefaultName)
			}
			return "", ErrDialogCancelled
		},
		lookPath: func(string) (string, error) {
			fallbackInvoked = true
			return "/usr/bin/zenity", nil
		},
		getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-1"
			}
			return ""
		},
	})
	if !errors.Is(err, ErrDialogCancelled) || fallbackInvoked {
		t.Fatalf("portal save cancel: err=%v fallbackInvoked=%v", err, fallbackInvoked)
	}

	// 2. Portal unavailable -> zenity --save --confirm-overwrite with Cyrillic filename.
	wantPath := filepath.Join(t.TempDir(), "отчёт 2026.json")
	var gotArgs []string
	gotPath, err := saveLinuxFileDialogWithDeps(context.Background(), opts, linuxFileDialogDeps{
		portalSave: func(context.Context, string, SaveFileDialogOptions) (string, error) {
			return "", errPortalUnavailable
		},
		lookPath: func(name string) (string, error) {
			if name == "zenity" {
				return "/usr/bin/zenity", nil
			}
			return "", os.ErrNotExist
		},
		runCmd: func(_ context.Context, _ string, args ...string) ([]byte, int, error) {
			gotArgs = append([]string(nil), args...)
			return []byte(wantPath + "\n"), 0, nil
		},
		getenv: func(k string) string {
			if k == "WAYLAND_DISPLAY" {
				return "wayland-1"
			}
			return ""
		},
	})
	if err != nil || gotPath != wantPath {
		t.Fatalf("zenity save fallback: path=%q want=%q err=%v", gotPath, wantPath, err)
	}
	hasSave, hasConfirm := false, false
	for _, a := range gotArgs {
		if a == "--save" {
			hasSave = true
		}
		if a == "--confirm-overwrite" {
			hasConfirm = true
		}
	}
	if !hasSave || !hasConfirm {
		t.Fatalf("zenity save args missing --save/--confirm-overwrite: %v", gotArgs)
	}

	// 3. Zenity absent, kdialog cancel returns ErrDialogCancelled.
	_, err = saveLinuxFileDialogWithDeps(context.Background(), opts, linuxFileDialogDeps{
		portalSave: func(context.Context, string, SaveFileDialogOptions) (string, error) {
			return "", errPortalUnavailable
		},
		lookPath: func(name string) (string, error) {
			if name == "kdialog" {
				return "/usr/bin/kdialog", nil
			}
			return "", os.ErrNotExist
		},
		runCmd: func(_ context.Context, _ string, args ...string) ([]byte, int, error) {
			if len(args) == 0 || args[0] != "--getsavefilename" {
				t.Fatalf("unexpected kdialog save args: %v", args)
			}
			return nil, 1, errors.New("exit status 1")
		},
		getenv: func(k string) string {
			if k == "DISPLAY" {
				return ":0"
			}
			return ""
		},
	})
	if !errors.Is(err, ErrDialogCancelled) {
		t.Fatalf("kdialog save cancel = %v, want ErrDialogCancelled", err)
	}
}
