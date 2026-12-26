package socks5

import (
	"context"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

func TestSOCKS5_SplitTunnelDirectTCP(t *testing.T) {
	// Local direct TCP echo server.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	defer echoLn.Close()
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
	echoAddr := echoLn.Addr().(*net.TCPAddr)

	for _, firstWait := range []time.Duration{0, 50 * time.Millisecond} {
		name := "sync"
		if firstWait > 0 {
			name = "optimistic"
		}
		t.Run(name, func(t *testing.T) {
			var tunnelCalls, directCalls atomic.Int32
			var trafficTx, trafficRx atomic.Int64

			srv := New(Config{
				Listen:        "127.0.0.1:0",
				FirstDataWait: firstWait,
				Dial: func(a mux.Addr, first []byte) (*mux.Stream, error) {
					tunnelCalls.Add(1)
					return nil, mux.ErrRefused
				},
				ShouldBypass: func(host string) bool {
					return host == "bypass.local" || host == "127.0.0.1"
				},
				DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
					directCalls.Add(1)
					// Route bypass.local to our local echo server.
					return (&net.Dialer{}).DialContext(ctx, network, echoAddr.String())
				},
				OnTraffic: func(tx, rx int64) {
					trafficTx.Add(tx)
					trafficRx.Add(rx)
				},
			})
			if err := srv.Listen(); err != nil {
				t.Fatalf("Listen: %v", err)
			}
			defer srv.Close()
			go func() { _ = srv.Serve() }()

			// 1. Bypassed domain must go via DirectDial, never tunnel Dial.
			conn := socksConnectDomain(t, srv.Addr().String(), "bypass.local", uint16(echoAddr.Port))
			defer conn.Close()
			if _, err := conn.Write([]byte("hello-direct")); err != nil {
				t.Fatalf("write direct: %v", err)
			}
			buf := make([]byte, len("hello-direct"))
			if _, err := io.ReadFull(conn, buf); err != nil {
				t.Fatalf("read direct: %v", err)
			}
			if string(buf) != "hello-direct" {
				t.Fatalf("got %q, want hello-direct", buf)
			}
			if directCalls.Load() != 1 || tunnelCalls.Load() != 0 {
				t.Fatalf("directCalls=%d tunnelCalls=%d, want 1 and 0", directCalls.Load(), tunnelCalls.Load())
			}
			if trafficTx.Load() == 0 || trafficRx.Load() == 0 {
				t.Fatalf("expected OnTraffic counters > 0, got tx=%d rx=%d", trafficTx.Load(), trafficRx.Load())
			}

			// 2. Non-bypassed domain must attempt tunnel Dial, not DirectDial.
			c2, err := net.Dial("tcp", srv.Addr().String())
			if err != nil {
				t.Fatalf("dial socks5: %v", err)
			}
			defer c2.Close()
			_, _ = c2.Write([]byte{5, 1, 0})
			var g [2]byte
			_, _ = io.ReadFull(c2, g[:])
			host := "tunneled.example"
			req := append([]byte{5, 1, 0, 3, byte(len(host))}, []byte(host)...)
			req = append(req, 0, 80)
			_, _ = c2.Write(req)
			var rep [10]byte
			_, _ = io.ReadFull(c2, rep[:])
			if firstWait > 0 {
				_, _ = c2.Write([]byte("x"))
			}
			deadline := time.Now().Add(2 * time.Second)
			for tunnelCalls.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if tunnelCalls.Load() != 1 {
				t.Fatalf("expected non-bypassed host to hit tunnel Dial once, got %d", tunnelCalls.Load())
			}
			if directCalls.Load() != 1 {
				t.Fatalf("expected directCalls to remain 1, got %d", directCalls.Load())
			}
		})
	}
}

