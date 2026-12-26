package gui

import (
	"context"
	"fmt"
	"image"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// Ensure mockBackend implements DesktopBackendExt and RoutingBackendExt for rich desktop UI tests and screenshots.
var (
	_ DesktopBackendExt = (*mockBackend)(nil)
	_ RoutingBackendExt = (*mockBackend)(nil)
)

func (m *mockBackend) Connections() []core.ConnectionRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.snap.State != core.StateRunning {
		return nil
	}
	return []core.ConnectionRecord{
		{
			ID: 1, Network: "tcp", Destination: "www.twitch.tv", DestIP: "151.101.66.167", DestPort: 443,
			Outbound: "nl-ams-1", Rule: "twitch.tv", Reason: "rule:server",
			StartedAt: testNow.Add(-42 * time.Second), TxBytes: 184_320, RxBytes: 4_820_100, Active: true,
		},
		{
			ID: 2, Network: "tcp", Destination: "www.google.com", DestIP: "142.250.185.14", DestPort: 443,
			Outbound: "fi-hel-1", Rule: "google.com", Reason: "rule:server",
			StartedAt: testNow.Add(-28 * time.Second), TxBytes: 42_100, RxBytes: 912_400, Active: true,
		},
		{
			ID: 3, Network: "tcp", Destination: "example.org", DestIP: "93.184.216.34", DestPort: 443,
			Outbound: "de-fra-2", Rule: "", Reason: "profile default",
			StartedAt: testNow.Add(-15 * time.Second), TxBytes: 12_800, RxBytes: 128_000, Active: true,
		},
		{
			ID: 4, Network: "udp", Destination: "192.168.1.1", DestIP: "192.168.1.1", DestPort: 53,
			Outbound: "direct", Rule: "Bypass LAN", Reason: "rule:direct",
			StartedAt: testNow.Add(-9 * time.Second), ClosedAt: testNow.Add(-8 * time.Second), TxBytes: 96, RxBytes: 214, Active: false,
		},
	}
}

func (m *mockBackend) ListServers() []profiles.ServerMeta {
	m.mu.Lock()
	defer m.mu.Unlock()
	okTrue := true
	okFalse := false
	var helOK *bool
	if m.mockUnreachable {
		helOK = &okFalse
	}
	return []profiles.ServerMeta{
		{ID: "srv-ams", Name: "nl-ams-1", Address: "198.51.100.10:443", LastLatencyMs: 24, LastProbeOK: &okTrue},
		{ID: "srv-hel", Name: "fi-hel-1", Address: "198.51.100.12:443", SubscriptionID: "sub-1", LastProbeOK: helOK},
		{ID: "srv-fra", Name: "de-fra-2", Address: "198.51.100.11:443", LastLatencyMs: 46, LastProbeOK: &okTrue},
	}
}

