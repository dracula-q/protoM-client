package profiles

import (
	"fmt"
	"slices"
	"strings"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
)

// ApplyPresetOptions configures applying a routing preset as a decoupled layer on a profile (R1).
type ApplyPresetOptions struct {
	// MatchesOnly attaches the preset's rule sets without changing the profile's catch-all policy.
	MatchesOnly bool `json:"matches_only,omitempty"`
	// CatchAllChoice explicitly resolves catch-all precedence when multiple enabled layers
	// propose conflicting catch-all actions ("profile" or "layer:<layerID>").
	CatchAllChoice string `json:"catch_all_choice,omitempty"`
	// KeepExistingLayers preserves other enabled layers instead of disabling them.
	// When false (default 1-click preset switch), other layers are kept attached in disabled
	// state or replaced only in activation without touching personal rules/links/default action.
	KeepExistingLayers bool `json:"keep_existing_layers,omitempty"`
	// ExpectedRevision enforces optimistic concurrency against the target profile.
	ExpectedRevision uint64 `json:"expected_revision,omitempty"`
}

// RoutingConflict describes a pre-save routing conflict or safety constraint violation (R1).
type RoutingConflict struct {
	Severity  string   `json:"severity"` // "error" (blocking) or "warning"
	Code      string   `json:"code"`
	MessageEN string   `json:"message_en"`
	MessageRU string   `json:"message_ru"`
	RuleIDs   []string `json:"rule_ids,omitempty"`
	LayerIDs  []string `json:"layer_ids,omitempty"`
}

// RoutingRuleShadow reports when a higher-priority rule shadows a lower-priority rule/layer.
type RoutingRuleShadow struct {
	ShadowedID   string `json:"shadowed_id,omitempty"`
	ShadowedName string `json:"shadowed_name"`
	ByID         string `json:"by_id,omitempty"`
	ByName       string `json:"by_name"`
	Matcher      string `json:"matcher"`
}

// RoutingAnalysisOptions supplies runtime safety context for pre-save conflict detection (R1).
type RoutingAnalysisOptions struct {
	KillSwitch        bool     `json:"kill_switch,omitempty"`
	IPv6Blocked       bool     `json:"ipv6_blocked,omitempty"`
	OSExcludedApps    []string `json:"os_excluded_apps,omitempty"` // e.g., Android VpnService excluded packages
	SplitTunnelDirect bool     `json:"split_tunnel_direct,omitempty"`
	ActiveSession     bool     `json:"active_session,omitempty"`
	NeedsReconnect    bool     `json:"needs_reconnect,omitempty"`
}

// RoutingPolicyPreview summarizes effective catch-all, shadows, conflicts, and apply timing
// before a user saves or activates profile routing changes (R1).
type RoutingPolicyPreview struct {
	EffectiveCatchAll       string              `json:"effective_catch_all"`
	EffectiveCatchAllSource string              `json:"effective_catch_all_source"`
	ApplyTiming             string              `json:"apply_timing"` // "live_atomic", "needs_reconnect", or "next_connect"
	HasBlockingConflicts    bool                `json:"has_blocking_conflicts"`
	NeedsCatchAllChoice     bool                `json:"needs_catch_all_choice,omitempty"`
	CatchAllCandidates      []string            `json:"catch_all_candidates,omitempty"`
	Conflicts               []RoutingConflict   `json:"conflicts,omitempty"`
	Shadows                 []RoutingRuleShadow `json:"shadows,omitempty"`
}

func cloneProfileRuleSetLinks(in []ProfileRuleSetLink) []ProfileRuleSetLink {
	if len(in) == 0 {
		return nil
	}
	out := make([]ProfileRuleSetLink, len(in))
	for i, l := range in {
		out[i] = l.Clone()
	}
	return out
}

func cloneRoutingLayers(in []RoutingLayer) []RoutingLayer {
	if len(in) == 0 {
		return nil
	}
	out := make([]RoutingLayer, len(in))
	for i, l := range in {
		out[i] = l.Clone()
	}
	return out
}

func normalizeDefaultRouteActionStr(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	switch lower {
	case RouteActionProxy:
		return RouteActionProxy
	case RouteActionDirect:
		return RouteActionDirect
	case RouteActionBlock:
		return RouteActionBlock
	default:
		if strings.HasPrefix(lower, "server:") {
			if target := strings.TrimSpace(trimmed[len("server:"):]); target != "" {
				return "server:" + target
			}
		}
		return ""
	}
}

