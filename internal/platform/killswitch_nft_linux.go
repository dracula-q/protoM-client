//go:build linux && !android

package platform

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
)

const linuxNftTableName = "protom_killswitch"

func isSafeNftIfaceName(name string) bool {
	if name == "" || len(name) > 15 {
		return false
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

// buildLinuxNftRuleset constructs an atomic nftables script for a dedicated
// `table inet protom_killswitch` output filter chain.
//
// When tunName is non-empty (armed TUN mode), outbound traffic is restricted to
// loopback, tunName, scoped VPN endpoints and helper-marked split sockets.
// Never grant every local process access to an entire CIDR or interface.
//
// When tunName is empty (active Kill Switch mode), outbound traffic is restricted
// strictly to loopback and scoped VPN server endpoints (plus ICMPv6 neighbor
// discovery), dropping all other IPv4 and IPv6 egress including LAN /64,
// pre-existing /24 routes, stale exclude routes, and other ports on server IPs.
func buildLinuxNftRuleset(
	tunName string,
	endpoints []BypassEndpoint,
	fallbackIPs []netip.Addr,
	_ []netip.Prefix,
	allowDirectDev string,
) (string, error) {
	if tunName != "" && !isSafeNftIfaceName(tunName) {
		return "", fmt.Errorf("platform: unsafe TUN interface name %q for nftables", tunName)
	}
	if allowDirectDev != "" {
		for _, dev := range strings.Split(allowDirectDev, ",") {
			dev = strings.TrimSpace(dev)
			if dev != "" && !isSafeNftIfaceName(dev) {
				return "", fmt.Errorf("platform: unsafe egress interface name %q for nftables", dev)
			}
		}
	}

	var b strings.Builder
	b.WriteString("create table inet " + linuxNftTableName + "\n")
	b.WriteString("table inet " + linuxNftTableName + " {\n")
	b.WriteString("\tchain protom_owner_v1 { }\n")
	b.WriteString("\tchain output {\n")
	b.WriteString("\t\ttype filter hook output priority 0; policy drop;\n")
	b.WriteString("\t\toifname \"lo\" accept\n")

	if tunName != "" {
		fmt.Fprintf(&b, "\t\toifname %q accept\n", tunName)
		if allowDirectDev != "" {
			seenDev := map[string]bool{tunName: true, "lo": true}
			for _, dev := range strings.Split(allowDirectDev, ",") {
				dev = strings.TrimSpace(dev)
				if dev == "" || seenDev[dev] {
					continue
				}
				seenDev[dev] = true
				fmt.Fprintf(&b, "\t\tmeta mark 0x%x oifname %q accept\n", linuxDirectMark, dev)
			}
		}

	}

	// Allow scoped VPN server/relay endpoints; fall back to IP-level allow only
	// when a caller provided BypassIPs without endpoint port metadata.
	seenRule := make(map[string]bool)
	emitRule := func(rule string) {
		if !seenRule[rule] {
			seenRule[rule] = true
			b.WriteString("\t\t" + rule + "\n")
		}
	}

	hasEndpoints := false
	for _, ep := range endpoints {
		ip := ep.IP.Unmap()
		if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		hasEndpoints = true
		family := "ip"
		if ip.Is6() {
			family = "ip6"
		}
		if ep.PortLow == 0 {
			emitRule(fmt.Sprintf("%s daddr %s accept", family, ip.String()))
			continue
		}
		hi := ep.PortHigh
		if hi < ep.PortLow {
			hi = ep.PortLow
		}
		portExpr := fmt.Sprintf("%d", ep.PortLow)
		if hi > ep.PortLow {
			portExpr = fmt.Sprintf("%d-%d", ep.PortLow, hi)
		}
		proto := strings.ToLower(strings.TrimSpace(ep.Proto))
		switch proto {
		case "tcp":
			emitRule(fmt.Sprintf("%s daddr %s tcp dport %s accept", family, ip.String(), portExpr))
		case "udp":
			emitRule(fmt.Sprintf("%s daddr %s udp dport %s accept", family, ip.String(), portExpr))
		default:
			emitRule(fmt.Sprintf("%s daddr %s tcp dport %s accept", family, ip.String(), portExpr))
			emitRule(fmt.Sprintf("%s daddr %s udp dport %s accept", family, ip.String(), portExpr))
		}
	}

	if !hasEndpoints {
		for _, raw := range fallbackIPs {
			ip := raw.Unmap()
			if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			if ip.Is4() {
				emitRule(fmt.Sprintf("ip daddr %s accept", ip.String()))
			} else {
				emitRule(fmt.Sprintf("ip6 daddr %s accept", ip.String()))
			}
		}
	}

	// Permit IPv6 neighbor/router discovery so IPv6 VPN gateways remain reachable
	// without permitting any TCP/UDP traffic on local IPv6 /64 segments.
	b.WriteString("\t\ticmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit, nd-router-advert } accept\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String(), nil
}

func (b *linuxKillSwitchBackend) firewallEnabled() bool {
	return b.ops.enableFirewall && b.ops.runWithStdin != nil
}

func (b *linuxKillSwitchBackend) disableFirewall() {
	b.ops.enableFirewall = false
}

func (b *linuxKillSwitchBackend) applyFirewall(
	tunName string,
	endpoints []BypassEndpoint,
	fallbackIPs []netip.Addr,
	allowCIDRs []netip.Prefix,
	allowDirectDev string,
) error {
	if !b.firewallEnabled() {
		return nil
	}
	nftBin := "nft"
	if b.ops.lookPath != nil {
		p, err := b.ops.lookPath("nft")
		if err != nil {
			return fmt.Errorf("platform: nftables (nft) is required for strict Linux Kill Switch: %w", err)
		}
		nftBin = p
	}
	script, err := buildLinuxNftRuleset(tunName, endpoints, fallbackIPs, allowCIDRs, allowDirectDev)
	if err != nil {
		return err
	}
	owned, err := b.ownedFirewall(nftBin)
	if err != nil {
		return err
	}
	if owned {
		script = "delete table inet " + linuxNftTableName + "\n" + script
	}
	if err := b.ops.runWithStdin(script, nftBin, "-f", "-"); err != nil {
		return fmt.Errorf("platform: apply nftables kill switch rules: %w", err)
	}
	return nil
}

// An existing table name alone is not evidence that we may replace it.
// nft 'create' also refuses a collision between inspection and first install.
func (b *linuxKillSwitchBackend) ownedFirewall(nftBin string) (bool, error) {
	out, err := b.ops.runOutput(nftBin, "list", "table", "inet", linuxNftTableName)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "does not exist") || strings.Contains(msg, "not found") {
			return false, nil
		}
		return false, fmt.Errorf("inspect nftables table: %w", err)
	}
	if strings.TrimSpace(out) == "" {
		return false, nil
	}
	if !strings.Contains(out, "chain protom_owner_v1 {") {
		return false, fmt.Errorf("%w: refusing to replace foreign nftables table inet %s", ErrTunConflict, linuxNftTableName)
	}
	return true, nil
}

// PrepareTunFirewall denies physical egress before the first route change.
// A reconnect must leave any existing emergency block intact on failure.
func (k *KillSwitch) PrepareTunFirewall() (func() error, error) {
	k.mu.Lock()
	fw := k.fwBackend()
	active := k.active
	busy := k.armed || k.firewallActive || len(k.routes) > 0
	k.mu.Unlock()
	if fw == nil {
		return nil, nil
	}
	if active {
		if !fw.verifyFirewallActive() {
			return nil, fmt.Errorf("platform: existing kill switch filter unavailable, refusing to change routes")
		}
		return nil, nil
	}
	if busy {
		return nil, fmt.Errorf("platform: previous kill switch cleanup incomplete")
	}
	if err := k.ArmForTun("", nil, nil, nil, ""); err != nil {
		return nil, err
	}
	return k.Disarm, nil
}

func (b *linuxKillSwitchBackend) removeFirewall() error {
	if !b.firewallEnabled() {
		return nil
	}

	nftBin := "nft"
	if b.ops.lookPath != nil {
		p, err := b.ops.lookPath("nft")
		if err != nil {
			return nil
		}
		nftBin = p
	}
	owned, err := b.ownedFirewall(nftBin)
	if err != nil || !owned {
		return err
	}
	_, err = b.ops.runOutput(nftBin, "delete", "table", "inet", linuxNftTableName)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "does not exist") || strings.Contains(msg, "not found") {
			return nil
		}
		return fmt.Errorf("platform: delete nftables kill switch table: %w", err)
	}
	return nil
}

