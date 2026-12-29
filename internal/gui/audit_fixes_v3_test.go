package gui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func newV3TestLiveBackend(t *testing.T) (*LiveBackend, ProfileSummary) {
	t.Helper()
	dir := t.TempDir()
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          profiles.NewMemorySecretBackend(),
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	t.Cleanup(func() { _ = lb.Close() })

	l1 := makeTestLink(t, "198.51.100.11:443", "Amsterdam")
	l2 := makeTestLink(t, "198.51.100.12:443", "Helsinki")
	rawBytes, err := json.Marshal(map[string]any{
		"socks5": "127.0.0.1:1089",
		"links":  []string{l1, l2},
		"balance": map[string]any{
			"mode": "single",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := lb.ImportProfile("Home", rawBytes, false, false)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}
	return lb, ps
}

// TestBug1_RouteCheckParityWithBypassVPN verifies the exact user-reported Bug 1:
// adding bypass.example in Bypass VPN (exclude mode) causes BOTH Route Check
// (runRouteDryRunTest / buildRoutingConfigFromDraft) AND runtime LiveBackend
// (buildCoreRoutingConfig) to evaluate bypass.example as Direct (100% parity).
func TestBug1_RouteCheckParityWithBypassVPN(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)

	if err := lb.SetSplitTunnel(settings.SplitTunnelSettings{
		Mode:    settings.SplitTunnelExclude,
		Domains: []string{"bypass.example"},
	}); err != nil {
		t.Fatalf("SetSplitTunnel: %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// 1. Dry-run Route Check in UI must return Direct ("Напрямую") and mention Bypass VPN.
	ui.routesPage.testEd.SetText("bypass.example")
	ui.runRouteDryRunTest(lb.Snapshot(), "single")
	if !strings.Contains(ui.routesPage.testResult, ui.t("conn.direct")) {
		t.Fatalf("Bug 1 regression: UI Route Check for bypass.example = %q, want %q", ui.routesPage.testResult, ui.t("conn.direct"))
	}
	if !strings.Contains(ui.routesPage.testResult, ui.t("routes.reasonBypassVPN")) {
		t.Fatalf("Bug 1: expected Bypass VPN reason in Route Check result, got %q", ui.routesPage.testResult)
	}

	// 2. Runtime LiveBackend.buildCoreRoutingConfig must evaluate identically!
	meta, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	splitCfg := settingsToCoreSplitTunnel(lb.GetSettings().SplitTunnel)
	rtCfg := lb.buildCoreRoutingConfig(meta, splitCfg)
	if rtCfg == nil {
		t.Fatal("Bug 1 regression: buildCoreRoutingConfig returned nil when Bypass VPN exclude is configured")
	}
	rtDec, err := core.EvaluateRoute(*rtCfg, core.RouteTarget{Network: "tcp", Host: "bypass.example"})
	if err != nil {
		t.Fatalf("EvaluateRoute(runtime): %v", err)
	}
	draftCfg := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	dryDec, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "bypass.example"})
	if err != nil {
		t.Fatalf("EvaluateRoute(dry-run): %v", err)
	}
	if rtDec.Action != core.RouteActionDirect || dryDec.Action != core.RouteActionDirect {
		t.Fatalf("Bug 1 parity mismatch: runtime=%q dry-run=%q (want direct)", rtDec.Action, dryDec.Action)
	}

	// Non-bypassed domain must still go through VPN in both.
	rtOther, _ := core.EvaluateRoute(*rtCfg, core.RouteTarget{Network: "tcp", Host: "other.example"})
	dryOther, _ := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "other.example"})
	if rtOther.Action != core.RouteActionProxy || dryOther.Action != core.RouteActionProxy {
		t.Fatalf("expected other.example -> proxy in both, got runtime=%q dry-run=%q", rtOther.Action, dryOther.Action)
	}
}