func (m *mockBackend) UpdateServerName(_, _ string) error                       { return nil }
func (m *mockBackend) DuplicateServer(_, _ string) error                        { return nil }
func (m *mockBackend) DeleteServer(_ string, _ profiles.DeleteServerOptions) error { return nil }
func (m *mockBackend) InspectServerImpact(id string) profiles.ServerImpact {
	return profiles.ServerImpact{
		ServerID: id,
		Profiles: []profiles.ProfileImpactRef{{ProfileID: "p-home", ProfileName: "Home · Amsterdam", InServers: true}},
	}
}
func (m *mockBackend) ProbeServerByID(_ context.Context, _ string) error { return nil }
func (m *mockBackend) CreateProfile(spec profiles.ProfileSpec) (ProfileSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ps := ProfileSummary{
		ID:          "p-new",
		Name:        spec.Name,
		ServerCount: len(spec.ServerIDs),
		ServerIDs:   spec.ServerIDs,
		BalanceMode: spec.BalanceMode,
	}
	m.profiles = append(m.profiles, ps)
	return ps, nil
}
func (m *mockBackend) SaveProfile(id string, spec profiles.ProfileSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].Name = spec.Name
			m.profiles[i].BalanceMode = spec.BalanceMode
			m.profiles[i].ServerIDs = spec.ServerIDs
			m.profiles[i].ServerCount = len(spec.ServerIDs)
			return nil
		}
	}
	return profiles.ErrProfileNotFound
}
func (m *mockBackend) DuplicateProfile(id string) (ProfileSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.profiles {
		if p.ID == id {
			cp := p
			cp.ID = p.ID + "-copy"
			cp.Name = p.Name + " (copy)"
			m.profiles = append(m.profiles, cp)
			return cp, nil
		}
	}
	return ProfileSummary{}, profiles.ErrProfileNotFound
}
func (m *mockBackend) SaveProfileRoutes(id string, rules []profiles.RouteRule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].RoutingRules = rules
			return nil
		}
	}
	return profiles.ErrProfileNotFound
}
func (m *mockBackend) SaveProfileRoutingConfig(id string, _ uint64, rules []profiles.RouteRule, defaultAction string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].RoutingRules = append([]profiles.RouteRule(nil), rules...)
			raw := strings.TrimSpace(defaultAction)
			low := strings.ToLower(raw)
			if strings.HasPrefix(low, "server:") {
				target := strings.TrimSpace(raw[len("server:"):])
				m.profiles[i].DefaultRouteAction = profiles.RouteActionServer
				m.profiles[i].DefaultRouteServerID = ""
				m.profiles[i].DefaultRouteServerName = target
				mockSrvs := []struct{ id, name string }{
					{"srv-ams", "nl-ams-1"},
					{"srv-hel", "fi-hel-1"},
					{"srv-fra", "de-fra-2"},
				}
				for _, s := range mockSrvs {
					if s.id == target || strings.EqualFold(s.name, target) {
						m.profiles[i].DefaultRouteServerID = s.id
						m.profiles[i].DefaultRouteServerName = s.name
						break
					}
				}
			} else {
				m.profiles[i].DefaultRouteAction = raw
				m.profiles[i].DefaultRouteServerID = ""
				m.profiles[i].DefaultRouteServerName = ""
			}
			return nil
		}
	}
	return profiles.ErrProfileNotFound
}
func (m *mockBackend) SaveProfileAppSplit(id string, _ uint64, appSplit profiles.AppSplitConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].AppSplit = appSplit.Clone()
			return nil
		}
	}
	return profiles.ErrProfileNotFound
}
func (m *mockBackend) ensureMockRuleSetsLocked() {
	if len(m.ruleSets) == 0 {
		m.ruleSets = profiles.BuiltinRuleSetTemplates()
	}
}
func (m *mockBackend) ApplyRoutingPreset(profileID, presetID string) (ProfileSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMockRuleSetsLocked()
	preset, ok := profiles.GetRoutingPreset(presetID)
	if !ok {
		return ProfileSummary{}, fmt.Errorf("unknown preset %q", presetID)
	}
	for i := range m.profiles {
		if m.profiles[i].ID == profileID {
			m.profiles[i].DefaultRouteAction = preset.DefaultRouteAction
			m.profiles[i].RuleSetIDs = append([]string(nil), preset.RuleSetIDs...)
			for _, rsID := range preset.RuleSetIDs {
				for j := range m.ruleSets {
					if strings.EqualFold(m.ruleSets[j].ID, rsID) {
						m.ruleSets[j].Enabled = true
					}
				}
			}
			return m.profiles[i], nil
		}
	}
	return ProfileSummary{}, profiles.ErrProfileNotFound
}
func (m *mockBackend) AttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (ProfileSummary, profiles.RuleSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMockRuleSetsLocked()
	rsIdx := -1
	for i := range m.ruleSets {
		if strings.EqualFold(m.ruleSets[i].ID, ruleSetID) {
			rsIdx = i
			break
		}
	}
	if rsIdx < 0 {
		return ProfileSummary{}, profiles.RuleSet{}, profiles.ErrRuleSetNotFound
	}
	for i := range m.profiles {
		if m.profiles[i].ID == profileID {
			filtered := make([]string, 0, len(m.profiles[i].RuleSetIDs)+1)
			for _, id := range m.profiles[i].RuleSetIDs {
				if !strings.EqualFold(id, m.ruleSets[rsIdx].ID) {
					filtered = append(filtered, id)
				}
			}
			if attach {
				filtered = append(filtered, m.ruleSets[rsIdx].ID)
				m.ruleSets[rsIdx].Enabled = true
			}
			m.profiles[i].RuleSetIDs = filtered
			return m.profiles[i], m.ruleSets[rsIdx].Clone(), nil
		}
	}
	return ProfileSummary{}, profiles.RuleSet{}, profiles.ErrProfileNotFound
}
func (m *mockBackend) SetRuleSetEnabled(ruleSetID string, enabled bool) (profiles.RuleSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMockRuleSetsLocked()
	for i := range m.ruleSets {
		if strings.EqualFold(m.ruleSets[i].ID, ruleSetID) {
			m.ruleSets[i].Enabled = enabled
			return m.ruleSets[i].Clone(), nil
		}
	}
	return profiles.RuleSet{}, profiles.ErrRuleSetNotFound
}
func (m *mockBackend) OpenRuleSetFile(_ context.Context, _ string) ([]byte, string, error) {
	return nil, "", platform.ErrDialogCancelled
}
func (m *mockBackend) ListInstalledDesktopApps() []platform.DesktopAppInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.desktopApps) > 0 {
		return append([]platform.DesktopAppInfo(nil), m.desktopApps...)
	}
	return []platform.DesktopAppInfo{
		{ID: "firefox", Name: "Firefox", Executable: "firefox", Path: "/usr/bin/firefox", Running: true},
		{ID: "telegram-desktop", Name: "Telegram Desktop", Executable: "telegram-desktop", Path: "/usr/bin/telegram-desktop", Running: true},
		{ID: "steam", Name: "Steam", Executable: "steam", Path: "/usr/bin/steam", Running: false},
		{ID: "qbittorrent", Name: "qBittorrent", Executable: "qbittorrent", Path: "/usr/bin/qbittorrent", Running: false},
	}
}
func (m *mockBackend) ListRuleSets() []profiles.RuleSet {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMockRuleSetsLocked()
	out := make([]profiles.RuleSet, len(m.ruleSets))
	for i, rs := range m.ruleSets {
		out[i] = rs.Clone()
	}
	return out
}
func (m *mockBackend) UpsertRuleSet(rs profiles.RuleSet) (profiles.RuleSet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMockRuleSetsLocked()
	if rs.ID == "" {
		rs.ID = fmt.Sprintf("custom-%d", len(m.ruleSets)+1)
	}
	for i := range m.ruleSets {
		if m.ruleSets[i].ID == rs.ID {
			m.ruleSets[i] = rs.Clone()
			return rs.Clone(), nil
		}
	}
	m.ruleSets = append(m.ruleSets, rs.Clone())
	return rs.Clone(), nil
}
func (m *mockBackend) InspectRuleSetImpact(id string) profiles.RuleSetImpact {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := profiles.RuleSetImpact{RuleSetID: id}
	for _, p := range m.profiles {
		matched := false
		for _, rsID := range p.RuleSetIDs {
			if strings.EqualFold(rsID, id) {
				matched = true
				break
			}
		}
		if !matched {
			for _, rr := range p.RoutingRules {
				if rr.MatchType == profiles.RouteMatchRuleSet && strings.EqualFold(rr.Value, id) {
					matched = true
					break
				}
			}
		}
		if matched {
			out.Profiles = append(out.Profiles, profiles.ProfileImpactRef{ProfileID: p.ID, ProfileName: p.Name})
		}
	}
	return out
}
func (m *mockBackend) PreviewImport(raw []byte, allowExternal bool) profiles.ImportPreview {
	return profiles.PreviewImportRaw(raw, profiles.BundleImportOptions{AllowExternalListen: allowExternal})
}
func (m *mockBackend) ImportBundle(raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	ps, err := m.ImportProfile(opts.ProfileName, raw, opts.AllowExternalListen, forceMemory)
	if err != nil {
		return profiles.BundleImportResult{}, err
	}
	return profiles.BundleImportResult{
		Format:           "links",
		CreatedProfiles:  []profiles.ProfileMeta{{ID: ps.ID, Name: ps.Name}},
		PrimaryProfileID: ps.ID,
		AddedServers:     make([]profiles.ServerMeta, max(1, ps.ServerCount)),
	}, nil
}
func (m *mockBackend) OpenProfileFile(_ context.Context, _ string) ([]byte, string, error) {
	return nil, "", platform.ErrDialogCancelled
}
func (m *mockBackend) PerAppSupport() platform.PerAppSplitCapability {
	return platform.PerAppSplitSupport()
}

