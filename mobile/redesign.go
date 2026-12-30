package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
)

// --- Live Connections ---

// ConnectionsJSON returns a JSON snapshot of active and recently closed
// connections tracked by core.Engine with all string fields sanitized.
func (c *Controller) ConnectionsJSON() string {
	if c == nil || c.engine == nil {
		return `{"active_count":0,"closed_count":0,"connections":[]}`
	}
	return mustMarshalJSON(c.engine.ConnectionsSnapshot())
}

// ClearClosedConnections removes retained closed connections from the engine
// tracker while preserving currently active flows.
func (c *Controller) ClearClosedConnections() {
	if c == nil || c.engine == nil {
		return
	}
	c.engine.ClearConnections()
}

// --- Shared Server Library CRUD ---

type mobileServerLibraryItem struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	SubscriptionID string   `json:"subscription_id,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	ProfileIDs     []string `json:"profile_ids,omitempty"`
	ProfileNames   []string `json:"profile_names,omitempty"`
	LatencyMs      int64    `json:"latency_ms,omitempty"`
	Reachable      *bool    `json:"reachable,omitempty"`
	CreatedAt      string   `json:"created_at,omitempty"`
	UpdatedAt      string   `json:"updated_at,omitempty"`
}

type mobileServerOpResult struct {
	OK     bool                     `json:"ok"`
	Server *mobileServerLibraryItem `json:"server,omitempty"`
	Error  string                   `json:"error,omitempty"`
}

type mobileServerDeleteResult struct {
	OK               bool     `json:"ok"`
	AffectedProfiles []string `json:"affected_profiles,omitempty"`
	Error            string   `json:"error,omitempty"`
}

func toMobileServerItem(m profiles.ServerMeta, impact profiles.ServerImpact) mobileServerLibraryItem {
	pIDs := make([]string, 0, len(impact.Profiles))
	pNames := make([]string, 0, len(impact.Profiles))
	for _, ref := range impact.Profiles {
		pIDs = append(pIDs, ref.ProfileID)
		pNames = append(pNames, profiles.SanitizeText(ref.ProfileName))
	}
	item := mobileServerLibraryItem{
		ID:             m.ID,
		Name:           profiles.SanitizeText(m.Name),
		SubscriptionID: m.SubscriptionID,
		Tags:           slices.Clone(m.Tags),
		ProfileIDs:     pIDs,
		ProfileNames:   pNames,
		LatencyMs:      m.LastLatencyMs,
		Reachable:      m.LastProbeOK,
	}
	if !m.CreatedAt.IsZero() {
		item.CreatedAt = m.CreatedAt.UTC().Format(time.RFC3339)
	}
	if !m.UpdatedAt.IsZero() {
		item.UpdatedAt = m.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return item
}

// ListServersJSON returns a JSON array of all shared library servers with
// profile usage metadata and zero secrets.
func (c *Controller) ListServersJSON() string {
	if c == nil {
		return "[]"
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return "[]"
	}
	_ = ps.EnsureLibrary()
	list := ps.ListServers()
	out := make([]mobileServerLibraryItem, 0, len(list))
	for _, srv := range list {
		out = append(out, toMobileServerItem(srv, ps.InspectServerImpact(srv.ID)))
	}
	return mustMarshalJSON(out)
}

// GetServerImpactJSON reports which profiles reference serverID.
func (c *Controller) GetServerImpactJSON(serverID string) string {
	if c == nil {
		return `{"server_id":"","profiles":[]}`
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return `{"server_id":"","profiles":[]}`
	}
	return mustMarshalJSON(ps.InspectServerImpact(strings.TrimSpace(serverID)))
}

// RenameServer updates a shared server library entry's display name.
func (c *Controller) RenameServer(serverID, newName string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	cleanName := strings.TrimSpace(profiles.SanitizeText(newName))
	if cleanName == "" {
		return errors.New("mobile: server name cannot be empty")
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return errors.New("mobile: store unavailable")
	}
	meta, err := ps.GetServerMeta(strings.TrimSpace(serverID))
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if _, err := ps.UpdateServer(meta.ID, "", cleanName, meta.Tags); err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

// DuplicateServerJSON clones a shared server entry as an independent record.
func (c *Controller) DuplicateServerJSON(serverID, newName string) string {
	if c == nil {
		return mustMarshalJSON(mobileServerOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileServerOpResult{OK: false, Error: "store unavailable"})
	}
	srv, err := ps.DuplicateServer(strings.TrimSpace(serverID), strings.TrimSpace(profiles.SanitizeText(newName)))
	if err != nil {
		return mustMarshalJSON(mobileServerOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	item := toMobileServerItem(srv, ps.InspectServerImpact(srv.ID))
	return mustMarshalJSON(mobileServerOpResult{OK: true, Server: &item})
}

// DeleteServerJSON removes a shared server from the library with replacement or
// unlink handling, refusing to silently remove the last server of an active session.
func (c *Controller) DeleteServerJSON(serverID, replacementServerID string, forceUnlink bool) string {
	if c == nil {
		return mustMarshalJSON(mobileServerDeleteResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileServerDeleteResult{OK: false, Error: "store unavailable"})
	}

	snap := c.engine.Snapshot()
	activeProfileID := ""
	if snap.State == core.StateStarting || snap.State == core.StateRunning || snap.State == core.StateStopping {
		activeProfileID = snap.ProfileID
	}

	sid := strings.TrimSpace(serverID)
	impact := ps.InspectServerImpact(sid)
	affected := make([]string, 0, len(impact.Profiles))
	for _, ref := range impact.Profiles {
		affected = append(affected, profiles.SanitizeText(ref.ProfileName))
	}

	err := ps.DeleteServer(sid, profiles.DeleteServerOptions{
		ActiveProfileID:     activeProfileID,
		ReplacementServerID: strings.TrimSpace(replacementServerID),
		UnlinkFromProfiles:  forceUnlink,
		DeleteEmptyProfiles: false,
	})
	if err != nil {
		return mustMarshalJSON(mobileServerDeleteResult{
			OK:               false,
			AffectedProfiles: affected,
			Error:            profiles.RedactError(err),
		})
	}
	return mustMarshalJSON(mobileServerDeleteResult{
		OK:               true,
		AffectedProfiles: affected,
	})
}

// ProbeServerJSON probes a single shared library server and records its latency.
func (c *Controller) ProbeServerJSON(serverID string) string {
	if c == nil {
		return mustMarshalJSON(core.ProbeResult{Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(core.ProbeResult{Error: "store unavailable"})
	}
	loaded, err := ps.LoadServer(strings.TrimSpace(serverID))
	if err != nil {
		return mustMarshalJSON(core.ProbeResult{Error: profiles.RedactError(err)})
	}

	cfg := &config.Client{
		Links: []string{loaded.RawLink},
		Balance: config.Balance{
			Mode: "single",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultProbeTimeout)
	defer cancel()

	hooks := buildSocketHooksWithPolicy(c.bridge, nil, c.vpnProtectionRequired)
	res, _ := c.engine.Probe(ctx, cfg, 0, hooks)
	res.ServerName = profiles.SanitizeText(loaded.Meta.Name)
	res.Error = profiles.SanitizeText(res.Error)
	_, _ = ps.RecordServerProbe(loaded.Meta.ID, res.Reachable, res.LatencyMs, time.Now().UTC())
	return mustMarshalJSON(res)
}

// --- Profile Detail Editor & Duplication ---

type mobileRouteRule struct {
	ID             string           `json:"id,omitempty"`
	Name           string           `json:"name,omitempty"`
	Enabled        *bool            `json:"enabled,omitempty"`
	Strict         bool             `json:"strict,omitempty"`
	ServerID       string           `json:"server_id,omitempty"`
	Comment        string           `json:"comment,omitempty"`
	Network        string           `json:"network,omitempty"`
	Domains        []string         `json:"domains,omitempty"`
	DomainSuffixes []string         `json:"domain_suffixes,omitempty"`
	DomainKeywords []string         `json:"domain_keywords,omitempty"`
	CIDRs          []string         `json:"cidrs,omitempty"`
	RuleSets       []string         `json:"rule_sets,omitempty"`
	Apps           []string         `json:"apps,omitempty"`
	Action         core.RouteAction `json:"action"`
}

func (r mobileRouteRule) isEnabled() bool {
	return r.Enabled == nil || *r.Enabled
}

type mobileRoutingConfig struct {
	ExpectedRevision uint64            `json:"expected_revision,omitempty"`
	Rules            []mobileRouteRule `json:"rules"`
	RuleSets         []core.RuleSet    `json:"rule_sets,omitempty"`
	DefaultAction    core.RouteAction  `json:"default_action,omitempty"`
}

type mobileProfileDetail struct {
	ID                     string                        `json:"id"`
	Name                   string                        `json:"name"`
	Revision               uint64                        `json:"revision"`
	SubscriptionID         string                        `json:"subscription_id,omitempty"`
	ServerIDs              []string                      `json:"server_ids"`
	ServerNames            []string                      `json:"server_names"`
	BalanceMode            string                        `json:"balance_mode"`
	ActiveCount            int                           `json:"active_count"`
	Failover               bool                          `json:"failover"`
	RuleSetIDs             []string                      `json:"rule_set_ids,omitempty"`
	RuleSetLinks           []profiles.ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	RoutingLayers          []profiles.RoutingLayer       `json:"routing_layers,omitempty"`
	CatchAllSource         string                        `json:"catch_all_source,omitempty"`
	DefaultRouteAction     string                        `json:"default_route_action,omitempty"`
	DefaultRouteServerID   string                        `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName string                        `json:"default_route_server_name,omitempty"`
	EffectiveCatchAll      string                        `json:"effective_catch_all,omitempty"`
	ActivePresetID         string                        `json:"active_preset_id,omitempty"`
	RoutingStatus          core.RoutingApplyStatus       `json:"routing_status,omitempty"`
	ActivePolicyRevision   uint64                        `json:"active_policy_revision,omitempty"`
	IsActiveSessionProfile bool                          `json:"is_active_session_profile,omitempty"`
	Routing                mobileRoutingConfig           `json:"routing"`
	AllowExternalListen    bool                          `json:"allow_external_listen"`
	HasAuth                bool                          `json:"has_auth"`
}

