package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	transport "github.com/dracula-q/protoM/apis/client"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

// memTunEndpoint is one side of a bidirectional in-memory L3 packet pipe.
type memTunEndpoint struct {
	rx        chan []byte
	tx        chan []byte
	mtu       int
	closed    chan struct{}
	closeOnce sync.Once
}

func newMemTunPair(mtu int) (*memTunEndpoint, *memTunEndpoint) {
	aToB := make(chan []byte, 512)
	bToA := make(chan []byte, 512)
	a := &memTunEndpoint{rx: bToA, tx: aToB, mtu: mtu, closed: make(chan struct{})}
	b := &memTunEndpoint{rx: aToB, tx: bToA, mtu: mtu, closed: make(chan struct{})}
	return a, b
}

func (m *memTunEndpoint) ReadPacket(buf []byte) (int, error) {
	select {
	case <-m.closed:
		return 0, os.ErrClosed
	case pkt := <-m.rx:
		n := copy(buf, pkt)
		return n, nil
	}
}

func (m *memTunEndpoint) WritePacket(pkt []byte) (int, error) {
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	select {
	case <-m.closed:
		return 0, os.ErrClosed
	case m.tx <- cp:
		return len(pkt), nil
	}
}

func (m *memTunEndpoint) MTU() int { return m.mtu }

func (m *memTunEndpoint) Close() error {
	m.closeOnce.Do(func() { close(m.closed) })
	return nil
}

// clientNetstack simulates the host OS network stack attached to the other end
// of memTunEndpoint so tests can open real TCP/UDP connections over raw IP
// packets without root privileges.
type clientNetstack struct {
	dev    *memTunEndpoint
	s      *stack.Stack
	linkEP *channel.Endpoint
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

func newClientNetstack(t *testing.T, dev *memTunEndpoint, clientV4 netip.Prefix, clientV6 netip.Prefix) *clientNetstack {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol,
			ipv6.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol,
			udp.NewProtocol,
			icmp.NewProtocol4,
			icmp.NewProtocol6,
		},
	})
	sack := tcpip.TCPSACKEnabled(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)

	linkEP := channel.New(512, uint32(dev.MTU()), "")
	if err := s.CreateNIC(1, linkEP); err != nil {
		t.Fatalf("client CreateNIC: %s", err)
	}
	if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: clientV4,
	}, stack.AddressProperties{}); err != nil {
		t.Fatalf("client AddProtocolAddress v4: %s", err)
	}
	if clientV6.IsValid() {
		if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
			Protocol:          ipv6.ProtocolNumber,
			AddressWithPrefix: clientV6,
		}, stack.AddressProperties{}); err != nil {
			t.Fatalf("client AddProtocolAddress v6: %s", err)
		}
	}
	s.SetRouteTable([]tcpip.Route{
		{Destination: netip.MustParsePrefix("0.0.0.0/0"), NIC: 1},
		{Destination: netip.MustParsePrefix("::/0"), NIC: 1},
	})

	ctx, cancel := context.WithCancel(context.Background())
	c := &clientNetstack{dev: dev, s: s, linkEP: linkEP, ctx: ctx, cancel: cancel}
	c.wg.Add(2)
	go c.rxLoop()
	go c.txLoop()
	return c
}

func (c *clientNetstack) rxLoop() {
	defer c.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, err := c.dev.ReadPacket(buf)
		if err != nil {
			return
		}
		if n < 1 {
			continue
		}
		var proto tcpip.NetworkProtocolNumber
		switch header.IPVersion(buf[:n]) {
		case header.IPv4Version:
			proto = header.IPv4ProtocolNumber
		case header.IPv6Version:
			proto = header.IPv6ProtocolNumber
		default:
			continue
		}
		cp := make([]byte, n)
		copy(cp, buf[:n])
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(cp),
		})
		c.linkEP.InjectInbound(proto, pkt)
		pkt.DecRef()
	}
}

func (c *clientNetstack) txLoop() {
	defer c.wg.Done()
	var out []byte
	for {
		pkt := c.linkEP.ReadContext(c.ctx)
		if pkt == nil {
			return
		}
		out = out[:0]
		for _, sl := range pkt.AsSlices() {
			out = append(out, sl...)
		}
		pkt.DecRef()
		if len(out) > 0 {
			_, _ = c.dev.WritePacket(out)
		}
	}
}