// ---- Defect B1: Custom frameless chrome & WM decoration coordination --------

func TestFramelessChromeActionsAndSystemDecorationGuard(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	// Default CSD mode (Wayland/Windows): custom chrome is active.
	if !ui.CustomChromeVisible() {
		t.Fatal("expected custom chrome visible by default")
	}

	// Clicking minimize, maximize, close queues the exact native system.Actions.
	ui.chrome.minBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if acts := ui.DrainWindowActions(); acts&system.ActionMinimize == 0 {
		t.Fatalf("minimize button did not queue ActionMinimize, got %v", acts)
	}

	ui.chrome.maxBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if acts := ui.DrainWindowActions(); acts&system.ActionMaximize == 0 {
		t.Fatalf("maximize button did not queue ActionMaximize, got %v", acts)
	}

	// Once window reports Maximized, clicking maximize button queues ActionUnmaximize.
	ui.SetWindowConfig(app.Config{Decorated: false, Mode: app.Maximized, Focused: true})
	ui.chrome.maxBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if acts := ui.DrainWindowActions(); acts&system.ActionUnmaximize == 0 {
		t.Fatalf("maximized window did not queue ActionUnmaximize, got %v", acts)
	}

	ui.chrome.closeBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if acts := ui.DrainWindowActions(); acts&system.ActionClose == 0 {
		t.Fatalf("close button did not queue ActionClose, got %v", acts)
	}

	// Double-click on top drag strip toggles maximize.
	ui.SetWindowConfig(app.Config{Decorated: false, Mode: app.Windowed, Focused: true})
	var router input.Router
	ops := new(op.Ops)
	now := testNow
	step := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         ops,
			Source:      router.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)),
			Now:         now,
		}
		ui.Layout(gtx)
		router.Frame(ops)
	}
	step()
	dragPt := f32.Pt(600, 18)
	router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: dragPt, Buttons: pointer.ButtonPrimary},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: dragPt, Buttons: pointer.ButtonPrimary},
	)
	now = now.Add(50 * time.Millisecond)
	step()
	router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: dragPt, Buttons: pointer.ButtonPrimary},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: dragPt, Buttons: pointer.ButtonPrimary},
	)
	now = now.Add(50 * time.Millisecond)
	step()
	if acts := ui.DrainWindowActions(); acts&system.ActionMaximize == 0 {
		t.Fatalf("double-click on drag strip must queue ActionMaximize, got %v", acts)
	}

	// When WM enforces server-side decorations (X11 or SSD Wayland), never draw duplicate controls.
	ui.SetWindowConfig(app.Config{Decorated: true, Mode: app.Windowed, Focused: true})
	if ui.CustomChromeVisible() {
		t.Fatal("custom chrome must suppress itself when WM provides Decorated=true")
	}
}

