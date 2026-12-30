package profiles

import (
	"net/netip"
	"slices"
	"strings"
)

// CompiledRuleSet is the core-agnostic representation of an active RuleSet
// produced by CompileProfileRoutingPlan and consumed by routingcompile.BuildCoreRoutingConfig.
type CompiledRuleSet struct {
	ID             string
	Name           string
	Description    string
	BuiltIn        bool
	Domains        []string
	DomainSuffixes []string
	DomainKeywords []string
	CIDRs          []string
}

// CompiledRouteRule is the core-agnostic representation of one ordered routing rule.
type CompiledRouteRule struct {
	ID             string
	Name           string
	Enabled        bool
	Domains        []string
	DomainSuffixes []string
	DomainKeywords []string
	CIDRs          []string
	RuleSets       []string
	Apps           []string
	Strict         bool
	Action         string // "direct", "proxy", "block", or "server:<name>"
}

// CompiledRoutingPlan holds the profile-compiled rules, active rule sets,
// resolved default action, outbound policy fields, and overridden single-matcher
// keys (so lower-priority SplitTunnel fallback rules never trigger false conflicts).
type CompiledRoutingPlan struct {
	DefaultAction        string
	OutboundMode         string
	OutboundServerOrder  []string
	OutboundActiveCount  int
	OutboundFailover     *bool
	RuleSets             []CompiledRuleSet
	Rules                []CompiledRouteRule
	OverriddenSingleKeys map[string]bool
	HasAppInclude        bool
	IncludedApps         []string
	ExcludedApps         []string
}

// ShouldUseProfileRouter reports whether meta configures any profile-scoped routing
// features (DefaultRouteAction, RoutingRules, RuleSetIDs, RuleSetLinks, RoutingLayers, or AppSplit).
func ShouldUseProfileRouter(meta ProfileMeta) bool {
	if meta.NormalizedDefaultRouteAction() != "" {
		return true
	}
	if len(meta.RoutingRules) > 0 || len(meta.RuleSetIDs) > 0 || len(meta.RuleSetLinks) > 0 {
		return true
	}
	for _, layer := range meta.RoutingLayers {
		if layer.Enabled {
			return true
		}
	}
	appMode := meta.AppSplit.NormalizedMode()
	if appMode == AppSplitInclude || (appMode == AppSplitExclude && len(cleanAppSplitApps(meta.AppSplit.Apps)) > 0) {
		return true
	}
	return false
}

func cleanAppSplitApps(apps []string) []string {
	if len(apps) == 0 {
		return nil
	}
	out := make([]string, 0, len(apps))
	seen := make(map[string]bool, len(apps))
	for _, raw := range apps {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if !seen[key] {
			seen[key] = true
			out = append(out, t)
		}
	}
	return out
}

func CanonicalSingleDomainKey(raw string, isSuffix bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if isSuffix {
		if dom, err := normalizeAndValidateDomain(s, true); err == nil {
			return "suffix:" + dom
		}
		return "suffix:" + strings.TrimPrefix(strings.TrimPrefix(lower, "*."), ".")
	}
	switch {
	case strings.HasPrefix(lower, "keyword:"):
		kw := strings.TrimSpace(lower[len("keyword:"):])
		return "keyword:" + kw
	case strings.HasPrefix(lower, "suffix:"), strings.HasPrefix(lower, "domain:"):
		idx := strings.IndexByte(s, ':')
		if dom, err := normalizeAndValidateDomain(s[idx+1:], true); err == nil {
			return "suffix:" + dom
		}
		return "suffix:" + strings.TrimSpace(lower[idx+1:])
	case strings.HasPrefix(lower, "full:"), strings.HasPrefix(lower, "exact:"):
		idx := strings.IndexByte(s, ':')
		if dom, err := normalizeAndValidateDomain(s[idx+1:], false); err == nil {
			return "exact:" + dom
		}
		return "exact:" + strings.TrimSpace(lower[idx+1:])
	case strings.HasPrefix(lower, "*."):
		if dom, err := normalizeAndValidateDomain(s[2:], false); err == nil {
			return "sub:" + dom
		}
		return "sub:" + lower[2:]
	case strings.HasPrefix(lower, "+."), strings.HasPrefix(lower, "."):
		if dom, err := normalizeAndValidateDomain(s, true); err == nil {
			return "suffix:" + dom
		}
		return "suffix:" + strings.TrimLeft(lower, "+.")
	default:
		if dom, err := normalizeAndValidateDomain(s, false); err == nil {
			return "exact:" + dom
		}
		return "exact:" + lower
	}
}

