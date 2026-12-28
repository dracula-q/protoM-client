package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestDefaultsAndValidation(t *testing.T) {
	def := Default()
	if def.Version != SchemaVersion {
		t.Fatalf("Version = %d, want %d", def.Version, SchemaVersion)
	}
	if def.SelectedMode != ModeLocal {
		t.Fatalf("SelectedMode = %q, want %q", def.SelectedMode, ModeLocal)
	}
	if def.Language != LangAuto {
		t.Fatalf("Language = %q, want %q", def.Language, LangAuto)
	}
	if def.Theme != ThemeDark {
		t.Fatalf("Theme = %q, want %q", def.Theme, ThemeDark)
	}
	if def.SplitTunnel.Mode != SplitTunnelDisabled {
		t.Fatalf("SplitTunnel.Mode = %q, want %q", def.SplitTunnel.Mode, SplitTunnelDisabled)
	}
	if !def.AutoUpdateCheck {
		t.Fatalf("AutoUpdateCheck = false, want true")
	}
	if def.UpdateRepo != DefaultUpdateRepo || DefaultUpdateRepo != "dracula-q/protoM-client" {
		t.Fatalf("UpdateRepo = %q, want %q (dracula-q/protoM-client)", def.UpdateRepo, DefaultUpdateRepo)
	}

	st, err := Open("", true)
	if err != nil {
		t.Fatalf("Open memory-only: %v", err)
	}

	// Invalid mode must be rejected without mutating state.
	if _, err := st.Update(func(s *Settings) error {
		s.SelectedMode = "bogus"
		return nil
	}); !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("expected ErrInvalidMode, got %v", err)
	}
	if st.Get().SelectedMode != ModeLocal {
		t.Fatalf("state mutated after invalid mode: %q", st.Get().SelectedMode)
	}

	// Invalid language must be rejected.
	if _, err := st.Update(func(s *Settings) error {
		s.Language = "klingon"
		return nil
	}); !errors.Is(err, ErrInvalidLanguage) {
		t.Fatalf("expected ErrInvalidLanguage, got %v", err)
	}

	// Invalid split tunnel mode must be rejected.
	if _, err := st.Update(func(s *Settings) error {
		s.SplitTunnel.Mode = "warp"
		return nil
	}); !errors.Is(err, ErrInvalidSplitTunnelMode) {
		t.Fatalf("expected ErrInvalidSplitTunnelMode, got %v", err)
	}

	// Unsupported future version must be rejected.
	if _, err := st.Update(func(s *Settings) error {
		s.Version = SchemaVersion + 1
		return nil
	}); !errors.Is(err, ErrSchemaUnsupported) {
		t.Fatalf("expected ErrSchemaUnsupported, got %v", err)
	}
}

func TestPersistenceRoundTripAndPerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "cfg")
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open persistent: %v", err)
	}
	if st.MemoryOnly() {
		t.Fatalf("expected persistent store")
	}
	if st.Path() != filepath.Join(dir, FileName) {
		t.Fatalf("Path = %q, want %q", st.Path(), filepath.Join(dir, FileName))
	}

	now := time.Now().UTC().Truncate(time.Second)
	updated, err := st.Update(func(s *Settings) error {
		s.SelectedProfileID = "prof-123"
		s.SelectedMode = ModeTUN
		s.Autostart = true
		s.AutoConnect = true
		s.MinimizeToTray = true
		s.KillSwitch = true
		s.Language = LangRU
		s.SplitTunnel = SplitTunnelSettings{
			Mode:    SplitTunnelExclude,
			Domains: []string{"example.com", "local.test"},
			CIDRs:   []string{"10.0.0.0/8", "192.168.0.0/16"},
			Apps:    []string{"com.example.bank"},
		}
		s.Subscriptions = []SubscriptionMeta{
			{
				ID:            "sub-1",
				Name:          "Main Sub",
				URL:           "https://example.com/sub",
				AutoUpdate:    true,
				IntervalHours: 12,
				LastUpdated:   now,
				Upload:        1024,
				Download:      4096,
				Total:         1073741824,
				Expire:        1900000000,
			},
		}
		s.AutoUpdateCheck = false
		s.UpdateRepo = "custom/protom"
		s.UpdateEndpoint = "https://updates.example.com/latest.json"
		s.SkippedVersion = "v1.2.3"
		s.LastUpdateCheck = now
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	// Mutating returned struct must not mutate store internals.
	updated.SplitTunnel.Domains[0] = "mutated.invalid"
	updated.Subscriptions[0].Name = "Mutated"
	if st.Get().SplitTunnel.Domains[0] != "example.com" {
		t.Fatalf("store slice leaked to caller")
	}
	if st.Get().Subscriptions[0].Name != "Main Sub" {
		t.Fatalf("store subscriptions slice leaked to caller")
	}

	// Verify file exists and has 0600 permissions on Unix.
	info, err := os.Stat(st.Path())
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("settings.json perm = %#o, want 0600", perm)
		}
	}

	// Reopen from disk and verify exact round-trip.
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := reopened.Get()
	if got.SelectedProfileID != "prof-123" ||
		got.SelectedMode != ModeTUN ||
		!got.Autostart ||
		!got.AutoConnect ||
		!got.MinimizeToTray ||
		!got.KillSwitch ||
		got.Language != LangRU ||
		got.AutoUpdateCheck ||
		got.UpdateRepo != "custom/protom" ||
		got.UpdateEndpoint != "https://updates.example.com/latest.json" ||
		got.SkippedVersion != "v1.2.3" ||
		!got.LastUpdateCheck.Equal(now) {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if got.SplitTunnel.Mode != SplitTunnelExclude ||
		len(got.SplitTunnel.Domains) != 2 ||
		len(got.SplitTunnel.CIDRs) != 2 ||
		len(got.SplitTunnel.Apps) != 1 {
		t.Fatalf("split tunnel round-trip mismatch: %+v", got.SplitTunnel)
	}
	if len(got.Subscriptions) != 1 || got.Subscriptions[0].ID != "sub-1" || got.Subscriptions[0].Total != 1073741824 {
		t.Fatalf("subscriptions round-trip mismatch: %+v", got.Subscriptions)
	}

	// Callback error leaves both disk and memory untouched.
	sentinel := errors.New("abort update")
	if _, err := reopened.Update(func(s *Settings) error {
		s.SelectedMode = ModeSystemProxy
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if reopened.Get().SelectedMode != ModeTUN {
		t.Fatalf("memory state changed after callback error")
	}
	reloaded, err := reopened.Reload()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if reloaded.SelectedMode != ModeTUN {
		t.Fatalf("disk state changed after callback error")
	}
}

func TestMemoryOnlyNeverTouchesDisk(t *testing.T) {
	// Point at a non-existent directory inside TempDir.
	dir := filepath.Join(t.TempDir(), "must-not-be-created")
	st, err := Open(dir, true)
	if err != nil {
		t.Fatalf("Open memoryOnly=true: %v", err)
	}
	if !st.MemoryOnly() {
		t.Fatalf("expected MemoryOnly() == true")
	}
	if st.Path() != "" {
		t.Fatalf("expected empty Path(), got %q", st.Path())
	}

	if _, err := st.Update(func(s *Settings) error {
		s.SelectedMode = ModeSystemProxy
		s.KillSwitch = true
		return nil
	}); err != nil {
		t.Fatalf("memory-only Update: %v", err)
	}
	if st.Get().SelectedMode != ModeSystemProxy || !st.Get().KillSwitch {
		t.Fatalf("memory-only state not updated: %+v", st.Get())
	}

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only store touched disk: stat(%q) = %v", dir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only store created settings.json: %v", err)
	}

	// Also verify empty dir with memoryOnly=false behaves strictly memory-only.
	stEmpty, err := Open("", false)
	if err != nil {
		t.Fatalf("Open empty dir: %v", err)
	}
	if !stEmpty.MemoryOnly() || stEmpty.Path() != "" {
		t.Fatalf("empty dir should force memory-only mode")
	}
	if _, err := stEmpty.Update(func(s *Settings) error {
		s.Language = LangEN
		return nil
	}); err != nil {
		t.Fatalf("empty-dir Update: %v", err)
	}
	if stEmpty.Get().Language != LangEN {
		t.Fatalf("empty-dir state not updated")
	}
}