// ---- Defect B2: Dedicated Import multiline editor & secret wipe on leave ----

func TestImportPageMultilinePreviewAndSecretWipeOnLeave(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.OpenImportPage()

	if ui.serversPage.importEd.SingleLine {
		t.Fatal("import editor must be genuine multi-line (SingleLine=false)")
	}

	raw := string(buildSampleLinksRaw()) + "\ninvalid-bad-link-secret-xyz\n"
	ui.serversPage.importEd.SetText(raw)
	_ = layoutFrame(ui, 1440, 900, 1.0)

	if !ui.serversPage.importHasPreview {
		t.Fatal("expected live import preview to be populated")
	}
	if len(ui.serversPage.importPreview.Servers) != 3 {
		t.Fatalf("expected 3 parsed servers, got %d", len(ui.serversPage.importPreview.Servers))
	}
	if len(ui.serversPage.importPreview.Errors) != 1 || ui.serversPage.importPreview.Errors[0].Line != 5 {
		t.Fatalf("expected line-numbered error on line 5, got %+v", ui.serversPage.importPreview.Errors)
	}
	if strings.Contains(ui.serversPage.importPreview.Errors[0].Message, "secret-xyz") {
		t.Fatalf("line error leaked secret text: %q", ui.serversPage.importPreview.Errors[0].Message)
	}
	// Partial import requires explicit user acknowledgement.
	if ui.canSubmitImportPage() {
		t.Fatal("partial import with error lines must require explicit opt-in")
	}
	ui.serversPage.importForcePartial = true
	if !ui.canSubmitImportPage() {
		t.Fatal("partial import must be submittable once explicitly acknowledged")
	}

	// Leaving Import page wipes raw editor text & secret buffer immediately.
	ui.Navigate(PageOverview)
	if ui.serversPage.importEd.Len() != 0 || len(ui.importRaw) != 0 {
		t.Fatalf("leaving Import page failed to clear secrets (ed=%d raw=%d)", ui.serversPage.importEd.Len(), len(ui.importRaw))
	}
}