// TestBug2_RuleSetStatusSyncAndDisabledNoRoute verifies the exact user-reported Bug 2:
//  1. Bypass Iran attached to profile with Enabled: false -> UI status is Attached (off),
//     NOT Active, AND neither dry-run nor runtime routes example.ir Direct!
//  2. Attaching/enabling switches UI status to Active AND routes example.ir Direct in both!
//  3. Detaching switches UI status to Not attached AND stops routing example.ir Direct!
func TestBug2_RuleSetStatusSyncAndDisabledNoRoute(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)

	// Attach Bypass Iran directly via PatchProfile while leaving Enabled == false.
	attachOnly := []string{profiles.BuiltinRuleSetBypassIranID}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{
		RuleSetIDs: &attachOnly,
	}); err != nil {
		t.Fatalf("PatchProfile: %v", err)
	}
	if _, err := lb.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, false); err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.routesPage.tab = routesTabLists
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	var iranRS profiles.RuleSet
	for _, rs := range lb.ListRuleSets() {
		if rs.ID == profiles.BuiltinRuleSetBypassIranID {
			iranRS = rs
			break
		}
	}
	meta, _ := lb.store.GetMeta(ps.ID)

	// Status MUST be attached_disabled ("В профиле (выкл.)"), NOT active.
	stKey, stLbl := ui.ruleSetStatusForUI(iranRS, meta)
	if stKey != profiles.RuleSetStatusAttachedDisabled || stLbl != ui.t("sets.statusAttachedOff") {
		t.Fatalf("Bug 2 regression: status=(%q, %q), want (%q, %q)", stKey, stLbl, profiles.RuleSetStatusAttachedDisabled, ui.t("sets.statusAttachedOff"))
	}

	// Neither runtime nor dry-run may route example.ir Direct while Enabled == false!
	rtCfg := lb.buildCoreRoutingConfig(meta, core.SplitTunnelConfig{})
	if rtCfg != nil {
		dec, err := core.EvaluateRoute(*rtCfg, core.RouteTarget{Network: "tcp", Host: "example.ir"})
		if err != nil {
			t.Fatalf("EvaluateRoute(runtime): %v", err)
		}
		if dec.Action == core.RouteActionDirect {
			t.Fatalf("Bug 2 regression: disabled Bypass Iran routed example.ir Direct at runtime!")
		}
	}
	dryCfg := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	dryDec, err := core.EvaluateRoute(dryCfg, core.RouteTarget{Network: "tcp", Host: "example.ir"})
	if err != nil {
		t.Fatalf("EvaluateRoute(dry-run): %v", err)
	}
	if dryDec.Action == core.RouteActionDirect {
		t.Fatalf("Bug 2 regression: disabled Bypass Iran routed example.ir Direct in dry-run!")
	}

	// Now re-enable the global source and attach per-profile -> Active + Direct in both (R1)!
	if _, err := lb.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, true); err != nil {
		t.Fatalf("SetRuleSetEnabled(true): %v", err)
	}
	if updatedProf, _, err := ui.backendAttachRuleSetToProfile(ps.ID, profiles.BuiltinRuleSetBypassIranID, true); err != nil {
		t.Fatalf("AttachRuleSetToProfile(true): %v", err)
	} else {
		linkedActive := false
		for _, l := range updatedProf.RuleSetLinks {
			if l.RuleSetID == profiles.BuiltinRuleSetBypassIranID && l.Enabled {
				linkedActive = true
				break
			}
		}
		if !linkedActive {
			t.Fatalf("AttachRuleSetToProfile(true) did not create enabled per-profile RuleSetLink: %+v", updatedProf.RuleSetLinks)
		}
	}
	ui.RefreshProfiles()
	meta2, _ := lb.store.GetMeta(ps.ID)
	for _, rs := range lb.ListRuleSets() {
		if rs.ID == profiles.BuiltinRuleSetBypassIranID {
			iranRS = rs
			break
		}
	}
	stKey2, stLbl2 := ui.ruleSetStatusForUI(iranRS, meta2)
	if stKey2 != profiles.RuleSetStatusActive || stLbl2 != ui.t("sets.statusActive") {
		t.Fatalf("Bug 2: expected Active status after attach, got (%q, %q)", stKey2, stLbl2)
	}

	rtCfg2 := lb.buildCoreRoutingConfig(meta2, core.SplitTunnelConfig{})
	rtDec2, _ := core.EvaluateRoute(*rtCfg2, core.RouteTarget{Network: "tcp", Host: "example.ir"})
	dryCfg2 := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	dryDec2, _ := core.EvaluateRoute(dryCfg2, core.RouteTarget{Network: "tcp", Host: "example.ir"})
	if rtDec2.Action != core.RouteActionDirect || dryDec2.Action != core.RouteActionDirect {
		t.Fatalf("Bug 2: enabled & attached Bypass Iran must route example.ir Direct, got runtime=%q dry=%q", rtDec2.Action, dryDec2.Action)
	}

	// Detach -> Not attached + back to Proxy.
	if _, _, err := ui.backendAttachRuleSetToProfile(ps.ID, profiles.BuiltinRuleSetBypassIranID, false); err != nil {
		t.Fatalf("AttachRuleSetToProfile(false): %v", err)
	}
	ui.RefreshProfiles()
	meta3, _ := lb.store.GetMeta(ps.ID)
	stKey3, _ := ui.ruleSetStatusForUI(iranRS, meta3)
	if stKey3 != profiles.RuleSetStatusNotAttached {
		t.Fatalf("Bug 2: expected Not attached after detach, got %q", stKey3)
	}
	dryCfg3 := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	dryDec3, _ := core.EvaluateRoute(dryCfg3, core.RouteTarget{Network: "tcp", Host: "example.ir"})
	if dryDec3.Action != core.RouteActionProxy {
		t.Fatalf("Bug 2: detached Bypass Iran should route example.ir Proxy, got %q", dryDec3.Action)
	}
}