func (c *clientNetstack) dialTCP(ctx context.Context, addr string) (*gonet.TCPConn, error) {
	ap := netip.MustParseAddrPort(addr)
	netProto := ipv4.ProtocolNumber
	if ap.Addr().Is6() {
		netProto = ipv6.ProtocolNumber
	}
	return gonet.DialContextTCP(ctx, c.s, tcpip.FullAddress{
		NIC:  1,
		Addr: ap.Addr(),
		Port: ap.Port(),
	}, netProto)
}

func (c *clientNetstack) dialUDP(addr string) (*gonet.UDPConn, error) {
	ap := netip.MustParseAddrPort(addr)
	netProto := ipv4.ProtocolNumber
	if ap.Addr().Is6() {
		netProto = ipv6.ProtocolNumber
	}
	return gonet.DialUDP(c.s, nil, &tcpip.FullAddress{
		NIC:  1,
		Addr: ap.Addr(),
		Port: ap.Port(),
	}, netProto)
}

func (c *clientNetstack) Close() {
	c.once.Do(func() {
		c.cancel()
		c.linkEP.Close()
		_ = c.dev.Close()
		c.s.Close()
		c.s.Wait()
		c.wg.Wait()
	})
}

type testRig struct {
	servers []*testkit.Server
	clients []*transport.Client
	bal     *balance.Balancer
	tunSt   *Stack
	cliNet  *clientNetstack
}

func (r *testRig) Close() {
	r.cliNet.Close()
	_ = r.tunSt.Close()
	r.bal.Close()
	for _, s := range r.servers {
		_ = s.Close()
	}
}

func startTestProtoMServer(t *testing.T, user testkit.User, secret [32]byte) *testkit.Server {
	t.Helper()
	srv, err := testkit.NewServer(testkit.ServerConfig{
		Users:         []testkit.User{user},
		DialectSecret: secret,
		Epoch:         "tun-test-epoch",
		Listen:        "127.0.0.1:0",
		UDPListen:     "127.0.0.1:0",
		AllowPrivate:  true,
		StrangerMin:   200 * time.Millisecond,
		StrangerMax:   400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("srv.Listen: %v", err)
	}
	go srv.Serve()
	return srv
}

const testTargetIP = "198.51.100.10"

// virtualAddr rewrites a local "127.0.0.1:<port>" test server address into a
// routable TEST-NET-2 IPv4 address ("198.51.100.10:<port>") so gVisor's
// martian-packet filter does not drop loopback destinations over TUN.
func virtualAddr(localAddr string) string {
	_, port, err := net.SplitHostPort(localAddr)
	if err != nil {
		panic(err)
	}
	return net.JoinHostPort(testTargetIP, port)
}

// testRewriteDialer wraps *balance.Balancer solely in tests to map TEST-NET-2
// (198.51.100.10) <-> 127.0.0.1 so local test echo/DNS backends are reachable
// through the real protoM server while TUN packets carry routable IPs.
type testRewriteDialer struct {
	inner Dialer
}

func (d testRewriteDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if a.Host == testTargetIP {
		a.Host = "127.0.0.1"
	}
	return d.inner.Open(a, first)
}

func (d testRewriteDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	dg, err := d.inner.DialUDP(func(src mux.Addr, payload []byte) {
		if src.Host == "127.0.0.1" {
			src.Host = testTargetIP
		}
		recv(src, payload)
	})
	if err != nil {
		return nil, err
	}
	return testRewriteDatagrams{dg}, nil
}

type testRewriteDatagrams struct {
	balance.Datagrams
}

func (d testRewriteDatagrams) Send(dst mux.Addr, payload []byte) error {
	if dst.Host == testTargetIP {
		dst.Host = "127.0.0.1"
	}
	return d.Datagrams.Send(dst, payload)
}

func newTestRig(t *testing.T, nServers int, tunCfg Config, balOpt balance.Options) *testRig {
	t.Helper()
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])

	servers := make([]*testkit.Server, 0, nServers)
	clients := make([]*transport.Client, 0, nServers)
	backends := make([]balance.Backend, 0, nServers)

	for i := 0; i < nServers; i++ {
		srv := startTestProtoMServer(t, user, secret)
		servers = append(servers, srv)
		cli := testkit.NewClient(testkit.ClientConfig{
			Server:         srv.Addr().String(),
			User:           user,
			DialectSecret:  secret,
			Epoch:          "tun-test-epoch",
			ConnectTimeout: 3 * time.Second,
		})
		clients = append(clients, cli)
		backends = append(backends, balance.FromClient(cli))
	}

	bal, err := balance.New(backends, balOpt)
	if err != nil {
		t.Fatalf("balance.New: %v", err)
	}

	if tunCfg.MTU == 0 {
		tunCfg.MTU = 1400
	}
	cliEnd, tunEnd := newMemTunPair(tunCfg.MTU)
	var dialer Dialer = bal
	if tunCfg.DNSAddr == (netip.Addr{}) {
		dialer = testRewriteDialer{inner: bal}
	}
	tunSt, err := New(tunEnd, dialer, tunCfg)
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	cliNet := newClientNetstack(
		t,
		cliEnd,
		netip.MustParsePrefix("198.18.0.1/24"),
		netip.MustParsePrefix("fd00:198:18::1/64"),
	)

	rig := &testRig{
		servers: servers,
		clients: clients,
		bal:     bal,
		tunSt:   tunSt,
		cliNet:  cliNet,
	}
	t.Cleanup(rig.Close)
	return rig
}

func startTCPEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String()
}

func startTCPHalfCloseResponder(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen half-close: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				data, err := io.ReadAll(conn)
				if err != nil {
					return
				}
				sum := sha256.Sum256(data)
				_, _ = conn.Write(sum[:])
			}(c)
		}
	}()
	return ln.Addr().String()
}

func startUDPEcho(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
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
	return pc.LocalAddr().String()
}

// startTestDNSServer runs a minimal DNS responder on both UDP and TCP using the
// same local IP:port. Queries for "large.test" return a >1500 byte TXT answer
// to exercise EDNS0/TCP large DNS replies through TUN.
func startTestDNSServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp dns: %v", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: addr.IP, Port: addr.Port})
	if err != nil {
		_ = ln.Close()
		t.Fatalf("listen udp dns on same port %d: %v", addr.Port, err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = pc.Close()
	})

	// UDP handler
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			resp := buildDNSResponse(buf[:n], false)
			if len(resp) > 0 {
				_, _ = pc.WriteToUDP(resp, from)
			}
		}
	}()

	// TCP handler (RFC 1035 2-byte length prefix)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var lenBuf [2]byte
				if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
					return
				}
				qlen := int(binary.BigEndian.Uint16(lenBuf[:]))
				q := make([]byte, qlen)
				if _, err := io.ReadFull(conn, q); err != nil {
					return
				}
				resp := buildDNSResponse(q, true)
				if len(resp) == 0 {
					return
				}
				var outLen [2]byte
				binary.BigEndian.PutUint16(outLen[:], uint16(len(resp)))
				_, _ = conn.Write(outLen[:])
				_, _ = conn.Write(resp)
			}(c)
		}
	}()

	return addr.String()
}

