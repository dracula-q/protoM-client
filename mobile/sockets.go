package mobile

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
)

var errSocketProtectFailed = errors.New("mobile: VpnService.protect rejected outbound socket")

// socketTracker records active outbound transport TCP connections and UDP
// sockets so NotifyNetworkChanged can force immediate reconnection over the
// new physical network without tearing down the TUN interface or session.
type socketTracker struct {
	mu       sync.Mutex
	tcpConns map[*trackedConn]struct{}
	udpConns map[*net.UDPConn]struct{}
}

func newSocketTracker() *socketTracker {
	return &socketTracker{
		tcpConns: make(map[*trackedConn]struct{}),
		udpConns: make(map[*net.UDPConn]struct{}),
	}
}

func (t *socketTracker) trackTCP(c net.Conn) net.Conn {
	if t == nil || c == nil {
		return c
	}
	tc := &trackedConn{Conn: c, tracker: t}
	t.mu.Lock()
	t.tcpConns[tc] = struct{}{}
	t.mu.Unlock()
	return tc
}

func (t *socketTracker) untrackTCP(tc *trackedConn) {
	if t == nil || tc == nil {
		return
	}
	t.mu.Lock()
	delete(t.tcpConns, tc)
	t.mu.Unlock()
}

func isUDPConnClosed(c *net.UDPConn) bool {
	if c == nil {
		return true
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return true
	}
	if err := raw.Control(func(uintptr) {}); err != nil {
		return true
	}
	return false
}

func (t *socketTracker) trackUDP(c *net.UDPConn) {
	if t == nil || c == nil {
		return
	}
	t.mu.Lock()
	if len(t.udpConns) >= 32 {
		for uc := range t.udpConns {
			if isUDPConnClosed(uc) {
				delete(t.udpConns, uc)
			}
		}
	}
	t.udpConns[c] = struct{}{}
	t.mu.Unlock()
}

// ResetAll closes all currently tracked outbound transport sockets and returns
// how many sockets were closed.
func (t *socketTracker) ResetAll() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	tcps := make([]*trackedConn, 0, len(t.tcpConns))
	for tc := range t.tcpConns {
		tcps = append(tcps, tc)
	}
	udps := make([]*net.UDPConn, 0, len(t.udpConns))
	for uc := range t.udpConns {
		udps = append(udps, uc)
	}
	t.tcpConns = make(map[*trackedConn]struct{})
	t.udpConns = make(map[*net.UDPConn]struct{})
	t.mu.Unlock()

	for _, tc := range tcps {
		_ = tc.Conn.Close()
	}
	for _, uc := range udps {
		_ = uc.Close()
	}
	return len(tcps) + len(udps)
}

type trackedConn struct {
	net.Conn
	tracker   *socketTracker
	closeOnce sync.Once
	closeErr  error
}

func (tc *trackedConn) Close() error {
	tc.closeOnce.Do(func() {
		tc.tracker.untrackTCP(tc)
		tc.closeErr = tc.Conn.Close()
	})
	return tc.closeErr
}

// buildSocketHooks wires PlatformBridge.ProtectFD and PlatformBridge.ResolveHost
// into core.SocketHooks so every outbound TCP and UDP socket (including
// reconnects, rotations, probes, and diagnostics) is protected before connect/send
// and resolves server hostnames on the underlying physical network.
func buildSocketHooks(bridge PlatformBridge, tracker *socketTracker) core.SocketHooks {
	return buildSocketHooksWithPolicy(bridge, tracker, nil)
}