func (b *linuxKillSwitchBackend) verifyFirewallActive() bool {
	if !b.firewallEnabled() {
		return false
	}
	nftBin := "nft"
	if b.ops.lookPath != nil {
		p, err := b.ops.lookPath("nft")
		if err != nil {
			return false
		}
		nftBin = p
	}
	out, err := b.ops.runOutput(nftBin, "list", "table", "inet", linuxNftTableName)
	return err == nil && strings.Contains(out, "chain protom_owner_v1 {") && strings.Contains(out, "chain output") && strings.Contains(out, "policy drop")
}

func (b *linuxKillSwitchBackend) verifyBlockRoutesPresent(routes []KillSwitchRoute) bool {
	for _, r := range routes {
		if r.Kind != "block" {
			continue
		}
		fam := "-4"
		if r.Family == "ipv6" {
			fam = "-6"
		}
		out, err := b.ops.runOutput("ip", fam, "route", "show", "exact", r.Prefix)
		if err != nil || !isLinuxBlockingRouteOutput(out, r.Metric) {
			return false
		}
	}
	return true
}

func (b *linuxKillSwitchBackend) isTunInterfaceUp(tunName string) bool {
	if tunName == "" || !isSafeNftIfaceName(tunName) {
		return false
	}
	if b.ops.checkTunUp != nil {
		return b.ops.checkTunUp(tunName)
	}
	_, err := os.Stat("/sys/class/net/" + tunName)
	return err == nil
}

// isLinuxBlockingRouteOutput verifies that `ip route show exact <prefix>` output
// contains an actual `blackhole` or `unreachable` route at the expected metric
// (rejecting unicast routes such as `128.0.0.0/1 via 192.0.2.2 dev cli0 metric 4242`).
func isLinuxBlockingRouteOutput(out, metric string) bool {
	for _, rawLine := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(rawLine))
		if len(fields) == 0 {
			continue
		}
		if fields[0] != "blackhole" && fields[0] != "unreachable" {
			continue
		}
		if metric == "" {
			return true
		}
		if idx := slices.Index(fields, "metric"); idx >= 0 && idx+1 < len(fields) && fields[idx+1] == metric {
			return true
		}
	}
	return false
}
