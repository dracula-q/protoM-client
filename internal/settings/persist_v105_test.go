package settings

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestV105DesktopSettingsLoadResaveAndCompactActivePanel(t *testing.T) {
	dir := t.TempDir()
	// Exact v1.0.5 settings.json shape (no mtu field, mascot key, dock without compact_active_panel).
	legacy := `{
  "version": 1,
  "selected_profile_id": "profile-v105",
  "selected_mode": "tun",
  "autostart": true,
  "auto_connect": true,
  "minimize_to_tray": true,
  "kill_switch": true,
  "language": "ru",
  "theme": "light",
  "rule_set_mirror": "jsdelivr_cf",
  "split_tunnel": {"mode":"exclude","domains":["split.example","corp.example"],"cidrs":["10.20.0.0/16"],"apps":["org.example.app"]},
  "subscriptions": [{"id":"sub-synthetic","name":"Synthetic Sub","url":"https://example.invalid/sub","auto_update":true,"interval_hours":12,"last_updated":"2026-12-27T12:34:56Z","upload":10,"download":20,"total":30,"expire":1900000000}],
  "auto_update_check": false,
  "update_repo": "synthetic/repo",
  "update_endpoint": "https://example.invalid/manifest.json",
  "skipped_version": "v1.0.8",
  "last_update_check": "2026-12-27T12:34:56Z",
  "workspace": {
    "compact_sidebar": true,
    "sidebar_width_dp": 296,
    "window": {"width":1600,"height":1000,"x":120,"y":80,"has_pos":true,"maximized":true},
    "dock": {
      "root": {
        "kind":"split","axis":"vertical","ratio":0.6,"default_ratio":0.517,
        "first":{"kind":"tabs","tabs":["charts","logs"],"active_tab":"logs"},
        "second":{"kind":"split","axis":"horizontal","ratio":0.4,"default_ratio":0.5,
          "first":{"kind":"tabs","tabs":["stats"],"active_tab":"stats"},
          "second":{"kind":"tabs","tabs":["connections"],"active_tab":"connections"}}
      },
      "maximized_panel":"charts"
    },
    "chart_period_sec": 300,
    "chart_metric": "streams",
    "last_export_dir": "/tmp/synthetic-export"
  },
  "mascot": {"enabled":false,"roam_outside_header":false,"cursor_reaction":true,"reduced_motion":true,"autonomous_freq":"often","pos_x":123.5,"pos_y":64.25,"has_custom_pos":true}
}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir, false)
	if err != nil {
		t.Fatalf("Open v1.0.5 settings: %v", err)
	}
	got := st.Get()
	if got.SelectedProfileID != "profile-v105" || got.SelectedMode != ModeTUN || !got.Autostart || !got.AutoConnect || !got.MinimizeToTray || !got.KillSwitch ||
		got.Language != LangRU || got.Theme != ThemeLight || got.RuleSetMirror != RuleSetMirrorJSDelivrCF || got.AutoUpdateCheck ||
		got.UpdateRepo != "synthetic/repo" || got.UpdateEndpoint != "https://example.invalid/manifest.json" || got.SkippedVersion != "v1.0.8" ||
		!got.LastUpdateCheck.Equal(time.Date(2026, 12, 27, 12, 34, 56, 0, time.UTC)) || got.MTU != DefaultMTU ||
		got.DesktopTunMTU != 0 || got.EffectiveDesktopTunMTU() != DefaultDesktopTunMTU {
		t.Fatalf("v1.0.5 top-level settings lost: %+v", got)
	}
	if got.SplitTunnel.Mode != SplitTunnelExclude || len(got.SplitTunnel.Domains) != 2 || len(got.SplitTunnel.CIDRs) != 1 || len(got.SplitTunnel.Apps) != 1 {
		t.Fatalf("split tunnel lost: %+v", got.SplitTunnel)
	}
	if len(got.Subscriptions) != 1 || got.Subscriptions[0].ID != "sub-synthetic" || got.Subscriptions[0].Upload != 10 || got.Subscriptions[0].Total != 30 {
		t.Fatalf("subscriptions lost: %+v", got.Subscriptions)
	}
	ws := got.Workspace
	if !ws.CompactSidebar || ws.SidebarWidthDp != 296 || ws.ChartPeriodSec != 300 || ws.ChartMetric != ChartMetricStreams || ws.LastExportDir != "/tmp/synthetic-export" ||
		ws.Window.Width != 1600 || ws.Window.Height != 1000 || ws.Window.X != 120 || ws.Window.Y != 80 || !ws.Window.HasPos || !ws.Window.Maximized {
		t.Fatalf("workspace lost: %+v", ws)
	}
	if ws.Dock.MaximizedPanel != PanelCharts || ws.Dock.CompactActivePanel != PanelCharts || ws.Dock.Root == nil || ws.Dock.Root.Axis != DockSplitVertical || ws.Dock.Root.Ratio != 0.6 ||
		len(ws.Dock.Root.First.Tabs) != 2 || ws.Dock.Root.First.Tabs[0] != PanelCharts || ws.Dock.Root.First.Tabs[1] != PanelLogs || ws.Dock.Root.First.ActiveTab != PanelLogs {
		t.Fatalf("dock hierarchy/active lost: %+v", ws.Dock)
	}
	sh := got.Shoroh
	if sh.Enabled || sh.RoamOutsideHeader || !sh.CursorReaction || !sh.ReducedMotion || sh.AutonomousFreq != ShorohFreqOften || !sh.HasCustomPos || sh.PosX != 123.5 || sh.PosY != 64.25 {
		t.Fatalf("mascot settings lost: %+v", sh)
	}

	// Ordinary save from 1.0.8: update one preference and compact active panel; all legacy fields must survive.
	if _, err := st.Update(func(s *Settings) error {
		s.Language = LangEN
		s.Workspace.Dock.CompactActivePanel = PanelLogs
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	re, err := Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	after := re.Get()
	if after.Language != LangEN || after.Workspace.Dock.CompactActivePanel != PanelLogs || after.Workspace.Dock.Root.First.ActiveTab != PanelLogs ||
		after.Workspace.ChartPeriodSec != 300 || after.Workspace.ChartMetric != ChartMetricStreams || after.Shoroh.Enabled ||
		after.SplitTunnel.Domains[1] != "corp.example" || after.Subscriptions[0].Name != "Synthetic Sub" || after.SelectedProfileID != "profile-v105" ||
		after.KillSwitch != true || after.AutoUpdateCheck != false || after.MTU != DefaultMTU ||
		after.DesktopTunMTU != 0 || after.EffectiveDesktopTunMTU() != DefaultDesktopTunMTU {
		t.Fatalf("ordinary 1.0.8 save lost v1.0.5 fields: %+v", after)
	}
}
