package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/app"
)

func TestDesktopIdentityMatchesAppID(t *testing.T) {
	if appID != "dev.protom.client" {
		t.Fatalf("appID = %q, want dev.protom.client", appID)
	}
	if app.ID != appID {
		t.Fatalf("app.ID = %q, want %q", app.ID, appID)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "brand", "dev.protom.client.desktop"))
	if err != nil {
		t.Fatalf("read desktop template: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"Type=Application\n",
		"Exec=protom-gui\n",
		"TryExec=protom-gui\n",
		"Icon=dev.protom.client\n",
		"StartupWMClass=dev.protom.client\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("desktop template missing %q:\n%s", want, text)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "..", "brand", "protom-signal.svg")); err != nil {
		t.Fatalf("brand vector master missing: %v", err)
	}
}
