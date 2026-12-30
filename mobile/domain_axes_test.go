package mobile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func TestAndroidIndependentModesSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	secrets := newMemSecretBridge(true)
	open := func() *Controller {
		t.Helper()
		c, err := NewController(dir, secrets, &stubPlatformBridge{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// A genuine pre-upgrade disk snapshot: destination-only include used
	// to admit all packages, including browsers not named in an app list.
	old := settings.Default()
	old.SplitTunnel = settings.SplitTunnelSettings{Mode: "only", Domains: []string{"regional.invalid"}}
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, settings.FileName), raw, 0600); err != nil {
		t.Fatal(err)
	}
	read := func(c *Controller) settings.SplitTunnelSettings {
		t.Helper()
		var got settings.Settings
		if err := json.Unmarshal([]byte(c.GetSettingsJSON()), &got); err != nil {
			t.Fatal(err)
		}
		return got.SplitTunnel
	}
	c := open()
	t.Cleanup(func() { _ = c.Close() })
	if s := read(c); s.Mode != "disabled" || s.DomainMode != "include" || !slices.Equal(s.Domains, old.SplitTunnel.Domains) {
		t.Fatalf("destination-only migration = %+v", s)
	}
	for _, row := range []struct{ input, app, domain string }{
		{`{"mode":"include","apps":["com.test.chat"]}`, "include", "disabled"},
		{`{"mode":"include","apps":["com.test.chat"],"cidrs":["192.0.2.0/24"]}`, "include", "include"},
		{`{"mode":"exclude","apps":["com.test.chat"],"domains":["regional.invalid"]}`, "exclude", "exclude"},
		{`{"mode":"include","domain_mode":"exclude","apps":["com.test.chat"]}`, "include", "exclude"},
		{`{"mode":"exclude","domain_mode":"include","apps":["com.test.chat"]}`, "exclude", "include"},
		{`{"mode":"include","domain_mode":"include","domains":["regional.invalid"]}`, "include", "include"},
		{`{"mode":"disabled","domain_mode":"include"}`, "disabled", "include"},
	} {
		if err := c.SetSplitTunnelJSON(row.input); err != nil {
			t.Fatal(err)
		}
		if s := read(c); s.Mode != row.app || s.DomainMode != row.domain {
			t.Fatalf("%s => %+v", row.input, s)
		}
	}
	for _, bad := range []string{
		`{"mode":"unexpected","domain_mode":"exclude"}`,
		`{"mode":"include","domain_mode":"unexpected"}`,
		`{"mode":"include","domain_mode":"exclude","cidrs":["bad-prefix"]}`,
	} {
		if err := c.SetSplitTunnelJSON(bad); err == nil {
			t.Fatalf("accepted malformed %s", bad)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c = open()
	if s := read(c); s.Mode != "disabled" || s.DomainMode != "include" || len(s.Domains)+len(s.CIDRs)+len(s.Apps) != 0 {
		t.Fatalf("persisted empty domain allowlist = %+v", s)
	}
}

func TestAndroidPackageAndDomainModesLive(t *testing.T) {
	for _, appMode := range []string{"disabled", "exclude", "include"} {
		t.Run(appMode, func(t *testing.T) { exerciseAndroidDomainModes(t, appMode) })
	}
}

func exerciseAndroidDomainModes(t *testing.T, appMode string) {
	t.Helper()
	// No network or phone required. Start the production bridge with an
	// adopted pipe FD and recorded Android package selection.
	c := newTestController(t)
	link := makeValidTestLink(t, "Primary", "127.0.0.1:19451") + "\n" + makeValidTestLink(t, "Regional", "127.0.0.1:19452")
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(c.ImportWithModeJSON("two exits", []byte(link), "combined_profile", false)), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatalf("local import: %+v (%v)", imp, err)
	}
	id := imp.Profiles[0].ID
	const personal = `{"default_action":"server:Regional","rules":[{"id":"deny","enabled":true,"domains":["full:deny.regional.invalid"],"action":"block"},{"id":"pinned","enabled":true,"domains":["full:forced.invalid"],"action":"server:Primary"}]}`
	if err := c.SetProfileRoutingJSON(id, personal); err != nil {
		t.Fatal(err)
	}
	var selected []string
	switch appMode {
	case "include":
		selected = []string{"com.test.browser"}
	case "exclude":
		selected = []string{"com.test.outside"}
	}
	set := func(mode string, populated bool) {
		t.Helper()
		s := settings.SplitTunnelSettings{Mode: appMode, DomainMode: mode, Apps: selected}
		if populated {
			s.Domains, s.CIDRs = []string{"regional.invalid"}, []string{"192.0.2.0/24"}
		}
		raw, _ := json.Marshal(s)
		if err := c.SetSplitTunnelJSON(string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	set("include", true)
	a, b := makePipeFD(t)
	defer closeFD(b)
	native, _ := json.Marshal(map[string]any{"mode": appMode, "requested_apps": selected, "apps": selected})
	if err := c.StartVPNWithPackageFilter(id, int32(a), 1500, "198.18.0.1/30", "198.18.0.2", "block", string(native)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Stop() })
	primary, regional := core.ServerAction("Primary"), core.ServerAction("Regional")
	outside := core.RouteActionDirect
	if appMode == "disabled" {
		outside = primary
	}
	for _, tc := range []struct {
		mode      string
		populated bool
		matched   core.RouteAction
		other     core.RouteAction
	}{
		{"include", true, regional, core.RouteActionDirect},
		{"exclude", true, core.RouteActionDirect, regional},
		{"include", false, core.RouteActionDirect, core.RouteActionDirect},
		{"exclude", false, regional, regional},
		{"disabled", true, regional, regional},
		{"disabled", false, regional, regional},
	} {
		set(tc.mode, tc.populated)
		var reload mobileReloadResult
		if err := json.Unmarshal([]byte(c.ReloadActiveRoutingJSON()), &reload); err != nil || !reload.OK || reload.NeedsReconnect || reload.Status != core.RoutingStatusActive {
			t.Fatalf("%s reload = %+v (%v)", tc.mode, reload, err)
		}
		for _, netw := range []string{"tcp", "udp"} {
			for _, target := range []struct {
				host, pkg string
				want      core.RouteAction
			}{
				{"sub.regional.invalid", "com.test.browser", tc.matched},
				{"192.0.2.9", "com.test.browser", tc.matched},
				{"neutral.invalid", "com.test.browser", tc.other},
				{"forced.invalid", "com.test.browser", primary},
				{"deny.regional.invalid", "com.test.browser", core.RouteActionBlock},
				{"forced.invalid", "com.test.outside", outside},
			} {
				var live mobileActiveRouteEvalResult
				if err := json.Unmarshal([]byte(c.EvaluateActiveRouteJSON(netw, target.host, target.pkg)), &live); err != nil || !live.Active || live.Decision == nil {
					t.Fatalf("%s no live decision: %+v", tc.mode, live)
				}
				var saved, draft core.RouteDecision
				for _, preview := range []struct {
					raw string
					dst *core.RouteDecision
				}{
					{c.EvaluateRouteJSON(id, netw, target.host, target.pkg), &saved},
					{c.EvaluateDraftRouteJSON(id, personal, netw, target.host, target.pkg), &draft},
				} {
					if err := json.Unmarshal([]byte(preview.raw), preview.dst); err != nil {
						t.Fatal(err)
					}
				}
				if live.Decision.Action != target.want || saved.Action != target.want || draft.Action != target.want {
					t.Fatalf("%s populated=%v %s %s %s wanted %q; active=%+v saved=%+v draft=%+v", tc.mode, tc.populated, netw, target.host, target.pkg, target.want, *live.Decision, saved, draft)
				}
			}
		}
	}
}
