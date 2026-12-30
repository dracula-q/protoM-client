package routingcompile_test

import (
	"fmt"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func TestDesktopDomainAndAppModesAreIndependent(t *testing.T) {
	for _, appMode := range []string{"disabled", "include", "exclude"} {
		for _, mode := range []core.SplitTunnelMode{core.SplitTunnelDisabled, core.SplitTunnelInclude, core.SplitTunnelExclude} {
			for _, populated := range []bool{false, true} {
				for _, exit := range []core.RouteAction{core.RouteActionProxy, core.ServerAction("Regional")} {
					t.Run(fmt.Sprintf("%s/%s/%v/%s", appMode, mode, populated, exit), func(t *testing.T) {
						meta := profiles.ProfileMeta{
							ServerNames: []string{"Primary", "Regional"}, DefaultRouteAction: string(exit),
							AppSplit: profiles.AppSplitConfig{Mode: appMode, Apps: []string{"/opt/browser"}},
							RoutingRules: []profiles.RouteRule{
								{ID: "deny", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "deny.regional.invalid", Action: profiles.RouteActionBlock},
								{ID: "pin", Enabled: true, MatchType: profiles.RouteMatchDomainExact, Value: "forced.invalid", Action: profiles.RouteActionServer, ServerName: "Primary"},
							},
						}
						split := core.SplitTunnelConfig{Mode: mode}
						if populated {
							split.Domains, split.CIDRs = []string{"regional.invalid"}, []string{"192.0.2.0/24"}
						}
						cfg := routingcompile.BuildDesktopCoreRoutingConfig(meta, split, nil)
						router, err := core.NewRouter(cfg, meta.ServerNames...)
						if err != nil {
							t.Fatal(err)
						}
						// Sessions and reloads clone the routing configuration.
						router, err = core.NewRouter(router.Config(), meta.ServerNames...)
						if err != nil {
							t.Fatal(err)
						}
						for _, process := range []string{"/opt/browser", "/opt/other"} {
							inside := appMode == "disabled" || (appMode == "include") == (process == "/opt/browser")
							for _, netw := range []string{"tcp", "udp"} {
								for _, host := range []string{"x.regional.invalid", "192.0.2.40", "neutral.invalid", "deny.regional.invalid", "forced.invalid"} {
									listed := populated && (host == "x.regional.invalid" || host == "192.0.2.40")
									want := exit
									switch {
									case !inside:
										want = core.RouteActionDirect
									case host == "deny.regional.invalid":
										want = core.RouteActionBlock
									case host == "forced.invalid":
										want = core.ServerAction("Primary")
									case (mode == core.SplitTunnelInclude && !listed) || (mode == core.SplitTunnelExclude && listed):
										want = core.RouteActionDirect
									}
									d := router.Evaluate(core.RouteTarget{App: process, Host: host, Network: netw})
									if d.Action != want {
										t.Fatalf("%s %s %s: got %+v, want %s", netw, process, host, d, want)
									}
								}
							}
						}
					})
				}
			}
		}
	}
}
