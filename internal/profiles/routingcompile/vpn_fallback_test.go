package routingcompile_test

import (
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func TestVPNFallbackAndAppMembershipAreIndependent(t *testing.T) {
	for _, legacy := range []string{"direct", "block", "proxy", "server:Backup"} {
		for _, mode := range []string{"disabled", "include", "exclude"} {
			meta := profiles.ProfileMeta{DefaultRouteAction: legacy, ServerNames: []string{"Main", "Backup"},
				AppSplit: profiles.AppSplitConfig{Mode: mode, Apps: []string{"browser"}},
				RoutingRules: []profiles.RouteRule{
					{ID: "local", Enabled: true, MatchType: profiles.RouteMatchCIDR, Value: "192.0.2.0/24", Action: profiles.RouteActionDirect},
					{ID: "deny", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "deny.test", Action: profiles.RouteActionBlock},
				},
			}
			cfg := routingcompile.BuildDesktopCoreRoutingConfig(meta, core.SplitTunnelConfig{}, nil)
			r, err := core.NewRouter(cfg, meta.ServerNames...)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "exclude" {
				d := r.Evaluate(core.RouteTarget{App: "browser", AppUnknown: true, Host: "deny.test"})
				if d.Action != core.RouteActionBlock || d.RuleID != "deny" {
					t.Errorf("unverified owner was granted an exclusion: %+v", d)
				}
				snap := r.Config()
				snap.AppExclude[0] = "/mutated"
				if d := r.Evaluate(core.RouteTarget{App: "browser", Host: "deny.test"}); d.RuleID != "app-split-exclude" {
					t.Fatalf("snapshot mutation affected excluded process: %+v", d)
				}
			}
			for _, network := range []string{"tcp", "udp"} {
				for _, app := range []string{"browser", "other"} {
					inside := mode == "disabled" || (mode == "include") == (app == "browser")
					want := core.RouteActionProxy
					if legacy == "server:Backup" {
						want = core.ServerAction("Backup")
					}
					if !inside {
						want = core.RouteActionDirect
					}
					d := r.Evaluate(core.RouteTarget{App: app, Network: network, Host: "neutral.test"})
					if d.Action != want || (want == core.ServerAction("Backup") && d.Outbound != "Backup") {
						t.Errorf("%s/%s/%s/%s: %+v want %s", legacy, mode, app, network, d, want)
					}
					for host, action := range map[string]core.RouteAction{"192.0.2.20": core.RouteActionDirect, "deny.test": core.RouteActionBlock} {
						if !inside {
							action = core.RouteActionDirect
						}
						d := r.Evaluate(core.RouteTarget{App: app, Network: network, Host: host})
						if d.Action != action || !d.Matched {
							t.Fatalf("%s/%s/%s/%s explicit %s: %+v", legacy, mode, app, network, host, d)
						}
					}
				}
			}
		}
	}
}
