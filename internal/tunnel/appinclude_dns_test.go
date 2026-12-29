package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func TestTunnelProfileAppIncludeKeepsVirtualDNSAndScopesLearnedRules(t *testing.T) {
	learnedIP := netip.MustParseAddr("198.51.100.96")
	dnsUpstream := startCustomDNSServer(t, map[string][4]byte{"blocked.example": learnedIP.As4()})
	cfg := routingcompile.BuildDesktopCoreRoutingConfig(profiles.ProfileMeta{
		DefaultRouteAction: profiles.RouteActionDirect,
		AppSplit:           profiles.AppSplitConfig{Mode: profiles.AppSplitInclude, Apps: []string{"selected-app"}},
		RoutingRules: []profiles.RouteRule{{
			ID: "blocked", Enabled: true, MatchType: profiles.RouteMatchDomainExact,
			Value: "blocked.example", Action: profiles.RouteActionBlock,
		}},
	}, core.SplitTunnelConfig{}, nil)
	router, err := core.NewRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dnsIP := netip.MustParseAddr("198.18.0.2")
	dnsTarget := netip.AddrPortFrom(dnsIP, 53).String()
	var direct atomic.Int64
	rig := newTestRig(t, 1, Config{
		Router:      router,
		DNSAddr:     dnsIP,
		UpstreamDNS: dnsUpstream,
		HijackDNS:   true,
		DirectDial: func(context.Context, string, string) (net.Conn, error) {
			direct.Add(1)
			return nil, errors.New("virtual DNS must not dial direct")
		},
		DirectUDP: func(context.Context, string, string) (*net.UDPConn, error) {
			direct.Add(1)
			return nil, errors.New("virtual DNS must not dial direct")
		},
	}, balance.Options{})

	udp, err := rig.cliNet.dialUDP(dnsTarget)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	_ = udp.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := udp.Write(buildDNSQuery(4101, "blocked.example", 1)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 512)
	n, err := udp.Read(buf)
	if err != nil || n < 12 || binary.BigEndian.Uint16(buf) != 4101 {
		t.Fatalf("virtual UDP DNS reply: %d bytes, %v", n, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	tcp, err := rig.cliNet.dialTCP(ctx, dnsTarget)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	_ = tcp.SetDeadline(time.Now().Add(4 * time.Second))
	query := buildDNSQuery(4102, "blocked.example", 1)
	if _, err := tcp.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(query))), query...)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(tcp, buf[:2]); err != nil {
		t.Fatal(err)
	}
	size := int(binary.BigEndian.Uint16(buf))
	if size < 12 || size > len(buf) {
		t.Fatalf("virtual TCP DNS reply length: %d", size)
	}
	if _, err := io.ReadFull(tcp, buf[:size]); err != nil || binary.BigEndian.Uint16(buf) != 4102 {
		t.Fatalf("virtual TCP DNS reply: %v", err)
	}
	if direct.Load() != 0 {
		t.Fatalf("virtual DNS bypassed the tunnel %d time(s)", direct.Load())
	}

	for _, network := range []string{"udp", "tcp"} {
		if dec := rig.tunSt.activeRouter().Evaluate(core.RouteTarget{Network: network, IP: learnedIP, App: "/usr/bin/selected-app"}); dec.Action != core.RouteActionBlock || dec.RuleID != "blocked" {
			t.Errorf("%s selected app lost DNS-learned block: %+v", network, dec)
		}
		if dec := rig.tunSt.activeRouter().Evaluate(core.RouteTarget{Network: network, IP: learnedIP, App: "/usr/bin/other-app"}); dec.Action != core.RouteActionDirect || dec.RuleID != "app-split-outside" {
			t.Errorf("%s unselected app was routed by an out-of-scope rule: %+v", network, dec)
		}
	}
}
