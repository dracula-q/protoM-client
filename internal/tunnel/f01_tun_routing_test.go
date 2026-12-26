package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	routeinfo "github.com/dracula-q/protoM/apis/routing"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

type threeExitRig struct {
	user       testkit.User
	secret     [32]byte
	epoch      string
	warsaw     *testkit.Server
	amsterdam  *testkit.Server
	helsinki   *testkit.Server
	serverByNm map[string]*testkit.Server
}

func newThreeExitRig(t *testing.T) *threeExitRig {
	t.Helper()
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])
	epoch := "f01-tun-epoch"

	startSrv := func(name string) *testkit.Server {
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

	w := startSrv("Warsaw")
	a := startSrv("Amsterdam")
	h := startSrv("Helsinki")
	return &threeExitRig{
		user:      user,
		secret:    secret,
		epoch:     epoch,
		warsaw:    w,
		amsterdam: a,
		helsinki:  h,
		serverByNm: map[string]*testkit.Server{
			"Warsaw":    w,
			"Amsterdam": a,
			"Helsinki":  h,
		},
	}
}

func (r *threeExitRig) link(name string) string {
	srv := r.serverByNm[name]
	return fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=%s#%s",
		r.user.ID[:], r.user.PSK[:], srv.Addr().String(), r.secret[:], r.epoch, name)
}

func (r *threeExitRig) links() []string {
	return []string{r.link("Warsaw"), r.link("Amsterdam"), r.link("Helsinki")}
}

type exitMetricDelta struct {
	tcpBytes   map[string]int64
	udpPackets map[string]int64
}

func (r *threeExitRig) waitIdle() {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		idle := true
		for _, srv := range r.serverByNm {
			if srv.MetricsSnapshot().ActiveStreams != 0 {
				idle = false
				break
			}
		}
		if idle {
			// Let any final FIN/CREDIT frame finish accounting on the server.
			time.Sleep(25 * time.Millisecond)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (r *threeExitRig) snapshotMetrics() (map[string]int64, map[string]int64) {
	r.waitIdle()
	tcp := make(map[string]int64, 3)
	udp := make(map[string]int64, 3)
	for name, srv := range r.serverByNm {
		m := srv.MetricsSnapshot()
		tcp[name] = m.BytesTX + m.BytesRX
		udp[name] = m.UDPPacketsTX + m.UDPPacketsRX
	}
	return tcp, udp
}

func (r *threeExitRig) diffMetrics(beforeTCP, beforeUDP map[string]int64) exitMetricDelta {
	afterTCP, afterUDP := r.snapshotMetrics()
	d := exitMetricDelta{
		tcpBytes:   make(map[string]int64, 3),
		udpPackets: make(map[string]int64, 3),
	}
	for name := range r.serverByNm {
		d.tcpBytes[name] = afterTCP[name] - beforeTCP[name]
		d.udpPackets[name] = afterUDP[name] - beforeUDP[name]
	}
	return d
}

// buildDNSQuery constructs a standard A (qtype=1) or AAAA (qtype=28) DNS query.
func buildF01DNSQuery(txid uint16, domain string, qtype uint16) []byte {
	var b []byte
	b = binary.BigEndian.AppendUint16(b, txid)
	b = binary.BigEndian.AppendUint16(b, 0x0100) // RD=1
	b = binary.BigEndian.AppendUint16(b, 1)      // QDCOUNT=1
	b = binary.BigEndian.AppendUint16(b, 0)      // ANCOUNT=0
	b = binary.BigEndian.AppendUint16(b, 0)      // NSCOUNT=0
	b = binary.BigEndian.AppendUint16(b, 0)      // ARCOUNT=0
	for _, lbl := range strings.Split(strings.TrimSuffix(domain, "."), ".") {
		b = append(b, byte(len(lbl)))
		b = append(b, lbl...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, qtype)
	b = binary.BigEndian.AppendUint16(b, 1) // IN
	return b
}

// startControlledDNS starts a local UDP+TCP DNS responder mapping domain+qtype -> IP + TTL.
func startControlledDNS(t *testing.T, records func(qname string, qtype uint16) ([]netip.Addr, uint32)) string {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen controlled DNS UDP: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })

	buildResp := func(req []byte) []byte {
		q, qend, ok := routeinfo.ParseQuestion(req, false)
		if !ok {
			return nil
		}
		ips, ttl := records(q.Name, q.Type)
		resp := make([]byte, 0, qend+len(ips)*32)
		resp = append(resp, req[:2]...)
		resp = binary.BigEndian.AppendUint16(resp, 0x8180) // QR=1, RD=1, RA=1, NOERROR
		resp = binary.BigEndian.AppendUint16(resp, 1)      // QDCOUNT
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(ips)))
		resp = binary.BigEndian.AppendUint16(resp, 0)
		resp = binary.BigEndian.AppendUint16(resp, 0)
		resp = append(resp, req[12:qend]...)
		for _, ip := range ips {
			resp = binary.BigEndian.AppendUint16(resp, 0xC00C) // pointer to qname
			if ip.Is4() {
				resp = binary.BigEndian.AppendUint16(resp, 1) // A
				resp = binary.BigEndian.AppendUint16(resp, 1) // IN
				resp = binary.BigEndian.AppendUint32(resp, ttl)
				resp = binary.BigEndian.AppendUint16(resp, 4)
				a4 := ip.As4()
				resp = append(resp, a4[:]...)
			} else {
				resp = binary.BigEndian.AppendUint16(resp, 28) // AAAA
				resp = binary.BigEndian.AppendUint16(resp, 1)  // IN
				resp = binary.BigEndian.AppendUint32(resp, ttl)
				resp = binary.BigEndian.AppendUint16(resp, 16)
				a16 := ip.As16()
				resp = append(resp, a16[:]...)
			}
		}
		return resp
	}

	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, rerr := pc.ReadFromUDP(buf)
			if rerr != nil {
				return
			}
			if resp := buildResp(buf[:n]); len(resp) > 0 {
				_, _ = pc.WriteToUDP(resp, from)
			}
		}
	}()
	return pc.LocalAddr().String()
}