func TestSOCKS5_SplitTunnelDirectUDP(t *testing.T) {
	// Local direct UDP echo server.
	udpEcho, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
	}
	defer udpEcho.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := udpEcho.ReadFromUDP(b)
			if err != nil {
				return
			}
			_, _ = udpEcho.WriteToUDP(append([]byte("direct:"), b[:n]...), from)
		}
	}()
	echoAddr := udpEcho.LocalAddr().(*net.UDPAddr)

	var tunnelUDPSends, directUDPOpens atomic.Int32
	srv := New(Config{
		Listen: "127.0.0.1:0",
		Dial: func(a mux.Addr, first []byte) (*mux.Stream, error) {
			return nil, mux.ErrRefused
		},
		UDP: func(recv func(src mux.Addr, payload []byte)) (Association, error) {
			return &splitSpyAssoc{onSend: func(dst mux.Addr, payload []byte) {
				tunnelUDPSends.Add(1)
			}}, nil
		},
		ShouldBypass: func(host string) bool {
			return host == "127.0.0.1"
		},
		DirectUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
			directUDPOpens.Add(1)
			return net.ListenUDP("udp4", nil)
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Serve() }()

	ctrl, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatalf("dial socks5: %v", err)
	}
	defer ctrl.Close()

	// Handshake + UDP ASSOCIATE.
	_, _ = ctrl.Write([]byte{5, 1, 0})
	var g [2]byte
	if _, err := io.ReadFull(ctrl, g[:]); err != nil {
		t.Fatalf("greeting: %v", err)
	}
	_, _ = ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	var rep [10]byte
	if _, err := io.ReadFull(ctrl, rep[:]); err != nil || rep[1] != 0 {
		t.Fatalf("UDP ASSOCIATE failed: rep=%v err=%v", rep, err)
	}
	relayPort := int(rep[8])<<8 | int(rep[9])
	relayAddr := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: relayPort}

	ucli, err := net.DialUDP("udp4", nil, relayAddr)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer ucli.Close()

	pkt, err := packUDP(mux.Addr{ATYP: 1, Host: "127.0.0.1", Port: uint16(echoAddr.Port)}, []byte("udp-ping"))
	if err != nil {
		t.Fatalf("packUDP: %v", err)
	}
	if _, err := ucli.Write(pkt); err != nil {
		t.Fatalf("write udp: %v", err)
	}
	_ = ucli.SetReadDeadline(time.Now().Add(2 * time.Second))
	rbuf := make([]byte, 2048)
	n, err := ucli.Read(rbuf)
	if err != nil {
		t.Fatalf("read udp reply: %v", err)
	}
	src, body, err := unpackUDP(rbuf[:n])
	if err != nil {
		t.Fatalf("unpackUDP: %v", err)
	}
	if string(body) != "direct:udp-ping" {
		t.Fatalf("got body %q, want direct:udp-ping (src=%+v)", body, src)
	}
	if directUDPOpens.Load() != 1 || tunnelUDPSends.Load() != 0 {
		t.Fatalf("directUDPOpens=%d tunnelUDPSends=%d, want 1 and 0", directUDPOpens.Load(), tunnelUDPSends.Load())
	}
}

type splitSpyAssoc struct {
	onSend func(mux.Addr, []byte)
}

func (f *splitSpyAssoc) Send(dst mux.Addr, payload []byte) error {
	if f.onSend != nil {
		f.onSend(dst, payload)
	}
	return nil
}

func (f *splitSpyAssoc) Close() error { return nil }

func socksConnectDomain(t *testing.T, proxyAddr, host string, port uint16) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial socks5 %s: %v", proxyAddr, err)
	}
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		t.Fatalf("greeting write: %v", err)
	}
	var g [2]byte
	if _, err := io.ReadFull(conn, g[:]); err != nil || g[1] != 0 {
		t.Fatalf("greeting reply: %v err=%v", g, err)
	}
	req := make([]byte, 0, 7+len(host))
	req = append(req, 5, 1, 0, 3, byte(len(host)))
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("connect write: %v", err)
	}
	var rep [10]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil || rep[1] != 0 {
		t.Fatalf("connect reply for %s:%s failed: rep=%v err=%v", host, strconv.Itoa(int(port)), rep, err)
	}
	return conn
}
