package core_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
)

func TestConnectionTracker_LifecycleBoundingSanitizationAndConcurrency(t *testing.T) {
	ct := core.NewConnectionTracker(3)

	secretLink := "protom://0123456789abcdef:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef@1.2.3.4:443"
	h1 := ct.Open(core.ConnectionRecord{
		Network:     "TCP",
		Destination: "example.com " + secretLink,
		DestIP:      "93.184.216.34",
		DestPort:    443,
		Outbound:    "eu-1",
		Rule:        "My Rule",
		Reason:      "profile default",
	})
	h1.AddBytes(120, 340)
	h1.AddBytes(80, 60)

	snap := ct.SnapshotWithStats()
	if snap.ActiveCount != 1 || snap.ClosedCount != 0 || len(snap.Connections) != 1 {
		t.Fatalf("unexpected active snapshot: %+v", snap)
	}
	rec := snap.Connections[0]
	if !rec.Active || rec.Network != "tcp" || rec.TxBytes != 200 || rec.RxBytes != 400 || !rec.ClosedAt.IsZero() {
		t.Fatalf("unexpected active record: %+v", rec)
	}
	if strings.Contains(rec.Destination, "0123456789abcdef") {
		t.Fatalf("secret leaked into ConnectionRecord.Destination: %q", rec.Destination)
	}

	h1.Close()
	h1.Close() // idempotent

	// Add 4 more closed records (including one blocked) to verify ring cap=3.
	for i := 0; i < 3; i++ {
		h := ct.Open(core.ConnectionRecord{
			Network:     "udp",
			Destination: fmt.Sprintf("host-%d.test", i),
			DestPort:    53,
			Outbound:    "direct",
			Reason:      "rule:direct",
		})
		h.AddBytes(10, 20)
		h.Close()
	}
	blocked := ct.RecordBlocked(core.ConnectionRecord{
		Network:     "tcp",
		Destination: "ads.example",
		DestPort:    443,
		Rule:        "Block Ads",
	})
	if blocked.Active || blocked.Outbound != "block" || blocked.Reason != "rule:block" {
		t.Fatalf("unexpected blocked record: %+v", blocked)
	}

	// Open one live connection so we verify active + bounded closed coexist.
	live := ct.Open(core.ConnectionRecord{
		Network:     "tcp",
		Destination: "live.example",
		DestPort:    443,
		Outbound:    "us-1",
		Reason:      "rule:server",
	})
	snap2 := ct.SnapshotWithStats()
	if snap2.ActiveCount != 1 || snap2.ClosedCount != 3 || len(snap2.Connections) != 4 {
		t.Fatalf("expected 1 active + 3 closed (ring capped), got %+v", snap2)
	}
	if !snap2.Connections[0].Active || snap2.Connections[0].Destination != "live.example" {
		t.Fatalf("expected active connection first, got %+v", snap2.Connections[0])
	}
	if snap2.Connections[1].Active || snap2.Connections[1].Destination != "ads.example" {
		t.Fatalf("expected newest closed connection second, got %+v", snap2.Connections[1])
	}

	// ClearClosed keeps active connection intact.
	ct.ClearClosed()
	snap3 := ct.SnapshotWithStats()
	if snap3.ActiveCount != 1 || snap3.ClosedCount != 0 {
		t.Fatalf("ClearClosed should keep active and clear closed, got %+v", snap3)
	}

	// CloseAllActive transitions live connection to closed.
	ct.CloseAllActive()
	live.Close() // already closed by CloseAllActive; must be safe/no duplicate
	snap4 := ct.SnapshotWithStats()
	if snap4.ActiveCount != 0 || snap4.ClosedCount != 1 {
		t.Fatalf("CloseAllActive expected 0 active + 1 closed, got %+v", snap4)
	}

	// Race test concurrent open/update/snapshot/close/clear.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				h := ct.Open(core.ConnectionRecord{
					Network:     "tcp",
					Destination: fmt.Sprintf("g%d-%d.example", id, i),
					DestPort:    443,
					Outbound:    "eu-1",
				})
				h.AddBytes(int64(i+1), int64(i+2))
				h.UpdateDestination(fmt.Sprintf("sni-%d.example", i), "198.51.100.1")
				h.UpdateRoute("us-1", "Rule A", "rule:server")
				_ = ct.Snapshot()
				h.Close()
				if i%10 == 0 {
					ct.ClearClosed()
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestRouting_OrderedRulesRuleSetsAppsAndDryRun(t *testing.T) {
	disabled := false
	cfg := core.RoutingConfig{
		RuleSets: []core.RuleSet{
			{
				ID:             "corp",
				Name:           "Corporate",
				DomainSuffixes: []string{"corp.internal"},
				CIDRs:          []string{"10.42.0.0/16"},
			},
		},
		Rules: []core.RouteRule{
			{
				ID:      "r-disabled",
				Name:    "Disabled Block",
				Enabled: &disabled,
				Domains: []string{"api.corp.internal"},
				Action:  core.RouteActionBlock,
			},
			{
				ID:      "r-exact",
				Name:    "Pin API to US",
				Domains: []string{"api.corp.internal"},
				Action:  core.ServerAction("us-west"),
			},
			{
				ID:       "r-corp-set",
				Name:     "Corp Direct",
				RuleSets: []string{"corp"},
				Action:   core.RouteActionDirect,
			},
			{
				ID:       "r-lan",
				Name:     "Bypass LAN",
				RuleSets: []string{"bypass-lan"}, // built-in
				Action:   core.RouteActionDirect,
			},
			{
				ID:             "r-ads",
				Name:           "Block Trackers",
				DomainKeywords: []string{"doubleclick", "tracker"},
				Action:         core.RouteActionBlock,
			},
			{
				ID:     "r-bank-app",
				Name:   "Banking App Direct",
				Apps:   []string{"com.example.bank"},
				Action: core.RouteActionDirect,
			},
			{
				ID:      "r-udp-direct",
				Name:    "Game UDP Direct",
				Network: "udp",
				CIDRs:   []string{"203.0.113.0/24"},
				Action:  core.RouteActionDirect,
			},
		},
		DefaultAction: core.RouteActionProxy,
		Outbound: core.OutboundPolicy{
			Mode:        "single",
			ServerOrder: []string{"eu-central", "us-west"},
		},
	}

	if err := cfg.ValidateWithServers([]string{"eu-central", "us-west"}); err != nil {
		t.Fatalf("ValidateWithServers failed: %v", err)
	}
	if err := cfg.ValidateWithServers([]string{"eu-central"}); err == nil {
		t.Fatalf("expected error for unknown server us-west")
	}

	r, err := core.NewRouter(cfg, "eu-central", "us-west")
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	if !r.HasDomainRules() {
		t.Fatalf("expected HasDomainRules=true")
	}

	// 1. Ordered priority: exact rule above Corp RuleSet wins for api.corp.internal!
	d1 := r.EvaluateRoute(core.RouteTarget{Network: "tcp", Host: "api.corp.internal", Port: 443})
	if d1.Action != core.ServerAction("us-west") || d1.Outbound != "us-west" || d1.Reason != "rule:server" || d1.RuleID != "r-exact" {
		t.Fatalf("unexpected exact rule decision: %+v", d1)
	}

	// 2. Other corp subdomain matches Corp RuleSet -> direct.
	d2 := r.EvaluateRoute(core.RouteTarget{Network: "tcp", Host: "wiki.corp.internal", Port: 443})
	if d2.Action != core.RouteActionDirect || d2.RuleSet != "Corporate" || d2.Reason != "rule:direct" {
		t.Fatalf("unexpected rule set decision: %+v", d2)
	}

	// 3. Built-in LAN / Private CIDR matches -> direct.
	d3 := r.EvaluateRoute(core.RouteTarget{Network: "tcp", IP: netip.MustParseAddr("192.168.1.5"), Port: 80})
	if d3.Action != core.RouteActionDirect || d3.RuleSet != "LAN / Private" {
		t.Fatalf("unexpected LAN decision: %+v", d3)
	}

	// 4. Keyword match -> block.
	d4, err := core.EvaluateRoute(cfg, core.RouteTarget{Network: "tcp", Host: "metrics.tracker.example.net", Port: 443})
	if err != nil || d4.Action != core.RouteActionBlock || d4.Reason != "rule:block" {
		t.Fatalf("unexpected keyword block decision: %+v err=%v", d4, err)
	}

	// 5. Per-app rule -> direct.
	d5 := r.EvaluateRoute(core.RouteTarget{Network: "tcp", Host: "any.example.com", App: "com.example.bank"})
	if d5.Action != core.RouteActionDirect || d5.RuleID != "r-bank-app" {
		t.Fatalf("unexpected app decision: %+v", d5)
	}

	// 6. Network-scoped rule: UDP matches, TCP falls through to profile default (eu-central).
	d6u := r.EvaluateRoute(core.RouteTarget{Network: "udp", IP: netip.MustParseAddr("203.0.113.50"), Port: 3478})
	if d6u.Action != core.RouteActionDirect || d6u.RuleID != "r-udp-direct" {
		t.Fatalf("expected UDP rule match, got %+v", d6u)
	}
	d6t := r.EvaluateRoute(core.RouteTarget{Network: "tcp", IP: netip.MustParseAddr("203.0.113.50"), Port: 443})
	if d6t.Action != core.RouteActionProxy || d6t.Outbound != "eu-central" || d6t.Reason != "profile default" || d6t.Matched {
		t.Fatalf("expected TCP default fallback, got %+v", d6t)
	}

	// 7. DNS cache + shared-IP VPN precedence.
	sharedIP := netip.MustParseAddr("198.51.100.90")
	r.RecordDNS("wiki.corp.internal", []netip.Addr{sharedIP}, time.Minute)
	if got := r.EvaluateRoute(core.RouteTarget{Network: "tcp", IP: sharedIP}); got.Action != core.RouteActionDirect {
		t.Fatalf("expected DNS-learned corp domain IP to route direct, got %+v", got)
	}
	// Now a VPN domain resolves to the SAME IP -> IP-only evaluation must NOT bypass VPN!
	r.RecordDNS("private.example.org", []netip.Addr{sharedIP}, time.Minute)
	if got := r.EvaluateRoute(core.RouteTarget{Network: "tcp", IP: sharedIP}); got.Action != core.RouteActionProxy {
		t.Fatalf("shared IP must give VPN/proxy precedence over direct when host is unknown, got %+v", got)
	}
	// Explicit host (e.g. from SNI) still matches the exact domain cleanly!
	if got := r.EvaluateRoute(core.RouteTarget{Network: "tcp", Host: "wiki.corp.internal", IP: sharedIP}); got.Action != core.RouteActionDirect {
		t.Fatalf("explicit host on shared IP should still route direct, got %+v", got)
	}

	// 8. Lossless conversion from legacy SplitTunnelConfig.
	for _, tc := range []struct {
		name  string
		split core.SplitTunnelConfig
		host  string
		ip    string
		want  core.RouteAction
	}{
		{
			name:  "exclude apex and subdomain",
			split: core.SplitTunnelConfig{Mode: core.SplitTunnelExclude, Domains: []string{"direct.test", "*.sub.test"}, CIDRs: []string{"10.0.0.0/8"}},
			host:  "a.direct.test",
			want:  core.RouteActionDirect,
		},
		{
			name:  "exclude wildcard does not match apex",
			split: core.SplitTunnelConfig{Mode: core.SplitTunnelExclude, Domains: []string{"*.sub.test"}},
			host:  "sub.test",
			want:  core.RouteActionProxy,
		},
		{
			name:  "exclude wildcard matches subdomain",
			split: core.SplitTunnelConfig{Mode: core.SplitTunnelExclude, Domains: []string{"*.sub.test"}},
			host:  "x.sub.test",
			want:  core.RouteActionDirect,
		},
		{
			name:  "include matches domain -> proxy",
			split: core.SplitTunnelConfig{Mode: core.SplitTunnelInclude, Domains: []string{"vpn.test"}},
			host:  "vpn.test",
			want:  core.RouteActionProxy,
		},
		{
			name:  "include non-match -> direct",
			split: core.SplitTunnelConfig{Mode: core.SplitTunnelInclude, Domains: []string{"vpn.test"}},
			host:  "other.test",
			want:  core.RouteActionDirect,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted := core.RoutingConfigFromSplit(tc.split)
			var ip netip.Addr
			if tc.ip != "" {
				ip = netip.MustParseAddr(tc.ip)
			}
			dec, err := core.EvaluateRoute(converted, core.RouteTarget{Network: "tcp", Host: tc.host, IP: ip})
			if err != nil {
				t.Fatalf("EvaluateRoute converted: %v", err)
			}
			if dec.Action != tc.want {
				t.Fatalf("got action %q, want %q (dec=%+v)", dec.Action, tc.want, dec)
			}
		})
	}
}

