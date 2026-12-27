package gui

import (
	"errors"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// TestDomainsTabLocalization verifies the three desktop routing tabs (mirroring
// Android), the combined Domains & sets page labels, and direct-routing wording.
func TestDomainsTabLocalization(t *testing.T) {
	cases := []struct {
		lang Lang
		want map[string]string
	}{
		{
			lang: LangRU,
			want: map[string]string{
				"routes.tabRules":        "Личные правила",
				"routes.tabLists":        "Домены и наборы",
				"routes.tabApps":         "Приложения",
				"routes.domainsTitle":    "Домены и сети",
				"routes.domainsSubtitle": "Общий список доменов и сетей для всех профилей.",
				"routes.reasonBypassVPN": "Домены и сети",
				"routes.quickZones":      "Домены — напрямую:",
				"routes.catchAllDirect":  "Напрямую (без VPN)",
				"split.exclude":          "Список — напрямую",
				"split.descDisabled":     "Общий список доменов и сетей не используется — сайты идут по правилам профиля.",
				"split.descExclude":      "Домены и IP из списка ниже идут напрямую (без VPN), всё остальное — через VPN.",
				"split.descInclude":      "Только домены и IP из списка ниже идут через VPN, всё остальное — напрямую.",
				"set.split.exHint":       "Указанные домены и сети идут напрямую, без туннеля.",
			},
		},
		{
			lang: LangEN,
			want: map[string]string{
				"routes.tabRules":        "Personal rules",
				"routes.tabLists":        "Domains & sets",
				"routes.tabApps":         "Apps",
				"routes.domainsTitle":    "Domains & networks",
				"routes.domainsSubtitle": "Global domain and network list for all profiles.",
				"routes.reasonBypassVPN": "Domains & networks",
				"routes.quickZones":      "Domains — direct:",
				"routes.catchAllDirect":  "Direct (no VPN)",
				"split.exclude":          "List — direct",
				"split.descDisabled":     "The global domain and network list is not used — sites follow the profile's rules.",
				"split.descExclude":      "Domains and IPs listed below go direct (without VPN); everything else goes through VPN.",
				"split.descInclude":      "Only domains and IPs listed below go through VPN; everything else goes direct.",
				"set.split.exHint":       "Listed domains and networks go direct (without the tunnel).",
			},
		},
	}
	for _, tc := range cases {
		loc := NewLocalizer(tc.lang)
		for key, want := range tc.want {
			if got := loc.T(key); got != want {
				t.Errorf("[%s] %s = %q, want %q", tc.lang, key, got, want)
			}
			if strings.Contains(strings.ToLower(loc.T(key)), "обход vpn") || strings.Contains(strings.ToLower(loc.T(key)), "bypass vpn") {
				t.Errorf("[%s] %s still advertises old Bypass VPN name: %q", tc.lang, key, loc.T(key))
			}
		}
	}

	// App split-tunnel exceptions are a separate concept and keep their wording.
	if got := NewLocalizer(LangRU).T("apps.modeDescExclude"); !strings.Contains(got, "в обход VPN") {
		t.Fatalf("RU apps.modeDescExclude unexpectedly changed: %q", got)
	}
	if got := NewLocalizer(LangEN).T("apps.modeDescExclude"); !strings.Contains(got, "bypassing VPN") {
		t.Fatalf("EN apps.modeDescExclude unexpectedly changed: %q", got)
	}
}

// TestDomainsTabValidatesNormalizesAndDedupes verifies the Domains tab rejects
// invalid/duplicate entries, stores canonical values, and persists deletes.
func TestDomainsTabValidatesNormalizesAndDedupes(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1280, 800, 1.0)

	// Invalid domain is rejected with a visible error.
	ui.routesPage.bypassDomEd.SetText("http://bad domain")
	ui.routesPage.bypassDomAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 0 {
		t.Fatalf("invalid domain persisted: %v", got)
	}
	if ui.routesPage.bypassErr != ui.t("set.invalidDomain") {
		t.Fatalf("invalid domain error = %q, want %q", ui.routesPage.bypassErr, ui.t("set.invalidDomain"))
	}

	// Valid domain is canonicalized (case + trailing dot) and clears the input.
	ui.routesPage.bypassDomEd.SetText("Example.COM.")
	ui.routesPage.bypassDomAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	got := mb.GetSettings().SplitTunnel.Domains
	if len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("normalized domains = %v, want [example.com]", got)
	}
	if ui.routesPage.bypassErr != "" {
		t.Fatalf("unexpected error after valid domain: %q", ui.routesPage.bypassErr)
	}
	if txt := ui.routesPage.bypassDomEd.Text(); txt != "" {
		t.Fatalf("domain input not cleared after save: %q", txt)
	}

	// Duplicate normalized domain is rejected.
	ui.routesPage.bypassDomEd.SetText("EXAMPLE.com")
	ui.routesPage.bypassDomAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 1 {
		t.Fatalf("duplicate domain persisted: %v", got)
	}
	if ui.routesPage.bypassErr != ui.t("set.duplicate") {
		t.Fatalf("duplicate domain error = %q, want %q", ui.routesPage.bypassErr, ui.t("set.duplicate"))
	}

	// Invalid CIDR is rejected.
	ui.routesPage.bypassCIDREd.SetText("10.0.0.0/33")
	ui.routesPage.bypassCIDRAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.CIDRs; len(got) != 0 {
		t.Fatalf("invalid CIDR persisted: %v", got)
	}
	if ui.routesPage.bypassErr != ui.t("set.invalidCIDR") {
		t.Fatalf("invalid CIDR error = %q, want %q", ui.routesPage.bypassErr, ui.t("set.invalidCIDR"))
	}

	// Valid CIDR is canonicalized and deduplicated.
	ui.routesPage.bypassCIDREd.SetText("10.1.2.3/8")
	ui.routesPage.bypassCIDRAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	gotCIDRs := mb.GetSettings().SplitTunnel.CIDRs
	if len(gotCIDRs) != 1 || gotCIDRs[0] != "10.0.0.0/8" {
		t.Fatalf("normalized CIDRs = %v, want [10.0.0.0/8]", gotCIDRs)
	}
	ui.routesPage.bypassCIDREd.SetText("10.0.0.0/8")
	ui.routesPage.bypassCIDRAdd.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.CIDRs; len(got) != 1 {
		t.Fatalf("duplicate CIDR persisted: %v", got)
	}
	if ui.routesPage.bypassErr != ui.t("set.duplicate") {
		t.Fatalf("duplicate CIDR error = %q, want %q", ui.routesPage.bypassErr, ui.t("set.duplicate"))
	}

	// Mode switch persists, and deleting a chip removes the stored domain.
	ui.routesPage.bypassModeBtns[1].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if mode := mb.GetSettings().SplitTunnel.Mode; mode != settings.SplitTunnelExclude {
		t.Fatalf("mode = %q, want %q", mode, settings.SplitTunnelExclude)
	}
	if len(ui.routesPage.bypassDomDel) != 1 {
		t.Fatalf("expected 1 domain chip clickable, got %d", len(ui.routesPage.bypassDomDel))
	}
	ui.routesPage.bypassDomDel[0].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 0 {
		t.Fatalf("domain not deleted: %v", got)
	}
}

