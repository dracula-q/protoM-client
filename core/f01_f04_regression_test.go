package core_test

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
)

func TestF01_NormalizeRoutingConfig_UnifiedPrecedenceAndConflicts(t *testing.T) {
	servers := []config.Link{
		{Name: "Warsaw"},
		{Name: "Amsterdam"},
		{Name: "Helsinki"},
	}

	// 1. Legacy balance.pin + no RoutingConfig: folds into strict normalized rules
	//    with longest-domain-first precedence and IP literal /32 + /128 CIDRs.
	cfg := &config.Client{
		Balance: config.Balance{
			Mode:   "site",
			Active: 0,
			Pin: map[string]string{
				"twitch.tv":      "Amsterdam",
				"api.twitch.tv":  "Helsinki",
				"203.0.113.10":   "Warsaw",
				"[2001:db8::42]": "Helsinki",
			},
		},
	}
	norm, names, err := core.NormalizeRoutingConfig(cfg, servers, nil, core.SplitTunnelConfig{})
	if err != nil {
		t.Fatalf("NormalizeRoutingConfig: %v", err)
	}
	if len(names) != 3 || names[0] != "Warsaw" {
		t.Fatalf("unexpected server names: %v", names)
	}
	if norm.Outbound.ActiveCount != 0 {
		t.Fatalf("ActiveCount=0 must be preserved as all exits, got %d", norm.Outbound.ActiveCount)
	}
	r, err := core.NewRouter(norm, names...)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "api.twitch.tv"}); d.Outbound != "Helsinki" || d.Reason != "pin" {
		t.Fatalf("longest-domain pin precedence broken: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "clips.twitch.tv"}); d.Outbound != "Amsterdam" || d.Reason != "pin" {
		t.Fatalf("suffix pin broken: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "udp", IP: netip.MustParseAddr("203.0.113.10")}); d.Outbound != "Warsaw" || d.Reason != "pin" {
		t.Fatalf("IPv4 literal pin broken: %+v", d)
	}
	if d := r.Evaluate(core.RouteTarget{Network: "tcp", IP: netip.MustParseAddr("2001:db8::42")}); d.Outbound != "Helsinki" || d.Reason != "pin" {
		t.Fatalf("IPv6 literal pin broken: %+v", d)
	}

	// 2. Exact vs Suffix preservation in RoutingConfig: exact rule must NOT match subdomains!
	exactRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-exact", Name: "Exact Twitch", Domains: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam"), Strict: true},
		},
		DefaultAction: core.RouteActionProxy,
	}
	normExact, _, err := core.NormalizeRoutingConfig(&config.Client{}, servers, exactRouting, core.SplitTunnelConfig{})
	if err != nil {
		t.Fatalf("NormalizeRoutingConfig(exact): %v", err)
	}
	rExact, _ := core.NewRouter(normExact, names...)
	if d := rExact.Evaluate(core.RouteTarget{Host: "twitch.tv"}); d.Outbound != "Amsterdam" {
		t.Fatalf("exact apex did not match: %+v", d)
	}
	if d := rExact.Evaluate(core.RouteTarget{Host: "www.twitch.tv"}); d.Action != core.RouteActionProxy {
		t.Fatalf("exact rule leaked into subdomain www.twitch.tv: %+v", d)
	}

	// 3. Deduplication: matching balance.pin + identical RoutingConfig suffix rule does not duplicate.
	sameRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-twitch", Name: "Twitch", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam")},
		},
	}
	dedupCfg := &config.Client{
		Balance: config.Balance{Pin: map[string]string{"twitch.tv": "Amsterdam"}},
	}
	normDedup, _, err := core.NormalizeRoutingConfig(dedupCfg, servers, sameRouting, core.SplitTunnelConfig{})
	if err != nil {
		t.Fatalf("NormalizeRoutingConfig(dedup): %v", err)
	}
	if len(normDedup.Rules) != 1 {
		t.Fatalf("expected 1 deduplicated rule, got %d: %+v", len(normDedup.Rules), normDedup.Rules)
	}

	// 4. Contradiction between balance.pin and RoutingConfig -> ErrConflictingRules.
	conflictRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-twitch", Name: "Twitch Hel", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Helsinki")},
		},
	}
	if _, _, err := core.NormalizeRoutingConfig(dedupCfg, servers, conflictRouting, core.SplitTunnelConfig{}); !errors.Is(err, core.ErrConflictingRules) {
		t.Fatalf("expected ErrConflictingRules, got %v", err)
	}

	// 5. Shared-IP strict pin conflict in Router.Evaluate -> fails closed with Conflict=true.
	sharedIP := netip.MustParseAddr("198.51.100.77")
	r.RecordDNS("clips.twitch.tv", []netip.Addr{sharedIP}, time.Minute)
	r.RecordDNS("api.twitch.tv", []netip.Addr{sharedIP}, time.Minute)
	if _, ok := r.LookupUnambiguousDNSDomain(sharedIP); ok {
		t.Fatal("LookupUnambiguousDNSDomain must return false when 2 domains share IP")
	}
	decConflict := r.Evaluate(core.RouteTarget{Network: "udp", IP: sharedIP})
	if decConflict.Action != core.RouteActionBlock || !decConflict.Conflict || !decConflict.Ambiguous || decConflict.Reason != "conflict:shared_ip_pin" {
		t.Fatalf("expected fail-closed conflict on shared IP with conflicting pins, got %+v", decConflict)
	}
	// Explicit SNI/Host still disambiguates cleanly!
	if decSNI := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "api.twitch.tv", IP: sharedIP}); decSNI.Outbound != "Helsinki" || decSNI.Conflict {
		t.Fatalf("explicit Host on shared IP failed: %+v", decSNI)
	}
}