func CanonicalSingleCIDRKey(raw string) string {
	if c, err := normalizeAndValidateCIDR(raw); err == nil {
		return "cidr:" + c
	}
	s := strings.TrimSpace(raw)
	if pfx, err := netip.ParsePrefix(s); err == nil {
		return "cidr:" + pfx.Masked().String()
	}
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		ip = ip.Unmap()
		return "cidr:" + netip.PrefixFrom(ip, ip.BitLen()).String()
	}
	return ""
}

func CanonicalSingleAppKey(raw string) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return ""
	}
	return "app:" + t
}

func ruleSetEffectiveAction(rs RuleSet) string {
	switch strings.ToLower(strings.TrimSpace(rs.DefaultAction)) {
	case RouteActionProxy:
		return RouteActionProxy
	case RouteActionBlock:
		return RouteActionBlock
	default:
		return RouteActionDirect
	}
}

// CompileProfileRoutingPlan compiles profile-scoped RoutingRules, attached RuleSetIDs,
// AppSplit, and DefaultRouteAction while strictly enforcing RuleSet.Enabled synchronization:
// any RuleSet with Enabled == false is NEVER emitted as an active rule (even if listed in
// meta.RuleSetIDs or referenced by a RouteMatchRuleSet rule).
func CompileProfileRoutingPlan(meta ProfileMeta, baseDefaultAction string, ruleSets []RuleSet) CompiledRoutingPlan {
	return compileProfileRoutingPlan(meta, baseDefaultAction, ruleSets, false)
}

// CompileDesktopProfileRoutingPlan scopes destination rules to selected
// applications in INCLUDE mode instead of appending the legacy match rule.
func CompileDesktopProfileRoutingPlan(meta ProfileMeta, baseDefaultAction string, ruleSets []RuleSet) CompiledRoutingPlan {
	return compileProfileRoutingPlan(meta, baseDefaultAction, ruleSets, true)
}