func TestEngine_LiveConnectionsAndRoutingEndToEnd(t *testing.T) {
	// Start two real protoM servers ("eu" and "us") and two local echo targets.
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])

	startProtoMSrv := func(tag string) (*testkit.Server, string) {
		srv, err := testkit.NewServer(testkit.ServerConfig{
			Users:         []testkit.User{user},
			DialectSecret: secret,
			Epoch:         "conn-test-epoch",
			Listen:        "127.0.0.1:0",
			UDPListen:     "127.0.0.1:0",
			AllowPrivate:  true,
			StrangerMin:   50 * time.Millisecond,
			StrangerMax:   100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewServer %s: %v", tag, err)
		}
		if err := srv.Listen(); err != nil {
			t.Fatalf("srv.Listen %s: %v", tag, err)
		}
		go func() { _ = srv.Serve() }()
		t.Cleanup(func() {
			_ = srv.Close()
		})
		return srv, srv.Addr().String()
	}

	_, euAddr := startProtoMSrv("eu")
	_, usAddr := startProtoMSrv("us")

	// Start a local HTTP/TCP target server.
	httpSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok:" + r.Host))
		}),
	}
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	go func() { _ = httpSrv.Serve(targetLn) }()
	t.Cleanup(func() { _ = httpSrv.Close() })
	targetAddr := targetLn.Addr().String()
	_, targetPortStr, _ := net.SplitHostPort(targetAddr)

	linkFor := func(name, addr string) string {
		return fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=conn-test-epoch#%s",
			user.ID[:], user.PSK[:], addr, secret[:], name)
	}

	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links: []string{
			linkFor("eu", euAddr),
			linkFor("us", usAddr),
		},
		Balance: config.Balance{Mode: "single"},
	}

	routing := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:      "r-direct",
				Name:    "Direct Local",
				Domains: []string{"direct.test"},
				Action:  core.RouteActionDirect,
			},
			{
				ID:      "r-block",
				Name:    "Block Bad",
				Domains: []string{"blocked.test"},
				Action:  core.RouteActionBlock,
			},
			{
				ID:      "r-us",
				Name:    "Route To US",
				Domains: []string{"us.test"},
				Action:  core.ServerAction("us"),
			},
		},
		DefaultAction: core.RouteActionProxy,
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err = eng.Start(ctx, core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileName: "routing-e2e",
		Config:      cfg,
		Routing:     routing,
		Hooks: core.SocketHooks{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				// Route direct.test to our local test HTTP server.
				host, _, _ := net.SplitHostPort(addr)
				if host == "direct.test" {
					addr = targetAddr
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
	})
	if err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	snap := eng.Snapshot()
	if snap.HTTPAddr == "" || snap.SOCKS5Addr == "" {
		t.Fatalf("expected both HTTP and SOCKS5 listeners, got %+v", snap)
	}

	proxyURL, _ := url.Parse("http://" + snap.HTTPAddr)
	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		},
		Timeout: 5 * time.Second,
	}

	// 1. Direct via HTTP proxy.
	resp, err := httpClient.Get("http://direct.test:" + targetPortStr + "/hello")
	if err != nil {
		t.Fatalf("HTTP direct request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(string(body), "ok:") {
		t.Fatalf("unexpected direct HTTP response: status=%d body=%q", resp.StatusCode, string(body))
	}

	// 2. Blocked via HTTP proxy -> 403 Forbidden.
	respBlk, err := httpClient.Get("http://blocked.test:" + targetPortStr + "/nope")
	if err != nil {
		t.Fatalf("HTTP blocked request error: %v", err)
	}
	respBlk.Body.Close()
	if respBlk.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked.test, got %d", respBlk.StatusCode)
	}

	// 3. Default tunnel via HTTP proxy to targetAddr (127.0.0.1:<port>) -> server "eu".
	respEU, err := httpClient.Get("http://" + targetAddr + "/eu")
	if err != nil {
		t.Fatalf("HTTP tunnel default request failed: %v", err)
	}
	_, _ = io.ReadAll(respEU.Body)
	respEU.Body.Close()
	if respEU.StatusCode != 200 {
		t.Fatalf("expected 200 for default tunnel, got %d", respEU.StatusCode)
	}

	// 4. Blocked via SOCKS5 -> reply 0x02 (not allowed by ruleset).
	sc, err := net.DialTimeout("tcp", snap.SOCKS5Addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial SOCKS5: %v", err)
	}
	_, _ = sc.Write([]byte{5, 1, 0})
	greet := make([]byte, 2)
	if _, err := io.ReadFull(sc, greet); err != nil || greet[1] != 0 {
		sc.Close()
		t.Fatalf("SOCKS5 greeting failed: %v %v", greet, err)
	}
	host := "blocked.test"
	reqPkt := []byte{5, 1, 0, 3, byte(len(host))}
	reqPkt = append(reqPkt, []byte(host)...)
	reqPkt = binary.BigEndian.AppendUint16(reqPkt, 443)
	_, _ = sc.Write(reqPkt)
	rep := make([]byte, 10)
	if _, err := io.ReadFull(sc, rep); err != nil {
		sc.Close()
		t.Fatalf("SOCKS5 reply read: %v", err)
	}
	sc.Close()
	if rep[1] != 0x02 {
		t.Fatalf("expected SOCKS5 0x02 ruleset block reply, got 0x%02x", rep[1])
	}

	// 5. SOCKS5 CONNECT to targetAddr -> server "eu" with real byte counters.
	sc2, err := net.DialTimeout("tcp", snap.SOCKS5Addr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial SOCKS5 #2: %v", err)
	}
	_, _ = sc2.Write([]byte{5, 1, 0})
	if _, err := io.ReadFull(sc2, greet); err != nil {
		sc2.Close()
		t.Fatalf("SOCKS5 #2 greeting: %v", err)
	}
	targetPort := targetLn.Addr().(*net.TCPAddr).Port
	req2 := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(targetPort >> 8), byte(targetPort)}
	_, _ = sc2.Write(req2)
	if _, err := io.ReadFull(sc2, rep); err != nil || rep[1] != 0 {
		sc2.Close()
		t.Fatalf("SOCKS5 #2 connect reply: %v %v", rep, err)
	}
	_, _ = fmt.Fprintf(sc2, "GET /socks HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", targetAddr)
	br := bufio.NewReader(sc2)
	line, err := br.ReadString('\n')
	sc2.Close()
	if err != nil || !strings.Contains(line, "200 OK") {
		t.Fatalf("SOCKS5 HTTP response: line=%q err=%v", line, err)
	}

	// Wait briefly for closed handlers to flush into ConnectionTracker.
	deadline := time.Now().Add(2 * time.Second)
	var conns []core.ConnectionRecord
	for time.Now().Before(deadline) {
		conns = eng.Connections()
		if len(conns) >= 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	var sawDirect, sawBlocked, sawEU bool
	for _, c := range conns {
		if c.Destination == "direct.test" && c.Outbound == "direct" && c.Reason == "rule:direct" && c.TxBytes > 0 && c.RxBytes > 0 {
			sawDirect = true
		}
		if c.Destination == "blocked.test" && c.Outbound == "block" && c.Reason == "rule:block" {
			sawBlocked = true
		}
		if c.Outbound == "eu" && c.Reason == "profile default" && c.TxBytes > 0 && c.RxBytes > 0 {
			sawEU = true
		}
	}
	if !sawDirect || !sawBlocked || !sawEU {
		t.Fatalf("missing expected connection records (direct=%t blocked=%t eu=%t): %+v", sawDirect, sawBlocked, sawEU, conns)
	}

	eng.ClearConnections()
	afterClear := eng.ConnectionsSnapshot()
	if afterClear.ClosedCount != 0 {
		t.Fatalf("expected 0 closed connections after ClearConnections, got %d", afterClear.ClosedCount)
	}
}

