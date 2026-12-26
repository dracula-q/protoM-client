package settings

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func collectTreePanels(n *DockNode) []string {
	if n == nil {
		return nil
	}
	if n.Kind == DockNodeTabs {
		return slices.Clone(n.Tabs)
	}
	out := collectTreePanels(n.First)
	out = append(out, collectTreePanels(n.Second)...)
	return out
}

func TestLegacySettingsJSONMigratesWorkspaceAndShorohLosslessly(t *testing.T) {
	dir := t.TempDir()
	legacyJSON := `{
  "version": 1,
  "selected_profile_id": "legacy-prof",
  "selected_mode": "tun",
  "kill_switch": true,
  "language": "ru",
  "split_tunnel": {"mode": "exclude", "domains": ["local.test"]},
  "auto_update_check": true,
  "update_repo": "legacy/custom-client"
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy settings.json: %v", err)
	}

	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open legacy settings: %v", err)
	}
	got := st.Get()
	if got.SelectedProfileID != "legacy-prof" || got.SelectedMode != ModeTUN || !got.KillSwitch || got.Language != LangRU {
		t.Fatalf("legacy fields lost: %+v", got)
	}
	if got.Workspace.Window.Width != DefaultWindowWidth || got.Workspace.Window.Height != DefaultWindowHeight {
		t.Fatalf("unexpected default window size: %+v", got.Workspace.Window)
	}
	panels := collectTreePanels(got.Workspace.Dock.Root)
	if !slices.Equal(panels, AllPanelIDs) {
		t.Fatalf("default dock panels = %v, want %v", panels, AllPanelIDs)
	}
	if !got.Shoroh.Enabled || !got.Shoroh.RoamOutsideHeader || !got.Shoroh.CursorReaction || got.Shoroh.ReducedMotion || got.Shoroh.AutonomousFreq != ShorohFreqSometimes {
		t.Fatalf("default shoroh mismatch on legacy load: %+v", got.Shoroh)
	}
}

func TestShorohAndWorkspaceFalseBooleansRoundTripAndDockRepair(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Turn OFF default-true booleans and customize dock + window + shoroh position.
	_, err = st.Update(func(s *Settings) error {
		s.Workspace.CompactSidebar = true
		s.Workspace.Window = WindowGeometry{
			Width:     1600,
			Height:    1000,
			X:         120,
			Y:         80,
			HasPos:    true,
			Maximized: true,
		}
		s.Workspace.ChartPeriodSec = 300
		s.Workspace.ChartMetric = ChartMetricStreams
		// Merge Connections + Logs into one tab group and hide Stats.
		s.Workspace.Dock = DockLayout{
			HiddenPanels:   []string{PanelStats},
			MaximizedPanel: PanelCharts,
			Root: &DockNode{
				Kind:         DockNodeSplit,
				Axis:         DockSplitVertical,
				Ratio:        0.6,
				DefaultRatio: 0.5,
				First: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelCharts},
					ActiveTab: PanelCharts,
				},
				Second: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelConnections, PanelLogs},
					ActiveTab: PanelLogs,
				},
			},
		}
		s.Shoroh = ShorohSettings{
			Enabled:           false,
			RoamOutsideHeader: false,
			CursorReaction:    false,
			ReducedMotion:     true,
			AutonomousFreq:    ShorohFreqNever,
			PosX:              42.5,
			PosY:              19.0,
			HasCustomPos:      true,
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	// Reopen from disk and verify false booleans were NOT clobbered by Default()!
	reopened, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := reopened.Get()
	if got.Shoroh.Enabled || got.Shoroh.RoamOutsideHeader || got.Shoroh.CursorReaction || !got.Shoroh.ReducedMotion || got.Shoroh.AutonomousFreq != ShorohFreqNever {
		t.Fatalf("Shoroh booleans clobbered after reopen: %+v", got.Shoroh)
	}
	if !got.Shoroh.HasCustomPos || got.Shoroh.PosX != 42.5 || got.Shoroh.PosY != 19.0 {
		t.Fatalf("Shoroh custom pos lost: %+v", got.Shoroh)
	}
	if !got.Workspace.CompactSidebar || !got.Workspace.Window.Maximized || got.Workspace.Window.Width != 1600 || got.Workspace.ChartMetric != ChartMetricStreams {
		t.Fatalf("Workspace settings mismatch: %+v", got.Workspace)
	}
	if got.Workspace.Dock.MaximizedPanel != PanelCharts || !slices.Equal(got.Workspace.Dock.HiddenPanels, []string{PanelStats}) {
		t.Fatalf("Dock hidden/maximized mismatch: %+v", got.Workspace.Dock)
	}

	// Verify Clone deep isolation on Dock tree.
	got.Workspace.Dock.Root.Second.Tabs[0] = "mutated"
	got.Workspace.Dock.HiddenPanels[0] = "mutated"
	fresh := reopened.Get()
	if fresh.Workspace.Dock.Root.Second.Tabs[0] != PanelConnections || fresh.Workspace.Dock.HiddenPanels[0] != PanelStats {
		t.Fatalf("DockLayout Clone leaked internal slice")
	}

	// Test hiding ALL 4 panels (including the last one) and then RestoreHiddenPanels.
	var d DockLayout = DefaultDockLayout()
	for _, pid := range AllPanelIDs {
		d.SetPanelHidden(pid, true)
	}
	if d.Root != nil || len(d.HiddenPanels) != 4 {
		t.Fatalf("after hiding all panels: root=%+v hidden=%v", d.Root, d.HiddenPanels)
	}
	d.RestoreHiddenPanels()
	restoredPanels := collectTreePanels(d.Root)
	for _, pid := range AllPanelIDs {
		if !slices.Contains(restoredPanels, pid) {
			t.Fatalf("panel %q missing after RestoreHiddenPanels: %v", pid, restoredPanels)
		}
	}

	// Test corrupted dock tree recovery (duplicate panels, unknown panel, missing panels, NaN ratio).
	corrupted := DockLayout{
		Root: &DockNode{
			Kind:  DockNodeSplit,
			Axis:  "diagonal-invalid",
			Ratio: math.NaN(),
			First: &DockNode{
				Kind:      DockNodeTabs,
				Tabs:      []string{PanelCharts, "unknown-ghost", PanelCharts},
				ActiveTab: "unknown-ghost",
			},
			Second: &DockNode{
				Kind: DockNodeTabs,
				Tabs: []string{},
			},
		},
	}
	corrupted.NormalizeAndRepair()
	repairedPanels := collectTreePanels(corrupted.Root)
	if len(repairedPanels) != len(AllPanelIDs) {
		t.Fatalf("repaired panels len = %d (%v), want 4", len(repairedPanels), repairedPanels)
	}
	for _, pid := range AllPanelIDs {
		if !slices.Contains(repairedPanels, pid) {
			t.Fatalf("panel %q lost after corruption repair: %v", pid, repairedPanels)
		}
	}

	// Invalid enum rejections.
	if _, err := reopened.Update(func(s *Settings) error {
		s.Shoroh.AutonomousFreq = "chaotic"
		return nil
	}); !errors.Is(err, ErrInvalidShorohFreq) {
		t.Fatalf("expected ErrInvalidShorohFreq, got %v", err)
	}
	if _, err := reopened.Update(func(s *Settings) error {
		s.Workspace.ChartMetric = "packets_bogus"
		return nil
	}); !errors.Is(err, ErrInvalidChartMetric) {
		t.Fatalf("expected ErrInvalidChartMetric, got %v", err)
	}
}

func TestMascotSettingsLegacyShorohMigration(t *testing.T) {
	dir := t.TempDir()
	// Simulate a pre-migration settings.json using the legacy "shoroh" key.
	legacyJSON := `{
  "version": 1,
  "selected_mode": "local",
  "language": "ru",
  "theme": "light",
  "workspace": {
    "last_export_dir": "/tmp/exports"
  },
  "shoroh": {
    "enabled": false,
    "roam_outside_header": false,
    "cursor_reaction": true,
    "reduced_motion": true,
    "autonomous_freq": "often",
    "pos_x": 123.5,
    "pos_y": 64.25,
    "has_custom_pos": true
  }
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open legacy settings: %v", err)
	}
	got := st.Get()
	if got.Shoroh.Enabled || got.Shoroh.RoamOutsideHeader || !got.Shoroh.CursorReaction || !got.Shoroh.ReducedMotion {
		t.Fatalf("legacy shoroh flags not migrated losslessly: %+v", got.Shoroh)
	}
	if got.Shoroh.AutonomousFreq != ShorohFreqOften || !got.Shoroh.HasCustomPos || got.Shoroh.PosX != 123.5 || got.Shoroh.PosY != 64.25 {
		t.Fatalf("legacy shoroh fields not migrated losslessly: %+v", got.Shoroh)
	}
	if got.Workspace.LastExportDir != "/tmp/exports" {
		t.Fatalf("LastExportDir = %q, want /tmp/exports", got.Workspace.LastExportDir)
	}

	// Persisting writes the new "mascot" key and preserves every preference on reload.
	if _, err := st.Update(func(s *Settings) error {
		s.Shoroh.CursorReaction = false
		return nil
	}); err != nil {
		t.Fatalf("Update migrated settings: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("read persisted settings: %v", err)
	}
	if !strings.Contains(string(raw), `"mascot"`) {
		t.Fatalf("expected persisted settings.json to contain \"mascot\" key, got:\n%s", string(raw))
	}
	st2, err := Open(dir, false)
	if err != nil {
		t.Fatalf("reopen migrated settings: %v", err)
	}
	got2 := st2.Get()
	if got2.Shoroh.Enabled || got2.Shoroh.CursorReaction || !got2.Shoroh.ReducedMotion || got2.Shoroh.AutonomousFreq != ShorohFreqOften || got2.Shoroh.PosX != 123.5 {
		t.Fatalf("migrated mascot settings lost after reload: %+v", got2.Shoroh)
	}
}