func compileProfileRoutingPlan(meta ProfileMeta, baseDefaultAction string, ruleSets []RuleSet, scopeAppInclude bool) CompiledRoutingPlan {
	effectiveSets := ruleSets
	if len(effectiveSets) == 0 {
		effectiveSets = BuiltinRuleSetTemplates()
	} else {
		// Ensure built-in templates missing from partial caller slices are still known
		// with their default Enabled state without overriding caller-supplied sets.
		present := make(map[string]bool, len(effectiveSets))
		for _, rs := range effectiveSets {
			present[strings.ToLower(strings.TrimSpace(rs.ID))] = true
		}
		var extras []RuleSet
		for _, tpl := range BuiltinRuleSetTemplates() {
			if !present[strings.ToLower(tpl.ID)] {
				extras = append(extras, tpl)
			}
		}
		if len(extras) > 0 {
			combined := make([]RuleSet, 0, len(effectiveSets)+len(extras))
			combined = append(combined, effectiveSets...)
			combined = append(combined, extras...)
			effectiveSets = combined
		}
	}

	rsByKey := make(map[string]RuleSet, len(effectiveSets)*2)
	for _, rs := range effectiveSets {
		idKey := strings.ToLower(strings.TrimSpace(rs.ID))
		if idKey != "" {
			rsByKey[idKey] = rs
		}
	}
	for _, rs := range effectiveSets {
		nameKey := strings.ToLower(strings.TrimSpace(rs.Name))
		if nameKey != "" {
			if _, exists := rsByKey[nameKey]; !exists {
				rsByKey[nameKey] = rs
			}
		}
	}

	var compiledSets []CompiledRuleSet
	addedCompiledSet := make(map[string]bool, len(effectiveSets))
	ensureCompiledSet := func(rs RuleSet, allowPerProfile bool) {
		if rs.GloballyDisabled {
			return
		}
		if !allowPerProfile && !rs.Enabled {
			return
		}
		idKey := strings.ToLower(strings.TrimSpace(rs.ID))
		if idKey == "" || addedCompiledSet[idKey] {
			return
		}
		addedCompiledSet[idKey] = true
		compiledSets = append(compiledSets, CompiledRuleSet{
			ID:             rs.ID,
			Name:           rs.Name,
			Description:    rs.Description,
			BuiltIn:        rs.BuiltIn,
			Domains:        slices.Clone(rs.Domains),
			DomainSuffixes: slices.Clone(rs.Suffixes),
			DomainKeywords: slices.Clone(rs.Keywords),
			CIDRs:          slices.Clone(rs.CIDRs),
		})
	}
	// Pre-populate globally enabled RuleSets so legacy references resolve cleanly.
	for _, rs := range effectiveSets {
		ensureCompiledSet(rs, false)
	}

	appMode := meta.AppSplit.NormalizedMode()
	appList := cleanAppSplitApps(meta.AppSplit.Apps)

	defAct, _, _ := ResolveEffectiveCatchAll(meta, baseDefaultAction)
	selectedAction := defAct
	if selectedAction == RouteActionDirect {
		selectedAction = RouteActionProxy
	}
	if !scopeAppInclude && appMode == AppSplitInclude && defAct != RouteActionBlock {
		// In this legacy representation, an app rule selects the VPN exit
		// and the default means OUTSIDE the selected applications.
		defAct = RouteActionDirect
	}

	outboundMode := strings.ToLower(strings.TrimSpace(meta.BalanceMode))
	if outboundMode == "" && (len(meta.ServerIDs) == 1 || (len(meta.ServerIDs) == 0 && meta.BlobFile == "" && meta.ServerCount == 1)) {
		outboundMode = "single"
	}

	plan := CompiledRoutingPlan{
		DefaultAction:        defAct,
		OutboundMode:         outboundMode,
		OutboundServerOrder:  slices.Clone(meta.ServerNames),
		OutboundActiveCount:  meta.BalanceActive,
		OutboundFailover:     cloneBoolPtr(meta.Failover),
		RuleSets:             compiledSets,
		OverriddenSingleKeys: make(map[string]bool),
		HasAppInclude:        scopeAppInclude && appMode == AppSplitInclude,
	}
	if plan.HasAppInclude {
		plan.IncludedApps = appList
	}
	if scopeAppInclude && appMode == AppSplitExclude {
		plan.ExcludedApps = appList
	}

	existingSetRefs := make(map[string]bool)

	// 1. Explicit profile RoutingRules in order (skipping disabled rules and disabled RuleSets).
	for _, rr := range meta.RoutingRules {
		if !rr.Enabled {
			continue
		}
		rawVal := strings.TrimSpace(rr.Value)
		if rawVal == "" {
			continue
		}

		act := RouteActionProxy
		rawAct := strings.TrimSpace(rr.Action)
		lowerAct := strings.ToLower(rawAct)
		switch {
		case lowerAct == RouteActionDirect:
			act = RouteActionDirect
		case lowerAct == RouteActionBlock:
			act = RouteActionBlock
		case lowerAct == RouteActionProxy:
			act = RouteActionProxy
		case lowerAct == RouteActionServer:
			target := strings.TrimSpace(rr.ServerName)
			if target == "" {
				target = strings.TrimSpace(rr.ServerID)
			}
			if target != "" {
				act = "server:" + target
			}
		case strings.HasPrefix(lowerAct, "server:"):
			target := strings.TrimSpace(rawAct[len("server:"):])
			if target != "" {
				act = "server:" + target
			}
		}

		mt := strings.ToLower(strings.TrimSpace(rr.MatchType))
		val := rawVal
		if mt != RouteMatchRuleSet {
			if normMT, normVal, err := NormalizeRouteRuleInput(mt, rawVal); err == nil {
				mt = normMT
				val = normVal
			}
		}

		name := strings.TrimSpace(rr.Comment)
		if name == "" {
			name = val
		}
		cr := CompiledRouteRule{
			ID:      rr.ID,
			Name:    name,
			Enabled: true,
			Strict:  rr.Strict,
			Action:  act,
		}

		switch mt {
		case RouteMatchDomainExact:
			cr.Domains = []string{"full:" + val}
			plan.OverriddenSingleKeys[CanonicalSingleDomainKey("full:"+val, false)] = true
		case RouteMatchDomainKeyword:
			cr.DomainKeywords = []string{val}
			plan.OverriddenSingleKeys["keyword:"+strings.ToLower(val)] = true
		case RouteMatchCIDR:
			cr.CIDRs = []string{val}
			if k := CanonicalSingleCIDRKey(val); k != "" {
				plan.OverriddenSingleKeys[k] = true
			}
		case RouteMatchRuleSet:
			key := strings.ToLower(val)
			if rs, found := rsByKey[key]; found {
				idKey := strings.ToLower(strings.TrimSpace(rs.ID))
				existingSetRefs[idKey] = true
				existingSetRefs[key] = true
				// Check if enabled via global flag OR explicit per-profile link (never if GloballyDisabled).
				linkEnabled := false
				for _, l := range meta.RuleSetLinks {
					if strings.EqualFold(strings.TrimSpace(l.RuleSetID), rs.ID) && l.Enabled {
						linkEnabled = true
						break
					}
				}
				if rs.GloballyDisabled || (!rs.Enabled && !linkEnabled) {
					// Disabled RuleSet MUST NEVER emit an active rule!
					continue
				}
				ensureCompiledSet(rs, linkEnabled)
				cr.RuleSets = []string{rs.ID}
				if strings.TrimSpace(rr.Comment) == "" && rs.Name != "" {
					cr.Name = rs.Name
				}
			} else if strings.EqualFold(val, "bypass-lan") {
				existingSetRefs["bypass-lan"] = true
				if lanRS, ok := rsByKey[BuiltinRuleSetBypassLANID]; ok && (lanRS.GloballyDisabled || !lanRS.Enabled) {
					continue
				}
				cr.RuleSets = []string{"bypass-lan"}
			} else {
				// Skip dangling RouteMatchRuleSet references (e.g. deleted custom RuleSet)
				// so core.NewRouter never crashes on a stale reference.
				existingSetRefs[key] = true
				continue
			}
		case RouteMatchApp:
			cr.Apps = []string{val}
			if k := CanonicalSingleAppKey(val); k != "" {
				plan.OverriddenSingleKeys[k] = true
			}
		default:
			cr.DomainSuffixes = []string{val}
			plan.OverriddenSingleKeys[CanonicalSingleDomainKey(val, true)] = true
		}

		plan.Rules = append(plan.Rules, cr)
	}

	// 2. Profile AppSplit in exclude mode: excluded apps go Direct ahead of RuleSets
	// (unless overridden by an explicit RouteMatchApp rule above).
	if !scopeAppInclude && appMode == AppSplitExclude && len(appList) > 0 {
		filteredApps := make([]string, 0, len(appList))
		for _, a := range appList {
			if k := CanonicalSingleAppKey(a); k != "" && !plan.OverriddenSingleKeys[k] {
				filteredApps = append(filteredApps, a)
			}
		}
		if len(filteredApps) > 0 {
			if len(filteredApps) == 1 {
				plan.OverriddenSingleKeys[CanonicalSingleAppKey(filteredApps[0])] = true
			}
			plan.Rules = append(plan.Rules, CompiledRouteRule{
				ID:      "app-split-exclude",
				Name:    "App Split Exclude",
				Enabled: true,
				Apps:    filteredApps,
				Action:  RouteActionDirect,
			})
		}
	}

	emitRuleSetRule := func(id, actionOverride, serverName, ruleIDPrefix string, perProfile bool) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if existingSetRefs[key] {
			return
		}
		if rs, found := rsByKey[key]; found {
			idKey := strings.ToLower(strings.TrimSpace(rs.ID))
			if existingSetRefs[idKey] {
				return
			}
			existingSetRefs[idKey] = true
			existingSetRefs[key] = true
			if rs.GloballyDisabled || (!perProfile && !rs.Enabled) {
				// Globally disabled (or legacy disabled) RuleSet NEVER routes traffic!
				return
			}
			ensureCompiledSet(rs, perProfile)
			name := rs.Name
			if name == "" {
				name = rs.ID
			}
			act := ruleSetEffectiveAction(rs)
			switch strings.ToLower(strings.TrimSpace(actionOverride)) {
			case RouteActionDirect:
				act = RouteActionDirect
			case RouteActionProxy:
				act = RouteActionProxy
			case RouteActionBlock:
				act = RouteActionBlock
			case RouteActionServer:
				if t := strings.TrimSpace(serverName); t != "" {
					act = "server:" + t
				}
			default:
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(actionOverride)), "server:") {
					if t := strings.TrimSpace(actionOverride[len("server:"):]); t != "" {
						act = "server:" + t
					}
				}
			}
			plan.Rules = append(plan.Rules, CompiledRouteRule{
				ID:       ruleIDPrefix + rs.ID,
				Name:     name,
				Enabled:  true,
				RuleSets: []string{rs.ID},
				Action:   act,
			})
		} else if strings.EqualFold(id, "bypass-lan") {
			existingSetRefs["bypass-lan"] = true
			if lanRS, ok := rsByKey[BuiltinRuleSetBypassLANID]; ok && (lanRS.GloballyDisabled || (!perProfile && !lanRS.Enabled)) {
				return
			}
			plan.Rules = append(plan.Rules, CompiledRouteRule{
				ID:       ruleIDPrefix + "bypass-lan",
				Name:     "LAN / Private",
				Enabled:  true,
				RuleSets: []string{"bypass-lan"},
				Action:   RouteActionDirect,
			})
		}
	}

	// 3a. Per-profile user-attached RuleSetLinks in visible order (R1 decoupled model).
	for _, link := range meta.RuleSetLinks {
		if !link.Enabled {
			continue
		}
		target := strings.TrimSpace(link.ServerName)
		if target == "" {
			target = strings.TrimSpace(link.ServerID)
		}
		emitRuleSetRule(link.RuleSetID, link.Action, target, "rs-", true)
	}

	// 3b. Enabled attached RoutingLayers in visible order (R1 layered preset add-ons).
	for _, layer := range meta.RoutingLayers {
		if !layer.Enabled {
			continue
		}
		prefix := "layer-" + layer.ID + "-"
		if layer.BypassLAN {
			emitRuleSetRule(BuiltinRuleSetBypassLANID, RouteActionDirect, "", prefix, true)
		}
		for _, sid := range layer.RuleSetIDs {
			actOverride := ""
			if len(layer.RuleActions) > 0 {
				actOverride = layer.RuleActions[sid]
				if actOverride == "" {
					actOverride = layer.RuleActions[strings.ToLower(strings.TrimSpace(sid))]
				}
			}
			emitRuleSetRule(sid, actOverride, "", prefix, true)
		}
	}

	// 3c. Legacy attached profile-level RuleSetIDs ONLY when RuleSetLinks and RoutingLayers
	// are both empty (preserves 100% backward compatibility with pre-R1 profiles).
	if len(meta.RuleSetLinks) == 0 && len(meta.RoutingLayers) == 0 {
		for _, rawID := range meta.RuleSetIDs {
			emitRuleSetRule(rawID, "", "", "rs-", false)
		}
	}

	// Refresh compiledSets slice on plan because ensureCompiledSet may have added per-profile sets.
	plan.RuleSets = compiledSets
	// Non-desktop consumers still use the legacy app match/fallback. Only
	// desktop asks the router to constrain destination rules by process.
	if !scopeAppInclude && appMode == AppSplitInclude && len(appList) > 0 {
		filteredApps := make([]string, 0, len(appList))
		for _, a := range appList {
			if k := CanonicalSingleAppKey(a); k != "" && !plan.OverriddenSingleKeys[k] {
				filteredApps = append(filteredApps, a)
			}
		}
		if len(filteredApps) > 0 {
			if len(filteredApps) == 1 {
				plan.OverriddenSingleKeys[CanonicalSingleAppKey(filteredApps[0])] = true
			}
			plan.Rules = append(plan.Rules, CompiledRouteRule{
				ID:      "app-split-include",
				Name:    "App Split Include",
				Enabled: true,
				Apps:    filteredApps,
				Action:  selectedAction,
			})
		}
	}

	return plan
}
