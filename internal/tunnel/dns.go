package tunnel

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
	mux "github.com/dracula-q/protoM/apis/stream"
)

// dnsInterceptor maps port-53 DNS traffic entering the TUN stack (either a
// configured virtual tunnel DNS IP like 198.18.0.2:53, or ALL port-53
// destinations when hijackAll is enabled) to an upstream DNS server reachable
// through the protoM tunnel over both UDP and TCP.
type dnsInterceptor struct {
	virtualIP    netip.Addr
	hijackAll    bool
	upstream     mux.Addr
	upstreamAddr netip.AddrPort // valid when upstream is an IP literal
}

func newDNSInterceptor(virtualIP netip.Addr, upstream string, hijack bool, disableHijack bool) (dnsInterceptor, error) {
	hijackAll := hijack || (virtualIP.IsValid() && !disableHijack)
	upstream = strings.TrimSpace(upstream)

	if !virtualIP.IsValid() && !hijackAll && upstream == "" {
		return dnsInterceptor{}, nil
	}
	if !virtualIP.IsValid() && !hijackAll {
		return dnsInterceptor{}, fmt.Errorf("tunnel: UpstreamDNS %q requires DNSAddr or HijackDNS to be set", upstream)
	}
	if upstream == "" {
		upstream = "1.1.1.1:53"
	}
	upAddr, upIPPort, err := parseMuxTarget(upstream)
	if err != nil {
		return dnsInterceptor{}, fmt.Errorf("tunnel: invalid UpstreamDNS %q: %w", upstream, err)
	}
	var vip netip.Addr
	if virtualIP.IsValid() {
		vip = virtualIP.Unmap()
	}
	return dnsInterceptor{
		virtualIP:    vip,
		hijackAll:    hijackAll,
		upstream:     upAddr,
		upstreamAddr: upIPPort,
	}, nil
}

func (d dnsInterceptor) active() bool {
	return (d.virtualIP.IsValid() || d.hijackAll) && d.upstream.Port != 0
}

func (d dnsInterceptor) match(dst netip.AddrPort) (mux.Addr, bool) {
	if !d.active() {
		return mux.Addr{}, false
	}
	if dst.Port() != 53 {
		return mux.Addr{}, false
	}
	if d.hijackAll {
		return d.upstream, true
	}
	if d.virtualIP.IsValid() && dst.Addr().Unmap() == d.virtualIP {
		return d.upstream, true
	}
	return mux.Addr{}, false
}

func (d dnsInterceptor) matchesUpstream(from mux.Addr) bool {
	if !d.active() {
		return false
	}
	if from.Port != d.upstream.Port {
		return false
	}
	if d.upstreamAddr.IsValid() {
		if ip, err := netip.ParseAddr(strings.TrimSpace(from.Host)); err == nil {
			return ip.Unmap() == d.upstreamAddr.Addr()
		}
	}
	return strings.EqualFold(strings.TrimSpace(from.Host), strings.TrimSpace(d.upstream.Host))
}

type dnsQueries struct{ routeinfo.DNSQueries }

func (d *dnsQueries) sent(msg []byte) {
	d.Sent(netip.AddrPort{}, msg)
}

func (d *dnsQueries) receive(st *Stack, msg []byte) {
	if d.Accept(netip.AddrPort{}, msg) {
		st.inspectDNSResponse(msg)
	}
}

func parseMuxTarget(hostPort string) (mux.Addr, netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(hostPort)
	if err != nil {
		return mux.Addr{}, netip.AddrPort{}, err
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return mux.Addr{}, netip.AddrPort{}, fmt.Errorf("bad port %q", portStr)
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	if ip, err := netip.ParseAddr(trimmed); err == nil {
		ip = ip.Unmap()
		atyp := byte(1)
		if ip.Is6() {
			atyp = 4
		}
		return mux.Addr{ATYP: atyp, Host: ip.String(), Port: uint16(p)}, netip.AddrPortFrom(ip, uint16(p)), nil
	}
	if host == "" {
		return mux.Addr{}, netip.AddrPort{}, fmt.Errorf("empty host")
	}
	return mux.Addr{ATYP: 3, Host: host, Port: uint16(p)}, netip.AddrPort{}, nil
}

func addrPortToMux(ap netip.AddrPort) (mux.Addr, error) {
	ip := ap.Addr().Unmap()
	if !ip.IsValid() {
		return mux.Addr{}, mux.ErrBadAddr
	}
	atyp := byte(1)
	if ip.Is6() {
		atyp = 4
	}
	return mux.Addr{
		ATYP: atyp,
		Host: ip.String(),
		Port: ap.Port(),
	}, nil
}

func muxToAddrPort(a mux.Addr) (netip.AddrPort, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(a.Host))
	if err != nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip.Unmap(), a.Port), true
}