func hasLegacyRefilterURLs(rs RuleSet) bool {
	for _, u := range rs.EffectiveRemoteURLs() {
		if strings.Contains(strings.ToLower(u), "re-filter-lists") {
			return true
		}
	}
	return false
}

// materializeProfileRuleSetLinks converts legacy ProfileMeta.RuleSetIDs that
// are not yet represented in RuleSetLinks into explicit per-profile links,
// preserving existing links and their order.
func materializeProfileRuleSetLinks(prof *ProfileMeta, allSets []RuleSet) {
	if prof == nil || len(prof.RuleSetIDs) == 0 {
		return
	}
	rsEnabled := make(map[string]bool, len(allSets))
	for _, rs := range allSets {
		rsEnabled[strings.ToLower(strings.TrimSpace(rs.ID))] = rs.Enabled && !rs.GloballyDisabled
	}
	seen := make(map[string]bool, len(prof.RuleSetIDs)+len(prof.RuleSetLinks))
	for _, l := range prof.RuleSetLinks {
		if key := strings.ToLower(strings.TrimSpace(l.RuleSetID)); key != "" {
			seen[key] = true
		}
	}
	for _, rawID := range prof.RuleSetIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if seen[key] {
			continue
		}
		seen[key] = true
		en, ok := rsEnabled[key]
		if !ok {
			// Deleted/unknown RuleSets must not be resurrected from stale legacy
			// RuleSetIDs; only existing sets are materialized.
			continue
		}
		prof.RuleSetLinks = append(prof.RuleSetLinks, ProfileRuleSetLink{
			RuleSetID: id,
			Enabled:   en,
		})
	}
}

func syncLegacyRuleSetIDsFromLinks(prof *ProfileMeta) {
	if prof == nil {
		return
	}
	var ids []string
	seen := make(map[string]bool)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if !seen[key] {
			seen[key] = true
			ids = append(ids, id)
		}
	}
	for _, l := range prof.RuleSetLinks {
		if l.Enabled {
			add(l.RuleSetID)
		}
	}
	for _, layer := range prof.RoutingLayers {
		if !layer.Enabled {
			continue
		}
		if layer.BypassLAN {
			add(BuiltinRuleSetBypassLANID)
		}
		for _, sid := range layer.RuleSetIDs {
			add(sid)
		}
	}
	prof.RuleSetIDs = ids
}

// ResolveEffectiveCatchAll computes the destination fallback INSIDE the app scope,
// its source label ("profile", "layer:<id>", or "default"), and whether
// multiple enabled override layers have conflicting catch-all actions requiring an explicit choice.
func ResolveEffectiveCatchAll(meta ProfileMeta, baseDefault string) (action string, source string, conflictLayers []string) {
	defAct := normalizeDefaultRouteActionStr(baseDefault)
	if defAct == "" {
		defAct = RouteActionProxy
	}
	source = "default"
	if explicitCoreDef := meta.EffectiveDefaultRouteCoreAction(); explicitCoreDef != "" {
		defAct = explicitCoreDef
		source = "profile"
	}

	// Collect enabled layers that request catch-all override.
	var overrideLayers []RoutingLayer
	for _, layer := range meta.RoutingLayers {
		if !layer.Enabled {
			continue
		}
		if layer.NormalizedCatchAllMode() != LayerCatchAllOverride {
			continue
		}
		if act := normalizeDefaultRouteActionStr(vpnProfileFallback(layer.DefaultRouteAction)); act != "" {
			overrideLayers = append(overrideLayers, layer)
		}
	}

	if len(overrideLayers) > 0 {
		// Check if an explicit CatchAllSource resolves the choice.
		choice := strings.TrimSpace(meta.CatchAllSource)
		if strings.EqualFold(choice, "profile") {
			// User explicitly kept profile's own catch-all.
			source = "profile"
		} else if strings.HasPrefix(strings.ToLower(choice), "layer:") {
			wantID := strings.TrimSpace(choice[len("layer:"):])
			matched := false
			for _, l := range overrideLayers {
				if strings.EqualFold(l.ID, wantID) {
					defAct = normalizeDefaultRouteActionStr(vpnProfileFallback(l.DefaultRouteAction))
					source = "layer:" + l.ID
					matched = true
					break
				}
			}
			if !matched {
				// Chosen layer is disabled/removed -> fall back to remaining override layers.
				choice = ""
			}
		} else {
			choice = ""
		}

		if choice == "" {
			// Check whether all enabled override layers agree on the same catch-all.
			firstAct := normalizeDefaultRouteActionStr(vpnProfileFallback(overrideLayers[0].DefaultRouteAction))
			allAgree := true
			for i := 1; i < len(overrideLayers); i++ {
				if normalizeDefaultRouteActionStr(vpnProfileFallback(overrideLayers[i].DefaultRouteAction)) != firstAct {
					allAgree = false
					break
				}
			}
			if allAgree {
				defAct = firstAct
				source = "layer:" + overrideLayers[0].ID
			} else {
				// Conflicting catch-all across enabled layers!
				// Report conflict and use last enabled override deterministically only if forced.
				conflictLayers = make([]string, len(overrideLayers))
				for i, l := range overrideLayers {
					conflictLayers[i] = l.ID
				}
				// Safe fallback: prefer proxy over direct when unresolved conflict exists.
				defAct = RouteActionProxy
				source = "conflict"
			}
		}
	}

	return defAct, source, conflictLayers
}

