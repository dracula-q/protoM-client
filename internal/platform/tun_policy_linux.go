//go:build linux && !android

package platform

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
)

const (
	linuxProtomTunTable    = "51820"
	linuxRulePrefDirectOif = "10100"
	linuxRulePrefServer    = "10110"
	linuxRulePrefExclude   = "10115"
	linuxRulePrefTun       = "10120"
)

type linuxPolicyRule struct {
	Family string   `json:"family"` // "-4" or "-6"
	Pref   string   `json:"pref"`
	Kind   string   `json:"kind"` // "direct_oif", "server", "exclude", "tun"
	Args   []string `json:"args"`
}

func (r linuxPolicyRule) key() string {
	return r.Family + "|" + r.Pref + "|" + strings.Join(r.Args, " ")
}

func (r linuxPolicyRule) addArgs() []string {
	out := make([]string, 0, 5+len(r.Args))
	out = append(out, r.Family, "rule", "add", "pref", r.Pref)
	out = append(out, r.Args...)
	return out
}

func (r linuxPolicyRule) delArgs() []string {
	out := make([]string, 0, 5+len(r.Args))
	out = append(out, r.Family, "rule", "del", "pref", r.Pref)
	out = append(out, r.Args...)
	return out
}

func isLinuxRuleMissingErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "no such process") ||
		strings.Contains(msg, "not found")
}

func buildServerPolicyRules(endpoints []BypassEndpoint, fallbackIPs []netip.Addr, hasV6 bool) []linuxPolicyRule {
	var rules []linuxPolicyRule
	seen := make(map[string]bool)
	add := func(r linuxPolicyRule) {
		k := r.key()
		if !seen[k] {
			seen[k] = true
			rules = append(rules, r)
		}
	}

	hasEndpoints := false
	for _, ep := range endpoints {
		ip := ep.IP.Unmap()
		if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		if ip.Is6() && !hasV6 {
			continue
		}
		hasEndpoints = true
		fam := "-4"
		cidr := ip.String() + "/32"
		if ip.Is6() {
			fam = "-6"
			cidr = ip.String() + "/128"
		}
		if ep.PortLow == 0 {
			add(linuxPolicyRule{
				Family: fam,
				Pref:   linuxRulePrefServer,
				Kind:   "server",
				Args:   []string{"to", cidr, "lookup", "main"},
			})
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
		protos := []string{"tcp", "udp"}
		if proto == "tcp" || proto == "udp" {
			protos = []string{proto}
		}
		for _, pr := range protos {
			add(linuxPolicyRule{
				Family: fam,
				Pref:   linuxRulePrefServer,
				Kind:   "server",
				Args:   []string{"to", cidr, "ipproto", pr, "dport", portExpr, "lookup", "main"},
			})
		}
	}

	if !hasEndpoints {
		for _, raw := range fallbackIPs {
			ip := raw.Unmap()
			if !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			if ip.Is6() && !hasV6 {
				continue
			}
			fam := "-4"
			cidr := ip.String() + "/32"
			if ip.Is6() {
				fam = "-6"
				cidr = ip.String() + "/128"
			}
			add(linuxPolicyRule{
				Family: fam,
				Pref:   linuxRulePrefServer,
				Kind:   "server",
				Args:   []string{"to", cidr, "lookup", "main"},
			})
		}
	}

	slices.SortFunc(rules, func(a, b linuxPolicyRule) int {
		return strings.Compare(a.key(), b.key())
	})
	return rules
}

func buildExcludePolicyRules(cidrs []netip.Prefix, hasV6 bool) []linuxPolicyRule {
	var rules []linuxPolicyRule
	seen := make(map[string]bool)
	for _, p := range cidrs {
		if !p.IsValid() {
			continue
		}
		m := p.Masked()
		if m.Addr().Is6() && !hasV6 {
			continue
		}
		fam := "-4"
		if m.Addr().Is6() {
			fam = "-6"
		}
		r := linuxPolicyRule{
			Family: fam,
			Pref:   linuxRulePrefExclude,
			Kind:   "exclude",
			Args:   []string{"to", m.String(), "lookup", "main"},
		}
		k := r.key()
		if !seen[k] {
			seen[k] = true
			rules = append(rules, r)
		}
	}
	slices.SortFunc(rules, func(a, b linuxPolicyRule) int {
		return strings.Compare(a.key(), b.key())
	})
	return rules
}

func buildDirectOifPolicyRules(v4Dev, v6Dev string, allowDirect, strict bool) []linuxPolicyRule {
	if !allowDirect {
		return nil
	}
	var rules []linuxPolicyRule
	if v4Dev != "" {
		rules = append(rules, linuxPolicyRule{
			Family: "-4",
			Pref:   linuxRulePrefDirectOif,
			Kind:   "direct_oif",
			Args:   []string{"oif", v4Dev, "lookup", "main"},
		})
	}
	if v6Dev != "" {
		rules = append(rules, linuxPolicyRule{
			Family: "-6",
			Pref:   linuxRulePrefDirectOif,
			Kind:   "direct_oif",
			Args:   []string{"oif", v6Dev, "lookup", "main"},
		})
	}
	if strict {
		for i := range rules {
			rules[i].Args = append([]string{"fwmark", fmt.Sprintf("0x%x", linuxDirectMark)}, rules[i].Args...)
		}
	}
	return rules
}

func checkLinuxPolicyTable(ops linuxTunOps, family string) error {
	out, err := ops.runOutput("ip", family, "route", "show", "table", linuxProtomTunTable)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "fib table does not exist") {
			return nil
		}
		return fmt.Errorf("platform: inspect policy table %s: %w", linuxProtomTunTable, err)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("%w: %s policy table %s is already in use", ErrTunConflict, family, linuxProtomTunTable)
	}
	return nil
}

func isLinuxTunInterfacePresent(tunName string) bool {
	if tunName == "" || !isSafeNftIfaceName(tunName) {
		return false
	}
	_, err := os.Stat("/sys/class/net/" + tunName)
	return err == nil
}

// Tag the fallback so cleanup cannot delete a normal static blackhole.
func policyFallback(ops linuxTunOps, family, op string) error {
	err := ops.run("ip", family, "route", op, "blackhole", "default", "metric", linuxKillSwitchRouteMetric, "proto", "253", "table", linuxProtomTunTable)
	if op == "del" && err != nil && (isLinuxRouteMissingErr(err) || isLinuxIPv6DisabledErr(err) || strings.Contains(strings.ToLower(err.Error()), "table does not exist")) {
		return nil
	}
	return err
}