// TestThronePresetsZonesCatchAllAndMirrors verifies 1-click Presets (Bypass Russia,
// Proxy AntiZapret), Cyrillic .рф Punycode zone, catch-all Direct vs VPN toggle
// persistence, remote mirror setting sync, and .json/.txt rule-set import parsing.
func TestThronePresetsZonesCatchAllAndMirrors(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// 1. Apply "Bypass Russia" preset -> .ru and .рф go Direct, foreign site goes Proxy.
	bypassRU, ok := profiles.GetRoutingPreset(profiles.PresetBypassRussia)
	if !ok {
		t.Fatal("PresetBypassRussia not found in catalog")
	}
	ui.applyRoutingPresetFromUI(testNow, bypassRU, lb.Snapshot(), "single")

	draftCfg := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	decRU, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "gosuslugi.ru"})
	if err != nil || decRU.Action != core.RouteActionDirect {
		t.Fatalf("Bypass Russia: gosuslugi.ru -> %q (err=%v), want direct", decRU.Action, err)
	}
	decRF, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "госуслуги.рф"})
	if err != nil || decRF.Action != core.RouteActionDirect {
		t.Fatalf("Bypass Russia: госуслуги.рф (IDN Punycode) -> %q (err=%v), want direct", decRF.Action, err)
	}
	decForeign, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "youtube.com"})
	if err != nil || decForeign.Action != core.RouteActionProxy {
		t.Fatalf("Bypass Russia: youtube.com -> %q (err=%v), want proxy", decForeign.Action, err)
	}

	// 2. Apply "Proxy AntiZapret" preset -> attached as decoupled layer (personal catch-all preserved, effective catch-all becomes Direct)!
	antiZapret, ok := profiles.GetRoutingPreset(profiles.PresetProxyAntiZapret)
	if !ok {
		t.Fatal("PresetProxyAntiZapret not found in catalog")
	}
	ui.applyRoutingPresetFromUI(testNow, antiZapret, lb.Snapshot(), "single")
	draftAZ := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	if draftAZ.DefaultAction != core.RouteActionDirect {
		t.Fatalf("Proxy AntiZapret: expected effective compiled DefaultAction=direct, got %q", draftAZ.DefaultAction)
	}
	decRandom, err := core.EvaluateRoute(draftAZ, core.RouteTarget{Network: "tcp", Host: "random-local.example"})
	if err != nil || decRandom.Action != core.RouteActionDirect {
		t.Fatalf("Proxy AntiZapret: catch-all random-local.example -> %q (err=%v), want direct", decRandom.Action, err)
	}
	decBlocked, err := core.EvaluateRoute(draftAZ, core.RouteTarget{Network: "tcp", Host: "instagram.com"})
	if err != nil || decBlocked.Action != core.RouteActionProxy {
		t.Fatalf("Proxy AntiZapret: blocked instagram.com -> %q (err=%v), want proxy", decBlocked.Action, err)
	}

	// 3. Quick domain zone (.рф) + catch-all toggle back to VPN + lossless save.
	ui.routesPage.defaultRouteAction = "" // switch catch-all back to VPN
	ui.addQuickZoneRule(testNow, ".рф", lb.Snapshot())
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("saveRoutesDraft failed: %s", ui.routesPage.rulesDraftErr)
	}
	metaSaved, _ := lb.store.GetMeta(ps.ID)
	if metaSaved.DefaultRouteAction != "" {
		t.Fatalf("expected persisted DefaultRouteAction='', got %q", metaSaved.DefaultRouteAction)
	}
	if len(metaSaved.RoutingRules) != 1 || metaSaved.RoutingRules[0].Value != "xn--p1ai" {
		t.Fatalf("expected normalized Punycode .рф -> xn--p1ai rule, got %+v", metaSaved.RoutingRules)
	}

	// Verify catch-all Direct saves cleanly too!
	ui.routesPage.defaultRouteAction = profiles.RouteActionDirect
	ui.saveRoutesDraft(testNow)
	metaDirect, _ := lb.store.GetMeta(ps.ID)
	if metaDirect.DefaultRouteAction != profiles.RouteActionDirect {
		t.Fatalf("expected persisted DefaultRouteAction=direct, got %q", metaDirect.DefaultRouteAction)
	}

	// 4. Mirror selector cycling & persistence.
	if got := nextRuleSetMirror(settings.RuleSetMirrorDirect); got != settings.RuleSetMirrorJSDelivrFastly {
		t.Fatalf("nextRuleSetMirror(direct) = %q", got)
	}
	if got := nextRuleSetMirror(settings.RuleSetMirrorJSDelivrFastly); got != settings.RuleSetMirrorJSDelivrCF {
		t.Fatalf("nextRuleSetMirror(fastly) = %q", got)
	}
	if got := nextRuleSetMirror(settings.RuleSetMirrorJSDelivrCF); got != settings.RuleSetMirrorDirect {
		t.Fatalf("nextRuleSetMirror(cf) = %q", got)
	}

	// 5. Remote HTTPS preview with explicit URL succeeds & preserves diff.
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("example.ru\n.рф\n198.51.100.0/24\n"))
	}))
	defer ts.Close()
	rsBase := profiles.RuleSet{
		ID:            "custom-test",
		Name:          "Test",
		RemoteURL:     ts.URL + "/list.txt",
		DefaultAction: profiles.RouteActionDirect,
	}
	prev, err := profiles.PreviewRemoteRuleSetUpdateWithOptions(context.Background(), rsBase, profiles.RemoteRuleSetFetchOptions{
		HTTPClient: ts.Client(),
		Mirror:     settings.RuleSetMirrorDirect,
	})
	if err != nil {
		t.Fatalf("PreviewRemoteRuleSetUpdateWithOptions: %v", err)
	}
	if prev.Entries.EntryCount() != 3 {
		t.Fatalf("expected 3 remote entries, got %d", prev.Entries.EntryCount())
	}
}

