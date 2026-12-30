package gui

import (
	"slices"
	"testing"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestDesktopAllModeDoesNotEditOrApplyDormantSelection(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingEN, theme.ThemeDark, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	r := &ui.routesPage
	r.profileID = "p-work"
	r.tab = routesTabApps
	app := platform.DesktopAppInfo{ID: "sample", Name: "Sample", Executable: "sample"}
	r.appsCatalog, r.appsCatalogLoaded = []platform.DesktopAppInfo{app}, true
	ui.syncRoutesSelection()
	r.appsMode = profiles.AppSplitInclude
	r.appsSelected = []string{"sample"}
	_ = layoutFrame(ui, 1440, 900, 1)
	r.appsModeBtns[0].Click()
	_ = layoutFrame(ui, 1440, 900, 1)
	if r.appsMode != profiles.AppSplitDisabled || ui.isDesktopAppSelected(app) {
		t.Fatalf("all mode still applies the stored filter: mode=%q apps=%v", r.appsMode, r.appsSelected)
	}
	r.appsDirty = false
	ensureClickMap(r.appsRowClicks, app.ID).Click()
	r.appsManualEd.SetText("unexpected")
	r.appsManualAddBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1)
	if r.appsDirty || !slices.Equal(r.appsSelected, []string{"sample"}) {
		t.Fatalf("inactive controls modified selection in all mode: %v", r.appsSelected)
	}
	for _, i := range []int{1, 2} {
		r.appsModeBtns[i].Click()
		_ = layoutFrame(ui, 1440, 900, 1)
		if !ui.isDesktopAppSelected(app) {
			t.Fatalf("lost stored selection after switching to mode %q", r.appsMode)
		}
		ensureClickMap(r.appsRowClicks, app.ID).Click()
		_ = layoutFrame(ui, 1440, 900, 1)
		if ui.isDesktopAppSelected(app) {
			t.Fatalf("row cannot be unchecked in mode %q", r.appsMode)
		}
		ui.toggleDesktopAppSelected(app)
	}
}

func TestLegacyDesktopFallbackNeverSurvivesAsDirectOrBlock(t *testing.T) {
	for _, old := range []string{"direct", " BLOCK ", "proxy"} {
		action, id, name := extractProfileDefaultRoute(old, "obsolete", "obsolete")
		if action != profiles.RouteActionProxy || id != "" || name != "" {
			t.Fatalf("legacy %q loaded as %q %q %q", old, action, id, name)
		}
	}
}

func TestDesktopServerPinDoesNotPublishUnrelatedPersonalDraft(t *testing.T) {
	b, profile := newV3TestLiveBackend(t)
	target := b.ListServers()[0]
	ui, err := NewUI(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &ui.routesPage
	r.profileID = profile.ID
	ui.loadRoutesDraftForProfile(profile.ID)
	ui.addQuickZoneRule(testNow, ".example", b.Snapshot())
	before, err := b.store.GetMeta(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	ui.setAppPinnedServer(testNow, platform.DesktopAppInfo{ID: "sample", Executable: "sample"}, target.ID, target.Name)
	after, err := b.store.GetMeta(profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !r.rulesDirty || len(r.rules) != len(before.RoutingRules)+1 || before.Revision() != after.Revision() {
		t.Fatalf("editing a server pin silently modified/published a personal draft: dirty=%t, rev %d -> %d", r.rulesDirty, before.Revision(), after.Revision())
	}
}