// ---- Defect D2: Dockable Binary Split & Tab Engine --------------------------

func TestDockLayoutSplitMergeHideRestoreAndPersistence(t *testing.T) {
	d := DefaultDockLayout()
	if got := len(d.VisiblePanels()); got != 4 {
		t.Fatalf("default dock visible panels = %d, want 4", got)
	}

	// Merge Statistics into Charts tabs (DropCenter).
	if !d.MovePanel(PanelStats, PanelCharts, DropCenter) {
		t.Fatal("MovePanel DropCenter failed")
	}
	if !d.sameLeaf(PanelCharts, PanelStats) {
		t.Fatal("Charts and Stats should share one tabbed leaf after DropCenter merge")
	}

	// Split Stats back out to the right of Logs (DropRight).
	if !d.MovePanel(PanelStats, PanelLogs, DropRight) {
		t.Fatal("MovePanel DropRight failed")
	}
	if d.sameLeaf(PanelCharts, PanelStats) {
		t.Fatal("Stats should no longer be tabbed with Charts after DropRight split")
	}

	// Hide all 4 panels and verify recovery restores every single one.
	for _, pid := range allPanelIDs {
		if !d.HidePanel(pid) {
			t.Fatalf("HidePanel(%s) failed", pid)
		}
	}
	if len(d.VisiblePanels()) != 0 || len(d.Hidden) != 4 {
		t.Fatalf("expected 0 visible / 4 hidden, got %d / %d", len(d.VisiblePanels()), len(d.Hidden))
	}
	if !d.ShowAllPanels() || len(d.VisiblePanels()) != 4 {
		t.Fatalf("ShowAllPanels failed: visible=%v", d.VisiblePanels())
	}

	// Round-trip through settings.DockLayout without losing panels or ratios.
	sDock := dockToSettings(d)
	restored := dockFromSettings(sDock)
	if len(restored.VisiblePanels()) != 4 {
		t.Fatalf("round-trip lost panels: %v", restored.VisiblePanels())
	}

	// Corrupted JSON recovers cleanly with all 4 panels intact.
	repaired := ParseDockLayout(`{"root":{"split":true,"ratio":9.9,"first":{"panels":["charts","charts","bogus"]}}}`)
	if len(repaired.VisiblePanels()) != 4 {
		t.Fatalf("corrupted dock repair must recover all 4 panels, got %v", repaired.VisiblePanels())
	}

	// Compact narrow screen triggers temporary tabs without mutating d.Root.
	d.Reset()
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if !d.ShouldUseCompactTabs(gtx, image.Pt(408, 400)) {
		t.Fatal("expected compact tabs on 408x400 workspace")
	}
	if d.ShouldUseCompactTabs(gtx, image.Pt(1152, 630)) {
		t.Fatal("1152x630 wide workspace must use binary splits, not compact tabs")
	}
	if !d.Root.Split {
		t.Fatal("ShouldUseCompactTabs must never mutate persisted d.Root")
	}
}

