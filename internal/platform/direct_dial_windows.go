//go:build windows

package platform

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	winIPUnicastIf   = 31 // IP_UNICAST_IF (IPPROTO_IP, interface index in network byte order)
	winIPv6UnicastIf = 31 // IPV6_UNICAST_IF (IPPROTO_IPV6, interface index in host byte order)
)

// ipv4UnicastIfValue encodes a Windows interface index in network byte order
// as required by setsockopt(IPPROTO_IP, IP_UNICAST_IF).
func ipv4UnicastIfValue(ifIndex int) int {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(ifIndex))
	return int(binary.NativeEndian.Uint32(b[:]))
}

// NewPhysicalDirectDialer returns TCP and UDP dial/listen functions pinned to
// the host's physical (non-TUN) network interface(s) described by egress.
//
// On Windows, sockets are pinned via IP_UNICAST_IF (IPv4, network byte order)
// and IPV6_UNICAST_IF (IPv6, host byte order) so split-tunneled direct traffic
// always exits through the physical adapter instead of looping into Wintun.
func NewPhysicalDirectDialer(egress PhysicalEgressInfo) (
	directTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	directUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) {
	return NewDynamicPhysicalDirectDialer(func() PhysicalEgressInfo { return egress })
}

// NewDynamicPhysicalDirectDialer behaves like NewPhysicalDirectDialer but
// queries provider on each dial/listen so adapter switches immediately take effect.
func NewDynamicPhysicalDirectDialer(provider func() PhysicalEgressInfo) (
	directTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	directUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) {
	getEgress := func() PhysicalEgressInfo {
		if provider == nil {
			return PhysicalEgressInfo{}
		}
		return provider()
	}

	directTCP = func(ctx context.Context, network, addr string) (net.Conn, error) {
		egress := getEgress()
		dialNet := normalizePhysicalTCPNetwork(network, addr)
		d := &net.Dialer{
			Timeout:   defaultPhysicalDirectTimeout,
			KeepAlive: 30 * time.Second,
		}
		if !isLoopbackDialTarget(addr) {
			d.Control = func(ctrlNet, ctrlAddr string, raw syscall.RawConn) error {
				return bindWindowsSocketToPhysicalIf(egress, ctrlNet, ctrlAddr, raw)
			}
		}
		return d.DialContext(ctx, dialNet, addr)
	}

	directUDP = func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
		egress := getEgress()
		listenNet := normalizePhysicalUDPNetwork(network, addr)
		var lc net.ListenConfig
		if !isLoopbackDialTarget(addr) {
			lc.Control = func(ctrlNet, ctrlAddr string, raw syscall.RawConn) error {
				devNet := ctrlNet
				if devNet == "" {
					devNet = listenNet
				}
				devAddr := ctrlAddr
				if devAddr == "" {
					devAddr = addr
				}
				return bindWindowsSocketToPhysicalIf(egress, devNet, devAddr, raw)
			}
		}
		pc, err := lc.ListenPacket(ctx, listenNet, addr)
		if err != nil {
			return nil, err
		}
		uc, ok := pc.(*net.UDPConn)
		if !ok {
			_ = pc.Close()
			return nil, fmt.Errorf("platform: ListenPacket(%s) did not return *net.UDPConn", listenNet)
		}
		return uc, nil
	}

	return directTCP, directUDP
}

func bindWindowsSocketToPhysicalIf(egress PhysicalEgressInfo, network, addr string, raw syscall.RawConn) error {
	if network == "udp" && addr == "" {
		// Dual-stack wildcard UDP socket: pin both families when available so
		// neither IPv4 nor IPv6 packets loop back into Wintun.
		var sockErr error
		if cerr := raw.Control(func(fd uintptr) {
			if egress.IPv4IfIndex > 0 {
				if err := windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, winIPUnicastIf, ipv4UnicastIfValue(egress.IPv4IfIndex)); err != nil {
					sockErr = fmt.Errorf("platform: IP_UNICAST_IF(%d): %w", egress.IPv4IfIndex, err)
					return
				}
			}
			if egress.IPv6IfIndex > 0 {
				if err := windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, winIPv6UnicastIf, egress.IPv6IfIndex); err != nil {
					sockErr = fmt.Errorf("platform: IPV6_UNICAST_IF(%d): %w", egress.IPv6IfIndex, err)
					return
				}
			}
		}); cerr != nil {
			return cerr
		}
		return sockErr
	}

	ifIdx, isV6 := selectPhysicalIfIndex(egress, network, addr)
	if ifIdx <= 0 {
		return nil
	}
	var sockErr error
	if cerr := raw.Control(func(fd uintptr) {
		if isV6 {
			sockErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, winIPv6UnicastIf, ifIdx)
		} else {
			sockErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, winIPUnicastIf, ipv4UnicastIfValue(ifIdx))
		}
	}); cerr != nil {
		return cerr
	}
	if sockErr != nil {
		if isV6 {
			return fmt.Errorf("platform: IPV6_UNICAST_IF(%d): %w", ifIdx, sockErr)
		}
		return fmt.Errorf("platform: IP_UNICAST_IF(%d): %w", ifIdx, sockErr)
	}
	return nil
}