// mobileProfileDetailPatch distinguishes omitted fields (nil) from explicit false/0/empty slice
// so partial saves NEVER reset untouched profile settings, rules, or secrets (F02).
type mobileProfileDetailPatch struct {
	ID                     string                         `json:"id"`
	ExpectedRevision       uint64                         `json:"expected_revision,omitempty"`
	Revision               uint64                         `json:"revision,omitempty"`
	Name                   *string                        `json:"name,omitempty"`
	SubscriptionID         *string                        `json:"subscription_id,omitempty"`
	ServerIDs              *[]string                      `json:"server_ids,omitempty"`
	ServerNames            *[]string                      `json:"server_names,omitempty"`
	BalanceMode            *string                        `json:"balance_mode,omitempty"`
	ActiveCount            *int                           `json:"active_count,omitempty"`
	Failover               *bool                          `json:"failover,omitempty"`
	RuleSetIDs             *[]string                      `json:"rule_set_ids,omitempty"`
	RuleSetLinks           *[]profiles.ProfileRuleSetLink `json:"rule_set_links,omitempty"`
	RoutingLayers          *[]profiles.RoutingLayer       `json:"routing_layers,omitempty"`
	CatchAllSource         *string                        `json:"catch_all_source,omitempty"`
	DefaultRouteAction     *string                        `json:"default_route_action,omitempty"`
	DefaultRouteServerID   *string                        `json:"default_route_server_id,omitempty"`
	DefaultRouteServerName *string                        `json:"default_route_server_name,omitempty"`
	Routing                *mobileRoutingConfig           `json:"routing,omitempty"`
	AllowExternalListen    *bool                          `json:"allow_external_listen,omitempty"`
}

type mobileProfileSaveResult struct {
	OK             bool                       `json:"ok"`
	Profile        *profileItem               `json:"profile,omitempty"`
	NeedsReconnect bool                       `json:"needs_reconnect,omitempty"`
	RoutingStatus  core.RoutingApplyStatus    `json:"routing_status,omitempty"`
	PolicyRevision uint64                     `json:"policy_revision,omitempty"`
	Conflicts      []profiles.RoutingConflict `json:"conflicts,omitempty"`
	Error          string                     `json:"error,omitempty"`
}

// GetProfileDetailJSON returns the editable non-secret details and routing rules of profileID.
func (c *Controller) GetProfileDetailJSON(profileID string) string {
	if c == nil {
		return "{}"
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return "{}"
	}
	_ = ps.EnsureLibrary()
	meta, err := ps.GetMeta(strings.TrimSpace(profileID))
	if err != nil {
		return "{}"
	}
	allSets := ps.ListRuleSets()
	allServers := ps.ListServers()
	routing := profileRulesToMobileRouting(meta.RoutingRules, allSets, allServers)
	defAction := meta.NormalizedDefaultRouteAction()
	if defCoreAct := meta.EffectiveDefaultRouteCoreAction(); defCoreAct != "" {
		routing.DefaultAction = core.RouteAction(defCoreAct)
	}
	effCatchAll, _, _ := profiles.ResolveEffectiveCatchAll(meta, profiles.RouteActionProxy)
	snap := c.engine.Snapshot()
	isActive := snap.ProfileID == meta.ID && (snap.State == core.StateRunning || snap.State == core.StateStarting)
	routingStatus := core.RoutingStatusSaved
	if isActive {
		routingStatus = core.RoutingStatusActive
	}
	detail := mobileProfileDetail{
		ID:                     meta.ID,
		Name:                   profiles.SanitizeText(meta.Name),
		Revision:               meta.Revision(),
		SubscriptionID:         meta.SubscriptionID,
		ServerIDs:              slices.Clone(meta.ServerIDs),
		ServerNames:            slices.Clone(meta.ServerNames),
		BalanceMode:            meta.EffectiveBalanceMode(),
		ActiveCount:            meta.BalanceActive,
		Failover:               meta.FailoverEnabled(),
		RuleSetIDs:             slices.Clone(meta.RuleSetIDs),
		RuleSetLinks:           slices.Clone(meta.RuleSetLinks),
		RoutingLayers:          slices.Clone(meta.RoutingLayers),
		CatchAllSource:         meta.CatchAllSource,
		DefaultRouteAction:     defAction,
		DefaultRouteServerID:   meta.DefaultRouteServerID,
		DefaultRouteServerName: profiles.SanitizeText(meta.DefaultRouteServerName),
		EffectiveCatchAll:      effCatchAll,
		ActivePresetID:         profiles.DetectActiveRoutingPreset(meta, allSets),
		RoutingStatus:          routingStatus,
		ActivePolicyRevision:   snap.PolicyRevision,
		IsActiveSessionProfile: isActive,
		Routing:                routing,
		AllowExternalListen:    meta.ModeDefaults.AllowExternalListen,
		HasAuth:                meta.HasAuth,
	}
	return mustMarshalJSON(detail)
}

func resolveServerIDsFromNames(servers []profiles.ServerMeta, names []string) ([]string, error) {
	labels := make([]string, len(servers))
	for i, srv := range servers {
		labels[i] = srv.Name
	}
	index := config.NewServerNameIndex(labels)
	out := make([]string, 0, len(names))
	for _, want := range names {
		i, err := index.Lookup(want)
		if err != nil {
			return nil, fmt.Errorf("%w %q", err, profiles.SanitizeText(want))
		}
		out = append(out, servers[i].ID)
	}
	return out, nil
}