// TestDesktopAppsTabSaveLoadAndDryRun verifies the new Desktop Per-App Split
// Tunneling tab: selecting apps, adding manual process names, saving losslessly
// to ProfileMeta.AppSplit, reloading from store, and evaluating app rules in
// both draft dry-run and runtime buildCoreRoutingConfig.
func TestDesktopAppsTabSaveLoadAndDryRun(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingEN)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.routesPage.tab = routesTabApps
	ui.routesPage.appsCatalog = []platform.DesktopAppInfo{
		{ID: "firefox", Name: "Firefox", Executable: "firefox", Path: "/usr/bin/firefox", Running: true},
		{ID: "steam", Name: "Steam", Executable: "steam", Path: "/usr/bin/steam", Running: false},
	}
	ui.routesPage.appsCatalogLoaded = true
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)

	// Select Exclude mode, toggle Firefox, and add manual chrome.exe.
	ui.routesPage.appsMode = profiles.AppSplitExclude
	ui.toggleDesktopAppSelected(ui.routesPage.appsCatalog[0])
	ui.addManualAppEntry("chrome.exe")
	ui.addManualAppEntry("CHROME.EXE") // duplicate must be ignored
	if len(ui.routesPage.appsSelected) != 2 {
		t.Fatalf("expected 2 unique selected apps, got %v", ui.routesPage.appsSelected)
	}

	// Unsaved dry-run must already route firefox Direct and curl Proxy!
	draftCfg := ui.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	decFF, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "example.com", App: "/usr/bin/firefox"})
	if err != nil || decFF.Action != core.RouteActionDirect {
		t.Fatalf("unsaved AppSplit dry-run for firefox = %q (err=%v), want direct", decFF.Action, err)
	}
	decOther, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "example.com", App: "/usr/bin/curl"})
	if err != nil || decOther.Action != core.RouteActionProxy {
		t.Fatalf("unsaved AppSplit dry-run for curl = %q (err=%v), want proxy", decOther.Action, err)
	}

	// Save to store and verify lossless persistence + runtime buildCoreRoutingConfig parity!
	ui.saveAppsDraft(testNow)
	if ui.routesPage.appsErr != "" {
		t.Fatalf("saveAppsDraft failed: %s", ui.routesPage.appsErr)
	}
	meta, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.AppSplit.NormalizedMode() != profiles.AppSplitExclude || len(meta.AppSplit.Apps) != 2 {
		t.Fatalf("expected persisted AppSplit exclude [firefox chrome.exe], got %+v", meta.AppSplit)
	}
	rtCfg := lb.buildCoreRoutingConfig(meta, core.SplitTunnelConfig{})
	if rtCfg == nil {
		t.Fatal("buildCoreRoutingConfig returned nil when AppSplit is enabled")
	}
	rtFF, err := core.EvaluateRoute(*rtCfg, core.RouteTarget{Network: "tcp", Host: "example.com", App: "firefox"})
	if err != nil || rtFF.Action != core.RouteActionDirect {
		t.Fatalf("runtime AppSplit for firefox = %q (err=%v), want direct", rtFF.Action, err)
	}

	// Reload into fresh UI and verify Apps tab restores mode & selection cleanly.
	ui2, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI reload: %v", err)
	}
	ui2.routesPage.profileID = ps.ID
	ui2.loadAppsDraftForProfile(ps.ID)
	if ui2.routesPage.appsMode != profiles.AppSplitExclude || len(ui2.routesPage.appsSelected) != 2 {
		t.Fatalf("reloaded Apps draft mismatch: mode=%q apps=%v", ui2.routesPage.appsMode, ui2.routesPage.appsSelected)
	}
}