func buildDNSQuery(id uint16, name string, qtype uint16) []byte {
	var b []byte
	b = binary.BigEndian.AppendUint16(b, id)
	b = binary.BigEndian.AppendUint16(b, 0x0100) // standard query, RD=1
	b = binary.BigEndian.AppendUint16(b, 1)      // QDCOUNT=1
	b = binary.BigEndian.AppendUint16(b, 0)      // ANCOUNT
	b = binary.BigEndian.AppendUint16(b, 0)      // NSCOUNT
	b = binary.BigEndian.AppendUint16(b, 0)      // ARCOUNT
	for _, label := range bytes.Split([]byte(name), []byte(".")) {
		if len(label) == 0 {
			continue
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, qtype)
	b = binary.BigEndian.AppendUint16(b, 1) // IN
	return b
}

func buildDNSResponse(query []byte, forceLarge bool) []byte {
	if len(query) < 12 {
		return nil
	}
	// Parse question end.
	idx := 12
	isLarge := forceLarge
	var nameBuf bytes.Buffer
	for idx < len(query) {
		l := int(query[idx])
		idx++
		if l == 0 {
			break
		}
		if idx+l > len(query) {
			return nil
		}
		if nameBuf.Len() > 0 {
			nameBuf.WriteByte('.')
		}
		nameBuf.Write(query[idx : idx+l])
		idx += l
	}
	if idx+4 > len(query) {
		return nil
	}
	qtype := binary.BigEndian.Uint16(query[idx : idx+2])
	qEnd := idx + 4
	if nameBuf.String() == "large.test" {
		isLarge = true
	}

	var resp []byte
	resp = append(resp, query[0], query[1])            // TXID
	resp = binary.BigEndian.AppendUint16(resp, 0x8180) // QR=1, RD=1, RA=1, NOERROR
	resp = binary.BigEndian.AppendUint16(resp, 1)      // QDCOUNT=1
	if isLarge || qtype == 16 {
		// Return 8 TXT records (~1600 bytes total) to prove >512B DNS replies work cleanly.
		const numTXT = 8
		resp = binary.BigEndian.AppendUint16(resp, numTXT)
		resp = binary.BigEndian.AppendUint16(resp, 0)
		resp = binary.BigEndian.AppendUint16(resp, 0)
		resp = append(resp, query[12:qEnd]...)
		chunk := bytes.Repeat([]byte("A"), 200)
		for i := 0; i < numTXT; i++ {
			resp = binary.BigEndian.AppendUint16(resp, 0xC00C) // pointer to question name
			resp = binary.BigEndian.AppendUint16(resp, 16)     // TXT
			resp = binary.BigEndian.AppendUint16(resp, 1)      // IN
			resp = binary.BigEndian.AppendUint32(resp, 60)     // TTL
			resp = binary.BigEndian.AppendUint16(resp, uint16(1+len(chunk)))
			resp = append(resp, byte(len(chunk)))
			resp = append(resp, chunk...)
		}
		return resp
	}

	// Standard A record -> 203.0.113.42
	resp = binary.BigEndian.AppendUint16(resp, 1) // ANCOUNT=1
	resp = binary.BigEndian.AppendUint16(resp, 0)
	resp = binary.BigEndian.AppendUint16(resp, 0)
	resp = append(resp, query[12:qEnd]...)
	resp = binary.BigEndian.AppendUint16(resp, 0xC00C)
	resp = binary.BigEndian.AppendUint16(resp, 1)  // A
	resp = binary.BigEndian.AppendUint16(resp, 1)  // IN
	resp = binary.BigEndian.AppendUint32(resp, 60) // TTL
	resp = binary.BigEndian.AppendUint16(resp, 4)
	resp = append(resp, 203, 0, 113, 42)
	return resp
}

// 1. Bulk file transfer through TUN with SHA-256 verification.
func TestTunnel_BulkTCPTransferSHA256(t *testing.T) {
	echoAddr := virtualAddr(startTCPEcho(t))
	rig := newTestRig(t, 1, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSingle})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, err := rig.cliNet.dialTCP(ctx, echoAddr)
	if err != nil {
		t.Fatalf("dialTCP through TUN: %v", err)
	}
	defer conn.Close()

	payload := make([]byte, 512<<10) // 512 KiB
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(payload)

	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		_ = conn.CloseWrite()
		writeErr <- err
	}()

	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(got) != len(payload) {
		t.Fatalf("echoed %d bytes, want %d", len(got), len(payload))
	}
	if gotHash := sha256.Sum256(got); gotHash != wantHash {
		t.Fatalf("SHA-256 mismatch after bulk TUN transfer")
	}
}

// 2. Parallel TCP streams through TUN.
func TestTunnel_ParallelTCPStreams(t *testing.T) {
	echoAddr := virtualAddr(startTCPEcho(t))
	rig := newTestRig(t, 1, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSingle})

	const streams = 12
	var wg sync.WaitGroup
	errCh := make(chan error, streams)

	for i := 0; i < streams; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			conn, err := rig.cliNet.dialTCP(ctx, echoAddr)
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close()

			msg := bytes.Repeat([]byte{byte('a' + idx)}, 16<<10)
			doneW := make(chan error, 1)
			go func() {
				_, werr := conn.Write(msg)
				_ = conn.CloseWrite()
				doneW <- werr
			}()
			got, rerr := io.ReadAll(conn)
			werr := <-doneW
			if rerr != nil {
				errCh <- rerr
				return
			}
			if werr != nil {
				errCh <- werr
				return
			}
			if !bytes.Equal(got, msg) {
				errCh <- errors.New("parallel stream payload mismatch")
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("parallel stream error: %v", err)
		}
	}
}