// multiIPRewriteDialer maps multiple TEST-NET virtual IPs <-> 127.0.0.1 while
// recording the exact wire destinations received from the TUN stack.
type multiIPRewriteDialer struct {
	inner     Dialer
	virtualIP map[string]bool
	mu        sync.Mutex
	wireSeen  []mux.Addr
}

func (d *multiIPRewriteDialer) rewriteOut(a mux.Addr) mux.Addr {
	d.mu.Lock()
	d.wireSeen = append(d.wireSeen, a)
	d.mu.Unlock()
	if d.virtualIP[a.Host] {
		a.Host = "127.0.0.1"
	}
	return a
}

func (d *multiIPRewriteDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	return d.inner.Open(d.rewriteOut(a), first)
}

func (d *multiIPRewriteDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	return d.inner.DialUDP(recv)
}

type f01EngineTunHook struct {
	t           *testing.T
	ipv6Policy  IPv6Policy
	dnsAddr     netip.Addr
	upstreamDNS string
	virtualIPs  map[string]bool
	portToVirt  map[uint16]string
	directDial  func(ctx context.Context, network, addr string) (net.Conn, error)
	directUDP   func(ctx context.Context, network, addr string) (*net.UDPConn, error)

	mu          sync.Mutex
	startCalls  int
	stack       *Stack
	cliNet      *clientNetstack
	wireTCPSeen []mux.Addr
	routeErrors []error
}

func (h *f01EngineTunHook) Start(ctx context.Context, req core.TunStartRequest) (core.TunSession, error) {
	if err := ValidateTunnelPolicyWithOptions(req.Config, req.Servers, TunnelPolicyOptions{
		Router:           req.Router,
		SplitTunnel:      req.SplitTunnel,
		DisableDNSHijack: !req.HijackDNS,
	}); err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.startCalls++
	h.mu.Unlock()

	cliEnd, tunEnd := newMemTunPair(1400)
	rw := &multiIPRewriteDialer{inner: req.Balancer, virtualIP: h.virtualIPs}

	wrapOpenServer := func(serverName string, a mux.Addr, first []byte) (*mux.Stream, string, error) {
		h.mu.Lock()
		h.wireTCPSeen = append(h.wireTCPSeen, a)
		h.mu.Unlock()
		if h.virtualIPs[a.Host] {
			a.Host = "127.0.0.1"
		}
		return req.OpenServer(serverName, a, first)
	}
	wrapOpenBalanced := func(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error) {
		h.mu.Lock()
		h.wireTCPSeen = append(h.wireTCPSeen, wireDst)
		h.mu.Unlock()
		if h.virtualIPs[wireDst.Host] {
			wireDst.Host = "127.0.0.1"
		}
		return req.OpenBalanced(wireDst, routingHost, first)
	}
	wrapUDPRecv := func(recv func(src mux.Addr, payload []byte)) func(src mux.Addr, payload []byte) {
		return func(src mux.Addr, payload []byte) {
			if src.Host == "127.0.0.1" {
				if virt, ok := h.portToVirt[src.Port]; ok {
					src.Host = virt
				}
			}
			recv(src, payload)
		}
	}
	wrapDialUDPServer := func(serverName string, recv func(src mux.Addr, payload []byte)) (balance.Datagrams, string, error) {
		dg, name, err := req.DialUDPServer(serverName, wrapUDPRecv(recv))
		if err != nil {
			return nil, "", err
		}
		return &multiRewriteUDPDatagrams{inner: dg, virtualIPs: h.virtualIPs}, name, nil
	}
	wrapDialUDPBalanced := func(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
		dg, err := req.DialUDPBalanced(wrapUDPRecv(recv))
		if err != nil {
			return nil, err
		}
		return &multiRewriteAttributedDatagrams{
			AttributedDatagrams: dg.(core.AttributedDatagrams),
			virtualIPs:          h.virtualIPs,
			portToVirt:          h.portToVirt,
		}, nil
	}

	st, err := New(tunEnd, rw, Config{
		MTU:                 1400,
		BlockQUIC:           req.Config.QUICBlocked(),
		IPv6Policy:          h.ipv6Policy,
		DNSAddr:             h.dnsAddr,
		UpstreamDNS:         h.upstreamDNS,
		HijackDNS:           req.HijackDNS,
		DisableDNSHijack:    !req.HijackDNS,
		SniffDomain:         true,
		SniffTimeout:        250 * time.Millisecond,
		SplitMatcher:        req.SplitMatcher,
		Router:              req.Router,
		Connections:         req.Connections,
		OpenServer:          wrapOpenServer,
		OpenBalanced:        wrapOpenBalanced,
		DialUDPServer:       wrapDialUDPServer,
		DialUDPBalanced:     wrapDialUDPBalanced,
		ResolveStreamServer: req.ResolveStreamServer,
		DirectDial:          h.directDial,
		DirectUDP:           h.directUDP,
		OnRouteError: func(rerr error) {
			h.mu.Lock()
			h.routeErrors = append(h.routeErrors, rerr)
			h.mu.Unlock()
			if req.OnServerErr != nil {
				req.OnServerErr(rerr)
			}
		},
		OnFatal: req.OnFatal,
	})
	if err != nil {
		_ = cliEnd.Close()
		_ = tunEnd.Close()
		return nil, err
	}

	cliNet := newClientNetstack(
		h.t,
		cliEnd,
		netip.MustParsePrefix("198.18.0.1/24"),
		netip.MustParsePrefix("fd00:198:18::1/64"),
	)
	h.mu.Lock()
	h.stack = st
	h.cliNet = cliNet
	h.mu.Unlock()

	return &f01TunSession{st: st, cliNet: cliNet}, nil
}