func TestDesktopAppIncludeRouteCheckMatchesRuntime(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)
	meta, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatal(err)
	}
	direct := profiles.RouteActionDirect
	apps := profiles.AppSplitConfig{Mode: profiles.AppSplitInclude, Apps: []string{"chosen-app"}}
	rules := []profiles.RouteRule{
		{ID: "forced", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "forced.example", Action: profiles.RouteActionProxy},
		{ID: "block", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "blocked.example", Action: profiles.RouteActionBlock},
	}
	meta, err = lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{
		ExpectedRevision: meta.Revision(), RoutingRules: &rules, DefaultRouteAction: &direct, AppSplit: &apps,
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime := lb.buildCoreRoutingConfig(meta, core.SplitTunnelConfig{})
	if runtime == nil {
		t.Fatal("enabled app selection must use the runtime router")
	}
	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetLanguageSetting(LangSettingEN)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	for _, tc := range []struct {
		app, host, text string
		action          core.RouteAction
	}{
		{"unselected", "forced.example", ui.t("conn.direct"), core.RouteActionDirect},
		{"chosen-app", "neutral.example", ui.balanceModeLabel("single"), core.RouteActionProxy},
		{"chosen-app", "blocked.example", ui.t("conn.blocked"), core.RouteActionBlock},
	} {
		ui.routesPage.testEd.SetText("app:" + tc.app + " " + tc.host)
		ui.runRouteDryRunTest(lb.Snapshot(), "single")
		if !strings.HasSuffix(ui.routesPage.testResult, "→ "+tc.text) {
			t.Errorf("Route Check (%s → %s) = %q, want %q", tc.app, tc.host, ui.routesPage.testResult, tc.text)
		}
		d, err := core.EvaluateRoute(*runtime, core.RouteTarget{Network: "tcp", App: tc.app, Host: tc.host})
		if err != nil || d.Action != tc.action {
			t.Errorf("runtime (%s → %s) = %+v, %v; want %s", tc.app, tc.host, d, err, tc.action)
		}
	}
}