// ApplyRoutingLayer attaches or updates a routing preset as a decoupled layer on profileID (R1).
// It NEVER overwrites other profiles, NEVER mutates global RuleSet.Enabled, and ALWAYS preserves
// the user's personal DefaultRouteAction, RoutingRules, AppSplit, and user RuleSetLinks.
func (s *Store) ApplyRoutingLayer(profileID, presetID string, opts ApplyPresetOptions) (ProfileMeta, error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return ProfileMeta{}, ErrProfileNotFound
	}
	preset, ok := GetRoutingPreset(presetID)
	if !ok {
		return ProfileMeta{}, ErrPresetNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ProfileMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ProfileMeta{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, merr
	}
	ensureBuiltinsInIndex(&next)

	pIdx := -1
	for i := range next.Profiles {
		if next.Profiles[i].ID == profileID {
			pIdx = i
			break
		}
	}
	if pIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, ErrProfileNotFound
	}

	prof := &next.Profiles[pIdx]
	if opts.ExpectedRevision > 0 && prof.Revision() != opts.ExpectedRevision {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, fmt.Errorf("%w: expected version %d, found %d", ErrProfileConflict, opts.ExpectedRevision, prof.Revision())
	}

	// Preserve any legacy attached RuleSetIDs as user links before adding a layer.
	materializeProfileRuleSetLinks(prof, next.RuleSets)

	catchAllMode := LayerCatchAllOverride
	if opts.MatchesOnly {
		catchAllMode = LayerCatchAllInherit
	}
	layerSets := make([]string, 0, len(preset.RuleSetIDs))
	bypassLAN := false
	for _, sid := range preset.RuleSetIDs {
		if strings.EqualFold(sid, BuiltinRuleSetBypassLANID) {
			bypassLAN = true
		} else {
			layerSets = append(layerSets, sid)
		}
	}
	newLayer := RoutingLayer{
		ID:                 preset.ID,
		PresetID:           preset.ID,
		Name:               preset.NameEN,
		Enabled:            true,
		RuleSetIDs:         layerSets,
		CatchAllMode:       catchAllMode,
		DefaultRouteAction: preset.DefaultRouteAction,
		BypassLAN:          bypassLAN,
		DNSMode:            preset.DNSMode,
		PrivateIPMode:      preset.PrivateIPMode,
		SourceVersion:      preset.SourceVersion,
	}

	layers := cloneRoutingLayers(prof.RoutingLayers)
	if !opts.KeepExistingLayers {
		// Disable other layers cleanly instead of deleting user choices, keeping personal rules intact.
		for i := range layers {
			if !strings.EqualFold(layers[i].ID, newLayer.ID) {
				layers[i].Enabled = false
			}
		}
	}
	replacedIdx := -1
	for i := range layers {
		if strings.EqualFold(layers[i].ID, newLayer.ID) {
			layers[i] = newLayer
			replacedIdx = i
			break
		}
	}
	if replacedIdx < 0 {
		layers = append(layers, newLayer)
	}

	candidate := prof.Clone()
	candidate.RoutingLayers = layers
	if strings.TrimSpace(opts.CatchAllChoice) != "" {
		candidate.CatchAllSource = strings.TrimSpace(opts.CatchAllChoice)
	} else if prof.NormalizedDefaultRouteAction() == RouteActionServer {
		// Adding a list of destinations must not unpin the user's chosen
		// server for the rest. An explicit source choice above still wins.
		candidate.CatchAllSource = "profile"
	} else if !opts.KeepExistingLayers {
		if opts.MatchesOnly {
			candidate.CatchAllSource = "profile"
		} else {
			candidate.CatchAllSource = "layer:" + newLayer.ID
		}
	} else if !opts.MatchesOnly {
		// Adding another catch-all-overriding layer without explicit CatchAllChoice:
		// clear any prior automatic single-layer CatchAllSource so conflicting layers
		// are explicitly detected and reported via ErrCatchAllConflict (R1).
		candidate.CatchAllSource = ""
	}

	// Check for unresolved catch-all conflict across multiple enabled override layers.
	_, _, conflicts := ResolveEffectiveCatchAll(candidate, RouteActionProxy)
	if len(conflicts) > 1 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, fmt.Errorf("%w: layers %s disagree on catch-all action", ErrCatchAllConflict, strings.Join(conflicts, ", "))
	}

	now := time.Now().UTC()
	prof.RoutingLayers = candidate.RoutingLayers
	prof.CatchAllSource = candidate.CatchAllSource
	syncLegacyRuleSetIDsFromLinks(prof)
	prof.SecretVer++
	prof.UpdatedAt = now
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)

	ret := next.Profiles[pIdx].Clone()
	resolveProfileServerNames(&ret, next.Servers)
	return ret, nil
}

