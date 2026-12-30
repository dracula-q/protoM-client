package routingcompile_test

import (
	"net/netip"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func TestProfileAppIncludeIsDestinationPolicyScope(t *testing.T) {
	meta := profiles.ProfileMeta{
		DefaultRouteAction: profiles.RouteActionDirect,
		ServerNames:        []string{"main", "backup"},
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitInclude,
			Apps: []string{`C:\Programs\Chosen\client.exe`, "/opt/chosen/client", "selected-tool"},
		},
		RoutingRules: []profiles.RouteRule{
			{ID: "local", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "local.example", Action: profiles.RouteActionDirect},
			{ID: "block", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "blocked.example", Action: profiles.RouteActionBlock},
			{ID: "pin", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "pinned.example", Action: profiles.RouteActionServer, ServerName: "backup"},
			{ID: "app-direct", Enabled: true, MatchType: profiles.RouteMatchApp, Value: "selected-tool", Action: profiles.RouteActionDirect},
		},
		RuleSetLinks: []profiles.ProfileRuleSetLink{{RuleSetID: "a-set", Enabled: true, Action: profiles.RouteActionProxy}},
		RoutingLayers: []profiles.RoutingLayer{{
			ID: "addon", Enabled: true, RuleSetIDs: []string{"b-set"},
			RuleActions: map[string]string{"b-set": profiles.RouteActionDirect},
		}},
	}
	sets := []profiles.RuleSet{
		{ID: "a-set", Name: "Proxy sample", Enabled: true, Domains: []string{"through.example", "local.example"}},
		{ID: "b-set", Name: "Direct sample", Enabled: true, Domains: []string{"layer.example"}},
	}
	split := core.SplitTunnelConfig{Mode: core.SplitTunnelExclude, Domains: []string{"legacy.example"}}
	cfg := routingcompile.BuildDesktopCoreRoutingConfig(meta, split, sets)
	cfg, _, err := core.NormalizeRoutingConfig(nil, nil, &cfg, split)
	if err != nil {
		t.Fatal(err)
	}
	r, err := core.NewRouter(cfg, "main", "backup")
	if err != nil {
		t.Fatal(err)
	}
	const selected = `C:\Programs\Chosen\Client.EXE`
	const unselected = `C:\Programs\Other\client.exe` // same basename, different absolute path
	for _, nw := range []string{"tcp", "udp"} {
		for _, tc := range []struct {
			host, app string
			action    core.RouteAction
			rule      string
		}{
			{"neutral.example", selected, core.RouteActionProxy, "app-split-include"},
			{"neutral.example", "/opt/chosen/client", core.RouteActionProxy, "app-split-include"},
			{"neutral.example", "selected-tool", core.RouteActionDirect, "app-direct"},
			{"local.example", selected, core.RouteActionDirect, "local"},
			{"blocked.example", selected, core.RouteActionBlock, "block"},
			{"pinned.example", selected, core.ServerAction("backup"), "pin"},
			{"through.example", selected, core.RouteActionProxy, "rs-a-set"},
			{"layer.example", selected, core.RouteActionDirect, "layer-addon-b-set"},
			{"legacy.example", selected, core.RouteActionDirect, "split-exclude"},
			{"through.example", unselected, core.RouteActionDirect, "app-split-outside"},
			{"pinned.example", unselected, core.RouteActionDirect, "app-split-outside"},
			{"blocked.example", unselected, core.RouteActionDirect, "app-split-outside"},
		} {
			d := r.Evaluate(core.RouteTarget{Network: nw, Host: tc.host, App: tc.app})
			if d.Action != tc.action || d.RuleID != tc.rule {
				t.Errorf("%s %s %s: got %s (%s), want %s (%s)", nw, tc.app, tc.host, d.Action, d.RuleID, tc.action, tc.rule)
			}
		}
	}
	learnedIP := netip.MustParseAddr("192.0.2.11")
	r.RecordDNS("pinned.example", []netip.Addr{learnedIP}, time.Minute)
	if d := r.Evaluate(core.RouteTarget{Network: "udp", IP: learnedIP, App: selected}); d.Action != core.ServerAction("backup") {
		t.Errorf("selected app must honor DNS-learned destination pin: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "udp", IP: learnedIP, App: unselected}); d.Action != core.RouteActionDirect {
		t.Errorf("DNS-learned destination pin must not select an unselected app: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "neutral.example", AppUnknown: true}); d.Action != core.RouteActionBlock || d.Reason != "unknown_app_owner" {
		t.Errorf("unknown owner must not silently fall through to direct: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "local.example", AppUnknown: true}); d.Action != core.RouteActionDirect || d.RuleID != "local" {
		t.Errorf("explicit destination bypass applies as before for unknown owner: %+v", d)
	}
	sharedIP := netip.MustParseAddr("192.0.2.12")
	r.RecordDNS("local.example", []netip.Addr{sharedIP}, time.Minute)
	r.RecordDNS("neutral.example", []netip.Addr{sharedIP}, time.Minute)
	if d := r.Evaluate(core.RouteTarget{Network: "udp", IP: sharedIP, AppUnknown: true}); d.Action != core.RouteActionBlock || d.Reason != "unknown_app_owner" || !d.Ambiguous {
		t.Errorf("a direct rule for one DNS name must not hide unknown-owner fallback on a shared IP: %+v", d)
	}

	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "pinned.example"}); d.Action != core.ServerAction("backup") {
		t.Errorf("dry Run with no app still previews the destination pin: %+v", d)
	}

	snapshot := r.Config()
	snapshot.AppInclude.Apps[0] = "/mutated"
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "neutral.example", App: selected}); d.Action != core.RouteActionProxy {
		t.Errorf("routing snapshot mutated the live allow-list: %+v", d)
	}

	meta.DefaultRouteAction = profiles.RouteActionBlock
	blockCfg := routingcompile.BuildDesktopCoreRoutingConfig(meta, split, sets)
	if d, err := core.EvaluateRoute(blockCfg, core.RouteTarget{Network: "tcp", Host: "through.example", App: unselected}); err != nil || d.Action != core.RouteActionDirect {
		t.Errorf("legacy Block default must not capture unselected apps: %+v, %v", d, err)
	}

	meta.DefaultRouteAction = profiles.RouteActionDirect
	meta.AppSplit.Apps = nil
	emptyCfg := routingcompile.BuildDesktopCoreRoutingConfig(meta, split, sets)
	if d, err := core.EvaluateRoute(emptyCfg, core.RouteTarget{Network: "tcp", Host: "through.example", App: selected}); err != nil || d.Action != core.RouteActionDirect {
		t.Errorf("empty selection does not select traffic by destination: %+v, %v", d, err)
	}
}

