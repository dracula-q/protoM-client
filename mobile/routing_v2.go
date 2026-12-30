package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// PreviewImportSyntaxJSON performs pure in-memory syntax validation and in-input duplicate
// detection with zero keystore/disk I/O for instant typing feedback (U2).
func (c *Controller) PreviewImportSyntaxJSON(raw []byte, allowExternal bool) string {
	opts := mobileImportOptions(allowExternal)
	prev := profiles.PreviewImportSyntax(raw, opts)
	return formatMobileImportPreviewJSON(prev)
}

func formatMobileImportPreviewJSON(prev profiles.ImportPreview) string {
	items := make([]mobilePreviewLine, 0, len(prev.Servers))
	for _, s := range prev.Servers {
		items = append(items, mobilePreviewLine{
			Line:        s.Line,
			Name:        profiles.SanitizeText(s.Name),
			Duplicate:   s.DuplicateInInput || s.DuplicateOfServerID != "",
			DuplicateOf: profiles.SanitizeText(s.DuplicateOfName),
		})
	}
	errs := make([]mobilePreviewLine, 0, len(prev.Errors))
	for _, e := range prev.Errors {
		errs = append(errs, mobilePreviewLine{
			Line:  e.Line,
			Error: profiles.SanitizeText(e.Message),
		})
	}
	return mustMarshalJSON(mobileImportPreview{
		OK:                  prev.Valid,
		Format:              prev.Format,
		ServerCount:         len(prev.Servers),
		BalanceMode:         prev.BalanceMode,
		SOCKS5:              profiles.SanitizeText(prev.SOCKS5),
		HTTP:                profiles.SanitizeText(prev.HTTP),
		HasAuth:             prev.HasAuth,
		RequiresExternalAck: prev.NeedsExternalAck,
		Items:               items,
		Errors:              errs,
	})
}

// SearchRoutingCatalogJSON searches presets, installed RuleSets, and declarative GeoSite/GeoIP
// service groups by name, country, zone, service, or tag (R2/R3).
func (c *Controller) SearchRoutingCatalogJSON(query string) string {
	var installed []profiles.RuleSet
	if c != nil {
		c.storeMu.RLock()
		ps := c.store
		c.storeMu.RUnlock()
		if ps != nil {
			installed = ps.ListRuleSets()
		}
	}
	return mustMarshalJSON(profiles.SearchRoutingCatalog(query, installed))
}

type mobileLayerOpResult struct {
	OK                 bool                       `json:"ok"`
	Profile            *profileItem               `json:"profile,omitempty"`
	RoutingStatus      core.RoutingApplyStatus    `json:"routing_status,omitempty"`
	PolicyRevision     uint64                     `json:"policy_revision,omitempty"`
	NeedsReconnect     bool                       `json:"needs_reconnect,omitempty"`
	NeedsCatchAll      bool                       `json:"needs_catch_all_choice,omitempty"`
	CatchAllCandidates []string                   `json:"catch_all_candidates,omitempty"`
	Conflicts          []profiles.RoutingConflict `json:"conflicts,omitempty"`
	Error              string                     `json:"error,omitempty"`
}

