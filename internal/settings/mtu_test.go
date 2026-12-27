package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMTUDefaultsValidationAndPersistence(t *testing.T) {
	def := Default()
	if def.MTU != DefaultMTU || DefaultMTU != 1500 {
		t.Fatalf("default MTU = %d, want 1500", def.MTU)
	}

	for _, invalid := range []int{MinMTU - 1, MaxMTU + 1, -1} {
		if _, err := ValidateMTU(invalid); !errors.Is(err, ErrInvalidMTU) {
			t.Fatalf("ValidateMTU(%d) = %v, want ErrInvalidMTU", invalid, err)
		}
	}
	for _, valid := range []int{MinMTU, DefaultMTU, MaxMTU} {
		if got, err := ValidateMTU(valid); err != nil || got != valid {
			t.Fatalf("ValidateMTU(%d) = %d, %v", valid, got, err)
		}
	}

	// Legacy settings.json without "mtu" loads the 1500 default.
	dir := t.TempDir()
	legacy := `{"version":1,"selected_mode":"local","language":"auto","split_tunnel":{"mode":"disabled"},"auto_update_check":true,"update_repo":"dracula-q/protoM-client"}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open legacy: %v", err)
	}
	if st.Get().MTU != DefaultMTU {
		t.Fatalf("legacy MTU = %d, want %d", st.Get().MTU, DefaultMTU)
	}

	// Custom MTU persists and out-of-range updates fail closed.
	if _, err := st.Update(func(s *Settings) error {
		s.MTU = 1280
		return nil
	}); err != nil {
		t.Fatalf("Update valid MTU: %v", err)
	}
	if _, err := st.Update(func(s *Settings) error {
		s.MTU = 575
		return nil
	}); !errors.Is(err, ErrInvalidMTU) {
		t.Fatalf("expected ErrInvalidMTU for 575, got %v", err)
	}
	if st.Get().MTU != 1280 {
		t.Fatalf("state changed after invalid MTU: %d", st.Get().MTU)
	}
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.Get().MTU != 1280 {
		t.Fatalf("reopened MTU = %d, want 1280", reopened.Get().MTU)
	}
}
