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
	if def.DesktopTunMTU != 0 || def.EffectiveDesktopTunMTU() != DefaultDesktopTunMTU || DefaultDesktopTunMTU != 1400 {
		t.Fatalf("default desktop TUN MTU = %d (raw %d), want 1400", def.EffectiveDesktopTunMTU(), def.DesktopTunMTU)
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
	if got := st.Get(); got.MTU != DefaultMTU || got.EffectiveDesktopTunMTU() != DefaultDesktopTunMTU || got.DesktopTunMTU != 0 {
		t.Fatalf("legacy MTU = %d desktop = %d (raw %d), want 1500/1400(default)", got.MTU, got.EffectiveDesktopTunMTU(), got.DesktopTunMTU)
	}

	// Older desktop settings may contain the auto-serialized shared default
	// "mtu": 1500 even though the user never chose a desktop TUN MTU. Desktop
	// must still resolve to its previous effective default of 1400 until an
	// explicit desktop_tun_mtu is stored.
	legacy1500Dir := t.TempDir()
	legacy1500 := `{"version":1,"selected_mode":"local","language":"auto","mtu":1500,"split_tunnel":{"mode":"disabled"},"auto_update_check":true,"update_repo":"dracula-q/protoM-client"}`
	if err := os.WriteFile(filepath.Join(legacy1500Dir, FileName), []byte(legacy1500), 0o600); err != nil {
		t.Fatal(err)
	}
	st1500, err := Open(legacy1500Dir, false)
	if err != nil {
		t.Fatalf("Open legacy mtu=1500: %v", err)
	}
	if got := st1500.Get(); got.MTU != DefaultMTU || got.EffectiveDesktopTunMTU() != DefaultDesktopTunMTU {
		t.Fatalf("legacy mtu=1500 resolved desktop MTU %d, want 1400", got.EffectiveDesktopTunMTU())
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

	// Explicit desktop MTU (including 1500) persists separately; invalid values fail closed.
	if _, err := st.Update(func(s *Settings) error {
		s.DesktopTunMTU = 1500
		return nil
	}); err != nil {
		t.Fatalf("Update explicit desktop MTU 1500: %v", err)
	}
	if _, err := st.Update(func(s *Settings) error {
		s.DesktopTunMTU = 575
		return nil
	}); !errors.Is(err, ErrInvalidMTU) {
		t.Fatalf("expected ErrInvalidMTU for desktop 575, got %v", err)
	}
	if got := st.Get(); got.MTU != 1280 || got.DesktopTunMTU != 1500 || got.EffectiveDesktopTunMTU() != 1500 {
		t.Fatalf("unexpected MTU state after desktop update: %+v", got)
	}
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := reopened.Get(); got.MTU != 1280 || got.EffectiveDesktopTunMTU() != 1500 {
		t.Fatalf("reopened MTU = %d desktop = %d, want 1280/1500", got.MTU, got.EffectiveDesktopTunMTU())
	}
}
