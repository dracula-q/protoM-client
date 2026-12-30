package tunnel

import (
	"context"
	"net"
	"net/netip"
	"time"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
	"github.com/dracula-q/protoM-client/core"
)

// SplitMode selects how split tunneling routes traffic in the TUN stack.
type SplitMode = core.SplitTunnelMode

const (
	SplitDisabled = core.SplitTunnelDisabled
	SplitExclude  = core.SplitTunnelExclude
	SplitInclude  = core.SplitTunnelInclude
)

// SplitConfig configures domain, CIDR, and per-app split tunneling.
type SplitConfig = core.SplitTunnelConfig

// SplitMatcher evaluates thread-safe split-tunnel domain, CIDR, and DNS-learned IP rules.
type SplitMatcher = core.SplitMatcher

// NewSplitMatcher validates cfg and builds a thread-safe SplitMatcher.
var NewSplitMatcher = core.NewSplitMatcher

const defaultDirectDialTimeout = 10 * time.Second

func (st *Stack) needsDNSSniff() bool {
	if st == nil {
		return false
	}
	return st.dnsCache != nil || st.activeRouter() != nil || st.split.Active()
}

func (st *Stack) shouldSniffTCP(dst netip.AddrPort) bool {
	if st == nil || dst.Port() == 53 {
		return false
	}
	if r := st.activeRouter(); r != nil {
		return st.cfg.SniffDomain || r.HasDomainRules()
	}
	return st.cfg.SniffDomain || st.split.HasDomainRules()
}

func (st *Stack) resolveProcess(network string, src, dst netip.AddrPort) string {
	if st == nil || st.cfg.ProcessResolver == nil || !src.IsValid() {
		return ""
	}
	app, ok := st.cfg.ProcessResolver(network, src, dst)
	if !ok || app == "" {
		if r := st.activeRouter(); r != nil && r.HasAppRules() {
			return "unknown"
		}
		return ""
	}
	return app
}

func (st *Stack) shouldDirect(dst netip.Addr) bool {
	return st.resolveRoute("", "", dst, 0, "").Action == core.RouteActionDirect
}

func (st *Stack) resolveRoute(network, host string, ip netip.Addr, port uint16, app string) core.RouteDecision {
	// A compiled default-only router is still a complete policy. Falling back
	// to the startup split matcher here resurrects rules removed by a reload.
	if r := st.activeRouter(); r != nil {
		target := core.RouteTarget{
			Network: network,
			Host:    host,
			IP:      ip,
			Port:    port,
			App:     app,
		}
		if app == "unknown" {
			target.App = ""
			target.AppUnknown = true
		}
		return r.Evaluate(target)
	}
	if st != nil && st.split != nil && st.split.Active() {
		if st.split.ShouldDirect(host, ip) {
			return core.RouteDecision{
				Action:   core.RouteActionDirect,
				Outbound: "direct",
				Rule:     "Split Tunnel",
				Reason:   "rule:direct",
				Matched:  true,
			}
		}
		return core.RouteDecision{
			Action:   core.RouteActionProxy,
			Outbound: "proxy",
			Reason:   "profile default",
		}
	}
	return core.RouteDecision{
		Action:   core.RouteActionProxy,
		Outbound: "proxy",
		Reason:   "profile default",
	}
}

func (st *Stack) lookupUnambiguousDomain(ip netip.Addr) (string, bool) {
	if st == nil || !ip.IsValid() {
		return "", false
	}
	var unique string
	add := func(dom string) bool {
		if dom == "" {
			return true
		}
		if unique == "" {
			unique = dom
			return true
		}
		return unique == dom
	}
	if st.dnsCache != nil {
		for _, dom := range st.dnsCache.LookupAll(ip) {
			if !add(dom) {
				return "", false
			}
		}
	}
	if r := st.activeRouter(); r != nil {
		for _, dom := range r.LookupDNSDomains(ip) {
			if !add(dom) {
				return "", false
			}
		}
	}
	if unique == "" {
		return "", false
	}
	return unique, true
}

func (st *Stack) displayDestination(host string, ip netip.Addr) string {
	if host != "" {
		return host
	}
	if dom, ok := st.lookupUnambiguousDomain(ip); ok {
		return dom
	}
	if ip.IsValid() {
		return ip.Unmap().String()
	}
	return ""
}

func (st *Stack) reportRouteError(err error) {
	if st == nil || err == nil {
		return
	}
	if st.cfg.OnRouteError != nil {
		st.cfg.OnRouteError(err)
	}
	if st.cfg.Notice != nil {
		st.cfg.Notice(err.Error())
	}
}

func (st *Stack) recordBlockedConn(network, dest string, dst netip.AddrPort, app string, dec core.RouteDecision) {
	if st == nil || st.conns == nil {
		return
	}
	reason := dec.Reason
	if reason == "" {
		reason = "rule:block"
	}
	st.conns.RecordBlocked(core.ConnectionRecord{
		Network:     network,
		Destination: dest,
		DestIP:      dst.Addr().Unmap().String(),
		DestPort:    dst.Port(),
		Outbound:    "block",
		Rule:        dec.Rule,
		Reason:      reason,
		App:         app,
	})
}

// isDNSBypassed reports whether a port-53 destination IP is explicitly excluded
// from DNS hijacking and should be sent directly without interception.
// Virtual DNSAddr is never bypassed because it only exists inside the TUN stack.
func (st *Stack) isDNSBypassed(dst netip.Addr) bool {
	if st == nil {
		return false
	}
	uip := dst.Unmap()
	if st.dns.virtualIP.IsValid() && uip == st.dns.virtualIP {
		return false
	}
	if r := st.activeRouter(); r != nil {
		return r.IsDNSBypassed(uip)
	}
	if st.split == nil || !st.split.Active() {
		return false
	}
	if st.split.Mode() == SplitExclude {
		return st.split.ShouldDirect("", uip)
	}
	return false
}

func (st *Stack) dialDirectTCP(ctx context.Context, addr string) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, defaultDirectDialTimeout)
	defer cancel()
	if st.cfg.DirectDial != nil {
		return st.cfg.DirectDial(dctx, "tcp", addr)
	}
	var d net.Dialer
	return d.DialContext(dctx, "tcp", addr)
}

func (st *Stack) listenDirectUDP(ctx context.Context, isV6 bool) (*net.UDPConn, error) {
	network := "udp4"
	if isV6 {
		network = "udp6"
	}
	if st.cfg.DirectUDP != nil {
		return st.cfg.DirectUDP(ctx, network, "")
	}
	return net.ListenUDP(network, nil)
}

func (st *Stack) inspectDNSResponse(msg []byte) {
	if st == nil || !st.needsDNSSniff() || len(msg) < 12 {
		return
	}
	qname, ips, ttl, ok := routeinfo.ParseDNSResponse(msg)
	if !ok || qname == "" || len(ips) == 0 {
		return
	}
	if st.dnsCache != nil {
		st.dnsCache.Record(qname, ips, ttl)
	}
	// Keep DNS evidence across policy changes even when the current router
	// has no explicit rules; the next policy may use the already-cached name.
	if r := st.activeRouter(); r != nil {
		r.RecordDNS(qname, ips, ttl)
	} else if st.split != nil && st.split.Active() {
		st.split.RecordDNS(qname, ips, ttl)
	}
}
