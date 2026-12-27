package gui

import (
	"encoding/json"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestRoutesThreeTabsAndMigratedNavigation(t *testing.T) {
	if routesTabCount != 3 {
		t.Fatalf("routesTabCount = %d, want 3 (Personal rules, Domains & sets, Apps)", routesTabCount)
	}
	wantRU := map[string]string{
		"routes.tabRules": "Личные правила",
		"routes.tabLists": "Домены и наборы",
		"routes.tabApps":  "Приложения",
	}
	wantEN := map[string]string{
		"routes.tabRules": "Personal rules",
		"routes.tabLists": "Domains & sets",
		"routes.tabApps":  "Apps",
	}
	for _, tc := range []struct {
		lang Lang
		want map[string]string
	}{
		{LangRU, wantRU},
		{LangEN, wantEN},
	} {
		loc := NewLocalizer(tc.lang)
		for key, want := range tc.want {
			if got := loc.T(key); got != want {
				t.Fatalf("[%s] %s = %q, want %q", tc.lang, key, got, want)
			}
		}
		for _, obsolete := range []string{"routes.tabServer", "routes.tabBypass", "routes.tabSets"} {
			if got := loc.T(obsolete); got != obsolete {
				t.Fatalf("[%s] obsolete key %s still translated as %q", tc.lang, obsolete, got)
			}
		}
	}
	for _, bad := range []string{"Выбор сервера", "Server routing"} {
		for _, key := range []string{"routes.tabRules", "routes.tabLists", "routes.tabApps"} {
			for _, loc := range []Localizer{NewLocalizer(LangRU), NewLocalizer(LangEN)} {
				if strings.EqualFold(loc.T(key), bad) {
					t.Fatalf("misleading tab label %q still present in %s", bad, key)
				}
			}
		}
	}

	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	for i, want := range []routesTab{routesTabRules, routesTabLists, routesTabApps} {
		ui.routesPage.tabBtns[i].Click()
		_ = layoutFrame(ui, 1440, 900, 1.0)
		if ui.routesPage.tab != want {
			t.Fatalf("tab button %d -> %v, want %v", i, ui.routesPage.tab, want)
		}
	}

	// Connections -> "Create rule draft" still lands on Personal rules.
	ui.openRouteDraftFromConnection(ui.backendConnections()[0])
	if ui.routesPage.tab != routesTabRules {
		t.Fatalf("connection rule draft landed on tab %v, want personal rules", ui.routesPage.tab)
	}

	// Profile transition opens Routes -> Personal rules for exactly that profile.
	ui.openRoutesForProfile("p-work")
	if ui.routesPage.tab != routesTabRules || ui.routesPage.profileID != "p-work" {
		t.Fatalf("openRoutesForProfile -> tab=%v profile=%q", ui.routesPage.tab, ui.routesPage.profileID)
	}
}

func TestReadySetCheckboxTracksLinksLegacyIDsAndLayers(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)
	// Second isolated profile to prove toggles never mutate other profiles.
	l2 := makeTestLink(t, "198.51.100.14:443", "Other")
	raw2, err := json.Marshal(map[string]any{"socks5": "127.0.0.1:1091", "links": []string{l2}})
	if err != nil {
		t.Fatal(err)
	}
	ps2, err := lb.ImportProfile("Other", raw2, false, false)
	if err != nil {
		t.Fatalf("ImportProfile Other: %v", err)
	}
	initIDs := []string{profiles.BuiltinRuleSetBypassLANID}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{RuleSetIDs: &initIDs}); err != nil {
		t.Fatalf("PatchProfile legacy IDs: %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.routesPage.tab = routesTabLists
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	prof, _ := ui.activeRoutesProfile()
	if !readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassLANID).checked {
		t.Fatal("legacy RuleSetIDs attachment must show checked")
	}
	// Uncheck legacy-only set -> materialized disabled link, IDs synced empty.
	ensureClickMap(ui.routesPage.setCheckClicks, profiles.BuiltinRuleSetBypassLANID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	meta, _ := lb.store.GetMeta(ps.ID)
	if len(meta.RuleSetIDs) != 0 || len(meta.RuleSetLinks) != 1 || meta.RuleSetLinks[0].Enabled {
		t.Fatalf("uncheck legacy set: ids=%v links=%+v, want disabled link & empty ids", meta.RuleSetIDs, meta.RuleSetLinks)
	}
	prof, _ = ui.activeRoutesProfile()
	if readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassLANID).checked {
		t.Fatal("unchecked link must show unchecked")
	}
	// Re-check -> link enabled again.
	ensureClickMap(ui.routesPage.setCheckClicks, profiles.BuiltinRuleSetBypassLANID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	meta, _ = lb.store.GetMeta(ps.ID)
	if len(meta.RuleSetLinks) != 1 || !meta.RuleSetLinks[0].Enabled {
		t.Fatalf("recheck set: links=%+v, want enabled link", meta.RuleSetLinks)
	}
	metaOther, _ := lb.store.GetMeta(ps2.ID)
	if len(metaOther.RuleSetLinks) != 0 || len(metaOther.RuleSetIDs) != 0 {
		t.Fatalf("toggle on profile A mutated profile B: links=%+v ids=%v", metaOther.RuleSetLinks, metaOther.RuleSetIDs)
	}

	// Per-link action/server metadata survives off/on toggles.
	links := []profiles.ProfileRuleSetLink{{
		RuleSetID:  profiles.BuiltinRuleSetBypassRUID,
		Enabled:    true,
		Action:     profiles.RouteActionDirect,
		ServerName: "custom-keep",
	}}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{RuleSetLinks: &links}); err != nil {
		t.Fatalf("PatchProfile custom link: %v", err)
	}
	ui.RefreshProfiles()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	prof, _ = ui.activeRoutesProfile()
	if !readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("enabled RuleSetLink must show checked")
	}
	for _, wantEnabled := range []bool{false, true} {
		ensureClickMap(ui.routesPage.setCheckClicks, profiles.BuiltinRuleSetBypassRUID).Click()
		_ = layoutFrame(ui, 1440, 900, 1.0)
		m, _ := lb.store.GetMeta(ps.ID)
		found := false
		for _, l := range m.RuleSetLinks {
			if l.RuleSetID == profiles.BuiltinRuleSetBypassRUID {
				found = true
				if l.Enabled != wantEnabled {
					t.Fatalf("link enabled=%v want %v", l.Enabled, wantEnabled)
				}
				if l.Action != profiles.RouteActionDirect || l.ServerName != "custom-keep" {
					t.Fatalf("toggle clobbered link metadata: %+v", l)
				}
			}
		}
		if !found {
			t.Fatalf("link %s disappeared after toggle", profiles.BuiltinRuleSetBypassRUID)
		}
	}

	// RoutingLayers-only attachment: checked state and toggle stay in sync with layer.
	emptyLinks := []profiles.ProfileRuleSetLink{}
	emptyIDs := []string{}
	layers := []profiles.RoutingLayer{{
		ID:           "layer-ru",
		PresetID:     profiles.PresetBypassRussia,
		Enabled:      true,
		RuleSetIDs:   []string{profiles.BuiltinRuleSetBypassRUID},
		CatchAllMode: profiles.LayerCatchAllInherit,
	}}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{
		RuleSetLinks:  &emptyLinks,
		RuleSetIDs:    &emptyIDs,
		RoutingLayers: &layers,
	}); err != nil {
		t.Fatalf("PatchProfile layer: %v", err)
	}
	ui.RefreshProfiles()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	prof, _ = ui.activeRoutesProfile()
	if !readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("set enabled through RoutingLayer must show checked")
	}
	ensureClickMap(ui.routesPage.setCheckClicks, profiles.BuiltinRuleSetBypassRUID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	m, _ := lb.store.GetMeta(ps.ID)
	if len(m.RoutingLayers) != 1 || m.RoutingLayers[0].Enabled {
		t.Fatalf("unchecking layer-backed set did not disable layer: %+v", m.RoutingLayers)
	}
	prof, _ = ui.activeRoutesProfile()
	if readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("disabled layer must show unchecked")
	}
	ensureClickMap(ui.routesPage.setCheckClicks, profiles.BuiltinRuleSetBypassRUID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	m, _ = lb.store.GetMeta(ps.ID)
	if len(m.RoutingLayers) != 1 || !m.RoutingLayers[0].Enabled {
		t.Fatalf("rechecking layer-backed set did not re-enable layer: %+v", m.RoutingLayers)
	}
	prof, _ = ui.activeRoutesProfile()
	if !readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("re-enabled layer must show checked")
	}
}

