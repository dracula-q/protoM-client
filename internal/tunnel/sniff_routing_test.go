package tunnel

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

func captureClientHello(t *testing.T, serverName string) []byte {
	t.Helper()
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()

	helloCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := s.Read(buf)
		helloCh <- append([]byte(nil), buf[:n]...)
		_ = s.Close()
	}()

	tlsConn := tls.Client(c, &tls.Config{
		ServerName:         serverName,
		InsecureSkipVerify: true,
	})
	_ = tlsConn.SetDeadline(time.Now().Add(time.Second))
	_ = tlsConn.Handshake()
	_ = tlsConn.Close()

	hello := <-helloCh
	if len(hello) == 0 {
		t.Fatalf("failed to capture TLS ClientHello for %q", serverName)
	}
	return hello
}

func TestSniffHost_TLSClientHelloAndHTTPHost(t *testing.T) {
	// 1. Real Go TLS ClientHello SNI extraction (complete & fragmented).
	hello := captureClientHello(t, "sni.example.org")
	host, needMore := routeinfo.Host(hello)
	if host != "sni.example.org" || needMore {
		t.Fatalf("routeinfo.Host(TLS) = (%q, %t), want (sni.example.org, false)", host, needMore)
	}

	// Fragmented TLS ClientHello over pipe -> sniffTCPInitial stitches it cleanly.
	c, s := net.Pipe()
	go func() {
		_, _ = c.Write(hello[:3])
		time.Sleep(5 * time.Millisecond)
		_, _ = c.Write(hello[3:25])
		time.Sleep(5 * time.Millisecond)
		_, _ = c.Write(hello[25:])
		_ = c.Close()
	}()
	gotHost, first, err := sniffTCPInitial(s, time.Second)
	_ = s.Close()
	if err != nil || gotHost != "sni.example.org" || len(first) != len(hello) {
		t.Fatalf("fragmented TLS sniff = host=%q len=%d/%d err=%v", gotHost, len(first), len(hello), err)
	}

	// 2. HTTP/1.1 Host header extraction (with port, lowercase, fragmented).
	httpReq := "GET /index.html HTTP/1.1\r\nUser-Agent: test\r\nhost: API.Example.COM:8080\r\n\r\n"
	host, needMore = routeinfo.Host([]byte(httpReq))
	if host != "api.example.com" || needMore {
		t.Fatalf("routeinfo.Host(HTTP) = (%q, %t), want (api.example.com, false)", host, needMore)
	}

	// IP literal Host header must NOT be treated as a domain name.
	ipHTTP := "GET / HTTP/1.1\r\nHost: 198.51.100.10:80\r\n\r\n"
	if h, nm := routeinfo.Host([]byte(ipHTTP)); h != "" || nm {
		t.Fatalf("IP literal HTTP Host = (%q, %t), want (\"\", false)", h, nm)
	}
	v6HTTP := "GET / HTTP/1.1\r\nHost: [2001:db8::1]:80\r\n\r\n"
	if h, nm := routeinfo.Host([]byte(v6HTTP)); h != "" || nm {
		t.Fatalf("IPv6 literal HTTP Host = (%q, %t), want (\"\", false)", h, nm)
	}

	// 3. Non-TLS / non-HTTP payloads must return immediately with needMore=false.
	for _, sample := range [][]byte{
		[]byte("SSH-2.0-OpenSSH_9.0\r\n"),
		[]byte("hello"),
		[]byte("cidr"),
		{0x16, 0x05, 0x00, 0x00, 0x05, 0x01, 0x00, 0x00, 0x01, 0x00}, // invalid TLS version
		{0x16, 0x03, 0x01, 0x00, 0x04, 0x02, 0x00, 0x00, 0x00},       // ServerHello, not ClientHello
		{0x16, 0x03, 0x01, 0x00, 0x02, 0x01, 0x00},                   // truncated handshake
	} {
		h, nm := routeinfo.Host(sample)
		if h != "" || nm {
			t.Fatalf("sample %x: got (%q, %t), want (\"\", false)", sample, h, nm)
		}
	}
}