func (c *Controller) reloadActiveProfileRouting(meta profiles.ProfileMeta) (core.RoutingReloadResult, error) {
	if c == nil || c.engine == nil {
		return core.RoutingReloadResult{Status: core.RoutingStatusSaved}, errors.New("mobile: nil engine")
	}
	snap := c.engine.Snapshot()
	if snap.State != core.StateRunning || snap.ProfileID != meta.ID {
		return core.RoutingReloadResult{Status: core.RoutingStatusSaved, Reason: "profile is not the active session"}, nil
	}
	selected, known := c.vpnNativeAppScope(snap.SessionID)
	if !known {
		return core.RoutingReloadResult{
			Status: core.RoutingStatusPendingApply, PolicyRevision: snap.PolicyRevision,
			Reason: "VPN application filter not published yet",
		}, nil
	}
	filter, known := c.vpnPackageFilter(snap.SessionID)
	if !known {
		return core.RoutingReloadResult{Status: core.RoutingStatusPendingApply, PolicyRevision: snap.PolicyRevision, NeedsReconnect: true}, nil
	}
	if err := validateAndroidProfile(meta, filter.AppSplitConfig); err != nil {
		return core.RoutingReloadResult{Status: core.RoutingStatusPendingApply, PolicyRevision: snap.PolicyRevision, NeedsReconnect: true}, err
	}
	c.storeMu.RLock()
	ps := c.store
	ss := c.settingsStore
	c.storeMu.RUnlock()

	var splitCfg core.SplitTunnelConfig
	if ss != nil {
		norm := normalizeSplitTunnelSettings(ss.Get().SplitTunnel)
		if !filter.agreesWithSettings(norm) {
			return core.RoutingReloadResult{
				Status: core.RoutingStatusPendingApply, PolicyRevision: snap.PolicyRevision, NeedsReconnect: true,
				Reason: "Android package filter changed; reconnect to apply it",
			}, nil
		}
		if norm.Mode == "include" && len(norm.Apps)+len(norm.Domains)+len(norm.CIDRs) == 0 {
			return core.RoutingReloadResult{
				Status: core.RoutingStatusPendingApply, PolicyRevision: snap.PolicyRevision, NeedsReconnect: true,
				Reason: "VPN application or destination selection is empty",
			}, nil
		}
		splitCfg = vpnDestinationRules(norm)
	}
	var allSets []profiles.RuleSet
	var allServers []profiles.ServerMeta
	if ps != nil {
		allSets = ps.ListRuleSets()
		allServers = ps.ListServers()
	}
	rc := compileProfileRoutingConfig(meta, splitCfg, allSets, allServers)
	rc = withVPNAppSelectionFallback(rc, selected)
	return c.engine.ReloadRoutingForSession(snap.SessionID, &rc, splitCfg)
}

func (c *Controller) finishMobileLayerOp(meta profiles.ProfileMeta) string {
	snap := c.engine.Snapshot()
	isActive := snap.ProfileID == meta.ID && (snap.State == core.StateStarting || snap.State == core.StateRunning)
	status := core.RoutingStatusSaved
	policyRev := snap.PolicyRevision
	needsReconnect := isActive
	if isActive && snap.State == core.StateRunning {
		if rel, err := c.reloadActiveProfileRouting(meta); err == nil && rel.Applied {
			status = rel.Status
			policyRev = rel.PolicyRevision
			needsReconnect = false
		} else {
			status = core.RoutingStatusPendingApply
		}
	} else if isActive {
		status = core.RoutingStatusPendingApply
	}
	item := toProfileItem(meta)
	return mustMarshalJSON(mobileLayerOpResult{
		OK:             true,
		Profile:        &item,
		RoutingStatus:  status,
		PolicyRevision: policyRev,
		NeedsReconnect: needsReconnect,
	})
}

// ApplyRoutingLayerJSON attaches or updates a routing preset as a decoupled layer on profileID
// without mutating other profiles or global RuleSet.Enabled (R1).
func (c *Controller) ApplyRoutingLayerJSON(profileID, presetID, optionsJSON string) string {
	if c == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "controller is nil"})
	}
	var opts profiles.ApplyPresetOptions
	if strings.TrimSpace(optionsJSON) != "" {
		if err := json.Unmarshal([]byte(optionsJSON), &opts); err != nil {
			return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: profiles.RedactError(err)})
		}
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "store unavailable"})
	}
	meta, err := ps.ApplyRoutingLayer(strings.TrimSpace(profileID), strings.TrimSpace(presetID), opts)
	if err != nil {
		res := mobileLayerOpResult{
			OK:    false,
			Error: profiles.RedactError(err),
		}
		if errors.Is(err, profiles.ErrCatchAllConflict) {
			res.NeedsCatchAll = true
			if curMeta, gerr := ps.GetMeta(strings.TrimSpace(profileID)); gerr == nil {
				cands := []string{"profile"}
				for _, l := range curMeta.RoutingLayers {
					if l.Enabled && l.NormalizedCatchAllMode() == profiles.LayerCatchAllOverride {
						cands = append(cands, "layer:"+l.ID)
					}
				}
				cands = append(cands, "layer:"+strings.TrimSpace(presetID))
				res.CatchAllCandidates = cands
			}
		}
		return mustMarshalJSON(res)
	}
	return c.finishMobileLayerOp(meta)
}