func TestCombinedSetEditorOnDemandCreateEditAndCancel(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setDetailsOpen {
		t.Fatal("set details must be collapsed by default (lists dominate)")
	}
	var target profiles.RuleSet
	for _, rs := range ui.backendListRuleSets() {
		if rs.ID == profiles.BuiltinRuleSetBypassRUID {
			target = rs
		}
	}
	if target.ID == "" {
		t.Fatal("missing Bypass Russia set")
	}

	// "Изменить" opens details on demand (address/mirror/editor live there).
	ensureClickMap(ui.routesPage.setEditClicks, target.ID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if !ui.routesPage.setDetailsOpen || ui.routesPage.selectedSetID != target.ID {
		t.Fatalf("edit click did not open details: open=%v selected=%q", ui.routesPage.setDetailsOpen, ui.routesPage.selectedSetID)
	}
	ui.routesPage.setLinesEd.SetText(ui.routesPage.setLinesEd.Text() + "\nkeep-me.ru")
	ui.routesPage.setSaveBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("save failed: %s", ui.routesPage.setErr)
	}
	foundKeep := false
	for _, rs := range ui.backendListRuleSets() {
		if rs.ID == target.ID && strings.Contains(rs.FormatLines(), "keep-me.ru") {
			foundKeep = true
		}
	}
	if !foundKeep {
		t.Fatal("saved set content did not persist")
	}
	// Toggle closed again.
	ensureClickMap(ui.routesPage.setEditClicks, target.ID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setDetailsOpen {
		t.Fatal("second edit click did not collapse details")
	}

	// Cancel restores original draft for the selected set.
	ensureClickMap(ui.routesPage.setEditClicks, target.ID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.setLinesEd.SetText("discard-me.example")
	ui.routesPage.setCancelBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if strings.Contains(ui.routesPage.setLinesEd.Text(), "discard-me.example") {
		t.Fatal("cancel did not restore stored set content")
	}

	// Create set on demand and save.
	ui.routesPage.newSetBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if !ui.routesPage.creatingSet {
		t.Fatal("create set button did not open creation editor")
	}
	ui.routesPage.setNameEd.SetText("Combined Custom")
	ui.routesPage.setLinesEd.SetText("example.org\n.ru")
	ui.routesPage.setSaveBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("create save failed: %s", ui.routesPage.setErr)
	}
	if ui.routesPage.creatingSet {
		t.Fatal("creation editor stayed open after save")
	}
	foundNew := false
	for _, rs := range ui.backendListRuleSets() {
		if rs.Name == "Combined Custom" && strings.Contains(rs.FormatLines(), "example.org") {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatal("created set was not persisted")
	}
}

func TestSingleServerKeepsExistingPinsWithoutOfferingServerChoice(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = "p-work" // single server ch-zrh-1
	ui.routesPage.tab = routesTabRules
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// Existing explicit default-route pin and app pin must survive layout/save.
	row := &routeRowDraft{
		id:         "app-firefox-pin",
		enabled:    true,
		matchType:  profiles.RouteMatchApp,
		action:     profiles.RouteActionServer,
		serverID:   "srv-ams",
		serverName: "nl-ams-1",
	}
	row.valueEd.SingleLine = true
	row.valueEd.SetText("firefox")
	ui.routesPage.rules = append(ui.routesPage.rules, row)
	ui.routesPage.defaultRouteAction = profiles.RouteActionServer
	ui.routesPage.defaultRouteServerID = "srv-ams"
	ui.routesPage.defaultRouteServerName = "nl-ams-1"
	ui.routesPage.rulesDirty = true
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
	if got := ui.ruleTargetLabel(row); got != ui.t("routes.viaVPN") || strings.Contains(got, "nl-ams") {
		t.Fatalf("single-server rule label = %q, want plain Via VPN without server name", got)
	}
	if got := ui.catchAllDisplayLabel(ui.routesPage.defaultRouteAction, ui.routesPage.defaultRouteServerName, "single", []string{"ch-zrh-1"}); strings.Contains(got, "nl-ams") {
		t.Fatalf("single-server catch-all label leaks server name: %q", got)
	}
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("save single-server draft failed: %s", ui.routesPage.rulesDraftErr)
	}
	kept := false
	for _, r := range ui.routesPage.rules {
		if r.id == "app-firefox-pin" && r.serverID == "srv-ams" && r.serverName == "nl-ams-1" {
			kept = true
		}
	}
	if !kept {
		t.Fatal("single-server save dropped existing per-app server pin")
	}
	if ui.routesPage.defaultRouteServerID != "srv-ams" || ui.routesPage.defaultRouteServerName != "nl-ams-1" {
		t.Fatalf("single-server save dropped existing default-route pin: id=%q name=%q", ui.routesPage.defaultRouteServerID, ui.routesPage.defaultRouteServerName)
	}
}

func fullWindowFrames(ui *UI, w, h int) func(pointer.Kind, pointer.Buttons, image.Point) {
	var router input.Router
	now := testNow
	return func(kind pointer.Kind, buttons pointer.Buttons, pos image.Point) {
		if kind != 0 {
			router.Queue(pointer.Event{Source: pointer.Mouse, Kind: kind, Buttons: buttons,
				Position: f32.Pt(float32(pos.X), float32(pos.Y))})
		}
		now = now.Add(16 * time.Millisecond)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: router.Source(), Now: now,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h))}
		ui.Layout(gtx)
		router.Frame(&ops)
	}
}