// SaveProfileDetailJSON creates or atomically patches a connection profile from detailJSON,
// preserving all untouched settings, disabled/strict rules, RuleSet order, and encrypted secrets (F02).
func (c *Controller) SaveProfileDetailJSON(detailJSON string) string {
	if c == nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "controller is nil"})
	}
	var req mobileProfileDetailPatch
	if err := json.Unmarshal([]byte(detailJSON), &req); err != nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: fmt.Sprintf("invalid profile JSON: %s", profiles.RedactError(err))})
	}

	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "store unavailable"})
	}
	_ = ps.EnsureLibrary()

	pid := strings.TrimSpace(req.ID)
	allServers := ps.ListServers()
	var (
		meta profiles.ProfileMeta
		err  error
	)
	if (req.ServerIDs == nil || len(*req.ServerIDs) == 0) && req.ServerNames != nil && len(*req.ServerNames) > 0 {
		ids, err := resolveServerIDsFromNames(allServers, *req.ServerNames)
		if err != nil {
			return mustMarshalJSON(mobileProfileSaveResult{Error: profiles.RedactError(err)})
		}
		req.ServerIDs = &ids
	}
	if pid == "" {
		cleanName := ""
		if req.Name != nil {
			cleanName = strings.TrimSpace(profiles.SanitizeText(*req.Name))
		}
		if cleanName == "" {
			return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "profile name cannot be empty"})
		}
		var serverIDs []string
		if req.ServerIDs != nil {
			serverIDs = slices.Clone(*req.ServerIDs)
		}
		balMode := "single"
		if req.BalanceMode != nil && strings.TrimSpace(*req.BalanceMode) != "" {
			balMode = strings.TrimSpace(*req.BalanceMode)
		}
		activeCount := 0
		if req.ActiveCount != nil {
			activeCount = *req.ActiveCount
		}
		var failoverPtr *bool
		if req.Failover != nil {
			f := *req.Failover
			failoverPtr = &f
		}
		var ruleSetIDs []string
		if req.RuleSetIDs != nil {
			ruleSetIDs = slices.Clone(*req.RuleSetIDs)
		}
		var routingRules []profiles.RouteRule
		if req.Routing != nil {
			routingRules = mobileRoutingToProfileRules(*req.Routing, allServers)
		}
		defRouteAction := ""
		defRouteSrvID := ""
		defRouteSrvName := ""
		if req.DefaultRouteAction != nil {
			defRouteAction = normalizeProfileDefaultAction(*req.DefaultRouteAction)
		} else if req.Routing != nil && req.Routing.DefaultAction != "" {
			defRouteAction = normalizeProfileDefaultAction(string(req.Routing.DefaultAction))
		}
		if req.DefaultRouteServerID != nil {
			defRouteSrvID = strings.TrimSpace(*req.DefaultRouteServerID)
		}
		if req.DefaultRouteServerName != nil {
			defRouteSrvName = strings.TrimSpace(*req.DefaultRouteServerName)
		}
		allowExt := false
		if req.AllowExternalListen != nil {
			allowExt = *req.AllowExternalListen
		}
		spec := profiles.ProfileSpec{
			Name:                   cleanName,
			ServerIDs:              serverIDs,
			BalanceMode:            balMode,
			BalanceActive:          activeCount,
			BalanceActivePtr:       &activeCount,
			Failover:               failoverPtr,
			KeepExistingAuth:       true,
			RuleSetIDs:             ruleSetIDs,
			DefaultRouteAction:     defRouteAction,
			DefaultRouteServerID:   defRouteSrvID,
			DefaultRouteServerName: defRouteSrvName,
			RoutingRules:           routingRules,
			ModeDefaults: profiles.ModeDefaults{
				DefaultMode:         balMode,
				AllowEmptySOCKS5:    true,
				AllowExternalListen: allowExt,
			},
		}
		meta, err = ps.CreateProfile(spec)
	} else {
		existing, gerr := ps.GetMeta(pid)
		if gerr != nil {
			return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: profiles.RedactError(gerr)})
		}
		expectedRev := req.ExpectedRevision
		if expectedRev == 0 {
			expectedRev = req.Revision
		}
		patch := profiles.ProfilePatch{
			ExpectedRevision: expectedRev,
		}
		if req.Name != nil {
			cleanName := strings.TrimSpace(profiles.SanitizeText(*req.Name))
			if cleanName == "" {
				return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "profile name cannot be empty"})
			}
			patch.Name = &cleanName
		}
		if req.SubscriptionID != nil {
			sub := strings.TrimSpace(*req.SubscriptionID)
			patch.SubscriptionID = &sub
		}
		if req.ServerIDs != nil {
			ids := slices.Clone(*req.ServerIDs)
			patch.ServerIDs = &ids
		} else if req.ServerNames != nil {
			patch.ServerIDs = &[]string{}
		}
		if req.BalanceMode != nil && strings.TrimSpace(*req.BalanceMode) != "" {
			bm := strings.TrimSpace(*req.BalanceMode)
			patch.BalanceMode = &bm
		}
		if req.ActiveCount != nil {
			ac := *req.ActiveCount
			patch.BalanceActive = &ac
		}
		if req.Failover != nil {
			f := *req.Failover
			patch.Failover = &f
		}
		if req.RuleSetIDs != nil {
			ids := slices.Clone(*req.RuleSetIDs)
			patch.RuleSetIDs = &ids
		}
		if req.RuleSetLinks != nil {
			links := slices.Clone(*req.RuleSetLinks)
			patch.RuleSetLinks = &links
		}
		if req.RoutingLayers != nil {
			layers := make([]profiles.RoutingLayer, len(*req.RoutingLayers))
			for i, l := range *req.RoutingLayers {
				layers[i] = l.Clone()
			}
			patch.RoutingLayers = &layers
		}
		if req.CatchAllSource != nil {
			cas := strings.TrimSpace(*req.CatchAllSource)
			patch.CatchAllSource = &cas
		}
		if req.DefaultRouteAction != nil {
			da := normalizeProfileDefaultAction(*req.DefaultRouteAction)
			patch.DefaultRouteAction = &da
		} else if req.Routing != nil && req.Routing.DefaultAction != "" {
			if da := normalizeProfileDefaultAction(string(req.Routing.DefaultAction)); da != "" {
				if existing.NormalizedDefaultRouteAction() != "" || da != profiles.RouteActionProxy {
					patch.DefaultRouteAction = &da
				}
			}
		}
		if req.DefaultRouteServerID != nil {
			sid := strings.TrimSpace(*req.DefaultRouteServerID)
			patch.DefaultRouteServerID = &sid
		}
		if req.DefaultRouteServerName != nil {
			sn := strings.TrimSpace(*req.DefaultRouteServerName)
			patch.DefaultRouteServerName = &sn
		}
		if req.Routing != nil && req.Routing.Rules != nil {
			rules := mobileRoutingToProfileRules(*req.Routing, allServers)
			patch.RoutingRules = &rules
		}
		if req.AllowExternalListen != nil || (req.BalanceMode != nil && strings.TrimSpace(*req.BalanceMode) != "") {
			md := existing.ModeDefaults
			if req.AllowExternalListen != nil {
				md.AllowExternalListen = *req.AllowExternalListen
			}
			if req.BalanceMode != nil && strings.TrimSpace(*req.BalanceMode) != "" {
				md.DefaultMode = strings.TrimSpace(*req.BalanceMode)
			}
			patch.ModeDefaults = &md
		}
		meta, err = ps.PatchProfile(pid, patch)
	}
	if err != nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: profiles.RedactError(err)})
	}

	snap := c.engine.Snapshot()
	isActive := snap.ProfileID == meta.ID &&
		(snap.State == core.StateStarting || snap.State == core.StateRunning)
	routingStatus := core.RoutingStatusSaved
	policyRev := snap.PolicyRevision
	needsReconnect := isActive
	// If only routing rules/layers changed on the running profile (servers & balance unchanged),
	// attempt atomic live reload so new flows immediately adopt the updated policy (R1).
	if isActive && snap.State == core.StateRunning && req.ServerIDs == nil && req.ServerNames == nil && req.BalanceMode == nil && req.ActiveCount == nil {
		if rel, rerr := c.reloadActiveProfileRouting(meta); rerr == nil && rel.Applied {
			routingStatus = rel.Status
			policyRev = rel.PolicyRevision
			needsReconnect = false
		} else {
			routingStatus = core.RoutingStatusPendingApply
		}
	} else if isActive {
		routingStatus = core.RoutingStatusPendingApply
	}
	item := toProfileItem(meta)
	if c.logs != nil {
		c.logs.Addf(logbuf.LevelInfo, "profiles", "saved profile %q (%d servers, mode=%s)", meta.Name, meta.ServerCount, meta.EffectiveBalanceMode())
	}
	return mustMarshalJSON(mobileProfileSaveResult{
		OK:             true,
		Profile:        &item,
		NeedsReconnect: needsReconnect,
		RoutingStatus:  routingStatus,
		PolicyRevision: policyRev,
	})
}

// DuplicateProfileJSON duplicates an existing profile under a new name.
func (c *Controller) DuplicateProfileJSON(profileID, newName string) string {
	if c == nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: "store unavailable"})
	}
	meta, err := ps.DuplicateProfile(strings.TrimSpace(profileID), strings.TrimSpace(profiles.SanitizeText(newName)))
	if err != nil {
		return mustMarshalJSON(mobileProfileSaveResult{OK: false, Error: profiles.RedactError(err)})
	}
	item := toProfileItem(meta)
	return mustMarshalJSON(mobileProfileSaveResult{OK: true, Profile: &item})
}

// --- Route Rules, Rule Sets & Dry-Run Evaluation ---

type mobileRuleSet struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Description       string   `json:"description,omitempty"`
	BuiltIn           bool     `json:"built_in,omitempty"`
	Enabled           bool     `json:"enabled"`
	GloballyDisabled  bool     `json:"globally_disabled,omitempty"`
	LocalEdited       bool     `json:"local_edited,omitempty"`
	DefaultAction     string   `json:"default_action,omitempty"`
	AttachmentStatus  string   `json:"attachment_status,omitempty"`
	Country           string   `json:"country,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	MigrationHint     string   `json:"migration_hint,omitempty"`
	Domains           []string `json:"domains,omitempty"`
	DomainSuffixes    []string `json:"domain_suffixes,omitempty"`
	DomainKeywords    []string `json:"domain_keywords,omitempty"`
	CIDRs             []string `json:"cidrs,omitempty"`
	UsedByProfiles    []string `json:"used_by_profiles,omitempty"`
	RemoteURL         string   `json:"remote_url,omitempty"`
	RemoteURLs        []string `json:"remote_urls,omitempty"`
	CoverageSummary   string   `json:"coverage_summary,omitempty"`
	CoverageSummaryEN string   `json:"coverage_summary_en,omitempty"`
	CoverageSummaryRU string   `json:"coverage_summary_ru,omitempty"`
	SourceVersion     string   `json:"source_version,omitempty"`
	SourceLicense     string   `json:"source_license,omitempty"`
	LastFetchedAt     string   `json:"last_fetched_at,omitempty"`
	LastBytes         int      `json:"last_bytes,omitempty"`
	LastError         string   `json:"last_error,omitempty"`
}

type mobileRuleSetSaveReq struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
	DefaultAction  string   `json:"default_action,omitempty"`
	Domains        []string `json:"domains,omitempty"`
	DomainSuffixes []string `json:"domain_suffixes,omitempty"`
	DomainKeywords []string `json:"domain_keywords,omitempty"`
	CIDRs          []string `json:"cidrs,omitempty"`
	RemoteURL      string   `json:"remote_url,omitempty"`
	RemoteURLs     []string `json:"remote_urls,omitempty"`
	SourceVersion  string   `json:"source_version,omitempty"`
	SourceLicense  string   `json:"source_license,omitempty"`
}

type mobileRoutingPreset struct {
	ID                 string   `json:"id"`
	NameEN             string   `json:"name_en"`
	NameRU             string   `json:"name_ru"`
	DescriptionEN      string   `json:"description_en"`
	DescriptionRU      string   `json:"description_ru"`
	Country            string   `json:"country,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	Dependencies       []string `json:"dependencies,omitempty"`
	DefaultRouteAction string   `json:"default_route_action"`
	RuleSetIDs         []string `json:"rule_set_ids"`
	SourceVersion      string   `json:"source_version,omitempty"`
}

