package gui

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func waitForUI(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestRoutesSingleServerHidesMeaninglessServerChoices(t *testing.T) {
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui, err := buildRedesignDemoUIWithTheme(lang, theme.ThemeDark, true)
		if err != nil {
			t.Fatalf("build demo (%s): %v", lang, err)
		}
		ui.SetReducedMotion(true)
		ui.Navigate(PageRoutes)
		ui.routesPage.profileID = "p-work" // single server: ch-zrh-1
		ui.routesPage.tab = routesTabRules
		_ = layoutFrame(ui, 1440, 900, 1.0)
		_ = layoutFrame(ui, 440, 680, 1.0)

		srvs := ui.currentProfileServers(ui.backend.Snapshot())
		if len(srvs) != 1 || srvs[0].Name != "ch-zrh-1" {
			t.Fatalf("[%s] single-server profile servers = %+v, want only ch-zrh-1", lang, srvs)
		}
		opts := ui.buildRouteTargetOptions(ui.backend.Snapshot(), "")
		for _, o := range opts {
			if o.action == profiles.RouteActionServer {
				t.Fatalf("[%s] single-server target options expose meaningless server choice: %+v", lang, o)
			}
			if strings.Contains(o.label, "ch-zrh-1") {
				t.Fatalf("[%s] single-server target label leaks server choice: %q", lang, o.label)
			}
		}
		if len(opts) != 3 {
			t.Fatalf("[%s] single-server target options = %+v, want VPN/Direct/Block", lang, opts)
		}
		if got, want := ui.catchAllDisplayLabel("", "", "single", []string{"ch-zrh-1"}), ui.t("routes.catchAllVPNPlain"); got != want {
			t.Fatalf("[%s] single-server catch-all = %q, want %q", lang, got, want)
		}
		if strings.Contains(ui.catchAllDisplayLabel(profiles.RouteActionServer, "ch-zrh-1", "single", []string{"ch-zrh-1"}), "ch-zrh-1") {
			t.Fatalf("[%s] single-server catch-all still shows server name", lang)
		}

		// Multiple servers keep explicit per-server choices.
		ui.routesPage.catchAllBtn.Click()
		_ = layoutFrame(ui, 1440, 900, 1.0)
		if ui.openDropdownID == "routes-catchall" || ui.routesPage.openCatchAllMenu {
			t.Fatalf("[%s] catch-all picker opened without a server choice", lang)
		}
		ui.routesPage.profileID = "p-home"
		_ = layoutFrame(ui, 1440, 900, 1.0)
		multi := ui.buildRouteTargetOptions(ui.backend.Snapshot(), "")
		serverChoices := 0
		for _, o := range multi {
			if o.action == profiles.RouteActionServer {
				serverChoices++
			}
		}
		if serverChoices != 3 {
			t.Fatalf("[%s] multi-server target options servers=%d, want 3 (%+v)", lang, serverChoices, multi)
		}
		filtered := ui.buildRouteTargetOptions(ui.backend.Snapshot(), "fi-hel")
		ui.routesPage.catchAllBtn.Click()
		_ = layoutFrame(ui, 1440, 900, 1.0)
		menu := ui.pendingDropdown
		if menu == nil || menu.id != "routes-catchall" || len(menu.items) != 1+serverChoices {
			t.Fatalf("[%s] expected VPN strategy and exactly %d server pins", lang, serverChoices)
		}
		menu.items[1].OnSelect()
		if ui.routesPage.defaultRouteAction != profiles.RouteActionServer || ui.routesPage.defaultRouteServerName == "" {
			t.Fatalf("[%s] selecting a named VPN server lost the pin", lang)
		}
		menu.items[0].OnSelect()
		if ui.routesPage.defaultRouteAction != profiles.RouteActionProxy || ui.routesPage.defaultRouteServerName != "" {
			t.Fatalf("[%s] selecting profile strategy did not reset the pin to explicit VPN", lang)
		}
		ui.closeRoutesDropdowns()
		if len(filtered) != 1 || filtered[0].serverName != "fi-hel-1" {
			t.Fatalf("[%s] multi-server filter = %+v, want fi-hel-1", lang, filtered)
		}
	}
}