func TestCombinedPageRealPointerClicksCheckboxAndEdit(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	frame := fullWindowFrames(ui, 1440, 900)
	frame(0, 0, image.Point{})
	frame(0, 0, image.Point{})

	prof, _ := ui.activeRoutesProfile()
	if readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("Bypass Russia should start unchecked in demo")
	}
	// Row 2 checkbox is at the left edge of the second ready-set card (1440x900).
	cbPos := image.Pt(293, 646)
	frame(pointer.Press, pointer.ButtonPrimary, cbPos)
	frame(pointer.Release, 0, cbPos)
	frame(0, 0, image.Point{})
	prof, _ = ui.activeRoutesProfile()
	if !readyRuleStateForProfile(prof, profiles.BuiltinRuleSetBypassRUID).checked {
		t.Fatal("real pointer click on ready-set checkbox did not toggle it")
	}
	if ui.routesPage.setDetailsOpen {
		t.Fatal("real pointer checkbox click unexpectedly expanded details")
	}

	// Click "Изменить" on the same row to open details on demand.
	editPos := image.Pt(1326, 645)
	frame(pointer.Press, pointer.ButtonPrimary, editPos)
	frame(pointer.Release, 0, editPos)
	frame(0, 0, image.Point{})
	if !ui.routesPage.setDetailsOpen || ui.routesPage.selectedSetID != profiles.BuiltinRuleSetBypassRUID {
		t.Fatalf("real pointer click on Edit did not open details: open=%v selected=%q", ui.routesPage.setDetailsOpen, ui.routesPage.selectedSetID)
	}
}

func TestCompactCombinedDomainsExpandAndSave(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.routesPage.domainsOpen {
		t.Fatal("compact domains section should start collapsed to keep lists dominant")
	}
	ui.routesPage.domainsToggleBtn.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if !ui.routesPage.domainsOpen {
		t.Fatal("compact domains Edit toggle did not expand controls")
	}
	ui.routesPage.bypassDomEd.SetText("Compact.Example.")
	ui.routesPage.bypassDomAdd.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 1 || got[0] != "compact.example" {
		t.Fatalf("compact domain add persisted %v, want [compact.example]", got)
	}
	// Switching tabs and back preserves the combined page state and stored domain.
	ui.routesPage.tabBtns[routesTabRules].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.routesPage.tabBtns[routesTabLists].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if !ui.routesPage.domainsOpen {
		t.Fatal("domains section state lost after tab switch")
	}
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 1 {
		t.Fatal("stored domain lost after tab switch")
	}
}
