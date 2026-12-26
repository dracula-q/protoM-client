package tunnel

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
)

// startCustomDNSServer runs a UDP+TCP DNS test responder that answers A queries
// using the provided domain -> IPv4 map (falling back to 93.184.216.34) and
// returns large (>512B) TXT replies on TCP.
func startCustomDNSServer(t *testing.T, records map[string][4]byte) string {
	t.Helper()
	var (
		udpConn *net.UDPConn
		tcpLn   *net.TCPListener
		err     error
	)
	for attempt := 0; attempt < 32; attempt++ {
		tcpLn, err = net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			continue
		}
		port := tcpLn.Addr().(*net.TCPAddr).Port
		udpConn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err == nil {
			break
		}
		tcpLn.Close()
		tcpLn = nil
	}
	if tcpLn == nil || udpConn == nil {
		t.Fatalf("listen custom DNS UDP+TCP failed: %v", err)
	}
	t.Cleanup(func() {
		udpConn.Close()
		tcpLn.Close()
	})

	answerFor := func(query []byte, forceLarge bool) []byte {
		if forceLarge {
			return buildDNSResponse(query, true)
		}
		if len(query) < 12 {
			return nil
		}
		qname, qend, err := routeinfo.ReadDNSName(query, 12)
		if err != nil || qend+4 > len(query) {
			return buildDNSResponse(query, false)
		}
		ip, ok := records[qname]
		if !ok {
			ip = [4]byte{93, 184, 216, 34}
		}
		question := query[12 : qend+4]
		resp := make([]byte, 0, 12+len(question)+16)
		resp = append(resp, query[0], query[1])
		resp = append(resp, 0x81, 0x80) // standard response, no error
		resp = append(resp, 0x00, 0x01) // QDCOUNT=1
		resp = append(resp, 0x00, 0x01) // ANCOUNT=1
		resp = append(resp, 0x00, 0x00, 0x00, 0x00)
		resp = append(resp, question...)
		resp = append(resp, 0xC0, 0x0C)             // pointer to QNAME
		resp = append(resp, 0x00, 0x01)             // A
		resp = append(resp, 0x00, 0x01)             // IN
		resp = append(resp, 0x00, 0x00, 0x00, 0x78) // TTL 120s
		resp = append(resp, 0x00, 0x04)             // RDLENGTH 4
		resp = append(resp, ip[:]...)
		return resp
	}

	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := udpConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if resp := answerFor(buf[:n], false); resp != nil {
				_, _ = udpConn.WriteToUDP(resp, from)
			}
		}
	}()
	go func() {
		for {
			conn, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var lenBuf [2]byte
				if _, err := io.ReadFull(c, lenBuf[:]); err != nil {
					return
				}
				qLen := int(binary.BigEndian.Uint16(lenBuf[:]))
				q := make([]byte, qLen)
				if _, err := io.ReadFull(c, q); err != nil {
					return
				}
				// Use large TXT reply when QTYPE is TXT (16), otherwise A answer.
				forceLarge := len(q) >= 4 && binary.BigEndian.Uint16(q[len(q)-4:len(q)-2]) == 16
				resp := answerFor(q, forceLarge)
				if resp == nil {
					return
				}
				var outLen [2]byte
				binary.BigEndian.PutUint16(outLen[:], uint16(len(resp)))
				_, _ = c.Write(outLen[:])
				_, _ = c.Write(resp)
			}(conn)
		}
	}()

	return udpConn.LocalAddr().String()
}