// ---- Defect B4 & Connections -> Create Rule Draft & All Pages Smoke ---------

func TestAllRedesignedPagesBreakpointsAndRuleDraftHandoff(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	mb.snap = core.Snapshot{
		State:       core.StateRunning,
		Mode:        core.ModeTUN,
		ProfileID:   "p-home",
		ProfileName: "Home · Amsterdam",
		StartedAt:   testNow.Add(-5076 * time.Second),
		Counters: core.Counters{
			PayloadRxBytes: 3_420_000_000,
			PayloadTxBytes: 518_000_000,
			ActiveStreams:  18,
		},
	}
	mb.traffic = sampleTraffic(60)
	seedSampleLogs(mb.logs)
	mb.logs.Add(logbuf.LevelDebug, "routing", "rules loaded (3 rules)")
	mb.prefs.Subscriptions = []settings.SubscriptionMeta{
		{ID: "sub-1", Name: "North", URL: "https://example.org/sub/secret-token", AutoUpdate: true, IntervalHours: 12, LastUpdated: testNow},
	}

	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	// Verify B4 honest per-app split capability is reported.
	capInfo := ui.backendPerAppSupport()
	if capInfo.Platform != runtime.GOOS || (capInfo.SummaryEN == "" && capInfo.SummaryRU == "") {
		t.Fatalf("PerAppSupport returned incomplete capability: %+v", capInfo)
	}

	// Verify Connections -> "Create rule draft" hands off cleanly to Routes with prefilled rule.
	conns := ui.backendConnections()
	if len(conns) == 0 {
		t.Fatal("expected live mock connections")
	}
	ui.openRouteDraftFromConnection(conns[0])
	if ui.ActivePage() != PageRoutes || ui.routesPage.tab != routesTabServer {
		t.Fatalf("expected Routes server tab after Create rule draft, got page=%v tab=%v", ui.ActivePage(), ui.routesPage.tab)
	}
	if len(ui.routesPage.rules) == 0 || ui.routesPage.rules[0].valueEd.Text() != "www.twitch.tv" {
		t.Fatalf("expected prefilled www.twitch.tv rule draft, got %d rules", len(ui.routesPage.rules))
	}

	// Render EVERY page and sub-tab across all 3 responsive breakpoints in EN and RU without panic.
	sizes := [][2]int{{1440, 900}, {1024, 720}, {440, 680}}
	for _, lang := range []string{LangSettingEN, LangSettingRU} {
		ui.SetLanguageSetting(lang)
		for _, sz := range sizes {
			for _, page := range []PageID{PageOverview, PageProfiles, PageServers, PageRoutes, PageSubscriptions, PageDiagnostics, PageSettings} {
				ui.Navigate(page)
				_ = layoutFrame(ui, sz[0], sz[1], 1.0)
			}
			// Exercise sub-tabs too.
			ui.OpenImportPage()
			_ = layoutFrame(ui, sz[0], sz[1], 1.0)

			ui.Navigate(PageRoutes)
			for _, rt := range []routesTab{routesTabServer, routesTabBypass, routesTabSets, routesTabApps} {
				ui.routesPage.tab = rt
				_ = layoutFrame(ui, sz[0], sz[1], 1.0)
			}

			ui.Navigate(PageSettings)
			for _, st := range []desktopSettingsTab{dSetGeneral, dSetNetwork, dSetShoroh, dSetUpdates, dSetAbout} {
				ui.dset.tab = st
				_ = layoutFrame(ui, sz[0], sz[1], 1.0)
			}
		}
	}

	// Verify every key in redesignCatalogEN exists in redesignCatalogRU and vice versa.
	for k := range redesignCatalogEN {
		if _, ok := redesignCatalogRU[k]; !ok {
			t.Errorf("missing RU translation for key %q", k)
		}
	}
	for k := range redesignCatalogRU {
		if _, ok := redesignCatalogEN[k]; !ok {
			t.Errorf("missing EN translation for key %q", k)
		}
	}
}