func TestEngine_RoutingOutboundPolicyAppliedAtRuntime(t *testing.T) {
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])

	startSrv := func(tag string) (*testkit.Server, string) {
		srv, err := testkit.NewServer(testkit.ServerConfig{
			Users:         []testkit.User{user},
			DialectSecret: secret,
			Epoch:         "outbound-policy-epoch",
			Listen:        "127.0.0.1:0",
			UDPListen:     "127.0.0.1:0",
			AllowPrivate:  true,
			StrangerMin:   50 * time.Millisecond,
			StrangerMax:   100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewServer %s: %v", tag, err)
		}
		if err := srv.Listen(); err != nil {
			t.Fatalf("srv.Listen %s: %v", tag, err)
		}
		go func() { _ = srv.Serve() }()
		t.Cleanup(func() { _ = srv.Close() })
		return srv, srv.Addr().String()
	}

	_, euAddr := startSrv("eu")
	usSrv, usAddr := startSrv("us")

	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}),
	}
	go func() { _ = httpSrv.Serve(targetLn) }()
	t.Cleanup(func() { _ = httpSrv.Close() })
	targetAddr := targetLn.Addr().String()

	linkFor := func(name, addr string) string {
		return fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=outbound-policy-epoch#%s",
			user.ID[:], user.PSK[:], addr, secret[:], name)
	}

	origLinks := []string{
		linkFor("eu", euAddr),
		linkFor("us", usAddr),
	}
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links:  append([]string(nil), origLinks...),
	}
	noFailover := false
	routing := &core.RoutingConfig{
		Outbound: core.OutboundPolicy{
			Mode:        "single",
			ServerOrder: []string{"us", "eu"},
			ActiveCount: 1,
			Failover:    &noFailover,
		},
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileName: "outbound-policy",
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

	// Caller's Links slice must remain unmodified.
	if cfg.Links[0] != origLinks[0] || cfg.Links[1] != origLinks[1] {
		t.Fatalf("caller cfg.Links was mutated")
	}

	// Engine snapshot must reflect ServerOrder: ["us", "eu"].
	snap := eng.Snapshot()
	if len(snap.Servers) != 2 || snap.Servers[0].Name != "us" || snap.Servers[1].Name != "eu" {
		t.Fatalf("expected servers reordered [us, eu], got %+v", snap.Servers)
	}

	proxyURL, _ := url.Parse("http://" + snap.HTTPAddr)
	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxyURL),
			DisableKeepAlives: true,
		},
		Timeout: 3 * time.Second,
	}

	// Traffic must go to primary ("us") per single mode + ServerOrder.
	resp, err := httpClient.Get("http://" + targetAddr + "/first")
	if err != nil {
		t.Fatalf("first HTTP request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var sawUS bool
	for _, c := range eng.Connections() {
		if c.Outbound == "us" {
			sawUS = true
		}
		if c.Outbound == "eu" {
			t.Fatalf("traffic unexpectedly went to eu instead of primary us: %+v", c)
		}
	}
	if !sawUS {
		t.Fatalf("expected connection attributed to us, got %+v", eng.Connections())
	}

	// Stop "us": with Failover=false, next request must fail (502) instead of failing over to "eu".
	_ = usSrv.Close()
	time.Sleep(50 * time.Millisecond)
	resp2, err := httpClient.Get("http://" + targetAddr + "/after-stop")
	if err == nil {
		_, _ = io.ReadAll(resp2.Body)
		resp2.Body.Close()
		if resp2.StatusCode == 200 {
			t.Fatalf("expected failure with Failover=false after primary us stopped, but got 200 (failed over to eu!)")
		}
	}
}

func TestRuntime_OpenBalancedUsesDomainForSiteHashAndPin(t *testing.T) {
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])

	startSrv := func(tag string) string {
		srv, err := testkit.NewServer(testkit.ServerConfig{
			Users:         []testkit.User{user},
			DialectSecret: secret,
			Epoch:         "balanced-domain-epoch",
			Listen:        "127.0.0.1:0",
			UDPListen:     "127.0.0.1:0",
			AllowPrivate:  true,
			StrangerMin:   50 * time.Millisecond,
			StrangerMax:   100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewServer %s: %v", tag, err)
		}
		if err := srv.Listen(); err != nil {
			t.Fatalf("srv.Listen %s: %v", tag, err)
		}
		go func() { _ = srv.Serve() }()
		t.Cleanup(func() { _ = srv.Close() })
		return srv.Addr().String()
	}

	euAddr := startSrv("eu")
	usAddr := startSrv("us")

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echoLn.Close() })
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				_, _ = io.Copy(cn, cn)
			}(c)
		}
	}()
	echoPort := uint16(echoLn.Addr().(*net.TCPAddr).Port)

	linkFor := func(name, addr string) string {
		return fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=balanced-domain-epoch#%s",
			user.ID[:], user.PSK[:], addr, secret[:], name)
	}

	cfg := &config.Client{
		Links: []string{
			linkFor("eu", euAddr),
			linkFor("us", usAddr),
		},
		Balance: config.Balance{
			Mode: "site",
			Pin:  map[string]string{"pinned.example": "us"},
		},
	}

	rt, err := core.BuildRuntime(cfg, core.RuntimeOptions{AllowEmptySOCKS5: true})
	if err != nil {
		t.Fatalf("BuildRuntime: %v", err)
	}
	defer rt.Close()

	// 1. Pinned domain routes to "us" with reason="pin" while dialing raw wire IP 127.0.0.1:echoPort!
	wireDst := mux.Addr{ATYP: 1, Host: "127.0.0.1", Port: echoPort}
	st, srvName, reason, err := rt.OpenBalanced(wireDst, "sub.pinned.example", []byte("ping"))
	if err != nil {
		t.Fatalf("OpenBalanced pinned: %v", err)
	}
	if err := st.WaitReady(); err != nil {
		st.Reset()
		t.Fatalf("WaitReady pinned: %v", err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(st, got); err != nil {
		st.Reset()
		t.Fatalf("ReadFull pinned: %v", err)
	}
	st.Close()
	if string(got) != "ping" || srvName != "us" || reason != "pin" {
		t.Fatalf("OpenBalanced pinned got=(%q, srv=%q, reason=%q), want (ping, us, pin)", string(got), srvName, reason)
	}

	// 2. Two subdomains of the same site ("www.twitch.tv", "api.twitch.tv") hash to the SAME server!
	stA, srvA, _, err := rt.OpenBalanced(wireDst, "www.twitch.tv", nil)
	if err != nil {
		t.Fatalf("OpenBalanced twitch A: %v", err)
	}
	_ = stA.WaitReady()
	stA.Close()

	stB, srvB, _, err := rt.OpenBalanced(wireDst, "api.twitch.tv", nil)
	if err != nil {
		t.Fatalf("OpenBalanced twitch B: %v", err)
	}
	_ = stB.WaitReady()
	stB.Close()

	if srvA == "" || srvA != srvB {
		t.Fatalf("expected www.twitch.tv and api.twitch.tv to hash to same server, got %q vs %q", srvA, srvB)
	}
}