type mobileRemoteRuleSetPreview struct {
	OK             bool           `json:"ok"`
	RuleSetID      string         `json:"rule_set_id,omitempty"`
	AddedCount     int            `json:"added_count"`
	RemovedCount   int            `json:"removed_count"`
	UnchangedCount int            `json:"unchanged_count"`
	TotalCount     int            `json:"total_count"`
	SourceVersion  string         `json:"source_version,omitempty"`
	SourceLicense  string         `json:"source_license,omitempty"`
	RuleSet        *mobileRuleSet `json:"rule_set,omitempty"`
	Error          string         `json:"error,omitempty"`
}

type mobileRuleSetOpResult struct {
	OK               bool           `json:"ok"`
	RuleSet          *mobileRuleSet `json:"rule_set,omitempty"`
	AffectedProfiles []string       `json:"affected_profiles,omitempty"`
	Error            string         `json:"error,omitempty"`
}

func (c *Controller) currentLanguage() string {
	if c == nil {
		return "en"
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return "en"
	}
	lang := strings.ToLower(strings.TrimSpace(ss.Get().Language))
	if strings.HasPrefix(lang, "ru") {
		return "ru"
	}
	return "en"
}

func (c *Controller) activeProfileMetaLocked(ps *profiles.Store, preferredID string) *profiles.ProfileMeta {
	if ps == nil {
		return nil
	}
	if pid := strings.TrimSpace(preferredID); pid != "" {
		if meta, err := ps.GetMeta(pid); err == nil {
			return &meta
		}
	}
	if c != nil && c.settingsStore != nil {
		if sel := strings.TrimSpace(c.settingsStore.Get().SelectedProfileID); sel != "" {
			if meta, err := ps.GetMeta(sel); err == nil {
				return &meta
			}
		}
	}
	if all := ps.List(); len(all) > 0 {
		meta := all[0]
		return &meta
	}
	return nil
}

func toMobileRuleSet(rs profiles.RuleSet, usedBy []string, activeMeta *profiles.ProfileMeta, lang string) mobileRuleSet {
	lastFetched := ""
	if !rs.LastFetchedAt.IsZero() {
		lastFetched = rs.LastFetchedAt.UTC().Format(time.RFC3339)
	}
	desc := rs.Description
	if desc == "" {
		desc = rs.CoverageNote
	}
	effectiveURLs := rs.EffectiveRemoteURLs()
	redactedURLs := make([]string, 0, len(effectiveURLs))
	for _, u := range effectiveURLs {
		if r := profiles.RedactRuleSetURL(u); r != "" {
			redactedURLs = append(redactedURLs, r)
		}
	}
	primaryURL := profiles.RedactRuleSetURL(rs.RemoteURL)
	if primaryURL == "" && len(redactedURLs) > 0 {
		primaryURL = redactedURLs[0]
	}
	status := profiles.RuleSetStatusNotAttached
	if activeMeta != nil {
		status = profiles.RuleSetAttachmentStatus(rs, *activeMeta)
	} else if len(usedBy) > 0 {
		if rs.Enabled {
			status = profiles.RuleSetStatusActive
		} else {
			status = profiles.RuleSetStatusAttachedDisabled
		}
	}
	covEN := profiles.SanitizeText(rs.CoverageSummary("en"))
	covRU := profiles.SanitizeText(rs.CoverageSummary("ru"))
	cov := covEN
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "ru") {
		cov = covRU
	}
	return mobileRuleSet{
		ID:                rs.ID,
		Name:              profiles.SanitizeText(rs.Name),
		Description:       profiles.SanitizeText(desc),
		BuiltIn:           rs.BuiltIn,
		Enabled:           rs.Enabled,
		GloballyDisabled:  rs.GloballyDisabled,
		LocalEdited:       rs.LocalEdited,
		DefaultAction:     rs.DefaultAction,
		AttachmentStatus:  status,
		Country:           rs.Country,
		Tags:              slices.Clone(rs.Tags),
		MigrationHint:     rs.MigrationHint,
		Domains:           slices.Clone(rs.Domains),
		DomainSuffixes:    slices.Clone(rs.Suffixes),
		DomainKeywords:    slices.Clone(rs.Keywords),
		CIDRs:             slices.Clone(rs.CIDRs),
		UsedByProfiles:    usedBy,
		RemoteURL:         primaryURL,
		RemoteURLs:        redactedURLs,
		CoverageSummary:   cov,
		CoverageSummaryEN: covEN,
		CoverageSummaryRU: covRU,
		SourceVersion:     profiles.SanitizeText(rs.SourceVersion),
		SourceLicense:     profiles.SanitizeText(rs.SourceLicense),
		LastFetchedAt:     lastFetched,
		LastBytes:         rs.LastBytes,
		LastError:         profiles.SanitizeText(rs.LastError),
	}
}

// ListRuleSetsJSON returns all built-in and custom reusable RuleSets with profile impact
// lists, honest coverage summaries, remote URLs, and synchronized attachment_status
// relative to the active/selected profile.
func (c *Controller) ListRuleSetsJSON() string {
	return c.ListRuleSetsForProfileJSON("")
}

// ListRuleSetsForProfileJSON returns all RuleSets with attachment_status evaluated
// against profileID (or the selected/first profile when profileID is empty).
func (c *Controller) ListRuleSetsForProfileJSON(profileID string) string {
	if c == nil {
		return "[]"
	}
	c.storeMu.RLock()
	ps := c.store
	activeMeta := c.activeProfileMetaLocked(ps, profileID)
	c.storeMu.RUnlock()
	if ps == nil {
		return "[]"
	}
	lang := c.currentLanguage()
	sets := ps.ListRuleSets()
	out := make([]mobileRuleSet, 0, len(sets))
	for _, rs := range sets {
		impact := ps.InspectRuleSetImpact(rs.ID)
		names := make([]string, 0, len(impact.Profiles))
		for _, p := range impact.Profiles {
			names = append(names, profiles.SanitizeText(p.ProfileName))
		}
		out = append(out, toMobileRuleSet(rs, names, activeMeta, lang))
	}
	return mustMarshalJSON(out)
}

// ListRoutingPresetsJSON returns the built-in Throne-style 1-click routing preset catalog.
func (c *Controller) ListRoutingPresetsJSON() string {
	catalog := profiles.RoutingPresetCatalog()
	out := make([]mobileRoutingPreset, 0, len(catalog))
	for _, p := range catalog {
		out = append(out, mobileRoutingPreset{
			ID:                 p.ID,
			NameEN:             p.NameEN,
			NameRU:             p.NameRU,
			DescriptionEN:      p.DescriptionEN,
			DescriptionRU:      p.DescriptionRU,
			Country:            p.Country,
			Tags:               slices.Clone(p.Tags),
			Dependencies:       slices.Clone(p.Dependencies),
			DefaultRouteAction: p.DefaultRouteAction,
			RuleSetIDs:         slices.Clone(p.RuleSetIDs),
			SourceVersion:      p.SourceVersion,
		})
	}
	return mustMarshalJSON(out)
}

// ApplyRoutingPreset atomically applies a 1-click routing preset (DefaultRouteAction +
// attached & enabled built-in RuleSets) to profileID while preserving user custom rules.
func (c *Controller) ApplyRoutingPreset(profileID, presetID string) (string, error) {
	if c == nil {
		return "", errors.New("mobile: nil controller")
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return "", errors.New("mobile: store unavailable")
	}
	meta, err := ps.ApplyRoutingPreset(strings.TrimSpace(profileID), strings.TrimSpace(presetID))
	if err != nil {
		return "", errors.New(profiles.RedactError(err))
	}
	snap := c.engine.Snapshot()
	isActive := snap.ProfileID == meta.ID &&
		(snap.State == core.StateStarting || snap.State == core.StateRunning)
	routingStatus := core.RoutingStatusSaved
	policyRev := snap.PolicyRevision
	needsReconnect := isActive
	if isActive && snap.State == core.StateRunning {
		if rel, rerr := c.reloadActiveProfileRouting(meta); rerr == nil && rel.Applied {
			routingStatus = rel.Status
			policyRev = rel.PolicyRevision
			needsReconnect = false
		} else {
			routingStatus = core.RoutingStatusPendingApply
		}
	} else if isActive {
		routingStatus = core.RoutingStatusPendingApply
	}
	item := toProfileItem(meta)
	if c.logs != nil {
		c.logs.Addf(logbuf.LevelInfo, "routing", "applied preset %q to profile %q (status=%s)", strings.TrimSpace(presetID), meta.Name, routingStatus)
	}
	return mustMarshalJSON(mobileProfileSaveResult{
		OK:             true,
		Profile:        &item,
		NeedsReconnect: needsReconnect,
		RoutingStatus:  routingStatus,
		PolicyRevision: policyRev,
	}), nil
}

