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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
)

func startEchoTCPServer(t *testing.T) (*net.TCPAddr, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var hits atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr), &hits
}

func startEchoUDPServer(t *testing.T) (*net.UDPAddr, *atomic.Int64) {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen echo udp: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	var hits atomic.Int64
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			hits.Add(1)
			_, _ = pc.WriteToUDP(buf[:n], from)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr), &hits
}

func startTestProtoMServer(t *testing.T) (string, *testkit.Server) {
	t.Helper()
	var user testkit.User
	var secret [32]byte
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])
	_, _ = rand.Read(secret[:])
	epoch := "appsplit-e2e-epoch"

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
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	link := fmt.Sprintf("protom://%x:%x@%s?secret=%x&epoch=%s#ExitA",
		user.ID[:], user.PSK[:], srv.Addr().String(), secret[:], epoch)
	return link, srv
}

func socks5ConnectEcho(t *testing.T, socksAddr string, dst *net.TCPAddr, payload string) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", socksAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial socks5: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))

	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	greet := make([]byte, 2)
	if _, err := io.ReadFull(c, greet); err != nil || greet[1] != 0 {
		t.Fatalf("socks5 greeting: %v %v", greet, err)
	}
	req := []byte{5, 1, 0, 1}
	req = append(req, dst.IP.To4()...)
	req = binary.BigEndian.AppendUint16(req, uint16(dst.Port))
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c, rep); err != nil || rep[1] != 0 {
		t.Fatalf("socks5 connect reply: %v %v", rep, err)
	}
	if _, err := c.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("socks5 echo read: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("socks5 echo = %q, want %q", string(got), payload)
	}
}

func httpConnectEcho(t *testing.T, httpAddr string, dst *net.TCPAddr, payload string) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", httpAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial httpproxy: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))

	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dst.String(), dst.String())
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("http connect response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("http connect status = %d, want 200", resp.StatusCode)
	}
	if _, err := c.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(br, got); err != nil {
		t.Fatalf("http connect echo read: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("http connect echo = %q, want %q", string(got), payload)
	}
}

func socks5UDPEcho(t *testing.T, socksAddr string, dst *net.UDPAddr, payload string) {
	t.Helper()
	ctrl, err := net.DialTimeout("tcp4", socksAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial socks5 udp ctrl: %v", err)
	}
	defer ctrl.Close()
	_, _ = ctrl.Write([]byte{5, 1, 0})
	g := make([]byte, 2)
	if _, err := io.ReadFull(ctrl, g); err != nil || g[1] != 0 {
		t.Fatalf("socks5 udp greeting: %v %v", g, err)
	}
	_, _ = ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(ctrl, rep); err != nil || rep[1] != 0 {
		t.Fatalf("socks5 udp associate reply: %v %v", rep, err)
	}
	relayPort := int(binary.BigEndian.Uint16(rep[8:10]))
	uc, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: relayPort})
	if err != nil {
		t.Fatalf("dial udp relay: %v", err)
	}
	defer uc.Close()

	pkt := []byte{0, 0, 0, 1}
	pkt = append(pkt, dst.IP.To4()...)
	pkt = binary.BigEndian.AppendUint16(pkt, uint16(dst.Port))
	pkt = append(pkt, []byte(payload)...)
	if _, err := uc.Write(pkt); err != nil {
		t.Fatal(err)
	}
	_ = uc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1024)
	n, err := uc.Read(buf)
	if err != nil || n < 10 {
		t.Fatalf("socks5 udp read: n=%d err=%v", n, err)
	}
	if string(buf[10:n]) != payload {
		t.Fatalf("socks5 udp echo = %q, want %q", string(buf[10:n]), payload)
	}
}

