package desktopshared

import (
	"net/netip"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
)

func TestDesktopSplitCIDRsNeverPreemptVPNRuleOrAppGate(t *testing.T) {
	split := core.SplitTunnelConfig{Mode: core.SplitTunnelExclude, CIDRs: []string{"198.51.100.0/24"}}
	net := netip.MustParsePrefix(split.CIDRs[0])
	ip := netip.MustParseAddr("198.51.100.42")
	// A caller may supply a fully authoritative profile router in which an
	// entire legacy CIDR was intentionally removed. Don't resurrect it.
	authoritative, err := core.NewRouter(core.RoutingConfig{DefaultAction: core.RouteActionProxy})
	if err != nil {
		t.Fatal(err)
	}
	var onlyVPN platform.TunConfig
	if err := ConfigureTunRouting(&onlyVPN, split, authoritative); err != nil || len(onlyVPN.BypassCIDRs) != 0 || onlyVPN.AllowDirectBypass {
		t.Fatalf("raw split config resurrected a removed direct route: %+v (%v)", onlyVPN, err)
	}
	for _, action := range []core.RouteAction{core.RouteActionProxy, core.RouteActionBlock, core.ServerAction("edge")} {
		cfg := core.RoutingConfigFromSplit(split)
		// The narrower rule wins in the router. A raw OS /24 would instead
		// send this address out on the physical interface without asking it.
		cfg.Rules = append([]core.RouteRule{{ID: "priority", CIDRs: []string{ip.String() + "/32"}, Action: action}}, cfg.Rules...)
		r, err := core.NewRouter(cfg, "edge")
		if err != nil {
			t.Fatal(err)
		}
		var tun platform.TunConfig
		if err := ConfigureTunRouting(&tun, split, r); err != nil || len(tun.BypassCIDRs) != 0 || !tun.AllowDirectBypass {
			t.Fatalf("%s: OS route bypasses policy or direct socket unavailable: %+v (%v)", action, tun, err)
		}
		for _, tc := range []struct {
			host string
			want core.RouteAction
		}{{ip.String(), action}, {"198.51.100.43", core.RouteActionDirect}} {
			got, err := core.EvaluateRoute(cfg, core.RouteTarget{Host: tc.host, Network: "tcp"})
			if err != nil || got.Action != tc.want {
				t.Fatalf("%s: userspace decision for %s = %+v, %v; want %s", action, tc.host, got, err, tc.want)
			}
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*core.RoutingConfig)
		fast bool
	}{
		{"simple exclude", func(*core.RoutingConfig) {}, true},
		{"app include", func(c *core.RoutingConfig) { c.AppInclude = &core.AppIncludePolicy{Apps: []string{"browser"}} }, false},
		{"app exclude", func(c *core.RoutingConfig) { c.AppExclude = []string{"browser"} }, false},
		{"domain block", func(c *core.RoutingConfig) {
			c.Rules = append(c.Rules, core.RouteRule{Domains: []string{"blocked.example"}, Action: core.RouteActionBlock})
		}, false},
	} {
		cfg := core.RoutingConfigFromSplit(split)
		tc.edit(&cfg)
		r, err := core.NewRouter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var tun platform.TunConfig
		if err := ConfigureTunRouting(&tun, split, r); err != nil {
			t.Fatal(err)
		}
		hasOSRoute := len(tun.BypassCIDRs) == 1 && tun.BypassCIDRs[0] == net
		if hasOSRoute != tc.fast || (!tc.fast && (len(tun.BypassCIDRs) != 0 || !tun.AllowDirectBypass)) {
			t.Fatalf("%s: OS prefixes %v, direct %v", tc.name, tun.BypassCIDRs, tun.AllowDirectBypass)
		}
	}
}