// buildSocketHooksWithPolicy is buildSocketHooks with an optional live
// protection policy. It is used by on-demand probes and diagnostics, which may
// legitimately run before the VPN interface exists:
//
//   - When requireProtection is nil, protection is always mandatory (active VPN
//     and session transport behavior stays strict).
//   - When requireProtection returns false, no VPN interface is active and
//     VpnService.protect() may be unavailable; the socket is allowed without
//     calling ProtectFD.
//   - When requireProtection returns true, ProtectFD is mandatory. A false
//     result (or a missing bridge) fails socket creation with
//     errSocketProtectFailed; callers never fall back to an unprotected socket.
func buildSocketHooksWithPolicy(
	bridge PlatformBridge,
	tracker *socketTracker,
	requireProtection func() bool,
) core.SocketHooks {
	protectControl := func(network, address string, c syscall.RawConn) error {
		if requireProtection != nil && !requireProtection() {
			return nil
		}
		if bridge == nil {
			if requireProtection != nil {
				// Protection is mandatory while the VPN session is active.
				return errSocketProtectFailed
			}
			return nil
		}
		var protectErr error
		ctrlErr := c.Control(func(fd uintptr) {
			if !bridge.ProtectFD(int32(fd)) {
				protectErr = errSocketProtectFailed
			}
		})
		if ctrlErr != nil {
			return ctrlErr
		}
		return protectErr
	}

	return core.SocketHooks{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialer := &net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
				ControlContext: func(ctx context.Context, network, address string, c syscall.RawConn) error {
					return protectControl(network, address, c)
				},
			}

			host, port, splitErr := net.SplitHostPort(addr)
			if splitErr == nil && net.ParseIP(host) == nil && bridge != nil {
				if ips := resolveHostAll(bridge, host); len(ips) > 0 {
					var lastErr error
					for _, ip := range ips {
						if err := ctx.Err(); err != nil {
							return nil, err
						}
						target := net.JoinHostPort(ip.String(), port)
						conn, err := dialer.DialContext(ctx, network, target)
						if err == nil {
							return tracker.trackTCP(conn), nil
						}
						lastErr = err
						if errors.Is(err, errSocketProtectFailed) {
							return nil, err
						}
					}
					return nil, lastErr
				}
			}

			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return tracker.trackTCP(conn), nil
		},

		ListenUDP: func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
			lc := net.ListenConfig{
				Control: protectControl,
			}
			if network == "" {
				network = "udp"
			}
			pc, err := lc.ListenPacket(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			uc, ok := pc.(*net.UDPConn)
			if !ok {
				_ = pc.Close()
				return nil, fmt.Errorf("mobile: unexpected packet conn type %T", pc)
			}
			tracker.trackUDP(uc)
			return uc, nil
		},

		ResolveIP: func(ctx context.Context, host string) (net.IP, error) {
			trimmed := strings.TrimSpace(host)
			if ip := net.ParseIP(trimmed); ip != nil {
				return ip, nil
			}
			if bridge != nil {
				if ips := resolveHostAll(bridge, trimmed); len(ips) > 0 {
					return ips[0], nil
				}
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, trimmed)
			if err != nil {
				return nil, err
			}
			for _, a := range addrs {
				if v4 := a.IP.To4(); v4 != nil {
					return v4, nil
				}
			}
			if len(addrs) > 0 {
				return addrs[0].IP, nil
			}
			return nil, fmt.Errorf("mobile: no IP addresses resolved for host")
		},

		ResolveIPs: func(ctx context.Context, host string) ([]net.IP, error) {
			trimmed := strings.TrimSpace(host)
			if ip := net.ParseIP(trimmed); ip != nil {
				return []net.IP{ip}, nil
			}
			if bridge != nil {
				if ips := resolveHostAll(bridge, trimmed); len(ips) > 0 {
					return ips, nil
				}
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, trimmed)
			if err != nil {
				return nil, err
			}
			var v4s, v6s []net.IP
			for _, a := range addrs {
				if v4 := a.IP.To4(); v4 != nil {
					v4s = append(v4s, v4)
				} else if len(a.IP) > 0 {
					v6s = append(v6s, a.IP)
				}
			}
			out := append(v4s, v6s...)
			if len(out) == 0 {
				return nil, fmt.Errorf("mobile: no IP addresses resolved for host")
			}
			return out, nil
		},
	}
}

func resolveHostAll(bridge PlatformBridge, host string) []net.IP {
	if bridge == nil || strings.TrimSpace(host) == "" {
		return nil
	}
	raw, err := bridge.ResolveHost(host)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var v4s, v6s []net.IP
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		ip := net.ParseIP(p)
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			v4s = append(v4s, v4)
		} else {
			v6s = append(v6s, ip)
		}
	}
	return append(v4s, v6s...)
}

// countingPacketDevice wraps a platform.TunDevice to report monotonic
// application payload bytes (excluding IP/TCP/UDP headers and transport framing)
// to core.Engine without altering FD ownership semantics.
type countingPacketDevice struct {
	dev       platform.TunDevice
	onPayload func(tx, rx int64)
}

func (c *countingPacketDevice) ReadPacket(buf []byte) (int, error) {
	n, err := c.dev.ReadPacket(buf)
	if n > 0 && c.onPayload != nil {
		if pay := ipPayloadLen(buf[:n]); pay > 0 {
			c.onPayload(int64(pay), 0)
		}
	}
	return n, err
}

func (c *countingPacketDevice) WritePacket(pkt []byte) (int, error) {
	n, err := c.dev.WritePacket(pkt)
	if n > 0 && c.onPayload != nil {
		if pay := ipPayloadLen(pkt[:n]); pay > 0 {
			c.onPayload(0, int64(pay))
		}
	}
	return n, err
}

func (c *countingPacketDevice) MTU() int     { return c.dev.MTU() }
func (c *countingPacketDevice) Close() error { return c.dev.Close() }

// ipPayloadLen computes the L4 application payload size of an IPv4/IPv6 packet.
func ipPayloadLen(pkt []byte) int {
	if len(pkt) < 20 {
		return 0
	}
	ver := pkt[0] >> 4
	var ipHdr int
	var proto byte
	switch ver {
	case 4:
		ipHdr = int(pkt[0]&0x0f) * 4
		if ipHdr < 20 || ipHdr > len(pkt) {
			return 0
		}
		proto = pkt[9]
	case 6:
		if len(pkt) < 40 {
			return 0
		}
		ipHdr = 40
		proto = pkt[6]
	default:
		return 0
	}

	l4 := pkt[ipHdr:]
	switch proto {
	case 6: // TCP
		if len(l4) < 20 {
			return 0
		}
		tcpHdr := int(l4[12]>>4) * 4
		if tcpHdr < 20 || tcpHdr > len(l4) {
			return 0
		}
		return len(l4) - tcpHdr
	case 17: // UDP
		if len(l4) < 8 {
			return 0
		}
		return len(l4) - 8
	default:
		return len(l4)
	}
}
