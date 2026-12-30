package mobile

import (
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func (*stubPlatformBridge) BlockTraffic() bool { return true }

type blockingBridge struct {
	stubPlatformBridge
	block func() bool
}

func (b *blockingBridge) BlockTraffic() bool { return b.block() }

func TestMobileProtectionConfirmedBeforeActive(t *testing.T) {
	var hook mobileKillSwitchHook
	for _, success := range []bool{false, true, false} {
		wasActive := hook.Active()
		called := false
		hook.bridge = &blockingBridge{block: func() bool {
			if hook.Active() != wasActive {
				t.Fatal("marked active before establishing VPN")
			}
			called = true
			return success
		}}
		err := hook.Engage(nil)
		if !called || (err == nil) != success || hook.Active() != success {
			t.Fatalf("success=%t, err=%v active=%t", success, err, hook.Active())
		}
	}
}

func TestVPNAppOnlyInclude(t *testing.T) {
	cfg := settings.SplitTunnelSettings{Mode: "only", Apps: []string{"example.app"}}
	m, err := core.NewSplitMatcher(vpnDestinationRules(cfg))
	if err != nil || m.ShouldDirect("", netip.MustParseAddr("203.0.113.1")) {
		t.Fatalf("selected app bypasses tunnel: %v", err)
	}
	cfg.CIDRs = []string{"192.0.2.0/24"}
	m, err = core.NewSplitMatcher(vpnDestinationRules(cfg))
	if err != nil || !m.ShouldDirect("", netip.MustParseAddr("203.0.113.1")) || m.ShouldDirect("", netip.MustParseAddr("192.0.2.1")) {
		t.Fatalf("explicit destination rules lost: %v", err)
	}
}

func TestVPNNativeAppScopeOnlyChangesUnmatchedDirectFallback(t *testing.T) {
	meta := profiles.ProfileMeta{
		DefaultRouteAction: profiles.RouteActionDirect,
		ServerNames:        []string{"Primary", "Backup"},
		RuleSetIDs:         []string{"test-set"},
		RoutingRules: []profiles.RouteRule{
			{ID: "local", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "local.invalid", Action: profiles.RouteActionDirect},
			{ID: "deny", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "deny.invalid", Action: profiles.RouteActionBlock},
			{ID: "proxy", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "force.invalid", Action: profiles.RouteActionProxy},
			{ID: "backup", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "backup.invalid", Action: profiles.RouteActionServer, ServerName: "Backup"},
		},
	}
	sets := []profiles.RuleSet{
		{ID: "test-set", Enabled: true, Name: "Local test destinations", DefaultAction: profiles.RouteActionDirect, Suffixes: []string{"set.invalid"}},
	}
	split := vpnDestinationRules(settings.SplitTunnelSettings{Mode: "include", Apps: []string{"example.chat", "example.browser"}})
	base := compileProfileRoutingConfig(meta, split, sets, nil)
	wantRoutes := map[string]core.RouteAction{
		"local.invalid":  core.RouteActionDirect,
		"deny.invalid":   core.RouteActionBlock,
		"force.invalid":  core.RouteActionProxy,
		"backup.invalid": core.ServerAction("Backup"),
		"set.invalid":    core.RouteActionDirect,
	}
	for _, selected := range []bool{false, true} {
		readDecision := func(host, network string) core.RouteDecision {
			t.Helper()
			var dec core.RouteDecision
			raw := evaluateRouteConfigJSON(base, meta.ServerNames, network, host, "", mobileRouteCheckScope{nativeSelected: selected})
			if err := json.Unmarshal([]byte(raw), &dec); err != nil {
				t.Fatal(err)
			}
			return dec
		}
		for host, want := range wantRoutes {
			if dec := readDecision(host, "tcp"); !dec.Matched || dec.Action != want {
				t.Errorf("selected=%t host=%s: got %+v, want explicit %q", selected, host, dec, want)
			}
		}
		want := core.RouteActionProxy // the legacy profile fallback has already been migrated
		if dec := readDecision("other.invalid", "udp"); dec.Matched || dec.Action != want {
			t.Errorf("selected=%t: got %+v, want fallback %q", selected, dec, want)
		}
	}
	for _, action := range []core.RouteAction{core.RouteActionDirect, core.RouteActionBlock, core.ServerAction("Backup")} {
		var got core.RouteDecision
		raw := evaluateRouteConfigJSON(core.RoutingConfig{DefaultAction: action}, meta.ServerNames, "tcp", "other.invalid", "", mobileRouteCheckScope{nativeSelected: true})
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Action != action {
			t.Errorf("native package selection changed explicit fallback %q: %+v (%v)", action, got, err)
		}
	}
}

func TestVPNAppScopeRouteChecksAndLocalReload(t *testing.T) {
	ctrl := newTestController(t)
	// A synthetic loopback exit and unread pipe: no real packets or remote links.
	link := makeValidTestLink(t, "Local test", "127.0.0.1:19451")
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(ctrl.ImportWithModeJSON("Local route test", []byte(link), "combined_profile", false)), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatalf("local fixture import failed: %v", err)
	}
	pid := imp.Profiles[0].ID
	const routing = `{"default_action":"direct","rules":[{"id":"local","enabled":true,"domains":["full:local.invalid"],"action":"direct"}]}`
	if err := ctrl.SetProfileRoutingJSON(pid, routing); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.SetSplitTunnelJSON(`{"mode":"include","apps":["com.example.messaging"]}`); err != nil {
		t.Fatal(err)
	}
	readDecision := func(raw string) core.RouteDecision {
		t.Helper()
		var dec core.RouteDecision
		if err := json.Unmarshal([]byte(raw), &dec); err != nil {
			t.Fatal(err)
		}
		return dec
	}
	pending := readDecision(ctrl.EvaluateRouteJSON(pid, "tcp", "other.invalid", ""))
	if !pending.InsufficientData || pending.Action != core.RouteActionProxy {
		t.Fatalf("saved selection without native confirmation was treated as active: %+v", pending)
	}

	r, w := makePipeFD(t)
	defer closeFD(w)
	if err := ctrl.StartVPNWithAppSelection(pid, int32(r), 1500, "198.18.0.1/30", "198.18.0.2", "block", true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrl.Stop() })
	verify := func(host string, want core.RouteAction) {
		t.Helper()
		saved := readDecision(ctrl.EvaluateRouteJSON(pid, "tcp", host, ""))
		draft := readDecision(ctrl.EvaluateDraftRouteJSON(pid, routing, "tcp", host, ""))
		var live mobileActiveRouteEvalResult
		if err := json.Unmarshal([]byte(ctrl.EvaluateActiveRouteJSON("tcp", host, "")), &live); err != nil || !live.Active || live.Decision == nil {
			t.Fatalf("active route check unavailable: %+v %v", live, err)
		}
		for _, d := range []core.RouteDecision{saved, draft, *live.Decision} {
			if d.Action != want || !d.InsufficientData || d.ExplanationRU == "" || d.ExplanationEN == "" {
				t.Errorf("host=%s route check inconsistent/unqualified: %+v want %q (for admitted traffic)", host, d, want)
			}
		}
	}
	verify("other.invalid", core.RouteActionProxy)
	verify("local.invalid", core.RouteActionDirect)

	snap := ctrl.engine.Snapshot()
	meta, err := ctrl.store.GetMeta(pid)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the engine-published/Controller-not-yet-published window.
	ctrl.mu.Lock()
	ctrl.activeSessionID = 0
	ctrl.mu.Unlock()
	res, err := ctrl.reloadActiveProfileRouting(meta)
	ctrl.mu.Lock()
	ctrl.activeSessionID = snap.SessionID
	ctrl.mu.Unlock()
	if err != nil || res.Applied || res.Status != core.RoutingStatusPendingApply || ctrl.engine.Snapshot().PolicyRevision != snap.PolicyRevision {
		t.Fatalf("unpublished scope replaced active policy: %+v %v", res, err)
	}
	verify("other.invalid", core.RouteActionProxy)
	res, err = ctrl.reloadActiveProfileRouting(meta)
	if err != nil || !res.Applied || res.PolicyRevision != snap.PolicyRevision+1 {
		t.Fatalf("confirmed session reload not applied: %+v %v", res, err)
	}
	verify("other.invalid", core.RouteActionProxy)
	verify("local.invalid", core.RouteActionDirect)

	if err := ctrl.SetSplitTunnelJSON(`{"mode":"include","apps":[]}`); err != nil {
		t.Fatal(err)
	}
	before := ctrl.engine.Snapshot().PolicyRevision
	res, err = ctrl.reloadActiveProfileRouting(meta)
	if err != nil || res.Applied || !res.NeedsReconnect || ctrl.engine.Snapshot().PolicyRevision != before {
		t.Fatalf("empty app selection bypassed native restart validation: %+v %v", res, err)
	}
}
