//go:build (!linux && !windows) || android

package platform

import (
	"context"
	"fmt"
	"net"
	"time"
)

// NewPhysicalDirectDialer returns standard net.Dialer / net.ListenPacket direct
// functions on platforms where OS-level physical interface pinning is handled
// externally (e.g. Android VpnService.protect) or not supported.
func NewPhysicalDirectDialer(_ PhysicalEgressInfo) (
	directTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	directUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) {
	return NewDynamicPhysicalDirectDialer(nil)
}

// NewDynamicPhysicalDirectDialer returns standard net.Dialer / net.ListenPacket
// direct functions on platforms without OS-level physical interface pinning.
func NewDynamicPhysicalDirectDialer(_ func() PhysicalEgressInfo) (
	directTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	directUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) {
	directTCP = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialNet := normalizePhysicalTCPNetwork(network, addr)
		d := &net.Dialer{
			Timeout:   defaultPhysicalDirectTimeout,
			KeepAlive: 30 * time.Second,
		}
		return d.DialContext(ctx, dialNet, addr)
	}

	directUDP = func(ctx context.Context, network, addr string) (*net.UDPConn, error) {
		listenNet := normalizePhysicalUDPNetwork(network, addr)
		var lc net.ListenConfig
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