// SetRoutingLayerEnabled toggles an attached RoutingLayer on profileID without touching
// personal RoutingRules, AppSplit, DefaultRouteAction, or any other profile (R1).
// Disabling a layer restores the profile's prior catch-all and rules immediately.
func (s *Store) SetRoutingLayerEnabled(profileID, layerID string, enabled bool) (ProfileMeta, error) {
	return s.mutateProfileRoutingLayers(profileID, func(prof *ProfileMeta, allSets []RuleSet) error {
		found := false
		for i := range prof.RoutingLayers {
			if strings.EqualFold(prof.RoutingLayers[i].ID, strings.TrimSpace(layerID)) {
				prof.RoutingLayers[i].Enabled = enabled
				found = true
				break
			}
		}
		if !found {
			return ErrRoutingLayerNotFound
		}
		if !enabled && strings.EqualFold(prof.CatchAllSource, "layer:"+strings.TrimSpace(layerID)) {
			prof.CatchAllSource = ""
		}
		if enabled {
			_, _, conflicts := ResolveEffectiveCatchAll(*prof, RouteActionProxy)
			if len(conflicts) > 1 {
				return fmt.Errorf("%w: layers %s disagree on catch-all action", ErrCatchAllConflict, strings.Join(conflicts, ", "))
			}
		}
		return nil
	})
}

// RemoveRoutingLayer detaches a RoutingLayer from profileID cleanly.
func (s *Store) RemoveRoutingLayer(profileID, layerID string) (ProfileMeta, error) {
	return s.mutateProfileRoutingLayers(profileID, func(prof *ProfileMeta, allSets []RuleSet) error {
		want := strings.TrimSpace(layerID)
		before := len(prof.RoutingLayers)
		prof.RoutingLayers = slices.DeleteFunc(cloneRoutingLayers(prof.RoutingLayers), func(l RoutingLayer) bool {
			return strings.EqualFold(l.ID, want)
		})
		if len(prof.RoutingLayers) == before {
			return ErrRoutingLayerNotFound
		}
		if strings.EqualFold(prof.CatchAllSource, "layer:"+want) {
			prof.CatchAllSource = ""
		}
		return nil
	})
}

// ReorderRoutingLayers reorders attached RoutingLayers on profileID according to layerIDs.
func (s *Store) ReorderRoutingLayers(profileID string, layerIDs []string) (ProfileMeta, error) {
	return s.mutateProfileRoutingLayers(profileID, func(prof *ProfileMeta, allSets []RuleSet) error {
		byID := make(map[string]RoutingLayer, len(prof.RoutingLayers))
		for _, l := range prof.RoutingLayers {
			byID[strings.ToLower(l.ID)] = l.Clone()
		}
		reordered := make([]RoutingLayer, 0, len(prof.RoutingLayers))
		used := make(map[string]bool, len(prof.RoutingLayers))
		for _, rawID := range layerIDs {
			key := strings.ToLower(strings.TrimSpace(rawID))
			if l, ok := byID[key]; ok && !used[key] {
				reordered = append(reordered, l)
				used[key] = true
			}
		}
		for _, l := range prof.RoutingLayers {
			key := strings.ToLower(l.ID)
			if !used[key] {
				reordered = append(reordered, l.Clone())
				used[key] = true
			}
		}
		prof.RoutingLayers = reordered
		return nil
	})
}