// 3. TCP half-close & target refusal (immediate RST, no retries above Balancer).
func TestTunnel_TCPHalfCloseAndTargetRefusal(t *testing.T) {
	halfCloseAddr := virtualAddr(startTCPHalfCloseResponder(t))
	rig := newTestRig(t, 1, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSingle})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Part A: Half-close. Client sends data, calls CloseWrite, and must still
	// receive the target's SHA-256 digest before target closes.
	conn, err := rig.cliNet.dialTCP(ctx, halfCloseAddr)
	if err != nil {
		t.Fatalf("dialTCP half-close: %v", err)
	}
	msg := []byte("half-close-verification-payload")
	wantSum := sha256.Sum256(msg)
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	gotSum, err := io.ReadAll(conn)
	_ = conn.Close()
	if err != nil {
		t.Fatalf("ReadAll after CloseWrite: %v", err)
	}
	if !bytes.Equal(gotSum, wantSum[:]) {
		t.Fatalf("half-close digest mismatch: got %x, want %x", gotSum, wantSum)
	}

	// Part B: Target refusal. Pick an unused local port and close listener immediately.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := virtualAddr(ln.Addr().String())
	_ = ln.Close()

	refCtx, refCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer refCancel()
	if c, err := rig.cliNet.dialTCP(refCtx, closedAddr); err == nil {
		_ = c.Close()
		t.Fatalf("expected connection refusal dialing closed port %s", closedAddr)
	}
}

// 4. UDP echo through TUN preserving source IP:port.
func TestTunnel_UDPEcho(t *testing.T) {
	udpEchoAddr := virtualAddr(startUDPEcho(t))
	rig := newTestRig(t, 1, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block}, balance.Options{Mode: balance.ModeSingle})

	conn, err := rig.cliNet.dialUDP(udpEchoAddr)
	if err != nil {
		t.Fatalf("dialUDP: %v", err)
	}
	defer conn.Close()

	want := []byte("protom-tun-udp-echo-payload-12345")
	if _, err := conn.Write(want); err != nil {
		t.Fatalf("udp Write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	n, from, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("udp ReadFrom: %v", err)
	}
	if !bytes.Equal(buf[:n], want) {
		t.Fatalf("udp echo = %q, want %q", string(buf[:n]), string(want))
	}
	if from.String() != udpEchoAddr {
		t.Fatalf("udp reply source = %s, want %s", from.String(), udpEchoAddr)
	}
}