func TestTunnel_Port53DNSHijacking(t *testing.T) {
	dnsSrvAddr := startCustomDNSServer(t, map[string][4]byte{
		"hijack.test": {203, 0, 113, 10},
	})

	for _, tc := range []struct {
		name    string
		dnsAddr netip.Addr
		hijack  bool
	}{
		{name: "default_with_DNSAddr", dnsAddr: netip.MustParseAddr("198.18.0.2"), hijack: false},
		{name: "explicit_HijackDNS_no_DNSAddr", dnsAddr: netip.Addr{}, hijack: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newTestRig(t, 1, Config{
				DNSAddr:     netip.MustParseAddr("198.18.0.2"),
				UpstreamDNS: dnsSrvAddr,
			}, balance.Options{})
			defer rig.Close()

			cliEnd, tunEnd := newMemTunPair(1400)
			st, err := New(tunEnd, rig.bal, Config{
				MTU:         1400,
				DNSAddr:     tc.dnsAddr,
				UpstreamDNS: dnsSrvAddr,
				HijackDNS:   tc.hijack,
			})
			if err != nil {
				t.Fatalf("tunnel.New: %v", err)
			}
			defer st.Close()
			cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
			defer cliNet.Close()

			// 1. UDP queries to hardcoded public DNS servers (1.1.1.1:53, 8.8.8.8:53, 9.9.9.9:53)
			// must be hijacked and answered with the ORIGINAL queried IP as source!
			for idx, targetIP := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"} {
				target := targetIP + ":53"
				uconn, err := cliNet.dialUDP(target)
				if err != nil {
					t.Fatalf("dialUDP %s: %v", target, err)
				}
				txid := uint16(0x2100 + idx)
				q := buildDNSQuery(txid, "hijack.test", 1)
				if _, err := uconn.Write(q); err != nil {
					uconn.Close()
					t.Fatalf("write UDP DNS to %s: %v", target, err)
				}
				_ = uconn.SetReadDeadline(time.Now().Add(4 * time.Second))
				rbuf := make([]byte, 2048)
				n, from, err := uconn.ReadFrom(rbuf)
				uconn.Close()
				if err != nil {
					t.Fatalf("read hijacked UDP DNS reply from %s: %v", target, err)
				}
				if from.String() != target {
					t.Fatalf("UDP DNS reply source = %s, want %s", from.String(), target)
				}
				if n < 16 || binary.BigEndian.Uint16(rbuf[:2]) != txid {
					t.Fatalf("unexpected UDP DNS reply from %s (len=%d txid=%x)", target, n, rbuf[:2])
				}
				if gotIP := rbuf[n-4 : n]; gotIP[0] != 203 || gotIP[1] != 0 || gotIP[2] != 113 || gotIP[3] != 10 {
					t.Fatalf("unexpected A record from %s: %v", target, gotIP)
				}
			}

			// 2. TCP queries to 1.1.1.1:53 and 8.8.8.8:53 (including large >512B TXT reply)
			// must be hijacked and answered with matching remote/source IP!
			for idx, targetIP := range []string{"1.1.1.1", "8.8.8.8"} {
				target := targetIP + ":53"
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				tconn, err := cliNet.dialTCP(ctx, target)
				cancel()
				if err != nil {
					t.Fatalf("dialTCP %s: %v", target, err)
				}
				if tconn.RemoteAddr().String() != target {
					tconn.Close()
					t.Fatalf("TCP remote addr = %s, want %s", tconn.RemoteAddr().String(), target)
				}
				txid := uint16(0x3100 + idx)
				q := buildDNSQuery(txid, "large-hijack.test", 16)
				var lp [2]byte
				binary.BigEndian.PutUint16(lp[:], uint16(len(q)))
				if _, err := tconn.Write(append(lp[:], q...)); err != nil {
					tconn.Close()
					t.Fatalf("write TCP DNS to %s: %v", target, err)
				}
				_ = tconn.SetReadDeadline(time.Now().Add(4 * time.Second))
				var rl [2]byte
				if _, err := io.ReadFull(tconn, rl[:]); err != nil {
					tconn.Close()
					t.Fatalf("read TCP DNS len from %s: %v", target, err)
				}
				rlen := int(binary.BigEndian.Uint16(rl[:]))
				if rlen <= 512 {
					tconn.Close()
					t.Fatalf("expected >512B TCP DNS reply from %s, got %d", target, rlen)
				}
				body := make([]byte, rlen)
				if _, err := io.ReadFull(tconn, body); err != nil {
					tconn.Close()
					t.Fatalf("read TCP DNS body from %s: %v", target, err)
				}
				tconn.Close()
				if binary.BigEndian.Uint16(body[:2]) != txid {
					t.Fatalf("TCP DNS TXID mismatch from %s", target)
				}
			}

			stats := st.Stats()
			if stats.DNSQueriesUDP < 3 || stats.DNSQueriesTCP < 2 {
				t.Fatalf("expected DNSQueriesUDP>=3 and DNSQueriesTCP>=2, got %+v", stats)
			}
		})
	}
}