// ---- Regression tests for Verifier audit #33 --------------------------------

func TestAttachedRuleSetIDsEvaluatedAtRuntimeAndDryRun(t *testing.T) {
	// 1. LiveBackend.buildCoreRoutingConfig must emit core.RouteRule for profile-level RuleSetIDs.
	lb := &LiveBackend{}
	meta := profiles.ProfileMeta{
		ID:          "p-rs",
		Name:        "Attached Set Only",
		ServerNames: []string{"nl-ams-1"},
		RuleSetIDs:  []string{"bypass-lan"},
	}
	cfg := lb.buildCoreRoutingConfig(meta, core.SplitTunnelConfig{})
	if cfg == nil {
		t.Fatal("buildCoreRoutingConfig returned nil when profile has attached RuleSetIDs")
	}
	lanDec, err := core.EvaluateRoute(*cfg, core.RouteTarget{Network: "tcp", Host: "10.0.0.1"})
	if err != nil {
		t.Fatalf("EvaluateRoute(10.0.0.1): %v", err)
	}
	if lanDec.Action != core.RouteActionDirect {
		t.Fatalf("runtime route for 10.0.0.1 with attached bypass-lan = %q, want %q", lanDec.Action, core.RouteActionDirect)
	}
	pubDec, err := core.EvaluateRoute(*cfg, core.RouteTarget{Network: "tcp", Host: "example.org"})
	if err != nil {
		t.Fatalf("EvaluateRoute(example.org): %v", err)
	}
	if pubDec.Action != core.RouteActionProxy {
		t.Fatalf("runtime route for example.org = %q, want %q", pubDec.Action, core.RouteActionProxy)
	}

	// 2. Dry-run Route Check on Routes page must evaluate attached RuleSetIDs identically.
	mb := newMockBackend()
	mb.profiles = []ProfileSummary{
		{
			ID:          "p-rs",
			Name:        "Attached Set Only",
			ServerCount: 1,
			ServerIDs:   []string{"srv-ams"},
			ServerNames: []string{"nl-ams-1"},
			RuleSetIDs:  []string{"bypass-lan"},
		},
	}
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingEN)
	ui.Navigate(PageRoutes)
	_ = layoutFrame(ui, 1440, 900, 1.0)

	draftCfg := ui.buildRoutingConfigFromDraft(mb.Snapshot(), "single")
	dryDec, err := core.EvaluateRoute(draftCfg, core.RouteTarget{Network: "tcp", Host: "10.0.0.1"})
	if err != nil {
		t.Fatalf("EvaluateRoute(draft 10.0.0.1): %v", err)
	}
	if dryDec.Action != core.RouteActionDirect {
		t.Fatalf("dry-run route for 10.0.0.1 with attached bypass-lan = %q, want %q", dryDec.Action, core.RouteActionDirect)
	}
	ui.routesPage.testEd.SetText("10.0.0.1")
	ui.runRouteDryRunTest(mb.Snapshot(), "single")
	if !strings.Contains(ui.routesPage.testResult, ui.t("conn.direct")) {
		t.Fatalf("expected dry-run Route Check result to mention Direct, got %q", ui.routesPage.testResult)
	}
}