// AttachRuleSetToProfile attaches or detaches ruleSetID on profileID atomically
// (enabling the rule set on attach so UI status and runtime routing stay 100% synced).
func (c *Controller) AttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (string, error) {
	if c == nil {
		return "", errors.New("mobile: nil controller")
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return "", errors.New("mobile: store unavailable")
	}
	meta, rs, err := ps.AttachRuleSetToProfile(strings.TrimSpace(profileID), strings.TrimSpace(ruleSetID), attach)
	if err != nil {
		return "", errors.New(profiles.RedactError(err))
	}
	impact := ps.InspectRuleSetImpact(rs.ID)
	names := make([]string, 0, len(impact.Profiles))
	for _, p := range impact.Profiles {
		names = append(names, profiles.SanitizeText(p.ProfileName))
	}
	item := toMobileRuleSet(rs, names, &meta, c.currentLanguage())
	return mustMarshalJSON(mobileRuleSetOpResult{
		OK:               true,
		RuleSet:          &item,
		AffectedProfiles: names,
	}), nil
}

// SetRuleSetEnabled enables or disables a reusable RuleSet atomically across all profiles.
func (c *Controller) SetRuleSetEnabled(ruleSetID string, enabled bool) (string, error) {
	if c == nil {
		return "", errors.New("mobile: nil controller")
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return "", errors.New("mobile: store unavailable")
	}
	rs, err := ps.SetRuleSetEnabled(strings.TrimSpace(ruleSetID), enabled)
	if err != nil {
		return "", errors.New(profiles.RedactError(err))
	}
	c.storeMu.RLock()
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	impact := ps.InspectRuleSetImpact(rs.ID)
	names := make([]string, 0, len(impact.Profiles))
	for _, p := range impact.Profiles {
		names = append(names, profiles.SanitizeText(p.ProfileName))
	}
	item := toMobileRuleSet(rs, names, activeMeta, c.currentLanguage())
	return mustMarshalJSON(mobileRuleSetOpResult{
		OK:               true,
		RuleSet:          &item,
		AffectedProfiles: names,
	}), nil
}

// GetRuleSetMirror returns the normalized mirror used for remote RuleSet downloads
// ("direct", "jsdelivr_fastly", or "jsdelivr_cf").
func (c *Controller) GetRuleSetMirror() string {
	if c == nil {
		return settings.RuleSetMirrorDirect
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return settings.RuleSetMirrorDirect
	}
	return settings.NormalizeRuleSetMirror(ss.Get().RuleSetMirror)
}

// SetRuleSetMirror validates and persists the remote RuleSet mirror preference.
func (c *Controller) SetRuleSetMirror(mirror string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	validMirror, err := settings.ValidateRuleSetMirror(mirror)
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	c.storeMu.RLock()
	ss := c.settingsStore
	c.storeMu.RUnlock()
	if ss == nil {
		return errors.New("mobile: settings store unavailable")
	}
	_, err = ss.Update(func(s *settings.Settings) error {
		s.RuleSetMirror = validMirror
		return nil
	})
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	return nil
}

func containsRedactedMarker(s string) bool {
	return strings.Contains(s, "[REDACTED]")
}

func sliceHasRedactedMarker(items []string) bool {
	for _, s := range items {
		if containsRedactedMarker(s) {
			return true
		}
	}
	return false
}

// ParseRuleSetPayloadText decodes a .txt, .lst, sing-box .json, or binary .srs
// RuleSet payload into canonical multiline text for mobile file import.
func (c *Controller) ParseRuleSetPayloadText(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", errors.New("mobile: empty rule set file")
	}
	if int64(len(raw)) > profiles.DefaultRemoteRuleSetMaxBytes {
		return "", fmt.Errorf("mobile: rule set file exceeds %d MiB limit", profiles.DefaultRemoteRuleSetMaxBytes/(1024*1024))
	}
	rep, err := profiles.ParseRuleSetPayload(raw)
	if err != nil {
		return "", errors.New(profiles.RedactError(err))
	}
	return rep.Entries.FormatLines(), nil
}

// SaveRuleSetJSON creates or updates a reusable RuleSet, preserving stored unredacted
// remote URLs, built-in metadata, and fetch timestamps when redacted/omitted by UI.
func (c *Controller) SaveRuleSetJSON(ruleSetJSON string) string {
	if c == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "controller is nil"})
	}
	var req mobileRuleSetSaveReq
	if err := json.Unmarshal([]byte(ruleSetJSON), &req); err != nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: profiles.RedactError(err)})
	}
	c.storeMu.RLock()
	ps := c.store
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "store unavailable"})
	}

	cleanID := strings.TrimSpace(req.ID)
	enabled := true
	defaultAction := strings.TrimSpace(req.DefaultAction)
	remoteURL := strings.TrimSpace(req.RemoteURL)
	if containsRedactedMarker(remoteURL) {
		remoteURL = ""
	}
	var remoteURLs []string
	if len(req.RemoteURLs) > 0 && !sliceHasRedactedMarker(req.RemoteURLs) {
		remoteURLs = slices.Clone(req.RemoteURLs)
	}
	sourceVersion := strings.TrimSpace(profiles.SanitizeText(req.SourceVersion))
	sourceLicense := strings.TrimSpace(profiles.SanitizeText(req.SourceLicense))

	var (
		builtIn          bool
		templateKey      string
		coverageNote     string
		lastFetchedAt    time.Time
		existingSrc      string
		globallyDisabled bool
		localEdited      bool
		country          string
		tags             []string
		migrationHint    string
		lastBytes        int
		sourceParts      []profiles.RuleSetSourcePart
		existingFound    bool
	)
	if cleanID != "" {
		if existing, err := ps.GetRuleSet(cleanID); err == nil {
			existingFound = true
			enabled = existing.Enabled
			builtIn = existing.BuiltIn
			templateKey = existing.TemplateKey
			coverageNote = existing.CoverageNote
			lastFetchedAt = existing.LastFetchedAt
			existingSrc = existing.Source
			globallyDisabled = existing.GloballyDisabled
			localEdited = existing.LocalEdited
			country = existing.Country
			tags = slices.Clone(existing.Tags)
			migrationHint = existing.MigrationHint
			lastBytes = existing.LastBytes
			sourceParts = slices.Clone(existing.SourceParts)
			if defaultAction == "" {
				defaultAction = existing.DefaultAction
			}
			if sourceVersion == "" {
				sourceVersion = existing.SourceVersion
			}
			if sourceLicense == "" {
				sourceLicense = existing.SourceLicense
			}
			// Preserve stored unredacted URL(s) unless the caller supplied a new non-redacted URL.
			if remoteURL == "" && len(remoteURLs) == 0 {
				remoteURL = existing.RemoteURL
				remoteURLs = slices.Clone(existing.RemoteURLs)
			} else if remoteURL != "" && remoteURL == profiles.RedactRuleSetURL(existing.RemoteURL) {
				remoteURL = existing.RemoteURL
				if len(remoteURLs) == 0 {
					remoteURLs = slices.Clone(existing.RemoteURLs)
				}
			}
			if existing.RemoteURL != remoteURL || !slices.Equal(existing.RemoteURLs, remoteURLs) {
				// Caller changed the source URL(s), so stale multi-part definitions no longer apply.
				sourceParts = nil
			}
		}
	}
	// Selection flags are owned by the explicit toggle path. An older editor payload
	// may still carry a stale Enabled value; never let saving it re-enable or disable
	// an existing RuleSet (new RuleSets may still specify their initial flag).
	if req.Enabled != nil && !existingFound {
		enabled = *req.Enabled
	}

	source := existingSrc
	if source == "" {
		source = profiles.RuleSetSourceManual
	}
	if !builtIn && (remoteURL != "" || len(remoteURLs) > 0) {
		source = profiles.RuleSetSourceRemote
	}
	saved, err := ps.UpsertRuleSet(profiles.RuleSet{
		ID:               cleanID,
		Name:             strings.TrimSpace(profiles.SanitizeText(req.Name)),
		Description:      strings.TrimSpace(profiles.SanitizeText(req.Description)),
		Source:           source,
		BuiltIn:          builtIn,
		TemplateKey:      templateKey,
		CoverageNote:     coverageNote,
		Enabled:          enabled,
		GloballyDisabled: globallyDisabled,
		LocalEdited:      localEdited,
		DefaultAction:    defaultAction,
		Country:          country,
		Tags:             tags,
		MigrationHint:    migrationHint,
		LastBytes:        lastBytes,
		Domains:          slices.Clone(req.Domains),
		Suffixes:         slices.Clone(req.DomainSuffixes),
		Keywords:         slices.Clone(req.DomainKeywords),
		CIDRs:            slices.Clone(req.CIDRs),
		RemoteURL:        remoteURL,
		RemoteURLs:       remoteURLs,
		SourceParts:      sourceParts,
		SourceVersion:    sourceVersion,
		SourceLicense:    sourceLicense,
		LastFetchedAt:    lastFetchedAt,
	})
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

// DeleteRuleSetJSON removes a custom RuleSet and unlinks it from profiles.
func (c *Controller) DeleteRuleSetJSON(id string) string {
	if c == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "store unavailable"})
	}
	cleanID := strings.TrimSpace(id)
	impact := ps.InspectRuleSetImpact(cleanID)
	names := make([]string, 0, len(impact.Profiles))
	for _, p := range impact.Profiles {
		names = append(names, profiles.SanitizeText(p.ProfileName))
	}
	if err := ps.DeleteRuleSet(cleanID, true); err != nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, AffectedProfiles: names, Error: profiles.RedactError(err)})
	}
	return mustMarshalJSON(mobileRuleSetOpResult{OK: true, AffectedProfiles: names})
}