func TestConcurrentAccessUnderRace(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	const writers = 6
	const readers = 6
	const iters = 25

	var wg sync.WaitGroup
	errCh := make(chan error, writers*iters)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				_, err := st.Update(func(s *Settings) error {
					s.SelectedProfileID = fmt.Sprintf("p-%d-%d", id, i)
					s.SplitTunnel.Domains = []string{fmt.Sprintf("d%d-%d.example", id, i)}
					return nil
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters*2; i++ {
				snap := st.Get()
				if snap.Version != SchemaVersion {
					errCh <- fmt.Errorf("bad version: %d", snap.Version)
					return
				}
				// Mutate our snapshot to verify isolation under -race.
				if len(snap.SplitTunnel.Domains) > 0 {
					snap.SplitTunnel.Domains[0] = "caller-mutated"
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent error: %v", err)
	}

	// Disk file must be valid JSON after heavy concurrent writes.
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen after concurrent writes: %v", err)
	}
	if reopened.Get().SelectedProfileID == "" {
		t.Fatalf("expected non-empty SelectedProfileID after concurrent writes")
	}
}

func TestTwoStoresPreserveIndependentUpdates(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open a: %v", err)
	}
	b, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open b: %v", err)
	}

	if _, err := a.Update(func(s *Settings) error {
		s.KillSwitch = true
		return nil
	}); err != nil {
		t.Fatalf("a.Update KillSwitch: %v", err)
	}

	// b still holds stale in-memory defaults; updating Language must NOT clobber KillSwitch.
	if _, err := b.Update(func(s *Settings) error {
		s.Language = LangEN
		return nil
	}); err != nil {
		t.Fatalf("b.Update Language: %v", err)
	}

	reloaded, err := a.Reload()
	if err != nil {
		t.Fatalf("a.Reload: %v", err)
	}
	if !reloaded.KillSwitch || reloaded.Language != LangEN {
		t.Fatalf("lost update across two stores: KillSwitch=%v Language=%q", reloaded.KillSwitch, reloaded.Language)
	}
}

func TestThemeDefaultMigrationFallbackAndMemoryOnly(t *testing.T) {
	// 1. Fresh install defaults to ThemeDark.
	dir := t.TempDir()
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open fresh: %v", err)
	}
	if st.Get().Theme != ThemeDark {
		t.Fatalf("fresh Theme = %q, want %q", st.Get().Theme, ThemeDark)
	}

	// 2. Legacy settings.json without "theme" key defaults to ThemeDark.
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, FileName), []byte(`{"version":1,"selected_mode":"local","language":"en"}`), 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	stLegacy, err := Open(legacyDir, false)
	if err != nil {
		t.Fatalf("Open legacy: %v", err)
	}
	if stLegacy.Get().Theme != ThemeDark {
		t.Fatalf("legacy Theme = %q, want %q", stLegacy.Get().Theme, ThemeDark)
	}

	// 3. Unknown theme value in settings.json safely falls back to ThemeDark.
	unknownDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(unknownDir, FileName), []byte(`{"version":1,"selected_mode":"tun","language":"ru","theme":"sepia-auto"}`), 0o600); err != nil {
		t.Fatalf("write unknown-theme settings: %v", err)
	}
	stUnknown, err := Open(unknownDir, false)
	if err != nil {
		t.Fatalf("Open unknown theme: %v", err)
	}
	if stUnknown.Get().Theme != ThemeDark || stUnknown.Get().SelectedMode != ModeTUN || stUnknown.Get().Language != LangRU {
		t.Fatalf("unknown theme fallback mismatch: %+v", stUnknown.Get())
	}

	// 4. Persisting ThemeLight and partial update preserving ThemeLight.
	if _, err := st.Update(func(s *Settings) error {
		s.Theme = ThemeLight
		s.KillSwitch = true
		return nil
	}); err != nil {
		t.Fatalf("Update ThemeLight: %v", err)
	}
	// Partial update from another store instance changing only Language must preserve ThemeLight.
	st2, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open st2: %v", err)
	}
	if st2.Get().Theme != ThemeLight {
		t.Fatalf("reopened Theme = %q, want %q", st2.Get().Theme, ThemeLight)
	}
	if _, err := st2.Update(func(s *Settings) error {
		s.Language = LangRU
		return nil
	}); err != nil {
		t.Fatalf("partial Update Language: %v", err)
	}
	reloaded, err := st.Reload()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if reloaded.Theme != ThemeLight || reloaded.Language != LangRU || !reloaded.KillSwitch {
		t.Fatalf("partial update lost ThemeLight: %+v", reloaded)
	}

	// 5. Explicit ValidateTheme rejects invalid values while accepting dark/light.
	if got, err := ValidateTheme("LIGHT"); err != nil || got != ThemeLight {
		t.Fatalf("ValidateTheme(LIGHT) = %q, %v", got, err)
	}
	if got, err := ValidateTheme("dark"); err != nil || got != ThemeDark {
		t.Fatalf("ValidateTheme(dark) = %q, %v", got, err)
	}
	if _, err := ValidateTheme("solarized"); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("ValidateTheme(solarized) err = %v, want ErrInvalidTheme", err)
	}

	// 6. Memory-only store updates ThemeLight in memory without touching disk.
	memDir := filepath.Join(t.TempDir(), "no-disk-theme")
	stMem, err := Open(memDir, true)
	if err != nil {
		t.Fatalf("Open memory-only: %v", err)
	}
	if _, err := stMem.Update(func(s *Settings) error {
		s.Theme = ThemeLight
		return nil
	}); err != nil {
		t.Fatalf("memory-only ThemeLight update: %v", err)
	}
	if stMem.Get().Theme != ThemeLight {
		t.Fatalf("memory-only Theme = %q, want %q", stMem.Get().Theme, ThemeLight)
	}
	if _, err := os.Stat(memDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only theme update created directory: %v", err)
	}
}