// SetProfileRuleSetLink creates or updates a single per-profile RuleSetLink on profileID
// (controlling per-profile enable/disable and optional action override) without mutating
// global RuleSet.Enabled or any other profile (R1).
func (s *Store) SetProfileRuleSetLink(profileID string, link ProfileRuleSetLink) (ProfileMeta, error) {
	return s.mutateProfileRoutingLayers(profileID, func(prof *ProfileMeta, allSets []RuleSet) error {
		sid := strings.TrimSpace(link.RuleSetID)
		if sid == "" {
			return ErrRuleSetNotFound
		}
		canonID := ""
		for _, rs := range allSets {
			if strings.EqualFold(rs.ID, sid) {
				canonID = rs.ID
				break
			}
		}
		if canonID == "" {
			return ErrRuleSetNotFound
		}
		materializeProfileRuleSetLinks(prof, allSets)
		clean := ProfileRuleSetLink{
			RuleSetID:  canonID,
			Enabled:    link.Enabled,
			Action:     strings.ToLower(strings.TrimSpace(link.Action)),
			ServerID:   strings.TrimSpace(link.ServerID),
			ServerName: strings.TrimSpace(link.ServerName),
		}
		found := false
		for i := range prof.RuleSetLinks {
			if strings.EqualFold(prof.RuleSetLinks[i].RuleSetID, canonID) {
				prof.RuleSetLinks[i] = clean
				found = true
				break
			}
		}
		if !found {
			prof.RuleSetLinks = append(prof.RuleSetLinks, clean)
		}
		return nil
	})
}

// ReorderProfileRuleSetLinks reorders user-attached RuleSetLinks on profileID.
func (s *Store) ReorderProfileRuleSetLinks(profileID string, ruleSetIDs []string) (ProfileMeta, error) {
	return s.mutateProfileRoutingLayers(profileID, func(prof *ProfileMeta, allSets []RuleSet) error {
		materializeProfileRuleSetLinks(prof, allSets)
		byID := make(map[string]ProfileRuleSetLink, len(prof.RuleSetLinks))
		for _, l := range prof.RuleSetLinks {
			byID[strings.ToLower(l.RuleSetID)] = l.Clone()
		}
		reordered := make([]ProfileRuleSetLink, 0, len(prof.RuleSetLinks))
		used := make(map[string]bool, len(prof.RuleSetLinks))
		for _, rawID := range ruleSetIDs {
			key := strings.ToLower(strings.TrimSpace(rawID))
			if l, ok := byID[key]; ok && !used[key] {
				reordered = append(reordered, l)
				used[key] = true
			}
		}
		for _, l := range prof.RuleSetLinks {
			key := strings.ToLower(l.RuleSetID)
			if !used[key] {
				reordered = append(reordered, l.Clone())
				used[key] = true
			}
		}
		prof.RuleSetLinks = reordered
		return nil
	})
}

func (s *Store) mutateProfileRoutingLayers(profileID string, mutate func(prof *ProfileMeta, allSets []RuleSet) error) (ProfileMeta, error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return ProfileMeta{}, ErrProfileNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	unlock, err := s.lockExclusive()
	if err != nil {
		return ProfileMeta{}, err
	}
	defer unlock()

	if err := s.loadIndexLocked(); err != nil {
		return ProfileMeta{}, err
	}

	next := s.cloneIndexLocked()
	written, replaced, _, merr := s.migrateIndexToLibraryLocked(&next)
	if merr != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, merr
	}
	ensureBuiltinsInIndex(&next)

	pIdx := -1
	for i := range next.Profiles {
		if next.Profiles[i].ID == profileID {
			pIdx = i
			break
		}
	}
	if pIdx < 0 {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, ErrProfileNotFound
	}

	prof := &next.Profiles[pIdx]
	if err := mutate(prof, next.RuleSets); err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}

	syncLegacyRuleSetIDsFromLinks(prof)
	prof.SecretVer++
	prof.UpdatedAt = time.Now().UTC()
	next.Revision++

	data, err := s.commitIndexLocked(next)
	if err != nil {
		s.rollbackSecretsAndBlobsLocked(written)
		return ProfileMeta{}, err
	}
	s.index = next
	if !s.inMemoryOnly {
		s.lastIndexRaw = data
	}
	s.cleanupSecretsAndBlobsLocked(replaced)

	ret := next.Profiles[pIdx].Clone()
	resolveProfileServerNames(&ret, next.Servers)
	return ret, nil
}

