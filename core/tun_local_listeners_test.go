package core_test

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
)

type noLocalListenerTunHook struct{}

type noLocalListenerTunSession struct{}

func (noLocalListenerTunHook) Start(context.Context, core.TunStartRequest) (core.TunSession, error) {
	return noLocalListenerTunSession{}, nil
}

func (noLocalListenerTunSession) Close() error { return nil }

func reserveLocalListenerTestPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve loopback port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func assertLocalListenerClosed(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("unexpected listener accepted connection at %s", addr)
	}
}

func assertPortCanBind(t *testing.T, addr string) {
	t.Helper()
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatalf("port %s unexpectedly held: %v", addr, err)
	}
	_ = ln.Close()
}

func TestModeTUNSkipsConfiguredLocalListenersAndModeLocalStillBinds(t *testing.T) {
	u, sec := randomKeys(t)
	link := makeTestLink("no-listener-entry", "203.0.113.90:443", u.ID, u.PSK, sec)

	// 1. Even when profile proxy ports are occupied by unrelated services,
	// ModeTUN + SkipLocalListeners must start without binding or failing on them.
	socksSentinel, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen socks sentinel: %v", err)
	}
	defer socksSentinel.Close()
	httpSentinel, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen http sentinel: %v", err)
	}
	defer httpSentinel.Close()

	occupiedCfg := &config.Client{
		SOCKS5: socksSentinel.Addr().String(),
		HTTP:   httpSentinel.Addr().String(),
		Links:  []string{link.String()},
	}
	eng := core.NewEngine()
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		ProfileID:          "tun-no-listener-occupied",
		Config:             occupiedCfg,
		SkipLocalListeners: true,
		TunHook:            noLocalListenerTunHook{},
	}); err != nil {
		t.Fatalf("TUN skip start failed on occupied configured proxy ports: %v", err)
	}
	snap := eng.Snapshot()
	if snap.State != core.StateRunning || snap.Mode != core.ModeTUN {
		t.Fatalf("expected running TUN session, got %+v", snap)
	}
	if snap.SOCKS5Addr != "" || snap.HTTPAddr != "" {
		t.Fatalf("TUN session exposed local listeners: socks5=%q http=%q", snap.SOCKS5Addr, snap.HTTPAddr)
	}
	for _, sentinel := range []net.Listener{socksSentinel, httpSentinel} {
		conn, derr := net.DialTimeout("tcp", sentinel.Addr().String(), time.Second)
		if derr != nil {
			t.Fatalf("sentinel %s unreachable while TUN running: %v", sentinel.Addr(), derr)
		}
		_ = conn.Close()
	}
	if err := eng.Stop(context.Background()); err != nil {
		t.Fatalf("Stop occupied TUN: %v", err)
	}

	// 2. With free loopback SOCKS5/HTTP ports from the profile, ModeTUN skip
	// leaves both ports unbound and refuses local TCP connections.
	socksAddr := reserveLocalListenerTestPort(t)
	httpAddr := reserveLocalListenerTestPort(t)
	freeCfg := &config.Client{
		SOCKS5: socksAddr,
		HTTP:   httpAddr,
		Links:  []string{link.String()},
	}
	eng2 := core.NewEngine()
	if _, err := eng2.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		ProfileID:          "tun-no-listener-free",
		Config:             freeCfg,
		SkipLocalListeners: true,
		TunHook:            noLocalListenerTunHook{},
	}); err != nil {
		t.Fatalf("TUN skip start failed with free configured proxy ports: %v", err)
	}
	snap2 := eng2.Snapshot()
	if snap2.SOCKS5Addr != "" || snap2.HTTPAddr != "" {
		t.Fatalf("TUN session exposed local listeners: socks5=%q http=%q", snap2.SOCKS5Addr, snap2.HTTPAddr)
	}
	for _, addr := range []string{socksAddr, httpAddr} {
		assertLocalListenerClosed(t, addr)
		assertPortCanBind(t, addr)
	}
	if err := eng2.Stop(context.Background()); err != nil {
		t.Fatalf("Stop free TUN: %v", err)
	}

	// 3. Standalone desktop-style ModeLocal remains unchanged: explicit profile
	// SOCKS5/HTTP listeners still bind, accept local clients, and close on Stop.
	localSocksAddr := reserveLocalListenerTestPort(t)
	localHTTPAddr := reserveLocalListenerTestPort(t)
	localCfg := &config.Client{
		SOCKS5: localSocksAddr,
		HTTP:   localHTTPAddr,
		Links:  []string{link.String()},
	}
	eng3 := core.NewEngine()
	if _, err := eng3.Start(context.Background(), core.StartRequest{
		Mode:   core.ModeLocal,
		Config: localCfg,
	}); err != nil {
		t.Fatalf("ModeLocal Start: %v", err)
	}
	snap3 := eng3.Snapshot()
	if snap3.SOCKS5Addr != localSocksAddr || snap3.HTTPAddr != localHTTPAddr {
		t.Fatalf("ModeLocal listeners = socks5:%q http:%q, want %q %q", snap3.SOCKS5Addr, snap3.HTTPAddr, localSocksAddr, localHTTPAddr)
	}
	socksConn, err := net.DialTimeout("tcp", localSocksAddr, time.Second)
	if err != nil {
		t.Fatalf("ModeLocal SOCKS5 listener not accepting: %v", err)
	}
	_ = socksConn.SetDeadline(time.Now().Add(time.Second))
	if _, err := socksConn.Write([]byte{5, 1, 0}); err != nil {
		_ = socksConn.Close()
		t.Fatalf("write SOCKS5 greeting: %v", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(socksConn, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
		_ = socksConn.Close()
		t.Fatalf("ModeLocal SOCKS5 greeting reply = %x, %v; want 0500", reply, err)
	}
	_ = socksConn.Close()
	httpConn, err := net.DialTimeout("tcp", localHTTPAddr, time.Second)
	if err != nil {
		t.Fatalf("ModeLocal HTTP listener not accepting: %v", err)
	}
	_ = httpConn.Close()
	if err := eng3.Stop(context.Background()); err != nil {
		t.Fatalf("ModeLocal Stop: %v", err)
	}
	for _, addr := range []string{localSocksAddr, localHTTPAddr} {
		assertPortCanBind(t, addr)
	}
}