func TestRedactSubURLStripsUserinfoPathQueryAndFragment(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		mustContain  string
		mustNotLeak  []string
	}{
		{
			name:        "userinfo path query fragment",
			raw:         "https://alice:supersecret@example.org/sub/tok123?token=abc#frag",
			mustContain: "https://example.org/",
			mustNotLeak: []string{"alice", "supersecret", "tok123", "token=abc", "frag"},
		},
		{
			name:        "query only token without path",
			raw:         "https://example.org?token=secret999",
			mustContain: "https://example.org/",
			mustNotLeak: []string{"token", "secret999"},
		},
		{
			name:        "custom port preserved without path",
			raw:         "https://sub.example.org:8443/private/path?k=secret",
			mustContain: "https://sub.example.org:8443/",
			mustNotLeak: []string{"private", "path", "secret"},
		},
		{
			name:        "empty and malformed safe",
			raw:         "not-a-valid-url://secret-token",
			mustContain: "",
			mustNotLeak: []string{"secret-token"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redactSubURL(tc.raw)
			if tc.mustContain != "" && !strings.Contains(got, tc.mustContain) {
				t.Fatalf("redactSubURL(%q) = %q, want substring %q", tc.raw, got, tc.mustContain)
			}
			for _, secret := range tc.mustNotLeak {
				if strings.Contains(got, secret) {
					t.Fatalf("redactSubURL(%q) = %q leaked %q", tc.raw, got, secret)
				}
			}
		})
	}
}

func TestImportPageClipboardPasteClearsClipboardOnSubmit(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.OpenImportPage()

	var router input.Router
	ops := new(op.Ops)
	now := testNow
	step := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         ops,
			Source:      router.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)),
			Now:         now,
		}
		ui.Layout(gtx)
		router.Frame(ops)
	}

	// Initial frame registers &ui.clipboardTag, then clicking Paste executes clipboard.ReadCmd.
	step()
	ui.serversPage.importPasteBtn.Click()
	now = now.Add(50 * time.Millisecond)
	step()

	// Deliver pasted links via OS clipboard transfer event.
	sample := string(buildSampleLinksRaw())
	router.Queue(transfer.DataEvent{
		Type: "application/text",
		Open: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(sample))
		},
	})
	now = now.Add(50 * time.Millisecond)
	step()

	if !ui.serversPage.importFromClip || !ui.importFromClip {
		t.Fatalf("expected importFromClip=true after clipboard paste (page=%v ui=%v)", ui.serversPage.importFromClip, ui.importFromClip)
	}
	if !ui.serversPage.importHasPreview || len(ui.serversPage.importPreview.Servers) != 3 {
		t.Fatalf("expected 3 previewed servers after paste, got has=%v n=%d", ui.serversPage.importHasPreview, len(ui.serversPage.importPreview.Servers))
	}

	// Submit the pasted import via the Add button (async non-blocking save per U2).
	ui.serversPage.importAddBtn.Click()
	now = now.Add(50 * time.Millisecond)
	step()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ui.frameMu.Lock()
		saving := ui.serversPage.importSaving
		tab := ui.serversPage.tab
		ui.frameMu.Unlock()
		if !saving && tab == serversTabLibrary {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	now = now.Add(50 * time.Millisecond)
	step()

	if !ui.serversPage.clipboardCleared {
		t.Fatal("expected clipboardCleared=true after importing clipboard-pasted links")
	}
	if ui.serversPage.importEd.Len() != 0 || len(ui.importRaw) != 0 {
		t.Fatalf("expected import editor and raw secret buffer wiped after submit (ed=%d raw=%d)", ui.serversPage.importEd.Len(), len(ui.importRaw))
	}
	if ui.serversPage.importFromClip {
		t.Fatal("expected importFromClip reset after submit")
	}
	if ui.serversPage.tab != serversTabLibrary {
		t.Fatalf("expected switch to serversTabLibrary after successful import, got %v", ui.serversPage.tab)
	}
}
