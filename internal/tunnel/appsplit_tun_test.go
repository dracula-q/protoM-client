package tunnel

import (
	"context"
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
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

func startAppSplitTCPEcho(t *testing.T) *net.TCPAddr {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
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
	return ln.Addr().(*net.TCPAddr)
}

func TestTunnel_AppSplit_ExcludeAndInclude_TCPAndUDP(t *testing.T) {
	rig := newThreeExitRig(t)
	tcpEcho := startAppSplitTCPEcho(t)
	udpEchoPort := startLocalUDPEcho(t)

	virtIP := "198.51.100.88"

	var appMu sync.Mutex
	currentApp := "/usr/bin/firefox"
	setApp := func(a string) {
		appMu.Lock()
		currentApp = a
		appMu.Unlock()
	}
	procResolver := func(network string, src, dst netip.AddrPort) (string, bool) {
		appMu.Lock()
		defer appMu.Unlock()
		return currentApp, currentApp != ""
	}

	udpRoundTrip := func(t *testing.T, cliNet *clientNetstack, addr string, payload string) string {
		t.Helper()
		uc, err := cliNet.dialUDP(addr)
		if err != nil {
			t.Fatalf("dialUDP(%s): %v", addr, err)
		}
		defer uc.Close()
		_ = uc.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := uc.Write([]byte(payload)); err != nil {
			t.Fatalf("udp write(%s): %v", addr, err)
		}
		buf := make([]byte, 1024)
		n, err := uc.Read(buf)
		if err != nil {
			t.Fatalf("udp read(%s): %v", addr, err)
		}
		return string(buf[:n])
	}

	runScenario := func(t *testing.T, routing *core.RoutingConfig, directApp, proxyApp string) {
		t.Helper()

		var directTCPCount atomic.Int64
		var directUDPCount atomic.Int64

		hook := &appSplitTunHook{
			t:          t,
			virtualIPs: map[string]bool{virtIP: true},
			portToVirt: map[uint16]string{udpEchoPort: virtIP},
			directDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				directTCPCount.Add(1)
				var d net.Dialer
				return d.DialContext(ctx, "tcp4", tcpEcho.String())
			},
			directUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
				directUDPCount.Add(1)
				return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			},
		}

		eng := core.NewEngine()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		_, err := eng.Start(ctx, core.StartRequest{
			Mode:               core.ModeTUN,
			ProfileName:        "TUN-AppSplit",
			SkipLocalListeners: true,
			Config: &config.Client{
				Links: rig.links(),
			},
			Routing:         routing,
			TunHook:         hook,
			ProcessResolver: procResolver,
		})
		if err != nil {
			t.Fatalf("Engine.Start(TUN): %v", err)
		}
		defer func() {
			sc, scCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer scCancel()
			_ = eng.Stop(sc)
		}()

		cliNet := hook.cliNet

		// 1. Direct app TCP & UDP through TUN stack.
		setApp(directApp)
		dialCtx, dialCancel := context.WithTimeout(context.Background(), 4*time.Second)
		connDir, err := cliNet.dialTCP(dialCtx, fmt.Sprintf("%s:%d", virtIP, tcpEcho.Port))
		dialCancel()
		if err != nil {
			t.Fatalf("TUN TCP direct dial: %v", err)
		}
		_ = connDir.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := connDir.Write([]byte("tun-direct-tcp")); err != nil {
			t.Fatalf("TUN TCP direct write: %v", err)
		}
		buf := make([]byte, len("tun-direct-tcp"))
		if _, err := io.ReadFull(connDir, buf); err != nil {
			t.Fatalf("TUN TCP direct read: %v", err)
		}
		_ = connDir.Close()
		if string(buf) != "tun-direct-tcp" {
			t.Fatalf("TUN TCP direct echo = %q", string(buf))
		}
		if directTCPCount.Load() != 1 {
			t.Fatalf("expected 1 direct TCP dial for %q, got %d", directApp, directTCPCount.Load())
		}

		uDir, err := cliNet.dialUDP(fmt.Sprintf("%s:%d", virtIP, udpEchoPort))
		if err != nil {
			t.Fatalf("TUN UDP direct dial: %v", err)
		}
		_, _ = uDir.Write([]byte("tun-direct-udp"))
		deadline := time.Now().Add(2 * time.Second)
		for directUDPCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		_ = uDir.Close()
		if directUDPCount.Load() != 1 {
			t.Fatalf("expected 1 direct UDP socket for %q, got %d", directApp, directUDPCount.Load())
		}
		if stats := hook.st.Stats(); stats.DirectTCP < 1 || stats.DirectUDP < 1 {
			t.Fatalf("expected DirectTCP>=1 and DirectUDP>=1, got %+v", stats)
		}

		// 2. Proxy app TCP & UDP through TUN stack -> must use protoM tunnel (NOT DirectDial/DirectUDP).
		setApp(proxyApp)
		dirTCPBefore := directTCPCount.Load()
		dirUDPBefore := directUDPCount.Load()

		dialCtx2, dialCancel2 := context.WithTimeout(context.Background(), 4*time.Second)
		connProx, err := cliNet.dialTCP(dialCtx2, fmt.Sprintf("%s:%d", virtIP, tcpEcho.Port))
		dialCancel2()
		if err != nil {
			t.Fatalf("TUN TCP proxy dial: %v", err)
		}
		_ = connProx.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := connProx.Write([]byte("tun-proxy-tcp")); err != nil {
			t.Fatalf("TUN TCP proxy write: %v", err)
		}
		bufP := make([]byte, len("tun-proxy-tcp"))
		if _, err := io.ReadFull(connProx, bufP); err != nil {
			t.Fatalf("TUN TCP proxy read: %v", err)
		}
		_ = connProx.Close()
		if string(bufP) != "tun-proxy-tcp" {
			t.Fatalf("TUN TCP proxy echo = %q", string(bufP))
		}
		if directTCPCount.Load() != dirTCPBefore {
			t.Fatalf("proxy app %q must NOT call DirectDial", proxyApp)
		}

		if got := udpRoundTrip(t, cliNet, fmt.Sprintf("%s:%d", virtIP, udpEchoPort), "tun-proxy-udp"); got != "tun-proxy-udp" {
			t.Fatalf("TUN UDP proxy reply = %q", got)
		}
		if directUDPCount.Load() != dirUDPBefore {
			t.Fatalf("proxy app %q must NOT call DirectUDP", proxyApp)
		}

		// The UDP reply can reach the client before serveFlow records the
		// successful send's outbound. Wait for a complete attribution snapshot.
		attributionDeadline := time.Now().Add(2 * time.Second)
		for {
			records := eng.Connections()
			var sawDirTCP, sawDirUDP, sawProxTCP, sawProxUDP bool
			for _, rec := range records {
				if strings.EqualFold(rec.App, directApp) && rec.Outbound == "direct" {
					if rec.Network == "tcp" {
						sawDirTCP = true
					} else if rec.Network == "udp" {
						sawDirUDP = true
					}
				}
				if strings.EqualFold(rec.App, proxyApp) && rec.Outbound != "" && rec.Outbound != "direct" && rec.Outbound != "block" {
					if rec.Network == "tcp" {
						sawProxTCP = true
					} else if rec.Network == "udp" {
						sawProxUDP = true
					}
				}
			}
			if sawDirTCP && sawDirUDP && sawProxTCP && sawProxUDP {
				return
			}
			if !time.Now().Before(attributionDeadline) {
				t.Fatalf("missing TUN ConnectionRecord.App attribution (dirTCP=%t dirUDP=%t proxTCP=%t proxUDP=%t): %+v",
					sawDirTCP, sawDirUDP, sawProxTCP, sawProxUDP, records)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	t.Run("ExcludeMode", func(t *testing.T) {
		runScenario(t, &core.RoutingConfig{
			Rules: []core.RouteRule{
				{
					ID:     "tun-app-exclude",
					Name:   "Exclude Firefox",
					Apps:   []string{"firefox"},
					Action: core.RouteActionDirect,
				},
			},
			DefaultAction: core.RouteActionProxy,
		}, "/usr/bin/firefox", "/usr/bin/curl")
	})

	t.Run("IncludeMode", func(t *testing.T) {
		runScenario(t, &core.RoutingConfig{
			Rules: []core.RouteRule{
				{
					ID:     "tun-app-include",
					Name:   "Include Telegram",
					Apps:   []string{"telegram.exe"},
					Action: core.RouteActionProxy,
				},
			},
			DefaultAction: core.RouteActionDirect,
		}, `C:\Windows\System32\notepad.exe`, `C:\Users\alice\Telegram\Telegram.exe`)
	})
}

type appSplitTunHook struct {
	t          *testing.T
	virtualIPs map[string]bool
	portToVirt map[uint16]string
	directDial func(ctx context.Context, network, addr string) (net.Conn, error)
	directUDP  func(ctx context.Context, network, addr string) (*net.UDPConn, error)

	st     *Stack
	cliNet *clientNetstack
}

func (h *appSplitTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	cliEnd, tunEnd := newMemTunPair(1400)
	rw := &multiIPRewriteDialer{inner: req.Balancer, virtualIP: h.virtualIPs}

	st, err := New(tunEnd, rw, Config{
		MTU:         1400,
		IPv6Policy:  IPv6Block,
		Router:      req.Router,
		Connections: req.Connections,
		DirectDial:  h.directDial,
		DirectUDP:   h.directUDP,
		OpenServer:  req.OpenServer,
		OpenBalanced: func(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error) {
			if h.virtualIPs[wireDst.Host] {
				wireDst.Host = "127.0.0.1"
			}
			return req.OpenBalanced(wireDst, routingHost, first)
		},
		DialUDPBalanced: func(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
			dg, err := req.DialUDPBalanced(func(src mux.Addr, payload []byte) {
				if src.Host == "127.0.0.1" {
					if virt, ok := h.portToVirt[src.Port]; ok {
						src.Host = virt
					}
				}
				recv(src, payload)
			})
			if err != nil {
				return nil, err
			}
			return &multiRewriteAttributedDatagrams{
				AttributedDatagrams: dg.(core.AttributedDatagrams),
				virtualIPs:          h.virtualIPs,
				portToVirt:          h.portToVirt,
			}, nil
		},
		ResolveStreamServer: req.ResolveStreamServer,
		ProcessResolver:     req.ProcessResolver,
	})
	if err != nil {
		_ = cliEnd.Close()
		_ = tunEnd.Close()
		return nil, err
	}
	h.st = st
	h.cliNet = newClientNetstack(h.t, cliEnd, netip.MustParsePrefix("10.0.0.2/24"), netip.Prefix{})
	return &appSplitTunSess{st: st, cliEnd: cliEnd, tunEnd: tunEnd, cliNet: h.cliNet}, nil
}

type appSplitTunSess struct {
	st     *Stack
	cliEnd *memTunEndpoint
	tunEnd *memTunEndpoint
	cliNet *clientNetstack
}

func (s *appSplitTunSess) Close() error {
	s.cliNet.Close()
	_ = s.st.Close()
	_ = s.cliEnd.Close()
	_ = s.tunEnd.Close()
	return nil
}