// PreviewRemoteRuleSetUpdateJSON fetches a remote HTTPS RuleSet via the shared
// profiles pipeline (strict HTTPS, bounded size, line validation) and returns
// a diff preview without mutating stored data (F03).
func (c *Controller) PreviewRemoteRuleSetUpdateJSON(ruleSetID, remoteURL string) string {
	cleanID := strings.TrimSpace(ruleSetID)
	if c == nil {
		return mustMarshalJSON(mobileRemoteRuleSetPreview{OK: false, RuleSetID: cleanID, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	hc := c.httpClient
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRemoteRuleSetPreview{OK: false, RuleSetID: cleanID, Error: "store unavailable"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	overrideURL := strings.TrimSpace(remoteURL)
	if containsRedactedMarker(overrideURL) {
		overrideURL = ""
	}
	prev, impact, err := ps.PreviewRemoteRuleSetWithOptions(ctx, cleanID, overrideURL, profiles.RemoteRuleSetFetchOptions{
		HTTPClient: hc,
		Mirror:     c.GetRuleSetMirror(),
	})
	if err != nil {
		return mustMarshalJSON(mobileRemoteRuleSetPreview{
			OK:        false,
			RuleSetID: cleanID,
			Error:     profiles.RedactError(err),
		})
	}
	names := make([]string, 0, len(impact.Profiles))
	for _, p := range impact.Profiles {
		names = append(names, profiles.SanitizeText(p.ProfileName))
	}
	item := toMobileRuleSet(prev.Candidate, names, activeMeta, c.currentLanguage())
	return mustMarshalJSON(mobileRemoteRuleSetPreview{
		OK:             true,
		RuleSetID:      cleanID,
		AddedCount:     prev.Diff.TotalAdded,
		RemovedCount:   prev.Diff.TotalRemoved,
		UnchangedCount: prev.Diff.UnchangedCount,
		TotalCount:     prev.NextCount,
		SourceVersion:  profiles.SanitizeText(prev.SourceVersion),
		SourceLicense:  profiles.SanitizeText(prev.SourceLicense),
		RuleSet:        &item,
	})
}

// ApplyRemoteRuleSetUpdateJSON manually fetches and applies an HTTPS remote RuleSet
// update via the shared profiles pipeline, preserving the last known-good stored
// RuleSet on any network, TLS, size, or parse error (F03).
func (c *Controller) ApplyRemoteRuleSetUpdateJSON(ruleSetID, remoteURL string) string {
	cleanID := strings.TrimSpace(ruleSetID)
	if c == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	hc := c.httpClient
	activeMeta := c.activeProfileMetaLocked(ps, "")
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: "store unavailable"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	overrideURL := strings.TrimSpace(remoteURL)
	if containsRedactedMarker(overrideURL) {
		overrideURL = ""
	}
	var saved profiles.RuleSet
	if cleanID != "" && overrideURL == "" {
		// The normal Update action uses the shared update path, which records
		// LastError while preserving the last known-good rule data on failure.
		var err error
		saved, _, err = ps.UpdateRemoteRuleSetWithOptions(ctx, cleanID, profiles.RemoteRuleSetFetchOptions{
			HTTPClient: hc,
			Mirror:     c.GetRuleSetMirror(),
		})
		if err != nil {
			return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: profiles.RedactError(err)})
		}
	} else {
		prev, _, err := ps.PreviewRemoteRuleSetWithOptions(ctx, cleanID, overrideURL, profiles.RemoteRuleSetFetchOptions{
			HTTPClient: hc,
			Mirror:     c.GetRuleSetMirror(),
		})
		if err != nil {
			errText := profiles.RedactError(err)
			recordRemoteRuleSetFailure(ps, cleanID, errText)
			return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: errText})
		}
		saved, err = ps.ApplyRemoteRuleSetUpdate(prev)
		if err != nil {
			errText := profiles.RedactError(err)
			recordRemoteRuleSetFailure(ps, cleanID, errText)
			return mustMarshalJSON(mobileRuleSetOpResult{OK: false, Error: errText})
		}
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

// recordRemoteRuleSetFailure stores the sanitized failure reason on an existing
// RuleSet without touching its last known-good entries. Used for custom-URL
// update failures that do not flow through Store.UpdateRemoteRuleSetWithOptions.
func recordRemoteRuleSetFailure(ps *profiles.Store, ruleSetID, sanitizedErr string) {
	if ps == nil {
		return
	}
	_ = ps.RecordRuleSetFetchError(strings.TrimSpace(ruleSetID), sanitizedErr)
}

// SetProfileRoutingJSON atomically updates ONLY the ordered routing rules for profileID,
// preserving all non-routing profile settings, disabled/strict rules, ServerIDs, comments,
// RuleSet order, and secrets, and honoring optional expected_revision (F02).
func (c *Controller) SetProfileRoutingJSON(profileID, routingJSON string) error {
	if c == nil {
		return errors.New("mobile: nil controller")
	}
	var req mobileRoutingConfig
	if err := json.Unmarshal([]byte(routingJSON), &req); err != nil {
		return fmt.Errorf("mobile: invalid routing JSON: %s", profiles.RedactError(err))
	}

	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return errors.New("mobile: store unavailable")
	}
	_ = ps.EnsureLibrary()

	pid := strings.TrimSpace(profileID)
	meta, err := ps.GetMeta(pid)
	if err != nil {
		return errors.New(profiles.RedactError(err))
	}
	allSets := ps.ListRuleSets()
	allServers := ps.ListServers()
	profileRules := mobileRoutingToProfileRules(req, allServers)

	candidateMeta := meta
	candidateMeta.RoutingRules = profileRules
	patch := profiles.ProfilePatch{
		ExpectedRevision: req.ExpectedRevision,
		RoutingRules:     &profileRules,
	}
	if req.DefaultAction != "" {
		defAct := normalizeProfileDefaultAction(string(req.DefaultAction))
		if defAct == "" {
			return fmt.Errorf("mobile: unsupported default route action %q (use proxy, direct, block, or server:<name>)", profiles.SanitizeText(string(req.DefaultAction)))
		}
		candidateMeta.DefaultRouteAction = defAct
		candidateMeta.DefaultRouteServerID = ""
		candidateMeta.DefaultRouteServerName = ""
		patch.DefaultRouteAction = &defAct
	}
	coreCfg := compileProfileRoutingConfig(candidateMeta, core.SplitTunnelConfig{}, allSets, allServers)
	if err := core.ValidateRouting(coreCfg, meta.ServerNames...); err != nil {
		return errors.New(profiles.RedactError(err))
	}

	if _, err := ps.PatchProfile(pid, patch); err != nil {
		return errors.New(profiles.RedactError(err))
	}
	if c.logs != nil {
		c.logs.Addf(logbuf.LevelDebug, "routing", "updated %d rules on profile %q", len(profileRules), meta.Name)
	}
	return nil
}

// EvaluateRouteJSON performs a dry-run route evaluation for host/app against profileID
// using the exact same canonical routing compiler as runtime VPN routing (Bug 1 & Bug 2 parity).
func (c *Controller) EvaluateRouteJSON(profileID, network, host, app string) string {
	if c == nil {
		return mustMarshalJSON(core.RouteDecision{Action: core.RouteActionProxy, Outbound: "proxy", Reason: "profile default"})
	}
	c.storeMu.RLock()
	ps := c.store
	ss := c.settingsStore
	c.storeMu.RUnlock()

	var splitCfg core.SplitTunnelConfig
	var splitSettings settings.SplitTunnelSettings
	if ss != nil {
		splitSettings = ss.Get().SplitTunnel
		splitCfg = vpnDestinationRules(splitSettings)
	}
	var allSets []profiles.RuleSet
	var allServers []profiles.ServerMeta
	var meta profiles.ProfileMeta
	if ps != nil {
		allSets = ps.ListRuleSets()
		allServers = ps.ListServers()
		if pid := strings.TrimSpace(profileID); pid != "" {
			if loadedMeta, err := ps.GetMeta(pid); err == nil {
				meta = loadedMeta
			}
		}
	}
	return c.evaluateAndroidPreview(meta, splitCfg, splitSettings, allSets, allServers, network, host, app)
}

// EvaluateDraftRouteJSON evaluates an UNSAVED routing rule order and default action for
// host/app against profileID without writing to storage (F03 + Bug 1/2 parity).
func (c *Controller) EvaluateDraftRouteJSON(profileID, routingJSON, network, host, app string) string {
	if c == nil {
		return mustMarshalJSON(core.RouteDecision{Action: core.RouteActionProxy, Outbound: "proxy", Reason: "profile default"})
	}
	var req mobileRoutingConfig
	if err := json.Unmarshal([]byte(routingJSON), &req); err != nil {
		return invalidAndroidPreview(err)
	}
	c.storeMu.RLock()
	ps := c.store
	ss := c.settingsStore
	c.storeMu.RUnlock()

	var splitCfg core.SplitTunnelConfig
	var splitSettings settings.SplitTunnelSettings
	if ss != nil {
		splitSettings = ss.Get().SplitTunnel
		splitCfg = vpnDestinationRules(splitSettings)
	}
	var allSets []profiles.RuleSet
	var allServers []profiles.ServerMeta
	var meta profiles.ProfileMeta
	if ps != nil {
		allSets = ps.ListRuleSets()
		allServers = ps.ListServers()
		if pid := strings.TrimSpace(profileID); pid != "" {
			if loadedMeta, err := ps.GetMeta(pid); err == nil {
				meta = loadedMeta
			}
		}
	}
	meta.RoutingRules = mobileRoutingToProfileRules(req, allServers)
	if req.DefaultAction != "" {
		if defAct := normalizeProfileDefaultAction(string(req.DefaultAction)); defAct != "" {
			meta.DefaultRouteAction = defAct
			meta.DefaultRouteServerID = ""
			meta.DefaultRouteServerName = ""
		}
	}
	return c.evaluateAndroidPreview(meta, splitCfg, splitSettings, allSets, allServers, network, host, app)
}

func (c *Controller) evaluateAndroidPreview(meta profiles.ProfileMeta, split core.SplitTunnelConfig, st settings.SplitTunnelSettings, sets []profiles.RuleSet, servers []profiles.ServerMeta, network, host, app string) string {
	var installed androidPackageFilter
	if c.engine != nil {
		snap := c.engine.Snapshot()
		if snap.State == core.StateRunning && snap.ProfileID == meta.ID {
			installed, _ = c.vpnPackageFilter(snap.SessionID)
		}
	}
	if err := validateAndroidProfile(meta, installed.AppSplitConfig); err != nil {
		return mustMarshalJSON(core.RouteDecision{
			Action: core.RouteActionBlock, Outbound: "block", PolicySource: "draft",
			Reason: "unsupported_app_scope", InsufficientData: true,
			ExplanationEN: err.Error(),
			ExplanationRU: "Android не может применить фильтр приложений этого профиля. Установите такой же список пакетов или используйте профиль без правил для процессов.",
		})
	}
	cfg := compileProfileRoutingConfig(meta, split, sets, servers)
	return evaluateRouteConfigJSON(cfg, meta.ServerNames, network, host, app, c.routeCheckScope(meta.ID, st))
}

func extractRouteTestHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return strings.TrimSpace(u.Hostname())
		}
	}
	// Strip path/query if pasted without scheme (e.g. "youtube.com/watch?v=1").
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	// Handle host:port or [ipv6]:port cleanly (leaving bare IPv6 intact).
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		return strings.TrimSpace(host)
	}
	return strings.Trim(strings.TrimSpace(s), "[]")
}