func TestEngine_AppSplit_ExcludeAndInclude_SOCKS5AndHTTPProxy(t *testing.T) {
	link, exitSrv := startTestProtoMServer(t)
	tcpEcho, _ := startEchoTCPServer(t)
	udpEcho, _ := startEchoUDPServer(t)

	var currentAppMu sync.Mutex
	currentApp := "/usr/bin/firefox"
	setApp := func(app string) {
		currentAppMu.Lock()
		currentApp = app
		currentAppMu.Unlock()
	}
	resolver := func(network string, src, dst netip.AddrPort) (string, bool) {
		currentAppMu.Lock()
		defer currentAppMu.Unlock()
		return currentApp, currentApp != ""
	}

	// 1. EXCLUDE mode: firefox -> Direct, curl -> Proxy (SOCKS5 TCP, HTTP CONNECT, SOCKS5 UDP).
	var directDialCount atomic.Int64
	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, err := eng.Start(ctx, core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileName: "AppSplit-Exclude",
		Config: &config.Client{
			SOCKS5: "127.0.0.1:0",
			HTTP:   "127.0.0.1:0",
			Links:  []string{link},
		},
		Routing: &core.RoutingConfig{
			Rules: []core.RouteRule{
				{
					ID:     "app-exclude",
					Name:   "App Split Exclude",
					Apps:   []string{"firefox"},
					Action: core.RouteActionDirect,
				},
			},
			DefaultAction: core.RouteActionProxy,
		},
		Hooks: core.SocketHooks{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == tcpEcho.String() {
					directDialCount.Add(1)
				}
				var d net.Dialer
				return d.DialContext(ctx, network, addr)
			},
		},
		ProcessResolver: resolver,
	})
	if err != nil {
		t.Fatalf("Engine.Start(exclude): %v", err)
	}
	snap := eng.Snapshot()

	// Excluded app (firefox) -> Direct via SOCKS5 TCP, HTTP CONNECT, and SOCKS5 UDP!
	setApp("/usr/lib/firefox/firefox")
	udpBefore := exitSrv.MetricsSnapshot().UDPPacketsTX
	socks5ConnectEcho(t, snap.SOCKS5Addr, tcpEcho, "ff-socks-direct")
	httpConnectEcho(t, snap.HTTPAddr, tcpEcho, "ff-http-direct")
	socks5UDPEcho(t, snap.SOCKS5Addr, udpEcho, "ff-udp-direct")

	if got := directDialCount.Load(); got != 2 {
		t.Fatalf("expected 2 direct TCP dials for excluded firefox (SOCKS5+HTTP), got %d", got)
	}
	if exitSrv.MetricsSnapshot().UDPPacketsTX != udpBefore {
		t.Fatalf("excluded firefox UDP must NOT hit protoM exit server")
	}

	// Non-excluded app (curl) -> Proxy via SOCKS5 TCP, HTTP CONNECT, and SOCKS5 UDP!
	setApp("/usr/bin/curl")
	directBefore := directDialCount.Load()
	socks5ConnectEcho(t, snap.SOCKS5Addr, tcpEcho, "curl-socks-proxy")
	httpConnectEcho(t, snap.HTTPAddr, tcpEcho, "curl-http-proxy")
	socks5UDPEcho(t, snap.SOCKS5Addr, udpEcho, "curl-udp-proxy")

	if directDialCount.Load() != directBefore {
		t.Fatalf("non-excluded curl must NOT use direct TCP dial")
	}
	if exitSrv.MetricsSnapshot().UDPPacketsTX <= udpBefore {
		t.Fatalf("non-excluded curl UDP must route via protoM exit server")
	}

	// Verify ConnectionRecord.App & Outbound attribution in Engine.Connections().
	// Balanced UDP records get their confirmed exit just after the datagram is
	// sent, so observe the attribution with a finite deadline instead of
	// assuming the echo reply implies the post-Send update already ran.
	readExcludeAttribution := func() (ffTCP, ffUDP, curlTCP, curlUDP bool) {
		for _, rec := range eng.Connections() {
			if rec.App == "/usr/lib/firefox/firefox" && rec.Outbound == "direct" && rec.Rule == "App Split Exclude" {
				if rec.Network == "tcp" {
					ffTCP = true
				} else if rec.Network == "udp" {
					ffUDP = true
				}
			}
			if rec.App == "/usr/bin/curl" && rec.Outbound == "ExitA" {
				if rec.Network == "tcp" {
					curlTCP = true
				} else if rec.Network == "udp" {
					curlUDP = true
				}
			}
		}
		return
	}
	var sawFFDirectTCP, sawFFDirectUDP, sawCurlProxyTCP, sawCurlProxyUDP bool
	waitForCondition(3*time.Second, func() bool {
		sawFFDirectTCP, sawFFDirectUDP, sawCurlProxyTCP, sawCurlProxyUDP = readExcludeAttribution()
		return sawFFDirectTCP && sawFFDirectUDP && sawCurlProxyTCP && sawCurlProxyUDP
	})
	if !sawFFDirectTCP || !sawFFDirectUDP || !sawCurlProxyTCP || !sawCurlProxyUDP {
		t.Fatalf("missing App attribution in Exclude connections (ffTCP=%t ffUDP=%t curlTCP=%t curlUDP=%t): %+v",
			sawFFDirectTCP, sawFFDirectUDP, sawCurlProxyTCP, sawCurlProxyUDP, eng.Connections())
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = eng.Stop(stopCtx)
	stopCancel()

	// 2. INCLUDE mode: DefaultAction=direct, only telegram.exe goes Proxy!
	directDialCount.Store(0)
	meta := profiles.ProfileMeta{
		DefaultRouteAction: profiles.RouteActionDirect,
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitInclude,
			Apps: []string{"telegram.exe"},
		},
	}
	include := routingcompile.BuildDesktopCoreRoutingConfig(meta, core.SplitTunnelConfig{}, nil)
	engInc := core.NewEngine()
	_, err = engInc.Start(ctx, core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileName: "AppSplit-Include",
		Config: &config.Client{
			SOCKS5: "127.0.0.1:0",
			HTTP:   "127.0.0.1:0",
			Links:  []string{link},
		},
		Routing: &include,
		Hooks: core.SocketHooks{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == tcpEcho.String() {
					directDialCount.Add(1)
				}
				var d net.Dialer
				return d.DialContext(ctx, network, addr)
			},
		},
		ProcessResolver: resolver,
	})
	if err != nil {
		t.Fatalf("Engine.Start(include): %v", err)
	}
	defer func() {
		sc, scCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scCancel()
		_ = engInc.Stop(sc)
	}()
	snapInc := engInc.Snapshot()

	// Included app (Telegram) -> Proxy!
	setApp(`C:\Users\alice\AppData\Roaming\Telegram Desktop\Telegram.exe`)
	socks5ConnectEcho(t, snapInc.SOCKS5Addr, tcpEcho, "tg-proxy")
	udpBefore = exitSrv.MetricsSnapshot().UDPPacketsTX
	socks5UDPEcho(t, snapInc.SOCKS5Addr, udpEcho, "tg-udp-proxy")
	if exitSrv.MetricsSnapshot().UDPPacketsTX <= udpBefore {
		t.Fatal("included Telegram UDP must use the exit server")
	}
	if directDialCount.Load() != 0 {
		t.Fatalf("included Telegram must go Proxy, not Direct")
	}

	// A matching destination rule must not enroll an unselected app.
	meta.RoutingRules = []profiles.RouteRule{{
		ID: "loopback-proxy", Enabled: true, MatchType: profiles.RouteMatchCIDR,
		Value: "127.0.0.1/32", Action: profiles.RouteActionProxy,
	}}
	include = routingcompile.BuildDesktopCoreRoutingConfig(meta, core.SplitTunnelConfig{}, nil)
	if _, err := engInc.ReloadRouting(&include, core.SplitTunnelConfig{}); err != nil {
		t.Fatalf("reload include policy: %v", err)
	}
	udpBefore = exitSrv.MetricsSnapshot().UDPPacketsTX
	setApp(`C:\Windows\System32\notepad.exe`)
	httpConnectEcho(t, snapInc.HTTPAddr, tcpEcho, "note-direct")
	socks5UDPEcho(t, snapInc.SOCKS5Addr, udpEcho, "note-udp-direct")
	if exitSrv.MetricsSnapshot().UDPPacketsTX != udpBefore {
		t.Fatal("unselected notepad UDP must not use the exit server")
	}
	if directDialCount.Load() != 1 {
		t.Fatalf("non-included notepad.exe must go Direct, got direct dials=%d", directDialCount.Load())
	}

	readIncludeAttribution := func() (tgProxy, noteDirect bool) {
		for _, rec := range engInc.Connections() {
			if strings.Contains(strings.ToLower(rec.App), "telegram.exe") && rec.Outbound == "ExitA" {
				tgProxy = true
			}
			if strings.Contains(strings.ToLower(rec.App), "notepad.exe") && rec.Outbound == "direct" {
				noteDirect = true
			}
		}
		return
	}
	var sawTGProxy, sawNoteDirect bool
	waitForCondition(3*time.Second, func() bool {
		sawTGProxy, sawNoteDirect = readIncludeAttribution()
		return sawTGProxy && sawNoteDirect
	})
	if !sawTGProxy || !sawNoteDirect {
		t.Fatalf("missing App attribution in Include connections (tg=%t note=%t): %+v", sawTGProxy, sawNoteDirect, engInc.Connections())
	}
}