func TestTunnel_SplitTunnelExcludeAndInclude(t *testing.T) {
	// Direct TCP echo backend (tagged "direct:").
	directTCPLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen direct TCP: %v", err)
	}
	defer directTCPLn.Close()
	go func() {
		for {
			c, err := directTCPLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 4096)
				n, rerr := cn.Read(buf)
				if rerr != nil {
					return
				}
				_, _ = cn.Write(append([]byte("direct:"), buf[:n]...))
			}(c)
		}
	}()
	directTCPAddr := directTCPLn.Addr().String()

	// Tunneled TCP echo backend (tagged "tunnel:").
	tunnelTCPLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tunnel TCP: %v", err)
	}
	defer tunnelTCPLn.Close()
	go func() {
		for {
			c, err := tunnelTCPLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 4096)
				n, rerr := cn.Read(buf)
				if rerr != nil {
					return
				}
				_, _ = cn.Write(append([]byte("tunnel:"), buf[:n]...))
			}(c)
		}
	}()
	tunnelTCPPort := uint16(tunnelTCPLn.Addr().(*net.TCPAddr).Port)

	// Direct UDP echo backend.
	directUDPSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen direct UDP: %v", err)
	}
	defer directUDPSrv.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := directUDPSrv.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = directUDPSrv.WriteToUDP(append([]byte("direct-udp:"), buf[:n]...), from)
		}
	}()
	directUDPPort := uint16(directUDPSrv.LocalAddr().(*net.UDPAddr).Port)

	dnsSrvAddr := startCustomDNSServer(t, map[string][4]byte{
		"direct.test": {198, 51, 100, 77},
		"vpn.test":    {198, 51, 100, 88},
	})

	// Helper dialer that maps virtual 198.51.100.* -> 127.0.0.1 for tunneled traffic.
	t.Run("exclude_mode_DNS_domain_and_CIDR", func(t *testing.T) {
		matcher, err := NewSplitMatcher(SplitConfig{
			Mode:    SplitExclude,
			Domains: []string{"direct.test"},
			CIDRs:   []string{"198.51.100.200/32", "198.51.100.53/32"},
		})
		if err != nil {
			t.Fatalf("NewSplitMatcher: %v", err)
		}

		rig := newTestRig(t, 1, Config{
			DNSAddr:     netip.MustParseAddr("198.18.0.2"),
			UpstreamDNS: dnsSrvAddr,
		}, balance.Options{})
		defer rig.Close()

		var directTCPCount, directUDPCount atomic.Int32
		cliEnd, tunEnd := newMemTunPair(1400)
		rwDialer := &includeRewriteDialer{inner: rig.bal, rewriteFrom: "198.51.100.10", rewriteTo: "127.0.0.1"}
		st, err := New(tunEnd, rwDialer, Config{
			MTU:          1400,
			DNSAddr:      netip.MustParseAddr("198.18.0.2"),
			UpstreamDNS:  dnsSrvAddr,
			HijackDNS:    true,
			SplitMatcher: matcher,
			DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				directTCPCount.Add(1)
				return (&net.Dialer{}).DialContext(ctx, network, directTCPAddr)
			},
			DirectUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
				directUDPCount.Add(1)
				return net.ListenUDP("udp4", nil)
			},
		})
		if err != nil {
			t.Fatalf("tunnel.New: %v", err)
		}
		defer st.Close()
		cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
		defer cliNet.Close()

		// 1. Resolve excluded domain direct.test via hijacked 1.1.1.1:53 -> learns 198.51.100.77!
		uconn, err := cliNet.dialUDP("1.1.1.1:53")
		if err != nil {
			t.Fatalf("dialUDP 1.1.1.1:53: %v", err)
		}
		_, _ = uconn.Write(buildDNSQuery(0x4444, "direct.test", 1))
		_ = uconn.SetReadDeadline(time.Now().Add(4 * time.Second))
		rbuf := make([]byte, 1024)
		if _, _, err := uconn.ReadFrom(rbuf); err != nil {
			uconn.Close()
			t.Fatalf("read DNS reply: %v", err)
		}
		uconn.Close()

		// 2. TCP to DNS-learned IP 198.51.100.77 must go via DirectDial!
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		c1, err := cliNet.dialTCP(ctx, "198.51.100.77:80")
		cancel()
		if err != nil {
			t.Fatalf("dialTCP DNS-learned excluded IP: %v", err)
		}
		_, _ = c1.Write([]byte("hello"))
		got := make([]byte, len("direct:hello"))
		if _, err := io.ReadFull(c1, got); err != nil {
			c1.Close()
			t.Fatalf("read direct TCP: %v", err)
		}
		c1.Close()
		if string(got) != "direct:hello" {
			t.Fatalf("got %q, want direct:hello", got)
		}

		// 3. TCP to excluded CIDR 198.51.100.200 must also go via DirectDial!
		ctx2, cancel2 := context.WithTimeout(context.Background(), 4*time.Second)
		c2, err := cliNet.dialTCP(ctx2, "198.51.100.200:80")
		cancel2()
		if err != nil {
			t.Fatalf("dialTCP excluded CIDR: %v", err)
		}
		_, _ = c2.Write([]byte("cidr"))
		got2 := make([]byte, len("direct:cidr"))
		if _, err := io.ReadFull(c2, got2); err != nil {
			c2.Close()
			t.Fatalf("read direct CIDR TCP: %v", err)
		}
		c2.Close()
		if string(got2) != "direct:cidr" {
			t.Fatalf("got %q, want direct:cidr", got2)
		}

		// 4. TCP to non-excluded 198.51.100.10:<tunnelTCPPort> must go through protoM tunnel!
		ctx3, cancel3 := context.WithTimeout(context.Background(), 4*time.Second)
		c3, err := cliNet.dialTCP(ctx3, netip.AddrPortFrom(netip.MustParseAddr("198.51.100.10"), tunnelTCPPort).String())
		cancel3()
		if err != nil {
			t.Fatalf("dialTCP tunneled: %v", err)
		}
		_, _ = c3.Write([]byte("vpn"))
		got3 := make([]byte, len("tunnel:vpn"))
		if _, err := io.ReadFull(c3, got3); err != nil {
			c3.Close()
			t.Fatalf("read tunneled TCP: %v", err)
		}
		c3.Close()
		if string(got3) != "tunnel:vpn" {
			t.Fatalf("got %q, want tunnel:vpn", got3)
		}

		// 5. Explicitly excluded DNS IP (198.51.100.53:53) must bypass hijack and open DirectUDP!
		u53, err := cliNet.dialUDP("198.51.100.53:53")
		if err != nil {
			t.Fatalf("dialUDP excluded DNS: %v", err)
		}
		_, _ = u53.Write(buildDNSQuery(0x5555, "local.lan", 1))
		deadline := time.Now().Add(2 * time.Second)
		for directUDPCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		u53.Close()
		if directUDPCount.Load() == 0 {
			t.Fatalf("expected excluded DNS IP 198.51.100.53:53 to use DirectUDP instead of hijack")
		}
		if directTCPCount.Load() != 2 {
			t.Fatalf("expected directTCPCount=2, got %d", directTCPCount.Load())
		}
		if stats := st.Stats(); stats.DirectTCP != 2 || stats.DirectUDP < 1 {
			t.Fatalf("unexpected direct stats: %+v", stats)
		}
	})

	t.Run("include_mode_domain_and_direct_fallback", func(t *testing.T) {
		matcher, err := NewSplitMatcher(SplitConfig{
			Mode:    SplitInclude,
			Domains: []string{"vpn.test"},
		})
		if err != nil {
			t.Fatalf("NewSplitMatcher include: %v", err)
		}

		// Build a rig with a custom rewrite dialer so 198.51.100.88 reaches tunnelTCPLn through protoM!
		cliEnd, tunEnd := newMemTunPair(1400)
		rig := newTestRig(t, 1, Config{
			DNSAddr:     netip.MustParseAddr("198.18.0.2"),
			UpstreamDNS: dnsSrvAddr,
		}, balance.Options{})
		defer rig.Close()
		// Start a second Stack directly on rig.bal with a rewriting dialer for 198.51.100.88 -> 127.0.0.1.
		var inclDirectUDP atomic.Int32
		rwDialer := &includeRewriteDialer{inner: rig.bal, rewriteFrom: "198.51.100.88", rewriteTo: "127.0.0.1"}
		st, err := New(tunEnd, rwDialer, Config{
			MTU:          1400,
			DNSAddr:      netip.MustParseAddr("198.18.0.2"),
			UpstreamDNS:  dnsSrvAddr,
			HijackDNS:    true,
			SplitMatcher: matcher,
			DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, directTCPAddr)
			},
			DirectUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
				inclDirectUDP.Add(1)
				return net.ListenUDP("udp4", nil)
			},
		})
		if err != nil {
			t.Fatalf("tunnel.New: %v", err)
		}
		defer st.Close()
		cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
		defer cliNet.Close()

		// 1. Resolve included domain vpn.test -> learns 198.51.100.88 as VPN target!
		uconn, err := cliNet.dialUDP("8.8.8.8:53")
		if err != nil {
			t.Fatalf("dialUDP 8.8.8.8:53: %v", err)
		}
		_, _ = uconn.Write(buildDNSQuery(0x6666, "vpn.test", 1))
		_ = uconn.SetReadDeadline(time.Now().Add(4 * time.Second))
		rbuf := make([]byte, 1024)
		if _, _, err := uconn.ReadFrom(rbuf); err != nil {
			uconn.Close()
			t.Fatalf("read DNS reply: %v", err)
		}
		uconn.Close()

		// 2. TCP to included vpn.test IP (198.51.100.88) must go THROUGH protoM tunnel!
		ctx1, cancel1 := context.WithTimeout(context.Background(), 4*time.Second)
		cVPN, err := cliNet.dialTCP(ctx1, netip.AddrPortFrom(netip.MustParseAddr("198.51.100.88"), tunnelTCPPort).String())
		cancel1()
		if err != nil {
			t.Fatalf("dialTCP included vpn.test IP: %v", err)
		}
		_, _ = cVPN.Write([]byte("inc"))
		gotVPN := make([]byte, len("tunnel:inc"))
		if _, err := io.ReadFull(cVPN, gotVPN); err != nil {
			cVPN.Close()
			t.Fatalf("read included TCP: %v", err)
		}
		cVPN.Close()
		if string(gotVPN) != "tunnel:inc" {
			t.Fatalf("got %q, want tunnel:inc", gotVPN)
		}

		// 3. TCP to non-included IP (198.51.100.99) must go DIRECT!
		ctx2, cancel2 := context.WithTimeout(context.Background(), 4*time.Second)
		cDir, err := cliNet.dialTCP(ctx2, "198.51.100.99:80")
		cancel2()
		if err != nil {
			t.Fatalf("dialTCP non-included IP: %v", err)
		}
		_, _ = cDir.Write([]byte("out"))
		gotDir := make([]byte, len("direct:out"))
		if _, err := io.ReadFull(cDir, gotDir); err != nil {
			cDir.Close()
			t.Fatalf("read non-included direct TCP: %v", err)
		}
		cDir.Close()
		if string(gotDir) != "direct:out" {
			t.Fatalf("got %q, want direct:out", gotDir)
		}

		// 4. UDP to non-included 198.51.100.99:<directUDPPort> must route via DirectUDP (never protoM tunnel)!
		uDir, err := cliNet.dialUDP(netip.AddrPortFrom(netip.MustParseAddr("198.51.100.99"), directUDPPort).String())
		if err != nil {
			t.Fatalf("dialUDP direct: %v", err)
		}
		_, _ = uDir.Write([]byte("uout"))
		deadline := time.Now().Add(2 * time.Second)
		for inclDirectUDP.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		uDir.Close()
		if inclDirectUDP.Load() == 0 {
			t.Fatalf("expected non-included UDP flow to open DirectUDP")
		}
		if stats := st.Stats(); stats.DirectTCP < 1 || stats.DirectUDP < 1 {
			t.Fatalf("expected DirectTCP>=1 and DirectUDP>=1, got %+v", stats)
		}
	})
}