func TestLegacyDomainIncludeStillUsesDestinationOnlyPolicy(t *testing.T) {
	split := core.SplitTunnelConfig{Mode: core.SplitTunnelInclude, Domains: []string{"included.example"}}
	cfg := routingcompile.BuildDesktopCoreRoutingConfig(profiles.ProfileMeta{}, split, nil)
	if cfg.AppInclude != nil {
		t.Fatal("legacy domain policy must not require process attribution")
	}
	r, err := core.NewRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if d := r.Evaluate(core.RouteTarget{Host: "included.example", AppUnknown: true}); d.Action != core.RouteActionProxy {
		t.Errorf("legacy included domain should still use the VPN: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Host: "other.example", AppUnknown: true}); d.Action != core.RouteActionDirect {
		t.Errorf("legacy non-included domain should still use direct: %+v", d)
	}
}

func TestLegacyMobileCompilationDoesNotAddDesktopAppGate(t *testing.T) {
	meta := profiles.ProfileMeta{
		DefaultRouteAction: profiles.RouteActionDirect,
		AppSplit:           profiles.AppSplitConfig{Mode: profiles.AppSplitInclude}, // imported desktop profile
		RoutingRules: []profiles.RouteRule{{
			ID: "block", Enabled: true, MatchType: profiles.RouteMatchDomainExact,
			Value: "blocked.example", Action: profiles.RouteActionBlock,
		}},
	}
	cfg := routingcompile.BuildCoreRoutingConfig(meta, core.SplitTunnelConfig{}, nil)
	if cfg.AppInclude != nil {
		t.Fatal("mobile compiler must not require desktop process allow-list")
	}
	if d, err := core.EvaluateRoute(cfg, core.RouteTarget{Network: "tcp", Host: "blocked.example"}); err != nil || d.Action != core.RouteActionBlock {
		t.Errorf("an empty imported AppSplit must not disable explicit rules in legacy compilation: %+v, %v", d, err)
	}
}