func TestTunnel_DomainRoutingSNIAndHTTPHostAndLiveConnections(t *testing.T) {
	// Direct TCP responder tags replies with "direct:".
	directLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen direct: %v", err)
	}
	defer directLn.Close()
	go func() {
		for {
			c, err := directLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 4096)
				n, rerr := cn.Read(buf)
				if rerr != nil || n == 0 {
					return
				}
				_, _ = cn.Write([]byte(fmt.Sprintf("direct:%d", n)))
				_, _ = io.Copy(io.Discard, cn)
			}(c)
		}
	}()
	directAddr := directLn.Addr().String()

	// Tunnel TCP responder tags replies with "tunnel:".
	tunnelLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tunnel target: %v", err)
	}
	defer tunnelLn.Close()
	go func() {
		for {
			c, err := tunnelLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 4096)
				n, rerr := cn.Read(buf)
				if rerr != nil || n == 0 {
					return
				}
				_, _ = cn.Write([]byte(fmt.Sprintf("tunnel:%d", n)))
				_, _ = io.Copy(io.Discard, cn)
			}(c)
		}
	}()
	tunnelPort := uint16(tunnelLn.Addr().(*net.TCPAddr).Port)

	// Start a 2-server protoM rig so we can test both default balancer and OpenServer ("us-node").
	rig := newTestRig(t, 2, Config{MTU: 1400, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSingle})
	defer rig.Close()

	router, err := core.NewRouter(core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:             "r-direct-sni",
				Name:           "Direct SNI",
				DomainSuffixes: []string{"direct-sni.example", "direct-http.example"},
				Action:         core.RouteActionDirect,
			},
			{
				ID:      "r-server-us",
				Name:    "US Server",
				Domains: []string{"us-only.example"},
				Action:  core.ServerAction("us-node"),
			},
			{
				ID:      "r-block",
				Name:    "Block Domain",
				Domains: []string{"blocked.example"},
				Action:  core.RouteActionBlock,
			},
		},
		DefaultAction: core.RouteActionProxy,
	}, "eu-node", "us-node")
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	conns := core.NewConnectionTracker(100)
	var directCount, usServerCount atomic.Int32
	cliEnd, tunEnd := newMemTunPair(1400)
	rwDialer := &includeRewriteDialer{inner: rig.bal, rewriteFrom: "198.51.100.50", rewriteTo: "127.0.0.1"}

	st, err := New(tunEnd, rwDialer, Config{
		MTU:          1400,
		IPv6Policy:   IPv6Block,
		Router:       router,
		Connections:  conns,
		SniffTimeout: 300 * time.Millisecond,
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			directCount.Add(1)
			return (&net.Dialer{}).DialContext(ctx, network, directAddr)
		},
		OpenServer: func(serverName string, a mux.Addr, first []byte) (*mux.Stream, string, error) {
			if serverName == "us-node" {
				usServerCount.Add(1)
			}
			a.Host = "127.0.0.1"
			s, err := rig.clients[1].Open(a, first)
			return s, serverName, err
		},
		ResolveStreamServer: func(s *mux.Stream, host string) (string, string) {
			return "eu-node", "profile default"
		},
	})
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	defer st.Close()

	cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.MustParsePrefix("fd00:198:18::1/64"))
	defer cliNet.Close()

	targetAddr := netip.AddrPortFrom(netip.MustParseAddr("198.51.100.50"), tunnelPort).String()

	sendAndRead := func(payload []byte) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		c, err := cliNet.dialTCP(ctx, targetAddr)
		if err != nil {
			return "", err
		}
		defer c.Close()
		if _, err := c.Write(payload); err != nil {
			return "", err
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 256)
		n, err := c.Read(buf)
		return string(buf[:n]), err
	}

	// 1. TLS ClientHello with SNI "sub.direct-sni.example" -> DIRECT (NO prior DNS lookup!).
	directHello := captureClientHello(t, "sub.direct-sni.example")
	got1, err := sendAndRead(directHello)
	if err != nil || !strings.HasPrefix(got1, "direct:") {
		t.Fatalf("TLS SNI direct routing failed: got=%q err=%v", got1, err)
	}

	// 2. HTTP request with Host "direct-http.example" -> DIRECT (NO prior DNS lookup!).
	httpPayload := []byte("GET / HTTP/1.1\r\nHost: direct-http.example\r\n\r\n")
	got2, err := sendAndRead(httpPayload)
	if err != nil || !strings.HasPrefix(got2, "direct:") {
		t.Fatalf("HTTP Host direct routing failed: got=%q err=%v", got2, err)
	}

	// 3. TLS ClientHello with SNI "us-only.example" -> specific server "us-node" via OpenServer!
	usHello := captureClientHello(t, "us-only.example")
	got3, err := sendAndRead(usHello)
	if err != nil || !strings.HasPrefix(got3, "tunnel:") {
		t.Fatalf("TLS SNI server:us-node routing failed: got=%q err=%v", got3, err)
	}
	if usServerCount.Load() != 1 {
		t.Fatalf("expected OpenServer called once for us-node, got %d", usServerCount.Load())
	}

	// 4. TLS ClientHello with SNI "blocked.example" -> aborted/blocked!
	blockedHello := captureClientHello(t, "blocked.example")
	if got4, err := sendAndRead(blockedHello); err == nil && got4 != "" {
		t.Fatalf("expected blocked.example to fail/abort, got %q", got4)
	}

	// 5. Default TLS ClientHello "default.example" -> tunnel via default balancer ("eu-node")!
	defHello := captureClientHello(t, "default.example")
	got5, err := sendAndRead(defHello)
	if err != nil || !strings.HasPrefix(got5, "tunnel:") {
		t.Fatalf("default TLS routing failed: got=%q err=%v", got5, err)
	}

	// 6. IPv6Block must still block IPv6 immediately without leaking or sniffing!
	ctx6, cancel6 := context.WithTimeout(context.Background(), 2*time.Second)
	if c6, err := cliNet.dialTCP(ctx6, "[2001:db8::99]:443"); err == nil {
		c6.Close()
		cancel6()
		t.Fatal("IPv6 TCP unexpectedly succeeded under IPv6Block")
	}
	cancel6()

	stats := st.Stats()
	if stats.SniffedDomains < 5 || stats.BlockedRules < 1 || stats.BlockedIPv6 < 1 || stats.DirectTCP < 2 {
		t.Fatalf("unexpected tunnel stats: %+v", stats)
	}

	// Verify live ConnectionTracker recorded all 5 sniffed flows with accurate attribution!
	var sawDirectSNI, sawDirectHTTP, sawUS, sawBlocked, sawDefault bool
	var mu sync.Mutex
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		recs := conns.Snapshot()
		mu.Lock()
		sawDirectSNI, sawDirectHTTP, sawUS, sawBlocked, sawDefault = false, false, false, false, false
		for _, r := range recs {
			switch {
			case r.Destination == "sub.direct-sni.example" && r.Outbound == "direct" && r.Reason == "rule:direct" && r.TxBytes > 0:
				sawDirectSNI = true
			case r.Destination == "direct-http.example" && r.Outbound == "direct" && r.Reason == "rule:direct" && r.TxBytes > 0:
				sawDirectHTTP = true
			case r.Destination == "us-only.example" && r.Outbound == "us-node" && r.Reason == "rule:server" && r.TxBytes > 0:
				sawUS = true
			case r.Destination == "blocked.example" && r.Outbound == "block" && r.Reason == "rule:block":
				sawBlocked = true
			case r.Destination == "default.example" && r.Outbound == "eu-node" && r.Reason == "profile default" && r.TxBytes > 0:
				sawDefault = true
			}
		}
		ok := sawDirectSNI && sawDirectHTTP && sawUS && sawBlocked && sawDefault
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawDirectSNI || !sawDirectHTTP || !sawUS || !sawBlocked || !sawDefault {
		t.Fatalf("missing TUN connection records (sni=%t http=%t us=%t block=%t def=%t): %+v",
			sawDirectSNI, sawDirectHTTP, sawUS, sawBlocked, sawDefault, conns.Snapshot())
	}
}