func TestEngine_DesktopDefaultProcessResolver_RealLinuxProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-specific live socket process attribution test")
	}

	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	exeBase := filepath.Base(exePath)

	link, _ := startTestProtoMServer(t)
	tcpEcho, _ := startEchoTCPServer(t)

	var directDials atomic.Int64
	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Notice ProcessResolver is NIL: Desktop Engine auto-defaults to platform.ResolveSocketProcess!
	_, err = eng.Start(ctx, core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileName: "Live-Desktop-AppSplit",
		Config: &config.Client{
			SOCKS5: "127.0.0.1:0",
			Links:  []string{link},
		},
		Routing: &core.RoutingConfig{
			Rules: []core.RouteRule{
				{
					ID:     "exclude-self",
					Name:   "Exclude Test Binary",
					Apps:   []string{exeBase},
					Action: core.RouteActionDirect,
				},
			},
			DefaultAction: core.RouteActionProxy,
		},
		Hooks: core.SocketHooks{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == tcpEcho.String() {
					directDials.Add(1)
				}
				var d net.Dialer
				return d.DialContext(ctx, network, addr)
			},
		},
	})
	if err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() {
		sc, scCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scCancel()
		_ = eng.Stop(sc)
	}()

	socks5ConnectEcho(t, eng.Snapshot().SOCKS5Addr, tcpEcho, "live-self-direct")
	if directDials.Load() != 1 {
		t.Fatalf("expected live desktop default ProcessResolver to match %q and route Direct (directDials=%d)", exeBase, directDials.Load())
	}

	sawSelf := false
	waitForCondition(3*time.Second, func() bool {
		sawSelf = false
		for _, rec := range eng.Connections() {
			if rec.Outbound == "direct" && rec.Rule == "Exclude Test Binary" && strings.HasSuffix(rec.App, exeBase) {
				sawSelf = true
				break
			}
		}
		return sawSelf
	})
	if !sawSelf {
		t.Fatalf("expected live ConnectionRecord.App ending with %q, got %+v", exeBase, eng.Connections())
	}
}

func waitForCondition(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}