type splitFailBackend struct {
	*mockBackend
	fail bool
}

func (f *splitFailBackend) SetSplitTunnel(cfg settings.SplitTunnelSettings) error {
	if f.fail {
		return errors.New("simulated split failure")
	}
	return f.mockBackend.SetSplitTunnel(cfg)
}

// TestDomainsTabDeleteFailureReported verifies deletion errors are not swallowed.
func TestDomainsTabDeleteFailureReported(t *testing.T) {
	mb := newMockBackend()
	mb.prefs.SplitTunnel = settings.SplitTunnelSettings{
		Mode:    settings.SplitTunnelExclude,
		Domains: []string{"example.com"},
	}
	fb := &splitFailBackend{mockBackend: mb}
	ui, err := NewUI(fb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if len(ui.routesPage.bypassDomDel) != 1 {
		t.Fatalf("expected 1 domain chip clickable, got %d", len(ui.routesPage.bypassDomDel))
	}
	fb.fail = true
	ui.routesPage.bypassDomDel[0].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if got := mb.GetSettings().SplitTunnel.Domains; len(got) != 1 {
		t.Fatalf("failed delete should keep domain, got %v", got)
	}
	if !strings.Contains(ui.routesPage.bypassErr, "simulated split failure") {
		t.Fatalf("delete failure not surfaced, bypassErr=%q", ui.routesPage.bypassErr)
	}
}

// TestDomainsRenamePreservesRuleSetDirectAction ensures the Rule Sets action
// column still says Direct/Напрямую after decoupling it from the tab label.
func TestDomainsRenamePreservesRuleSetDirectAction(t *testing.T) {
	for _, tc := range []struct {
		lang Lang
		want string
	}{
		{LangRU, "Напрямую"},
		{LangEN, "Direct"},
	} {
		ui, err := NewUI(newMockBackend(), nil)
		if err != nil {
			t.Fatalf("NewUI: %v", err)
		}
		ui.loc = NewLocalizer(tc.lang)
		if got := ui.ruleSetActionLabel(profiles.RouteActionDirect); got != tc.want {
			t.Fatalf("[%s] direct RuleSet action = %q, want %q", tc.lang, got, tc.want)
		}
		if got := ui.ruleSetActionLabel(profiles.RouteActionDirect); got == ui.t("routes.tabLists") {
			t.Fatalf("[%s] RuleSet direct action must not reuse tab label %q", tc.lang, ui.t("routes.tabLists"))
		}
	}
}
