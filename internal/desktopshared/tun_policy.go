package desktopshared

import (
	"net/netip"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
)

// ConfigureTunRouting decides which split exclusions are safe to install as
// unconditional OS routes. The kernel cannot apply profile rules, inspect the
// destination hostname, or attribute a connection to an application first.
func ConfigureTunRouting(cfg *platform.TunConfig, split core.SplitTunnelConfig, router *core.Router) error {
	prefixes, err := split.ExcludePrefixes()
	if err != nil {
		return err
	}
	mode := split.NormalizedMode()
	direct := mode == core.SplitTunnelInclude || (mode == core.SplitTunnelExclude && (len(split.Domains) > 0 || len(split.Apps) > 0))
	if router != nil {
		rc := router.Config()
		appGate := rc.AppInclude != nil || len(rc.AppExclude) > 0
		direct = rc.DefaultAction.Normalized() == core.RouteActionDirect || appGate
		needsDecision := appGate
		// The supplied router is authoritative. A raw split exclusion may
		// have been removed or narrowed when the profile was compiled.
		approved := make(map[netip.Prefix]bool)
		for _, rule := range rc.Rules {
			if !rule.IsEnabled() {
				continue
			}
			if rule.Action.Normalized() == core.RouteActionDirect {
				direct = true
				if len(prefixes) > 0 && !rule.Strict && rule.Network == "" && len(rule.Apps) == 0 {
					for _, cidr := range rule.CIDRs {
						if p, err := netip.ParsePrefix(cidr); err == nil {
							approved[p.Masked()] = true
						} else if addr, err := netip.ParseAddr(cidr); err == nil {
							approved[netip.PrefixFrom(addr, addr.BitLen())] = true
						}
					}
				}
			} else {
				// A more specific VPN, named-server or Block match can override
				// even a broad legacy exclusion. This includes DNS-based rules.
				needsDecision = true
			}
			if rule.Strict || len(rule.Apps) > 0 {
				needsDecision = true
			}
		}
		if needsDecision {
			// Only flows whose direct rule actually wins use the existing
			// protected direct socket path; everything else stays in the TUN.
			prefixes = nil
		} else {
			kept := prefixes[:0]
			for _, p := range prefixes {
				if approved[p] {
					kept = append(kept, p)
				}
			}
			prefixes = kept
		}
	}
	cfg.BypassCIDRs = prefixes
	cfg.AllowDirectBypass = direct
	return nil
}