type f01TunSession struct {
	st     *Stack
	cliNet *clientNetstack
}

func (s *f01TunSession) ResetDNSCache() { s.st.ResetDNSCache() }

func (s *f01TunSession) Close() error {
	s.cliNet.Close()
	return s.st.Close()
}

type multiRewriteUDPDatagrams struct {
	inner      balance.Datagrams
	virtualIPs map[string]bool
}

func (m *multiRewriteUDPDatagrams) Send(dst mux.Addr, payload []byte) error {
	if m.virtualIPs[dst.Host] {
		dst.Host = "127.0.0.1"
	}
	return m.inner.Send(dst, payload)
}
func (m *multiRewriteUDPDatagrams) Close() error          { return m.inner.Close() }
func (m *multiRewriteUDPDatagrams) Lost() <-chan struct{} { return m.inner.Lost() }

type multiRewriteAttributedDatagrams struct {
	core.AttributedDatagrams
	virtualIPs map[string]bool
	portToVirt map[uint16]string
}

func (m *multiRewriteAttributedDatagrams) rewriteDst(dst mux.Addr) mux.Addr {
	if m.virtualIPs[dst.Host] {
		dst.Host = "127.0.0.1"
	}
	return dst
}

func (m *multiRewriteAttributedDatagrams) unrewriteDst(dst mux.Addr) mux.Addr {
	if dst.Host == "127.0.0.1" {
		if virt, ok := m.portToVirt[dst.Port]; ok {
			dst.Host = virt
		}
	}
	return dst
}

func (m *multiRewriteAttributedDatagrams) Send(dst mux.Addr, payload []byte) error {
	return m.AttributedDatagrams.Send(m.rewriteDst(dst), payload)
}

func (m *multiRewriteAttributedDatagrams) SendWithRouteHost(wireDst mux.Addr, routeHost string, payload []byte) error {
	return m.AttributedDatagrams.SendWithRouteHost(m.rewriteDst(wireDst), routeHost, payload)
}

func (m *multiRewriteAttributedDatagrams) ServerForDest(wireDst mux.Addr) string {
	return m.AttributedDatagrams.ServerForDest(m.rewriteDst(wireDst))
}

func (m *multiRewriteAttributedDatagrams) OnRouteChange(fn func(wireDst mux.Addr, serverName string)) {
	m.AttributedDatagrams.OnRouteChange(func(wireDst mux.Addr, serverName string) {
		fn(m.unrewriteDst(wireDst), serverName)
	})
}

func (m *multiRewriteAttributedDatagrams) ReleaseDest(wireDst mux.Addr) {
	m.AttributedDatagrams.ReleaseDest(m.rewriteDst(wireDst))
}

// startCountingTCPEcho starts a local TCP echo server that also counts total
// accepted connections and received bytes per connection (to prove zero
// duplicate first-byte sends!).
func startCountingTCPEcho(t *testing.T) (port uint16, conns *atomic.Int32, bytesSeen *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen counting TCP echo: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var c atomic.Int32
	var b atomic.Int64
	go func() {
		for {
			cn, err := ln.Accept()
			if err != nil {
				return
			}
			c.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 8192)
				for {
					n, rerr := conn.Read(buf)
					if n > 0 {
						b.Add(int64(n))
						_, _ = conn.Write(buf[:n])
					}
					if rerr != nil {
						return
					}
				}
			}(cn)
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port), &c, &b
}

func startLocalUDPEcho(t *testing.T) uint16 {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen local UDP echo: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteToUDP(buf[:n], from)
		}
	}()
	return uint16(pc.LocalAddr().(*net.UDPAddr).Port)
}

func sendDNSOverTUN(t *testing.T, cliNet *clientNetstack, dnsIP string, txid uint16, domain string, qtype uint16) {
	t.Helper()
	uc, err := cliNet.dialUDP(dnsIP + ":53")
	if err != nil {
		t.Fatalf("dialUDP DNS: %v", err)
	}
	defer uc.Close()
	if _, err := uc.Write(buildF01DNSQuery(txid, domain, qtype)); err != nil {
		t.Fatalf("write DNS query %s: %v", domain, err)
	}
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1024)
	n, err := uc.Read(buf)
	if err != nil || n < 12 {
		t.Fatalf("read DNS reply %s: n=%d err=%v", domain, n, err)
	}
}