func TestRuleSetMirrorDefaultsValidationAndMemoryOnly(t *testing.T) {
	def := Default()
	if def.RuleSetMirror != RuleSetMirrorDirect {
		t.Fatalf("default RuleSetMirror = %q, want %q", def.RuleSetMirror, RuleSetMirrorDirect)
	}
	if got := NormalizeRuleSetMirror("unknown-mirror"); got != RuleSetMirrorDirect {
		t.Fatalf("NormalizeRuleSetMirror(unknown) = %q, want %q", got, RuleSetMirrorDirect)
	}
	if got, err := ValidateRuleSetMirror("jsdelivr_fastly"); err != nil || got != RuleSetMirrorJSDelivrFastly {
		t.Fatalf("ValidateRuleSetMirror(jsdelivr_fastly) = (%q, %v)", got, err)
	}
	if got, err := ValidateRuleSetMirror("jsdelivr_cf"); err != nil || got != RuleSetMirrorJSDelivrCF {
		t.Fatalf("ValidateRuleSetMirror(jsdelivr_cf) = (%q, %v)", got, err)
	}
	if _, err := ValidateRuleSetMirror("bogus"); !errors.Is(err, ErrInvalidRuleSetMirror) {
		t.Fatalf("ValidateRuleSetMirror(bogus) err = %v, want ErrInvalidRuleSetMirror", err)
	}

	dir := t.TempDir()
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open persistent: %v", err)
	}
	if _, err := st.Update(func(s *Settings) error {
		s.RuleSetMirror = RuleSetMirrorJSDelivrCF
		return nil
	}); err != nil {
		t.Fatalf("Update RuleSetMirror: %v", err)
	}
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := reopened.Get().RuleSetMirror; got != RuleSetMirrorJSDelivrCF {
		t.Fatalf("persisted RuleSetMirror = %q, want %q", got, RuleSetMirrorJSDelivrCF)
	}
	if _, err := reopened.Update(func(s *Settings) error {
		s.RuleSetMirror = "invalid"
		return nil
	}); !errors.Is(err, ErrInvalidRuleSetMirror) {
		t.Fatalf("invalid RuleSetMirror update err = %v, want ErrInvalidRuleSetMirror", err)
	}

	// Memory-only store must never write RuleSetMirror to disk.
	memDir := filepath.Join(t.TempDir(), "mem-mirror")
	stMem, err := Open(memDir, true)
	if err != nil {
		t.Fatalf("Open memory-only: %v", err)
	}
	if _, err := stMem.Update(func(s *Settings) error {
		s.RuleSetMirror = RuleSetMirrorJSDelivrFastly
		return nil
	}); err != nil {
		t.Fatalf("memory-only Update RuleSetMirror: %v", err)
	}
	if got := stMem.Get().RuleSetMirror; got != RuleSetMirrorJSDelivrFastly {
		t.Fatalf("memory-only RuleSetMirror = %q, want %q", got, RuleSetMirrorJSDelivrFastly)
	}
	if _, err := os.Stat(memDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only mirror update created directory: %v", err)
	}
}

// Early client builds shipped "protom-vpn/protom" as the default update repo.
// That repository no longer exists, so settings persisted by those builds must
// migrate to the current default instead of failing every update check with 404.
func TestLegacyUpdateRepoMigratedToCurrentDefault(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"selected_mode":"local","language":"auto","auto_update_check":true,"update_repo":"` + LegacyUpdateRepo + `"}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := st.Get().UpdateRepo; got != DefaultUpdateRepo {
		t.Fatalf("legacy update_repo not migrated: %q, want %q", got, DefaultUpdateRepo)
	}

	// A deliberately customized repository must survive normalization.
	s := Default()
	s.UpdateRepo = "someone/else"
	if err := s.NormalizeAndValidate(); err != nil {
		t.Fatalf("NormalizeAndValidate: %v", err)
	}
	if s.UpdateRepo != "someone/else" {
		t.Fatalf("custom update_repo overwritten: %q", s.UpdateRepo)
	}
}
