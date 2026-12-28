package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/updater"
	config "github.com/dracula-q/protoM/apis/profile"
)

var profileRotationForTest = config.Rotation{Bytes: 1048576, Sec: 300, Streams: 32, HoldMs: 15, GraceSec: 10}

func writeV105DesktopSettings(t *testing.T, dir, profileID string) {
	t.Helper()
	raw := fmt.Sprintf(`{
  "version": 1,
  "selected_profile_id": %q,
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
      "root": {"kind":"split","axis":"vertical","ratio":0.6,"default_ratio":0.517,
        "first":{"kind":"tabs","tabs":["charts","logs"],"active_tab":"logs"},
        "second":{"kind":"split","axis":"horizontal","ratio":0.4,"default_ratio":0.5,
          "first":{"kind":"tabs","tabs":["stats"],"active_tab":"stats"},
          "second":{"kind":"tabs","tabs":["connections"],"active_tab":"connections"}}},
      "maximized_panel":"charts"
    },
    "chart_period_sec": 300,
    "chart_metric": "streams",
    "last_export_dir": "/tmp/synthetic-export"
  },
  "mascot": {"enabled":false,"roam_outside_header":false,"cursor_reaction":true,"reduced_motion":true,"autonomous_freq":"often","pos_x":123.5,"pos_y":64.25,"has_custom_pos":true}
}`, profileID)
	if err := os.WriteFile(filepath.Join(dir, settings.FileName), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestV105DesktopStateUpgradeOrdinarySavesAndRestart(t *testing.T) {
	dir := t.TempDir()
	backend := persistentMemoryWrapper{profiles.NewMemorySecretBackend()}
	ps, err := profiles.OpenStore(profiles.StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	if err := ps.EnsureLibrary(); err != nil {
		t.Fatal(err)
	}
	srv1, err := ps.AddServerFromLink(makeTestLink(t, "198.51.100.10:443", "Synth A"), "Synth A", "", []string{"eu"})
	if err != nil {
		t.Fatal(err)
	}
	srv2, err := ps.AddServerFromLink(makeTestLink(t, "198.51.100.20:443", "Synth B"), "Synth B", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	custom, err := ps.UpsertRuleSet(profiles.RuleSet{
		ID: "synthetic-own", Name: "Synthetic Own", Source: profiles.RuleSetSourceManual, Enabled: true,
		DefaultAction: profiles.RouteActionDirect, Domains: []string{"own.example"}, Suffixes: []string{"synthetic.example"},
		Keywords: []string{"synthkw"}, CIDRs: []string{"203.0.113.0/24"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ru, cn profiles.RuleSet
	for _, rs := range ps.ListRuleSets() {
		switch rs.ID {
		case profiles.BuiltinRuleSetBypassRUID:
			ru = rs.Clone()
		case profiles.BuiltinRuleSetBypassChinaID:
			cn = rs.Clone()
		}
	}
	if ru.ID == "" || cn.ID == "" {
		t.Fatal("built-in templates missing")
	}
	ru.Enabled = true
	ru.LocalEdited = true
	ru.Domains = append(ru.Domains, "user-added-ru.example")
	ru.LastFetchedAt = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	ru.LastBytes = 12345
	if _, err := ps.UpsertRuleSet(ru); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ps.SetRuleSetGloballyDisabled(profiles.BuiltinRuleSetBypassChinaID, true); err != nil {
		t.Fatal(err)
	}
	cn, err = ps.GetRuleSet(profiles.BuiltinRuleSetBypassChinaID)
	if err != nil {
		t.Fatal(err)
	}
	cn.LocalEdited = true
	cn.LastBytes = 55555
	cn.LastError = "temporary upstream error"
	if _, err := ps.UpsertRuleSet(cn); err != nil {
		t.Fatal(err)
	}
	failover := false
	blockQUIC := false
	prof, err := ps.CreateProfile(profiles.ProfileSpec{
		Name: "Synthetic Persist Profile", SubscriptionID: "sub-synthetic",
		ServerIDs: []string{srv1.ID, srv2.ID}, BalanceMode: "site", BalanceActive: 0,
		Failover: &failover, BlockQUIC: &blockQUIC, DisableUDP: true, IdleReapSec: 45, IdleJunkSec: 20,
		Rotation:           &profileRotationForTest,
		ModeDefaults:       profiles.ModeDefaults{DefaultMode: "tun", AllowEmptySOCKS5: true},
		DefaultRouteAction: profiles.RouteActionDirect,
		RoutingRules: []profiles.RouteRule{
			{ID: "r1", Enabled: true, Strict: true, MatchType: profiles.RouteMatchDomainSuffix, Value: "suffix.example", Action: profiles.RouteActionServer, ServerID: srv1.ID, ServerName: srv1.Name, Comment: "keep-r1"},
			{ID: "r2", Enabled: false, Strict: false, MatchType: profiles.RouteMatchCIDR, Value: "198.51.100.0/24", Action: profiles.RouteActionDirect, Comment: "disabled-rule"},
		},
		RuleSetIDs: []string{custom.ID, profiles.BuiltinRuleSetBypassLANID},
		RuleSetLinks: []profiles.ProfileRuleSetLink{
			{RuleSetID: custom.ID, Enabled: true, Action: profiles.RouteActionDirect},
			{RuleSetID: profiles.BuiltinRuleSetBypassLANID, Enabled: true, Action: profiles.RouteActionDirect},
		},
		RoutingLayers:  []profiles.RoutingLayer{{ID: "layer-synth", PresetID: profiles.PresetBypassRussia, Name: "Synthetic Layer", Enabled: true, RuleSetIDs: []string{profiles.BuiltinRuleSetBypassRUID}, CatchAllMode: profiles.LayerCatchAllInherit}},
		CatchAllSource: "profile",
		AppSplit:       profiles.AppSplitConfig{Mode: "exclude", Apps: []string{"org.example.app", "com.example.tool"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeV105DesktopSettings(t, dir, prof.ID)

	lb, err := NewLiveBackend(LiveBackendOptions{StateDir: dir, SecretBackend: backend, DisableAutoUpdateCheck: true})
	if err != nil {
		t.Fatalf("NewLiveBackend 1.0.8 on v1.0.5 state: %v", err)
	}
	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	if ui.loc.Lang != LangRU || ui.themeID != theme.ThemeLight || !ui.nav.compactPref || ui.nav.widthDp != 296 ||
		ui.overview.chartPeriodSec != 300 || ui.overview.chartMetric != chartMetricStreams || ui.activeProfileID != prof.ID || ui.selectedMode != core.ModeTUN {
		t.Fatalf("UI failed to restore v1.0.5 preferences: lang=%v theme=%s compact=%v width=%v chart=%d/%v profile=%q mode=%v",
			ui.loc.Lang, ui.themeID, ui.nav.compactPref, ui.nav.widthDp, ui.overview.chartPeriodSec, ui.overview.chartMetric, ui.activeProfileID, ui.selectedMode)
	}
	if ui.dock == nil || ui.dock.Root == nil || !ui.dock.Root.Vertical || ui.dock.Root.Ratio != 0.6 || ui.dock.Maximized != PanelCharts {
		t.Fatalf("dock hierarchy/maximized not restored: %+v", ui.dock)
	}
	if len(ui.dock.Root.First.Panels) != 2 || ui.dock.Root.First.Panels[0] != PanelCharts || ui.dock.Root.First.Panels[1] != PanelLogs || ui.dock.Root.First.ActiveTab != 1 {
		t.Fatalf("dock group/active tab not restored: %+v", ui.dock.Root.First)
	}
	if ui.prefs.Shoroh.Enabled || ui.prefs.Shoroh.RoamOutsideHeader || !ui.prefs.Shoroh.CursorReaction || !ui.prefs.Shoroh.ReducedMotion ||
		ui.prefs.Shoroh.AutonomousFreq != settings.ShorohFreqOften || !ui.prefs.Shoroh.HasCustomPos || ui.prefs.Shoroh.PosX != 123.5 {
		t.Fatalf("mascot preferences not restored: %+v", ui.prefs.Shoroh)
	}

	// Normal UI save: leave maximized view, switch active tab in grouped leaf (Charts),
	// switch compact active tab (Logs), then maximize Charts again.
	ui.dock.ToggleMaximize(PanelCharts)
	ui.persistWorkspacePrefs()
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.dock.tabClicks[PanelCharts].Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.dock.Root.First.ActiveTab != 0 {
		t.Fatalf("grouped active tab click not applied: %+v", ui.dock.Root.First)
	}
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.dock.tabClicks[PanelLogs].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.dock.CompactActive != PanelLogs {
		t.Fatalf("compact active tab not selected: %q", ui.dock.CompactActive)
	}
	ui.dock.ToggleMaximize(PanelCharts)
	ui.persistWorkspacePrefs()

	// Normal Profiles editor save must not clobber rules, links, layers, AppSplit or secrets metadata.
	ui.Navigate(PageProfiles)
	ui.loadProfileIntoDraft(prof.ID)
	ui.profilesPage.nameEd.SetText("Renamed After Update")
	ui.saveProfileDraft(testNow, lb.Snapshot())
	if ui.profilesPage.draftErr != "" {
		t.Fatalf("profile save failed: %s", ui.profilesPage.draftErr)
	}
	// Normal Routes save must preserve disabled/existing rules and add the new one.
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = prof.ID
	ui.syncRoutesSelection()
	ui.addQuickZoneRule(testNow, ".рф", lb.Snapshot())
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("routes save failed: %s", ui.routesPage.rulesDraftErr)
	}

	// Normal RuleSet edit/save must preserve built-in metadata, including GloballyDisabled/LocalEdited.
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ensureClickMap(ui.routesPage.setEditClicks, profiles.BuiltinRuleSetBypassChinaID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.selectedSetID != profiles.BuiltinRuleSetBypassChinaID || !ui.routesPage.setDetailsOpen {
		t.Fatalf("rule set editor did not open: id=%q open=%v", ui.routesPage.selectedSetID, ui.routesPage.setDetailsOpen)
	}
	ui.routesPage.setLinesEd.SetText(ui.routesPage.setLinesEd.Text() + "\nadded-after-108.example")
	ui.routesPage.setSaveBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("rule set save failed: %s", ui.routesPage.setErr)
	}

	if err := lb.Close(); err != nil {
		t.Fatal(err)
	}

	// Restart: reopen settings and profile storage directly and verify persisted state.
	st2, err := settings.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	got := st2.Get()
	if got.SelectedProfileID != prof.ID || got.SelectedMode != settings.ModeTUN || !got.Autostart || !got.AutoConnect || !got.MinimizeToTray || !got.KillSwitch ||
		got.Language != settings.LangRU || got.Theme != settings.ThemeLight || got.RuleSetMirror != settings.RuleSetMirrorJSDelivrCF || got.AutoUpdateCheck ||
		got.UpdateRepo != "synthetic/repo" || got.UpdateEndpoint != "https://example.invalid/manifest.json" || got.SkippedVersion != "v1.0.8" ||
		got.MTU != settings.DefaultMTU || got.DesktopTunMTU != 0 || got.EffectiveDesktopTunMTU() != settings.DefaultDesktopTunMTU {
		t.Fatalf("settings lost after ordinary saves: %+v", got)
	}
	if got.SplitTunnel.Mode != settings.SplitTunnelExclude || !slices.Equal(got.SplitTunnel.Domains, []string{"split.example", "corp.example"}) ||
		!slices.Equal(got.SplitTunnel.CIDRs, []string{"10.20.0.0/16"}) || !slices.Equal(got.SplitTunnel.Apps, []string{"org.example.app"}) {
		t.Fatalf("split tunnel lost: %+v", got.SplitTunnel)
	}
	if len(got.Subscriptions) != 1 || got.Subscriptions[0].ID != "sub-synthetic" || got.Subscriptions[0].Upload != 10 || got.Subscriptions[0].Total != 30 {
		t.Fatalf("subscriptions lost: %+v", got.Subscriptions)
	}
	ws := got.Workspace
	if !ws.CompactSidebar || ws.SidebarWidthDp != 296 || ws.ChartPeriodSec != 300 || ws.ChartMetric != settings.ChartMetricStreams || ws.LastExportDir != "/tmp/synthetic-export" ||
		ws.Dock.CompactActivePanel != settings.PanelLogs || ws.Dock.MaximizedPanel != settings.PanelCharts || ws.Dock.Root == nil || math.Abs(ws.Dock.Root.Ratio-0.6) > 1e-6 ||
		!slices.Equal(ws.Dock.Root.First.Tabs, []string{settings.PanelCharts, settings.PanelLogs}) || ws.Dock.Root.First.ActiveTab != settings.PanelCharts {
		t.Fatalf("workspace/dock lost after saves: %+v", ws)
	}
	if sh := got.Shoroh; sh.Enabled || sh.RoamOutsideHeader || !sh.CursorReaction || !sh.ReducedMotion || sh.AutonomousFreq != settings.ShorohFreqOften || !sh.HasCustomPos || sh.PosX != 123.5 || sh.PosY != 64.25 {
		t.Fatalf("mascot preferences lost: %+v", sh)
	}

	ps2, err := profiles.OpenStore(profiles.StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := ps2.GetMeta(prof.ID)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "Renamed After Update" || meta.SubscriptionID != "sub-synthetic" || meta.Failover == nil || *meta.Failover ||
		meta.BlockQUIC == nil || *meta.BlockQUIC || !meta.DisableUDP || meta.IdleReapSec != 45 || meta.IdleJunkSec != 20 ||
		meta.Rotation == nil || meta.Rotation.Sec != profileRotationForTest.Sec || meta.DefaultRouteAction != profiles.RouteActionDirect || meta.CatchAllSource != "profile" {
		t.Fatalf("profile fields lost after ordinary saves: %+v", meta)
	}
	if !slices.Equal(meta.RuleSetIDs, []string{"synthetic-own", profiles.BuiltinRuleSetBypassLANID}) {
		t.Fatalf("profile rule_set_ids order lost: %v", meta.RuleSetIDs)
	}
	if len(meta.RuleSetLinks) != 2 || meta.RuleSetLinks[0].RuleSetID != "synthetic-own" || meta.RuleSetLinks[0].Action != profiles.RouteActionDirect ||
		meta.RuleSetLinks[1].RuleSetID != profiles.BuiltinRuleSetBypassLANID || !meta.RuleSetLinks[1].Enabled {
		t.Fatalf("profile rule_set_links lost: %+v", meta.RuleSetLinks)
	}
	if len(meta.RoutingLayers) != 1 || meta.RoutingLayers[0].ID != "layer-synth" || !meta.RoutingLayers[0].Enabled || !slices.Equal(meta.RoutingLayers[0].RuleSetIDs, []string{profiles.BuiltinRuleSetBypassRUID}) {
		t.Fatalf("profile layers lost: %+v", meta.RoutingLayers)
	}
	if meta.AppSplit.Mode != "exclude" || !slices.Equal(meta.AppSplit.Apps, []string{"org.example.app", "com.example.tool"}) {
		t.Fatalf("profile app split lost: %+v", meta.AppSplit)
	}
	if len(meta.RoutingRules) != 3 || meta.RoutingRules[0].ID != "r1" || meta.RoutingRules[0].Comment != "keep-r1" || meta.RoutingRules[0].Strict != true ||
		meta.RoutingRules[1].ID != "r2" || meta.RoutingRules[1].Enabled || meta.RoutingRules[1].MatchType != profiles.RouteMatchCIDR ||
		meta.RoutingRules[2].Value != "xn--p1ai" {
		t.Fatalf("profile routing rules lost/reordered: %+v", meta.RoutingRules)
	}
	loaded, err := ps2.Load(prof.ID)
	if err != nil {
		t.Fatalf("load encrypted profile after saves: %v", err)
	}
	if loaded.Config.Balance.Mode != "site" || loaded.Config.Balance.Active != 0 || loaded.Config.QUICBlocked() || !loaded.Config.DisableUDP || loaded.Config.IdleReapSec != 45 {
		t.Fatalf("decrypted profile config lost: %+v", loaded.Config)
	}
	sets := map[string]profiles.RuleSet{}
	for _, rs := range ps2.ListRuleSets() {
		sets[rs.ID] = rs
	}
	own := sets["synthetic-own"]
	if !own.Enabled || !slices.Equal(own.Domains, []string{"own.example"}) || !slices.Equal(own.Suffixes, []string{"synthetic.example"}) ||
		!slices.Equal(own.Keywords, []string{"synthkw"}) || !slices.Equal(own.CIDRs, []string{"203.0.113.0/24"}) {
		t.Fatalf("custom rule set lost: %+v", own)
	}
	ruAfter := sets[profiles.BuiltinRuleSetBypassRUID]
	if !ruAfter.Enabled || !ruAfter.LocalEdited || ruAfter.LastBytes != 12345 || ruAfter.LastFetchedAt.IsZero() || len(ruAfter.SourceParts) == 0 || !slices.Contains(ruAfter.Domains, "user-added-ru.example") {
		t.Fatalf("built-in RU metadata lost: %+v", ruAfter)
	}
	cnAfter := sets[profiles.BuiltinRuleSetBypassChinaID]
	if !cnAfter.GloballyDisabled || !cnAfter.LocalEdited || cnAfter.LastBytes != 55555 || cnAfter.LastError != "temporary upstream error" ||
		len(cnAfter.SourceParts) != 2 || cnAfter.Country != "CN" || !slices.Contains(cnAfter.Suffixes, "added-after-108.example") {
		t.Fatalf("built-in CN metadata lost on ruleset edit: %+v", cnAfter)
	}

	// Second launch through LiveBackend/UI after saves must restore the updated UI state.
	lb2, err := NewLiveBackend(LiveBackendOptions{StateDir: dir, SecretBackend: backend, DisableAutoUpdateCheck: true})
	if err != nil {
		t.Fatalf("second NewLiveBackend: %v", err)
	}
	defer lb2.Close()
	ui2, err := NewUI(lb2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ui2.loc.Lang != LangRU || ui2.themeID != theme.ThemeLight || ui2.nav.widthDp != 296 || !ui2.nav.compactPref ||
		ui2.dock.Root.First.ActiveTab != 0 || ui2.dock.CompactActive != PanelLogs || ui2.overview.chartPeriodSec != 300 || ui2.overview.chartMetric != chartMetricStreams ||
		ui2.activeProfileID != prof.ID || ui2.prefs.Shoroh.Enabled {
		t.Fatalf("second launch UI restore lost state: lang=%v theme=%s width=%v compact=%v activeTab=%d compactActive=%q chart=%d/%v",
			ui2.loc.Lang, ui2.themeID, ui2.nav.widthDp, ui2.nav.compactPref, ui2.dock.Root.First.ActiveTab, ui2.dock.CompactActive, ui2.overview.chartPeriodSec, ui2.overview.chartMetric)
	}
}

func TestMTUSaveAndUpdateCheckPreserveMainScreenSettings(t *testing.T) {
	dir := t.TempDir()
	st, err := settings.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Update(func(s *settings.Settings) error {
		s.AutoUpdateCheck = true
		s.DesktopTunMTU = 0
		s.Workspace.CompactSidebar = true
		s.Workspace.SidebarWidthDp = 296
		s.Workspace.ChartPeriodSec = 300
		s.Workspace.ChartMetric = settings.ChartMetricStreams
		s.Workspace.LastExportDir = "/tmp/synthetic-export"
		s.Workspace.Dock.Root = &settings.DockNode{
			Kind: settings.DockNodeSplit, Axis: settings.DockSplitVertical, Ratio: 0.6, DefaultRatio: 0.6,
			First:  &settings.DockNode{Kind: settings.DockNodeTabs, Tabs: []string{settings.PanelCharts, settings.PanelLogs}, ActiveTab: settings.PanelLogs},
			Second: &settings.DockNode{Kind: settings.DockNodeTabs, Tabs: []string{settings.PanelStats, settings.PanelConnections}, ActiveTab: settings.PanelConnections},
		}
		s.Workspace.Dock.MaximizedPanel = settings.PanelCharts
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.0.2", "body": "notes"})
	}))
	defer srv.Close()
	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	backend := persistentMemoryWrapper{profiles.NewMemorySecretBackend()}
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          backend,
		UpdateChecker:          checker,
		CurrentVersion:         "1.0.0",
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()
	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.dset.mtuEd.SetText("1280")
	if !ui.saveMTUSetting(testNow) {
		t.Fatalf("saveMTUSetting failed: %q", ui.dset.mtuErrKey)
	}
	if _, err := lb.CheckForUpdate(context.Background()); err != nil {
		t.Fatalf("CheckForUpdate: %v", err)
	}

	reloaded, err := settings.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	ws := got.Workspace
	if !ws.CompactSidebar || ws.SidebarWidthDp != 296 || ws.ChartPeriodSec != 300 || ws.ChartMetric != settings.ChartMetricStreams ||
		ws.LastExportDir != "/tmp/synthetic-export" || ws.Dock.MaximizedPanel != settings.PanelCharts ||
		ws.Dock.Root == nil || ws.Dock.Root.Ratio != 0.6 ||
		!slices.Equal(ws.Dock.Root.First.Tabs, []string{settings.PanelCharts, settings.PanelLogs}) ||
		ws.Dock.Root.First.ActiveTab != settings.PanelLogs {
		t.Fatalf("main-screen settings overwritten by MTU/update writes: %+v", ws)
	}
	if got.DesktopTunMTU != 1280 || got.EffectiveDesktopTunMTU() != 1280 || got.LastUpdateCheck.IsZero() {
		t.Fatalf("MTU/update fields missing: desktopMTU=%d lastCheck=%v", got.DesktopTunMTU, got.LastUpdateCheck)
	}
}

func TestDesktopStateDirFallbackRejectsEphemeralLocation(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", "")
	t.Setenv("LOCALAPPDATA", "")
	_, err := NewLiveBackend(LiveBackendOptions{
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
	})
	if err == nil || !strings.Contains(err.Error(), "state-dir") {
		t.Fatalf("expected explicit state-dir error instead of ephemeral temp fallback, got %v", err)
	}
}

func TestDesktopRuleSetRemoteApplyMetadataPersistsAcrossFramesAndSave(t *testing.T) {
	lb, _ := newV3TestLiveBackend(t)
	defer lb.Close()
	rs, err := lb.store.UpsertRuleSet(profiles.RuleSet{
		ID: "remote-meta", Name: "Remote Meta", Source: profiles.RuleSetSourceRemote,
		DefaultAction: profiles.RouteActionDirect, RemoteURL: "https://example.invalid/rules.txt", Suffixes: []string{"old.example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	ui.loadRuleSetIntoEditor(rs)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.setRemotePreview = &remoteRuleSetPreview{
		url: "https://example.invalid/rules.txt", added: 1, linesText: "remote-added.example",
		fetchedAt: testNow, sourceVersion: "remote-2026-12-27", sourceLicense: "MIT", coverageNote: "Downloaded test DB",
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.setRemoteApplyBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 1440, 900, 1.0) // idle frame must not roll back applied download metadata
	ui.routesPage.setSaveBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("save failed: %s", ui.routesPage.setErr)
	}
	saved, err := lb.store.GetRuleSet("remote-meta")
	if err != nil {
		t.Fatal(err)
	}
	if !saved.LastFetchedAt.Equal(testNow) || saved.SourceVersion != "remote-2026-12-27" || saved.SourceLicense != "MIT" ||
		saved.CoverageNote != "Downloaded test DB" || !slices.Equal(saved.Suffixes, []string{"remote-added.example"}) {
		t.Fatalf("remote apply metadata lost on save: %+v", saved)
	}
}