type includeRewriteDialer struct {
	inner       Dialer
	rewriteFrom string
	rewriteTo   string
}

func (d *includeRewriteDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if a.Host == d.rewriteFrom {
		a.Host = d.rewriteTo
	}
	return d.inner.Open(a, first)
}

func (d *includeRewriteDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	return d.inner.DialUDP(recv)
}

func TestParseDNSResponse_EdgeCases(t *testing.T) {
	// Malformed / truncated / pointer loop packets must never panic.
	badInputs := [][]byte{
		nil,
		{},
		{0x01, 0x02},
		make([]byte, 12), // QR=0 (query, not response)
		// Pointer loop: QNAME points back to offset 12 (0xC0 0x0C).
		{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01},
		// Truncated label length.
		{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x3F, 'a'},
	}
	for i, b := range badInputs {
		if _, _, _, ok := routeinfo.ParseDNSResponse(b); ok {
			t.Fatalf("case %d: expected ok=false for malformed DNS packet", i)
		}
	}

	// Valid TCP sniffer split across chunks.
	q := buildDNSQuery(0x7777, "chunked.test", 1)
	resp := buildDNSResponse(q, false)
	var framed []byte
	framed = append(framed, byte(len(resp)>>8), byte(len(resp)))
	framed = append(framed, resp...)

	var mu sync.Mutex
	var gotName string
	var gotIPs []netip.Addr
	sn := routeinfo.DNSStream{
		OnMsg: func(msg []byte) {
			name, ips, _, ok := routeinfo.ParseDNSResponse(msg)
			if ok {
				mu.Lock()
				gotName = name
				gotIPs = ips
				mu.Unlock()
			}
		},
	}
	sn.Feed(framed[:5])
	sn.Feed(framed[5:17])
	sn.Feed(framed[17:])
	if gotName != "chunked.test" || len(gotIPs) != 1 || gotIPs[0] != netip.MustParseAddr("203.0.113.42") {
		t.Fatalf("sniffer parsed name=%q ips=%v", gotName, gotIPs)
	}
}