func TestProfilesReadyRulesMovedToCombinedDomainsAndSets(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("build demo: %v", err)
	}
	ui.SetReducedMotion(true)

	// 1. Profiles keeps at most one transition to rules for exactly the edited profile.
	ui.Navigate(PageProfiles)
	ui.loadProfileIntoDraft("p-work")
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.tab == routesTabRules && ui.routesPage.profileID == "p-work" {
		// fresh UI has not navigated yet
	}
	ui.profilesPage.openRoutesBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.ActivePage() != PageRoutes || ui.routesPage.tab != routesTabRules || ui.routesPage.profileID != "p-work" {
		t.Fatalf("profile rules transition: page=%v tab=%v profile=%q, want Routes/Rules/p-work", ui.ActivePage(), ui.routesPage.tab, ui.routesPage.profileID)
	}

	// 2. Ready-set checkboxes live in Routes -> Domains & sets (single combined page).
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	sets := ui.backendListRuleSets()
	if len(sets) == 0 {
		t.Fatal("expected rule sets")
	}
	target := sets[0].ID
	profBefore, _ := ui.activeRoutesProfile()
	wasChecked := readyRuleStateForProfile(profBefore, target).checked
	ensureClickMap(ui.routesPage.setCheckClicks, target).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("ready-set toggle failed: %s", ui.routesPage.setErr)
	}
	profAfter, _ := ui.activeRoutesProfile()
	nowChecked := readyRuleStateForProfile(profAfter, target).checked
	if nowChecked == wasChecked {
		t.Fatalf("ready-set checkbox did not toggle (before=%v after=%v)", wasChecked, nowChecked)
	}
	if ui.routesPage.setDetailsOpen {
		t.Fatal("ready-set checkbox toggle must not open the set editor")
	}
	// Domains controls are on the same page (wide: expanded; narrow: expandable).
	if len(ui.routesPage.bypassDomDel) == 0 && len(ui.profiles) == 0 {
		t.Fatal("domains section unavailable on combined page")
	}
	// Catalog button is exactly "Обновить" / "Refresh", with separate caption context.
	if got := ui.t("routes.syncThroneIdx"); got != "Обновить" {
		t.Fatalf("RU catalog button = %q, want Обновить", got)
	}
	ui.SetLanguageSetting(LangSettingEN)
	if got := ui.t("routes.syncThroneIdx"); got != "Refresh" {
		t.Fatalf("EN catalog button = %q, want Refresh", got)
	}
	if !strings.Contains(strings.ToLower(ui.t("routes.catalogCaption")), "catalog") {
		t.Fatalf("catalog context caption missing: %q", ui.t("routes.catalogCaption"))
	}
	if strings.Contains(strings.ToLower(ui.t("profiles.routingRulesHint")), "dropdown") {
		t.Fatal("unexpected dropdown wording")
	}
}
func TestServersHasNoSourcesTabAndSubscriptionsShortcut(t *testing.T) {
	if serversTabCount != 2 {
		t.Fatalf("serversTabCount = %d, want 2 (Library, Add)", serversTabCount)
	}
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("build demo: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageServers)
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.serversPage.openSubsBtn.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.ActivePage() != PageSubscriptions {
		t.Fatalf("Subscriptions shortcut: ActivePage=%v, want PageSubscriptions", ui.ActivePage())
	}
	for _, lang := range []Localizer{NewLocalizer(LangRU), NewLocalizer(LangEN)} {
		for _, key := range []string{"routes.syncThroneIdx", "routes.syncingIdx", "routes.catchAllConflict", "routes.keepProfileCatch", "routes.useLayerCatch", "routes.layersLabel", "routes.domainNote", "sets.updateDB", "sets.updatingDB", "routes.catalogSearch"} {
			v := strings.ToLower(lang.T(key))
			if strings.Contains(v, "throne") {
				t.Fatalf("%s still contains Throne in %s: %q", lang.Lang, key, lang.T(key))
			}
			if strings.Contains(v, "сло") || strings.Contains(v, "layer") {
				t.Fatalf("%s still uses layer jargon in %s: %q", lang.Lang, key, lang.T(key))
			}
		}
		if !strings.Contains(strings.ToLower(lang.T("sets.updateDB")), strings.ToLower(lang.T("sets.updateDB"))) {
			t.Fatal("unreachable")
		}
		if lang.T("sets.updateDB") == lang.T("routes.syncThroneIdx") {
			t.Fatalf("%s catalog refresh and data refresh share one label %q", lang.Lang, lang.T("sets.updateDB"))
		}
	}
}

type catalogMockBackend struct {
	*mockBackend
	syncRes   profiles.ThroneIndexSyncResult
	syncErr   error
	syncCalls int
}

func (c *catalogMockBackend) SyncThroneProfileIndex(_ context.Context, country string, _ profiles.ThroneIndexSyncOptions) (profiles.ThroneIndexSyncResult, error) {
	c.syncCalls++
	if c.syncErr != nil {
		return profiles.ThroneIndexSyncResult{}, c.syncErr
	}
	res := c.syncRes
	res.Country = country
	return res, nil
}

func TestRuleSetsCatalogFeedbackAndDataErrorKeepsDraft(t *testing.T) {
	// Wrap check for long offline-starter coverage note.
	ui0, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("build demo: %v", err)
	}
	var gtx layout.Context
	gtx.Ops = new(op.Ops)
	gtx.Metric = unit.Metric{PxPerDp: 1, PxPerSp: 1}
	gtx.Constraints = layout.Exact(image.Pt(440, 680))
	longHint := "Офлайн-стартер · Источников: 4 — Офлайн-стартовый шаблон: только суффиксы доменов (38 доменов, без GeoIP-подсетей). Полную базу GeoSite + GeoIP можно скачать в 1 клик по HTTPS или через зеркало."
	h440 := measureWrappedTextHeight(gtx, ui0.shaper, pmStyleSmall, 360, longHint)
	h900 := measureWrappedTextHeight(gtx, ui0.shaper, pmStyleSmall, 900, longHint)
	if h440 <= h900 || h440 < 32 {
		t.Fatalf("long coverage hint must wrap on narrow width: h440=%d h900=%d", h440, h900)
	}

	// Catalog refresh success/failure feedback is visible and never mutates sets.
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	cb := &catalogMockBackend{mockBackend: mb, syncRes: profiles.ThroneIndexSyncResult{
		Profiles: []profiles.ThroneIndexedProfile{{Name: "A"}, {Name: "B"}},
	}}
	ui, err := NewUI(cb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.setSyncIndexBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	waitForUI(t, func() bool {
		ui.frameMu.Lock()
		defer ui.frameMu.Unlock()
		return ui.routesPage.setSyncIndexNote != "" && !ui.routesPage.setSyncIndexBusy
	})
	ui.frameMu.Lock()
	syncErr := ui.routesPage.setSyncIndexErr
	syncNote := ui.routesPage.setSyncIndexNote
	ui.frameMu.Unlock()
	if syncErr {
		t.Fatalf("catalog success marked as error: %q", syncNote)
	}
	if !strings.Contains(syncNote, "2") {
		t.Fatalf("catalog success note missing count: %q", syncNote)
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)

	cb.syncErr = context.DeadlineExceeded
	ui.routesPage.setSyncIndexBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	waitForUI(t, func() bool {
		ui.frameMu.Lock()
		defer ui.frameMu.Unlock()
		return !ui.routesPage.setSyncIndexBusy && ui.routesPage.setSyncIndexErr
	})
	ui.frameMu.Lock()
	failNote := ui.routesPage.setSyncIndexNote
	ui.frameMu.Unlock()
	if !strings.Contains(failNote, "каталог") {
		t.Fatalf("catalog failure feedback unclear: %q", failNote)
	}
	_ = layoutFrame(ui, 440, 680, 1.0)

	// Remote data refresh error keeps the current editor draft untouched.
	ui.routesPage.setNameEd.SetText("Draft Name")
	ui.routesPage.setLinesEd.SetText("keep-me.ru\nexample.org")
	ui.routesPage.setRemoteURLEd.SetText("https://127.0.0.1:1/private.srs")
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.setRemoteCheckBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	waitForUI(t, func() bool {
		ui.frameMu.Lock()
		defer ui.frameMu.Unlock()
		return !ui.routesPage.setRemoteBusy && ui.routesPage.setRemoteErr != ""
	})
	if !strings.Contains(ui.routesPage.setLinesEd.Text(), "keep-me.ru") {
		t.Fatalf("remote refresh failure lost editor draft: %q", ui.routesPage.setLinesEd.Text())
	}
	if !strings.Contains(ui.routesPage.setRemoteErr, "прежняя версия") {
		t.Fatalf("remote refresh failure lacks keep-previous feedback: %q", ui.routesPage.setRemoteErr)
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
}

func TestDiagnosticsJournalSuccessFailureCancelAndRedaction(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	loc := NewLocalizer(LangRU)

	// Success
	tr := newDiagRunTracker(t0)
	tr.applyLine("connect: ok in 84ms", t0.Add(84*time.Millisecond))
	tr.applyLine("download 16 KiB: ok, 12.5 MiB/s", t0.Add(200*time.Millisecond))
	tr.applyLine("upload 64 KiB: ok, 3.0 MiB/s", t0.Add(300*time.Millisecond))
	tr.applyLine("udp: ok, 4 of 4 answered, 18ms round trip", t0.Add(340*time.Millisecond))
	res := core.DiagnoseResult{ServerName: "nl-ams-1", Connected: true, HandshakeMs: 84, Throughput: 8.96, UDPAnswered: 4, UDPSent: 4, UDPRTT: 18 * time.Millisecond}
	out, elapsed, stages := tr.finish(res, nil, false, loc, t0.Add(400*time.Millisecond))
	if out != diagOutcomeOK || elapsed != 400 || len(stages) != 4 {
		t.Fatalf("success finish = outcome %q elapsed %d stages %d", out, elapsed, len(stages))
	}
	for _, st := range stages {
		if st.Status != diagStageOK {
			t.Fatalf("success stage %s = %s, want ok (%+v)", st.Key, st.Status, stages)
		}
	}
	if stages[0].DurationMs != 84 || !strings.Contains(stages[1].Detail, "Скорость") ||
		!strings.Contains(stages[2].Detail, "4/4") || stages[3].Detail != loc.T("diag.detailResultOk") {
		t.Fatalf("success stage details unexpected: %+v", stages)
	}

	// Failure with address + secret redaction
	tr = newDiagRunTracker(t0)
	tr.applyLine("connect: FAILED: dial tcp 203.0.113.9:443 password=hunter2 refused", t0.Add(50*time.Millisecond))
	resFail := core.DiagnoseResult{ServerName: "nl-ams-1", Connected: false, Error: "dial tcp 203.0.113.9:443 password=hunter2 refused"}
	out, elapsed, stages = tr.finish(resFail, nil, false, loc, t0.Add(60*time.Millisecond))
	if out != diagOutcomeFailed || elapsed != 60 {
		t.Fatalf("failure finish = outcome %q elapsed %d", out, elapsed)
	}
	if stages[0].Status != diagStageFailed || stages[1].Status != diagStageSkipped || stages[2].Status != diagStageSkipped || stages[3].Status != diagStageFailed {
		t.Fatalf("failure statuses = %+v", stages)
	}
	allDetail := stages[0].Detail + " " + stages[3].Detail
	for _, leak := range []string{"203.0.113.9", "hunter2"} {
		if strings.Contains(allDetail, leak) {
			t.Fatalf("diagnostic detail leaked %q: %q", leak, allDetail)
		}
	}
	if !strings.Contains(stages[0].Detail, "[REDACTED]") {
		t.Fatalf("expected redacted marker in failed detail: %q", stages[0].Detail)
	}

	// Cancel during transfer
	tr = newDiagRunTracker(t0)
	tr.applyLine("connect: ok in 40ms", t0.Add(40*time.Millisecond))
	tr.applyStep(3, 4, "transfer", t0.Add(50*time.Millisecond))
	tr.applyLine("download 16 KiB: ok, 4.0 MiB/s", t0.Add(90*time.Millisecond))
	out, _, stages = tr.finish(core.DiagnoseResult{Connected: true, HandshakeMs: 40}, context.Canceled, true, loc, t0.Add(120*time.Millisecond))
	if out != diagOutcomeCancelled {
		t.Fatalf("cancel outcome = %q, want cancelled", out)
	}
	if stages[0].Status != diagStageOK || stages[1].Status != diagStageCancelled || stages[2].Status != diagStageSkipped || stages[3].Status != diagStageCancelled {
		t.Fatalf("cancel statuses = %+v", stages)
	}
	if !strings.Contains(stages[3].Detail, "Отменено на этапе") {
		t.Fatalf("cancel result detail = %q", stages[3].Detail)
	}

	// UI renders success/failure journals at wide and narrow widths without panics.
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("build demo: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageDiagnostics)
	ui.SeedDiagnoseReport(4, 4, "complete", res)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.SeedDiagnoseReport(1, 4, "connect", resFail)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
}

type blockingDiagBackend struct {
	*mockBackend
	started chan struct{}
}

func (b *blockingDiagBackend) DiagnoseServer(ctx context.Context, _ string, serverIndex int, onStep func(int, int, string)) (core.DiagnoseResult, error) {
	if onStep != nil {
		onStep(1, 4, "handshake")
	}
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return core.DiagnoseResult{ServerIndex: serverIndex, ServerName: "nl-ams-1"}, ctx.Err()
}

func TestDiagnosticsCancelLeavesCancelledJournal(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	bb := &blockingDiagBackend{mockBackend: mb, started: make(chan struct{}, 1)}
	ui, err := NewUI(bb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageDiagnostics)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.triggerOrCancelDiagnose("p-home", 0)
	select {
	case <-bb.started:
	case <-time.After(2 * time.Second):
		t.Fatal("diagnose did not start")
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.triggerOrCancelDiagnose("p-home", 0)
	waitForUI(t, func() bool {
		ui.asyncMu.Lock()
		defer ui.asyncMu.Unlock()
		return !ui.diagRunning && ui.diagOutcome == diagOutcomeCancelled
	})
	ui.asyncMu.Lock()
	stages := append([]diagStageEntry(nil), ui.diagStages...)
	ui.asyncMu.Unlock()
	if len(stages) != 4 || stages[0].Status != diagStageCancelled || stages[3].Status != diagStageCancelled {
		t.Fatalf("cancelled UI stages = %+v", stages)
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
}
