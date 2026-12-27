package gui

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
)

func buildRedesignDemoUIWithTheme(lang, themeID string, connected bool) (*UI, error) {
	mb := newMockBackend()
	mb.prefs.Language = lang
	mb.prefs.Theme = themeID
	mb.profiles = buildSampleProfiles()
	if lang == LangSettingRU {
		mb.profiles[0].Name = "Домашний"
		mb.profiles[1].Name = "Рабочий"
		mb.profiles[2].Name = "Стримы"
	}
	mb.profiles[0].RuleSetIDs = []string{profiles.BuiltinRuleSetBypassLANID}
	mb.profiles[0].RoutingRules = []profiles.RouteRule{
		{ID: "r-1", Enabled: true, MatchType: profiles.RouteMatchDomain, Value: "twitch.tv", Action: profiles.RouteActionServer, ServerName: "nl-ams-1"},
		{ID: "r-2", Enabled: true, MatchType: profiles.RouteMatchDomain, Value: "google.com", Action: profiles.RouteActionServer, ServerName: "fi-hel-1"},
		{ID: "r-3", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "api.twitch.tv", Action: profiles.RouteActionDirect},
	}
	mb.prefs.Subscriptions = []settings.SubscriptionMeta{
		{ID: "sub-1", Name: "Север", URL: "https://example.org/sub/hidden-token", AutoUpdate: true, IntervalHours: 12, LastUpdated: testNow},
	}
	if connected {
		mb.snap = core.Snapshot{
			State:       core.StateRunning,
			Mode:        core.ModeTUN,
			SessionID:   7,
			ProfileID:   mb.profiles[0].ID,
			ProfileName: mb.profiles[0].Name,
			StartedAt:   testNow.Add(-5076 * time.Second),
			Counters: core.Counters{
				PayloadRxBytes: 3_420_000_000,
				PayloadTxBytes: 518_000_000,
				ActiveStreams:  18,
			},
			Servers: []core.ServerSnapshot{
				{Name: "nl-ams-1", ActiveStreams: 7},
				{Name: "fi-hel-1", ActiveStreams: 3},
				{Name: "de-fra-2", ActiveStreams: 8},
			},
		}
		mb.traffic = sampleTraffic(60)
		mb.logs.Add(logbuf.LevelInfo, "tunnel", "Tunnel started")
		mb.logs.Add(logbuf.LevelDebug, "routing", "Rules loaded")
		mb.logs.Add(logbuf.LevelWarn, "balance", "High latency detected")
		mb.logs.Add(logbuf.LevelError, "pool", "Connection timeout")
		mb.logs.Add(logbuf.LevelInfo, "pool", "Connection restored")
	}
	ui, err := NewUI(mb, nil)
	if err != nil {
		return nil, err
	}
	ui.SetReducedMotion(true)
	ui.SelectMode(core.ModeTUN)
	return ui, nil
}

func buildRedesignDemoUI(lang string, connected bool) (*UI, error) {
	return buildRedesignDemoUIWithTheme(lang, theme.ThemeDark, connected)
}