// 5. UDP/443 blocked when BlockQUIC=true.
func TestTunnel_BlockQUICDropsUDP443(t *testing.T) {
	var dialed atomic.Int64
	spy := &spyDialer{
		onUDP: func() { dialed.Add(1) },
	}
	cliEnd, tunEnd := newMemTunPair(1400)
	tunSt, err := New(tunEnd, spy, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block})
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
	t.Cleanup(func() {
		cliNet.Close()
		_ = tunSt.Close()
	})

	conn, err := cliNet.dialUDP("203.0.113.10:443")
	if err != nil {
		t.Fatalf("dialUDP 443: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("quic-initial")); err != nil {
		t.Fatalf("Write UDP/443: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && tunSt.Stats().BlockedQUIC == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if tunSt.Stats().BlockedQUIC == 0 {
		t.Fatalf("expected BlockedQUIC > 0, got %+v", tunSt.Stats())
	}
	if dialed.Load() != 0 {
		t.Fatalf("DialUDP was called %d times for blocked QUIC UDP/443", dialed.Load())
	}
}

// 6. DNS queries over UDP AND TCP (including large >512B DNS reply) through TUN.
func TestTunnel_DNSOverUDPAndTCP(t *testing.T) {
	dnsSrvAddr := startTestDNSServer(t)
	virtualDNS := netip.MustParseAddr("198.18.0.2")
	rig := newTestRig(t, 1, Config{
		MTU:         1400,
		BlockQUIC:   true,
		IPv6Policy:  IPv6Block,
		DNSAddr:     virtualDNS,
		UpstreamDNS: dnsSrvAddr,
	}, balance.Options{Mode: balance.ModeSingle})

	// Part A: DNS over UDP to virtual tunnel DNS IP (198.18.0.2:53).
	uconn, err := rig.cliNet.dialUDP("198.18.0.2:53")
	if err != nil {
		t.Fatalf("dialUDP DNS: %v", err)
	}
	defer uconn.Close()

	qUDP := buildDNSQuery(0x1234, "example.test", 1)
	if _, err := uconn.Write(qUDP); err != nil {
		t.Fatalf("write UDP DNS query: %v", err)
	}
	_ = uconn.SetReadDeadline(time.Now().Add(5 * time.Second))
	ubuf := make([]byte, 2048)
	n, from, err := uconn.ReadFrom(ubuf)
	if err != nil {
		t.Fatalf("read UDP DNS reply: %v", err)
	}
	if from.String() != "198.18.0.2:53" {
		t.Fatalf("DNS UDP reply source = %s, want 198.18.0.2:53", from.String())
	}
	if n < 16 || ubuf[0] != 0x12 || ubuf[1] != 0x34 {
		t.Fatalf("invalid DNS UDP reply (len=%d)", n)
	}
	// Verify resolved A record tail 203.0.113.42.
	if !bytes.Equal(ubuf[n-4:n], []byte{203, 0, 113, 42}) {
		t.Fatalf("unexpected DNS A record IP: %v", ubuf[n-4:n])
	}

	// Part B: Large (>512B, ~1600B) DNS query over TCP to 198.18.0.2:53.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tconn, err := rig.cliNet.dialTCP(ctx, "198.18.0.2:53")
	if err != nil {
		t.Fatalf("dialTCP DNS: %v", err)
	}
	defer tconn.Close()

	qTCP := buildDNSQuery(0x5678, "large.test", 16)
	var lenHdr [2]byte
	binary.BigEndian.PutUint16(lenHdr[:], uint16(len(qTCP)))
	if _, err := tconn.Write(append(lenHdr[:], qTCP...)); err != nil {
		t.Fatalf("write TCP DNS query: %v", err)
	}
	var respLenBuf [2]byte
	if _, err := io.ReadFull(tconn, respLenBuf[:]); err != nil {
		t.Fatalf("read TCP DNS length: %v", err)
	}
	respLen := int(binary.BigEndian.Uint16(respLenBuf[:]))
	if respLen <= 512 {
		t.Fatalf("expected large TCP DNS reply >512 bytes, got %d", respLen)
	}
	respBody := make([]byte, respLen)
	if _, err := io.ReadFull(tconn, respBody); err != nil {
		t.Fatalf("read TCP DNS body: %v", err)
	}
	if respBody[0] != 0x56 || respBody[1] != 0x78 {
		t.Fatalf("TCP DNS TXID mismatch: %x%x", respBody[0], respBody[1])
	}

	st := rig.tunSt.Stats()
	if st.DNSQueriesUDP == 0 || st.DNSQueriesTCP == 0 {
		t.Fatalf("expected both UDP and TCP DNS counters > 0, got %+v", st)
	}
}

// 7. IPv6 block policy prevents IPv6 leak cleanly without dialing.
func TestTunnel_IPv6BlockPreventsLeak(t *testing.T) {
	var dialed atomic.Int64
	spy := &spyDialer{
		onTCP: func() { dialed.Add(1) },
		onUDP: func() { dialed.Add(1) },
	}
	cliEnd, tunEnd := newMemTunPair(1400)
	tunSt, err := New(tunEnd, spy, Config{MTU: 1400, IPv6Policy: IPv6Block})
	if err != nil {
		t.Fatalf("tunnel.New: %v", err)
	}
	cliNet := newClientNetstack(
		t,
		cliEnd,
		netip.MustParsePrefix("198.18.0.1/24"),
		netip.MustParsePrefix("fd00:198:18::1/64"),
	)
	t.Cleanup(func() {
		cliNet.Close()
		_ = tunSt.Close()
	})

	// IPv6 TCP must fail immediately via RST and never call Dialer.Open.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, err := cliNet.dialTCP(ctx, "[2001:db8::1]:80"); err == nil {
		_ = c.Close()
		t.Fatal("IPv6 TCP unexpectedly succeeded under IPv6Block policy")
	}

	// IPv6 UDP must be dropped/rejected and never call Dialer.DialUDP.
	uconn, err := cliNet.dialUDP("[2001:db8::1]:5353")
	if err != nil {
		t.Fatalf("dialUDP v6: %v", err)
	}
	defer uconn.Close()
	_, _ = uconn.Write([]byte("ipv6-udp-probe"))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && tunSt.Stats().BlockedIPv6 < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if tunSt.Stats().BlockedIPv6 < 2 {
		t.Fatalf("expected BlockedIPv6 >= 2 (TCP+UDP), got %+v", tunSt.Stats())
	}
	if dialed.Load() != 0 {
		t.Fatalf("Dialer was called %d times under IPv6Block policy", dialed.Load())
	}
}

