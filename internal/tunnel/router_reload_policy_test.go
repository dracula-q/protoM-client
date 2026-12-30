package tunnel

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

func newReloadTestRouter(t *testing.T, cfg core.RoutingConfig) *core.Router {
	t.Helper()
	r, err := core.NewRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Production supplies both the startup split matcher and the compiled router.
// A reload only replaces the latter. An explicit VPN-only policy has no rules
// (Active()==false), but it still supersedes the matcher for every new flow.
func TestTUNReloadVPNOnlySupersedesInitialSplit(t *testing.T) {
	target := netip.MustParseAddr(testTargetIP)
	for _, tc := range []struct {
		name  string
		start SplitConfig
		end   SplitConfig
	}{
		{"include-to-disabled", SplitConfig{Mode: SplitInclude, Domains: []string{"only.example"}}, SplitConfig{Mode: SplitDisabled}},
		{"exclude-to-empty-exclude", SplitConfig{Mode: SplitExclude, CIDRs: []string{testTargetIP + "/32"}}, SplitConfig{Mode: SplitExclude}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			matcher, err := NewSplitMatcher(tc.start)
			if err != nil {
				t.Fatal(err)
			}
			var directCalls atomic.Int32
			rig := newTestRig(t, 1, Config{
				SplitMatcher: matcher,
				Router:       newReloadTestRouter(t, core.RoutingConfigFromSplit(tc.start)),
				DirectDial: func(context.Context, string, string) (net.Conn, error) {
					directCalls.Add(1)
					return nil, errors.New("unexpected direct TCP")
				},
				DirectUDP: func(context.Context, string, string) (*net.UDPConn, error) {
					directCalls.Add(1)
					return nil, errors.New("unexpected direct UDP")
				},
			}, balance.Options{Mode: balance.ModeSingle})
			st := rig.tunSt
			if got := st.resolveRoute("tcp", "", target, 443, "").Action; got != core.RouteActionDirect {
				t.Fatalf("initial policy = %v, want direct", got)
			}
			if got := st.isDNSBypassed(target); got != (tc.start.Mode == SplitExclude) {
				t.Fatalf("initial DNS bypass = %t", got)
			}
			next := newReloadTestRouter(t, core.RoutingConfigFromSplit(tc.end))
			if next.Active() {
				t.Fatal("expected a compiled default-only router")
			}
			st.SetRouter(next)
			if st.isDNSBypassed(target) {
				t.Error("startup split matcher still bypasses DNS after policy replacement")
			}
			for _, network := range []string{"tcp", "udp"} {
				if d := st.resolveRoute(network, "", target, 443, ""); d.Action != core.RouteActionProxy {
					t.Errorf("replacement %s decision = %+v, want proxy", network, d)
				}
			}
			payload := []byte("only the proxy can return this")
			if got, err := tcpRoundTripTUN(t, rig.cliNet, virtualAddr(startTCPEcho(t)), payload); err != nil || !bytes.Equal(got, payload) {
				t.Errorf("new TCP flow: got %q, err=%v", got, err)
			}
			if got, err := udpRoundTripTUN(t, rig.cliNet, virtualAddr(startUDPEcho(t)), payload); err != nil || !bytes.Equal(got, payload) {
				t.Errorf("new UDP flow: got %q, err=%v", got, err)
			}
			if n := directCalls.Load(); n != 0 {
				t.Errorf("direct transport invoked %d times", n)
			}
		})
	}
}

// A default VPN phase must continue learning DNS answers. The next policy can
// then apply a domain rule to IP-only flows without requiring the OS to requery.
func TestTUNReloadKeepsDNSLearnedUnderDefaultVPN(t *testing.T) {
	const domain = "cached.example"
	resolver := netip.MustParseAddr("192.0.2.53")
	answer := netip.MustParseAddr("198.51.100.91")
	split := SplitConfig{Mode: SplitExclude, CIDRs: []string{resolver.String() + "/32"}}
	matcher, err := NewSplitMatcher(split)
	if err != nil {
		t.Fatal(err)
	}
	rig := newTestRig(t, 1, Config{
		SplitMatcher: matcher,
		Router:       newReloadTestRouter(t, core.RoutingConfigFromSplit(split)),
		DNSAddr:      netip.MustParseAddr("198.18.0.2"),
		HijackDNS:    true,
		UpstreamDNS:  startCustomDNSServer(t, map[string][4]byte{domain: answer.As4()}),
		DirectUDP: func(context.Context, string, string) (*net.UDPConn, error) {
			return nil, errors.New("old DNS bypass rule used")
		},
	}, balance.Options{Mode: balance.ModeSingle})
	st := rig.tunSt
	if !st.isDNSBypassed(resolver) {
		t.Fatal("initial profile should bypass this resolver")
	}
	st.SetRouter(newReloadTestRouter(t, core.RoutingConfig{DefaultAction: core.RouteActionProxy}))
	sendDNSOverTUN(t, rig.cliNet, resolver.String(), 0x75ee, domain, 1)
	if host, ok := st.DNSCacheLookup(answer); !ok || host != domain {
		t.Fatalf("DNS lookup before next reload = %q, %t", host, ok)
	}
	st.SetRouter(newReloadTestRouter(t, core.RoutingConfig{
		DefaultAction: core.RouteActionProxy,
		Rules:         []core.RouteRule{{ID: "personal", Domains: []string{domain}, Action: core.RouteActionBlock}},
	}))
	for _, network := range []string{"tcp", "udp"} {
		if d := st.resolveRoute(network, "", answer, 443, ""); d.Action != core.RouteActionBlock {
			t.Errorf("%s at DNS-learned IP after reload = %+v, want block", network, d)
		}
		if d := st.resolveRoute(network, "", netip.MustParseAddr(testTargetIP), 443, ""); d.Action != core.RouteActionProxy {
			t.Errorf("%s at unrelated IP after reload = %+v, want proxy", network, d)
		}
	}
}