// TestBugHunt1_AttachAndProfileSaveNoConflictAndProfileSwitchSync verifies:
// - Clicking Attach in Rule Sets updates rulesLoadedVer so saving Routes/Apps never hits ErrProfileConflict.
// - Saving on Profiles page updates routesPage.rulesLoadedVer so saving Routes never hits ErrProfileConflict.
// - Switching active profile on Overview or deleting the viewed profile syncs Routes cleanly.
func TestBugHunt1_AttachAndProfileSaveNoConflictAndProfileSwitchSync(t *testing.T) {
	lb, ps1 := newV3TestLiveBackend(t)

	l3 := makeTestLink(t, "198.51.100.13:443", "Frankfurt")
	raw2, _ := json.Marshal(map[string]any{"socks5": "127.0.0.1:1090", "links": []string{l3}})
	ps2, err := lb.ImportProfile("Work", raw2, false, false)
	if err != nil {
		t.Fatalf("ImportProfile Work: %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps1.ID
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// 1. Toggle a ready set on Routes -> Domains & sets -> bumps SecretVer in store -> Save on Routes & Apps must NOT fail with ErrProfileConflict!
	ui.routesPage.tab = routesTabLists
	ui.routesPage.setDetailsOpen = true
	_ = layoutFrame(ui, 1440, 900, 1.0)
	setID := ui.routesPage.selectedSetID
	if setID == "" {
		t.Fatal("expected a selected rule set on Domains & sets")
	}
	ensureClickMap(ui.routesPage.setCheckClicks, setID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("ready-set checkbox toggle failed: %s", ui.routesPage.setErr)
	}
	ui.routesPage.tab = routesTabRules
	ui.addQuickZoneRule(testNow, ".ru", lb.Snapshot())
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("spurious conflict after AttachRuleSetToProfile: %s", ui.routesPage.rulesDraftErr)
	}
	ui.routesPage.appsMode = profiles.AppSplitExclude
	ui.addManualAppEntry("firefox")
	ui.saveAppsDraft(testNow)
	if ui.routesPage.appsErr != "" {
		t.Fatalf("spurious conflict in saveAppsDraft: %s", ui.routesPage.appsErr)
	}

	// 2. Save on Profiles page -> returning to Routes and saving must NOT hit ErrProfileConflict!
	ui.Navigate(PageProfiles)
	ui.loadProfileIntoDraft(ps1.ID)
	ui.profilesPage.nameEd.SetText("Home Renamed")
	ui.saveProfileDraft(testNow, lb.Snapshot())
	if ui.profilesPage.draftErr != "" {
		t.Fatalf("saveProfileDraft failed: %s", ui.profilesPage.draftErr)
	}
	ui.Navigate(PageRoutes)
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("spurious conflict after Profiles save: %s", ui.routesPage.rulesDraftErr)
	}

	// 3. Switching active profile syncs Routes immediately.
	ui.selectActiveProfile(ps2.ID, lb.Snapshot())
	if ui.routesPage.profileID != ps2.ID {
		t.Fatalf("selectActiveProfile did not sync routesPage.profileID: got %q want %q", ui.routesPage.profileID, ps2.ID)
	}
	ui.syncRoutesSelection()
	if ui.routesPage.rulesLoadedID != ps2.ID {
		t.Fatalf("syncRoutesSelection did not load new profile draft: got %q want %q", ui.routesPage.rulesLoadedID, ps2.ID)
	}

	// 4. Deleting the profile Routes was pointing to falls back cleanly to remaining profile.
	if err := lb.DeleteProfile(ps2.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	ui.RefreshProfiles()
	ui.syncRoutesSelection()
	if ui.routesPage.profileID != ps1.ID || ui.routesPage.rulesLoadedID != ps1.ID {
		t.Fatalf("syncRoutesSelection stayed on deleted profile: profileID=%q loaded=%q want %q", ui.routesPage.profileID, ui.routesPage.rulesLoadedID, ps1.ID)
	}
}

// TestBugHunt2_3_CompactRuleSetsApplyAndMetadataPreservation verifies that at
// compact 440x680, remote RuleSet preview & Apply button are rendered and
// clickable, and applying preserves SourceVersion, SourceLicense, and CoverageNote.
func TestBugHunt2_3_CompactRuleSetsApplyAndMetadataPreservation(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingEN, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	ui.routesPage.setDetailsOpen = true
	_ = layoutFrame(ui, 440, 680, 1.0)

	ui.routesPage.setRemotePreview = &remoteRuleSetPreview{
		url:           "https://fastly.jsdelivr.net/gh/test/list.txt",
		added:         42,
		removed:       1,
		linesText:     "gosuslugi.ru\nxn--p1ai\n198.51.100.0/24",
		fetchedAt:     testNow,
		sourceVersion: "remote-2026-12-19",
		sourceLicense: "MIT",
		coverageNote:  "Full GeoIP+GeoSite downloaded",
	}
	// Render once at 440x680, then click Apply button and render again!
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.routesPage.setRemoteApplyBtn.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)

	if ui.routesPage.setRemotePreview != nil {
		t.Fatal("compact 440x680 Apply button was not laid out / did not apply remote preview")
	}
	if !strings.Contains(ui.routesPage.setLinesEd.Text(), "gosuslugi.ru") {
		t.Fatalf("remote preview lines were not applied: %q", ui.routesPage.setLinesEd.Text())
	}
	if ui.routesPage.selectedSetBase.SourceVersion != "remote-2026-12-19" ||
		ui.routesPage.selectedSetBase.SourceLicense != "MIT" ||
		ui.routesPage.selectedSetBase.CoverageNote != "Full GeoIP+GeoSite downloaded" {
		t.Fatalf("remote metadata dropped on Apply: version=%q license=%q coverage=%q",
			ui.routesPage.selectedSetBase.SourceVersion,
			ui.routesPage.selectedSetBase.SourceLicense,
			ui.routesPage.selectedSetBase.CoverageNote)
	}
}