func TestTunnel_SplitTunnelSingleIPExcludeAndDirectDNSSniffing(t *testing.T) {
	directTCPLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen direct TCP: %v", err)
	}
	defer directTCPLn.Close()
	go func() {
		for {
			c, err := directTCPLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 256)
				n, rerr := cn.Read(buf)
				if rerr != nil {
					return
				}
				_, _ = cn.Write(append([]byte("direct:"), buf[:n]...))
			}(c)
		}
	}()
	directTCPAddr := directTCPLn.Addr().String()

	// Local direct DNS responder for bypassed corporate DNS queries.
	directDNSAddr := startCustomDNSServer(t, map[string][4]byte{
		"corp.internal": {198, 51, 100, 144},
	})

	matcher, err := NewSplitMatcher(SplitConfig{
		Mode:    SplitExclude,
		Domains: []string{"corp.internal"},
		CIDRs:   []string{"198.51.100.222", "198.51.100.53/32"}, // single IP without /32 + direct DNS host
	})
	if err != nil {
		t.Fatalf("NewSplitMatcher: %v", err)
	}

	rig := newTestRig(t, 1, Config{
		DNSAddr:     netip.MustParseAddr("198.18.0.2"),
		UpstreamDNS: directDNSAddr,
	}, balance.Options{})
	defer rig.Close()

	var dialedAddrs []string
	var mu sync.Mutex
	cliEnd, tunEnd := newMemTunPair(1400)
	st, err := New(tunEnd, rig.bal, Config{
		MTU:          1400,
		DNSAddr:      netip.MustParseAddr("198.18.0.2"),
		UpstreamDNS:  directDNSAddr,
		HijackDNS:    true,
		SplitMatcher: matcher,
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialedAddrs = append(dialedAddrs, addr)
			mu.Unlock()
			if addr == "198.51.100.53:53" {
				return (&net.Dialer{}).DialContext(ctx, network, directDNSAddr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, directTCPAddr)
		},
		DirectUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
			return net.ListenUDP("udp4", nil)
		},
	})
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	defer st.Close()

	cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
	defer cliNet.Close()

	// 1. Single IP excluded without /32 suffix (198.51.100.222) routes directly via DirectDial.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 4*time.Second)
	c1, err := cliNet.dialTCP(ctx1, "198.51.100.222:443")
	cancel1()
	if err != nil {
		t.Fatalf("dialTCP single excluded IP: %v", err)
	}
	_, _ = c1.Write([]byte("ip"))
	got1 := make([]byte, len("direct:ip"))
	if _, err := io.ReadFull(c1, got1); err != nil {
		c1.Close()
		t.Fatalf("read direct single IP: %v", err)
	}
	c1.Close()
	if string(got1) != "direct:ip" {
		t.Fatalf("got %q, want direct:ip", got1)
	}

	// 2. Direct TCP DNS query to excluded DNS server 198.51.100.53:53 (forwarded via DirectDial
	//    to directDNSAddr) must STILL sniff the reply and populate SplitMatcher.RecordDNS!
	ctxDNS, cancelDNS := context.WithTimeout(context.Background(), 4*time.Second)
	cDNS, err := cliNet.dialTCP(ctxDNS, "198.51.100.53:53")
	cancelDNS()
	if err != nil {
		t.Fatalf("dialTCP direct DNS: %v", err)
	}
	q := buildDNSQuery(0x8888, "corp.internal", 1)
	var lp [2]byte
	binary.BigEndian.PutUint16(lp[:], uint16(len(q)))
	if _, err := cDNS.Write(append(lp[:], q...)); err != nil {
		cDNS.Close()
		t.Fatalf("write direct TCP DNS: %v", err)
	}
	var rl [2]byte
	if _, err := io.ReadFull(cDNS, rl[:]); err != nil {
		cDNS.Close()
		t.Fatalf("read direct TCP DNS len: %v", err)
	}
	body := make([]byte, int(binary.BigEndian.Uint16(rl[:])))
	if _, err := io.ReadFull(cDNS, body); err != nil {
		cDNS.Close()
		t.Fatalf("read direct TCP DNS body: %v", err)
	}
	cDNS.Close()

	// 3. Subsequent TCP connection to DNS-learned IP 198.51.100.144 must route via DirectDial!
	ctx2, cancel2 := context.WithTimeout(context.Background(), 4*time.Second)
	c2, err := cliNet.dialTCP(ctx2, "198.51.100.144:80")
	cancel2()
	if err != nil {
		t.Fatalf("dialTCP corp.internal learned IP: %v", err)
	}
	_, _ = c2.Write([]byte("corp"))
	got2 := make([]byte, len("direct:corp"))
	if _, err := io.ReadFull(c2, got2); err != nil {
		c2.Close()
		t.Fatalf("read direct corp TCP: %v", err)
	}
	c2.Close()
	if string(got2) != "direct:corp" {
		t.Fatalf("got %q, want direct:corp", got2)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(dialedAddrs) < 3 {
		t.Fatalf("expected >=3 direct dials (single IP, direct DNS, learned IP), got %v", dialedAddrs)
	}
}
