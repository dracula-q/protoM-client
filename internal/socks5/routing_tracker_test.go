package socks5

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

type spyConnTracker struct {
	tx     atomic.Int64
	rx     atomic.Int64
	closed atomic.Bool
}

func (s *spyConnTracker) AddBytes(tx, rx int64) {
	s.tx.Add(tx)
	s.rx.Add(rx)
}

func (s *spyConnTracker) Close() {
	s.closed.Store(true)
}

func TestSOCKS5_RouteBlockAndConnTrackerDirect(t *testing.T) {
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer targetLn.Close()
	go func() {
		for {
			c, err := targetLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 64)
				n, rerr := cn.Read(buf)
				if rerr == nil && n > 0 {
					_, _ = cn.Write(append([]byte("pong:"), buf[:n]...))
				}
			}(c)
		}
	}()
	targetPort := uint16(targetLn.Addr().(*net.TCPAddr).Port)

	var (
		mu      sync.Mutex
		opened  []ConnMeta
		blocked []ConnMeta
		tr      = &spyConnTracker{}
	)

	srv := New(Config{
		Listen: "127.0.0.1:0",
		Route: func(network string, addr mux.Addr) RouteDecision {
			if addr.Host == "blocked.test" {
				return RouteDecision{Action: "block", Rule: "Block Rule", Reason: "rule:block"}
			}
			return RouteDecision{Action: "direct", Rule: "Direct Rule", Reason: "rule:direct"}
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			mu.Lock()
			opened = append(opened, meta)
			mu.Unlock()
			return tr
		},
		OnConnBlocked: func(meta ConnMeta) {
			mu.Lock()
			blocked = append(blocked, meta)
			mu.Unlock()
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Blocked host returns 0x02 and calls OnConnBlocked.
	c1, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c1.Write([]byte{5, 1, 0})
	g := make([]byte, 2)
	_, _ = io.ReadFull(c1, g)
	host := "blocked.test"
	req := append([]byte{5, 1, 0, 3, byte(len(host))}, []byte(host)...)
	req = binary.BigEndian.AppendUint16(req, 443)
	_, _ = c1.Write(req)
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c1, rep); err != nil {
		t.Fatal(err)
	}
	c1.Close()
	if rep[1] != 0x02 {
		t.Fatalf("expected 0x02 for blocked host, got 0x%02x", rep[1])
	}

	// 2. Direct host transfers bytes and reports TX/RX + Close to ConnTracker.
	c2, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c2.Write([]byte{5, 1, 0})
	_, _ = io.ReadFull(c2, g)
	req2 := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(targetPort >> 8), byte(targetPort)}
	_, _ = c2.Write(req2)
	if _, err := io.ReadFull(c2, rep); err != nil || rep[1] != 0 {
		t.Fatalf("direct connect failed: rep=%v err=%v", rep, err)
	}
	_, _ = c2.Write([]byte("hello"))
	got := make([]byte, len("pong:hello"))
	if _, err := io.ReadFull(c2, got); err != nil {
		t.Fatal(err)
	}
	c2.Close()
	if string(got) != "pong:hello" {
		t.Fatalf("got %q, want pong:hello", got)
	}

	deadline := time.Now().Add(time.Second)
	for !tr.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !tr.closed.Load() || tr.tx.Load() < 5 || tr.rx.Load() < 10 {
		t.Fatalf("tracker state: closed=%t tx=%d rx=%d", tr.closed.Load(), tr.tx.Load(), tr.rx.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(blocked) != 1 || blocked[0].Outbound != "block" || blocked[0].Rule != "Block Rule" {
		t.Fatalf("unexpected blocked records: %+v", blocked)
	}
	if len(opened) != 1 || opened[0].Outbound != "direct" || opened[0].Rule != "Direct Rule" {
		t.Fatalf("unexpected opened records: %+v", opened)
	}
}

type fakeUDPAssoc struct {
	onSend func(dst mux.Addr, payload []byte)
	recv   func(src mux.Addr, payload []byte)
	closed atomic.Bool
}

func (f *fakeUDPAssoc) Send(dst mux.Addr, payload []byte) error {
	if f.onSend != nil {
		f.onSend(dst, payload)
	}
	return nil
}

func (f *fakeUDPAssoc) Close() error {
	f.closed.Store(true)
	return nil
}

func TestSOCKS5_UDPServerRule(t *testing.T) {
	var (
		mu             sync.Mutex
		opened         []ConnMeta
		defaultUDPSent atomic.Int32
		serverUDPSent  atomic.Int32
		tr             = &spyConnTracker{}
	)

	srv := New(Config{
		Listen: "127.0.0.1:0",
		Route: func(network string, addr mux.Addr) RouteDecision {
			if network == "udp" && addr.Host == "198.51.100.77" {
				return RouteDecision{Action: "server", Server: "us-node", Rule: "UDP US", Reason: "rule:server"}
			}
			if network == "udp" && addr.Host == "198.51.100.78" {
				return RouteDecision{Action: "server", Server: "US-NODE", Rule: "UDP second exit", Reason: "rule:server"}
			}
			return RouteDecision{Action: "proxy", Reason: "profile default"}
		},
		UDP: func(recv func(src mux.Addr, payload []byte)) (Association, error) {
			return &fakeUDPAssoc{
				recv: recv,
				onSend: func(dst mux.Addr, payload []byte) {
					defaultUDPSent.Add(1)
				},
			}, nil
		},
		UDPServer: func(serverName string, recv func(src mux.Addr, payload []byte)) (Association, string, error) {
			return &fakeUDPAssoc{
				recv: recv,
				onSend: func(dst mux.Addr, payload []byte) {
					serverUDPSent.Add(1)
					recv(dst, append([]byte("srv:"+serverName+":"), payload...))
				},
			}, serverName, nil
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			mu.Lock()
			opened = append(opened, meta)
			mu.Unlock()
			return tr
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// Perform SOCKS5 UDP ASSOCIATE handshake.
	ctrl, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	_, _ = ctrl.Write([]byte{5, 1, 0})
	g := make([]byte, 2)
	_, _ = io.ReadFull(ctrl, g)
	_, _ = ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(ctrl, rep); err != nil || rep[1] != 0 {
		t.Fatalf("UDP ASSOCIATE failed: rep=%v err=%v", rep, err)
	}
	relayPort := int(binary.BigEndian.Uint16(rep[8:10]))
	relayAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort}

	uconn, err := net.DialUDP("udp4", nil, relayAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer uconn.Close()

	// One client socket must not share an exit between case-distinct names.
	for _, name := range []string{"us-node", "US-NODE", "us-node"} {
		host := "198.51.100.77"
		if name == "US-NODE" {
			host = "198.51.100.78"
		}
		pkt, err := packUDP(mux.Addr{ATYP: 1, Host: host, Port: 5353}, []byte("ping"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := uconn.Write(pkt); err != nil {
			t.Fatal(err)
		}
		_ = uconn.SetReadDeadline(time.Now().Add(2 * time.Second))
		rbuf := make([]byte, 256)
		n, err := uconn.Read(rbuf)
		if err != nil {
			t.Fatalf("read UDP reply: %v", err)
		}
		_, body, err := unpackUDP(rbuf[:n])
		if err != nil || string(body) != "srv:"+name+":ping" {
			t.Fatalf("unexpected UDP reply body=%q err=%v", string(body), err)
		}
	}
	ctrl.Close()

	deadline := time.Now().Add(time.Second)
	for !tr.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if defaultUDPSent.Load() != 0 || serverUDPSent.Load() != 3 {
		t.Fatalf("expected default=0 server=3, got default=%d server=%d", defaultUDPSent.Load(), serverUDPSent.Load())
	}
	if !tr.closed.Load() || tr.tx.Load() < 4 || tr.rx.Load() < 10 {
		t.Fatalf("unexpected UDP tracker state: closed=%t tx=%d rx=%d", tr.closed.Load(), tr.tx.Load(), tr.rx.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 2 || opened[1].Outbound != "US-NODE" || opened[0].Outbound != "us-node" || opened[0].Reason != "rule:server" || opened[0].Network != "udp" {
		t.Fatalf("unexpected UDP opened meta: %+v", opened)
	}
}

type blockingRouteUDPAssoc struct {
	sendStarted chan struct{}
	releaseSend chan struct{}
	closed      chan struct{}
	closeOnce   sync.Once

	mu       sync.Mutex
	onChange func(dst mux.Addr, serverName string)
	server   string
}

func (a *blockingRouteUDPAssoc) Send(dst mux.Addr, payload []byte) error {
	select {
	case a.sendStarted <- struct{}{}:
	default:
	}
	<-a.releaseSend
	a.mu.Lock()
	a.server = "ExitA"
	cb := a.onChange
	a.mu.Unlock()
	if cb != nil {
		cb(dst, "ExitA")
	}
	return nil
}

func (a *blockingRouteUDPAssoc) ServerForDest(dst mux.Addr) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.server
}

func (a *blockingRouteUDPAssoc) OnRouteChange(fn func(dst mux.Addr, serverName string)) {
	a.mu.Lock()
	a.onChange = fn
	a.mu.Unlock()
}

func (a *blockingRouteUDPAssoc) Close() error {
	a.closeOnce.Do(func() { close(a.closed) })
	return nil
}

type routeOrderTracker struct {
	mu                sync.Mutex
	outbound          string
	closedOutbound    string
	closed            bool
	updatedAfterClose bool
	closedCh          chan struct{}
	closeOnce         sync.Once
}

func (t *routeOrderTracker) AddBytes(tx, rx int64) {}

func (t *routeOrderTracker) UpdateRoute(outbound, rule, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		t.updatedAfterClose = true
	}
	t.outbound = outbound
}

func (t *routeOrderTracker) Close() {
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		t.closedOutbound = t.outbound
	}
	t.mu.Unlock()
	t.closeOnce.Do(func() { close(t.closedCh) })
}

func TestSOCKS5_UDPCloseWaitsForInFlightRouteAttribution(t *testing.T) {
	assoc := &blockingRouteUDPAssoc{
		sendStarted: make(chan struct{}, 1),
		releaseSend: make(chan struct{}),
		closed:      make(chan struct{}),
	}
	tracker := &routeOrderTracker{closedCh: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(assoc.releaseSend) }) }
	defer release()

	srv := New(Config{
		Listen: "127.0.0.1:0",
		Route: func(network string, addr mux.Addr) RouteDecision {
			return RouteDecision{Action: "proxy", Reason: "profile default"}
		},
		UDP: func(recv func(src mux.Addr, payload []byte)) (Association, error) {
			return assoc, nil
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			return tracker
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	ctrl, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = ctrl.Write([]byte{5, 1, 0})
	var greet [2]byte
	if _, err := io.ReadFull(ctrl, greet[:]); err != nil {
		ctrl.Close()
		t.Fatal(err)
	}
	_, _ = ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	var rep [10]byte
	if _, err := io.ReadFull(ctrl, rep[:]); err != nil || rep[1] != 0 {
		ctrl.Close()
		t.Fatalf("UDP ASSOCIATE failed: rep=%v err=%v", rep, err)
	}
	relayAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(binary.BigEndian.Uint16(rep[8:10]))}
	uconn, err := net.DialUDP("udp4", nil, relayAddr)
	if err != nil {
		ctrl.Close()
		t.Fatal(err)
	}
	defer uconn.Close()

	pkt, err := packUDP(mux.Addr{ATYP: 1, Host: "198.51.100.7", Port: 5353}, []byte("ping"))
	if err != nil {
		ctrl.Close()
		t.Fatal(err)
	}
	if _, err := uconn.Write(pkt); err != nil {
		ctrl.Close()
		t.Fatal(err)
	}
	select {
	case <-assoc.sendStarted:
	case <-time.After(2 * time.Second):
		ctrl.Close()
		t.Fatal("balanced UDP Send did not start")
	}

	// Closing the control connection must not close the tracker while Send is
	// still in flight: otherwise the route update can arrive after Close.
	ctrl.Close()
	select {
	case <-tracker.closedCh:
		t.Fatal("UDP tracker closed before in-flight Send completed")
	case <-time.After(150 * time.Millisecond):
	}
	release()
	select {
	case <-tracker.closedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("UDP tracker was not closed after Send completed")
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if !tracker.closed || tracker.updatedAfterClose || tracker.closedOutbound != "ExitA" {
		t.Fatalf("tracker close state: closed=%t updatedAfterClose=%t closedOutbound=%q",
			tracker.closed, tracker.updatedAfterClose, tracker.closedOutbound)
	}
}

func TestSOCKS5_ProcessResolverAndRouteWithApp(t *testing.T) {
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer targetLn.Close()
	go func() {
		for {
			c, err := targetLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				_, _ = io.Copy(cn, cn)
			}(c)
		}
	}()
	targetPort := uint16(targetLn.Addr().(*net.TCPAddr).Port)

	var (
		mu      sync.Mutex
		opened  []ConnMeta
		blocked []ConnMeta
		curApp  = "/usr/bin/firefox"
	)

	srv := New(Config{
		Listen: "127.0.0.1:0",
		ProcessResolver: func(network string, src, dst netip.AddrPort) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			return curApp, true
		},
		RouteWithApp: func(network string, addr mux.Addr, app string) RouteDecision {
			if app == "/usr/bin/blocked-app" {
				return RouteDecision{Action: "block", Rule: "Block App", Reason: "rule:block"}
			}
			return RouteDecision{Action: "direct", Rule: "Direct App", Reason: "rule:direct"}
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			mu.Lock()
			opened = append(opened, meta)
			mu.Unlock()
			return &spyConnTracker{}
		},
		OnConnBlocked: func(meta ConnMeta) {
			mu.Lock()
			blocked = append(blocked, meta)
			mu.Unlock()
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Direct allowed app
	c1, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c1.Write([]byte{5, 1, 0})
	g := make([]byte, 2)
	_, _ = io.ReadFull(c1, g)
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(targetPort >> 8), byte(targetPort)}
	_, _ = c1.Write(req)
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c1, rep); err != nil || rep[1] != 0 {
		c1.Close()
		t.Fatalf("direct connect failed: rep=%v err=%v", rep, err)
	}
	_, _ = c1.Write([]byte("echo"))
	got := make([]byte, 4)
	if _, err := io.ReadFull(c1, got); err != nil || string(got) != "echo" {
		c1.Close()
		t.Fatalf("echo failed: %q %v", string(got), err)
	}
	c1.Close()

	// 2. Blocked app
	mu.Lock()
	curApp = "/usr/bin/blocked-app"
	mu.Unlock()
	c2, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c2.Write([]byte{5, 1, 0})
	_, _ = io.ReadFull(c2, g)
	_, _ = c2.Write(req)
	if _, err := io.ReadFull(c2, rep); err != nil || rep[1] != 0x02 {
		c2.Close()
		t.Fatalf("expected 0x02 for blocked app, got rep=%v err=%v", rep, err)
	}
	c2.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 1 || opened[0].App != "/usr/bin/firefox" {
		t.Fatalf("expected opened[0].App=/usr/bin/firefox, got %+v", opened)
	}
	if len(blocked) != 1 || blocked[0].App != "/usr/bin/blocked-app" {
		t.Fatalf("expected blocked[0].App=/usr/bin/blocked-app, got %+v", blocked)
	}
}