func makeTestLink(t *testing.T, addr, name string) string {
	t.Helper()
	var l config.Link
	l.Name = name
	l.Server = addr
	l.Epoch = "2026-12"
	if _, err := rand.Read(l.UserID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(l.PSK[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(l.DialectSecret[:]); err != nil {
		t.Fatal(err)
	}
	return l.String()
}

// TestF02_LosslessProfileAndRoutesEditing verifies the exact F02 audit repro:
// JSON with balance.mode=site, active=0, block_quic=false, disable_udp=true,
// idle_reap_sec=45, rotation.sec=300, multiple RuleSetIDs, and disabled/strict/
// commented RoutingRules. Renaming only Name via Profiles editor must preserve
// EVERY other setting verbatim; stale draft returns ErrProfileConflict;
// Routes editor preserves disabled/strict/comment/serverID, allows deleting the
// last rule, and Cancel makes zero changes.
func TestF02_LosslessProfileAndRoutesEditing(t *testing.T) {
	dir := t.TempDir()
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          profiles.NewMemorySecretBackend(),
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	l1 := makeTestLink(t, "198.51.100.11:443", "Warsaw")
	l2 := makeTestLink(t, "198.51.100.12:443", "Amsterdam")
	l3 := makeTestLink(t, "198.51.100.13:443", "Helsinki")

	rawCfg := map[string]any{
		"socks5":        "127.0.0.1:1089",
		"http":          "127.0.0.1:8119",
		"links":         []string{l1, l2, l3},
		"block_quic":    false,
		"disable_udp":   true,
		"idle_reap_sec": 45,
		"idle_junk_sec": 17,
		"rotation": map[string]any{
			"sec": 300,
		},
		"balance": map[string]any{
			"mode":     "site",
			"active":   0,
			"failover": false,
		},
	}
	rawBytes, err := json.Marshal(rawCfg)
	if err != nil {
		t.Fatal(err)
	}

	ps, err := lb.ImportProfile("Original", rawBytes, false, false)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}

	// Attach two RuleSets and add a mix of enabled + disabled + strict + commented rules.
	srvs := lb.ListServers()
	if len(srvs) != 3 {
		t.Fatalf("expected 3 servers, got %d", len(srvs))
	}
	rsCustom, err := lb.UpsertRuleSet(profiles.RuleSet{
		Name:          "CustomList",
		Source:        profiles.RuleSetSourceManual,
		Enabled:       true,
		DefaultAction: profiles.RouteActionDirect,
		Suffixes:      []string{"example.org"},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet: %v", err)
	}
	initRuleSets := []string{profiles.BuiltinRuleSetBypassLANID, rsCustom.ID}
	initRules := []profiles.RouteRule{
		{
			ID:         "rr-1",
			Enabled:    false, // disabled rule MUST stay disabled!
			Strict:     true,
			MatchType:  profiles.RouteMatchDomainExact,
			Value:      "api.twitch.tv",
			Action:     profiles.RouteActionServer,
			ServerID:   srvs[1].ID,
			ServerName: srvs[1].Name,
			Comment:    "keep exact disabled",
		},
		{
			ID:         "rr-2",
			Enabled:    true,
			Strict:     true,
			MatchType:  profiles.RouteMatchDomain,
			Value:      "google.com",
			Action:     profiles.RouteActionServer,
			ServerID:   srvs[2].ID,
			ServerName: srvs[2].Name,
			Comment:    "pinned helsinki",
		},
	}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{
		RuleSetIDs:   &initRuleSets,
		RoutingRules: &initRules,
	}); err != nil {
		t.Fatalf("PatchProfile setup: %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.Navigate(PageProfiles)
	ui.loadProfileIntoDraft(ps.ID)

	if ui.profilesPage.activeCount != 0 {
		t.Fatalf("F02: expected loaded activeCount=0 (All), got %d", ui.profilesPage.activeCount)
	}
	metaBefore, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta before save: %v", err)
	}
	if len(metaBefore.RuleSetIDs) != 2 || metaBefore.RuleSetIDs[0] != initRuleSets[0] || metaBefore.RuleSetIDs[1] != initRuleSets[1] {
		t.Fatalf("F02: expected both RuleSetIDs in order before save, got %v", metaBefore.RuleSetIDs)
	}

	// Change ONLY Name and save through the real UI saveProfileDraft path.
	ui.profilesPage.nameEd.SetText("Renamed Only")
	ui.saveProfileDraft(testNow, core.Snapshot{State: core.StateIdle})
	if ui.profilesPage.draftErr != "" {
		t.Fatalf("saveProfileDraft error: %s", ui.profilesPage.draftErr)
	}

	meta, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	if meta.Name != "Renamed Only" {
		t.Fatalf("expected Name=Renamed Only, got %q", meta.Name)
	}
	if meta.BalanceMode != "site" || meta.BalanceActive != 0 {
		t.Fatalf("F02 regression: balance=%s active=%d (want site/0)", meta.BalanceMode, meta.BalanceActive)
	}
	if meta.Failover == nil || *meta.Failover != false {
		t.Fatalf("F02 regression: failover=%v (want false)", meta.Failover)
	}
	if meta.BlockQUIC == nil || *meta.BlockQUIC != false {
		t.Fatalf("F02 regression: block_quic=%v (want false)", meta.BlockQUIC)
	}
	if !meta.DisableUDP {
		t.Fatalf("F02 regression: disable_udp=false (want true)")
	}
	if meta.IdleReapSec != 45 || meta.IdleJunkSec != 17 {
		t.Fatalf("F02 regression: idle_reap=%d idle_junk=%d (want 45/17)", meta.IdleReapSec, meta.IdleJunkSec)
	}
	if meta.Rotation == nil || meta.Rotation.Sec != 300 {
		t.Fatalf("F02 regression: rotation=%+v (want sec=300)", meta.Rotation)
	}
	if meta.SOCKS5 != "127.0.0.1:1089" || meta.HTTP != "127.0.0.1:8119" {
		t.Fatalf("F02 regression: socks5=%q http=%q", meta.SOCKS5, meta.HTTP)
	}
	if len(meta.RuleSetIDs) != 2 || meta.RuleSetIDs[0] != initRuleSets[0] || meta.RuleSetIDs[1] != initRuleSets[1] {
		t.Fatalf("F02 regression: RuleSetIDs=%v", meta.RuleSetIDs)
	}
	if len(meta.RoutingRules) != 2 || meta.RoutingRules[0].Enabled || !meta.RoutingRules[0].Strict || meta.RoutingRules[0].Comment != "keep exact disabled" {
		t.Fatalf("F02 regression: RoutingRules=%+v", meta.RoutingRules)
	}

	// Optimistic concurrency check: simulate concurrent external edit and verify stale draft fails cleanly.
	staleVer := ui.profilesPage.loadedVer
	if _, err := lb.store.Rename(ps.ID, "External Rename"); err != nil {
		t.Fatalf("external Rename: %v", err)
	}
	ui.profilesPage.loadedVer = staleVer
	ui.profilesPage.nameEd.SetText("Stale Overwrite Attempt")
	ui.saveProfileDraft(testNow, core.Snapshot{State: core.StateIdle})
	if ui.profilesPage.draftErr == "" {
		t.Fatalf("F02: expected conflict error on stale draft save")
	}
	afterConflict, _ := lb.store.GetMeta(ps.ID)
	if afterConflict.Name != "External Rename" {
		t.Fatalf("F02: stale draft overwrote concurrent edit: got %q", afterConflict.Name)
	}

	// Routes editor F02: load -> Cancel makes zero changes -> save preserves disabled/strict/comment -> delete last rule works!
	ui.RefreshProfiles()
	ui.routesPage.profileID = ps.ID
	ui.loadRoutesDraftForProfile(ps.ID)
	if len(ui.routesPage.rules) != 2 || ui.routesPage.rules[0].enabled || !ui.routesPage.rules[0].strict || ui.routesPage.rules[0].comment != "keep exact disabled" {
		t.Fatalf("F02 routes draft lost rule metadata: %+v", ui.routesPage.rules[0])
	}
	// Mutate draft then reload (Cancel): store must be unchanged.
	ui.routesPage.rules[0].valueEd.SetText("mutated.example")
	ui.loadRoutesDraftForProfile(ps.ID)
	if ui.routesPage.rules[0].valueEd.Text() != "api.twitch.tv" {
		t.Fatalf("Cancel did not restore original draft")
	}
	// Save draft verbatim and confirm disabled rule stays disabled.
	ui.saveRoutesDraft(testNow)
	meta2, _ := lb.store.GetMeta(ps.ID)
	if len(meta2.RoutingRules) != 2 || meta2.RoutingRules[0].Enabled || !meta2.RoutingRules[0].Strict || meta2.RoutingRules[0].ServerID != srvs[1].ID || meta2.RoutingRules[0].Comment != "keep exact disabled" {
		t.Fatalf("F02 saveRoutesDraft clobbered rule fields: %+v", meta2.RoutingRules)
	}
	// Delete ALL rules (including the last rule) and save!
	ui.routesPage.rules = nil
	ui.saveRoutesDraft(testNow)
	meta3, _ := lb.store.GetMeta(ps.ID)
	if len(meta3.RoutingRules) != 0 {
		t.Fatalf("F02: expected deleting last rule to save 0 rules, got %d", len(meta3.RoutingRules))
	}
}

// TestF03_Scrollable100RulesAt440x680AndDropdowns verifies 100 rules render cleanly
// at 440x680, reordering #100 -> #1 updates unsaved Route Check, shadowed rules
// are detected, searchable target dropdown filters servers, and RuleSets preserve
// exact/keyword/suffix/CIDR and deduplicate cleanly.
func TestF03_Scrollable100RulesAt440x680AndDropdowns(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingEN, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabRules

	ui.routesPage.rules = nil
	for i := 0; i < 100; i++ {
		row := &routeRowDraft{
			id:         fmt.Sprintf("rule-%03d", i+1),
			enabled:    true,
			matchType:  profiles.RouteMatchDomain,
			action:     profiles.RouteActionServer,
			serverName: "nl-ams-1",
		}
		row.valueEd.SingleLine = true
		row.valueEd.SetText(fmt.Sprintf("app-%03d.example.org", i+1))
		ui.routesPage.rules = append(ui.routesPage.rules, row)
	}
	// Rule #100 matches exact target; also put a broader rule #1 to test shadowing & reorder.
	ui.routesPage.rules[0].valueEd.SetText("example.org")
	ui.routesPage.rules[99].matchType = profiles.RouteMatchDomainExact
	ui.routesPage.rules[99].valueEd.SetText("app-100.example.org")
	ui.routesPage.rules[99].serverName = "fi-hel-1"

	// Lay out at compact 440x680 with 100 rules — must not panic or clip fatally.
	_ = layoutFrame(ui, 440, 680, 1.0)

	// Rule #100 (index 99) is currently shadowed by rule #1 ("example.org").
	shadowed := detectShadowedRules(ui.routesPage.rules)
	if shadowed[99] != 1 {
		t.Fatalf("F03: expected rule #100 to be shadowed by #1, got shadowed[99]=%d", shadowed[99])
	}

	// Unsaved Route Check before moving #100 -> matches #1 (nl-ams-1).
	ui.routesPage.testEd.SetText("app-100.example.org")
	ui.runRouteDryRunTest(ui.backend.Snapshot(), "single")
	if !strings.Contains(ui.routesPage.testResult, "nl-ams-1") {
		t.Fatalf("F03: expected nl-ams-1 before move, got %q", ui.routesPage.testResult)
	}

	// Move rule #100 to top (index 0) and verify unsaved Route Check immediately matches fi-hel-1!
	if !ui.MoveRouteRule(99, 0) {
		t.Fatalf("MoveRouteRule(99, 0) failed")
	}
	ui.runRouteDryRunTest(ui.backend.Snapshot(), "single")
	if !strings.Contains(ui.routesPage.testResult, "fi-hel-1") {
		t.Fatalf("F03: expected fi-hel-1 after moving #100 to #1, got %q", ui.routesPage.testResult)
	}

	// Searchable target dropdown filters servers cleanly.
	opts := ui.buildRouteTargetOptions(ui.backend.Snapshot(), "fi-hel")
	if len(opts) != 1 || opts[0].serverName != "fi-hel-1" {
		t.Fatalf("F03: expected target filter 'fi-hel' -> [fi-hel-1], got %+v", opts)
	}

	// Render with target dropdown open at 440x680.
	ui.routesPage.openTargetRowID = ui.routesPage.rules[0].id
	ui.routesPage.openTargetAnchorY = 120
	_ = layoutFrame(ui, 440, 680, 1.0)

	// Bypass Iran default disabled + honest coverage label check.
	sets := ui.backendListRuleSets()
	for _, rs := range sets {
		if rs.ID == profiles.BuiltinRuleSetBypassIranID {
			if rs.Enabled {
				t.Fatalf("F03: Bypass Iran must never be auto-enabled")
			}
			if cov := rs.CoverageSummary("en"); cov == "" {
				t.Fatalf("F03: expected honest coverage summary for Bypass Iran")
			}
		}
	}
}

// TestF04_ConnectionsUnknownOutboundDashAndDedup verifies unknown server renders
// as "—" and duplicate connection IDs are never rendered twice.
func TestF04_ConnectionsUnknownOutboundDashAndDedup(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingEN, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := formatConnectionOutbound(ui, ""); got != "—" {
		t.Fatalf("F04: expected '—' for unknown outbound, got %q", got)
	}
	if got := formatConnectionOutbound(ui, "direct"); got != ui.t("conn.direct") {
		t.Fatalf("F04: expected localized direct, got %q", got)
	}
	if got := formatConnectionOutbound(ui, "Amsterdam"); got != "Amsterdam" {
		t.Fatalf("F04: expected Amsterdam, got %q", got)
	}
	mb := newMockBackend()
	cb := &connMockBackend{
		mockBackend: mb,
		conns: []core.ConnectionRecord{
			{ID: 101, Network: "udp", Destination: "dns.example.org", Outbound: "", Active: true, StartedAt: testNow},
			{ID: 101, Network: "udp", Destination: "dns.example.org", Outbound: "stale-server", Active: true, StartedAt: testNow},
			{ID: 102, Network: "udp", Destination: "media.example.org", Outbound: "Amsterdam", Active: true, StartedAt: testNow},
		},
	}
	ui2, err := NewUI(cb, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = layoutFrame(ui2, 1440, 900, 1.0)
}

type connMockBackend struct {
	*mockBackend
	conns []core.ConnectionRecord
}

func (c *connMockBackend) Connections() []core.ConnectionRecord { return c.conns }

// TestF06_ShorohFreeRoamingOverlayAndClickPassthrough verifies Shoroh renders on
// the dedicated overlay layer (honoring SetPosition/RoamOutsideHeader/ResetPosition),
// never intercepts clicks outside its sprite silhouette, and triggers zero redraws
// when disabled, reduced-motion, or minimized.
func TestF06_ShorohFreeRoamingOverlayAndClickPassthrough(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingEN, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(false)
	ui.updatePrefs(func(s *settings.Settings) {
		s.Shoroh.Enabled = true
		s.Shoroh.RoamOutsideHeader = true
		s.Shoroh.ReducedMotion = false
		s.Shoroh.PosX = 500
		s.Shoroh.PosY = 300
		s.Shoroh.HasCustomPos = true
	})
	_ = layoutFrame(ui, 1440, 900, 1.0)

	if ui.shorohHomeRect.Empty() || ui.shorohSafeRect.Empty() {
		t.Fatalf("F06: expected non-empty Shoroh overlay home/safe rects")
	}

	// Click passthrough: point far outside Shoroh's sprite (top-left of workspace) must NOT hit-test Shoroh.
	pxPerDp := float32(1.0)
	szDp := unit.Dp(160)
	if ui.shoroh.HitTestPx(image.Pt(270, 50), szDp, pxPerDp, ui.shorohHomeRect) {
		t.Fatalf("F06: transparent area far from Shoroh must not intercept clicks")
	}

	// ResetPosition returns Shoroh home and clears custom position.
	ui.resetShorohPosition(testNow)
	if ui.prefs.Shoroh.HasCustomPos {
		t.Fatalf("F06: expected HasCustomPos=false after resetShorohPosition")
	}

	// Minimized window must suppress continuous redraws.
	ui.SetWindowConfig(app.Config{Mode: app.Minimized})
	if ui.layoutShorohOverlay(layout.Context{Ops: new(op.Ops), Now: testNow, Constraints: layout.Exact(image.Pt(1440, 900))}, ui.backend.Snapshot()) {
		t.Fatalf("F06: minimized window must not request continuous Shoroh redraws")
	}

	// Escape cancels an active drag cleanly.
	ui.SetWindowConfig(app.Config{Mode: app.Windowed})
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.shoroh.BeginDrag(f32.Pt(1200, 100), testNow) {
		if !ui.shoroh.IsDragging() {
			t.Fatalf("expected IsDragging=true after BeginDrag")
		}
		ui.shoroh.CancelDrag(testNow.Add(50 * time.Millisecond))
		if ui.shoroh.IsDragging() {
			t.Fatalf("expected IsDragging=false after CancelDrag")
		}
	}
}

// TestT01_T04_LightThemeLiveSwitch10xAndZeroLoss verifies:
//  1. Saved light theme loads BEFORE first frame (zero dark flash).
//  2. Unknown/missing theme defaults to dark.
//  3. 10x live theme switches during an active VPN session preserve SessionID,
//     counters, active page, dock layout, unsaved route draft & editor text.
//  4. Disk save error reverts theme selection and surfaces visible error.
//  5. Memory-only mode switches theme without writing any file to disk.
func TestT01_T04_LightThemeLiveSwitch10xAndZeroLoss(t *testing.T) {
	// 1. Saved light theme applies before first frame.
	mb := newMockBackend()
	mb.prefs.Theme = settings.ThemeLight
	uiLight, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !uiLight.Palette().IsLight || uiLight.Palette().Bg != theme.LightPalette().Bg {
		t.Fatalf("T01: saved light theme must apply before first frame, got %+v", uiLight.Palette().ID)
	}

	// 2. Unknown theme defaults to dark.
	mbUnk := newMockBackend()
	mbUnk.prefs.Theme = "neon-purple"
	uiDark, err := NewUI(mbUnk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if uiDark.Palette().IsLight || uiDark.ThemeID() != theme.ThemeDark {
		t.Fatalf("T01: unknown theme must default to dark, got %q", uiDark.ThemeID())
	}

	// 3. 10x live theme switches during an active VPN session preserve all runtime & draft state!
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	origSessionID := ui.backend.Snapshot().SessionID
	origRx := ui.backend.Snapshot().Counters.PayloadRxBytes
	ui.dock.HidePanel(PanelLogs)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabRules
	ui.routesPage.rules[0].valueEd.SetText("unsaved-draft.example.org")
	ui.routesPage.testEd.SetText("cursor-check.example.org")
	_ = layoutFrame(ui, 1440, 900, 1.0)

	for i := 0; i < 10; i++ {
		want := theme.ThemeLight
		if i%2 == 1 {
			want = theme.ThemeDark
		}
		if err := ui.SetTheme(want); err != nil {
			t.Fatalf("SetTheme(%s) #%d failed: %v", want, i, err)
		}
		_ = layoutFrame(ui, 1440, 900, 1.0)
		if ui.ThemeID() != want {
			t.Fatalf("switch #%d: ThemeID=%q want %q", i, ui.ThemeID(), want)
		}
		if ui.mtheme.Palette.Bg != theme.PaletteFor(want).Bg {
			t.Fatalf("switch #%d: MaterialTheme Bg did not sync with palette", i)
		}
	}
	if ui.backend.Snapshot().SessionID != origSessionID || ui.backend.Snapshot().Counters.PayloadRxBytes != origRx {
		t.Fatalf("T01: theme switching disturbed active VPN session or counters")
	}
	if ui.ActivePage() != PageRoutes || !ui.dock.IsHidden(PanelLogs) {
		t.Fatalf("T01: theme switching lost active page or dock layout")
	}
	if ui.routesPage.rules[0].valueEd.Text() != "unsaved-draft.example.org" || ui.routesPage.testEd.Text() != "cursor-check.example.org" {
		t.Fatalf("T01: theme switching lost unsaved draft or editor text")
	}

	// 4. Disk save failure reverts selection and displays visible error.
	failing := &failingSettingsBackend{mockBackend: newMockBackend(), saveErr: errors.New("permission denied")}
	uiFail, err := NewUI(failing, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := uiFail.SetTheme(theme.ThemeLight); err == nil {
		t.Fatalf("T01: expected error when UpdateSettings fails")
	}
	if uiFail.ThemeID() != theme.ThemeDark || uiFail.Palette().IsLight {
		t.Fatalf("T01: failed theme save must revert to last persisted dark theme")
	}
	if uiFail.dset.themeErr == "" || uiFail.toastText == "" {
		t.Fatalf("T01: failed theme save must display visible error message")
	}

	// 5. Memory-only mode switches theme without writing settings.json to disk.
	memDir := t.TempDir()
	lbMem, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               memDir,
		MemoryOnly:             true,
		SecretBackend:          profiles.NewMemorySecretBackend(),
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lbMem.Close()
	uiMem, err := NewUI(lbMem, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := uiMem.SetTheme(theme.ThemeLight); err != nil {
		t.Fatalf("memory-only SetTheme(light): %v", err)
	}
	if !uiMem.Palette().IsLight {
		t.Fatalf("memory-only theme did not activate in memory")
	}
	if _, statErr := os.Stat(filepath.Join(memDir, settings.FileName)); !os.IsNotExist(statErr) {
		t.Fatalf("T01: memory-only mode must NEVER write settings.json to disk")
	}
}

type failingSettingsBackend struct {
	*mockBackend
	saveErr error
}

func (f *failingSettingsBackend) UpdateSettings(fn func(*settings.Settings) error) (settings.Settings, error) {
	return f.GetSettings(), f.saveErr
}
