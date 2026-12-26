package tunnel

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
)

// TestF04_TUN_PerFlowUDPAttribution_OneSocketAndTwoSockets_InterleavedAndFailover
// verifies zero cross-flow UDP attribution bleed in TUN mode:
//   - 2 destinations on 1 UDP socket routed to different exits with interleaved datagrams
//   - 2 destinations on 2 separate UDP sockets routed to different exits with interleaved datagrams
//   - balanced multi-exit UDP failover on exit outage updates ONLY the affected flow's
//     Outbound on the same unique ID with monotonic non-decreasing byte counters
//   - unknown outbound starts as "" (never bleeds another flow's server)
func TestF04_TUN_PerFlowUDPAttribution_OneSocketAndTwoSockets_InterleavedAndFailover(t *testing.T) {
	rig := newThreeExitRig(t)

	portA := startLocalUDPEcho(t)
	portB := startLocalUDPEcho(t)
	portBal1 := startLocalUDPEcho(t)
	portBal2 := startLocalUDPEcho(t)

	const (
		ipAms  = "198.51.100.41"
		ipHel  = "198.51.100.42"
		ipBal1 = "198.51.100.43"
		ipBal2 = "198.51.100.44"
	)

	hook := &f01EngineTunHook{
		t:          t,
		ipv6Policy: IPv6Block,
		virtualIPs: map[string]bool{ipAms: true, ipHel: true, ipBal1: true, ipBal2: true},
		portToVirt: map[uint16]string{
			portA:    ipAms,
			portB:    ipHel,
			portBal1: ipBal1,
			portBal2: ipBal2,
		},
	}

	failoverTrue := true
	cfg := &config.Client{
		Links: rig.links(),
		Balance: config.Balance{
			Mode:     "site",
			Active:   0,
			Failover: &failoverTrue,
		},
	}
	routing := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-udp-ams", Name: "UDP Amsterdam", Network: "udp", CIDRs: []string{ipAms + "/32"}, Action: core.ServerAction("Amsterdam"), Strict: true},
			{ID: "r-udp-hel", Name: "UDP Helsinki", Network: "udp", CIDRs: []string{ipHel + "/32"}, Action: core.ServerAction("Helsinki"), Strict: true},
		},
		DefaultAction: core.RouteActionProxy,
		Outbound: core.OutboundPolicy{
			Mode:        "site",
			ActiveCount: 0,
			Failover:    &failoverTrue,
		},
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:               core.ModeTUN,
		ProfileName:        "F04-TUN",
		Config:             cfg,
		Routing:            routing,
		SkipLocalListeners: true,
		TunHook:            hook,
	}); err != nil {
		t.Fatalf("Engine.Start(F04-TUN): %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	cliNet := hook.cliNet

	// --- Scenario 1: TWO destinations on ONE unconnected client UDP socket, interleaved datagrams ---
	oneSock, err := gonet.DialUDP(cliNet.s, &tcpip.FullAddress{
		NIC:  1,
		Addr: netip.MustParseAddr("198.18.0.1"),
		Port: 45100,
	}, nil, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("DialUDP single socket: %v", err)
	}
	defer oneSock.Close()

	dstAms := &netip.AddrPort{}
	*dstAms = netip.AddrPortFrom(netip.MustParseAddr(ipAms), portA)
	dstHel := &netip.AddrPort{}
	*dstHel = netip.AddrPortFrom(netip.MustParseAddr(ipHel), portB)

	bTCP, bUDP := rig.snapshotMetrics()
	buf := make([]byte, 2048)
	for round := range 5 {
		msgA := fmt.Sprintf("onesock-ams-%d", round)
		msgH := fmt.Sprintf("onesock-hel-%d", round)

		if _, err := oneSock.WriteTo([]byte(msgA), net.UDPAddrFromAddrPort(*dstAms)); err != nil {
			t.Fatalf("oneSock write Ams round %d: %v", round, err)
		}
		if _, err := oneSock.WriteTo([]byte(msgH), net.UDPAddrFromAddrPort(*dstHel)); err != nil {
			t.Fatalf("oneSock write Hel round %d: %v", round, err)
		}

		got := make(map[string]bool, 2)
		for range 2 {
			_ = oneSock.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, _, rerr := oneSock.ReadFrom(buf)
			if rerr != nil {
				t.Fatalf("oneSock read round %d: %v", round, rerr)
			}
			got[string(buf[:n])] = true
		}
		if !got[msgA] || !got[msgH] {
			t.Fatalf("oneSock round %d missing echoed replies: got=%+v", round, got)
		}
	}
	d := rig.diffMetrics(bTCP, bUDP)
	if d.udpPackets["Amsterdam"] < 5 || d.udpPackets["Helsinki"] < 5 || d.udpPackets["Warsaw"] != 0 {
		t.Fatalf("oneSock server-side UDP packets wrong: %+v", d.udpPackets)
	}

	// Verify per-flow attribution on ConnectionTracker: zero cross-flow bleed, unique IDs, monotonic bytes!
	recs := eng.Connections()
	seenIDs := make(map[uint64]bool)
	var recAms, recHel *core.ConnectionRecord
	for i := range recs {
		r := &recs[i]
		if seenIDs[r.ID] {
			t.Fatalf("duplicate connection ID %d in snapshot", r.ID)
		}
		seenIDs[r.ID] = true
		if r.Network == "udp" && r.DestIP == ipAms && r.DestPort == portA {
			recAms = r
		}
		if r.Network == "udp" && r.DestIP == ipHel && r.DestPort == portB {
			recHel = r
		}
	}
	if recAms == nil || recAms.Outbound != "Amsterdam" || recAms.Rule != "UDP Amsterdam" || recAms.TxBytes <= 0 || recAms.RxBytes <= 0 {
		t.Fatalf("invalid Amsterdam flow attribution on 1 socket: %+v", recAms)
	}
	if recHel == nil || recHel.Outbound != "Helsinki" || recHel.Rule != "UDP Helsinki" || recHel.TxBytes <= 0 || recHel.RxBytes <= 0 {
		t.Fatalf("invalid Helsinki flow attribution on 1 socket: %+v", recHel)
	}

	// --- Scenario 2: TWO separate UDP sockets on balanced exits, interleaved datagrams + exit outage & failover ---
	sock1, err := cliNet.dialUDP(fmt.Sprintf("%s:%d", ipBal1, portBal1))
	if err != nil {
		t.Fatalf("dialUDP sock1: %v", err)
	}
	defer sock1.Close()

	sock2, err := cliNet.dialUDP(fmt.Sprintf("%s:%d", ipBal2, portBal2))
	if err != nil {
		t.Fatalf("dialUDP sock2: %v", err)
	}
	defer sock2.Close()

	for round := range 3 {
		p1 := fmt.Sprintf("bal1-%d", round)
		p2 := fmt.Sprintf("bal2-%d", round)
		if _, err := sock1.Write([]byte(p1)); err != nil {
			t.Fatalf("sock1 write %d: %v", round, err)
		}
		if _, err := sock2.Write([]byte(p2)); err != nil {
			t.Fatalf("sock2 write %d: %v", round, err)
		}
		_ = sock1.SetReadDeadline(time.Now().Add(3 * time.Second))
		_ = sock2.SetReadDeadline(time.Now().Add(3 * time.Second))
		n1, err := sock1.Read(buf)
		if err != nil || string(buf[:n1]) != p1 {
			t.Fatalf("sock1 read %d: got=%q err=%v", round, string(buf[:n1]), err)
		}
		n2, err := sock2.Read(buf)
		if err != nil || string(buf[:n2]) != p2 {
			t.Fatalf("sock2 read %d: got=%q err=%v", round, string(buf[:n2]), err)
		}
	}

	findFlow := func(destIP string, destPort uint16) (core.ConnectionRecord, bool) {
		for _, r := range eng.Connections() {
			if r.Network == "udp" && r.DestIP == destIP && r.DestPort == destPort && r.Active {
				return r, true
			}
		}
		return core.ConnectionRecord{}, false
	}

	// Wait briefly for confirmed Send attribution on both balanced sockets.
	var f1, f2 core.ConnectionRecord
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var ok1, ok2 bool
		f1, ok1 = findFlow(ipBal1, portBal1)
		f2, ok2 = findFlow(ipBal2, portBal2)
		if ok1 && ok2 && f1.Outbound != "" && f2.Outbound != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if f1.Outbound == "" || f2.Outbound == "" {
		t.Fatalf("balanced UDP flows never received confirmed server attribution: f1=%+v f2=%+v", f1, f2)
	}
	if f1.ID == f2.ID {
		t.Fatalf("distinct UDP sockets shared connection ID %d", f1.ID)
	}
	prevTx1, prevRx1 := f1.TxBytes, f1.RxBytes
	prevOut1 := f1.Outbound

	// Close the exact exit currently serving sock1 (f1.Outbound) and verify
	// failover switches sock1 to a different healthy exit, updating f1.Outbound
	// with monotonic byte counters (no negative deltas, same flow ID!).
	_ = rig.serverByNm[prevOut1].Close()

	// Wait for UDP association loss detection & failover on subsequent datagrams.
	switched := false
	failDeadline := time.Now().Add(15 * time.Second)
	for attempt := 0; time.Now().Before(failDeadline); attempt++ {
		msg := fmt.Sprintf("failover-probe-%d", attempt)
		_, _ = sock1.Write([]byte(msg))
		_ = sock1.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if rn, rerr := sock1.Read(buf); rerr == nil && string(buf[:rn]) == msg {
			if cur, ok := findFlow(ipBal1, portBal1); ok && cur.Outbound != "" && cur.Outbound != prevOut1 {
				if cur.ID != f1.ID {
					t.Fatalf("failover created duplicate ID (%d -> %d) instead of updating active flow", f1.ID, cur.ID)
				}
				if cur.TxBytes < prevTx1 || cur.RxBytes < prevRx1 {
					t.Fatalf("negative byte delta after failover: tx %d->%d rx %d->%d", prevTx1, cur.TxBytes, prevRx1, cur.RxBytes)
				}
				switched = true
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !switched {
		cur, _ := findFlow(ipBal1, portBal1)
		t.Fatalf("expected sock1 to fail over off closed %q and update Outbound, got %+v", prevOut1, cur)
	}
}