func tcpRoundTripTUN(t *testing.T, cliNet *clientNetstack, addr string, payload []byte) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c, err := cliNet.dialTCP(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if _, err := c.Write(payload); err != nil {
		return nil, err
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got := make([]byte, len(payload))
	_, err = io.ReadFull(c, got)
	return got, err
}

func udpRoundTripTUN(t *testing.T, cliNet *clientNetstack, addr string, payload []byte) ([]byte, error) {
	t.Helper()
	uc, err := cliNet.dialUDP(addr)
	if err != nil {
		return nil, err
	}
	defer uc.Close()
	if _, err := uc.Write(payload); err != nil {
		return nil, err
	}
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 4096)
	n, err := uc.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// TestF01_TUN_HomeProfile_ThreeExits_TCP_UDP_SNI_HTTP_SharedIP_Outage verifies
// the complete F01 "Home" profile (single, Warsaw first, failover=false) across
// 3 real protoM exit servers (Warsaw, Amsterdam, Helsinki) over TUN mode.
func TestF01_TUN_HomeProfile_ThreeExits_TCP_UDP_SNI_HTTP_SharedIP_Outage(t *testing.T) {
	rig := newThreeExitRig(t)

	tcpPort, tcpConns, tcpBytes := startCountingTCPEcho(t)
	udpPortTwitch := startLocalUDPEcho(t)
	udpPortGoogle := startLocalUDPEcho(t)
	udpPortOther := startLocalUDPEcho(t)
	udpPortShared := startLocalUDPEcho(t)

	const (
		ipTwitch    = "198.51.100.11"
		ipGoogle    = "198.51.100.12"
		ipOther     = "198.51.100.13"
		ipExactOnly = "198.51.100.14"
		ipShared    = "198.51.100.77"
		ipRawPinned = "198.51.100.88"
		ipShortTTL  = "198.51.100.99"
	)

	var shortTTLSec atomic.Uint32
	shortTTLSec.Store(1)

	dnsUpstream := startControlledDNS(t, func(qname string, qtype uint16) ([]netip.Addr, uint32) {
		switch qname {
		case "twitch.tv", "clips.twitch.tv":
			if qtype == 1 {
				return []netip.Addr{netip.MustParseAddr(ipTwitch)}, 120
			}
			return []netip.Addr{netip.MustParseAddr("2001:db8:1::11")}, 120
		case "google.com", "mail.google.com":
			if qtype == 1 {
				return []netip.Addr{netip.MustParseAddr(ipGoogle)}, 120
			}
			return []netip.Addr{netip.MustParseAddr("2001:db8:1::12")}, 120
		case "other.example":
			return []netip.Addr{netip.MustParseAddr(ipOther)}, 120
		case "exactonly.test", "sub.exactonly.test":
			return []netip.Addr{netip.MustParseAddr(ipExactOnly)}, 120
		case "shared-twitch.twitch.tv", "shared-google.google.com":
			return []netip.Addr{netip.MustParseAddr(ipShared)}, 120
		case "ephemeral.twitch.tv":
			return []netip.Addr{netip.MustParseAddr(ipShortTTL)}, shortTTLSec.Load()
		}
		return nil, 60
	})

	virtualIPs := map[string]bool{
		ipTwitch: true, ipGoogle: true, ipOther: true,
		ipExactOnly: true, ipShared: true, ipRawPinned: true, ipShortTTL: true,
	}
	portToVirt := map[uint16]string{
		udpPortTwitch: ipTwitch,
		udpPortGoogle: ipGoogle,
		udpPortOther:  ipOther,
		udpPortShared: ipShared,
	}

	var directCalls atomic.Int32
	hook := &f01EngineTunHook{
		t:           t,
		ipv6Policy:  IPv6Block,
		dnsAddr:     netip.MustParseAddr("198.18.0.2"),
		upstreamDNS: dnsUpstream,
		virtualIPs:  virtualIPs,
		portToVirt:  portToVirt,
		directDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			directCalls.Add(1)
			return nil, errors.New("unexpected direct dial")
		},
		directUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
			directCalls.Add(1)
			return nil, errors.New("unexpected direct udp")
		},
	}

	failoverFalse := false
	cfg := &config.Client{
		Links: rig.links(),
		Balance: config.Balance{
			Mode:     "single",
			Failover: &failoverFalse,
		},
	}
	routing := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-twitch", Name: "Twitch -> Amsterdam", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam"), Strict: true},
			{ID: "r-google", Name: "Google -> Helsinki", DomainSuffixes: []string{"google.com"}, Action: core.ServerAction("Helsinki"), Strict: true},
			{ID: "r-exact", Name: "Exact Only -> Amsterdam", Domains: []string{"exactonly.test"}, Action: core.ServerAction("Amsterdam"), Strict: true},
			{ID: "r-raw-ip", Name: "Raw IP -> Helsinki", CIDRs: []string{ipRawPinned + "/32"}, Action: core.ServerAction("Helsinki"), Strict: true},
		},
		DefaultAction: core.RouteActionProxy,
		Outbound: core.OutboundPolicy{
			Mode:        "single",
			ServerOrder: []string{"Warsaw", "Amsterdam", "Helsinki"},
			Failover:    &failoverFalse,
		},
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:               core.ModeTUN,
		ProfileName:        "Home",
		Config:             cfg,
		Routing:            routing,
		SkipLocalListeners: true,
		TunHook:            hook,
	}); err != nil {
		t.Fatalf("Engine.Start(Home TUN) failed: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	cliNet := hook.cliNet

	// 1. DNS A & AAAA queries through hijacked TUN DNS populate DNS cache cleanly.
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x1001, "clips.twitch.tv", 1)
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x1002, "clips.twitch.tv", 28) // AAAA
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x1003, "mail.google.com", 1)
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x1004, "other.example", 1)
	if dom, ok := hook.stack.DNSCacheLookup(netip.MustParseAddr("2001:db8:1::11")); !ok || dom != "clips.twitch.tv" {
		t.Fatalf("AAAA DNS record not cached: got (%q, %t)", dom, ok)
	}

	// 2. TCP TLS SNI clips.twitch.tv -> Amsterdam (server-side verified!).
	bTCP, bUDP := rig.snapshotMetrics()
	helloTwitch := captureClientHello(t, "clips.twitch.tv")
	got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, tcpPort), helloTwitch)
	if err != nil || !bytes.Equal(got, helloTwitch) {
		t.Fatalf("clips.twitch.tv TCP failed: err=%v len=%d/%d", err, len(got), len(helloTwitch))
	}
	d := rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 || d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Helsinki"] != 0 {
		t.Fatalf("clips.twitch.tv TCP hit wrong exit: %+v", d.tcpBytes)
	}

	// 3. TCP HTTP Host mail.google.com -> Helsinki + ZERO duplicate first-byte sends!
	connsBefore := tcpConns.Load()
	bytesBefore := tcpBytes.Load()
	bTCP, bUDP = rig.snapshotMetrics()
	httpGoogle := []byte("POST /submit HTTP/1.1\r\nHost: mail.google.com\r\nContent-Length: 4\r\n\r\nDATA")
	got, err = tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipGoogle, tcpPort), httpGoogle)
	if err != nil || !bytes.Equal(got, httpGoogle) {
		t.Fatalf("mail.google.com HTTP failed: err=%v got=%q", err, string(got))
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Helsinki"] <= 0 || d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Amsterdam"] != 0 {
		t.Fatalf("mail.google.com HTTP hit wrong exit: %+v", d.tcpBytes)
	}
	if tcpConns.Load()-connsBefore != 1 || tcpBytes.Load()-bytesBefore != int64(len(httpGoogle)) {
		t.Fatalf("duplicate first-byte send detected! conns=%d bytes=%d/%d",
			tcpConns.Load()-connsBefore, tcpBytes.Load()-bytesBefore, len(httpGoogle))
	}

	// 4. Exact vs Suffix distinction:
	//    exactonly.test -> Amsterdam; sub.exactonly.test -> Warsaw (NOT Amsterdam!).
	bTCP, bUDP = rig.snapshotMetrics()
	helloExact := captureClientHello(t, "exactonly.test")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipExactOnly, tcpPort), helloExact); err != nil || !bytes.Equal(got, helloExact) {
		t.Fatalf("exactonly.test failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 || d.tcpBytes["Warsaw"] != 0 {
		t.Fatalf("exactonly.test hit wrong exit: %+v", d.tcpBytes)
	}
	bTCP, bUDP = rig.snapshotMetrics()
	helloSub := captureClientHello(t, "sub.exactonly.test")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipExactOnly, tcpPort), helloSub); err != nil || !bytes.Equal(got, helloSub) {
		t.Fatalf("sub.exactonly.test failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] <= 0 || d.tcpBytes["Amsterdam"] != 0 {
		t.Fatalf("exact rule collapsed into suffix! sub.exactonly.test hit %+v (want Warsaw only)", d.tcpBytes)
	}

	// 5. Raw IP literal rule (198.51.100.88 -> Helsinki) & other traffic (198.51.100.13 -> Warsaw).
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipRawPinned, tcpPort), []byte("raw-ip-hel")); err != nil || string(got) != "raw-ip-hel" {
		t.Fatalf("raw IP pin TCP failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Helsinki"] <= 0 || d.tcpBytes["Warsaw"] != 0 {
		t.Fatalf("raw IP pin hit wrong exit: %+v", d.tcpBytes)
	}
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipOther, tcpPort), []byte("default-waw")); err != nil || string(got) != "default-waw" {
		t.Fatalf("default other.example TCP failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] <= 0 || d.tcpBytes["Amsterdam"] != 0 || d.tcpBytes["Helsinki"] != 0 {
		t.Fatalf("default Home traffic hit wrong exit: %+v", d.tcpBytes)
	}

	// 6. UDP routing via DNS cache: clips.twitch.tv -> Amsterdam, mail.google.com -> Helsinki, other -> Warsaw.
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := udpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, udpPortTwitch), []byte("udp-twitch")); err != nil || string(got) != "udp-twitch" {
		t.Fatalf("UDP twitch failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.udpPackets["Amsterdam"] <= 0 || d.udpPackets["Helsinki"] != 0 || d.udpPackets["Warsaw"] != 0 {
		t.Fatalf("UDP twitch hit wrong exit: %+v", d.udpPackets)
	}
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := udpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipGoogle, udpPortGoogle), []byte("udp-google")); err != nil || string(got) != "udp-google" {
		t.Fatalf("UDP google failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.udpPackets["Helsinki"] <= 0 || d.udpPackets["Amsterdam"] != 0 || d.udpPackets["Warsaw"] != 0 {
		t.Fatalf("UDP google hit wrong exit: %+v", d.udpPackets)
	}
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := udpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipOther, udpPortOther), []byte("udp-other")); err != nil || string(got) != "udp-other" {
		t.Fatalf("UDP other failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.udpPackets["Warsaw"] <= 0 || d.udpPackets["Amsterdam"] != 0 || d.udpPackets["Helsinki"] != 0 {
		t.Fatalf("UDP other hit wrong exit: %+v", d.udpPackets)
	}

	// 7. Shared IP of two pinned sites (shared-twitch.twitch.tv -> Amsterdam, shared-google.google.com -> Helsinki):
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x2001, "shared-twitch.twitch.tv", 1)
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x2002, "shared-google.google.com", 1)

	// 7a. TLS SNI disambiguates shared IP -> Amsterdam!
	bTCP, bUDP = rig.snapshotMetrics()
	helloSharedT := captureClientHello(t, "shared-twitch.twitch.tv")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShared, tcpPort), helloSharedT); err != nil || !bytes.Equal(got, helloSharedT) {
		t.Fatalf("shared IP TLS SNI twitch failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 || d.tcpBytes["Helsinki"] != 0 || d.tcpBytes["Warsaw"] != 0 {
		t.Fatalf("shared IP TLS SNI twitch hit wrong exit: %+v", d.tcpBytes)
	}

	// 7b. HTTP Host disambiguates shared IP -> Helsinki!
	bTCP, bUDP = rig.snapshotMetrics()
	httpSharedG := []byte("GET /shared HTTP/1.1\r\nHost: shared-google.google.com\r\n\r\n")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShared, tcpPort), httpSharedG); err != nil || !bytes.Equal(got, httpSharedG) {
		t.Fatalf("shared IP HTTP Host google failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Helsinki"] <= 0 || d.tcpBytes["Amsterdam"] != 0 || d.tcpBytes["Warsaw"] != 0 {
		t.Fatalf("shared IP HTTP Host google hit wrong exit: %+v", d.tcpBytes)
	}

	// 7c. Opaque TCP (no SNI/Host) & UDP to shared IP MUST FAIL CLOSED with conflict reason (NO random exit, NO direct leak, NO random domain!).
	blockedBefore := hook.stack.Stats().BlockedRules
	bTCP, bUDP = rig.snapshotMetrics()
	if _, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShared, tcpPort), []byte("opaque-no-sni-protocol")); err == nil {
		t.Fatal("opaque TCP to conflicting shared IP unexpectedly succeeded")
	}
	if _, err := udpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShared, udpPortShared), []byte("udp-shared-conflict")); err == nil {
		t.Fatal("UDP to conflicting shared IP unexpectedly succeeded")
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Amsterdam"] != 0 || d.tcpBytes["Helsinki"] != 0 ||
		d.udpPackets["Warsaw"] != 0 || d.udpPackets["Amsterdam"] != 0 || d.udpPackets["Helsinki"] != 0 {
		t.Fatalf("conflicting shared IP leaked traffic to an exit: tcp=%+v udp=%+v", d.tcpBytes, d.udpPackets)
	}
	if hook.stack.Stats().BlockedRules < blockedBefore+2 {
		t.Fatalf("expected >= 2 blocked rules for conflicting shared IP (TCP+UDP), got %d -> %d", blockedBefore, hook.stack.Stats().BlockedRules)
	}
	var sawConflictRec bool
	for _, rec := range eng.Connections() {
		if rec.DestIP == ipShared && rec.Outbound == "block" && rec.Reason == "conflict:shared_ip_pin" && rec.Destination == ipShared {
			sawConflictRec = true
		}
	}
	if !sawConflictRec {
		t.Fatalf("expected conflict:shared_ip_pin ConnectionRecord with IP destination (no random domain guess), got %+v", eng.Connections())
	}

	// 8. DNS TTL expiry: after 1s TTL expires, ephemeral.twitch.tv IP falls back to Warsaw (no stale domain!).
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x3001, "ephemeral.twitch.tv", 1)
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShortTTL, tcpPort), []byte("before-ttl")); err != nil || string(got) != "before-ttl" {
		t.Fatalf("before-TTL TCP failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 {
		t.Fatalf("before-TTL ephemeral.twitch.tv should hit Amsterdam, got %+v", d.tcpBytes)
	}
	time.Sleep(1200 * time.Millisecond)
	bTCP, bUDP = rig.snapshotMetrics()
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipShortTTL, tcpPort), []byte("after-ttl")); err != nil || string(got) != "after-ttl" {
		t.Fatalf("after-TTL TCP failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] <= 0 || d.tcpBytes["Amsterdam"] != 0 {
		t.Fatalf("after-TTL expired IP should fall through to Warsaw (not stale Amsterdam), got %+v", d.tcpBytes)
	}

	// 9. Wire destination IP was preserved (198.51.100.x, never mutated before exit rewrite).
	hook.mu.Lock()
	sawOrigWire := false
	for _, wa := range hook.wireTCPSeen {
		if wa.Host == ipTwitch && wa.Port == tcpPort {
			sawOrigWire = true
			break
		}
	}
	hook.mu.Unlock()
	if !sawOrigWire {
		t.Fatalf("original wire destination %s:%d not preserved", ipTwitch, tcpPort)
	}

	// 10. Strict IPv6Block zero-leak even when domain rules are active.
	v6Ctx, v6Cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if c6, err := cliNet.dialTCP(v6Ctx, "[2001:db8:1::11]:443"); err == nil {
		_ = c6.Close()
		v6Cancel()
		t.Fatal("IPv6 TCP leaked under IPv6Block")
	}
	v6Cancel()
	if hook.stack.Stats().BlockedIPv6 == 0 {
		t.Fatal("expected BlockedIPv6 > 0")
	}

	// 11. Pinned server (Amsterdam) outage -> explicit ErrPinnedServerUnavailable, NO fallback to Warsaw/Helsinki/direct!
	_ = rig.amsterdam.Close()
	time.Sleep(50 * time.Millisecond)
	bTCP, bUDP = rig.snapshotMetrics()
	if _, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, tcpPort), helloTwitch); err == nil {
		t.Fatal("twitch.tv TCP unexpectedly succeeded after Amsterdam outage")
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Helsinki"] != 0 {
		t.Fatalf("twitch.tv fell back to another server during Amsterdam outage: %+v", d.tcpBytes)
	}
	hook.mu.Lock()
	var sawPinnedErr bool
	for _, rerr := range hook.routeErrors {
		if errors.Is(rerr, core.ErrPinnedServerUnavailable) {
			sawPinnedErr = true
			break
		}
	}
	hook.mu.Unlock()
	if !sawPinnedErr {
		t.Fatalf("expected core.ErrPinnedServerUnavailable reported on Amsterdam outage")
	}

	// 12. Network change clears DNS cache cleanly!
	eng.OnNetworkOrPowerChange()
	if dom, ok := hook.stack.DNSCacheLookup(netip.MustParseAddr(ipGoogle)); ok {
		t.Fatalf("expected DNS cache cleared on OnNetworkOrPowerChange, still got %q", dom)
	}

	// Zero direct leaks throughout the entire test!
	if directCalls.Load() != 0 {
		t.Fatalf("unexpected direct leaks: %d", directCalls.Load())
	}
}

