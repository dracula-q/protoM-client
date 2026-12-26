package platform

import (
	"net"
	"net/netip"
	"strings"
	"time"
)

const defaultPhysicalDirectTimeout = 10 * time.Second

func parseDialTargetAddr(addr string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return netip.Addr{}, false
	}
	host := trimmed
	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func isLoopbackDialTarget(addr string) bool {
	ip, ok := parseDialTargetAddr(addr)
	return ok && ip.IsLoopback()
}

// selectPhysicalEgressFamily determines whether a dial/listen call targets IPv4
// or IPv6 based on network ("tcp4"/"tcp6"/"udp4"/"udp6") and, when network is
// dual-stack ("tcp"/"udp"), by inspecting an IP literal in addr.
func selectPhysicalEgressFamily(network, addr string) (isV4, isV6 bool) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "tcp4", "udp4":
		return true, false
	case "tcp6", "udp6":
		return false, true
	}
	if ip, ok := parseDialTargetAddr(addr); ok {
		if ip.Is4() {
			return true, false
		}
		if ip.Is6() {
			return false, true
		}
	}
	return false, false
}

func normalizePhysicalTCPNetwork(network, addr string) string {
	n := strings.ToLower(strings.TrimSpace(network))
	if n == "" {
		n = "tcp"
	}
	if n == "tcp" {
		isV4, isV6 := selectPhysicalEgressFamily(n, addr)
		if isV4 {
			return "tcp4"
		}
		if isV6 {
			return "tcp6"
		}
	}
	return n
}

func normalizePhysicalUDPNetwork(network, addr string) string {
	n := strings.ToLower(strings.TrimSpace(network))
	if n == "" {
		n = "udp4"
	}
	if n == "udp" {
		isV4, isV6 := selectPhysicalEgressFamily(n, addr)
		if isV4 {
			return "udp4"
		}
		if isV6 {
			return "udp6"
		}
	}
	return n
}

func selectPhysicalDev(egress PhysicalEgressInfo, network, addr string) string {
	if isLoopbackDialTarget(addr) {
		return ""
	}
	isV4, isV6 := selectPhysicalEgressFamily(network, addr)
	if isV4 {
		return strings.TrimSpace(egress.IPv4Dev)
	}
	if isV6 {
		return strings.TrimSpace(egress.IPv6Dev)
	}
	return ""
}

func selectPhysicalIfIndex(egress PhysicalEgressInfo, network, addr string) (ifIndex int, isV6 bool) {
	if isLoopbackDialTarget(addr) {
		return 0, false
	}
	v4, v6 := selectPhysicalEgressFamily(network, addr)
	if v4 && egress.IPv4IfIndex > 0 {
		return egress.IPv4IfIndex, false
	}
	if v6 && egress.IPv6IfIndex > 0 {
		return egress.IPv6IfIndex, true
	}
	return 0, false
}