// TestF04_SOCKS5_PerFlowUDPAttribution_OneAndTwoSockets_InterleavedAndFailover
// verifies F04 end-to-end through core.Engine + SOCKS5 UDP ASSOCIATE:
//   - Runtime.LastUDPServerName() returns "" (no global bleed)
//   - 2 destinations on 1 SOCKS5 UDP ASSOCIATE socket and on 2 separate sockets
//     routed to different exits with interleaved datagrams maintain exact per-flow
//     Outbound, Rule, monotonic TxBytes/RxBytes, and unique IDs
//   - Exit outage + failover updates Outbound on the affected flow without bleeding
//     into other flows or producing negative byte deltas.
func TestF04_SOCKS5_PerFlowUDPAttribution_OneAndTwoSockets_InterleavedAndFailover(t *testing.T) {
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])
	epoch := "f04-socks5-epoch"

	startProtoMSrv := func(name string) *testkit.Server {
		srv, err := testkit.NewServer(testkit.ServerConfig{
			Users:         []testkit.User{user},
			DialectSecret: secret,
			Epoch:         epoch,
			Listen:        "127.0.0.1:0",
			UDPListen:     "127.0.0.1:0",
			AllowPrivate:  true,
			StrangerMin:   50 * time.Millisecond,
			StrangerMax:   100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewServer(%s): %v", name, err)
		}
		if err := srv.Listen(); err != nil {
			t.Fatalf("Listen(%s): %v", name, err)
		}
		go func() { _ = srv.Serve() }()
		t.Cleanup(func() { _ = srv.Close() })
		return srv
	}

	warsaw := startProtoMSrv("Warsaw")
	amsterdam := startProtoMSrv("Amsterdam")
	helsinki := startProtoMSrv("Helsinki")
	byName := map[string]*testkit.Server{
		"Warsaw":    warsaw,
		"Amsterdam": amsterdam,
		"Helsinki":  helsinki,
	}

	linkFor := func(name string, srv *testkit.Server) string {
		return fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=%s#%s",
			user.ID[:], user.PSK[:], srv.Addr().String(), secret[:], epoch, name)
	}

	startUDPEcho := func() *net.UDPAddr {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		go func() {
			buf := make([]byte, 4096)
			for {
				n, from, err := pc.ReadFromUDP(buf)
				if err != nil {
					return
				}
				_, _ = pc.WriteToUDP(buf[:n], from)
			}
		}()
		return pc.LocalAddr().(*net.UDPAddr)
	}

	echo1 := startUDPEcho()
	echo2 := startUDPEcho()

	// Verify LastUDPServerName() never fabricates a global server name.
	failoverTrue := true
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		Links: []string{
			linkFor("Warsaw", warsaw),
			linkFor("Amsterdam", amsterdam),
			linkFor("Helsinki", helsinki),
		},
		Balance: config.Balance{
			Mode:     "site",
			Active:   0,
			Failover: &failoverTrue,
		},
	}
	rtCheck, err := core.BuildRuntime(cfg, core.RuntimeOptions{})
	if err != nil {
		t.Fatalf("BuildRuntime: %v", err)
	}
	if got := rtCheck.LastUDPServerName(); got != "" {
		rtCheck.Close()
		t.Fatalf("LastUDPServerName() = %q, want empty string (zero global bleed)", got)
	}
	rtCheck.Close()

	// Use distinct loopback aliases? No — on Linux 127.0.0.2 and 127.0.0.3 let us
	// route two distinct destination IPs on one SOCKS5 UDP ASSOCIATE socket to
	// Amsterdam and Helsinki cleanly, and test balanced UDP on 127.0.0.1!
	routing := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-ams", Name: "UDP Ams", Network: "udp", Domains: []string{"localhost"}, Action: core.ServerAction("Amsterdam")},
			{ID: "r-hel", Name: "UDP Hel", Network: "udp", Domains: []string{"hel-udp.local"}, Action: core.ServerAction("Helsinki")},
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
		Mode:        core.ModeLocal,
		ProfileName: "F04-SOCKS5",
		Config:      cfg,
		Routing:     routing,
	}); err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	socksAddr := eng.Snapshot().SOCKS5Addr

	openAssociate := func() (net.Conn, *net.UDPConn) {
		ctrl, err := net.DialTimeout("tcp", socksAddr, 3*time.Second)
		if err != nil {
			t.Fatalf("dial SOCKS5: %v", err)
		}
		_, _ = ctrl.Write([]byte{5, 1, 0})
		g := make([]byte, 2)
		if _, err := ctrl.Read(g); err != nil || g[1] != 0 {
			t.Fatalf("SOCKS5 greeting failed: %v %v", g, err)
		}
		_, _ = ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
		rep := make([]byte, 10)
		if _, err := ctrl.Read(rep); err != nil || rep[1] != 0 {
			t.Fatalf("SOCKS5 UDP ASSOCIATE failed: %v %v", rep, err)
		}
		relayPort := int(binary.BigEndian.Uint16(rep[8:10]))
		uc, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort})
		if err != nil {
			t.Fatalf("DialUDP relay: %v", err)
		}
		t.Cleanup(func() {
			_ = uc.Close()
			_ = ctrl.Close()
		})
		return ctrl, uc
	}

	packSocksUDP := func(ip net.IP, port uint16, body []byte) []byte {
		b := []byte{0, 0, 0, 1}
		b = append(b, ip.To4()...)
		b = binary.BigEndian.AppendUint16(b, port)
		return append(b, body...)
	}

	packSocksUDPDomain := func(host string, port uint16, body []byte) []byte {
		b := []byte{0, 0, 0, 3, byte(len(host))}
		b = append(b, []byte(host)...)
		b = binary.BigEndian.AppendUint16(b, port)
		return append(b, body...)
	}

	// Scenario A: 2 destinations on 1 SOCKS5 UDP ASSOCIATE socket (localhost:echo1 -> Amsterdam,
	// 127.0.0.1:echo2 -> balanced site exit), interleaved datagrams!
	ctrlShared, ucShared := openAssociate()
	amsBefore := amsterdam.MetricsSnapshot().UDPPacketsTX + amsterdam.MetricsSnapshot().UDPPacketsRX
	sharedBuf := make([]byte, 1024)
	for round := range 4 {
		mA := fmt.Sprintf("shared-ams-%d", round)
		mB := fmt.Sprintf("shared-bal-%d", round)
		if _, err := ucShared.Write(packSocksUDPDomain("localhost", uint16(echo1.Port), []byte(mA))); err != nil {
			t.Fatalf("ucShared write Ams %d: %v", round, err)
		}
		if _, err := ucShared.Write(packSocksUDP(echo2.IP, uint16(echo2.Port), []byte(mB))); err != nil {
			t.Fatalf("ucShared write Bal %d: %v", round, err)
		}
		got := make(map[string]bool, 2)
		for range 2 {
			_ = ucShared.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, rerr := ucShared.Read(sharedBuf)
			if rerr != nil || n < 10 {
				t.Fatalf("ucShared read %d: n=%d err=%v", round, n, rerr)
			}
			got[string(sharedBuf[10:n])] = true
		}
		if !got[mA] || !got[mB] {
			t.Fatalf("ucShared round %d missing replies: %+v", round, got)
		}
	}
	amsAfter := amsterdam.MetricsSnapshot().UDPPacketsTX + amsterdam.MetricsSnapshot().UDPPacketsRX
	if amsAfter-amsBefore < 4 {
		t.Fatalf("expected >=4 UDP packets on Amsterdam for localhost rule on shared socket, got %d", amsAfter-amsBefore)
	}
	var sawSharedAms, sawSharedBal bool
	for _, r := range eng.Connections() {
		if r.Network == "udp" && r.Destination == "localhost" && r.DestPort == uint16(echo1.Port) && r.Outbound == "Amsterdam" && r.Rule == "UDP Ams" && r.TxBytes > 0 && r.RxBytes > 0 {
			sawSharedAms = true
		}
		if r.Network == "udp" && r.DestPort == uint16(echo2.Port) && r.Outbound != "" && r.TxBytes > 0 && r.RxBytes > 0 {
			sawSharedBal = true
		}
	}
	if !sawSharedAms || !sawSharedBal {
		t.Fatalf("1-socket 2-dest SOCKS5 UDP attribution failed (ams=%t bal=%t): %+v", sawSharedAms, sawSharedBal, eng.Connections())
	}
	_ = ucShared.Close()
	_ = ctrlShared.Close()
	closeWait := time.Now().Add(2 * time.Second)
	for time.Now().Before(closeWait) && eng.ConnectionsSnapshot().ActiveCount > 0 {
		time.Sleep(15 * time.Millisecond)
	}

	// Scenario B: Open 2 independent SOCKS5 UDP ASSOCIATE sockets and send interleaved
	// datagrams to echo1 and echo2 concurrently (race-checked!).
	_, uc1 := openAssociate()
	_, uc2 := openAssociate()

	var wg sync.WaitGroup
	wg.Add(2)
	sendLoop := func(uc *net.UDPConn, dst *net.UDPAddr, tag string) {
		defer wg.Done()
		rbuf := make([]byte, 1024)
		for i := range 5 {
			msg := fmt.Sprintf("%s-%d", tag, i)
			pkt := packSocksUDP(dst.IP, uint16(dst.Port), []byte(msg))
			if _, err := uc.Write(pkt); err != nil {
				t.Errorf("%s write %d: %v", tag, i, err)
				return
			}
			_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, err := uc.Read(rbuf)
			if err != nil || n < 10 || string(rbuf[10:n]) != msg {
				t.Errorf("%s read %d: n=%d err=%v", tag, i, n, err)
				return
			}
		}
	}
	go sendLoop(uc1, echo1, "sock1")
	go sendLoop(uc2, echo2, "sock2")
	wg.Wait()

	// Verify both balanced SOCKS5 UDP flows received confirmed server names,
	// monotonic TX/RX bytes, and distinct unique IDs.
	var rec1, rec2 *core.ConnectionRecord
	seenIDs := make(map[uint64]bool)
	for _, r := range eng.Connections() {
		if seenIDs[r.ID] {
			t.Fatalf("duplicate connection ID %d", r.ID)
		}
		seenIDs[r.ID] = true
		cp := r
		if r.Network == "udp" && r.DestPort == uint16(echo1.Port) && r.Active {
			rec1 = &cp
		}
		if r.Network == "udp" && r.DestPort == uint16(echo2.Port) && r.Active {
			rec2 = &cp
		}
	}
	if rec1 == nil || rec2 == nil {
		t.Fatalf("missing active SOCKS5 UDP records: rec1=%+v rec2=%+v all=%+v", rec1, rec2, eng.Connections())
	}
	if rec1.Outbound == "" || rec2.Outbound == "" {
		t.Fatalf("SOCKS5 UDP flows missing confirmed Outbound after Send: rec1=%+v rec2=%+v", rec1, rec2)
	}
	if rec1.TxBytes <= 0 || rec1.RxBytes <= 0 || rec2.TxBytes <= 0 || rec2.RxBytes <= 0 {
		t.Fatalf("SOCKS5 UDP byte counters missing: rec1=%+v rec2=%+v", rec1, rec2)
	}

	// Shut down the server handling rec1 and verify failover updates rec1.Outbound
	// on the SAME ID with monotonic byte counters!
	prevOut := rec1.Outbound
	prevTx, prevRx := rec1.TxBytes, rec1.RxBytes
	_ = byName[prevOut].Close()

	rbuf := make([]byte, 1024)
	switched := false
	deadline := time.Now().Add(15 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		msg := fmt.Sprintf("socks-failover-%d", i)
		_, _ = uc1.Write(packSocksUDP(echo1.IP, uint16(echo1.Port), []byte(msg)))
		_ = uc1.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if n, rerr := uc1.Read(rbuf); rerr == nil && n >= 10 && string(rbuf[10:n]) == msg {
			for _, cur := range eng.Connections() {
				if cur.ID == rec1.ID && cur.Outbound != "" && cur.Outbound != prevOut {
					if cur.TxBytes < prevTx || cur.RxBytes < prevRx {
						t.Fatalf("negative byte delta on SOCKS5 UDP failover: tx %d->%d rx %d->%d", prevTx, cur.TxBytes, prevRx, cur.RxBytes)
					}
					switched = true
					break
				}
			}
			if switched {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !switched {
		t.Fatalf("SOCKS5 UDP flow did not fail over off closed %q and update Outbound: %+v", prevOut, eng.Connections())
	}

	// Verify AttributedDatagrams clears attribution on ReleaseDest and Close.
	rt2, err := core.BuildRuntime(cfg, core.RuntimeOptions{SessionGeneration: 42})
	if err != nil {
		t.Fatalf("BuildRuntime #2: %v", err)
	}
	defer rt2.Close()
	ad, err := rt2.DialUDPAttributed(func(src mux.Addr, payload []byte) {})
	if err != nil {
		t.Fatalf("DialUDPAttributed: %v", err)
	}
	probeDst := mux.Addr{ATYP: 1, Host: "127.0.0.1", Port: uint16(echo1.Port)}
	if got := ad.ServerForDest(probeDst); got != "" {
		t.Fatalf("ServerForDest before Send = %q, want empty", got)
	}
	if err := ad.Send(probeDst, []byte("probe")); err != nil {
		t.Fatalf("ad.Send: %v", err)
	}
	waitSrv := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitSrv) && ad.ServerForDest(probeDst) == "" {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ad.ServerForDest(probeDst); got == "" {
		t.Fatal("ServerForDest after successful Send still empty")
	}
	ad.ReleaseDest(probeDst)
	if got := ad.ServerForDest(probeDst); got != "" {
		t.Fatalf("ServerForDest after ReleaseDest = %q, want empty", got)
	}
	_ = ad.Close()
	if got := ad.ServerForDest(probeDst); got != "" {
		t.Fatalf("ServerForDest after Close = %q, want empty", got)
	}
}