// 8. Unified TUN policy validation: valid domain rules & pins are accepted when
// TUN DNS/sniffing is available, while missing servers, contradictory rules,
// invalid pin hosts, and genuinely unsupported strict configs are rejected
// before touching OS routes.
func TestValidateTunnelPolicy_PinRules(t *testing.T) {
	servers := []config.Link{
		{Name: "Warsaw"},
		{Name: "Amsterdam"},
		{Name: "Helsinki"},
	}

	// Valid domain pins (F01: twitch.tv -> Amsterdam, google.com -> Helsinki) -> accepted in TUN mode.
	domainCfg := &config.Client{
		Balance: config.Balance{
			Mode: "site",
			Pin: map[string]string{
				"twitch.tv":  "Amsterdam",
				"google.com": "Helsinki",
			},
		},
	}
	if err := ValidateTunnelPolicy(domainCfg, servers); err != nil {
		t.Fatalf("valid domain pins unexpectedly rejected: %v", err)
	}

	// IPv4 and IPv6 literal pins -> accepted.
	ipCfg := &config.Client{
		Balance: config.Balance{
			Mode: "site",
			Pin: map[string]string{
				"203.0.113.10":  "Amsterdam",
				"[2001:db8::1]": "Helsinki",
			},
		},
	}
	if err := ValidateTunnelPolicy(ipCfg, servers); err != nil {
		t.Fatalf("IP literal pin unexpectedly rejected: %v", err)
	}

	// Missing / unknown target server in balance.pin -> rejected.
	unknownPinCfg := &config.Client{
		Balance: config.Balance{
			Mode: "site",
			Pin:  map[string]string{"twitch.tv": "NoSuchServer"},
		},
	}
	if err := ValidateTunnelPolicy(unknownPinCfg, servers); err == nil {
		t.Fatal("expected unknown server in balance.pin to be rejected")
	}

	// Missing / unknown target server in RoutingConfig -> rejected.
	unknownRuleRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r1", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("NoSuchServer")},
		},
	}
	if err := ValidateTunnelPolicyWithOptions(&config.Client{}, servers, TunnelPolicyOptions{
		Routing: unknownRuleRouting,
	}); err == nil {
		t.Fatal("expected unknown server in RoutingConfig to be rejected")
	}

	// Contradictory rules between balance.pin and RoutingConfig -> rejected with ErrConflictingRules.
	contradictRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r1", Name: "Twitch Helsinki", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Helsinki")},
		},
	}
	if err := ValidateTunnelPolicyWithOptions(domainCfg, servers, TunnelPolicyOptions{
		Routing: contradictRouting,
	}); !errors.Is(err, core.ErrConflictingRules) {
		t.Fatalf("contradictory pin vs routing err = %v, want core.ErrConflictingRules", err)
	}

	// Contradictory identical enabled rules inside RoutingConfig -> rejected with ErrConflictingRules.
	dupConflictRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r1", Name: "Twitch Ams", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam")},
			{ID: "r2", Name: "Twitch Hel", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Helsinki")},
		},
	}
	if err := ValidateTunnelPolicyWithOptions(&config.Client{}, servers, TunnelPolicyOptions{
		Routing: dupConflictRouting,
	}); !errors.Is(err, core.ErrConflictingRules) {
		t.Fatalf("contradictory routing rules err = %v, want core.ErrConflictingRules", err)
	}

	// Ordered specificity (exact api.twitch.tv -> Helsinki BEFORE suffix twitch.tv -> Amsterdam) -> accepted!
	orderedRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r1", Name: "Exact API", Domains: []string{"api.twitch.tv"}, Action: core.ServerAction("Helsinki")},
			{ID: "r2", Name: "Suffix Twitch", DomainSuffixes: []string{"twitch.tv"}, Action: core.ServerAction("Amsterdam")},
		},
	}
	if err := ValidateTunnelPolicyWithOptions(&config.Client{}, servers, TunnelPolicyOptions{
		Routing: orderedRouting,
	}); err != nil {
		t.Fatalf("valid ordered specificity rules rejected: %v", err)
	}

	// Domain rules/pins with BOTH DNS hijacking AND sniffing disabled -> rejected with ErrUnsupportedDomainPin!
	if err := ValidateTunnelPolicyWithOptions(domainCfg, servers, TunnelPolicyOptions{
		DisableDNSHijack: true,
		DisableSniff:     true,
	}); !errors.Is(err, ErrUnsupportedDomainPin) {
		t.Fatalf("domain pin with DNS+sniff disabled err = %v, want ErrUnsupportedDomainPin", err)
	}

	// Strict app-only rule on platform without app-split attribution -> rejected with ErrUnsupportedTunnelPolicy!
	strictAppRouting := &core.RoutingConfig{
		Rules: []core.RouteRule{
			{ID: "r-app", Name: "Strict App", Apps: []string{"com.example.app"}, Strict: true, Action: core.RouteActionDirect},
		},
	}
	if err := ValidateTunnelPolicyWithOptions(&config.Client{}, servers, TunnelPolicyOptions{
		Routing:           strictAppRouting,
		EnforceAppSplit:   true,
		AppSplitSupported: false,
	}); !errors.Is(err, ErrUnsupportedTunnelPolicy) {
		t.Fatalf("strict app-only rule without app-split err = %v, want ErrUnsupportedTunnelPolicy", err)
	}

	// Wildcard syntax in balance.pin -> rejected.
	wildcardPinCfg := &config.Client{
		Balance: config.Balance{
			Mode: "site",
			Pin:  map[string]string{"*.twitch.tv": "Amsterdam"},
		},
	}
	if err := ValidateTunnelPolicy(wildcardPinCfg, servers); err == nil {
		t.Fatal("expected wildcard in balance.pin to be rejected")
	}
}

