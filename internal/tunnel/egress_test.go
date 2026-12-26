package tunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	netx "github.com/dracula-q/protoM/apis/network"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/internal/balance"
)

// A SOCKS exit which only echoes requests to the original IP, never to the
// sniffed hostname. Nothing on the host network is dialed.
func tunEgressProxy(t *testing.T, tcpOnly bool) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveEgressTestConn(c, tcpOnly)
		}
	}()
	return ln.Addr().String()
}

func serveEgressTestConn(c net.Conn, tcpOnly bool) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	var hdr [3]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr != [3]byte{5, 1, 0} {
		return
	}
	_, _ = c.Write([]byte{5, 0})
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return
	}
	_, host, _, port, err := netx.ReadSOCKS5Addr(c)
	if err != nil {
		return
	}
	rep := []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 1}
	if hdr[1] == 1 {
		_, _ = c.Write(rep)
		if host == "203.0.113.42" {
			_, _ = io.Copy(c, c)
		} else if host == "192.0.2.53" && port == 53 {
			var size [2]byte
			if _, err := io.ReadFull(c, size[:]); err != nil {
				return
			}
			query := make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(c, query); err != nil {
				return
			}
			resp := buildDNSResponse(query, false)
			_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(resp))), resp...))
		}
		return
	}
	if hdr[1] != 3 {
		return
	}
	if tcpOnly {
		rep[1] = netx.SOCKS5RepCmdNotSupported
		_, _ = c.Write(rep)
		return
	}
	relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer relay.Close()
	binary.BigEndian.PutUint16(rep[8:], uint16(relay.LocalAddr().(*net.UDPAddr).Port))
	_, _ = c.Write(rep)
	go func() { _, _ = io.Copy(io.Discard, c); relay.Close() }()
	buf := make([]byte, 65535)
	for {
		n, src, err := relay.ReadFromUDP(buf)
		if err != nil {
			return
		}
		atyp, host, _, port, p, err := netx.ParseSOCKS5UDPHeader(buf[:n])
		if err != nil {
			continue
		}
		// DNS must arrive via CONNECT even if UDP ASSOCIATE works.
		if host != "203.0.113.42" {
			continue
		}
		frame, _ := netx.EncodeSOCKS5UDPDatagram(atyp, host, port, p)
		_, _ = relay.WriteToUDP(frame, src)
	}
}

// No client routing rules, no client-side sniffing and no hostname on the
// wire. The fallback REJECT makes any missed server-side rule observable.
func TestTUNEgress(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		tunnel, tcpDNS, tcpOnly bool
	}{
		{name: "udp"}, {name: "udp-over-tcp", tunnel: true}, {name: "tcp-dns", tcpDNS: true},
		{name: "tcp-only-proxy", tcpOnly: true}, {name: "tcp-only-proxy-tunnel", tcpOnly: true, tunnel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := testkit.User{ID: [8]byte{1}, PSK: [32]byte{1}}
			srv, err := testkit.NewServer(testkit.ServerConfig{
				Users: []testkit.User{user}, Epoch: "tun-egress", Listen: "127.0.0.1:0", UDPListen: "127.0.0.1:0",
				AllowPrivate: true, OutboundSOCKS5: tunEgressProxy(t, tc.tcpOnly),
				Egress: &testkit.EgressConfig{Rules: []testkit.EgressRule{
					{IPRanges: []string{"192.0.2.53"}, Action: "PROXY"},
					{DomainNames: []string{"warp.test"}, Action: "PROXY"},
					{IPRanges: []string{"*"}, Action: "REJECT"},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err = srv.Listen(); err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			go srv.Serve()
			client := testkit.NewClient(testkit.ClientConfig{User: user, Epoch: "tun-egress", Server: srv.Addr().String(), DisableUDP: tc.tunnel, ConnectTimeout: 3 * time.Second})
			bal, err := balance.New([]balance.Backend{balance.FromClient(client)}, balance.Options{Mode: balance.ModeSingle})
			if err != nil {
				t.Fatal(err)
			}
			defer bal.Close()
			left, right := newMemTunPair(1400)
			stack, err := New(right, bal, Config{MTU: 1400, DNSAddr: netip.MustParseAddr("198.18.0.2"), UpstreamDNS: "192.0.2.53:53"})
			if err != nil {
				t.Fatal(err)
			}
			defer stack.Close()
			app := newClientNetstack(t, left, netip.MustParsePrefix("198.18.0.1/24"), netip.Prefix{})
			defer app.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			tcp := func(dst string, payload []byte, want []byte) {
				t.Helper()
				conn, err := app.dialTCP(ctx, dst)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				if _, err = conn.Write(payload[:3]); err != nil {
					t.Fatal(err)
				}
				time.Sleep(10 * time.Millisecond)
				if _, err = conn.Write(payload[3:]); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, max(len(want), 1))
				_, err = io.ReadFull(conn, buf)
				if want == nil {
					if err == nil || netTimeout(err) {
						t.Fatalf("expected stream rejection, got %v", err)
					}
					return
				}
				if err != nil || !bytes.Equal(buf, want) {
					t.Fatalf("TCP %s: missing or altered reply, err=%v", dst, err)
				}
			}
			udp := func(dst string, payload, want []byte) {
				t.Helper()
				conn, err := app.dialUDP(dst)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				if _, err = conn.Write(payload); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, 1500)
				n, from, err := conn.ReadFrom(buf)
				if err != nil || from.String() != dst || !bytes.Equal(buf[:n], want) {
					t.Fatalf("UDP %s: from=%v reply=%x err=%v", dst, from, buf[:n], err)
				}
			}
			hello := captureClientHello(t, "www.warp.test")
			tcp("203.0.113.42:443", hello, hello)
			http := []byte("GET / HTTP/1.1\r\nHost: www.warp.test:80\r\n\r\n")
			tcp("203.0.113.42:80", http, http)
			query := buildDNSQuery(123, "www.warp.test", 1)
			resp := buildDNSResponse(query, false)
			if tc.tcpDNS {
				frame := func(p []byte) []byte { return append(binary.BigEndian.AppendUint16(nil, uint16(len(p))), p...) }
				tcp("198.18.0.2:53", frame(query), frame(resp))
			} else {
				udp("198.18.0.2:53", query, resp)
			}
			if !tc.tcpOnly {
				udp("203.0.113.42:443", []byte("udp"), []byte("udp"))
			}
			tcp("203.0.113.42:9000", []byte("opaque"), []byte("opaque"))
			// A different HTTP host on this shared IP must outrank the cached name.
			tcp("203.0.113.42:80", []byte("GET / HTTP/1.1\r\nHost: other.test\r\n\r\n"), nil)
		})
	}
}

func netTimeout(err error) bool {
	e, ok := err.(net.Error)
	return ok && e.Timeout()
}