type mobileRouteCheckScope struct {
	nativeSelected bool
	pending        bool
	filter         androidPackageFilter
}

func (c *Controller) routeCheckScope(profileID string, split settings.SplitTunnelSettings) mobileRouteCheckScope {
	norm := normalizeSplitTunnelSettings(split)
	// A saved list need not correspond to installed or admitted packages.
	wanted := desiredAndroidPackages(norm)
	pending := wanted.Mode == settings.SplitTunnelInclude || (wanted.Mode == settings.SplitTunnelExclude && len(wanted.Apps) > 0)
	if c.engine != nil && profileID != "" {
		snap := c.engine.Snapshot()
		if snap.ProfileID == profileID && snap.State == core.StateRunning {
			selected, known := c.vpnNativeAppScope(snap.SessionID)
			f, current := c.vpnPackageFilter(snap.SessionID)
			return mobileRouteCheckScope{nativeSelected: selected, filter: f, pending: !known || !current || !f.agreesWithSettings(norm) || (f.Mode == "" && pending)}
		}
		if snap.ProfileID == profileID && snap.State == core.StateStarting {
			return mobileRouteCheckScope{pending: true}
		}
	}
	return mobileRouteCheckScope{pending: pending}
}

func evaluateRouteConfigJSON(cfg core.RoutingConfig, serverNames []string, network, host, app string, scope mobileRouteCheckScope) string {
	if d, outside := scope.outsidePackage(app); outside {
		d.PolicySource = "draft"
		return mustMarshalJSON(d)
	}
	if scope.nativeSelected {
		cfg = withVPNAppSelectionFallback(cfg, true)
		// The OS has selected admitted packets; Android does not attribute
		// individual packet owners to this router.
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
	router, err := core.NewRouter(cfg, serverNames...)
	if err != nil {
		return invalidAndroidPreview(err)
	}
	dec := router.Evaluate(target)
	dec.PolicySource = "draft"
	return mustMarshalJSON(annotateRouteCheckScope(dec, scope))
}

func invalidAndroidPreview(err error) string {
	msg := profiles.RedactError(err)
	return mustMarshalJSON(core.RouteDecision{
		Reason: msg, PolicySource: "draft", InsufficientData: true,
		ExplanationEN: msg, ExplanationRU: msg,
	})
}

func annotateRouteCheckScope(dec core.RouteDecision, scope mobileRouteCheckScope) core.RouteDecision {
	if scope.pending {
		dec.InsufficientData = true
		dec.ExplanationEN += " (The saved Android app selection is not confirmed on this interface; reconnect to apply it.)"
		dec.ExplanationRU += " (Сохранённый список приложений не подтверждён для этого VPN. Чтобы применить его, переподключитесь.)"
	} else if scope.nativeSelected || scope.filter.Mode == profiles.AppSplitExclude {
		dec.InsufficientData = true
		dec.ExplanationEN += " (Only for traffic admitted by the Android VPN app selection; actual membership is not verified here.)"
		dec.ExplanationRU += " (Только для трафика приложений, допущенных Android в VPN; принадлежность приложения списку здесь не проверяется.)"
	}
	return dec
}

// --- Multi-mode Import Preview & Execution ---

type mobilePreviewLine struct {
	Line        int    `json:"line"`
	Name        string `json:"name,omitempty"`
	Duplicate   bool   `json:"duplicate,omitempty"`
	DuplicateOf string `json:"duplicate_of,omitempty"`
	Error       string `json:"error,omitempty"`
}

type mobileImportPreview struct {
	OK                  bool                `json:"ok"`
	Format              string              `json:"format"`
	ServerCount         int                 `json:"server_count"`
	BalanceMode         string              `json:"balance_mode,omitempty"`
	SOCKS5              string              `json:"socks5,omitempty"`
	HTTP                string              `json:"http,omitempty"`
	HasAuth             bool                `json:"has_auth"`
	RequiresExternalAck bool                `json:"requires_external_ack"`
	Items               []mobilePreviewLine `json:"items,omitempty"`
	Errors              []mobilePreviewLine `json:"errors,omitempty"`
}

type mobileMultiImportResult struct {
	OK                bool          `json:"ok"`
	Profiles          []profileItem `json:"profiles,omitempty"`
	AddedServers      int           `json:"added_servers"`
	SkippedDuplicates int           `json:"skipped_duplicates"`
	Code              string        `json:"code,omitempty"`
	Field             string        `json:"field,omitempty"`
	Error             string        `json:"error,omitempty"`
}

// PreviewImportJSON inspects raw profile/server bytes in memory without writing to disk,
// returning parsed server names, duplicate hints, and line-numbered redacted errors.
func (c *Controller) PreviewImportJSON(raw []byte, allowExternal bool) string {
	opts := mobileImportOptions(allowExternal)
	var prev profiles.ImportPreview
	if c != nil {
		c.storeMu.RLock()
		ps := c.store
		c.storeMu.RUnlock()
		if ps != nil {
			prev = ps.PreviewImport(raw, opts)
		} else {
			prev = profiles.PreviewImportRaw(raw, opts)
		}
	} else {
		prev = profiles.PreviewImportRaw(raw, opts)
	}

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

// ImportWithModeJSON imports raw link(s) or client JSON into the shared server library
// and optionally creates a combined profile, one profile per server, or library-only entries.
func (c *Controller) ImportWithModeJSON(name string, raw []byte, mode string, allowExternal bool) string {
	if c == nil {
		return mustMarshalJSON(mobileMultiImportResult{OK: false, Code: "closed", Error: "controller is nil"})
	}
	c.storeMu.RLock()
	ps := c.store
	c.storeMu.RUnlock()
	if ps == nil {
		return mustMarshalJSON(mobileMultiImportResult{OK: false, Code: "closed", Error: "store unavailable"})
	}

	var importMode profiles.ImportProfileMode
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "library_only":
		importMode = profiles.ImportModeLibraryOnly
	case "per_server":
		importMode = profiles.ImportModeProfilePerServer
	case "combined_profile":
		importMode = profiles.ImportModeCombinedProfile
	case "single_profile":
		importMode = profiles.ImportModeAuto
	case "json_profile":
		importMode = profiles.ImportModeJSONProfile
	default:
		importMode = profiles.ImportModeAuto
	}

	opts := mobileImportOptions(allowExternal)
	opts.ProfileName = strings.TrimSpace(name)
	opts.Mode = importMode
	res, err := ps.ImportBundle(raw, opts)
	if err != nil {
		ve := validationImportError(err)
		return mustMarshalJSON(mobileMultiImportResult{
			OK:    false,
			Code:  ve.Code,
			Field: ve.Field,
			Error: ve.Error,
		})
	}

	items := make([]profileItem, 0, len(res.CreatedProfiles))
	for _, p := range res.CreatedProfiles {
		items = append(items, toProfileItem(p))
	}
	if c.logs != nil {
		c.logs.Addf(logbuf.LevelInfo, "import", "imported %d servers and %d profiles (mode=%s)", len(res.AddedServers), len(items), mode)
	}
	return mustMarshalJSON(mobileMultiImportResult{
		OK:                true,
		Profiles:          items,
		AddedServers:      len(res.AddedServers),
		SkippedDuplicates: len(res.ReusedServers),
	})
}

// --- Routing Conversion Helpers ---

func profileRuleSetsToCore(sets []profiles.RuleSet) []core.RuleSet {
	out := make([]core.RuleSet, 0, len(sets))
	for _, rs := range sets {
		out = append(out, core.RuleSet{
			ID:             rs.ID,
			Name:           rs.Name,
			BuiltIn:        rs.BuiltIn,
			Domains:        slices.Clone(rs.Domains),
			DomainSuffixes: slices.Clone(rs.Suffixes),
			DomainKeywords: slices.Clone(rs.Keywords),
			CIDRs:          slices.Clone(rs.CIDRs),
		})
	}
	return out
}

func resolveRuleServerName(rr profiles.RouteRule, serversByID map[string]string) string {
	if sid := strings.TrimSpace(rr.ServerID); sid != "" {
		if liveName, ok := serversByID[sid]; ok && strings.TrimSpace(liveName) != "" {
			return liveName
		}
	}
	return strings.TrimSpace(rr.ServerName)
}

func serverNamesByID(servers []profiles.ServerMeta) map[string]string {
	byID := make(map[string]string, len(servers))
	for _, s := range servers {
		byID[s.ID] = s.Name
	}
	return byID
}

func profileRulesToMobileRouting(rules []profiles.RouteRule, allSets []profiles.RuleSet, allServers []profiles.ServerMeta) mobileRoutingConfig {
	byID := serverNamesByID(allServers)
	out := mobileRoutingConfig{
		Rules:         make([]mobileRouteRule, 0, len(rules)),
		RuleSets:      profileRuleSetsToCore(allSets),
		DefaultAction: core.RouteActionProxy,
	}
	for _, rr := range rules {
		enabled := rr.Enabled
		mr := mobileRouteRule{
			ID:       rr.ID,
			Name:     rr.Comment,
			Enabled:  &enabled,
			Strict:   rr.Strict,
			ServerID: rr.ServerID,
			Comment:  rr.Comment,
		}
		switch strings.ToLower(strings.TrimSpace(rr.Action)) {
		case profiles.RouteActionDirect:
			mr.Action = core.RouteActionDirect
		case profiles.RouteActionBlock:
			mr.Action = core.RouteActionBlock
		case profiles.RouteActionServer:
			if name := resolveRuleServerName(rr, byID); name != "" {
				mr.Action = core.ServerAction(name)
			} else {
				mr.Action = core.RouteActionProxy
			}
		default:
			mr.Action = core.RouteActionProxy
		}
		val := strings.TrimSpace(rr.Value)
		switch strings.ToLower(strings.TrimSpace(rr.MatchType)) {
		case profiles.RouteMatchDomainExact:
			mr.Domains = []string{"full:" + val}
		case profiles.RouteMatchDomain, profiles.RouteMatchDomainSuffix:
			mr.DomainSuffixes = []string{val}
		case profiles.RouteMatchDomainKeyword:
			mr.DomainKeywords = []string{val}
		case profiles.RouteMatchCIDR:
			mr.CIDRs = []string{val}
		case profiles.RouteMatchRuleSet:
			mr.RuleSets = []string{val}
		case profiles.RouteMatchApp:
			mr.Apps = []string{val}
		}
		if mr.Name == "" {
			mr.Name = val
		}
		out.Rules = append(out.Rules, mr)
	}
	return out
}

func mobileRoutingToProfileRules(cfg mobileRoutingConfig, allServers []profiles.ServerMeta) []profiles.RouteRule {
	byID := serverNamesByID(allServers)
	out := make([]profiles.RouteRule, 0, len(cfg.Rules))
	for i, mr := range cfg.Rules {
		action := profiles.RouteActionProxy
		srvName := ""
		srvID := strings.TrimSpace(mr.ServerID)
		norm := mr.Action.Normalized()
		switch norm {
		case core.RouteActionDirect:
			action = profiles.RouteActionDirect
			srvID = ""
		case core.RouteActionBlock:
			action = profiles.RouteActionBlock
			srvID = ""
		default:
			if name, ok := norm.TargetServer(); ok {
				action = profiles.RouteActionServer
				srvName = name
				// Leave name-only targets for the shared profile resolver.
				if live, exists := byID[srvID]; exists && live != "" && strings.EqualFold(live, name) {
					srvName = live
				}
			} else {
				srvID = ""
			}
		}
		idBase := strings.TrimSpace(mr.ID)
		if idBase == "" {
			idBase = fmt.Sprintf("rule-%d", i+1)
		}
		enabled := mr.isEnabled()
		comment := strings.TrimSpace(mr.Comment)
		if comment == "" {
			comment = strings.TrimSpace(mr.Name)
		}
		add := func(matchType, value string) {
			if strings.TrimSpace(value) == "" {
				return
			}
			out = append(out, profiles.RouteRule{
				ID:         idBase,
				Enabled:    enabled,
				MatchType:  matchType,
				Value:      strings.TrimSpace(value),
				Action:     action,
				ServerID:   srvID,
				ServerName: srvName,
				Strict:     mr.Strict,
				Comment:    comment,
			})
		}
		for _, d := range mr.Domains {
			low := strings.ToLower(strings.TrimSpace(d))
			switch {
			case strings.HasPrefix(low, "suffix:"):
				add(profiles.RouteMatchDomainSuffix, strings.TrimPrefix(low, "suffix:"))
			case strings.HasPrefix(low, "full:"):
				add(profiles.RouteMatchDomainExact, strings.TrimPrefix(low, "full:"))
			case strings.HasPrefix(low, "exact:"):
				add(profiles.RouteMatchDomainExact, strings.TrimPrefix(low, "exact:"))
			case strings.HasPrefix(low, "keyword:"):
				add(profiles.RouteMatchDomainKeyword, strings.TrimPrefix(low, "keyword:"))
			default:
				add(profiles.RouteMatchDomain, low)
			}
		}
		for _, s := range mr.DomainSuffixes {
			add(profiles.RouteMatchDomainSuffix, s)
		}
		for _, kw := range mr.DomainKeywords {
			add(profiles.RouteMatchDomainKeyword, kw)
		}
		for _, cidr := range mr.CIDRs {
			add(profiles.RouteMatchCIDR, cidr)
		}
		for _, rs := range mr.RuleSets {
			add(profiles.RouteMatchRuleSet, rs)
		}
		for _, app := range mr.Apps {
			add(profiles.RouteMatchApp, app)
		}
	}
	return out
}

func normalizeProfileDefaultAction(raw string) string {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	switch lower {
	case profiles.RouteActionProxy, profiles.RouteActionDirect, profiles.RouteActionBlock:
		return profiles.RouteActionProxy
	case profiles.RouteActionServer:
		return profiles.RouteActionServer
	default:
		if strings.HasPrefix(lower, "server:") && strings.TrimSpace(trimmed[len("server:"):]) != "" {
			return "server:" + strings.TrimSpace(trimmed[len("server:"):])
		}
		return ""
	}
}

func resolveMetaServerNames(meta profiles.ProfileMeta, allServers []profiles.ServerMeta) profiles.ProfileMeta {
	if len(allServers) == 0 {
		return meta
	}
	byID := serverNamesByID(allServers)
	out := meta
	if len(meta.RoutingRules) > 0 {
		out.RoutingRules = make([]profiles.RouteRule, len(meta.RoutingRules))
		for i, rr := range meta.RoutingRules {
			if strings.EqualFold(strings.TrimSpace(rr.Action), profiles.RouteActionServer) {
				if name := resolveRuleServerName(rr, byID); name != "" {
					rr.ServerName = name
				}
			}
			out.RoutingRules[i] = rr
		}
	}
	if out.NormalizedDefaultRouteAction() == profiles.RouteActionServer && strings.TrimSpace(out.DefaultRouteServerID) != "" {
		if liveName, ok := byID[strings.TrimSpace(out.DefaultRouteServerID)]; ok && strings.TrimSpace(liveName) != "" {
			out.DefaultRouteServerName = liveName
		}
	}
	return out
}

// compileProfileRoutingConfig is the single mobile entry point to the canonical
// routingcompile.BuildCoreRoutingConfig compiler used by BOTH runtime VPN routing
// and dry-run Route Check (Bug 1 & Bug 2 parity).
func compileProfileRoutingConfig(
	meta profiles.ProfileMeta,
	splitCfg core.SplitTunnelConfig,
	allSets []profiles.RuleSet,
	allServers []profiles.ServerMeta,
) core.RoutingConfig {
	resolved := resolveMetaServerNames(meta, allServers)
	// VPN startup verifies any imported app scope against the actual OS filter.
	resolved.AppSplit = profiles.AppSplitConfig{}
	return routingcompile.BuildCoreRoutingConfig(resolved, splitCfg, allSets)
}

func compileProfileRoutingConfigPtr(
	meta profiles.ProfileMeta,
	splitCfg core.SplitTunnelConfig,
	allSets []profiles.RuleSet,
	allServers []profiles.ServerMeta,
) *core.RoutingConfig {
	if !routingcompile.ShouldUseCoreRouter(meta, splitCfg) {
		return nil
	}
	rc := compileProfileRoutingConfig(meta, splitCfg, allSets, allServers)
	return &rc
}