// DuplicateRuleSetForEdit clones a built-in or remote RuleSet into a new editable manual copy (R2).
func (s *Store) DuplicateRuleSetForEdit(ruleSetID, newName string) (RuleSet, error) {
	orig, err := s.GetRuleSet(ruleSetID)
	if err != nil {
		return RuleSet{}, err
	}
	cp := orig.Clone()
	cp.ID = ""
	cp.BuiltIn = false
	cp.TemplateKey = ""
	cp.Source = RuleSetSourceManual
	cp.LocalEdited = true
	cp.GloballyDisabled = false
	cp.Enabled = true
	cp.MigrationHint = ""
	name := SanitizeText(strings.TrimSpace(newName))
	if name == "" {
		name = orig.Name + " (copy)"
	}
	cp.Name = name
	return s.UpsertRuleSet(cp)
}

// AnalyzeProfileRouting performs pre-save conflict, safety-constraint, catch-all, and shadow
// analysis for meta against ruleSets (R1).
func AnalyzeProfileRouting(meta ProfileMeta, ruleSets []RuleSet, opts RoutingAnalysisOptions) RoutingPolicyPreview {
	if len(ruleSets) == 0 {
		ruleSets = BuiltinRuleSetTemplates()
	}
	rsByID := make(map[string]RuleSet, len(ruleSets))
	for _, rs := range ruleSets {
		rsByID[strings.ToLower(strings.TrimSpace(rs.ID))] = rs
	}

	effCatchAll, catchAllSrc, conflictLayers := ResolveEffectiveCatchAll(meta, RouteActionProxy)
	applyTiming := "next_connect"
	if opts.ActiveSession {
		if opts.NeedsReconnect {
			applyTiming = "needs_reconnect"
		} else {
			applyTiming = "live_atomic"
		}
	}

	preview := RoutingPolicyPreview{
		EffectiveCatchAll:       effCatchAll,
		EffectiveCatchAllSource: catchAllSrc,
		ApplyTiming:             applyTiming,
	}

	// 1. Conflicting catch-all across multiple enabled routing layers.
	if len(conflictLayers) > 1 {
		preview.NeedsCatchAllChoice = true
		preview.CatchAllCandidates = append([]string{"profile"}, func() []string {
			out := make([]string, len(conflictLayers))
			for i, id := range conflictLayers {
				out[i] = "layer:" + id
			}
			return out
		}()...)
		preview.HasBlockingConflicts = true
		preview.Conflicts = append(preview.Conflicts, RoutingConflict{
			Severity:  "error",
			Code:      "catch_all_conflict",
			MessageEN: "Multiple enabled routing layers propose conflicting catch-all actions. Choose which catch-all to apply or switch one layer to matches-only.",
			MessageRU: "Несколько включённых слоёв маршрутизации задают противоречивое действие для остального трафика. Выберите политику явно или включите режим «только совпадения».",
			LayerIDs:  conflictLayers,
		})
	}

	// 2. Check explicit rules for contradictory duplicate matchers, unknown servers,
	//    globally disabled sets, and OS-excluded app vs server-pinning conflicts.
	serverNames := config.NewServerNameIndex(meta.ServerNames)
	knownIDs := make(map[string]bool, len(meta.ServerIDs))
	for _, sid := range meta.ServerIDs {
		if sid != "" {
			knownIDs[sid] = true
		}
	}

	osExcluded := make(map[string]bool, len(opts.OSExcludedApps))
	for _, a := range opts.OSExcludedApps {
		if k := strings.ToLower(strings.TrimSpace(a)); k != "" {
			osExcluded[k] = true
		}
	}
	appSplitExcluded := make(map[string]bool)
	if meta.AppSplit.NormalizedMode() == AppSplitExclude {
		for _, a := range meta.AppSplit.Apps {
			if k := strings.ToLower(strings.TrimSpace(a)); k != "" {
				appSplitExcluded[k] = true
			}
		}
	}

	type seenRule struct {
		id     string
		name   string
		action string
	}
	seenMatchers := make(map[string]seenRule)

	for _, rr := range meta.RoutingRules {
		if !rr.Enabled {
			continue
		}
		label := strings.TrimSpace(rr.Comment)
		if label == "" {
			label = strings.TrimSpace(rr.Value)
		}
		act := strings.ToLower(strings.TrimSpace(rr.Action))
		fullAct := act
		if act == RouteActionServer {
			target := strings.TrimSpace(rr.ServerName)
			if target == "" {
				target = strings.TrimSpace(rr.ServerID)
			}
			index, lookupErr := serverNames.Lookup(target)
			if lookupErr == nil {
				target = meta.ServerNames[index]
			}
			fullAct = "server:" + target
			if (len(meta.ServerNames) > 0 || len(knownIDs) > 0) && target != "" && lookupErr != nil && !knownIDs[target] && !knownIDs[strings.TrimSpace(rr.ServerID)] {
				preview.HasBlockingConflicts = true
				preview.Conflicts = append(preview.Conflicts, RoutingConflict{
					Severity:  "error",
					Code:      "unknown_server",
					MessageEN: fmt.Sprintf("Rule %q references server %q which is not in this profile.", label, SanitizeText(target)),
					MessageRU: fmt.Sprintf("Правило «%s» указывает на сервер «%s», которого нет в этом профиле.", label, SanitizeText(target)),
					RuleIDs:   []string{rr.ID},
				})
			}
		}

		mt := strings.ToLower(strings.TrimSpace(rr.MatchType))
		val := strings.TrimSpace(rr.Value)
		var key string
		switch mt {
		case RouteMatchDomainExact:
			key = CanonicalSingleDomainKey("full:"+val, false)
		case RouteMatchDomainKeyword:
			key = "keyword:" + strings.ToLower(val)
		case RouteMatchCIDR:
			key = CanonicalSingleCIDRKey(val)
		case RouteMatchApp:
			key = CanonicalSingleAppKey(val)
			appKey := strings.ToLower(val)
			// R1 critical guard: cannot promise routing through VPN/server for an OS-excluded app!
			if (act == RouteActionServer || act == RouteActionProxy) && osExcluded[appKey] {
				preview.HasBlockingConflicts = true
				preview.Conflicts = append(preview.Conflicts, RoutingConflict{
					Severity:  "error",
					Code:      "os_excluded_app_conflict",
					MessageEN: fmt.Sprintf("App %q is excluded by OS VPN settings and cannot be routed through VPN or a pinned server.", SanitizeText(val)),
					MessageRU: fmt.Sprintf("Приложение «%s» исключено из VPN на уровне ОС — невозможно направить его трафик через VPN или конкретный сервер.", SanitizeText(val)),
					RuleIDs:   []string{rr.ID},
				})
			} else if (act == RouteActionServer || act == RouteActionProxy) && appSplitExcluded[appKey] {
				preview.Shadows = append(preview.Shadows, RoutingRuleShadow{
					ShadowedID:   "app-split-exclude",
					ShadowedName: "App Split Exclude",
					ByID:         rr.ID,
					ByName:       label,
					Matcher:      val,
				})
			}
		case RouteMatchRuleSet:
			key = "ruleset:" + strings.ToLower(val)
			if rs, ok := rsByID[strings.ToLower(val)]; ok && rs.GloballyDisabled {
				preview.Conflicts = append(preview.Conflicts, RoutingConflict{
					Severity:  "warning",
					Code:      "ruleset_globally_disabled",
					MessageEN: fmt.Sprintf("Rule set %q is globally disabled and will not match traffic until re-enabled.", rs.Name),
					MessageRU: fmt.Sprintf("Набор правил «%s» глобально выключен и не будет применяться до повторного включения.", rs.Name),
					RuleIDs:   []string{rr.ID},
				})
			}
		default:
			key = CanonicalSingleDomainKey(val, true)
		}

		if key != "" {
			if prev, dup := seenMatchers[key]; dup {
				if prev.action != fullAct {
					preview.HasBlockingConflicts = true
					preview.Conflicts = append(preview.Conflicts, RoutingConflict{
						Severity:  "error",
						Code:      "conflicting_rules",
						MessageEN: fmt.Sprintf("Rule %q (%s) contradicts earlier rule %q (%s) on %s.", label, fullAct, prev.name, prev.action, val),
						MessageRU: fmt.Sprintf("Правило «%s» (%s) противоречит более раннему правилу «%s» (%s) для %s.", label, fullAct, prev.name, prev.action, val),
						RuleIDs:   []string{prev.id, rr.ID},
					})
				} else {
					preview.Shadows = append(preview.Shadows, RoutingRuleShadow{
						ShadowedID:   rr.ID,
						ShadowedName: label,
						ByID:         prev.id,
						ByName:       prev.name,
						Matcher:      val,
					})
				}
			} else {
				seenMatchers[key] = seenRule{id: rr.ID, name: label, action: fullAct}
			}
		}

		// Kill Switch safety warning when an explicit rule requests direct bypass.
		if opts.KillSwitch && act == RouteActionDirect {
			preview.Conflicts = append(preview.Conflicts, RoutingConflict{
				Severity:  "warning",
				Code:      "killswitch_blocks_direct",
				MessageEN: fmt.Sprintf("Kill Switch is active: direct bypass for %q is overridden by mandatory leak protection.", label),
				MessageRU: fmt.Sprintf("Включён Kill Switch: прямой обход для «%s» ограничен обязательной защитой от утечек.", label),
				RuleIDs:   []string{rr.ID},
			})
		}
	}

	// 3. Check DefaultRouteAction == "server" references a known server in profile, and
	//    Kill Switch vs direct catch-all or active direct layers.
	if meta.NormalizedDefaultRouteAction() == RouteActionServer {
		target := strings.TrimSpace(meta.DefaultRouteServerName)
		if target == "" {
			target = strings.TrimSpace(meta.DefaultRouteServerID)
		}
		_, lookupErr := serverNames.Lookup(target)
		if (len(meta.ServerNames) > 0 || len(knownIDs) > 0) && target != "" && lookupErr != nil && !knownIDs[target] && !knownIDs[strings.TrimSpace(meta.DefaultRouteServerID)] {
			preview.HasBlockingConflicts = true
			preview.Conflicts = append(preview.Conflicts, RoutingConflict{
				Severity:  "error",
				Code:      "unknown_default_server",
				MessageEN: fmt.Sprintf("Catch-all policy references server %q which is not in this profile.", SanitizeText(target)),
				MessageRU: fmt.Sprintf("Политика «Остальное» указывает на сервер «%s», которого нет в этом профиле.", SanitizeText(target)),
			})
		}
	}
	if opts.KillSwitch && effCatchAll == RouteActionDirect {
		preview.Conflicts = append(preview.Conflicts, RoutingConflict{
			Severity:  "warning",
			Code:      "killswitch_blocks_direct_catchall",
			MessageEN: "Kill Switch is enabled: direct catch-all traffic will not bypass mandatory leak protection.",
			MessageRU: "Включён Kill Switch: политика «Остальное → Напрямую» не обходит обязательную защиту от утечек.",
		})
	}

	// 4. Warn if attached RuleSetLinks or RoutingLayers reference a globally disabled RuleSet.
	checkedDisabled := make(map[string]bool)
	checkSet := func(sid, layerID string) {
		key := strings.ToLower(strings.TrimSpace(sid))
		if key == "" || checkedDisabled[key] {
			return
		}
		if rs, ok := rsByID[key]; ok && rs.GloballyDisabled {
			checkedDisabled[key] = true
			c := RoutingConflict{
				Severity:  "warning",
				Code:      "ruleset_globally_disabled",
				MessageEN: fmt.Sprintf("Rule set %q is globally disabled across all profiles.", rs.Name),
				MessageRU: fmt.Sprintf("Набор правил «%s» глобально выключен для всех профилей.", rs.Name),
			}
			if layerID != "" {
				c.LayerIDs = []string{layerID}
			}
			preview.Conflicts = append(preview.Conflicts, c)
		}
	}
	for _, link := range meta.RuleSetLinks {
		if link.Enabled {
			checkSet(link.RuleSetID, "")
		}
	}
	for _, layer := range meta.RoutingLayers {
		if !layer.Enabled {
			continue
		}
		for _, sid := range layer.RuleSetIDs {
			checkSet(sid, layer.ID)
		}
	}

	return preview
}