// TestBugHunt4_PopoverBackdropDismissAndURLRouteCheck verifies outside-click
// dropdown dismissal and full URL / host:port extraction in Route Check.
func TestBugHunt4_PopoverBackdropDismissAndURLRouteCheck(t *testing.T) {
	cases := map[string]string{
		"https://www.twitch.tv/videos/123?t=5": "www.twitch.tv",
		"http://user:pass@example.org:8080/a":  "example.org",
		"youtube.com:443":                      "youtube.com",
		"[2001:db8::1]:443":                    "2001:db8::1",
		"  госуслуги.рф  ":                     "госуслуги.рф",
	}
	for in, want := range cases {
		if got := normalizeRouteCheckHost(in); got != want {
			t.Errorf("normalizeRouteCheckHost(%q) = %q, want %q", in, got, want)
		}
	}

	ui, err := buildRedesignDemoUI(LangSettingEN, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabRules
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// Full URL pasted into Route Check matches twitch.tv rule cleanly.
	ui.routesPage.testEd.SetText("https://www.twitch.tv/directory?lang=ru")
	ui.runRouteDryRunTest(ui.backend.Snapshot(), "single")
	if !strings.Contains(ui.routesPage.testResult, "nl-ams-1") {
		t.Fatalf("expected URL Route Check to match nl-ams-1, got %q", ui.routesPage.testResult)
	}

	// Open catch-all popover, click outside backdrop -> closes cleanly!
	ui.routesPage.openCatchAllMenu = true
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.dropdownDismissBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.openCatchAllMenu {
		t.Fatal("clicking outside backdrop did not dismiss open catch-all dropdown")
	}
}
