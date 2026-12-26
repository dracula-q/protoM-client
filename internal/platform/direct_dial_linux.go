//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// NewPhysicalDirectDialer returns TCP and UDP dial/listen functions pinned to
// the host's physical (non-TUN) network interface(s) described by egress.
//
// On Linux, sockets are bound to egress.IPv4Dev / egress.IPv6Dev via
// SO_BINDTODEVICE so bypassed/split-tunneled traffic always leaves the physical
// NIC and never loops back into TUN /1 routes. When a non-loopback unicast IP
// is available on that interface, it is also bound as the local source address
// so older kernels (<5.7 without CAP_NET_RAW) can gracefully fall back on
// EPERM/EACCES.
func NewPhysicalDirectDialer(egress PhysicalEgressInfo) (
	directTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	directUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) {
	return NewDynamicPhysicalDirectDialer(func() PhysicalEgressInfo { return egress })
}

// NewDynamicPhysicalDirectDialer behaves like NewPhysicalDirectDialer but
// queries provider on each dial/listen so interface or gateway switches during
// an active session immediately bind direct sockets to the new physical NIC.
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
			hasFallbackLocal := false
			if dialNet == "tcp4" || dialNet == "tcp6" {
				if dev := selectPhysicalDev(egress, dialNet, addr); dev != "" {
					if localIP := interfaceLocalIP(dev, dialNet == "tcp6"); localIP != nil {
						d.LocalAddr = &net.TCPAddr{IP: localIP}
						hasFallbackLocal = true
					}
				}
			}
			d.Control = func(ctrlNet, ctrlAddr string, raw syscall.RawConn) error {
				return bindLinuxSocketToPhysicalDev(egress, ctrlNet, ctrlAddr, raw, hasFallbackLocal)
			}
		}
		return d.DialContext(ctx, dialNet, addr)
	}

	directUDP = func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
		egress := getEgress()
		listenNet := normalizePhysicalUDPNetwork(network, addr)
		bindAddr := addr
		var lc net.ListenConfig
		if !isLoopbackDialTarget(addr) {
			hasFallbackLocal := false
			if listenNet == "udp4" || listenNet == "udp6" {
				if dev := selectPhysicalDev(egress, listenNet, addr); dev != "" && bindAddr == "" {
					if localIP := interfaceLocalIP(dev, listenNet == "udp6"); localIP != nil {
						bindAddr = net.JoinHostPort(localIP.String(), "0")
						hasFallbackLocal = true
					}
				}
			}
			lc.Control = func(ctrlNet, ctrlAddr string, raw syscall.RawConn) error {
				// Use listenNet/addr as fallback hints because ListenPacket on ""
				// may pass empty ctrlAddr before the socket is bound.
				devNet := ctrlNet
				if devNet == "" {
					devNet = listenNet
				}
				devAddr := ctrlAddr
				if devAddr == "" {
					devAddr = addr
				}
				return bindLinuxSocketToPhysicalDev(egress, devNet, devAddr, raw, hasFallbackLocal)
			}
		}
		pc, err := lc.ListenPacket(ctx, listenNet, bindAddr)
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

func bindLinuxSocketToPhysicalDev(egress PhysicalEgressInfo, network, addr string, raw syscall.RawConn, hasFallbackLocal bool) error {
	dev := selectPhysicalDev(egress, network, addr)
	if dev == "" {
		if egress.Marker != nil {
			return errors.New("platform: no physical interface for split socket")
		}
		return nil
	}
	var sockErr error
	if cerr := raw.Control(func(fd uintptr) {
		if egress.Marker != nil {
			if sockErr = egress.Marker.Mark(int(fd)); sockErr != nil {
				return
			}
		}
		sockErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, dev)
	}); cerr != nil {
		return cerr
	}
	if sockErr != nil {
		if (errors.Is(sockErr, unix.EPERM) || errors.Is(sockErr, unix.EACCES)) && hasFallbackLocal && egress.Marker == nil {
			return nil
		}
		return fmt.Errorf("platform: SO_BINDTODEVICE(%s): %w", dev, sockErr)
	}
	return nil
}

func interfaceLocalIP(dev string, wantV6 bool) net.IP {
	if dev == "" {
		return nil
	}
	ifi, err := net.InterfaceByName(dev)
	if err != nil {
		return nil
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	var fallbackLinkLocal net.IP
	for _, a := range addrs {
		var raw net.IP
		switch v := a.(type) {
		case *net.IPNet:
			raw = v.IP
		case *net.IPAddr:
			raw = v.IP
		default:
			continue
		}
		ip, ok := netip.AddrFromSlice(raw)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		if wantV6 != ip.Is6() {
			continue
		}
		if ip.IsLinkLocalUnicast() {
			if fallbackLinkLocal == nil {
				fallbackLinkLocal = net.IP(ip.AsSlice())
			}
			continue
		}
		return net.IP(ip.AsSlice())
	}
	return fallbackLinkLocal
}
