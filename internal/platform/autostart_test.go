package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAutostartFormattingAndEscaping(t *testing.T) {
	entry := formatDesktopEntry(AutostartOptions{
		AppID:    "protom-desktop",
		Name:     "protoM VPN",
		ExecPath: `/opt/proto M/protom-desktop`,
		Args:     []string{"--minimized", `--tag=100%$ok"q`},
		Comment:  "Encrypted tunnel\nclient",
	})
	if !strings.Contains(entry, "[Desktop Entry]\n") {
		t.Fatalf("missing Desktop Entry header:\n%s", entry)
	}
	if !strings.Contains(entry, `Name=protoM VPN`) {
		t.Fatalf("missing Name line:\n%s", entry)
	}
	if !strings.Contains(entry, `Comment=Encrypted tunnel\nclient`) {
		t.Fatalf("newline not escaped in Comment:\n%s", entry)
	}
	if !strings.Contains(entry, `Exec="/opt/proto M/protom-desktop" --minimized "--tag=100%%\\$ok\\"q"`) {
		t.Fatalf("unexpected Exec escaping:\n%s", entry)
	}

	winCmd := formatWindowsRunCommand(`C:\Program Files\protoM\protom.exe`, []string{"--minimized", `--note=hi "there"`})
	wantWin := `"C:\Program Files\protoM\protom.exe" --minimized "--note=hi \"there\""`
	if winCmd != wantWin {
		t.Fatalf("formatWindowsRunCommand = %q, want %q", winCmd, wantWin)
	}
}

func TestLinuxAutostart_XDGConfigHomeLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG autostart test runs on Linux")
	}
	xdgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgDir)

	appID := "protom-test"
	enabled, err := IsAutostartEnabled(appID)
	if err != nil {
		t.Fatalf("IsAutostartEnabled initial: %v", err)
	}
	if enabled {
		t.Fatal("expected autostart initially disabled")
	}

	opts := AutostartOptions{
		AppID:    appID,
		Name:     "protoM",
		ExecPath: "/usr/local/bin/protom-desktop",
		Args:     []string{"--minimized"},
		Comment:  "protoM Desktop VPN",
	}
	if err := SetAutostart(opts, true); err != nil {
		t.Fatalf("SetAutostart(true): %v", err)
	}

	desktopPath := filepath.Join(xdgDir, "autostart", appID+".desktop")
	raw, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("read desktop file: %v", err)
	}
	if !strings.Contains(string(raw), "Exec=/usr/local/bin/protom-desktop --minimized\n") {
		t.Fatalf("unexpected desktop content:\n%s", string(raw))
	}

	enabled, err = IsAutostartEnabled(appID)
	if err != nil || !enabled {
		t.Fatalf("IsAutostartEnabled after enable = (%v, %v), want (true, nil)", enabled, err)
	}

	// Disable and verify clean removal + idempotency.
	if err := SetAutostart(opts, false); err != nil {
		t.Fatalf("SetAutostart(false): %v", err)
	}
	if _, err := os.Stat(desktopPath); !os.IsNotExist(err) {
		t.Fatalf("desktop file still exists after disable: %v", err)
	}
	enabled, err = IsAutostartEnabled(appID)
	if err != nil || enabled {
		t.Fatalf("IsAutostartEnabled after disable = (%v, %v), want (false, nil)", enabled, err)
	}
	if err := SetAutostart(opts, false); err != nil {
		t.Fatalf("second SetAutostart(false) should be idempotent: %v", err)
	}
}