// TestF01_TUN_StreamsProfile_SiteMode_And_PinnedOutageWithFailoverOn verifies
// the F01 "Streams" profile (site mode, Active=0 [all exits], failover=true):
//   - twitch.tv -> Amsterdam, google.com -> Helsinki
//   - unpinned sites are consistent within the session across all exits
//   - when Amsterdam goes down, twitch.tv STILL returns an explicit error EVEN
//     WITH general failover=true (never falls back to Warsaw/Helsinki/direct),
//     while unpinned traffic still fails over cleanly!
func TestF01_TUN_StreamsProfile_SiteMode_And_PinnedOutageWithFailoverOn(t *testing.T) {
	rig := newThreeExitRig(t)
	tcpPort, _, _ := startCountingTCPEcho(t)
	udpPort := startLocalUDPEcho(t)

	const (
		ipTwitch = "198.51.100.21"
		ipGoogle = "198.51.100.22"
		ipSiteA  = "198.51.100.23"
		ipSiteB  = "198.51.100.24"
	)

	dnsUpstream := startControlledDNS(t, func(qname string, qtype uint16) ([]netip.Addr, uint32) {
		switch qname {
		case "twitch.tv", "live.twitch.tv":
			return []netip.Addr{netip.MustParseAddr(ipTwitch)}, 120
		case "google.com", "docs.google.com":
			return []netip.Addr{netip.MustParseAddr(ipGoogle)}, 120
		case "site-alpha.example":
			return []netip.Addr{netip.MustParseAddr(ipSiteA)}, 120
		case "site-beta.example":
			return []netip.Addr{netip.MustParseAddr(ipSiteB)}, 120
		}
		return nil, 60
	})

	hook := &f01EngineTunHook{
		t:           t,
		ipv6Policy:  IPv6Block,
		dnsAddr:     netip.MustParseAddr("198.18.0.2"),
		upstreamDNS: dnsUpstream,
		virtualIPs:  map[string]bool{ipTwitch: true, ipGoogle: true, ipSiteA: true, ipSiteB: true},
		portToVirt:  map[uint16]string{udpPort: ipTwitch},
	}

	failoverTrue := true
	cfg := &config.Client{
		Links: rig.links(),
		Balance: config.Balance{
			Mode:     "site",
			Active:   0, // all exits
			Failover: &failoverTrue,
		},
	}
	routing := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-twitch", Name: "Twitch -> Amsterdam", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam"), Strict: true},
			{ID: "r-google", Name: "Google -> Helsinki", DomainSuffixes: []string{"google.com"}, Action: core.ServerAction("Helsinki"), Strict: true},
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
		ProfileName:        "Streams",
		Config:             cfg,
		Routing:            routing,
		SkipLocalListeners: true,
		TunHook:            hook,
	}); err != nil {
		t.Fatalf("Engine.Start(Streams TUN) failed: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	cliNet := hook.cliNet

	// 1. twitch.tv & live.twitch.tv -> Amsterdam; google.com & docs.google.com -> Helsinki.
	bTCP, bUDP := rig.snapshotMetrics()
	helloT := captureClientHello(t, "live.twitch.tv")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, tcpPort), helloT); err != nil || !bytes.Equal(got, helloT) {
		t.Fatalf("Streams live.twitch.tv failed: %v", err)
	}
	d := rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 || d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Helsinki"] != 0 {
		t.Fatalf("Streams live.twitch.tv hit wrong exit: %+v", d.tcpBytes)
	}

	bTCP, bUDP = rig.snapshotMetrics()
	helloG := captureClientHello(t, "docs.google.com")
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipGoogle, tcpPort), helloG); err != nil || !bytes.Equal(got, helloG) {
		t.Fatalf("Streams docs.google.com failed: %v", err)
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Helsinki"] <= 0 || d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Amsterdam"] != 0 {
		t.Fatalf("Streams docs.google.com hit wrong exit: %+v", d.tcpBytes)
	}

	// 2. Same unpinned site ("site-alpha.example") stays pinned to the SAME exit across repeated connections in site mode!
	var chosenForAlpha string
	helloAlpha := captureClientHello(t, "site-alpha.example")
	for i := range 4 {
		bTCP, bUDP = rig.snapshotMetrics()
		if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipSiteA, tcpPort), helloAlpha); err != nil || !bytes.Equal(got, helloAlpha) {
			t.Fatalf("site-alpha attempt %d failed: %v", i, err)
		}
		d = rig.diffMetrics(bTCP, bUDP)
		var active []string
		for name, n := range d.tcpBytes {
			if n > 0 {
				active = append(active, name)
			}
		}
		if len(active) != 1 {
			t.Fatalf("site-alpha attempt %d hit multiple exits: %+v", i, d.tcpBytes)
		}
		if chosenForAlpha == "" {
			chosenForAlpha = active[0]
		} else if active[0] != chosenForAlpha {
			t.Fatalf("site-alpha switched exits in site mode: %q -> %q", chosenForAlpha, active[0])
		}
	}

	// 3. Amsterdam goes DOWN while general failover=true:
	//    - twitch.tv (TCP and UDP!) MUST fail with ErrPinnedServerUnavailable (NEVER fail over to Warsaw/Helsinki!).
	//    - Unpinned traffic (site-alpha.example & site-beta.example) MUST still succeed (failing over if it was on Amsterdam!).
	sendDNSOverTUN(t, cliNet, "198.18.0.2", 0x4001, "twitch.tv", 1)
	_ = rig.amsterdam.Close()
	time.Sleep(50 * time.Millisecond)

	bTCP, bUDP = rig.snapshotMetrics()
	if _, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, tcpPort), helloT); err == nil {
		t.Fatal("Streams twitch.tv TCP unexpectedly succeeded after Amsterdam outage (violated strict pin!)")
	}
	if _, err := udpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipTwitch, udpPort), []byte("udp-twitch-down")); err == nil {
		t.Fatal("Streams twitch.tv UDP unexpectedly succeeded after Amsterdam outage (violated strict pin!)")
	}
	d = rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Helsinki"] != 0 || d.udpPackets["Warsaw"] != 0 || d.udpPackets["Helsinki"] != 0 {
		t.Fatalf("Streams twitch.tv silently failed over during Amsterdam outage: tcp=%+v udp=%+v", d.tcpBytes, d.udpPackets)
	}

	// Unpinned site MUST still work with failover=true!
	if got, err := tcpRoundTripTUN(t, cliNet, fmt.Sprintf("%s:%d", ipSiteA, tcpPort), helloAlpha); err != nil || !bytes.Equal(got, helloAlpha) {
		t.Fatalf("unpinned site-alpha failed despite failover=true: %v", err)
	}
}

