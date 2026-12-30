package mobile

import (
	"encoding/json"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestPublicVPNPackageEvidenceStartReloadAndPreview(t *testing.T) {
	c := newTestController(t)
	link := makeValidTestLink(t, "loopback", "127.0.0.1:19451")
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(c.ImportWithModeJSON("local", []byte(link), "combined_profile", false)), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatal("fixture import")
	}
	id := imp.Profiles[0].ID
	meta, _ := c.store.GetMeta(id)
	imported := profiles.AppSplitConfig{Mode: "include", Apps: []string{"org.test.browser"}}
	if _, err := c.store.PatchProfile(id, profiles.ProfilePatch{ExpectedRevision: meta.Revision(), AppSplit: &imported}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSplitTunnelJSON(`{"mode":"include","apps":["org.test.browser","test.notinstalled"]}`); err != nil {
		t.Fatal(err)
	}
	start := func(raw string) error {
		a, b := makePipeFD(t)
		defer closeFD(b)
		return c.StartVPNWithPackageFilter(id, int32(a), 1500, "198.18.0.1/30", "198.18.0.2", "block", raw)
	}
	for _, bad := range []string{
		`{"mode":"disabled","requested_apps":[],"apps":[]}`,
		`{"mode":"include","requested_apps":["old.browser"],"apps":["org.test.browser"]}`,
		`{"mode":"include","requested_apps":["org.test.browser","test.notinstalled"],"apps":["some.other"]}`,
	} {
		if err := start(bad); err == nil {
			t.Fatalf("accepted stale or wrong package evidence %s", bad)
		}
	}
	a, b := makePipeFD(t)
	defer closeFD(b)
	if err := c.StartVPNWithPackageFilter(id, int32(a), 1500, "198.18.0.1/30", "198.18.0.2", "block",
		`{"mode":"include","requested_apps":["test.notinstalled","org.test.browser"],"apps":["org.test.browser"]}`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Stop() })
	var d mobileActiveRouteEvalResult
	if err := json.Unmarshal([]byte(c.EvaluateActiveRouteJSON("tcp", "local.test", "some.other")), &d); err != nil || !d.Active || d.Decision == nil || d.Decision.Reason != "outside_android_vpn" {
		t.Fatalf("missing active package exclusion: %+v %v", d, err)
	}
	if err := json.Unmarshal([]byte(c.EvaluateActiveRouteJSON("tcp", "local.test", "org.test.browser")), &d); err != nil || !d.Active || d.Decision == nil || d.Decision.Action != core.RouteActionProxy {
		t.Fatalf("allowed fallback wrong: %+v %v", d, err)
	}
	if err := c.SetSplitTunnelJSON(`{"mode":"include","apps":["some.other"]}`); err != nil {
		t.Fatal(err)
	}
	meta, _ = c.store.GetMeta(id)
	prev := c.engine.Snapshot()
	reload, err := c.reloadActiveProfileRouting(meta)
	if err != nil || reload.Applied || !reload.NeedsReconnect || prev.PolicyRevision != c.engine.Snapshot().PolicyRevision {
		t.Fatalf("stale OS filter hot-reloaded: %+v %v", reload, err)
	}
}

func TestAndroidStrictAppRulesAndExcludeEvidence(t *testing.T) {
	filter := androidPackageFilter{AppSplitConfig: profiles.AppSplitConfig{Mode: "exclude", Apps: []string{"org.test.app"}}}
	meta := profiles.ProfileMeta{AppSplit: filter.AppSplitConfig}
	if err := validateAndroidProfile(meta, filter.AppSplitConfig); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"block", "direct", "server"} {
		meta.RoutingRules = []profiles.RouteRule{{Enabled: true, MatchType: profiles.RouteMatchApp, Value: "org.test.app", Action: action}}
		if err := validateAndroidProfile(meta, filter.AppSplitConfig); err == nil {
			t.Fatalf("accepted unenforceable Android %s process rule", action)
		}
	}
	scope := mobileRouteCheckScope{filter: filter}
	if _, ok := scope.outsidePackage("org.test.app"); !ok {
		t.Fatal("omitted actual Android denylist")
	}
	if _, ok := scope.outsidePackage("Other app"); ok {
		t.Fatal("display label is not an app owner")
	}
}