func TestTunnel_UDPServerRuleAndOpenBalancedDomainRouting(t *testing.T) {
	udpEchoAddr := startUDPEcho(t)
	udpEchoPort := uint16(netip.MustParseAddrPort(udpEchoAddr).Port())

	tunnelLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tunnelLn.Close()
	go func() {
		for {
			c, err := tunnelLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 4096)
				n, rerr := cn.Read(buf)
				if rerr == nil && n > 0 {
					_, _ = cn.Write([]byte("balanced-ok"))
					_, _ = io.Copy(io.Discard, cn)
				}
			}(c)
		}
	}()
	tcpPort := uint16(tunnelLn.Addr().(*net.TCPAddr).Port)

	rig := newTestRig(t, 2, Config{MTU: 1400, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSite})
	defer rig.Close()

	router, err := core.NewRouter(core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:      "r-udp-us",
				Name:    "UDP US",
				Network: "udp",
				CIDRs:   []string{"198.51.100.66/32"},
				Action:  core.ServerAction("us-node"),
			},
		},
		DefaultAction: core.RouteActionProxy,
	}, "eu-node", "us-node")
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	conns := core.NewConnectionTracker(100)
	var (
		mu               sync.Mutex
		udpServerDialed  int
		balancedHostSeen string
		balancedWireIP   string
		defaultUDPDialed atomic.Int32
	)
	cliEnd, tunEnd := newMemTunPair(1400)
	rwDialer := &includeRewriteDialer{inner: rig.bal, rewriteFrom: "198.51.100.55", rewriteTo: "127.0.0.1"}

	st, err := New(tunEnd, &spyUDPWrapperDialer{inner: rwDialer, onDefaultUDP: func() { defaultUDPDialed.Add(1) }}, Config{
		MTU:          1400,
		IPv6Policy:   IPv6Block,
		Router:       router,
		Connections:  conns,
		SniffDomain:  true,
		SniffTimeout: 300 * time.Millisecond,
		OpenBalanced: func(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error) {
			mu.Lock()
			balancedHostSeen = routingHost
			balancedWireIP = wireDst.Host
			mu.Unlock()
			wireDst.Host = "127.0.0.1"
			s, err := rig.clients[0].Open(wireDst, first)
			return s, "eu-node", "profile default", err
		},
		DialUDPServer: func(serverName string, recv func(src mux.Addr, payload []byte)) (balance.Datagrams, string, error) {
			mu.Lock()
			udpServerDialed++
			mu.Unlock()
			a, err := rig.clients[1].DialUDP(func(src mux.Addr, payload []byte) {
				// Rewrite 127.0.0.1 back to virtual 198.51.100.66 for the TUN client.
				if src.Host == "127.0.0.1" {
					src.Host = "198.51.100.66"
				}
				recv(src, payload)
			}, false)
			if err != nil {
				return nil, "", err
			}
			return &rewriteUDPDatagrams{inner: a, from: "198.51.100.66", to: "127.0.0.1"}, serverName, nil
		},
	})
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	defer st.Close()

	cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
	defer cliNet.Close()

	// 1. UDP matching "server:us-node" rule goes strictly via DialUDPServer("us-node").
	uconn, err := cliNet.dialUDP(netip.AddrPortFrom(netip.MustParseAddr("198.51.100.66"), udpEchoPort).String())
	if err != nil {
		t.Fatalf("dialUDP: %v", err)
	}
	_, _ = uconn.Write([]byte("udp-us-payload"))
	_ = uconn.SetReadDeadline(time.Now().Add(3 * time.Second))
	ubuf := make([]byte, 256)
	un, _, err := uconn.ReadFrom(ubuf)
	uconn.Close()
	if err != nil || string(ubuf[:un]) != "udp-us-payload" {
		t.Fatalf("TUN UDP server rule failed: got=%q err=%v", string(ubuf[:un]), err)
	}

	// 2. TCP with TLS SNI "www.twitch.tv" invokes OpenBalanced with wire IP 198.51.100.55 AND routingHost "www.twitch.tv"!
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	tc, err := cliNet.dialTCP(ctx, netip.AddrPortFrom(netip.MustParseAddr("198.51.100.55"), tcpPort).String())
	cancel()
	if err != nil {
		t.Fatalf("dialTCP: %v", err)
	}
	_, _ = tc.Write(captureClientHello(t, "www.twitch.tv"))
	_ = tc.SetReadDeadline(time.Now().Add(3 * time.Second))
	tbuf := make([]byte, 64)
	tn, err := tc.Read(tbuf)
	tc.Close()
	if err != nil || string(tbuf[:tn]) != "balanced-ok" {
		t.Fatalf("TUN OpenBalanced TCP failed: got=%q err=%v", string(tbuf[:tn]), err)
	}

	mu.Lock()
	gotUDPServerDialed := udpServerDialed
	gotBalancedHost := balancedHostSeen
	gotBalancedWireIP := balancedWireIP
	mu.Unlock()

	if gotUDPServerDialed != 1 || defaultUDPDialed.Load() != 0 {
		t.Fatalf("UDP server rule: DialUDPServer=%d defaultDialUDP=%d (want 1, 0)", gotUDPServerDialed, defaultUDPDialed.Load())
	}
	if gotBalancedHost != "www.twitch.tv" || gotBalancedWireIP != "198.51.100.55" {
		t.Fatalf("OpenBalanced got host=%q wireIP=%q, want (www.twitch.tv, 198.51.100.55)", gotBalancedHost, gotBalancedWireIP)
	}

	// Verify ConnectionTracker recorded UDP flow with Outbound="us-node" and Reason="rule:server".
	var sawUDPUS bool
	for _, r := range conns.Snapshot() {
		if r.Network == "udp" && r.DestIP == "198.51.100.66" && r.Outbound == "us-node" && r.Reason == "rule:server" && r.TxBytes > 0 && r.RxBytes > 0 {
			sawUDPUS = true
		}
	}
	if !sawUDPUS {
		t.Fatalf("expected UDP us-node connection record with tx/rx bytes, got %+v", conns.Snapshot())
	}
}

type spyUDPWrapperDialer struct {
	inner        Dialer
	onDefaultUDP func()
}

func (s *spyUDPWrapperDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	return s.inner.Open(a, first)
}

func (s *spyUDPWrapperDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	if s.onDefaultUDP != nil {
		s.onDefaultUDP()
	}
	return s.inner.DialUDP(recv)
}

type rewriteUDPDatagrams struct {
	inner balance.Datagrams
	from  string
	to    string
}

func (r *rewriteUDPDatagrams) Send(dst mux.Addr, payload []byte) error {
	if dst.Host == r.from {
		dst.Host = r.to
	}
	return r.inner.Send(dst, payload)
}

func (r *rewriteUDPDatagrams) Close() error          { return r.inner.Close() }
func (r *rewriteUDPDatagrams) Lost() <-chan struct{} { return r.inner.Lost() }