// TestF01_TUN_LegacyBalancePinAndPreflightRollback verifies that:
// 1. Legacy JSON balance.pin with domains works in TUN mode (without RoutingConfig).
// 2. Contradictory/invalid policies fail BEFORE TunHook touches OS routes.
func TestF01_TUN_LegacyBalancePinAndPreflightRollback(t *testing.T) {
	rig := newThreeExitRig(t)
	tcpPort, _, _ := startCountingTCPEcho(t)
	const ipLegacy = "198.51.100.31"

	hook := &f01EngineTunHook{
		t:          t,
		ipv6Policy: IPv6Block,
		virtualIPs: map[string]bool{ipLegacy: true},
	}

	// 1. Contradictory config (balance.pin twitch.tv -> Amsterdam vs RoutingConfig twitch.tv -> Helsinki)
	//    MUST fail in Engine.Start BEFORE TunHook.Start is ever invoked!
	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := eng.Start(ctx, core.StartRequest{
		Mode: core.ModeTUN,
		Config: &config.Client{
			Links: rig.links(),
			Balance: config.Balance{
				Mode: "site",
				Pin:  map[string]string{"twitch.tv": "Amsterdam"},
			},
		},
		Routing: &core.RoutingConfig{
			Rules: []core.RouteRule{
				{ID: "conflict", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Helsinki")},
			},
		},
		SkipLocalListeners: true,
		TunHook:            hook,
	})
	if !errors.Is(err, core.ErrConflictingRules) {
		t.Fatalf("expected ErrConflictingRules before TUN start, got %v", err)
	}
	hook.mu.Lock()
	calls := hook.startCalls
	hook.mu.Unlock()
	if calls != 0 {
		t.Fatalf("TunHook.Start was called %d times on invalid policy (must fail before touching OS routes)", calls)
	}

	// 2. Valid legacy JSON balance.pin (no RoutingConfig) works end-to-end in TUN mode!
	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:        core.ModeTUN,
		ProfileName: "LegacyPin",
		Config: &config.Client{
			Links: rig.links(),
			Balance: config.Balance{
				Mode: "single",
				Pin:  map[string]string{"twitch.tv": "Amsterdam"},
			},
		},
		SkipLocalListeners: true,
		TunHook:            hook,
	}); err != nil {
		t.Fatalf("Engine.Start(LegacyPin TUN) failed: %v", err)
	}
	defer func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = eng.Stop(sctx)
	}()

	bTCP, bUDP := rig.snapshotMetrics()
	hello := captureClientHello(t, "stream.twitch.tv")
	if got, err := tcpRoundTripTUN(t, hook.cliNet, fmt.Sprintf("%s:%d", ipLegacy, tcpPort), hello); err != nil || !bytes.Equal(got, hello) {
		t.Fatalf("legacy balance.pin TUN TCP failed: %v", err)
	}
	d := rig.diffMetrics(bTCP, bUDP)
	if d.tcpBytes["Amsterdam"] <= 0 || d.tcpBytes["Warsaw"] != 0 || d.tcpBytes["Helsinki"] != 0 {
		t.Fatalf("legacy balance.pin routed to wrong exit: %+v", d.tcpBytes)
	}

	// Verify ConnectionRecord carries reason="pin" and Outbound="Amsterdam".
	var sawPin bool
	for _, rec := range eng.Connections() {
		if rec.Destination == "stream.twitch.tv" && rec.Outbound == "Amsterdam" && rec.Reason == "pin" {
			sawPin = true
		}
	}
	if !sawPin {
		t.Fatalf("expected ConnectionRecord with Outbound=Amsterdam Reason=pin, got %+v", eng.Connections())
	}
}
