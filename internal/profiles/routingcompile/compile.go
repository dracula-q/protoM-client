// Package routingcompile provides the single canonical compiler translating
// profiles.ProfileMeta, core.SplitTunnelConfig, and profiles.RuleSet slices
// into core.RoutingConfig across Desktop GUI, Desktop CLI, Route Check, and Mobile.
package routingcompile

import (
	"slices"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// ShouldUseCoreRouter reports whether meta or splitCfg activates rule-based routing
// beyond a pure default proxy session.
func ShouldUseCoreRouter(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig) bool {
	if profiles.ShouldUseProfileRouter(meta) {
		return true
	}
	return splitCfg.NormalizedMode() != core.SplitTunnelDisabled
}

// BuildCoreRoutingConfig compiles the profile with legacy app matching for
// consumers which do not enforce a desktop process allow-list.
func BuildCoreRoutingConfig(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig, ruleSets []profiles.RuleSet) core.RoutingConfig {
	return buildCoreRoutingConfig(meta, splitCfg, ruleSets, legacyCompiler)
}

// BuildDesktopCoreRoutingConfig also constrains destination rules to the
// selected applications in profile INCLUDE mode. Desktop callers have socket
// owner attribution; this app gate must not be added to Android's OS filter.
func BuildDesktopCoreRoutingConfig(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig, ruleSets []profiles.RuleSet) core.RoutingConfig {
	return buildCoreRoutingConfig(meta, splitCfg, ruleSets, desktopCompiler)
}

// BuildAndroidCoreRoutingConfig compiles destinations for packets already
// admitted by Android's independent package gate. Explicit profile rules
// precede list membership. A named profile exit selects where VPN traffic
// goes, not whether unmatched traffic enters the VPN in domain INCLUDE mode.
func BuildAndroidCoreRoutingConfig(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig, ruleSets []profiles.RuleSet) core.RoutingConfig {
	return buildCoreRoutingConfig(meta, splitCfg, ruleSets, androidCompiler)
}

type compilerTarget int

const (
	legacyCompiler compilerTarget = iota
	desktopCompiler
	androidCompiler
)

func buildCoreRoutingConfig(meta profiles.ProfileMeta, splitCfg core.SplitTunnelConfig, ruleSets []profiles.RuleSet, target compilerTarget) core.RoutingConfig {
	base := core.RoutingConfigFromSplit(splitCfg)
	compile := profiles.CompileProfileRoutingPlan
	if target == desktopCompiler {
		compile = profiles.CompileDesktopProfileRoutingPlan
	}
	defaultAction := base.DefaultAction
	independentInclude := target != legacyCompiler && splitCfg.NormalizedMode() == core.SplitTunnelInclude
	if independentInclude {
		defaultAction = core.RouteActionProxy
	}
	plan := compile(meta, string(defaultAction), ruleSets)
	if independentInclude {
		for i := range base.Rules {
			base.Rules[i].Action = core.RouteAction(plan.DefaultAction).Normalized()
		}
		plan.DefaultAction = string(core.RouteActionDirect)
	}

	var failoverPtr *bool
	if plan.OutboundFailover != nil {
		fv := *plan.OutboundFailover
		failoverPtr = &fv
	}
	out := core.RoutingConfig{
		DefaultAction: core.RouteAction(plan.DefaultAction).Normalized(),
		Outbound: core.OutboundPolicy{
			Mode:        plan.OutboundMode,
			ServerOrder: slices.Clone(plan.OutboundServerOrder),
			ActiveCount: plan.OutboundActiveCount,
			Failover:    failoverPtr,
		},
	}
	if plan.HasAppInclude {
		out.AppInclude = &core.AppIncludePolicy{Apps: slices.Clone(plan.IncludedApps), UseDestinationFallback: independentInclude}
	}
	out.AppExclude = slices.Clone(plan.ExcludedApps)

	if len(plan.RuleSets) > 0 {
		out.RuleSets = make([]core.RuleSet, len(plan.RuleSets))
		for i, rs := range plan.RuleSets {
			out.RuleSets[i] = core.RuleSet{
				ID:             rs.ID,
				Name:           rs.Name,
				Description:    rs.Description,
				BuiltIn:        rs.BuiltIn,
				Domains:        slices.Clone(rs.Domains),
				DomainSuffixes: slices.Clone(rs.DomainSuffixes),
				DomainKeywords: slices.Clone(rs.DomainKeywords),
				CIDRs:          slices.Clone(rs.CIDRs),
			}
		}
	}

	for _, r := range plan.Rules {
		en := r.Enabled
		out.Rules = append(out.Rules, core.RouteRule{
			ID:             r.ID,
			Name:           r.Name,
			Enabled:        &en,
			Domains:        slices.Clone(r.Domains),
			DomainSuffixes: slices.Clone(r.DomainSuffixes),
			DomainKeywords: slices.Clone(r.DomainKeywords),
			CIDRs:          slices.Clone(r.CIDRs),
			RuleSets:       slices.Clone(r.RuleSets),
			Apps:           slices.Clone(r.Apps),
			Strict:         r.Strict,
			Action:         core.RouteAction(r.Action).Normalized(),
		})
	}

	// Append Bypass VPN SplitTunnel fallback rules (filtering out any single matcher
	// already explicitly overridden by a higher-priority profile rule so core.NewRouter
	// never triggers a spurious ErrConflictingRules on intentional overrides).
	for _, br := range base.Rules {
		cp := core.RouteRule{
			ID:      br.ID,
			Name:    br.Name,
			Enabled: br.Enabled,
			Network: br.Network,
			Strict:  br.Strict,
			Action:  br.Action,
		}
		for _, d := range br.Domains {
			if k := profiles.CanonicalSingleDomainKey(d, false); k == "" || !plan.OverriddenSingleKeys[k] {
				cp.Domains = append(cp.Domains, d)
			}
		}
		for _, s := range br.DomainSuffixes {
			if k := profiles.CanonicalSingleDomainKey(s, true); k == "" || !plan.OverriddenSingleKeys[k] {
				cp.DomainSuffixes = append(cp.DomainSuffixes, s)
			}
		}
		for _, kw := range br.DomainKeywords {
			if !plan.OverriddenSingleKeys["keyword:"+kw] {
				cp.DomainKeywords = append(cp.DomainKeywords, kw)
			}
		}
		for _, c := range br.CIDRs {
			if k := profiles.CanonicalSingleCIDRKey(c); k == "" || !plan.OverriddenSingleKeys[k] {
				cp.CIDRs = append(cp.CIDRs, c)
			}
		}
		for _, a := range br.Apps {
			if k := profiles.CanonicalSingleAppKey(a); k == "" || !plan.OverriddenSingleKeys[k] {
				cp.Apps = append(cp.Apps, a)
			}
		}
		if len(cp.Domains) > 0 || len(cp.DomainSuffixes) > 0 || len(cp.DomainKeywords) > 0 || len(cp.CIDRs) > 0 || len(cp.Apps) > 0 || len(br.RuleSets) > 0 {
			cp.RuleSets = slices.Clone(br.RuleSets)
			out.Rules = append(out.Rules, cp)
		}
	}

	return out
}