// SetRoutingLayerEnabledJSON toggles an attached RoutingLayer on profileID, cleanly restoring
// the profile's own catch-all and rules when turned off (R1).
func (c *Controller) SetRoutingLayerEnabledJSON(profileID, layerID string, enabled bool) string {
	if c == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "store unavailable"})
	}
	meta, err := ps.SetRoutingLayerEnabled(strings.TrimSpace(profileID), strings.TrimSpace(layerID), enabled)
	if err != nil {
		return mustMarshalJSON(mobileLayerOpResult{
			OK:            false,
			NeedsCatchAll: errors.Is(err, profiles.ErrCatchAllConflict),
			Error:         profiles.RedactError(err),
		})
	}
	return c.finishMobileLayerOp(meta)
}

// RemoveRoutingLayerJSON detaches a RoutingLayer from profileID cleanly (R1).
func (c *Controller) RemoveRoutingLayerJSON(profileID, layerID string) string {
	if c == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "store unavailable"})
	}
	meta, err := ps.RemoveRoutingLayer(strings.TrimSpace(profileID), strings.TrimSpace(layerID))
	if err != nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	return c.finishMobileLayerOp(meta)
}

// SetProfileRuleSetLinkJSON creates or updates a per-profile RuleSetLink on profileID
// without affecting other profiles or global RuleSet.Enabled (R1).
func (c *Controller) SetProfileRuleSetLinkJSON(profileID, linkJSON string) string {
	if c == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "controller is nil"})
	}
	var link profiles.ProfileRuleSetLink
	if err := json.Unmarshal([]byte(linkJSON), &link); err != nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: "store unavailable"})
	}
	meta, err := ps.SetProfileRuleSetLink(strings.TrimSpace(profileID), link)
	if err != nil {
		return mustMarshalJSON(mobileLayerOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	return c.finishMobileLayerOp(meta)
}

type mobileRoutingPreviewDraft struct {
	RoutingRules           *[]profiles.RouteRule          `json:"routing_rules,omitempty"`
	RuleSetLinks           *[]profiles.ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	RoutingLayers          *[]profiles.RoutingLayer       `json:"routing_layers,omitempty"`
	DefaultRouteAction     *string                        `json:"default_route_action,omitempty"`
	DefaultRouteServerID   *string                        `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName *string                        `json:"default_route_server_name,omitempty"`
	CatchAllSource         *string                        `json:"catch_all_source,omitempty"`
	OSExcludedApps         []string                       `json:"os_excluded_apps,omitempty"`
}

// PreviewProfileRoutingChangesJSON runs pre-save conflict, safety-constraint, catch-all,
// and shadow analysis on profileID with optional draft overrides (R1).
func (c *Controller) PreviewProfileRoutingChangesJSON(profileID, draftJSON string) string {
	if c == nil {
		return mustMarshalJSON(profiles.RoutingPolicyPreview{EffectiveCatchAll: profiles.RouteActionProxy})
	}
	c.storeMu.RLock()
	ps := c.store
	ss := c.settingsStore
	c.storeMu.RUnlock()

	var meta profiles.ProfileMeta
	var allSets []profiles.RuleSet
	if ps != nil {
		allSets = ps.ListRuleSets()
		if loaded, err := ps.GetMeta(strings.TrimSpace(profileID)); err == nil {
			meta = loaded
		}
	}

	var draft mobileRoutingPreviewDraft
	if strings.TrimSpace(draftJSON) != "" {
		_ = json.Unmarshal([]byte(draftJSON), &draft)
	}
	if draft.RoutingRules != nil {
		meta.RoutingRules = slices.Clone(*draft.RoutingRules)
	}
	if draft.RuleSetLinks != nil {
		meta.RuleSetLinks = slices.Clone(*draft.RuleSetLinks)
	}
	if draft.RoutingLayers != nil {
		meta.RoutingLayers = make([]profiles.RoutingLayer, len(*draft.RoutingLayers))
		for i, l := range *draft.RoutingLayers {
			meta.RoutingLayers[i] = l.Clone()
		}
	}
	if draft.DefaultRouteAction != nil {
		meta.DefaultRouteAction = strings.TrimSpace(*draft.DefaultRouteAction)
	}
	if draft.DefaultRouteServerID != nil {
		meta.DefaultRouteServerID = strings.TrimSpace(*draft.DefaultRouteServerID)
	}
	if draft.DefaultRouteServerName != nil {
		meta.DefaultRouteServerName = strings.TrimSpace(*draft.DefaultRouteServerName)
	}
	if draft.CatchAllSource != nil {
		meta.CatchAllSource = strings.TrimSpace(*draft.CatchAllSource)
	}

	opts := profiles.RoutingAnalysisOptions{
		OSExcludedApps: slices.Clone(draft.OSExcludedApps),
	}
	if ss != nil {
		st := ss.Get()
		opts.KillSwitch = st.KillSwitch
		opts.IPv6Blocked = true
		if len(opts.OSExcludedApps) == 0 && strings.EqualFold(st.SplitTunnel.Mode, "exclude") {
			opts.OSExcludedApps = slices.Clone(st.SplitTunnel.Apps)
		}
	}
	snap := c.engine.Snapshot()
	if snap.ProfileID == meta.ID && (snap.State == core.StateRunning || snap.State == core.StateStarting) {
		opts.ActiveSession = true
	}
	return mustMarshalJSON(profiles.AnalyzeProfileRouting(meta, allSets, opts))
}

type mobileActiveRouteEvalResult struct {
	Active   bool                `json:"active"`
	Decision *core.RouteDecision `json:"decision,omitempty"`
}

// EvaluateActiveRouteJSON evaluates target against the LIVE active core session router,
// cleanly distinct from draft dry-run previews (R2).
func (c *Controller) EvaluateActiveRouteJSON(network, host, app string) string {
	if c == nil || c.engine == nil {
		return mustMarshalJSON(mobileActiveRouteEvalResult{Active: false})
	}
	snap := c.engine.Snapshot()
	selected, known := c.vpnNativeAppScope(snap.SessionID)
	f, current := c.vpnPackageFilter(snap.SessionID)
	scope := mobileRouteCheckScope{nativeSelected: selected, pending: !known || !current, filter: f}
	if d, outside := scope.outsidePackage(app); outside && snap.State == core.StateRunning {
		d.PolicySource = "active"
		return mustMarshalJSON(mobileActiveRouteEvalResult{Active: true, Decision: &d})
	}
	if selected || !known {
		app = ""
	}
	cleanHost := extractRouteTestHost(host)
	target := core.RouteTarget{
		Network: strings.TrimSpace(network),
		Host:    cleanHost,
		App:     strings.TrimSpace(app),
	}
	if ip, err := netip.ParseAddr(target.Host); err == nil {
		target.IP = ip
	}
	dec, active := c.engine.EvaluateActiveRouteForSession(snap.SessionID, target)
	if !active {
		return mustMarshalJSON(mobileActiveRouteEvalResult{Active: false})
	}
	dec = annotateRouteCheckScope(dec, scope)
	return mustMarshalJSON(mobileActiveRouteEvalResult{
		Active:   true,
		Decision: &dec,
	})
}

type mobileReloadResult struct {
	OK             bool                    `json:"ok"`
	Status         core.RoutingApplyStatus `json:"status"`
	PolicyRevision uint64                  `json:"policy_revision,omitempty"`
	NeedsReconnect bool                    `json:"needs_reconnect,omitempty"`
	Reason         string                  `json:"reason,omitempty"`
	Error          string                  `json:"error,omitempty"`
}

// ReloadActiveRoutingJSON atomically reloads the active profile's compiled routing policy
// into the running core.Engine session and reports core-confirmed Saved/PendingApply/Active status (R1).
func (c *Controller) ReloadActiveRoutingJSON() string {
	if c == nil || c.engine == nil {
		return mustMarshalJSON(mobileReloadResult{OK: false, Status: core.RoutingStatusSaved, Error: "controller is nil"})
	}
	snap := c.engine.Snapshot()
	if snap.State != core.StateRunning || snap.ProfileID == "" {
		return mustMarshalJSON(mobileReloadResult{
			OK:     true,
			Status: core.RoutingStatusSaved,
			Reason: "session is not running; changes apply on next connect",
		})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileReloadResult{OK: false, Status: core.RoutingStatusPendingApply, Error: "store unavailable"})
	}
	meta, err := ps.GetMeta(snap.ProfileID)
	if err != nil {
		return mustMarshalJSON(mobileReloadResult{OK: false, Status: core.RoutingStatusPendingApply, Error: profiles.RedactError(err)})
	}
	res, err := c.reloadActiveProfileRouting(meta)
	if err != nil {
		return mustMarshalJSON(mobileReloadResult{
			OK:             false,
			Status:         res.Status,
			PolicyRevision: res.PolicyRevision,
			NeedsReconnect: res.NeedsReconnect,
			Error:          profiles.RedactError(err),
		})
	}
	return mustMarshalJSON(mobileReloadResult{
		OK:             true,
		Status:         res.Status,
		PolicyRevision: res.PolicyRevision,
		NeedsReconnect: res.NeedsReconnect,
		Reason:         res.Reason,
	})
}

type mobileThroneIndexSyncResult struct {
	OK     bool                            `json:"ok"`
	Result *profiles.ThroneIndexSyncResult `json:"result,omitempty"`
	Error  string                          `json:"error,omitempty"`
}

// SyncThroneProfileIndexJSON performs Level-1 Throne country profile index sync (R3).
func (c *Controller) SyncThroneProfileIndexJSON(country string) string {
	if c == nil {
		return mustMarshalJSON(mobileThroneIndexSyncResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	hc := c.httpClient
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileThroneIndexSyncResult{OK: false, Error: "store unavailable"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := ps.SyncThroneProfileIndex(ctx, country, profiles.ThroneIndexSyncOptions{
		HTTPClient: hc,
		Mirror:     c.GetRuleSetMirror(),
	})
	if err != nil {
		return mustMarshalJSON(mobileThroneIndexSyncResult{OK: false, Error: profiles.RedactError(err)})
	}
	return mustMarshalJSON(mobileThroneIndexSyncResult{OK: true, Result: &res})
}

// MigrateLegacyAntiZapretJSON runs explicit user-confirmed migration of legacy AntiZapret
// (which previously pointed to Re:filter) to "antizapret" or "refilter" (R3).
func (c *Controller) MigrateLegacyAntiZapretJSON(target string) string {
	if c == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "store unavailable"})
	}
	saved, err := ps.MigrateLegacyAntiZapretSource(target)
	if err != nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	impact := ps.InspectRuleSetImpact(saved.ID)
	names := make([]string, 0, len(impact.Profiles))
	for _, p := range impact.Profiles {
		names = append(names, profiles.SanitizeText(p.ProfileName))
	}
	item := toMobileRuleSet(saved, names, activeMeta, c.currentLanguage())
	return mustMarshalJSON(mobileRuleSetOpResult{
		OK:               true,
		RuleSet:          &item,
		AffectedProfiles: names,
	})
}

// DuplicateRuleSetJSON clones a built-in or remote RuleSet into an editable manual copy (R2).
func (c *Controller) DuplicateRuleSetJSON(ruleSetID, newName string) string {
	if c == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "store unavailable"})
	}
	saved, err := ps.DuplicateRuleSetForEdit(strings.TrimSpace(ruleSetID), strings.TrimSpace(newName))
	if err != nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	item := toMobileRuleSet(saved, nil, activeMeta, c.currentLanguage())
	return mustMarshalJSON(mobileRuleSetOpResult{
		OK:      true,
		RuleSet: &item,
	})
}