// 9. Failover to backup server when primary stops.
func TestTunnel_FailoverToBackupServer(t *testing.T) {
	echoAddr := virtualAddr(startTCPEcho(t))
	rig := newTestRig(t, 2, Config{MTU: 1400, BlockQUIC: true, IPv6Policy: IPv6Block}, balance.Options{
		Mode:       balance.ModeSingle,
		HedgeDelay: 500 * time.Millisecond,
	})

	roundTrip := func(msg string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := rig.cliNet.dialTCP(ctx, echoAddr)
		if err != nil {
			t.Fatalf("dialTCP: %v", err)
		}
		defer c.Close()
		if _, err := c.Write([]byte(msg)); err != nil {
			t.Fatalf("Write: %v", err)
		}
		_ = c.CloseWrite()
		got, err := io.ReadAll(c)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if string(got) != msg {
			t.Fatalf("echo = %q, want %q", string(got), msg)
		}
	}

	// Works via primary server.
	roundTrip("before-primary-stop")

	// Stop primary server -> balancer must fail over cleanly to backup server.
	_ = rig.servers[0].Close()

	roundTrip("after-primary-stop-on-backup")
}

// 10. Clean shutdown with zero leaked goroutines.
func TestTunnel_CleanShutdownNoGoroutineLeak(t *testing.T) {
	echoAddr := virtualAddr(startTCPEcho(t))
	udpEchoAddr := virtualAddr(startUDPEcho(t))

	// Settle GC/runtime before capturing baseline.
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])

	srv := startTestProtoMServer(t, user, secret)
	cli := testkit.NewClient(testkit.ClientConfig{
		Server:         srv.Addr().String(),
		User:           user,
		DialectSecret:  secret,
		Epoch:          "tun-test-epoch",
		ConnectTimeout: 3 * time.Second,
	})
	bal, err := balance.New([]balance.Backend{balance.FromClient(cli)}, balance.Options{Mode: balance.ModeSingle})
	if err != nil {
		t.Fatal(err)
	}

	cliEnd, tunEnd := newMemTunPair(1400)
	tunSt, err := New(tunEnd, testRewriteDialer{inner: bal}, Config{
		MTU:            1400,
		BlockQUIC:      true,
		IPv6Policy:     IPv6Block,
		UDPIdleTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	cliNet := newClientNetstack(t, cliEnd, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})

	// Exercise active TCP and UDP traffic, then shut down while UDP flow is still open.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	tc, err := cliNet.dialTCP(ctx, echoAddr)
	cancel()
	if err != nil {
		t.Fatalf("dialTCP: %v", err)
	}
	_, _ = tc.Write([]byte("ping"))
	_ = tc.CloseWrite()
	_, _ = io.ReadAll(tc)
	_ = tc.Close()

	uc, err := cliNet.dialUDP(udpEchoAddr)
	if err != nil {
		t.Fatalf("dialUDP: %v", err)
	}
	_, _ = uc.Write([]byte("udp-ping"))
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	_, _ = uc.Read(buf)
	_ = uc.Close()

	// Shut everything down cleanly.
	cliNet.Close()
	_ = tunSt.Close()
	bal.Close()
	_ = srv.Close()

	deadline := time.Now().Add(3 * time.Second)
	var after int
	for time.Now().Before(deadline) {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= baseGoroutines+2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goroutine leak after TUN shutdown: baseline=%d after=%d", baseGoroutines, after)
}

type spyDialer struct {
	onTCP func()
	onUDP func()
}

func (s *spyDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if s.onTCP != nil {
		s.onTCP()
	}
	return nil, errors.New("spy: unexpected TCP open")
}

func (s *spyDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	if s.onUDP != nil {
		s.onUDP()
	}
	return nil, errors.New("spy: unexpected UDP dial")
}
