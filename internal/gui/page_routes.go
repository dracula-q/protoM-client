package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
	"github.com/dracula-q/protoM-client/internal/settings"
)

type routesTab int

const (
	routesTabServer routesTab = iota
	routesTabBypass
	routesTabSets
	routesTabApps
	routesTabCount
)

// allRouteMatchTypes lists every match type supported by the F03 dropdown.
var allRouteMatchTypes = []string{
	profiles.RouteMatchDomainExact,
	profiles.RouteMatchDomain,
	profiles.RouteMatchDomainKeyword,
	profiles.RouteMatchCIDR,
	profiles.RouteMatchRuleSet,
	profiles.RouteMatchApp,
}

type routeRowDraft struct {
	id         string
	enabled    bool
	strict     bool
	matchType  string // "domain_exact", "domain", "domain_suffix", "domain_keyword", "cidr", "rule_set"
	valueEd    widget.Editor
	action     string // "proxy", "server", "direct", "block"
	serverID   string
	serverName string
	comment    string

	enableBtn widget.Clickable
	matchBtn  widget.Clickable
	targetBtn widget.Clickable
	upBtn     widget.Clickable
	downBtn   widget.Clickable
	delBtn    widget.Clickable
}

type routeTargetOption struct {
	action     string
	serverID   string
	serverName string
	label      string
}

type remoteRuleSetPreview struct {
	url           string
	added         int
	removed       int
	linesText     string
	entries       profiles.RuleSetEntries
	fetchedAt     time.Time
	sourceVersion string
	sourceLicense string
	coverageNote  string
}

type routesPageState struct {
	tab       routesTab
	tabBtns   [routesTabCount]widget.Clickable
	profileID string

	// 1-click Throne-style presets bar, layered add-on routes (R1), & quick domain zones.
	profileSwitchBtn  widget.Clickable
	reconnectApplyBtn widget.Clickable
	routingStatus     core.RoutingApplyStatus
	presetList        widget.List
	presetBtns        map[string]*widget.Clickable
	presetMatchesOnly bool
	presetMatchesBtn  widget.Clickable
	layerToggleBtns   map[string]*widget.Clickable
	layerRemoveBtns   map[string]*widget.Clickable
	catchConflictID   string
	catchKeepProfBtn  widget.Clickable
	catchUseLayerBtn  widget.Clickable
	quickZoneList     widget.List
	quickZoneClicks   map[string]*widget.Clickable

	// Personal rules draft (Server selection tab — F02 lossless + F03 100-rule scrollable editor).
	rules                  []*routeRowDraft
	defaultRouteAction     string // "" | "proxy" | "direct" | "block" | "server"
	defaultRouteServerID   string
	defaultRouteServerName string
	rulesLoadedID          string
	rulesLoadedVer         uint64
	rulesDirty             bool
	rulesConflict          bool
	rulesDraftErr          string
	reloadRoutesBtn        widget.Clickable
	addRuleBtn             widget.Clickable
	importRuleBtn          widget.Clickable
	saveRulesBtn           widget.Clickable
	cancelRules            widget.Clickable
	openProfileBtn         widget.Clickable
	catchAllBtn            widget.Clickable
	openCatchAllMenu       bool
	rulesList              widget.List
	nextRuleSeq            uint64

	// Smooth visual drag-to-reorder state (lifted floating card, animated drop
	// slot, neighbor slide interpolation, smooth release settle, Escape cancel).
	dragRowID       string
	dragOrigOrder   []*routeRowDraft
	dragListRect    image.Rectangle
	dragGripTag     struct{}
	dragGrabOffY    float32
	dragCardY       float32
	dragRowH        int
	dragRowAnimY    map[string]float32
	dragAnimLast    time.Time
	dragSettling    bool
	dragSettleID    string
	dragSettleFromY float32
	dragSettleToY   float32
	dragSettleAt    time.Time

	// Searchable real dropdown popovers (F03 — replaces click-cycling).
	openMatchRowID     string
	openMatchAnchorY   int
	matchOptionClicks  [6]widget.Clickable
	openTargetRowID    string
	openTargetAnchorY  int
	targetSearchEd     widget.Editor
	targetOptionClicks []widget.Clickable
	targetOptionList   widget.List
	dropdownDismissBtn widget.Clickable
	popoverBarrierTag  struct{}

	// Route dry-run tester ("Проверка маршрута").
	testEd     widget.Editor
	testBtn    widget.Clickable
	testResult string

	// Domains tab (global split tunnel domains & CIDRs).
	bypassList     widget.List
	bypassModeBtns [3]widget.Clickable
	bypassDomEd    widget.Editor
	bypassDomAdd   widget.Clickable
	bypassCIDREd   widget.Editor
	bypassCIDRAdd  widget.Clickable
	bypassDomDel   []widget.Clickable
	bypassCIDRDel  []widget.Clickable
	bypassErr      string

	// Rule Sets tab (sets.png + F03 + Bug 2 sync + Mirrors + R2/R3 catalog & two-level updater).
	catalogSearchEd    widget.Editor
	setDupBtn          widget.Clickable
	setSyncIndexBtn    widget.Clickable
	setSyncIndexBusy   bool
	setSyncIndexNote   string
	setMigrateAZBtn    widget.Clickable
	setMigrateRFBtn    widget.Clickable
	setsList           widget.List
	setRowClicks       map[string]*widget.Clickable
	selectedSetID      string
	selectedSetBase    profiles.RuleSet
	creatingSet        bool
	newSetBtn          widget.Clickable
	setNameEd          widget.Editor
	setLinesEd         widget.Editor
	setRemoteURLEd     widget.Editor
	setPasteBtn        widget.Clickable
	setFileBtn         widget.Clickable
	setDedupBtn        widget.Clickable
	setAttachBtn       widget.Clickable
	setToggleBtn       widget.Clickable
	setMirrorBtn       widget.Clickable
	setRemoteCheckBtn  widget.Clickable
	setRemoteApplyBtn  widget.Clickable
	setRemoteCancelBtn widget.Clickable
	setSaveBtn         widget.Clickable
	setConfirmSaveBtn  widget.Clickable
	setCancelBtn       widget.Clickable
	setDelBtn          widget.Clickable
	setFileBusy        bool
	setRemoteBusy      bool
	setRemoteErr       string
	setRemotePreview   *remoteRuleSetPreview
	setPendingConfirm  bool
	setImpactWarn      string
	setImpactProfiles  []string
	setErr             string
	setSavedImpact     bool

	// Desktop Per-App Split Tunneling tab (F05).
	appsLoadedID      string
	appsMode          string // "disabled", "exclude", "include"
	appsSelected      []string
	appsCatalog       []platform.DesktopAppInfo
	appsCatalogLoaded bool
	appsCatalogBusy   bool
	appsModeBtns      [3]widget.Clickable
	appsSearchEd      widget.Editor
	appsManualEd      widget.Editor
	appsManualAddBtn  widget.Clickable
	appsRefreshBtn    widget.Clickable
	appsSaveBtn       widget.Clickable
	appsCancelBtn     widget.Clickable
	appsList          widget.List
	appsRowClicks     map[string]*widget.Clickable
	appsPinClicks     map[string]*widget.Clickable
	appsChipDel       []widget.Clickable
	appsDirty         bool
	appsConflict      bool
	reloadAppsBtn     widget.Clickable
	appsErr           string
}

func (u *UI) initRoutesPageState() {
	r := &u.routesPage
	r.presetList.Axis = layout.Horizontal
	r.presetBtns = make(map[string]*widget.Clickable)
	r.layerToggleBtns = make(map[string]*widget.Clickable)
	r.layerRemoveBtns = make(map[string]*widget.Clickable)
	r.quickZoneList.Axis = layout.Horizontal
	r.quickZoneClicks = make(map[string]*widget.Clickable)
	r.catalogSearchEd.SingleLine = true
	r.catalogSearchEd.MaxLen = 120
	r.rulesList.Axis = layout.Vertical
	r.setsList.Axis = layout.Vertical
	r.targetOptionList.Axis = layout.Vertical
	r.appsList.Axis = layout.Vertical
	r.targetSearchEd.SingleLine = true
	r.targetSearchEd.MaxLen = 80
	r.testEd.SingleLine = true
	r.testEd.Submit = true
	r.testEd.MaxLen = 253
	r.bypassDomEd.SingleLine = true
	r.bypassDomEd.Submit = true
	r.bypassCIDREd.SingleLine = true
	r.bypassCIDREd.Submit = true
	r.setNameEd.SingleLine = true
	r.setNameEd.MaxLen = 80
	r.setLinesEd.SingleLine = false
	r.setLinesEd.WrapPolicy = text.WrapGraphemes
	r.setRemoteURLEd.SingleLine = true
	r.setRemoteURLEd.MaxLen = 1024
	r.setRowClicks = make(map[string]*widget.Clickable)
	r.appsSearchEd.SingleLine = true
	r.appsSearchEd.MaxLen = 120
	r.appsManualEd.SingleLine = true
	r.appsManualEd.Submit = true
	r.appsManualEd.MaxLen = 260
	r.appsRowClicks = make(map[string]*widget.Clickable)
	r.appsPinClicks = make(map[string]*widget.Clickable)
	r.appsMode = profiles.AppSplitDisabled
}

func (u *UI) closeRoutesDropdowns() {
	u.routesPage.openMatchRowID = ""
	u.routesPage.openTargetRowID = ""
	u.routesPage.openCatchAllMenu = false
	if u.openDropdownID == "routes-catchall" {
		u.openDropdownID = ""
	}
	u.routesPage.targetSearchEd.SetText("")
}

func (u *UI) cancelRouteDrag() bool {
	r := &u.routesPage
	if r.dragRowID == "" && !r.dragSettling {
		return false
	}
	if r.dragRowID != "" && len(r.dragOrigOrder) == len(r.rules) {
		r.rules = append([]*routeRowDraft(nil), r.dragOrigOrder...)
	}
	r.dragRowID = ""
	r.dragOrigOrder = nil
	r.dragSettling = false
	r.dragSettleID = ""
	clear(r.dragRowAnimY)
	return true
}

// Keep pointer positions in page coordinates. A moving row's local origin
// changes between input and layout, even when the mouse hasn't moved.
func (u *UI) handleRouteDrag(gtx layout.Context) {
	r := &u.routesPage
	rect, h := r.dragListRect, r.dragRowH
	top := func(i int) int {
		pos := r.rulesList.Position
		return rect.Min.Y + (i-pos.First)*h - pos.Offset
	}
	reduced := u.ReducedMotion || u.prefs.Shoroh.ReducedMotion
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &r.dragGripTag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
		})
		if !ok {
			break
		}
		pe := ev.(pointer.Event)
		y := pe.Position.Y
		switch pe.Kind {
		case pointer.Press:
			i := (int(y) - top(0)) / h
			if !pe.Buttons.Contain(pointer.ButtonPrimary) || i < 0 || i >= len(r.rules) {
				continue
			}
			r.dragRowID = r.rules[i].id
			r.dragOrigOrder = slices.Clone(r.rules)
			r.dragCardY = float32(top(i))
			r.dragGrabOffY = y - r.dragCardY
			r.dragSettling = false
			u.closeRoutesDropdowns()
			gtx.Execute(pointer.GrabCmd{Tag: &r.dragGripTag, ID: pe.PointerID})
		case pointer.Drag, pointer.Release:
			if r.dragRowID == "" {
				continue
			}
			from := slices.IndexFunc(r.rules, func(row *routeRowDraft) bool { return row.id == r.dragRowID })
			if from < 0 {
				u.cancelRouteDrag()
				continue
			}
			r.dragCardY = clampFloat32(y-r.dragGrabOffY, float32(rect.Min.Y-h/4), float32(rect.Max.Y-h*3/4))
			// Cross the midpoint by a small margin before reversing direction.
			// Apply the new order and all compensating offsets in the same frame.
			to := from
			threshold := float32(h) * 0.56
			for to > 0 && r.dragCardY < float32(top(to))-threshold {
				to--
			}
			for to+1 < len(r.rules) && r.dragCardY > float32(top(to))+threshold {
				to++
			}
			if !reduced && from != to {
				if r.dragRowAnimY == nil {
					r.dragRowAnimY = make(map[string]float32)
				}
				step := 1
				if to < from {
					step = -1
				}
				for i := from; i != to; i += step {
					r.dragRowAnimY[r.rules[i+step].id] += float32(step * h)
				}
			}
			u.MoveRouteRule(from, to)
			if pe.Kind == pointer.Release {
				r.dragSettling = !reduced
				r.dragSettleID = r.dragRowID
				r.dragSettleFromY = r.dragCardY
				r.dragSettleToY = float32(top(to))
				r.dragSettleAt = gtx.Now
				r.dragRowID = ""
				r.dragOrigOrder = nil
			} else if rect.Dy() < len(r.rules)*h {
				edge := float32(gtx.Dp(28))
				if y < float32(rect.Min.Y)+edge && top(0) < rect.Min.Y {
					r.rulesList.ScrollBy(-0.18)
				} else if y > float32(rect.Max.Y)-edge && top(len(r.rules)) > rect.Max.Y {
					r.rulesList.ScrollBy(0.18)
				}
			}
		case pointer.Cancel:
			if r.dragOrigOrder == nil {
				continue
			}
			u.cancelRouteDrag()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

// MoveRouteRule moves the rule at index from to index to in the unsaved draft.
func (u *UI) MoveRouteRule(from, to int) bool {
	r := &u.routesPage
	if from < 0 || from >= len(r.rules) || to < 0 || to >= len(r.rules) || from == to {
		return false
	}
	item := r.rules[from]
	if from < to {
		copy(r.rules[from:to], r.rules[from+1:to+1])
	} else {
		copy(r.rules[to+1:from+1], r.rules[to:from])
	}
	r.rules[to] = item
	r.rulesDirty = true
	return true
}

func (u *UI) activeRoutesProfile() (ProfileSummary, bool) {
	id := u.routesPage.profileID
	if id == "" {
		id = u.activeProfileID
	}
	for _, p := range u.profiles {
		if p.ID == id {
			return p, true
		}
	}
	if len(u.profiles) > 0 {
		return u.profiles[0], true
	}
	return ProfileSummary{}, false
}

func profileSummaryToMeta(p ProfileSummary) profiles.ProfileMeta {
	failover := p.Failover
	return profiles.ProfileMeta{
		ID:                 p.ID,
		Name:               p.Name,
		SubscriptionID:     p.SubscriptionID,
		ServerCount:        p.ServerCount,
		ServerIDs:          slices.Clone(p.ServerIDs),
		ServerNames:        slices.Clone(p.ServerNames),
		BalanceMode:        p.BalanceMode,
		BalanceActive:      p.BalanceActive,
		Failover:           &failover,
		RoutingRules:       slices.Clone(p.RoutingRules),
		RuleSetIDs:         slices.Clone(p.RuleSetIDs),
		RuleSetLinks:       cloneProfileRuleSetLinksGUI(p.RuleSetLinks),
		RoutingLayers:      cloneRoutingLayersGUI(p.RoutingLayers),
		CatchAllSource:         p.CatchAllSource,
		DefaultRouteAction:     p.DefaultRouteAction,
		DefaultRouteServerID:   p.DefaultRouteServerID,
		DefaultRouteServerName: p.DefaultRouteServerName,
		AppSplit:               p.AppSplit.Clone(),
		SecretVer:          p.SecretVer,
	}
}

func (u *UI) syncRoutesSelection() {
	r := &u.routesPage
	found := false
	if r.profileID != "" {
		for _, p := range u.profiles {
			if p.ID == r.profileID {
				found = true
				break
			}
		}
	}
	if !found {
		r.profileID = u.activeProfileID
		found = false
		for _, p := range u.profiles {
			if p.ID == r.profileID {
				found = true
				break
			}
		}
	}
	if !found {
		if len(u.profiles) > 0 {
			r.profileID = u.profiles[0].ID
		} else {
			r.profileID = ""
		}
	}
	if r.profileID == "" {
		if r.rulesLoadedID != "" {
			r.rulesLoadedID = ""
			r.rulesLoadedVer = 0
			r.rulesDirty = false
			r.rulesConflict = false
			r.rules = nil
			r.defaultRouteAction = ""
			r.defaultRouteServerID = ""
			r.defaultRouteServerName = ""
		}
		if r.appsLoadedID != "" {
			r.appsLoadedID = ""
			r.appsDirty = false
			r.appsConflict = false
			r.appsMode = profiles.AppSplitDisabled
			r.appsSelected = nil
		}
	} else {
		var curVer uint64
		for _, p := range u.profiles {
			if p.ID == r.profileID {
				curVer = p.SecretVer
				break
			}
		}
		if r.rulesLoadedID != r.profileID || (!r.rulesDirty && curVer != 0 && curVer != r.rulesLoadedVer) {
			u.loadRoutesDraftForProfile(r.profileID)
		}
		if r.appsLoadedID != r.profileID || (!r.appsDirty && curVer != 0 && curVer != r.rulesLoadedVer) {
			u.loadAppsDraftForProfile(r.profileID)
		}
	}
	sets := u.backendListRuleSets()
	if r.selectedSetID == "" && !r.creatingSet && len(sets) > 0 {
		u.loadRuleSetIntoEditor(sets[0])
	}
}

// syncRoutesVersionAfterInAppSave keeps Routes/Apps optimistic revision in sync
// after an in-app profile mutation in another tab (Profiles, Servers, Layers,
// RuleSets, Subscriptions) so users never hit false "Profile changed externally"
// conflicts while genuine out-of-process modifications still trigger conflict detection.
func (u *UI) syncRoutesVersionAfterInAppSave(profileID string) {
	r := &u.routesPage
	targetID := profileID
	if targetID == "" {
		targetID = r.rulesLoadedID
	}
	if targetID == "" {
		targetID = r.profileID
	}
	if targetID == "" {
		return
	}
	for _, p := range u.profiles {
		if p.ID == targetID {
			if r.rulesLoadedID == targetID || r.profileID == targetID {
				r.rulesLoadedVer = p.SecretVer
				if r.rulesConflict {
					r.rulesConflict = false
					r.rulesDraftErr = ""
				}
				if r.appsConflict {
					r.appsConflict = false
					r.appsErr = ""
				}
			}
			break
		}
	}
}

// loadRoutesDraftForProfile loads the profile's RoutingRules and DefaultRouteAction
// losslessly (F02): preserves Enabled (including false!), Strict, ServerID,
// ServerName, Comment, MatchType, Action, and exact rule order.
func (u *UI) loadRoutesDraftForProfile(profileID string) {
	r := &u.routesPage
	r.rulesLoadedID = profileID
	r.rulesLoadedVer = 0
	r.rulesDirty = false
	r.rulesConflict = false
	r.rulesDraftErr = ""
	r.rules = nil
	r.defaultRouteAction = ""
	r.defaultRouteServerID = ""
	r.defaultRouteServerName = ""
	r.dragRowID = ""
	r.dragOrigOrder = nil
	u.closeRoutesDropdowns()
	for _, p := range u.profiles {
		if p.ID == profileID {
			r.rulesLoadedVer = p.SecretVer
			r.defaultRouteAction, r.defaultRouteServerID, r.defaultRouteServerName = extractProfileDefaultRoute(p.DefaultRouteAction, p.DefaultRouteServerID, p.DefaultRouteServerName)
			for idx, rr := range p.RoutingRules {
				id := strings.TrimSpace(rr.ID)
				if id == "" {
					r.nextRuleSeq++
					id = fmt.Sprintf("rule-loaded-%d-%d", idx, r.nextRuleSeq)
				}
				row := &routeRowDraft{
					id:         id,
					enabled:    rr.Enabled,
					strict:     rr.Strict,
					matchType:  rr.MatchType,
					action:     rr.Action,
					serverID:   rr.ServerID,
					serverName: rr.ServerName,
					comment:    rr.Comment,
				}
				if row.matchType == "" {
					row.matchType = profiles.RouteMatchDomain
				}
				if row.action == "" {
					row.action = profiles.RouteActionServer
				}
				row.valueEd.SingleLine = true
				row.valueEd.MaxLen = 253
				row.valueEd.SetText(rr.Value)
				r.rules = append(r.rules, row)
			}
			return
		}
	}
}

func (u *UI) loadAppsDraftForProfile(profileID string) {
	r := &u.routesPage
	r.appsLoadedID = profileID
	r.appsDirty = false
	r.appsConflict = false
	r.appsMode = profiles.AppSplitDisabled
	r.appsSelected = nil
	r.appsErr = ""
	for _, p := range u.profiles {
		if p.ID == profileID {
			r.appsMode = p.AppSplit.NormalizedMode()
			r.appsSelected = slices.Clone(p.AppSplit.Apps)
			return
		}
	}
}

func normalizeProfileDefaultAction(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case low == profiles.RouteActionDirect:
		return profiles.RouteActionDirect
	case low == profiles.RouteActionBlock:
		return profiles.RouteActionBlock
	case low == profiles.RouteActionServer || strings.HasPrefix(low, "server:"):
		return profiles.RouteActionServer
	default:
		return ""
	}
}

func extractProfileDefaultRoute(rawAction, srvID, srvName string) (action, outSrvID, outSrvName string) {
	action = normalizeProfileDefaultAction(rawAction)
	if action != profiles.RouteActionServer {
		return action, "", ""
	}
	outSrvID = strings.TrimSpace(srvID)
	outSrvName = strings.TrimSpace(srvName)
	if outSrvID == "" && outSrvName == "" {
		trimmed := strings.TrimSpace(rawAction)
		if strings.HasPrefix(strings.ToLower(trimmed), "server:") {
			outSrvName = strings.TrimSpace(trimmed[len("server:"):])
		}
	}
	if outSrvID == "" && outSrvName == "" {
		return "", "", ""
	}
	return profiles.RouteActionServer, outSrvID, outSrvName
}

func (u *UI) openRouteDraftFromConnection(c core.ConnectionRecord) {
	dest := strings.TrimSpace(c.Destination)
	matchType := profiles.RouteMatchDomain
	if dest == "" {
		dest = strings.TrimSpace(c.DestIP)
		if dest != "" && !strings.Contains(dest, "/") {
			if strings.Contains(dest, ":") {
				dest += "/128"
			} else {
				dest += "/32"
			}
		}
		matchType = profiles.RouteMatchCIDR
	}
	u.routesPage.profileID = u.activeProfileID
	u.syncRoutesSelection()
	u.routesPage.nextRuleSeq++
	row := &routeRowDraft{
		id:         fmt.Sprintf("draft-%d", u.routesPage.nextRuleSeq),
		enabled:    true,
		matchType:  matchType,
		action:     profiles.RouteActionDirect,
		serverName: "",
	}
	row.valueEd.SingleLine = true
	row.valueEd.MaxLen = 253
	row.valueEd.SetText(dest)
	u.routesPage.rules = append([]*routeRowDraft{row}, u.routesPage.rules...)
	u.routesPage.rulesDirty = true
	u.routesPage.tab = routesTabServer
	u.navigateLocked(PageRoutes)
	u.showToast(time.Now(), u.tf("routes.draftAdded", profiles.SanitizeText(dest)))
}

func (u *UI) loadRuleSetIntoEditor(rs profiles.RuleSet) {
	r := &u.routesPage
	r.selectedSetID = rs.ID
	r.selectedSetBase = rs.Clone()
	r.creatingSet = false
	r.setPendingConfirm = false
	r.setRemotePreview = nil
	r.setRemoteErr = ""
	r.setNameEd.SetText(rs.Name)
	r.setLinesEd.SetText(rs.FormatLines())
	r.setRemoteURLEd.SetText(rs.RemoteURL)
	r.setErr = ""
	impact := u.backendInspectRuleSetImpact(rs.ID)
	r.setImpactProfiles = nil
	if len(impact.Profiles) > 0 {
		names := make([]string, 0, len(impact.Profiles))
		for _, pr := range impact.Profiles {
			names = append(names, pr.ProfileName)
		}
		r.setImpactProfiles = names
		r.setImpactWarn = u.tf("routes.sharedSetImpact", strings.Join(names, ", "))
	} else {
		r.setImpactWarn = ""
	}
}

func (u *UI) langCode() string {
	if u.loc.Lang == LangRU {
		return "ru"
	}
	return "en"
}

// layoutRoutesPage renders D4 Routes & Rule Sets + Throne Presets + Desktop Per-App Split.
func (u *UI) layoutRoutesPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(12)
	}
	innerW := max(200, w-2*padH)
	y := gtx.Dp(48)

	u.syncRoutesSelection()

	// U3: process tab selection BEFORE rendering header, contextual buttons,
	// tabs, and body so every part of the page reflects the new tab on frame #1.
	if next, changed := pollPMTabs(gtx, int(u.routesPage.tab), u.routesPage.tabBtns[:]); changed {
		u.routesPage.tab = routesTab(next)
		u.closeRoutesDropdowns()
	}

	// Edited profile switcher & live apply status (R1/R2): editing profile B during
	// active session A never substitutes server list or writes to A.
	if u.routesPage.profileSwitchBtn.Clicked(gtx) && len(u.profiles) > 1 {
		u.toggleDropdown("routes-profile", gtx.Now)
	}
	if u.routesPage.reconnectApplyBtn.Clicked(gtx) && isSessionLocked(snap.State) && snap.ProfileID != "" {
		u.reconnectToProfile(snap.ProfileID, gtx.Now)
		u.routesPage.routingStatus = core.RoutingStatusActive
	}

	profName := u.t("ov.selectProfile")
	balanceMode := "single"
	if p, ok := u.activeRoutesProfile(); ok {
		profName = p.Name
		if p.BalanceMode != "" {
			balanceMode = p.BalanceMode
		}
	}

	titleStyle := pmStylePageTitle
	titleMaxW := innerW
	if u.routesPage.tab == routesTabSets {
		lbl := u.t("routes.createSet")
		bw := max(gtx.Dp(136), measurePrimaryButtonWidth(gtx, u.shaper, "add", lbl))
		if bp == bpCompact {
			titleStyle = pmStyleProfileSm
		}
		if bw < innerW {
			titleMaxW = max(80, innerW-bw-gtx.Dp(10))
		}
	}
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	ttg := gtx
	ttg.Constraints = layout.Constraints{Max: image.Pt(titleMaxW, gtx.Dp(42))}
	layoutStyledText(ttg, u.shaper, titleStyle, u.pal.Text, text.Start, 1, u.t("nav.routes"))
	to.Pop()

	// Subtitle clearly distinguishes edited profile vs running session profile (R2).
	sub := u.tf("routes.subtitleProfile", u.loc.Quote(profName))
	if isSessionLocked(snap.State) && snap.ProfileID != "" && snap.ProfileID != u.routesPage.profileID {
		sub = u.tf("routes.editingSeparate", u.loc.Quote(profName), u.loc.Quote(profiles.SanitizeText(snap.ProfileName)))
	} else if balanceMode == "site" {
		sub = u.tf("routes.subtitleSite", u.loc.Quote(profName))
	}
	if u.routesPage.tab == routesTabSets {
		sub = u.t("routes.setsSubtitle")
	} else if u.routesPage.tab == routesTabApps {
		sub = u.t("routes.appsSubtitle")
	} else if u.routesPage.tab == routesTabBypass {
		sub = u.t("routes.domainsSubtitle")
	}

	// Compact edited-profile switcher + live policy status badge on profile-scoped tabs.
	hdrToolsW := 0
	if u.routesPage.tab != routesTabSets && u.routesPage.tab != routesTabBypass {
		rx := padH + innerW
		effStatus := u.routesPage.routingStatus
		if effStatus == "" && isSessionLocked(snap.State) && snap.ProfileID == u.routesPage.profileID {
			effStatus = snap.RoutingStatus
			if effStatus == "" {
				effStatus = core.RoutingStatusActive
			}
		}
		if effStatus == core.RoutingStatusPendingApply && isSessionLocked(snap.State) && snap.ProfileID == u.routesPage.profileID {
			recLbl := u.t("ov.reconnectNow")
			recW := measureSecondaryButtonWidth(gtx, u.shaper, "", recLbl)
			rx -= recW
			ro := op.Offset(image.Pt(rx, y+gtx.Dp(6))).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(recW, gtx.Dp(32)))
			drawSecondaryGradButton(rg, u.shaper, u.pal, &u.routesPage.reconnectApplyBtn, "", recLbl, true, false)
			ro.Pop()
			rx -= gtx.Dp(8)
			hdrToolsW += recW + gtx.Dp(8)
		}
		if effStatus != "" {
			stLbl := u.t("routes.statusSaved")
			stCol := u.pal.Muted
			switch effStatus {
			case core.RoutingStatusActive:
				stLbl = u.t("routes.statusActive")
				stCol = u.pal.Info
			case core.RoutingStatusPendingApply:
				stLbl = u.t("routes.statusPending")
				stCol = u.pal.Warn
			}
			sm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, stLbl)
			sw := sm.Size.X + gtx.Dp(16)
			if rx-sw > padH+gtx.Dp(180) {
				rx -= sw
				drawBorderedRRect(gtx.Ops, image.Rect(rx, y+gtx.Dp(9), rx+sw, y+gtx.Dp(35)), gtx.Dp(8), max(1, gtx.Dp(1)), u.pal.Line, u.pal.Panel)
				so2 := op.Offset(image.Pt(rx+gtx.Dp(8), y+gtx.Dp(14))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, stCol, text.Start, 1, stLbl)
				so2.Pop()
				rx -= gtx.Dp(8)
				hdrToolsW += sw + gtx.Dp(8)
			}
		}
		if len(u.profiles) > 1 {
			swLbl := u.tf("routes.editingProfile", profName)
			swW := min(gtx.Dp(240), measureSelectDropdownWidth(gtx, u.shaper, swLbl))
			if rx-swW > padH+gtx.Dp(160) {
				rx -= swW
				swAnchor := image.Rect(rx, y+gtx.Dp(6), rx+swW, y+gtx.Dp(38))
				po := op.Offset(swAnchor.Min).Push(gtx.Ops)
				pg := gtx
				pg.Constraints = layout.Exact(swAnchor.Size())
				drawSelectDropdown(pg, u.shaper, u.pal, &u.routesPage.profileSwitchBtn, swLbl, true)
				po.Pop()
				if u.openDropdownID == "routes-profile" {
					items := make([]pmDropdownItem, 0, len(u.profiles))
					for _, p := range u.profiles {
						prof := p
						items = append(items, pmDropdownItem{
							Label:    prof.Name,
							Selected: prof.ID == u.routesPage.profileID,
							OnSelect: func() {
								u.routesPage.profileID = prof.ID
								u.loadRoutesDraftForProfile(prof.ID)
								u.loadAppsDraftForProfile(prof.ID)
							},
						})
					}
					u.registerDropdownOverlay("routes-profile", swAnchor, true, swW, items)
				}
				hdrToolsW += swW + gtx.Dp(8)
			}
		}
	}

	so := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(max(120, innerW-max(hdrToolsW, gtx.Dp(120))), gtx.Dp(22))}
	layoutStyledText(sg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, sub)
	so.Pop()

	// Top-right "+ Create set" button on Rule Sets tab (matching sets.png).
	if u.routesPage.tab == routesTabSets {
		if u.routesPage.newSetBtn.Clicked(gtx) {
			u.routesPage.creatingSet = true
			u.routesPage.selectedSetID = ""
			u.routesPage.selectedSetBase = profiles.RuleSet{
				Source:        profiles.RuleSetSourceManual,
				Enabled:       true,
				DefaultAction: profiles.RouteActionDirect,
			}
			u.routesPage.setNameEd.SetText("")
			u.routesPage.setLinesEd.SetText("")
			u.routesPage.setRemoteURLEd.SetText("")
			u.routesPage.setRemotePreview = nil
			u.routesPage.setRemoteErr = ""
			u.routesPage.setImpactWarn = ""
			u.routesPage.setImpactProfiles = nil
			u.routesPage.setPendingConfirm = false
			u.routesPage.setErr = ""
		}
		lbl := u.t("routes.createSet")
		bw := max(gtx.Dp(136), measurePrimaryButtonWidth(gtx, u.shaper, "add", lbl))
		bhTop := gtx.Dp(42)
		if bp == bpCompact {
			bhTop = gtx.Dp(36)
		}
		if bw < innerW {
			bo := op.Offset(image.Pt(padH+innerW-bw, y+gtx.Dp(2))).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(bw, bhTop))
			drawCreamPrimaryButton(bg, u.shaper, u.pal, &u.routesPage.newSetBtn, "add", lbl, true, u.pal.Bg)
			bo.Pop()
		}
	}
	y += gtx.Dp(80)

	// Sub-tabs: Server selection | Domains | Rule sets | Apps.
	tabLabels := []string{
		u.t("routes.tabServer"),
		u.t("routes.tabBypass"),
		u.t("routes.tabSets"),
		u.t("routes.tabApps"),
	}
	tabOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(96))}
	clicked, dims := drawPMTabs(tg, u.shaper, u.pal, tabLabels, int(u.routesPage.tab), u.routesPage.tabBtns[:])
	if clicked >= 0 {
		u.routesPage.tab = routesTab(clicked)
		u.closeRoutesDropdowns()
	}
	y += dims.Size.Y
	tabOff.Pop()
	y += gtx.Dp(12)

	bodyRect := image.Rect(padH, y, padH+innerW, max(y+gtx.Dp(160), h-gtx.Dp(16)))
	boff := op.Offset(bodyRect.Min).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(bodyRect.Size())
	switch u.routesPage.tab {
	case routesTabBypass:
		u.layoutRoutesBypassTab(bg)
	case routesTabSets:
		u.layoutRoutesSetsTab(bg, bp)
	case routesTabApps:
		u.layoutRoutesAppsTab(bg, snap, bp, bodyRect.Min)
	default:
		u.layoutRoutesServerTab(bg, snap, balanceMode, bp, bodyRect.Min)
	}
	boff.Pop()
}

// detectShadowedRules returns map[rowIdx]shadowingRule1BasedPriority for any
// enabled rule that can never match because an earlier enabled rule always matches first.
func detectShadowedRules(rules []*routeRowDraft) map[int]int {
	shadowed := make(map[int]int)
	type normEntry struct {
		idx       int
		matchType string
		val       string
		prefix    netip.Prefix
		hasPrefix bool
	}
	var earlier []normEntry
	for i, row := range rules {
		if !row.enabled {
			continue
		}
		rawVal := strings.TrimSpace(row.valueEd.Text())
		if rawVal == "" {
			continue
		}
		mt := normalizeMatchType(row.matchType)
		val := strings.ToLower(rawVal)
		if nmt, nval, err := profiles.NormalizeRouteRuleInput(mt, rawVal); err == nil && nval != "" {
			mt = normalizeMatchType(nmt)
			val = strings.ToLower(nval)
		}
		cur := normEntry{idx: i, matchType: mt, val: val}
		if mt == profiles.RouteMatchCIDR {
			if pfx, err := parsePrefixOrAddr(val); err == nil {
				cur.prefix = pfx
				cur.hasPrefix = true
			}
		}
		for _, prev := range earlier {
			if ruleShadows(prev.matchType, prev.val, prev.prefix, prev.hasPrefix, cur.matchType, cur.val, cur.prefix, cur.hasPrefix) {
				shadowed[i] = prev.idx + 1
				break
			}
		}
		earlier = append(earlier, cur)
	}
	return shadowed
}

func normalizeMatchType(mt string) string {
	switch strings.ToLower(strings.TrimSpace(mt)) {
	case profiles.RouteMatchDomainExact:
		return profiles.RouteMatchDomainExact
	case profiles.RouteMatchDomainKeyword:
		return profiles.RouteMatchDomainKeyword
	case profiles.RouteMatchCIDR:
		return profiles.RouteMatchCIDR
	case profiles.RouteMatchRuleSet:
		return profiles.RouteMatchRuleSet
	case profiles.RouteMatchApp:
		return profiles.RouteMatchApp
	default:
		return profiles.RouteMatchDomain
	}
}

func parsePrefixOrAddr(raw string) (netip.Prefix, error) {
	if pfx, err := netip.ParsePrefix(raw); err == nil {
		return pfx.Masked(), nil
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

func ruleShadows(pType, pVal string, pPfx netip.Prefix, pHasPfx bool, cType, cVal string, cPfx netip.Prefix, cHasPfx bool) bool {
	if pType == cType && pVal == cVal {
		return true
	}
	switch pType {
	case profiles.RouteMatchDomain:
		if cType == profiles.RouteMatchDomain || cType == profiles.RouteMatchDomainExact {
			return cVal == pVal || strings.HasSuffix(cVal, "."+pVal)
		}
	case profiles.RouteMatchDomainKeyword:
		if cType == profiles.RouteMatchDomain || cType == profiles.RouteMatchDomainExact || cType == profiles.RouteMatchDomainKeyword {
			return strings.Contains(cVal, pVal)
		}
	case profiles.RouteMatchCIDR:
		if cType == profiles.RouteMatchCIDR && pHasPfx && cHasPfx {
			return pPfx.Bits() <= cPfx.Bits() && pPfx.Contains(cPfx.Addr())
		}
	}
	return false
}

// applyRoutingPresetFromUI attaches/activates a Throne-style preset as a decoupled
// per-profile layer (R1), preserving personal rules, AppSplit, and other profiles,
// and confirming live atomic reload status with core.Engine before reporting status.
func (u *UI) applyRoutingPresetFromUI(now time.Time, preset profiles.RoutingPreset, snap core.Snapshot, balanceMode string) {
	u.applyRoutingPresetWithOpts(now, preset, profiles.ApplyPresetOptions{
		MatchesOnly:        u.routesPage.presetMatchesOnly,
		KeepExistingLayers: u.routesPage.presetMatchesOnly,
	}, snap, balanceMode)
}

func (u *UI) applyRoutingPresetWithOpts(now time.Time, preset profiles.RoutingPreset, opts profiles.ApplyPresetOptions, snap core.Snapshot, balanceMode string) {
	r := &u.routesPage
	if r.profileID == "" {
		return
	}
	updated, err := u.backendApplyRoutingLayer(r.profileID, preset.ID, opts)
	if err != nil {
		if errors.Is(err, profiles.ErrCatchAllConflict) {
			r.catchConflictID = preset.ID
			r.rulesDraftErr = u.t("routes.catchAllConflict")
			u.showToast(now, r.rulesDraftErr)
			return
		}
		r.rulesDraftErr = profiles.RedactError(err)
		u.showToast(now, r.rulesDraftErr)
		return
	}
	r.catchConflictID = ""
	r.rulesDraftErr = ""
	u.RefreshProfiles()
	r.defaultRouteAction, r.defaultRouteServerID, r.defaultRouteServerName = extractProfileDefaultRoute(updated.DefaultRouteAction, updated.DefaultRouteServerID, updated.DefaultRouteServerName)
	for _, p := range u.profiles {
		if p.ID == r.profileID {
			r.rulesLoadedVer = p.SecretVer
			r.defaultRouteAction, r.defaultRouteServerID, r.defaultRouteServerName = extractProfileDefaultRoute(p.DefaultRouteAction, p.DefaultRouteServerID, p.DefaultRouteServerName)
			break
		}
	}
	// Reload live session policy atomically if editing the running profile (R1).
	rel, rerr := u.backendReloadActiveRouting(r.profileID)
	if rerr != nil {
		r.routingStatus = core.RoutingStatusPendingApply
	} else {
		r.routingStatus = rel.Status
	}
	// Reload selected RuleSet editor if open so status syncs right away.
	if r.selectedSetID != "" {
		for _, rs := range u.backendListRuleSets() {
			if rs.ID == r.selectedSetID {
				u.loadRuleSetIntoEditor(rs)
				break
			}
		}
	}
	if strings.TrimSpace(r.testEd.Text()) != "" {
		u.runRouteDryRunTest(snap, balanceMode)
	}
	u.showToast(now, u.tf("routes.presetApplied", preset.LocalizedName(u.langCode())))
}

// addQuickZoneRule appends a domain-zone rule (.ru, .рф, .ir, .cn, .by, .kz)
// to the unsaved personal rules draft with a smart default action.
func (u *UI) addQuickZoneRule(now time.Time, zone string, snap core.Snapshot) {
	r := &u.routesPage
	u.closeRoutesDropdowns()
	r.nextRuleSeq++
	act := profiles.RouteActionDirect
	srvID, srvName := "", ""
	if r.defaultRouteAction == profiles.RouteActionDirect {
		act = profiles.RouteActionProxy
		if srvs := u.currentProfileServers(snap); len(srvs) > 0 {
			act = profiles.RouteActionServer
			srvID = srvs[0].ID
			srvName = srvs[0].Name
		}
	}
	row := &routeRowDraft{
		id:         fmt.Sprintf("zone-%d-%d", now.UnixNano(), r.nextRuleSeq),
		enabled:    true,
		matchType:  profiles.RouteMatchDomain,
		action:     act,
		serverID:   srvID,
		serverName: srvName,
	}
	row.valueEd.SingleLine = true
	row.valueEd.MaxLen = 253
	row.valueEd.SetText(zone)
	r.rules = append(r.rules, row)
	r.rulesDirty = true
	u.showToast(now, u.tf("routes.zoneAdded", zone))
}

func (u *UI) layoutRoutesServerTab(gtx layout.Context, snap core.Snapshot, balanceMode string, bp windowBreakpoint, bodyOrigin image.Point) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	r := &u.routesPage
	compact := bp == bpCompact || w < gtx.Dp(600)
	padH := gtx.Dp(PanelInset)
	if compact {
		padH = gtx.Dp(10)
	}
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	// Handle top-level button clicks.
	if r.addRuleBtn.Clicked(gtx) {
		u.closeRoutesDropdowns()
		defaultSrv := ""
		defaultSrvID := ""
		if srvs := u.currentProfileServers(snap); len(srvs) > 0 {
			defaultSrv = srvs[0].Name
			defaultSrvID = srvs[0].ID
		}
		r.nextRuleSeq++
		row := &routeRowDraft{
			id:         fmt.Sprintf("rule-%d-%d", time.Now().UnixNano(), r.nextRuleSeq),
			enabled:    true,
			matchType:  profiles.RouteMatchDomain,
			action:     profiles.RouteActionServer,
			serverID:   defaultSrvID,
			serverName: defaultSrv,
		}
		row.valueEd.SingleLine = true
		row.valueEd.MaxLen = 253
		r.rules = append(r.rules, row)
		r.rulesDirty = true
	}
	if r.reloadRoutesBtn.Clicked(gtx) {
		u.RefreshProfiles()
		u.loadRoutesDraftForProfile(r.profileID)
		u.loadAppsDraftForProfile(r.profileID)
		gtx.Execute(op.InvalidateCmd{})
	}
	if r.cancelRules.Clicked(gtx) {
		u.loadRoutesDraftForProfile(r.profileID)
	}
	if r.saveRulesBtn.Clicked(gtx) {
		u.saveRoutesDraft(gtx.Now)
	}
	if r.testBtn.Clicked(gtx) {
		u.runRouteDryRunTest(snap, balanceMode)
	}
	for {
		ev, ok := r.testEd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			u.runRouteDryRunTest(snap, balanceMode)
		}
	}
	if r.openProfileBtn.Clicked(gtx) {
		if r.profileID != "" {
			u.profilesPage.selectedID = r.profileID
			u.loadProfileIntoDraft(r.profileID)
		}
		u.navigateLocked(PageProfiles)
		return
	}

	// 1-Click Throne-style Routing Presets bar (horizontal scrollable strip).
	presets := profiles.RoutingPresetCatalog()
	activePresetID := ""
	if prof, ok := u.activeRoutesProfile(); ok {
		meta := profileSummaryToMeta(prof)
		meta.DefaultRouteAction = r.defaultRouteAction
		meta.DefaultRouteServerID = r.defaultRouteServerID
		meta.DefaultRouteServerName = r.defaultRouteServerName
		activePresetID = profiles.DetectActiveRoutingPreset(meta, u.backendListRuleSets())
	}
	presetBarH := gtx.Dp(36)
	lang := u.langCode()
	presetLbl := u.t("routes.presetsLabel")
	presetLblW := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, presetLbl).Size.X + gtx.Dp(12)
	if !compact {
		lo := op.Offset(image.Pt(0, gtx.Dp(8))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, presetLbl)
		lo.Pop()
	} else {
		presetLblW = 0
	}
	pListX := presetLblW
	pListW := max(80, w-pListX)
	pClip := clip.Rect(image.Rect(pListX, 0, pListX+pListW, presetBarH)).Push(gtx.Ops)
	po := op.Offset(image.Pt(pListX, 0)).Push(gtx.Ops)
	pg := gtx
	pg.Constraints = layout.Exact(image.Pt(pListW, presetBarH))
	r.presetList.Layout(pg, len(presets), func(gtx layout.Context, i int) layout.Dimensions {
		pr := presets[i]
		btn := ensureClickMap(r.presetBtns, pr.ID)
		if btn.Clicked(gtx) {
			u.applyRoutingPresetFromUI(gtx.Now, pr, snap, balanceMode)
		}
		lbl := pr.LocalizedName(lang)
		cw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, lbl).Size.X + gtx.Dp(22)
		ch := gtx.Dp(32)
		isSel := activePresetID == pr.ID
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, ch))
		btn.Layout(cg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(isSel).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			box := image.Rect(0, 0, cw, ch)
			if isSel {
				drawGradBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
			} else if btn.Hovered() {
				drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.Edge, u.pal.Hover)
			} else {
				drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Panel)
			}
			col := u.pal.Text
			if isSel {
				col = u.pal.Accent
			}
			to := op.Offset(image.Pt(gtx.Dp(11), (ch-gtx.Dp(16))/2)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleSmall, col, text.Start, 1, lbl)
			to.Pop()
			return layout.Dimensions{Size: image.Pt(cw, ch)}
		})
		return layout.Dimensions{Size: image.Pt(cw+gtx.Dp(6), presetBarH)}
	})
	po.Pop()
	pClip.Pop()

	// Main Personal Rules card + optional Attached Layers / Conflicts strip + Route Test card + Save/Cancel bar.
	cardTop := presetBarH + gtx.Dp(8)

	// R1: "Matches only" toggle + attached decoupled add-on routing layers strip.
	if r.presetMatchesBtn.Clicked(gtx) {
		r.presetMatchesOnly = !r.presetMatchesOnly
		gtx.Execute(op.InvalidateCmd{})
	}
	if prof, ok := u.activeRoutesProfile(); ok && (len(prof.RoutingLayers) > 0 || r.catchConflictID != "") {
		layerRowY := cardTop
		lx := 0
		moLbl := u.t("routes.matchesOnly")
		moW := measurePMCheckboxWidth(gtx, u.shaper, moLbl)
		mo := op.Offset(image.Pt(lx, layerRowY)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(min(w, moW), gtx.Dp(28))}
		drawPMCheckbox(mg, u.shaper, u.pal, &r.presetMatchesBtn, r.presetMatchesOnly, moLbl)
		mo.Pop()
		lx += moW + gtx.Dp(10)

		for _, layer := range prof.RoutingLayers {
			tBtn := ensureClickMap(r.layerToggleBtns, layer.ID)
			rmBtn := ensureClickMap(r.layerRemoveBtns, layer.ID)
			if tBtn.Clicked(gtx) {
				if _, err := u.backendSetRoutingLayerEnabled(r.profileID, layer.ID, !layer.Enabled); err == nil {
					u.RefreshProfiles()
					u.syncRoutesVersionAfterInAppSave(r.profileID)
					if rel, rerr := u.backendReloadActiveRouting(r.profileID); rerr == nil {
						r.routingStatus = rel.Status
					}
					if strings.TrimSpace(r.testEd.Text()) != "" {
						u.runRouteDryRunTest(snap, balanceMode)
					}
				}
			}
			if rmBtn.Clicked(gtx) {
				if _, err := u.backendRemoveRoutingLayer(r.profileID, layer.ID); err == nil {
					u.RefreshProfiles()
					u.syncRoutesVersionAfterInAppSave(r.profileID)
					if rel, rerr := u.backendReloadActiveRouting(r.profileID); rerr == nil {
						r.routingStatus = rel.Status
					}
				}
			}
			lName := layer.Name
			if pr, ok := profiles.GetRoutingPreset(layer.PresetID); ok {
				lName = pr.LocalizedName(lang)
			}
			chipLbl := lName
			if layer.Enabled {
				chipLbl = "✓ " + lName
			}
			cw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, chipLbl).Size.X + gtx.Dp(20)
			rmW := gtx.Dp(24)
			if lx+cw+rmW > w && lx > 0 {
				lx = 0
				layerRowY += gtx.Dp(32)
			}
			co := op.Offset(image.Pt(lx, layerRowY)).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = layout.Exact(image.Pt(cw, gtx.Dp(26)))
			drawSecondaryGradButton(cg, u.shaper, u.pal, tBtn, "", chipLbl, true, false)
			co.Pop()

			ro := op.Offset(image.Pt(lx+cw+gtx.Dp(2), layerRowY)).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(rmW, gtx.Dp(26)))
			drawSecondaryGradButton(rg, u.shaper, u.pal, rmBtn, "", "×", true, true)
			ro.Pop()
			lx += cw + rmW + gtx.Dp(8)
		}
		cardTop = layerRowY + gtx.Dp(32)

		// Explicit catch-all conflict resolver when multiple layers disagree (R1).
		if r.catchConflictID != "" {
			if pr, ok := profiles.GetRoutingPreset(r.catchConflictID); ok {
				if r.catchKeepProfBtn.Clicked(gtx) {
					u.applyRoutingPresetWithOpts(gtx.Now, pr, profiles.ApplyPresetOptions{
						KeepExistingLayers: true,
						CatchAllChoice:     "profile",
					}, snap, balanceMode)
				}
				if r.catchUseLayerBtn.Clicked(gtx) {
					u.applyRoutingPresetWithOpts(gtx.Now, pr, profiles.ApplyPresetOptions{
						KeepExistingLayers: true,
						CatchAllChoice:     "layer:" + pr.ID,
					}, snap, balanceMode)
				}
			}
			kLbl := u.t("routes.keepProfileCatch")
			uLbl := u.t("routes.useLayerCatch")
			kw := measureSecondaryButtonWidth(gtx, u.shaper, "", kLbl)
			uw := measureSecondaryButtonWidth(gtx, u.shaper, "", uLbl)
			ko := op.Offset(image.Pt(0, cardTop)).Push(gtx.Ops)
			kg := gtx
			kg.Constraints = layout.Exact(image.Pt(min(w/2-gtx.Dp(4), kw), gtx.Dp(28)))
			drawSecondaryGradButton(kg, u.shaper, u.pal, &r.catchKeepProfBtn, "", kLbl, true, false)
			ko.Pop()
			uo := op.Offset(image.Pt(min(w/2-gtx.Dp(4), kw)+gtx.Dp(8), cardTop)).Push(gtx.Ops)
			ug := gtx
			ug.Constraints = layout.Exact(image.Pt(min(w/2-gtx.Dp(4), uw), gtx.Dp(28)))
			drawSecondaryGradButton(ug, u.shaper, u.pal, &r.catchUseLayerBtn, "", uLbl, true, false)
			uo.Pop()
			cardTop += gtx.Dp(34)
		}
	}

	// R1 pre-save conflict & safety warning strip (Kill Switch / OS-excluded apps / conflicts).
	if prof, ok := u.activeRoutesProfile(); ok {
		draftMeta := profileSummaryToMeta(prof)
		draftMeta.DefaultRouteAction = normalizeProfileDefaultAction(r.defaultRouteAction)
		draftMeta.DefaultRouteServerID = r.defaultRouteServerID
		draftMeta.DefaultRouteServerName = r.defaultRouteServerName
		analysis := profiles.AnalyzeProfileRouting(draftMeta, u.backendListRuleSets(), profiles.RoutingAnalysisOptions{
			KillSwitch:        u.prefs.KillSwitch,
			IPv6Blocked:       u.IPv6Blocked,
			ActiveSession:     isSessionLocked(snap.State) && snap.ProfileID == prof.ID,
			SplitTunnelDirect: u.prefs.SplitTunnel.Mode == settings.SplitTunnelExclude,
		})
		if len(analysis.Conflicts) > 0 {
			c0 := analysis.Conflicts[0]
			msg := c0.MessageEN
			if lang == "ru" && c0.MessageRU != "" {
				msg = c0.MessageRU
			}
			col := u.pal.Warn
			if c0.Severity == "error" {
				col = u.pal.Error
			}
			wo := op.Offset(image.Pt(0, cardTop)).Push(gtx.Ops)
			wg := gtx
			wg.Constraints = layout.Constraints{Max: image.Pt(w, gtx.Dp(22))}
			layoutStyledText(wg, u.shaper, pmStyleCaption, col, text.Start, 1, u.tf("routes.conflictWarn", msg))
			wo.Pop()
			cardTop += gtx.Dp(24)
		}
	}
	testCardH := gtx.Dp(100)
	if compact {
		testCardH = gtx.Dp(110)
	}
	bottomGap := gtx.Dp(10)
	bh := gtx.Dp(38)
	rulesCardH := max(gtx.Dp(176), h-cardTop-testCardH-gtx.Dp(PanelGap)-bottomGap-bh)
	drawPanelCard(gtx, u.pal, image.Rect(0, cardTop, w, cardTop+rulesCardH))

	// Card header: title + quick domain-zone chips (inline on wide, slim row below on narrow) + "+ Add rule".
	titleTxt := u.t("routes.personalRules")
	if len(r.rules) > 0 {
		titleTxt = fmt.Sprintf("%s (%d)", titleTxt, len(r.rules))
	}
	addLbl := u.t("routes.addRule")
	aw := min(innerW/2, max(gtx.Dp(130), measurePrimaryButtonWidth(gtx, u.shaper, "add", addLbl)))

	titleW := measureStyledText(gtx, u.shaper, pmStylePanelTitle, 1, titleTxt).Size.X
	to := op.Offset(image.Pt(padH, cardTop+gtx.Dp(16))).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-aw-gtx.Dp(12)), gtx.Dp(28))}
	layoutStyledText(tg, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, titleTxt)
	to.Pop()

	ao := op.Offset(image.Pt(w-padH-aw, cardTop+gtx.Dp(10))).Push(gtx.Ops)
	ag := gtx
	ag.Constraints = layout.Exact(image.Pt(aw, gtx.Dp(36)))
	drawCreamPrimaryButton(ag, u.shaper, u.pal, &r.addRuleBtn, "add", addLbl, true, u.pal.Panel)
	ao.Pop()

	zones := profiles.CommonDomainZones()
	inlineZones := !compact && innerW-titleW-aw-gtx.Dp(36) >= gtx.Dp(260)
	var listTop int
	if inlineZones {
		zx := padH + titleW + gtx.Dp(16)
		zw := w - padH - aw - gtx.Dp(12) - zx
		u.layoutQuickZonesBar(gtx, zx, cardTop+gtx.Dp(14), zw, zones, snap, hairline)
		listTop = cardTop + gtx.Dp(54)
	} else {
		u.layoutQuickZonesBar(gtx, padH, cardTop+gtx.Dp(50), innerW, zones, snap, hairline)
		listTop = cardTop + gtx.Dp(82)
	}

	srvNames := u.currentProfileServerNames(snap)

	// Scrollable widget.List of rules (handles 100+ rules cleanly even at 440x680!).
	catchAllH := gtx.Dp(50)
	if compact {
		catchAllH = gtx.Dp(54)
	}
	noteH := gtx.Dp(24)
	listH := max(gtx.Dp(64), cardTop+rulesCardH-listTop-catchAllH-noteH-gtx.Dp(6))
	listRect := image.Rect(padH, listTop, w-padH, listTop+listH)
	r.dragListRect = listRect

	rowH := gtx.Dp(52)
	if compact {
		rowH = gtx.Dp(86)
	}
	r.dragRowH = rowH

	// Advance smooth 150ms exponential slide offsets for displaced neighbor rows.
	if len(r.dragRowAnimY) > 0 && !gtx.Now.IsZero() {
		dt := float64(0)
		if !r.dragAnimLast.IsZero() {
			dt = gtx.Now.Sub(r.dragAnimLast).Seconds()
			if dt < 0 {
				dt = 0
			} else if dt > 0.05 {
				dt = 0.05
			}
		}
		r.dragAnimLast = gtx.Now
		decay := float32(math.Exp(-dt / 0.045))
		anyAnim := false
		for id, off := range r.dragRowAnimY {
			if u.ReducedMotion || u.prefs.Shoroh.ReducedMotion {
				delete(r.dragRowAnimY, id)
				continue
			}
			next := off * decay
			if math.Abs(float64(next)) < 0.5 {
				delete(r.dragRowAnimY, id)
			} else {
				r.dragRowAnimY[id] = next
				anyAnim = true
			}
		}
		if anyAnim {
			gtx.Execute(op.InvalidateCmd{})
		}
	} else {
		r.dragAnimLast = gtx.Now
	}

	u.handleRouteDrag(gtx)
	shadowed := detectShadowedRules(r.rules)
	const settleDur = 140 * time.Millisecond
	el := gtx.Now.Sub(r.dragSettleAt)
	if r.dragSettling && (el >= settleDur || el < 0 || r.dragSettleAt.IsZero()) {
		r.dragSettling = false
		r.dragSettleID = ""
	}

	// Deferred mutations so we never mutate r.rules mid-iteration.
	delIdx := -1
	moveFrom, moveTo := -1, -1
	liftedID := r.dragRowID
	if r.dragSettling {
		liftedID = r.dragSettleID
	}
	draggedIdx := -1

	rowPageTop := func(idx int) int {
		return listTop + (idx-r.rulesList.Position.First)*rowH - r.rulesList.Position.Offset
	}

	listClip := clip.Rect(listRect).Push(gtx.Ops)
	if len(r.rules) == 0 {
		// Self-explanatory empty guide instead of a giant blank void.
		guidePad := gtx.Dp(14)
		guideW := min(innerW, gtx.Dp(680))
		guideY := listTop + min(gtx.Dp(24), max(gtx.Dp(6), (listH-gtx.Dp(96))/3))
		guideBox := image.Rect(padH, guideY, padH+innerW, min(listRect.Max.Y-gtx.Dp(4), guideY+gtx.Dp(96)))
		if guideBox.Dy() >= gtx.Dp(44) {
			drawBorderedRRect(gtx.Ops, guideBox, gtx.Dp(ToolRadius), hairline, u.pal.Line, u.pal.Deep)
			txW := max(80, min(guideW, guideBox.Dx()-2*guidePad))
			t1o := op.Offset(image.Pt(guideBox.Min.X+guidePad, guideBox.Min.Y+gtx.Dp(12))).Push(gtx.Ops)
			t1g := gtx
			t1g.Constraints = layout.Constraints{Max: image.Pt(txW, gtx.Dp(38))}
			d1 := layoutStyledText(t1g, u.shaper, pmStyleCaption, u.pal.Text, text.Start, 2, u.t("routes.emptyGuideTitle"))
			t1o.Pop()
			if guideBox.Min.Y+gtx.Dp(18)+d1.Size.Y+gtx.Dp(16) <= guideBox.Max.Y {
				t2o := op.Offset(image.Pt(guideBox.Min.X+guidePad, guideBox.Min.Y+gtx.Dp(18)+d1.Size.Y)).Push(gtx.Ops)
				t2g := gtx
				t2g.Constraints = layout.Constraints{Max: image.Pt(txW, max(16, guideBox.Max.Y-(guideBox.Min.Y+gtx.Dp(22)+d1.Size.Y)))}
				layoutStyledText(t2g, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 2, u.t("routes.emptyGuideExample"))
				t2o.Pop()
			}
		}
	}
	// Paint the empty slot behind all neighbors, regardless of slide direction.
	if liftedID != "" {
		draggedIdx = slices.IndexFunc(r.rules, func(row *routeRowDraft) bool { return row.id == liftedID })
		if draggedIdx >= 0 {
			slotBox := image.Rect(gtx.Dp(2), gtx.Dp(4), innerW-gtx.Dp(2), rowH-gtx.Dp(4)).Add(image.Pt(padH, rowPageTop(draggedIdx)))
			fillRRect(gtx.Ops, slotBox, gtx.Dp(ToolRadius), theme.WithAlpha(u.pal.Accent, 0.08))
			drawRRectStroke(gtx.Ops, slotBox.Inset(1), gtx.Dp(ToolRadius), float32(max(1, gtx.Dp(1))), theme.WithAlpha(u.pal.Accent, 0.45))
		}
	}
	lo := op.Offset(listRect.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(listRect.Size())
	r.rulesList.Layout(lg, len(r.rules), func(gtx layout.Context, i int) layout.Dimensions {
		if i < 0 || i >= len(r.rules) {
			return layout.Dimensions{}
		}
		row := r.rules[i]
		if row.enableBtn.Clicked(gtx) {
			row.enabled = !row.enabled
			r.rulesDirty = true
			gtx.Execute(op.InvalidateCmd{})
		}
		if row.matchBtn.Clicked(gtx) {
			if r.openMatchRowID == row.id {
				u.closeRoutesDropdowns()
			} else {
				u.closeRoutesDropdowns()
				r.openMatchRowID = row.id
				r.openMatchAnchorY = clampInt(rowPageTop(i)+gtx.Dp(42), listTop, listTop+listH)
			}
		}
		if row.targetBtn.Clicked(gtx) {
			if r.openTargetRowID == row.id {
				u.closeRoutesDropdowns()
			} else {
				u.closeRoutesDropdowns()
				r.openTargetRowID = row.id
				r.openTargetAnchorY = clampInt(rowPageTop(i)+gtx.Dp(42), listTop, listTop+listH)
			}
		}
		if row.upBtn.Clicked(gtx) && i > 0 {
			moveFrom, moveTo = i, i-1
		}
		if row.downBtn.Clicked(gtx) && i+1 < len(r.rules) {
			moveFrom, moveTo = i, i+1
		}
		if row.delBtn.Clicked(gtx) {
			delIdx = i
		}

		if i == draggedIdx {
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		}

		// Apply smooth vertical slide offset for displaced neighboring rows.
		slideOff := int(math.Round(float64(r.dragRowAnimY[row.id])))
		if slideOff != 0 {
			defer op.Offset(image.Pt(0, slideOff)).Push(gtx.Ops).Pop()
		}
		u.layoutRouteRuleRow(gtx, row, i, len(r.rules), innerW, rowH, compact, shadowed[i], hairline)
		fillRect(gtx.Ops, image.Rect(0, rowH-hairline, innerW, rowH), u.pal.Line)
		return layout.Dimensions{Size: image.Pt(innerW, rowH)}
	})
	lo.Pop()
	// One stationary hit region keeps the gesture alive across list reorders.
	grips := image.Rect(padH, listTop, padH+gtx.Dp(20), max(listTop, rowPageTop(len(r.rules))))
	if !grips.Empty() {
		area := clip.Rect(grips).Push(gtx.Ops)
		if r.dragRowID != "" {
			pointer.CursorGrabbing.Add(gtx.Ops)
		} else {
			pointer.CursorGrab.Add(gtx.Ops)
		}
		event.Op(gtx.Ops, &r.dragGripTag)
		area.Pop()
	}
	listClip.Pop()

	if draggedIdx >= 0 {
		floatY := r.dragCardY
		liftAlpha := float32(1)
		if r.dragSettling {
			t := easeOutCubic(float32(el) / float32(settleDur))
			floatY = r.dragSettleFromY + (r.dragSettleToY-r.dragSettleFromY)*t
			liftAlpha = 1 - 0.35*t
			gtx.Execute(op.InvalidateCmd{})
		}
		fy := int(math.Round(float64(floatY)))
		cardBox := image.Rect(padH-gtx.Dp(4), fy, padH+innerW+gtx.Dp(4), fy+rowH)
		shadowCol := color.NRGBA{R: 0, G: 0, B: 0, A: uint8(math.Round(96 * float64(liftAlpha)))}
		if u.pal.IsLight {
			shadowCol = color.NRGBA{R: 28, G: 22, B: 16, A: uint8(math.Round(44 * float64(liftAlpha)))}
		}
		fillRRect(gtx.Ops, image.Rect(cardBox.Min.X-1, cardBox.Min.Y+gtx.Dp(4), cardBox.Max.X+1, cardBox.Max.Y+gtx.Dp(6)), gtx.Dp(InputRadius)+1, shadowCol)
		drawBorderedRRect(gtx.Ops, cardBox, gtx.Dp(InputRadius), max(hairline, gtx.Dp(1)), u.pal.AccentEdge, u.pal.Raised)
		fo := op.Offset(image.Pt(padH, fy)).Push(gtx.Ops)
		u.layoutRouteRuleRow(gtx, r.rules[draggedIdx], draggedIdx, len(r.rules), innerW, rowH, compact, shadowed[draggedIdx], hairline)
		fo.Pop()
	}

	// Apply deferred delete / reorder safely after list layout.
	if delIdx >= 0 && delIdx < len(r.rules) {
		if r.openMatchRowID == r.rules[delIdx].id || r.openTargetRowID == r.rules[delIdx].id {
			u.closeRoutesDropdowns()
		}
		r.rules = append(r.rules[:delIdx], r.rules[delIdx+1:]...)
		r.rulesDirty = true
	} else if moveFrom >= 0 && moveTo >= 0 {
		if u.MoveRouteRule(moveFrom, moveTo) {
			r.rulesDirty = true
		}
	}

	// Single final "Remaining" catch-all row with Via VPN / Specific Server / Direct / Block switcher + Profile Settings jump.
	lockY := listTop + listH + gtx.Dp(4)
	if r.dropdownDismissBtn.Clicked(gtx) && (r.openCatchAllMenu || u.openDropdownID == "routes-catchall") {
		u.closeRoutesDropdowns()
	}
	if r.catchAllBtn.Clicked(gtx) {
		if r.openCatchAllMenu || u.openDropdownID == "routes-catchall" {
			u.closeRoutesDropdowns()
		} else {
			u.closeRoutesDropdowns()
			u.toggleDropdown("routes-catchall", gtx.Now)
			r.openCatchAllMenu = true
		}
	}
	catchAllAnchor := u.layoutRoutesCatchAllRow(gtx, padH, lockY, innerW, compact, balanceMode, srvNames, hairline)
	if r.openCatchAllMenu || u.openDropdownID == "routes-catchall" {
		if u.openDropdownID != "routes-catchall" {
			u.openDropdownID = "routes-catchall"
			u.dropdownOpenedAt = gtx.Now
		}
		r.openCatchAllMenu = true
		curAct := normalizeProfileDefaultAction(r.defaultRouteAction)
		items := []pmDropdownItem{
			{
				Label:    u.catchAllActionLabel("", "", balanceMode, srvNames),
				Selected: curAct == "",
				OnSelect: func() {
					r.defaultRouteAction = ""
					r.defaultRouteServerID = ""
					r.defaultRouteServerName = ""
					r.rulesDirty = true
					r.openCatchAllMenu = false
					if strings.TrimSpace(r.testEd.Text()) != "" {
						u.runRouteDryRunTest(snap, balanceMode)
					}
				},
			},
			{
				Label:    u.t("routes.catchAllDirect"),
				Selected: curAct == profiles.RouteActionDirect,
				OnSelect: func() {
					r.defaultRouteAction = profiles.RouteActionDirect
					r.defaultRouteServerID = ""
					r.defaultRouteServerName = ""
					r.rulesDirty = true
					r.openCatchAllMenu = false
					if strings.TrimSpace(r.testEd.Text()) != "" {
						u.runRouteDryRunTest(snap, balanceMode)
					}
				},
			},
			{
				Label:    u.t("routes.catchAllBlock"),
				Selected: curAct == profiles.RouteActionBlock,
				OnSelect: func() {
					r.defaultRouteAction = profiles.RouteActionBlock
					r.defaultRouteServerID = ""
					r.defaultRouteServerName = ""
					r.rulesDirty = true
					r.openCatchAllMenu = false
					if strings.TrimSpace(r.testEd.Text()) != "" {
						u.runRouteDryRunTest(snap, balanceMode)
					}
				},
			},
		}
		for _, srv := range u.currentProfileServers(snap) {
			s := srv
			isSel := curAct == profiles.RouteActionServer &&
				((r.defaultRouteServerID != "" && r.defaultRouteServerID == s.ID) ||
					(r.defaultRouteServerName != "" && strings.EqualFold(r.defaultRouteServerName, s.Name)))
			items = append(items, pmDropdownItem{
				Label:    u.tf("routes.catchAllServer", s.Name),
				Selected: isSel,
				OnSelect: func() {
					r.defaultRouteAction = profiles.RouteActionServer
					r.defaultRouteServerID = s.ID
					r.defaultRouteServerName = s.Name
					r.rulesDirty = true
					r.openCatchAllMenu = false
					if strings.TrimSpace(r.testEd.Text()) != "" {
						u.runRouteDryRunTest(snap, balanceMode)
					}
				},
			})
		}
		u.registerDropdownOverlay("routes-catchall", catchAllAnchor.Add(bodyOrigin), true, catchAllAnchor.Dx(), items)
	}

	// Bottom note or save error inside rules card (with clickable Reload on conflict).
	noteY := cardTop + rulesCardH - noteH
	if r.rulesDraftErr != "" {
		relW := 0
		if r.rulesConflict {
			relLbl := u.t("common.reload")
			relW = max(gtx.Dp(82), measureSecondaryButtonWidth(gtx, u.shaper, "refresh", relLbl))
			ro := op.Offset(image.Pt(padH+innerW-relW, noteY-gtx.Dp(4))).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(relW, gtx.Dp(24)))
			drawSecondaryGradButton(rg, u.shaper, u.pal, &r.reloadRoutesBtn, "refresh", relLbl, true, false)
			ro.Pop()
			relW += gtx.Dp(10)
		}
		eo := op.Offset(image.Pt(padH, noteY)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-relW), gtx.Dp(20))}
		layoutStyledText(eg, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 1, r.rulesDraftErr)
		eo.Pop()
	} else {
		no := op.Offset(image.Pt(padH, noteY)).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(20))}
		layoutStyledText(ng, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, u.t("routes.domainNote"))
		no.Pop()
	}

	// Route Test card ("Проверка маршрута") — evaluates UNSAVED draft + Bypass VPN + RuleSets!
	ty := cardTop + rulesCardH + gtx.Dp(PanelGap)
	drawPanelCard(gtx, u.pal, image.Rect(0, ty, w, ty+testCardH))
	hto := op.Offset(image.Pt(padH, ty+gtx.Dp(12))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Text, text.Start, 1, u.t("routes.testTitle"))
	hto.Pop()

	teY := ty + gtx.Dp(42)
	teH := gtx.Dp(38)
	tBtnLbl := u.t("routes.testBtn")
	tbw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, tBtnLbl).Size.X + gtx.Dp(28)
	teW := min(gtx.Dp(320), max(gtx.Dp(120), innerW-tbw-gtx.Dp(12)))
	if !compact {
		teW = min(gtx.Dp(320), innerW/2)
	}
	drawBorderedRRect(gtx.Ops, image.Rect(padH, teY, padH+teW, teY+teH), gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
	teo := op.Offset(image.Pt(padH+gtx.Dp(12), teY+gtx.Dp(9))).Push(gtx.Ops)
	teg := gtx
	teg.Constraints = layout.Exact(image.Pt(max(40, teW-gtx.Dp(24)), teH-gtx.Dp(14)))
	ted := theme.StyledEditor(u.mtheme, u.pal, &r.testEd, "example.ru / bypass.example")
	ted.Font = theme.MonoRegular
	ted.TextSize = 13
	ted.Color = u.pal.Text
	ted.HintColor = u.pal.Axis
	ted.Layout(teg)
	teo.Pop()

	tbo := op.Offset(image.Pt(padH+teW+gtx.Dp(10), teY)).Push(gtx.Ops)
	tbg := gtx
	tbg.Constraints = layout.Exact(image.Pt(tbw, teH))
	drawSecondaryGradButton(tbg, u.shaper, u.pal, &r.testBtn, "", tBtnLbl, true, false)
	tbo.Pop()

	if r.testResult != "" {
		if compact {
			ro := op.Offset(image.Pt(padH, teY+teH+gtx.Dp(6))).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(22))}
			layoutStyledText(rg, u.shaper, pmStyleMonoSmall, u.pal.Accent, text.Start, 1, r.testResult)
			ro.Pop()
		} else {
			rx := padH + teW + tbw + gtx.Dp(22)
			if rx < w-padH-gtx.Dp(60) {
				ro := op.Offset(image.Pt(rx, teY+gtx.Dp(9))).Push(gtx.Ops)
				rg := gtx
				rg.Constraints = layout.Constraints{Max: image.Pt(w-padH-rx, teH)}
				layoutStyledText(rg, u.shaper, pmStyleMono, u.pal.Accent, text.Start, 1, r.testResult)
				ro.Pop()
			}
		}
	}

	// Bottom-right Cancel / Save buttons.
	by := ty + testCardH + bottomGap
	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	sw := max(gtx.Dp(116), measureStyledText(gtx, u.shaper, pmStyleButton, 1, saveLbl).Size.X+gtx.Dp(28))
	cw := max(gtx.Dp(96), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, cancelLbl).Size.X+gtx.Dp(24))

	svo := op.Offset(image.Pt(w-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, bh))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, &r.saveRulesBtn, "", saveLbl, true, u.pal.Bg)
	svo.Pop()

	cno := op.Offset(image.Pt(w-sw-cw-gtx.Dp(10), by)).Push(gtx.Ops)
	cng := gtx
	cng.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cng, u.shaper, u.pal, &r.cancelRules, "", cancelLbl, true, false)
	cno.Pop()

	// Floating searchable Match Type / Target / Catch-All dropdown popovers (rendered on top!).
	u.layoutRoutesDropdownPopovers(gtx, snap, balanceMode, srvNames, w, h, padH, hairline)
}

func (u *UI) layoutQuickZonesBar(gtx layout.Context, x, y, availW int, zones []string, snap core.Snapshot, hairline int) {
	r := &u.routesPage
	if availW < gtx.Dp(80) || len(zones) == 0 {
		return
	}
	lbl := u.t("routes.quickZones")
	lw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, lbl).Size.X + gtx.Dp(8)
	lo := op.Offset(image.Pt(x, y+gtx.Dp(5))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, lbl)
	lo.Pop()

	barX := x + lw
	barW := max(40, availW-lw)
	barH := gtx.Dp(26)
	cl := clip.Rect(image.Rect(barX, y, barX+barW, y+barH)).Push(gtx.Ops)
	bo := op.Offset(image.Pt(barX, y)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(barW, barH))
	r.quickZoneList.Layout(bg, len(zones), func(gtx layout.Context, i int) layout.Dimensions {
		z := zones[i]
		btn := ensureClickMap(r.quickZoneClicks, z)
		if btn.Clicked(gtx) {
			u.addQuickZoneRule(gtx.Now, z, snap)
		}
		pillLbl := "+" + z
		pw := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, pillLbl).Size.X + gtx.Dp(14)
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(pw, barH))
		btn.Layout(pg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			bgCol := u.pal.Deep
			borderCol := u.pal.Strong
			if btn.Hovered() {
				bgCol = u.pal.Hover
				borderCol = u.pal.Edge
			}
			drawBorderedRRect(gtx.Ops, image.Rect(0, 0, pw, barH), gtx.Dp(8), hairline, borderCol, bgCol)
			to := op.Offset(image.Pt(gtx.Dp(7), (barH-gtx.Dp(16))/2)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, u.pal.Text, text.Start, 1, pillLbl)
			to.Pop()
			return layout.Dimensions{Size: image.Pt(pw, barH)}
		})
		return layout.Dimensions{Size: image.Pt(pw+gtx.Dp(5), barH)}
	})
	bo.Pop()
	cl.Pop()
}

func (u *UI) layoutRouteRuleRow(
	gtx layout.Context,
	row *routeRowDraft,
	idx, total, innerW, rowH int,
	compact bool,
	shadowedBy int,
	hairline int,
) {
	inH := gtx.Dp(36)
	toolSz := gtx.Dp(ToolSize)
	priTxt := fmt.Sprintf("#%d", idx+1)
	priCol := u.pal.Muted
	if !row.enabled {
		priCol = u.pal.Disabled
	}

	if compact {
		// Two-line compact layout so 100 rules at 440x680 stay completely readable & editable!
		y1 := gtx.Dp(6)
		x := 0
		goff := op.Offset(image.Pt(x, y1+gtx.Dp(10))).Push(gtx.Ops)
		drawPMIcon(gtx, "grip", unit.Dp(14), u.pal.Muted)
		goff.Pop()
		x += gtx.Dp(18)

		// Priority badge.
		po := op.Offset(image.Pt(x, y1+gtx.Dp(9))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, priCol, text.Start, 1, priTxt)
		po.Pop()
		x += gtx.Dp(30)

		// Match Type dropdown.
		typeW := min(gtx.Dp(116), innerW/3)
		mo := op.Offset(image.Pt(x, y1)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(typeW, inH))
		drawSelectDropdown(mg, u.shaper, u.pal, &row.matchBtn, u.matchTypeLabel(row.matchType), true)
		mo.Pop()
		x += typeW + gtx.Dp(6)

		// Value input.
		valW := max(70, innerW-x)
		borderCol := u.pal.Strong
		if shadowedBy > 0 {
			borderCol = u.pal.Warn
		}
		drawBorderedRRect(gtx.Ops, image.Rect(x, y1, x+valW, y1+inH), gtx.Dp(ToolRadius), hairline, borderCol, u.pal.Deep)
		vo := op.Offset(image.Pt(x+gtx.Dp(8), y1+gtx.Dp(8))).Push(gtx.Ops)
		vg := gtx
		vg.Constraints = layout.Exact(image.Pt(max(30, valW-gtx.Dp(16)), inH-gtx.Dp(14)))
		valHint := ".ru / *.example.com"
		if normalizeMatchType(row.matchType) == profiles.RouteMatchApp {
			valHint = u.t("routes.appValueHint")
		}
		ed := theme.StyledEditor(u.mtheme, u.pal, &row.valueEd, valHint)
		ed.Font = theme.MonoRegular
		ed.TextSize = 12
		ed.Color = u.pal.Text
		if !row.enabled {
			ed.Color = u.pal.Muted
		}
		ed.HintColor = u.pal.Axis
		ed.Layout(vg)
		vo.Pop()

		// Line 2: Enable checkbox + optional Shadow badge + Target dropdown + Up/Down/Delete.
		y2 := y1 + inH + gtx.Dp(6)
		x2 := gtx.Dp(4)
		eo := op.Offset(image.Pt(x2, y2+gtx.Dp(4))).Push(gtx.Ops)
		drawPMCheckbox(gtx, u.shaper, u.pal, &row.enableBtn, row.enabled, "")
		eo.Pop()
		x2 += gtx.Dp(26)

		if shadowedBy > 0 {
			shTxt := fmt.Sprintf("⚠ #%d", shadowedBy)
			shW := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, shTxt).Size.X + gtx.Dp(6)
			so := op.Offset(image.Pt(x2, y2+(inH-gtx.Dp(16))/2)).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Constraints{Max: image.Pt(shW, gtx.Dp(20))}
			layoutStyledText(sg, u.shaper, pmStyleSmall, u.pal.Warn, text.Start, 1, shTxt)
			so.Pop()
			x2 += shW + gtx.Dp(4)
		}

		btnGroupW := 3*toolSz + gtx.Dp(8)
		outW := max(80, innerW-x2-btnGroupW-gtx.Dp(8))
		oo := op.Offset(image.Pt(x2, y2)).Push(gtx.Ops)
		og := gtx
		og.Constraints = layout.Exact(image.Pt(outW, inH))
		drawSelectDropdown(og, u.shaper, u.pal, &row.targetBtn, u.ruleTargetLabel(row), true)
		oo.Pop()

		rx := innerW - toolSz
		do := op.Offset(image.Pt(rx, y2+gtx.Dp(2))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &row.delBtn, "delete", u.t("common.delete"), false)
		do.Pop()
		rx -= toolSz + gtx.Dp(4)
		dno := op.Offset(image.Pt(rx, y2+gtx.Dp(2))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &row.downBtn, "rx", u.t("routes.moveDown"), false)
		dno.Pop()
		rx -= toolSz + gtx.Dp(4)
		upo := op.Offset(image.Pt(rx, y2+gtx.Dp(2))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &row.upBtn, "tx", u.t("routes.moveUp"), false)
		upo.Pop()
		return
	}

	// Wide / Medium single-line layout.
	ry := (rowH - inH) / 2
	x := 0
	goff := op.Offset(image.Pt(x, (rowH-gtx.Dp(16))/2)).Push(gtx.Ops)
	drawPMIcon(gtx, "grip", unit.Dp(16), u.pal.Muted)
	goff.Pop()
	x += gtx.Dp(20)

	// Priority badge (#1..#100).
	po := op.Offset(image.Pt(x, (rowH-gtx.Dp(18))/2)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, priCol, text.Start, 1, priTxt)
	po.Pop()
	x += gtx.Dp(32)

	// Enabled checkbox (preserves Enabled=false and lets user toggle without losing rule).
	eo := op.Offset(image.Pt(x, (rowH-gtx.Dp(24))/2)).Push(gtx.Ops)
	drawPMCheckbox(gtx, u.shaper, u.pal, &row.enableBtn, row.enabled, "")
	eo.Pop()
	x += gtx.Dp(26)

	typeW := min(gtx.Dp(176), max(gtx.Dp(126), innerW/5))
	outW := min(gtx.Dp(182), max(gtx.Dp(126), innerW/5))
	rightBtnsW := 3*toolSz + gtx.Dp(10)
	shLbl := ""
	shadowW := 0
	if shadowedBy > 0 {
		shLbl = u.tf("routes.shadowedBy", shadowedBy)
		shadowW = measureStyledText(gtx, u.shaper, pmStyleSmall, 1, shLbl).Size.X + gtx.Dp(10)
	}
	valW := max(80, innerW-x-typeW-outW-rightBtnsW-shadowW-gtx.Dp(48))

	mo := op.Offset(image.Pt(x, ry)).Push(gtx.Ops)
	mg := gtx
	mg.Constraints = layout.Exact(image.Pt(typeW, inH))
	drawSelectDropdown(mg, u.shaper, u.pal, &row.matchBtn, u.matchTypeLabel(row.matchType), true)
	mo.Pop()
	x += typeW + gtx.Dp(8)

	borderCol := u.pal.Strong
	if shadowedBy > 0 {
		borderCol = u.pal.Warn
	}
	drawBorderedRRect(gtx.Ops, image.Rect(x, ry, x+valW, ry+inH), gtx.Dp(ToolRadius), hairline, borderCol, u.pal.Deep)
	vo := op.Offset(image.Pt(x+gtx.Dp(10), ry+gtx.Dp(8))).Push(gtx.Ops)
	vg := gtx
	vg.Constraints = layout.Exact(image.Pt(max(40, valW-gtx.Dp(20)), inH-gtx.Dp(14)))
	valHintWide := ".ru / *.twitch.tv / ip:..."
	if normalizeMatchType(row.matchType) == profiles.RouteMatchApp {
		valHintWide = u.t("routes.appValueHint")
	}
	ed := theme.StyledEditor(u.mtheme, u.pal, &row.valueEd, valHintWide)
	ed.Font = theme.MonoRegular
	ed.TextSize = 13
	ed.Color = u.pal.Text
	if !row.enabled {
		ed.Color = u.pal.Muted
	}
	ed.HintColor = u.pal.Axis
	ed.Layout(vg)
	vo.Pop()
	x += valW + gtx.Dp(8)

	if shadowedBy > 0 {
		so := op.Offset(image.Pt(x, (rowH-gtx.Dp(16))/2)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Constraints{Max: image.Pt(shadowW, gtx.Dp(20))}
		layoutStyledText(sg, u.shaper, pmStyleSmall, u.pal.Warn, text.Start, 1, shLbl)
		so.Pop()
		x += shadowW
	}

	aro := op.Offset(image.Pt(x, ry+gtx.Dp(10))).Push(gtx.Ops)
	drawPMIcon(gtx, "right", unit.Dp(16), u.pal.Muted)
	aro.Pop()
	x += gtx.Dp(22)

	oo := op.Offset(image.Pt(x, ry)).Push(gtx.Ops)
	og := gtx
	og.Constraints = layout.Exact(image.Pt(outW, inH))
	drawSelectDropdown(og, u.shaper, u.pal, &row.targetBtn, u.ruleTargetLabel(row), true)
	oo.Pop()

	// Accessible Up / Down / Delete tool buttons on the right.
	rx := innerW - toolSz
	do := op.Offset(image.Pt(rx, ry+gtx.Dp(2))).Push(gtx.Ops)
	drawToolIconButton(gtx, u.pal, &row.delBtn, "delete", u.t("common.delete"), false)
	do.Pop()
	rx -= toolSz + gtx.Dp(4)
	if idx+1 < total {
		dno := op.Offset(image.Pt(rx, ry+gtx.Dp(2))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &row.downBtn, "rx", u.t("routes.moveDown"), false)
		dno.Pop()
	}
	rx -= toolSz + gtx.Dp(4)
	if idx > 0 {
		upo := op.Offset(image.Pt(rx, ry+gtx.Dp(2))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &row.upBtn, "tx", u.t("routes.moveUp"), false)
		upo.Pop()
	}
}

func (u *UI) catchAllActionLabel(defaultAction, defaultSrvName, balanceMode string, srvNames []string) string {
	switch normalizeProfileDefaultAction(defaultAction) {
	case profiles.RouteActionDirect:
		return u.t("routes.catchAllDirect")
	case profiles.RouteActionBlock:
		return u.t("routes.catchAllBlock")
	case profiles.RouteActionServer:
		if name := strings.TrimSpace(defaultSrvName); name != "" {
			return u.tf("routes.catchAllServer", name)
		}
		if len(srvNames) > 0 {
			return u.tf("routes.catchAllServer", srvNames[0])
		}
		return u.t("routes.proxyDefault")
	default:
		switch strings.ToLower(strings.TrimSpace(balanceMode)) {
		case "site":
			return u.t("routes.catchAllSite")
		case "random":
			return u.t("routes.catchAllRandom")
		default:
			return u.t("routes.catchAllSingle")
		}
	}
}

func (u *UI) layoutRoutesCatchAllRow(
	gtx layout.Context,
	padH, lockY, innerW int,
	compact bool,
	balanceMode string,
	srvNames []string,
	hairline int,
) image.Rectangle {
	inH := gtx.Dp(36)
	fallbackLbl := u.catchAllActionLabel(u.routesPage.defaultRouteAction, u.routesPage.defaultRouteServerName, balanceMode, srvNames)

	// Subtle top separator above the catch-all footer row.
	fillRect(gtx.Ops, image.Rect(padH, lockY-gtx.Dp(4), padH+innerW, lockY-gtx.Dp(4)+hairline), u.pal.Line)

	lo := op.Offset(image.Pt(padH, lockY+gtx.Dp(11))).Push(gtx.Ops)
	drawPMIcon(gtx, "lock", unit.Dp(15), u.pal.Muted)
	lo.Pop()

	lx := padH + gtx.Dp(22)
	if compact {
		lbl := u.t("routes.catchAllShort")
		lw := measureStyledText(gtx, u.shaper, pmStyleTable, 1, lbl).Size.X
		if lw > innerW/2-gtx.Dp(16) {
			lw = innerW/2 - gtx.Dp(16)
		}
		lo2 := op.Offset(image.Pt(lx, lockY+gtx.Dp(10))).Push(gtx.Ops)
		lg2 := gtx
		lg2.Constraints = layout.Constraints{Max: image.Pt(max(40, lw), inH)}
		layoutStyledText(lg2, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, lbl)
		lo2.Pop()

		ox := lx + lw + gtx.Dp(10)
		tw := max(96, padH+innerW-ox)
		btnRect := image.Rect(ox, lockY+gtx.Dp(2), ox+tw, lockY+gtx.Dp(2)+inH)
		oBtn := op.Offset(btnRect.Min).Push(gtx.Ops)
		og := gtx
		og.Constraints = layout.Exact(btnRect.Size())
		drawSelectDropdown(og, u.shaper, u.pal, &u.routesPage.catchAllBtn, fallbackLbl, true)
		oBtn.Pop()
		return btnRect
	}

	lbl := u.t("routes.catchAllLabel")
	lblW := measureStyledText(gtx, u.shaper, pmStyleTable, 1, lbl).Size.X
	minDropW := max(gtx.Dp(220), measureSelectDropdownWidth(gtx, u.shaper, fallbackLbl))
	maxLblW := max(gtx.Dp(140), innerW-gtx.Dp(22)-minDropW-gtx.Dp(16))
	if lblW > maxLblW {
		lbl = u.t("routes.catchAllShort")
		lblW = min(maxLblW, measureStyledText(gtx, u.shaper, pmStyleTable, 1, lbl).Size.X)
	}
	lo2 := op.Offset(image.Pt(lx, lockY+gtx.Dp(10))).Push(gtx.Ops)
	lg2 := gtx
	lg2.Constraints = layout.Constraints{Max: image.Pt(max(60, lblW+gtx.Dp(4)), inH)}
	layoutStyledText(lg2, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, lbl)
	lo2.Pop()

	availDropW := max(gtx.Dp(180), padH+innerW-(lx+lblW+gtx.Dp(16)))
	outW := min(availDropW, max(minDropW, gtx.Dp(280)))
	ox := padH + innerW - outW
	btnRect := image.Rect(ox, lockY+gtx.Dp(2), ox+outW, lockY+gtx.Dp(2)+inH)
	oBtn := op.Offset(btnRect.Min).Push(gtx.Ops)
	og := gtx
	og.Constraints = layout.Exact(btnRect.Size())
	drawSelectDropdown(og, u.shaper, u.pal, &u.routesPage.catchAllBtn, fallbackLbl, true)
	oBtn.Pop()
	return btnRect
}

func (u *UI) layoutRoutesDropdownPopovers(gtx layout.Context, snap core.Snapshot, balanceMode string, srvNames []string, w, h, padH, hairline int) {
	r := &u.routesPage
	if r.openMatchRowID == "" && r.openTargetRowID == "" {
		return
	}

	// Backdrop dismiss catcher: clicking anywhere outside the open popover closes it immediately (LMB or RMB).
	if drawPopupDismissBackdrop(gtx, image.Rect(0, 0, w, h), &u.routesDismissTag, func() {
		u.closeRoutesDropdowns()
	}) || r.dropdownDismissBtn.Clicked(gtx) {
		u.closeRoutesDropdowns()
		return
	}

	// blockPopoverPassThrough registers a pointer barrier on rect so clicking empty
	// padding inside an open popover never falls through to the backdrop or rows behind.
	blockPopoverPassThrough := func(rect image.Rectangle) {
		st := clip.Rect(rect).Push(gtx.Ops)
		event.Op(gtx.Ops, &r.popoverBarrierTag)
		st.Pop()
		for {
			if _, ok := gtx.Event(pointer.Filter{
				Target: &r.popoverBarrierTag,
				Kinds:  pointer.Press | pointer.Release | pointer.Move,
			}); !ok {
				break
			}
		}
	}

	var activeRow *routeRowDraft
	for _, row := range r.rules {
		if row.id == r.openMatchRowID || row.id == r.openTargetRowID {
			activeRow = row
			break
		}
	}
	if activeRow == nil {
		u.closeRoutesDropdowns()
		return
	}

	// Match Type popover.
	if r.openMatchRowID != "" {
		itemH := gtx.Dp(34)
		mw := gtx.Dp(200)
		for _, mt := range allRouteMatchTypes {
			lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, u.matchTypeLabel(mt))
			if need := lm.Size.X + gtx.Dp(54); need > mw {
				mw = need
			}
		}
		mw = min(mw, max(gtx.Dp(160), w-2*padH))
		mh := len(allRouteMatchTypes)*itemH + gtx.Dp(12)
		mx := clampInt(padH+gtx.Dp(48), gtx.Dp(8), max(gtx.Dp(8), w-mw-gtx.Dp(8)))
		my := clampInt(r.openMatchAnchorY, gtx.Dp(16), max(gtx.Dp(16), h-mh-gtx.Dp(8)))
		rect := image.Rect(mx, my, mx+mw, my+mh)
		drawBorderedRRect(gtx.Ops, rect, gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Panel)
		blockPopoverPassThrough(rect)

		curMT := normalizeMatchType(activeRow.matchType)
		for i, mt := range allRouteMatchTypes {
			btn := &r.matchOptionClicks[i]
			if btn.Clicked(gtx) {
				activeRow.matchType = mt
				r.rulesDirty = true
				u.closeRoutesDropdowns()
				return
			}
			iy := rect.Min.Y + gtx.Dp(6) + i*itemH
			ioff := op.Offset(image.Pt(rect.Min.X+gtx.Dp(6), iy)).Push(gtx.Ops)
			ig := gtx
			ig.Constraints = layout.Exact(image.Pt(mw-gtx.Dp(12), itemH))
			isSel := curMT == mt
			btn.Layout(ig, func(gtx layout.Context) layout.Dimensions {
				semantic.Button.Add(gtx.Ops)
				semantic.SelectedOp(isSel).Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				if isSel {
					fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), itemH), gtx.Dp(8), u.pal.Selected)
				} else if btn.Hovered() {
					fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), itemH), gtx.Dp(8), u.pal.Hover)
				}
				lo := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.matchTypeLabel(mt))
				lo.Pop()
				if isSel {
					co := op.Offset(image.Pt(mw-gtx.Dp(34), gtx.Dp(9))).Push(gtx.Ops)
					drawPMIcon(gtx, "check", unit.Dp(16), u.pal.Accent)
					co.Pop()
				}
				return layout.Dimensions{Size: image.Pt(mw-gtx.Dp(12), itemH)}
			})
			ioff.Pop()
		}
		return
	}

	// Searchable Target/Action popover.
	if r.openTargetRowID != "" {
		opts := u.buildRouteTargetOptions(snap, r.targetSearchEd.Text())
		for len(r.targetOptionClicks) < len(opts) {
			r.targetOptionClicks = append(r.targetOptionClicks, widget.Clickable{})
		}
		mw := min(gtx.Dp(268), max(gtx.Dp(180), w-2*padH))
		searchH := gtx.Dp(34)
		itemH := gtx.Dp(34)
		listMaxH := min(gtx.Dp(210), max(itemH, len(opts)*itemH))
		mh := searchH + listMaxH + gtx.Dp(20)
		mx := clampInt(w-padH-mw-gtx.Dp(24), gtx.Dp(8), max(gtx.Dp(8), w-mw-gtx.Dp(8)))
		my := clampInt(r.openTargetAnchorY, gtx.Dp(16), max(gtx.Dp(16), h-mh-gtx.Dp(8)))
		rect := image.Rect(mx, my, mx+mw, my+mh)
		drawBorderedRRect(gtx.Ops, rect, gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Panel)
		blockPopoverPassThrough(rect)

		// Search field at top of target dropdown.
		sx := rect.Min.X + gtx.Dp(8)
		sy := rect.Min.Y + gtx.Dp(8)
		sw := mw - gtx.Dp(16)
		drawBorderedRRect(gtx.Ops, image.Rect(sx, sy, sx+sw, sy+searchH), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
		eo := op.Offset(image.Pt(sx+gtx.Dp(10), sy+gtx.Dp(7))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, sw-gtx.Dp(20)), searchH-gtx.Dp(12)))
		ed := theme.StyledEditor(u.mtheme, u.pal, &r.targetSearchEd, u.t("routes.searchTarget"))
		ed.Font = theme.SansRegular
		ed.TextSize = 13
		ed.Color = u.pal.Text
		ed.HintColor = u.pal.Axis
		ed.Layout(eg)
		eo.Pop()

		// Scrollable filtered options list.
		lo := op.Offset(image.Pt(rect.Min.X+gtx.Dp(6), sy+searchH+gtx.Dp(6))).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(image.Pt(mw-gtx.Dp(12), listMaxH))
		r.targetOptionList.Layout(lg, len(opts), func(gtx layout.Context, i int) layout.Dimensions {
			opt := opts[i]
			btn := &r.targetOptionClicks[i]
			if btn.Clicked(gtx) {
				activeRow.action = opt.action
				activeRow.serverID = opt.serverID
				activeRow.serverName = opt.serverName
				r.rulesDirty = true
				u.closeRoutesDropdowns()
			}
			isSel := activeRow.action == opt.action && (opt.action != profiles.RouteActionServer || activeRow.serverName == opt.serverName)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(mw-gtx.Dp(12), itemH))
			btn.Layout(og, func(gtx layout.Context) layout.Dimensions {
				semantic.Button.Add(gtx.Ops)
				semantic.SelectedOp(isSel).Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				if isSel {
					fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), itemH), gtx.Dp(8), u.pal.Selected)
				} else if btn.Hovered() {
					fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), itemH), gtx.Dp(8), u.pal.Hover)
				}
				to := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, opt.label)
				to.Pop()
				if isSel {
					co := op.Offset(image.Pt(mw-gtx.Dp(34), gtx.Dp(9))).Push(gtx.Ops)
					drawPMIcon(gtx, "check", unit.Dp(16), u.pal.Accent)
					co.Pop()
				}
				return layout.Dimensions{Size: image.Pt(mw-gtx.Dp(12), itemH)}
			})
			return layout.Dimensions{Size: image.Pt(mw-gtx.Dp(12), itemH)}
		})
		lo.Pop()
	}
}

func (u *UI) currentProfileServers(snap core.Snapshot) []profiles.ServerMeta {
	var prevProfID string
	var prevServerIDCount int
	var prevVer uint64
	for _, p := range u.profiles {
		if p.ID == u.routesPage.profileID {
			prevProfID = p.ID
			prevServerIDCount = len(p.ServerIDs)
			prevVer = p.SecretVer
			break
		}
	}
	all := u.backendListServers()
	if prevProfID != "" && prevServerIDCount == 0 {
		u.RefreshProfiles()
		for _, p := range u.profiles {
			if p.ID == prevProfID && len(p.ServerIDs) > 0 && u.routesPage.rulesLoadedID == prevProfID && u.routesPage.rulesLoadedVer == prevVer {
				u.routesPage.rulesLoadedVer = p.SecretVer
				break
			}
		}
	}
	byID := make(map[string]profiles.ServerMeta, len(all))
	byName := make(map[string]profiles.ServerMeta, len(all))
	for _, s := range all {
		byID[s.ID] = s
		byName[s.Name] = s
	}
	var out []profiles.ServerMeta
	seen := make(map[string]bool)
	for _, p := range u.profiles {
		if p.ID == u.routesPage.profileID {
			for _, sid := range p.ServerIDs {
				if s, ok := byID[sid]; ok && !seen[s.Name] {
					seen[s.Name] = true
					out = append(out, s)
				}
			}
			for _, sn := range p.ServerNames {
				if seen[sn] {
					continue
				}
				seen[sn] = true
				if s, ok := byName[sn]; ok {
					out = append(out, s)
				} else {
					out = append(out, profiles.ServerMeta{Name: sn})
				}
			}
			break
		}
	}
	for _, s := range all {
		if !seen[s.Name] {
			seen[s.Name] = true
			out = append(out, s)
		}
	}
	for _, s := range snap.Servers {
		if !seen[s.Name] {
			seen[s.Name] = true
			out = append(out, profiles.ServerMeta{Name: s.Name})
		}
	}
	return out
}

func (u *UI) buildRouteTargetOptions(snap core.Snapshot, query string) []routeTargetOption {
	q := strings.ToLower(strings.TrimSpace(query))
	all := []routeTargetOption{
		{action: profiles.RouteActionProxy, label: u.t("routes.proxyDefault")},
	}
	for _, s := range u.currentProfileServers(snap) {
		all = append(all, routeTargetOption{
			action:     profiles.RouteActionServer,
			serverID:   s.ID,
			serverName: s.Name,
			label:      s.Name,
		})
	}
	all = append(all,
		routeTargetOption{action: profiles.RouteActionDirect, label: u.t("conn.direct")},
		routeTargetOption{action: profiles.RouteActionBlock, label: u.t("conn.blocked")},
	)
	if q == "" {
		return all
	}
	var filtered []routeTargetOption
	for _, o := range all {
		if strings.Contains(strings.ToLower(o.label), q) {
			filtered = append(filtered, o)
		}
	}
	return filtered
}

func (u *UI) matchTypeLabel(mt string) string {
	switch normalizeMatchType(mt) {
	case profiles.RouteMatchDomainExact:
		return u.t("routes.matchExact")
	case profiles.RouteMatchDomainKeyword:
		return u.t("routes.matchKeyword")
	case profiles.RouteMatchCIDR:
		return u.t("routes.matchCIDR")
	case profiles.RouteMatchRuleSet:
		return u.t("routes.matchRuleSet")
	case profiles.RouteMatchApp:
		return u.t("routes.matchApp")
	default:
		return u.t("routes.matchDomain")
	}
}

func (u *UI) ruleTargetLabel(row *routeRowDraft) string {
	switch row.action {
	case profiles.RouteActionDirect:
		return u.t("conn.direct")
	case profiles.RouteActionBlock:
		return u.t("conn.blocked")
	case profiles.RouteActionProxy:
		return u.t("routes.proxyDefault")
	default:
		if row.serverName != "" {
			return row.serverName
		}
		return u.t("routes.proxyDefault")
	}
}

// ruleSetActionLabel localizes the catch-all action column for a RuleSet.
func (u *UI) ruleSetActionLabel(defaultAction string) string {
	switch defaultAction {
	case profiles.RouteActionProxy:
		return u.t("conn.filterProxied")
	case profiles.RouteActionBlock:
		return u.t("conn.blocked")
	default:
		return u.t("conn.direct")
	}
}

// normalizeRouteCheckHost extracts the bare host/IP when a user pastes a full
// URL (https://youtube.com/watch?v=1) or host:port (youtube.com:443, [::1]:443).
func normalizeRouteCheckHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if parsed, err := url.Parse(s); err == nil && parsed.Hostname() != "" {
			return parsed.Hostname()
		}
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if at := strings.LastIndex(s, "@"); at >= 0 {
		s = s[at+1:]
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		return host
	}
	return strings.Trim(s, "[]")
}

// runRouteDryRunTest evaluates the exact same canonical compiled routing config
// used by runtime sessions, including unsaved personal rules, unsaved catch-all
// action, attached enabled RuleSets, unsaved AppSplit, and Bypass VPN settings.
func (u *UI) runRouteDryRunTest(snap core.Snapshot, balanceMode string) {
	raw := strings.TrimSpace(u.routesPage.testEd.Text())
	if raw == "" {
		u.routesPage.testResult = ""
		return
	}
	rt := core.RouteTarget{Network: "tcp"}
	if strings.HasPrefix(strings.ToLower(raw), "app:") {
		rest := strings.TrimSpace(raw[len("app:"):])
		parts := strings.Fields(rest)
		if len(parts) == 0 {
			u.routesPage.testResult = ""
			return
		}
		rt.App = parts[0]
		if len(parts) > 1 {
			rt.Host = normalizeRouteCheckHost(parts[1])
		}
	} else {
		target := normalizeRouteCheckHost(raw)
		if target == "" {
			u.routesPage.testResult = ""
			return
		}
		rt.Host = target
	}
	cfg := u.buildRoutingConfigFromDraft(snap, balanceMode)
	dec, err := core.EvaluateRoute(cfg, rt)
	if err != nil {
		u.routesPage.testResult = profiles.RedactError(err)
		return
	}
	out := string(dec.Action)
	if srv, ok := dec.Action.TargetServer(); ok {
		out = srv
	} else if dec.Action == core.RouteActionDirect {
		out = u.t("conn.direct")
	} else if dec.Action == core.RouteActionBlock {
		out = u.t("conn.blocked")
	} else {
		out = u.balanceModeLabel(balanceMode)
	}

	matched := strings.TrimSpace(dec.Rule)
	reason := strings.TrimSpace(dec.Reason)
	switch {
	case dec.RuleID == "split-exclude" || dec.RuleID == "split-include":
		matched = u.t("routes.reasonBypassVPN")
	case strings.HasPrefix(dec.RuleID, "rs-"):
		if matched == "" {
			matched = dec.RuleSet
		}
		if dec.RuleSet != "" && reason == "" {
			reason = u.t("routes.reasonRuleSet")
		}
	case strings.HasPrefix(dec.RuleID, "app-split"):
		matched = u.t("routes.reasonAppSplit")
	case matched == "":
		matched = u.t("routes.catchAllType")
		if dec.Action == core.RouteActionDirect {
			reason = u.t("routes.reasonDefaultDirect")
		} else if dec.Action == core.RouteActionProxy {
			reason = u.t("routes.reasonDefaultVPN")
		} else if reason == "" {
			reason = u.t("routes.reasonDefault")
		}
	}
	if dec.RuleSet != "" && !strings.Contains(reason, dec.RuleSet) && !strings.Contains(matched, dec.RuleSet) {
		if reason != "" {
			reason = u.t("routes.reasonRuleSet") + ": " + dec.RuleSet + " · " + reason
		} else {
			reason = u.t("routes.reasonRuleSet") + ": " + dec.RuleSet
		}
	}
	if dec.InsufficientData {
		reason = u.t("routes.insufficientIP")
	} else if u.loc.Lang == LangRU && strings.TrimSpace(dec.ExplanationRU) != "" {
		reason = dec.ExplanationRU
	} else if u.loc.Lang != LangRU && strings.TrimSpace(dec.ExplanationEN) != "" {
		reason = dec.ExplanationEN
	}
	draftStr := fmt.Sprintf("%s → %s", matched, out)
	if reason != "" {
		draftStr = fmt.Sprintf("%s (%s) → %s", matched, reason, out)
	}
	if activeDec, ok := u.backendEvaluateActiveRoute(rt); ok {
		activeOut := string(activeDec.Action)
		if srv, ok := activeDec.Action.TargetServer(); ok {
			activeOut = srv
		} else if activeDec.Action == core.RouteActionDirect {
			activeOut = u.t("conn.direct")
		} else if activeDec.Action == core.RouteActionBlock {
			activeOut = u.t("conn.blocked")
		}
		u.routesPage.testResult = fmt.Sprintf("%s: %s  |  %s: %s", u.t("routes.draftPrefix"), draftStr, u.t("routes.activePrefix"), activeOut)
	} else {
		u.routesPage.testResult = draftStr
	}
}

// buildRoutingConfigFromDraft compiles the unsaved Routes/Apps draft together
// with active RuleSetIDs and global Bypass VPN SplitTunnel settings through the
// SINGLE canonical routingcompile.BuildCoreRoutingConfig — guaranteeing 100%
// parity with LiveBackend runtime routing!
func (u *UI) buildRoutingConfigFromDraft(snap core.Snapshot, balanceMode string) core.RoutingConfig {
	var meta profiles.ProfileMeta
	if p, ok := u.activeRoutesProfile(); ok {
		meta = profileSummaryToMeta(p)
	}
	if strings.TrimSpace(balanceMode) != "" {
		meta.BalanceMode = balanceMode
	}
	if srvs := u.currentProfileServerNames(snap); len(srvs) > 0 {
		meta.ServerNames = srvs
	}
	// Overlay unsaved DefaultRouteAction, DefaultRouteServer, RoutingRules, and AppSplit from UI drafts.
	meta.DefaultRouteAction = normalizeProfileDefaultAction(u.routesPage.defaultRouteAction)
	if meta.DefaultRouteAction == profiles.RouteActionServer {
		meta.DefaultRouteServerID = u.routesPage.defaultRouteServerID
		meta.DefaultRouteServerName = u.routesPage.defaultRouteServerName
	} else {
		meta.DefaultRouteServerID = ""
		meta.DefaultRouteServerName = ""
	}
	draftRules := make([]profiles.RouteRule, 0, len(u.routesPage.rules))
	for idx, row := range u.routesPage.rules {
		rawVal := strings.TrimSpace(row.valueEd.Text())
		if rawVal == "" {
			continue
		}
		mt := normalizeMatchType(row.matchType)
		val := rawVal
		if nmt, nval, err := profiles.NormalizeRouteRuleInput(mt, rawVal); err == nil && nval != "" {
			mt = nmt
			val = nval
		}
		draftRules = append(draftRules, profiles.RouteRule{
			ID:         row.id,
			Enabled:    row.enabled,
			Strict:     row.strict,
			MatchType:  mt,
			Value:      val,
			Action:     row.action,
			ServerID:   row.serverID,
			ServerName: row.serverName,
			Comment:    fmt.Sprintf("#%d", idx+1),
		})
	}
	meta.RoutingRules = draftRules
	if u.routesPage.appsLoadedID == u.routesPage.profileID && u.routesPage.profileID != "" {
		meta.AppSplit = profiles.AppSplitConfig{
			Mode: u.routesPage.appsMode,
			Apps: slices.Clone(u.routesPage.appsSelected),
		}
	}

	splitCfg := settingsToCoreSplitTunnel(u.prefs.SplitTunnel)
	storeSets := u.backendListRuleSets()
	return routingcompile.BuildCoreRoutingConfig(meta, splitCfg, storeSets)
}

// saveRoutesDraft persists the routes draft + catch-all DefaultRouteAction
// losslessly (F02): preserves Enabled (including false), Strict, ServerID,
// ServerName, Comment, MatchType, Action, exact order, allows deleting the last
// rule, normalizes IDN/zone shorthand (.ru/.рф/*.domain/ip:), and checks revision.
func (u *UI) saveRoutesDraft(now time.Time) {
	out := make([]profiles.RouteRule, 0, len(u.routesPage.rules))
	for _, row := range u.routesPage.rules {
		rawVal := strings.TrimSpace(row.valueEd.Text())
		if rawVal == "" {
			continue
		}
		mt := row.matchType
		val := rawVal
		if nmt, nval, err := profiles.NormalizeRouteRuleInput(mt, rawVal); err == nil && nval != "" {
			mt = nmt
			val = nval
			row.matchType = mt
			row.valueEd.SetText(val)
		}
		out = append(out, profiles.RouteRule{
			ID:         row.id,
			Enabled:    row.enabled,
			Strict:     row.strict,
			MatchType:  mt,
			Value:      val,
			Action:     row.action,
			ServerID:   row.serverID,
			ServerName: row.serverName,
			Comment:    row.comment,
		})
	}
	defActToSave := u.routesPage.defaultRouteAction
	if normalizeProfileDefaultAction(defActToSave) == profiles.RouteActionServer {
		if id := strings.TrimSpace(u.routesPage.defaultRouteServerID); id != "" {
			defActToSave = "server:" + id
		} else if name := strings.TrimSpace(u.routesPage.defaultRouteServerName); name != "" {
			defActToSave = "server:" + name
		} else {
			defActToSave = ""
		}
	}
	if err := u.backendSaveProfileRoutingConfig(u.routesPage.profileID, u.routesPage.rulesLoadedVer, out, defActToSave); err != nil {
		if errors.Is(err, profiles.ErrProfileConflict) {
			u.routesPage.rulesConflict = true
			u.routesPage.rulesDraftErr = u.t("profiles.errConflict")
		} else {
			u.routesPage.rulesConflict = false
			u.routesPage.rulesDraftErr = profiles.RedactError(err)
		}
		u.showToast(now, u.routesPage.rulesDraftErr)
		return
	}
	u.routesPage.rulesDraftErr = ""
	u.routesPage.rulesDirty = false
	u.routesPage.rulesConflict = false
	u.RefreshProfiles()
	for _, p := range u.profiles {
		if p.ID == u.routesPage.profileID {
			u.routesPage.rulesLoadedVer = p.SecretVer
			u.routesPage.defaultRouteAction, u.routesPage.defaultRouteServerID, u.routesPage.defaultRouteServerName = extractProfileDefaultRoute(p.DefaultRouteAction, p.DefaultRouteServerID, p.DefaultRouteServerName)
			break
		}
	}
	// Attempt core-confirmed live atomic routing reload if this profile is active (R1).
	rel, rerr := u.backendReloadActiveRouting(u.routesPage.profileID)
	if rerr != nil {
		u.routesPage.routingStatus = core.RoutingStatusPendingApply
		u.showToast(now, u.t("routes.statusPending"))
	} else {
		u.routesPage.routingStatus = rel.Status
		switch rel.Status {
		case core.RoutingStatusActive:
			u.showToast(now, u.t("toast.saved")+" · "+u.t("routes.statusActive"))
		case core.RoutingStatusPendingApply:
			u.showToast(now, u.t("toast.saved")+" · "+u.t("routes.statusPending"))
		default:
			u.showToast(now, u.t("toast.saved"))
		}
	}
}

// layoutRoutesBypassTab renders the global Domains & networks (split tunneling) list.
func (u *UI) layoutRoutesBypassTab(gtx layout.Context) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	r := &u.routesPage
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	st := u.prefs.SplitTunnel
	modes := [3]string{"disabled", "exclude", "include"}
	modeLabels := [3]string{u.t("split.disabled"), u.t("split.exclude"), u.t("split.include")}
	for i := 0; i < 3; i++ {
		if r.bypassModeBtns[i].Clicked(gtx) {
			next := st.Clone()
			next.Mode = modes[i]
			if u.saveBypassSplitTunnel(next) {
				st = u.prefs.SplitTunnel
			}
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	addDom := r.bypassDomAdd.Clicked(gtx)
	for {
		ev, ok := r.bypassDomEd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			addDom = true
		}
	}
	if addDom {
		if raw := strings.TrimSpace(r.bypassDomEd.Text()); raw != "" {
			if d, ok := normalizeDomainEntry(raw); !ok {
				r.bypassErr = u.t("set.invalidDomain")
			} else if splitDomainExists(st.Domains, d) {
				r.bypassErr = u.t("set.duplicate")
			} else {
				next := st.Clone()
				next.Domains = append(next.Domains, d)
				if u.saveBypassSplitTunnel(next) {
					r.bypassDomEd.SetText("")
					st = u.prefs.SplitTunnel
				}
			}
		}
	}
	addCIDR := r.bypassCIDRAdd.Clicked(gtx)
	for {
		ev, ok := r.bypassCIDREd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			addCIDR = true
		}
	}
	if addCIDR {
		if raw := strings.TrimSpace(r.bypassCIDREd.Text()); raw != "" {
			if c, ok := normalizeCIDREntry(raw); !ok {
				r.bypassErr = u.t("set.invalidCIDR")
			} else if splitCIDRExists(st.CIDRs, c) {
				r.bypassErr = u.t("set.duplicate")
			} else {
				next := st.Clone()
				next.CIDRs = append(next.CIDRs, c)
				if u.saveBypassSplitTunnel(next) {
					r.bypassCIDREd.SetText("")
					st = u.prefs.SplitTunnel
				}
			}
		}
	}

	cardH := min(h, gtx.Dp(476))
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	cl := clip.Rect(image.Rect(0, 0, w, cardH)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(w, cardH))
	r.bypassList.Layout(lg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, 1<<20)}
		y := gtx.Dp(20)

		o1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("routes.tabBypass"))
		o1.Pop()
		y += gtx.Dp(38)

		// Mode pills.
		mx := padH
		for i, lbl := range modeLabels {
			mw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl).Size.X + gtx.Dp(24)
			if mx+mw > padH+innerW && mx > padH {
				mx = padH
				y += gtx.Dp(42)
			}
			mo := op.Offset(image.Pt(mx, y)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Exact(image.Pt(mw, gtx.Dp(36)))
			isSel := st.Mode == modes[i] || (st.Mode == "" && i == 0)
			r.bypassModeBtns[i].Layout(mg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if isSel {
					drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, mw, gtx.Dp(36)), gtx.Dp(ToolRadius), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, image.Rect(0, 0, mw, gtx.Dp(36)), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
				}
				col := u.pal.Muted
				if isSel {
					col = u.pal.Accent
				}
				lo := op.Offset(image.Pt(gtx.Dp(12), gtx.Dp(8))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleButtonSec, col, text.Start, 1, lbl)
				lo.Pop()
				return layout.Dimensions{Size: image.Pt(mw, gtx.Dp(36))}
			})
			mo.Pop()
			mx += mw + gtx.Dp(8)
		}
		y += gtx.Dp(44)

		// Clear dynamic explanation right below the mode pills describing what the list does.
		bypassDesc := u.t("split.descDisabled")
		switch st.Mode {
		case "exclude":
			bypassDesc = u.t("split.descExclude")
		case "include":
			bypassDesc = u.t("split.descInclude")
		}
		bdo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		bdg := gtx
		bdg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(54))}
		bdDims := layoutStyledText(bdg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 3, bypassDesc)
		bdo.Pop()
		y += max(gtx.Dp(18), bdDims.Size.Y) + gtx.Dp(12)

		// Domain add row.
		y = u.layoutBypassInputRow(gtx, padH, y, innerW, u.t("split.domains"), &r.bypassDomEd, "example.com / .ru / .рф", &r.bypassDomAdd, st.Domains, &r.bypassDomDel, func(idx int) {
			next := st.Clone()
			next.Domains = slices.Delete(next.Domains, idx, idx+1)
			u.saveBypassSplitTunnel(next)
		})
		y += gtx.Dp(16)

		// CIDR add row.
		y = u.layoutBypassInputRow(gtx, padH, y, innerW, u.t("split.cidrs"), &r.bypassCIDREd, "10.0.0.0/8", &r.bypassCIDRAdd, st.CIDRs, &r.bypassCIDRDel, func(idx int) {
			next := st.Clone()
			next.CIDRs = slices.Delete(next.CIDRs, idx, idx+1)
			u.saveBypassSplitTunnel(next)
		})

		if r.bypassErr != "" {
			eo := op.Offset(image.Pt(padH, y+gtx.Dp(10))).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(40))}
			ed := layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 2, r.bypassErr)
			eo.Pop()
			y += gtx.Dp(10) + ed.Size.Y
		}
		return layout.Dimensions{Size: image.Pt(w, y+gtx.Dp(16))}
	})
	cl.Pop()
}

// saveBypassSplitTunnel persists a Domains tab change and reports any error inline.
func (u *UI) saveBypassSplitTunnel(next settings.SplitTunnelSettings) bool {
	if err := u.backend.SetSplitTunnel(next); err != nil {
		u.routesPage.bypassErr = profiles.RedactError(err)
		return false
	}
	u.routesPage.bypassErr = ""
	u.reloadPrefs()
	return true
}

// splitDomainExists compares canonical split-tunnel domains so legacy raw entries
// cannot produce duplicate normalized values.
func splitDomainExists(items []string, normalized string) bool {
	for _, it := range items {
		if n, ok := normalizeDomainEntry(it); ok && n == normalized {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(it), normalized) {
			return true
		}
	}
	return false
}

func splitCIDRExists(items []string, normalized string) bool {
	for _, it := range items {
		if n, ok := normalizeCIDREntry(it); ok && n == normalized {
			return true
		}
		if strings.TrimSpace(it) == normalized {
			return true
		}
	}
	return false
}

func (u *UI) layoutBypassInputRow(
	gtx layout.Context,
	padH, y, innerW int,
	label string,
	ed *widget.Editor,
	hint string,
	addBtn *widget.Clickable,
	items []string,
	delBtns *[]widget.Clickable,
	onDelete func(int),
) int {
	hairline := max(1, gtx.Dp(1))
	lo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, label)
	lo.Pop()
	y += gtx.Dp(22)

	addLbl := u.t("common.add")
	aw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, addLbl).Size.X + gtx.Dp(28)
	inH := gtx.Dp(38)
	edW := max(120, min(gtx.Dp(420), innerW-aw-gtx.Dp(10)))
	drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+edW, y+inH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(padH+gtx.Dp(12), y+gtx.Dp(9))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, edW-gtx.Dp(24)), inH-gtx.Dp(14)))
	med := theme.StyledEditor(u.mtheme, u.pal, ed, hint)
	med.Font = theme.MonoRegular
	med.TextSize = 13
	med.Color = u.pal.Text
	med.HintColor = u.pal.Axis
	med.Layout(eg)
	eo.Pop()

	ao := op.Offset(image.Pt(padH+edW+gtx.Dp(8), y)).Push(gtx.Ops)
	ag := gtx
	ag.Constraints = layout.Exact(image.Pt(aw, inH))
	drawSecondaryGradButton(ag, u.shaper, u.pal, addBtn, "", addLbl, true, false)
	ao.Pop()
	y += inH + gtx.Dp(10)

	// Wrapped chips of added entries (scrollable via parent list, never silently hidden).
	for len(*delBtns) < len(items) {
		*delBtns = append(*delBtns, widget.Clickable{})
	}
	cx, cy := padH, y
	chipH := gtx.Dp(26)
	rowStep := gtx.Dp(32)
	for i, it := range items {
		if (*delBtns)[i].Clicked(gtx) {
			onDelete(i)
			break
		}
		chipLbl := it + "  ×"
		cw := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, chipLbl).Size.X + gtx.Dp(18)
		if cw > innerW {
			cw = innerW
		}
		if cx > padH && cx+cw > padH+innerW {
			cx = padH
			cy += rowStep
		}
		co := op.Offset(image.Pt(cx, cy)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, chipH))
		drawSecondaryGradButton(cg, u.shaper, u.pal, &(*delBtns)[i], "", chipLbl, true, false)
		co.Pop()
		cx += cw + gtx.Dp(6)
	}
	return cy + rowStep
}

func fetchRemoteRuleSetPreview(ctx context.Context, base profiles.RuleSet, rawURL string, currentText string, mirror string) (*remoteRuleSetPreview, error) {
	uStr := strings.TrimSpace(rawURL)
	curEntries, _ := profiles.ParseRuleSetLines(currentText)
	rs := base.Clone()
	if uStr != "" {
		if _, err := profiles.ValidateRemoteRuleSetURL(uStr); err != nil {
			return nil, err
		}
		if uStr != strings.TrimSpace(base.RemoteURL) {
			rs.RemoteURL = uStr
			rs.RemoteURLs = nil
		}
	}
	if len(rs.EffectiveRemoteURLs()) == 0 {
		return nil, profiles.ErrInvalidRuleSetURL
	}
	rs.Domains = curEntries.Domains
	rs.Suffixes = curEntries.Suffixes
	rs.Keywords = curEntries.Keywords
	rs.CIDRs = curEntries.CIDRs

	client := &http.Client{Timeout: 25 * time.Second}
	prev, err := profiles.PreviewRemoteRuleSetUpdateWithOptions(ctx, rs, profiles.RemoteRuleSetFetchOptions{
		HTTPClient: client,
		Timeout:    25 * time.Second,
		Mirror:     settings.NormalizeRuleSetMirror(mirror),
	})
	if err != nil {
		return nil, err
	}
	return &remoteRuleSetPreview{
		url:           prev.RedactedURL,
		added:         prev.Diff.TotalAdded,
		removed:       prev.Diff.TotalRemoved,
		linesText:     prev.Candidate.FormatLines(),
		entries:       prev.Entries,
		fetchedAt:     prev.FetchedAt,
		sourceVersion: prev.SourceVersion,
		sourceLicense: prev.SourceLicense,
		coverageNote:  prev.Candidate.CoverageNote,
	}, nil
}

func (u *UI) ruleSetMirrorLabel(mirror string) string {
	switch settings.NormalizeRuleSetMirror(mirror) {
	case settings.RuleSetMirrorJSDelivrFastly:
		return u.t("sets.mirrorFastly")
	case settings.RuleSetMirrorJSDelivrCF:
		return u.t("sets.mirrorCF")
	default:
		return u.t("sets.mirrorDirect")
	}
}

func nextRuleSetMirror(cur string) string {
	switch settings.NormalizeRuleSetMirror(cur) {
	case settings.RuleSetMirrorDirect:
		return settings.RuleSetMirrorJSDelivrFastly
	case settings.RuleSetMirrorJSDelivrFastly:
		return settings.RuleSetMirrorJSDelivrCF
	default:
		return settings.RuleSetMirrorDirect
	}
}

// ruleSetStatusForUI returns the synchronized (label, color) for rs against activeMeta
// using the single canonical profiles.RuleSetAttachmentStatus helper (Bug 2 fix!).
func (u *UI) ruleSetStatusForUI(rs profiles.RuleSet, activeMeta profiles.ProfileMeta) (string, string) {
	st := profiles.RuleSetAttachmentStatus(rs, activeMeta)
	switch st {
	case profiles.RuleSetStatusActive:
		return st, u.t("sets.statusActive")
	case profiles.RuleSetStatusAttachedDisabled:
		return st, u.t("sets.statusAttachedOff")
	default:
		return st, u.t("sets.statusNotAttached")
	}
}

// layoutRoutesSetsTab renders reusable Rule Sets with synchronized attachment
// status (Bug 2), 1-click Attach/Detach + Enabled toggle, mirror selector for
// GitHub/jsDelivr remote GeoIP/GeoSite/AntiZapret DB updates, honest coverage
// badges, and .txt/.lst/.json/.srs local import.
func (u *UI) layoutRoutesSetsTab(gtx layout.Context, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	r := &u.routesPage
	compact := bp == bpCompact || w < gtx.Dp(580)
	padH := gtx.Dp(PanelInset)
	if compact {
		padH = gtx.Dp(10)
	}
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	sets := u.backendListRuleSets()
	var activeMeta profiles.ProfileMeta
	if p, ok := u.activeRoutesProfile(); ok {
		activeMeta = profileSummaryToMeta(p)
	}

	// Keep selectedSetBase synced if stored set changed externally.
	if !r.creatingSet && r.selectedSetID != "" {
		for _, rs := range sets {
			if rs.ID == r.selectedSetID {
				r.selectedSetBase.Enabled = rs.Enabled
				r.selectedSetBase.RemoteURLs = slices.Clone(rs.RemoteURLs)
				r.selectedSetBase.LastFetchedAt = rs.LastFetchedAt
				r.selectedSetBase.CoverageNote = rs.CoverageNote
				break
			}
		}
	}

	selectedStatus := profiles.RuleSetAttachmentStatus(r.selectedSetBase, activeMeta)
	selectedAttached := selectedStatus == profiles.RuleSetStatusActive || selectedStatus == profiles.RuleSetStatusAttachedDisabled

	if r.setAttachBtn.Clicked(gtx) && !r.creatingSet && r.selectedSetID != "" && r.profileID != "" {
		nextAttach := !selectedAttached
		if _, updatedRS, err := u.backendAttachRuleSetToProfile(r.profileID, r.selectedSetID, nextAttach); err != nil {
			r.setErr = profiles.RedactError(err)
			u.showToast(gtx.Now, r.setErr)
		} else {
			r.setErr = ""
			u.RefreshProfiles()
			u.loadRuleSetIntoEditor(updatedRS)
			if p, ok := u.activeRoutesProfile(); ok {
				r.rulesLoadedVer = p.SecretVer
				activeMeta = profileSummaryToMeta(p)
				selectedStatus = profiles.RuleSetAttachmentStatus(r.selectedSetBase, activeMeta)
				selectedAttached = selectedStatus == profiles.RuleSetStatusActive || selectedStatus == profiles.RuleSetStatusAttachedDisabled
			}
			if nextAttach {
				u.showToast(gtx.Now, u.tf("sets.attachedToast", updatedRS.Name))
			} else {
				u.showToast(gtx.Now, u.tf("sets.detachedToast", updatedRS.Name))
			}
			sets = u.backendListRuleSets()
		}
	}

	if r.setToggleBtn.Clicked(gtx) && !r.creatingSet && r.selectedSetID != "" {
		nextEnabled := !r.selectedSetBase.Enabled
		if updatedRS, err := u.backendSetRuleSetEnabled(r.selectedSetID, nextEnabled); err != nil {
			r.setErr = profiles.RedactError(err)
			u.showToast(gtx.Now, r.setErr)
		} else {
			r.setErr = ""
			r.selectedSetBase.Enabled = updatedRS.Enabled
			selectedStatus = profiles.RuleSetAttachmentStatus(r.selectedSetBase, activeMeta)
			selectedAttached = selectedStatus == profiles.RuleSetStatusActive || selectedStatus == profiles.RuleSetStatusAttachedDisabled
			sets = u.backendListRuleSets()
		}
	}

	if r.setMirrorBtn.Clicked(gtx) {
		nextMirror := nextRuleSetMirror(u.prefs.RuleSetMirror)
		u.updatePrefs(func(s *settings.Settings) {
			s.RuleSetMirror = nextMirror
		})
	}

	if r.setPasteBtn.Clicked(gtx) {
		gtx.Execute(clipboard.ReadCmd{Tag: &u.clipboardTag})
	}
	if r.setFileBtn.Clicked(gtx) && !r.setFileBusy {
		r.setFileBusy = true
		r.setErr = ""
		title := u.t("sets.importFile")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			data, _, err := u.backendOpenRuleSetFile(ctx, title)
			cancel()
			u.frameMu.Lock()
			u.routesPage.setFileBusy = false
			if err != nil {
				if !errors.Is(err, platform.ErrDialogCancelled) {
					u.routesPage.setErr = profiles.RedactError(err)
				}
			} else if len(data) > 0 {
				if report, perr := profiles.ParseRuleSetPayload(data); perr == nil && report.Entries.EntryCount() > 0 {
					tmp := profiles.RuleSet{
						Domains:  report.Entries.Domains,
						Suffixes: report.Entries.Suffixes,
						Keywords: report.Entries.Keywords,
						CIDRs:    report.Entries.CIDRs,
					}
					u.routesPage.setLinesEd.SetText(tmp.FormatLines())
					u.routesPage.selectedSetBase.Source = profiles.RuleSetSourceFile
				} else if perr != nil {
					u.routesPage.setErr = profiles.RedactError(perr)
				} else {
					u.routesPage.setLinesEd.SetText(string(data))
					u.routesPage.selectedSetBase.Source = profiles.RuleSetSourceFile
				}
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setDedupBtn.Clicked(gtx) {
		cleaned, _ := profiles.DeduplicateRuleSetLines(r.setLinesEd.Text())
		r.setLinesEd.SetText(cleaned)
	}
	hasRemote := strings.TrimSpace(r.setRemoteURLEd.Text()) != "" || len(r.selectedSetBase.EffectiveRemoteURLs()) > 0
	if r.setRemoteCheckBtn.Clicked(gtx) && !r.setRemoteBusy && hasRemote {
		rawURL := strings.TrimSpace(r.setRemoteURLEd.Text())
		curText := r.setLinesEd.Text()
		base := r.selectedSetBase.Clone()
		mirror := settings.NormalizeRuleSetMirror(u.prefs.RuleSetMirror)
		r.setRemoteBusy = true
		r.setRemoteErr = ""
		r.setRemotePreview = nil
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			prev, err := fetchRemoteRuleSetPreview(ctx, base, rawURL, curText, mirror)
			cancel()
			u.frameMu.Lock()
			u.routesPage.setRemoteBusy = false
			if err != nil {
				u.routesPage.setRemoteErr = u.tf("sets.remoteFallback", profiles.RedactError(err))
			} else {
				u.routesPage.setRemotePreview = prev
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setRemoteApplyBtn.Clicked(gtx) && r.setRemotePreview != nil {
		r.setLinesEd.SetText(r.setRemotePreview.linesText)
		if !r.setRemotePreview.fetchedAt.IsZero() {
			r.selectedSetBase.LastFetchedAt = r.setRemotePreview.fetchedAt
		} else {
			r.selectedSetBase.LastFetchedAt = time.Now().UTC()
		}
		if r.setRemotePreview.sourceVersion != "" {
			r.selectedSetBase.SourceVersion = r.setRemotePreview.sourceVersion
		}
		if r.setRemotePreview.sourceLicense != "" {
			r.selectedSetBase.SourceLicense = r.setRemotePreview.sourceLicense
		}
		if r.setRemotePreview.coverageNote != "" {
			r.selectedSetBase.CoverageNote = r.setRemotePreview.coverageNote
		}
		r.setRemotePreview = nil
		r.setRemoteErr = ""
	}
	if r.setRemoteCancelBtn.Clicked(gtx) {
		r.setRemotePreview = nil
		r.setRemoteErr = ""
	}
	if r.setCancelBtn.Clicked(gtx) {
		r.creatingSet = false
		r.setPendingConfirm = false
		r.setRemotePreview = nil
		r.setRemoteErr = ""
		r.setErr = ""
		for _, rs := range sets {
			if rs.ID == r.selectedSetID {
				u.loadRuleSetIntoEditor(rs)
				break
			}
		}
	}

	commitRuleSetSave := func() {
		name := strings.TrimSpace(r.setNameEd.Text())
		if name == "" {
			r.setErr = u.t("profiles.errNameRequired")
			return
		}
		entries, errs := profiles.ParseRuleSetLines(r.setLinesEd.Text())
		if len(errs) > 0 {
			r.setErr = fmt.Sprintf("%s %d: %s", u.t("import.line"), errs[0].Line, profiles.SanitizeText(errs[0].Message))
			return
		}
		base := r.selectedSetBase
		if base.Source == "" {
			base.Source = profiles.RuleSetSourceManual
		}
		if base.DefaultAction == "" {
			base.DefaultAction = profiles.RouteActionDirect
		}
		enabled := base.Enabled
		if r.creatingSet {
			enabled = true
		}
		rs := profiles.RuleSet{
			ID:            r.selectedSetID,
			Name:          name,
			Description:   base.Description,
			CoverageNote:  base.CoverageNote,
			Source:        base.Source,
			TemplateKey:   base.TemplateKey,
			RemoteURL:     strings.TrimSpace(r.setRemoteURLEd.Text()),
			RemoteURLs:    slices.Clone(base.RemoteURLs),
			SourceVersion: base.SourceVersion,
			SourceLicense: base.SourceLicense,
			LastFetchedAt: base.LastFetchedAt,
			BuiltIn:       base.BuiltIn,
			Enabled:       enabled,
			DefaultAction: base.DefaultAction,
			Domains:       entries.Domains,
			Suffixes:      entries.Suffixes,
			Keywords:      entries.Keywords,
			CIDRs:         entries.CIDRs,
		}
		if saved, err := u.backendUpsertRuleSet(rs); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			r.setErr = ""
			r.creatingSet = false
			r.setPendingConfirm = false
			r.selectedSetID = saved.ID
			r.selectedSetBase = saved.Clone()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}

	if r.setSaveBtn.Clicked(gtx) {
		if len(r.setImpactProfiles) > 0 && !r.creatingSet && !r.setPendingConfirm {
			r.setPendingConfirm = true
		} else {
			commitRuleSetSave()
		}
	}
	if r.setConfirmSaveBtn.Clicked(gtx) {
		commitRuleSetSave()
	}

	// R2/R3: Duplicate rule set for personal editing, Level-1 Throne index sync, and legacy AntiZapret migration.
	if r.setDupBtn.Clicked(gtx) && !r.creatingSet && r.selectedSetID != "" {
		if dup, err := u.backendDuplicateRuleSetForEdit(r.selectedSetID, r.selectedSetBase.Name+" (copy)"); err != nil {
			r.setErr = profiles.RedactError(err)
			u.showToast(gtx.Now, r.setErr)
		} else {
			r.setErr = ""
			u.loadRuleSetIntoEditor(dup)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.duplicated"))
		}
	}
	if r.setSyncIndexBtn.Clicked(gtx) && !r.setSyncIndexBusy {
		r.setSyncIndexBusy = true
		r.setSyncIndexNote = ""
		mirror := settings.NormalizeRuleSetMirror(u.prefs.RuleSetMirror)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			res, err := u.backendSyncThroneProfileIndex(ctx, "russia", profiles.ThroneIndexSyncOptions{Mirror: mirror})
			cancel()
			u.frameMu.Lock()
			u.routesPage.setSyncIndexBusy = false
			if err != nil {
				u.routesPage.setSyncIndexNote = profiles.RedactError(err)
			} else {
				u.routesPage.setSyncIndexNote = fmt.Sprintf("Throne index (%s): %d profiles", res.Country, len(res.Profiles))
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setMigrateAZBtn.Clicked(gtx) {
		if migrated, err := u.backendMigrateLegacyAntiZapret("antizapret"); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			u.loadRuleSetIntoEditor(migrated)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}
	if r.setMigrateRFBtn.Clicked(gtx) {
		if migrated, err := u.backendMigrateLegacyAntiZapret("refilter"); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			u.loadRuleSetIntoEditor(migrated)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}

	// R2: Searchable catalog bar (searches presets, installed RuleSets, and GeoSite/GeoIP service groups).
	searchH := gtx.Dp(34)
	syncLbl := u.t("routes.syncThroneIdx")
	if r.setSyncIndexBusy {
		syncLbl = u.t("routes.syncingIdx")
	}
	syncW := min(innerW/2, measureSecondaryButtonWidth(gtx, u.shaper, "refresh", syncLbl))
	searchW := max(120, w-syncW-gtx.Dp(8))
	drawBorderedRRect(gtx.Ops, image.Rect(0, 0, searchW, searchH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
	cso := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
	csg := gtx
	csg.Constraints = layout.Exact(image.Pt(max(40, searchW-gtx.Dp(20)), searchH-gtx.Dp(12)))
	csed := theme.StyledEditor(u.mtheme, u.pal, &r.catalogSearchEd, u.t("routes.catalogSearch"))
	csed.Font = theme.SansRegular
	csed.TextSize = 13
	csed.Color = u.pal.Text
	csed.HintColor = u.pal.Axis
	csed.Layout(csg)
	cso.Pop()

	syo := op.Offset(image.Pt(w-syncW, 0)).Push(gtx.Ops)
	syg := gtx
	syg.Constraints = layout.Exact(image.Pt(syncW, searchH))
	drawSecondaryGradButton(syg, u.shaper, u.pal, &r.setSyncIndexBtn, "refresh", syncLbl, !r.setSyncIndexBusy, false)
	syo.Pop()

	tableTop := searchH + gtx.Dp(8)
	catalogQuery := strings.TrimSpace(r.catalogSearchEd.Text())
	filteredSets := sets
	if catalogQuery != "" {
		matches := profiles.SearchRoutingCatalog(catalogQuery, sets)
		matchedIDs := make(map[string]bool, len(matches))
		for _, m := range matches {
			matchedIDs[strings.ToLower(m.ID)] = true
			if m.InstalledRuleSetID != "" {
				matchedIDs[strings.ToLower(m.InstalledRuleSetID)] = true
			}
		}
		var outSets []profiles.RuleSet
		for _, rs := range sets {
			if matchedIDs[strings.ToLower(rs.ID)] || strings.Contains(strings.ToLower(rs.Name+" "+rs.Description), strings.ToLower(catalogQuery)) {
				outSets = append(outSets, rs)
			}
		}
		filteredSets = outSets
	}

	// Top card: Rule Sets table (Name | Source | Action | Status).
	tableH := min(gtx.Dp(196), max(gtx.Dp(108), (h-tableTop)*31/100))
	if compact {
		tableH = min(gtx.Dp(126), max(gtx.Dp(86), (h-tableTop)*26/100))
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, tableTop, w, tableTop+tableH))
	hdrH := gtx.Dp(38)

	var cSrc, cAct, cSt int
	if compact {
		cSrc = -1
		cAct = int(float32(innerW) * 0.44)
		cSt = int(float32(innerW) * 0.66)
	} else {
		cSrc = int(float32(innerW) * 0.34)
		cAct = int(float32(innerW) * 0.50)
		cSt = int(float32(innerW) * 0.70)
	}

	ho := op.Offset(image.Pt(padH, tableTop+gtx.Dp(11))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("sets.colName"))
	if cSrc >= 0 {
		o := op.Offset(image.Pt(cSrc, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("sets.colSource"))
		o.Pop()
	}
	o := op.Offset(image.Pt(cAct, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("sets.colAction"))
	o.Pop()
	o = op.Offset(image.Pt(cSt, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("sets.colStatus"))
	o.Pop()
	ho.Pop()
	fillRect(gtx.Ops, image.Rect(padH, tableTop+hdrH, w-padH, tableTop+hdrH+hairline), u.pal.Line)

	listBox := image.Rect(padH, tableTop+hdrH+hairline, padH+innerW, tableTop+tableH-gtx.Dp(6))
	lClip := clip.Rect(listBox).Push(gtx.Ops)
	lo := op.Offset(listBox.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(innerW, max(36, listBox.Dy())))
	r.setsList.Layout(lg, len(filteredSets), func(gtx layout.Context, i int) layout.Dimensions {
		rs := filteredSets[i]
		btn := ensureClickMap(r.setRowClicks, rs.ID)
		if btn.Clicked(gtx) {
			u.loadRuleSetIntoEditor(rs)
		}
		rowH := gtx.Dp(42)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(innerW, rowH))
		btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			if r.selectedSetID == rs.ID || btn.Hovered() {
				fillRRect(gtx.Ops, image.Rect(0, gtx.Dp(2), innerW, rowH-gtx.Dp(2)), gtx.Dp(ToolRadius), u.pal.Raised)
			}
			ty := gtx.Dp(11)
			nameLimit := cAct - gtx.Dp(8)
			if cSrc >= 0 {
				nameLimit = cSrc - gtx.Dp(8)
			}
			o1 := op.Offset(image.Pt(gtx.Dp(4), ty)).Push(gtx.Ops)
			g1 := gtx
			g1.Constraints = layout.Constraints{Max: image.Pt(max(40, nameLimit), gtx.Dp(20))}
			layoutStyledText(g1, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, rs.Name)
			o1.Pop()

			if cSrc >= 0 {
				srcLbl := u.t("srv.sourceManual")
				if rs.BuiltIn || rs.Source == profiles.RuleSetSourceBuiltin {
					srcLbl = u.t("sets.sourceCatalog")
				} else if rs.Source == profiles.RuleSetSourceFile {
					srcLbl = u.t("sets.sourceFile")
				} else if len(rs.EffectiveRemoteURLs()) > 0 {
					srcLbl = u.t("sets.sourceRemote")
				}
				o2 := op.Offset(image.Pt(cSrc, ty)).Push(gtx.Ops)
				g2 := gtx
				g2.Constraints = layout.Constraints{Max: image.Pt(max(40, cAct-cSrc-gtx.Dp(8)), gtx.Dp(20))}
				layoutStyledText(g2, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, srcLbl)
				o2.Pop()
			}

			actLbl := u.ruleSetActionLabel(rs.DefaultAction)
			o3 := op.Offset(image.Pt(cAct, ty)).Push(gtx.Ops)
			g3 := gtx
			g3.Constraints = layout.Constraints{Max: image.Pt(max(40, cSt-cAct-gtx.Dp(8)), gtx.Dp(20))}
			layoutStyledText(g3, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, actLbl)
			o3.Pop()

			statusKey, stLbl := u.ruleSetStatusForUI(rs, activeMeta)
			stCol := u.pal.Muted
			switch statusKey {
			case profiles.RuleSetStatusActive:
				stCol = u.pal.Accent
			case profiles.RuleSetStatusAttachedDisabled:
				stCol = u.pal.Warn
			}
			o4 := op.Offset(image.Pt(cSt, ty)).Push(gtx.Ops)
			g4 := gtx
			g4.Constraints = layout.Constraints{Max: image.Pt(max(40, innerW-cSt-gtx.Dp(4)), gtx.Dp(20))}
			layoutStyledText(g4, u.shaper, pmStyleTable, stCol, text.Start, 1, stLbl)
			o4.Pop()
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		})
		if i < len(filteredSets)-1 {
			fillRect(gtx.Ops, image.Rect(0, rowH-hairline, innerW, rowH), u.pal.Line)
		}
		return layout.Dimensions{Size: image.Pt(innerW, rowH)}
	})
	lo.Pop()
	lClip.Pop()

	// Bottom card: Selected Rule Set controls, Mirror + Update DB, Coverage, and multiline editor.
	ey := tableTop + tableH + gtx.Dp(PanelGap)
	eh := max(gtx.Dp(180), h-ey-gtx.Dp(48))
	drawPanelCard(gtx, u.pal, image.Rect(0, ey, w, ey+eh))

	// Row 1: Editable set name input (left) + 1-click Attach/Detach + Enabled switch (right).
	topY := ey + gtx.Dp(12)
	row1H := gtx.Dp(34)
	showSyncControls := !r.creatingSet && r.selectedSetID != ""

	var nameW int
	if showSyncControls && !compact {
		enLbl := u.t("sets.enabledToggle")
		enLblW := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, enLbl).Size.X
		switchW := gtx.Dp(42) + gtx.Dp(8) + enLblW
		attLbl := u.t("sets.attach")
		if selectedAttached {
			attLbl = u.t("sets.detach")
		}
		attW := max(gtx.Dp(148), measureStyledText(gtx, u.shaper, pmStyleButton, 1, attLbl).Size.X+gtx.Dp(32))
		controlsW := attW + gtx.Dp(14) + switchW
		nameW = max(gtx.Dp(140), min(gtx.Dp(280), innerW-controlsW-gtx.Dp(12)))

		// Attach / Detach button.
		attX := w - padH - switchW - gtx.Dp(14) - attW
		ao := op.Offset(image.Pt(attX, topY)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(attW, row1H))
		if !selectedAttached {
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &r.setAttachBtn, "", attLbl, true, u.pal.Panel)
		} else {
			drawSecondaryGradButton(ag, u.shaper, u.pal, &r.setAttachBtn, "", attLbl, true, false)
		}
		ao.Pop()

		// Enabled switch + label.
		swX := w - padH - switchW
		so := op.Offset(image.Pt(swX, topY+gtx.Dp(5))).Push(gtx.Ops)
		drawPMSwitch(gtx, u.pal, &r.setToggleBtn, r.selectedSetBase.Enabled, true, enLbl)
		so.Pop()
		lo2 := op.Offset(image.Pt(swX+gtx.Dp(50), topY+gtx.Dp(8))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Text, text.Start, 1, enLbl)
		lo2.Pop()
	} else {
		nameW = innerW
		if !compact {
			nameW = min(gtx.Dp(280), innerW)
		}
	}

	drawBorderedRRect(gtx.Ops, image.Rect(padH, topY, padH+nameW, topY+row1H), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
	no := op.Offset(image.Pt(padH+gtx.Dp(10), topY+gtx.Dp(7))).Push(gtx.Ops)
	ng := gtx
	ng.Constraints = layout.Exact(image.Pt(max(40, nameW-gtx.Dp(20)), gtx.Dp(22)))
	ned := theme.StyledEditor(u.mtheme, u.pal, &r.setNameEd, u.t("routes.createSet"))
	ned.Font = theme.SansSemiBold
	ned.TextSize = 14
	ned.Color = u.pal.Text
	ned.HintColor = u.pal.Axis
	ned.Layout(ng)
	no.Pop()

	curY := topY + row1H + gtx.Dp(8)

	// On compact width, place Attach/Detach + Enabled switch neatly on their own row.
	if showSyncControls && compact {
		enLbl := u.t("sets.enabledToggle")
		enLblW := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, enLbl).Size.X
		switchW := gtx.Dp(42) + gtx.Dp(6) + enLblW
		attLbl := u.t("sets.attach")
		if selectedAttached {
			attLbl = u.t("sets.detach")
		}
		attW := max(gtx.Dp(110), min(innerW-switchW-gtx.Dp(10), measureStyledText(gtx, u.shaper, pmStyleButton, 1, attLbl).Size.X+gtx.Dp(30)))
		ao := op.Offset(image.Pt(padH, curY)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(attW, gtx.Dp(32)))
		if !selectedAttached {
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &r.setAttachBtn, "", attLbl, true, u.pal.Panel)
		} else {
			drawSecondaryGradButton(ag, u.shaper, u.pal, &r.setAttachBtn, "", attLbl, true, false)
		}
		ao.Pop()

		swX := w - padH - switchW
		so := op.Offset(image.Pt(swX, curY+gtx.Dp(4))).Push(gtx.Ops)
		drawPMSwitch(gtx, u.pal, &r.setToggleBtn, r.selectedSetBase.Enabled, true, enLbl)
		so.Pop()
		lo2 := op.Offset(image.Pt(swX+gtx.Dp(48), curY+gtx.Dp(7))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Text, text.Start, 1, enLbl)
		lo2.Pop()
		curY += gtx.Dp(38)
	}

	// Row 2: Remote URL + Mirror selector + "Update DB" button.
	mirrorLbl := u.t("sets.mirrorLabel") + ": " + u.ruleSetMirrorLabel(u.prefs.RuleSetMirror)
	mw := measureSecondaryButtonWidth(gtx, u.shaper, "", mirrorLbl)
	chkLbl := u.t("sets.updateDB")
	if r.setRemoteBusy {
		chkLbl = u.t("sets.updatingDB")
	}
	cw := measureSecondaryButtonWidth(gtx, u.shaper, "refresh", chkLbl)
	remoteRowH := gtx.Dp(32)
	if !compact && innerW > mw+cw+gtx.Dp(160) {
		urlW := max(100, innerW-mw-cw-gtx.Dp(16))
		drawBorderedRRect(gtx.Ops, image.Rect(padH, curY, padH+urlW, curY+remoteRowH), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
		uo := op.Offset(image.Pt(padH+gtx.Dp(10), curY+gtx.Dp(6))).Push(gtx.Ops)
		ug := gtx
		ug.Constraints = layout.Exact(image.Pt(max(40, urlW-gtx.Dp(20)), gtx.Dp(20)))
		ued := theme.StyledEditor(u.mtheme, u.pal, &r.setRemoteURLEd, u.t("sets.remoteURLLabel"))
		ued.Font = theme.MonoRegular
		ued.TextSize = 12
		ued.Color = u.pal.Text
		ued.HintColor = u.pal.Axis
		ued.Layout(ug)
		uo.Pop()

		mo := op.Offset(image.Pt(padH+urlW+gtx.Dp(8), curY)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(mw, remoteRowH))
		drawSecondaryGradButton(mg, u.shaper, u.pal, &r.setMirrorBtn, "", mirrorLbl, true, false)
		mo.Pop()

		co := op.Offset(image.Pt(w-padH-cw, curY)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, remoteRowH))
		drawSecondaryGradButton(cg, u.shaper, u.pal, &r.setRemoteCheckBtn, "refresh", chkLbl, !r.setRemoteBusy && hasRemote, false)
		co.Pop()
		curY += remoteRowH + gtx.Dp(8)
	} else {
		// Compact: Mirror selector + Update DB button side by side.
		mw2 := min(innerW/2-gtx.Dp(4), mw)
		cw2 := min(innerW-mw2-gtx.Dp(8), max(gtx.Dp(110), cw))
		mo := op.Offset(image.Pt(padH, curY)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(mw2, remoteRowH))
		drawSecondaryGradButton(mg, u.shaper, u.pal, &r.setMirrorBtn, "", mirrorLbl, true, false)
		mo.Pop()

		co := op.Offset(image.Pt(padH+mw2+gtx.Dp(8), curY)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw2, remoteRowH))
		drawSecondaryGradButton(cg, u.shaper, u.pal, &r.setRemoteCheckBtn, "refresh", chkLbl, !r.setRemoteBusy && hasRemote, false)
		co.Pop()
		curY += remoteRowH + gtx.Dp(6)
	}

	if r.selectedSetBase.MigrationHint == "legacy_antizapret_refilter" {
		mLbl := u.t("routes.migrateAZHint")
		azLbl := u.t("routes.migrateUseAZ")
		rfLbl := u.t("routes.migrateUseRF")
		azW := measureSecondaryButtonWidth(gtx, u.shaper, "", azLbl)
		rfW := measureSecondaryButtonWidth(gtx, u.shaper, "", rfLbl)
		mo := op.Offset(image.Pt(padH, curY+gtx.Dp(4))).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-azW-rfW-gtx.Dp(20)), gtx.Dp(22))}
		layoutStyledText(mg, u.shaper, pmStyleCaption, u.pal.Warn, text.Start, 1, mLbl)
		mo.Pop()
		ao := op.Offset(image.Pt(w-padH-rfW-gtx.Dp(6)-azW, curY)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(azW, gtx.Dp(26)))
		drawSecondaryGradButton(ag, u.shaper, u.pal, &r.setMigrateAZBtn, "", azLbl, true, false)
		ao.Pop()
		ro := op.Offset(image.Pt(w-padH-rfW, curY)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(rfW, gtx.Dp(26)))
		drawSecondaryGradButton(rg, u.shaper, u.pal, &r.setMigrateRFBtn, "", rfLbl, true, false)
		ro.Pop()
		curY += gtx.Dp(32)
	}

	// Row 3: Honest Coverage Summary + Offline Starter vs Downloaded DB badge.
	remoteURLs := r.selectedSetBase.EffectiveRemoteURLs()
	hintTxt := u.t("sets.editorHint")
	hintCol := u.pal.Muted
	if cov := strings.TrimSpace(r.selectedSetBase.CoverageSummary(u.langCode())); cov != "" {
		dbBadge := u.t("sets.offlineStarter")
		hintCol = u.pal.Warn
		if !r.selectedSetBase.LastFetchedAt.IsZero() {
			dbBadge = u.t("sets.downloadedDB")
			hintCol = u.pal.Info
		} else if len(remoteURLs) == 0 {
			dbBadge = ""
			hintCol = u.pal.Muted
		}
		if len(remoteURLs) > 0 {
			srcBadge := u.tf("sets.remoteSourcesCnt", len(remoteURLs))
			hintTxt = fmt.Sprintf("%s · %s — %s", dbBadge, srcBadge, cov)
		} else if dbBadge != "" {
			hintTxt = fmt.Sprintf("%s — %s", dbBadge, cov)
		} else {
			hintTxt = cov
		}
	} else if len(remoteURLs) > 0 {
		dbBadge := u.t("sets.offlineStarter")
		if !r.selectedSetBase.LastFetchedAt.IsZero() {
			dbBadge = u.t("sets.downloadedDB")
		}
		hintTxt = fmt.Sprintf("%s · %s", dbBadge, u.tf("sets.remoteSourcesCnt", len(remoteURLs)))
		hintCol = u.pal.Info
	}
	eso := op.Offset(image.Pt(padH, curY)).Push(gtx.Ops)
	esg := gtx
	esg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(20))}
	layoutStyledText(esg, u.shaper, pmStyleSmall, hintCol, text.Start, 1, hintTxt)
	eso.Pop()

	boxY := curY + gtx.Dp(22)
	boxH := max(gtx.Dp(68), ey+eh-boxY-gtx.Dp(12))
	boxW := int(float32(innerW) * 0.56)
	compactHasFeedback := compact && (r.setRemotePreview != nil || r.setRemoteErr != "" || r.setErr != "")
	if compact {
		boxW = innerW
		reserve := gtx.Dp(74)
		if compactHasFeedback {
			reserve = gtx.Dp(108)
		}
		boxH = max(gtx.Dp(36), ey+eh-boxY-reserve)
	}
	drawBorderedRRect(gtx.Ops, image.Rect(padH, boxY, padH+boxW, boxY+boxH), gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(padH+gtx.Dp(10), boxY+gtx.Dp(8))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, boxW-gtx.Dp(20)), max(36, boxH-gtx.Dp(16))))
	ed := theme.StyledEditor(u.mtheme, u.pal, &r.setLinesEd, ".ru\n.рф\nexact:api.example.org\nkeyword:video\n10.0.0.0/8")
	ed.Font = theme.MonoRegular
	ed.TextSize = 13
	ed.Color = u.pal.Text
	ed.HintColor = u.pal.Axis
	ed.Layout(eg)
	eo.Pop()

	// Right column (or below on compact): entry count + errors + File/Paste + Remote preview + Impact.
	rx := padH + boxW + gtx.Dp(14)
	rw := max(100, w-padH-rx)
	ry := boxY
	if compact {
		rx = padH
		rw = innerW
		ry = boxY + boxH + gtx.Dp(6)
	}
	linesText := r.setLinesEd.Text()
	report := profiles.InspectRuleSetLines(linesText)
	parsed, errs := report.Entries, report.Errors
	dups := len(report.Duplicates)
	cnt := parsed.EntryCount()
	stLine := u.tf("sets.validCount", cnt)
	stCol := u.pal.Muted
	if len(errs) > 0 {
		var parts []string
		for k, e := range errs {
			if k >= 2 {
				parts = append(parts, fmt.Sprintf("+%d", len(errs)-k))
				break
			}
			parts = append(parts, fmt.Sprintf("%s %d: %s", u.t("import.line"), e.Line, profiles.SanitizeText(e.Message)))
		}
		stLine = strings.Join(parts, "; ")
		stCol = u.pal.Error
	} else if dups > 0 {
		stLine += " · " + u.tf("sets.duplicatesFound", dups)
		stCol = u.pal.Warn
	}
	ro := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
	rg := gtx
	rg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(24))}
	layoutStyledText(rg, u.shaper, pmStyleCaption, stCol, text.Start, 1, stLine)
	ro.Pop()
	ry += gtx.Dp(24)

	// "From file" (.txt/.lst/.json/.srs) + "Paste" buttons.
	fileLbl := u.t("sets.importFile")
	pasteLbl := u.t("import.paste")
	fw := measureSecondaryButtonWidth(gtx, u.shaper, "folder", fileLbl)
	pw := measureSecondaryButtonWidth(gtx, u.shaper, "copy", pasteLbl)
	fo := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
	fg := gtx
	fg.Constraints = layout.Exact(image.Pt(min(fw, rw), gtx.Dp(32)))
	drawSecondaryGradButton(fg, u.shaper, u.pal, &r.setFileBtn, "folder", fileLbl, !r.setFileBusy, false)
	fo.Pop()
	if fw+gtx.Dp(8)+pw <= rw {
		po := op.Offset(image.Pt(rx+fw+gtx.Dp(8), ry)).Push(gtx.Ops)
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(pw, gtx.Dp(32)))
		drawSecondaryGradButton(pg, u.shaper, u.pal, &r.setPasteBtn, "copy", pasteLbl, true, false)
		po.Pop()
	}
	ry += gtx.Dp(38)

	if compact {
		// Compact 440x680: render remote update diff + Apply button or error cleanly inside the card!
		if r.setRemotePreview != nil {
			apLbl := u.t("sets.applyRemote")
			apw := min(rw/2, measureStyledText(gtx, u.shaper, pmStyleButton, 1, apLbl).Size.X+gtx.Dp(24))
			diffTxt := u.tf("sets.remoteDiff", r.setRemotePreview.added, r.setRemotePreview.removed)
			do := op.Offset(image.Pt(rx, ry+gtx.Dp(6))).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Constraints{Max: image.Pt(max(40, rw-apw-gtx.Dp(8)), gtx.Dp(20))}
			layoutStyledText(dg, u.shaper, pmStyleSmall, u.pal.Info, text.Start, 1, diffTxt)
			do.Pop()

			ao := op.Offset(image.Pt(rx+rw-apw, ry)).Push(gtx.Ops)
			ag := gtx
			ag.Constraints = layout.Exact(image.Pt(apw, gtx.Dp(28)))
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &r.setRemoteApplyBtn, "", apLbl, true, u.pal.Panel)
			ao.Pop()
		} else if r.setRemoteErr != "" {
			eo := op.Offset(image.Pt(rx, ry+gtx.Dp(2))).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(30))}
			layoutStyledText(eg, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 2, r.setRemoteErr)
			eo.Pop()
		} else if r.setErr != "" {
			eo2 := op.Offset(image.Pt(rx, ry+gtx.Dp(2))).Push(gtx.Ops)
			eg2 := gtx
			eg2.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(30))}
			layoutStyledText(eg2, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 2, r.setErr)
			eo2.Pop()
		}
	} else {
		if dups > 0 {
			dLbl := u.t("sets.fixDuplicates")
			dw := min(rw, measureStyledText(gtx, u.shaper, pmStyleSmall, 1, dLbl).Size.X+gtx.Dp(22))
			do := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(image.Pt(dw, gtx.Dp(28)))
			drawSecondaryGradButton(dg, u.shaper, u.pal, &r.setDedupBtn, "", dLbl, true, false)
			do.Pop()
			ry += gtx.Dp(34)
		}

		// Remote HTTPS update preview / fallback error.
		if r.setRemotePreview != nil {
			diffTxt := u.tf("sets.remoteDiff", r.setRemotePreview.added, r.setRemotePreview.removed)
			do := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(20))}
			layoutStyledText(dg, u.shaper, pmStyleSmall, u.pal.Info, text.Start, 1, diffTxt)
			do.Pop()
			ry += gtx.Dp(22)

			apLbl := u.t("sets.applyRemote")
			apw := min(rw, measureStyledText(gtx, u.shaper, pmStyleButton, 1, apLbl).Size.X+gtx.Dp(28))
			ao := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			ag := gtx
			ag.Constraints = layout.Exact(image.Pt(apw, gtx.Dp(28)))
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &r.setRemoteApplyBtn, "", apLbl, true, u.pal.Panel)
			ao.Pop()
			ry += gtx.Dp(34)
		} else if r.setRemoteErr != "" {
			eo := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(34))}
			layoutStyledText(eg, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 2, r.setRemoteErr)
			eo.Pop()
			ry += gtx.Dp(36)
		}

		if r.setImpactWarn != "" && ry+gtx.Dp(24) <= ey+eh {
			io2 := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			ig2 := gtx
			ig2.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(32))}
			layoutStyledText(ig2, u.shaper, pmStyleSmall, u.pal.Warn, text.Start, 2, r.setImpactWarn)
			io2.Pop()
			ry += gtx.Dp(34)
		}
		if r.setErr != "" && ry+gtx.Dp(20) <= ey+eh {
			eo2 := op.Offset(image.Pt(rx, ry)).Push(gtx.Ops)
			eg2 := gtx
			eg2.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(32))}
			layoutStyledText(eg2, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 2, r.setErr)
			eo2.Pop()
		}
	}

	// Bottom-left "Duplicate to edit" (R2) + Bottom-right Cancel / Save buttons.
	by := ey + eh + gtx.Dp(10)
	bh := gtx.Dp(38)
	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	saveBtn := &r.setSaveBtn
	if r.setPendingConfirm && len(r.setImpactProfiles) > 0 {
		saveLbl = u.tf("routes.confirmSharedSave", strings.Join(r.setImpactProfiles, ", "))
		saveBtn = &r.setConfirmSaveBtn
	}
	sw := min(w-gtx.Dp(120), max(gtx.Dp(122), measurePrimaryButtonWidth(gtx, u.shaper, "", saveLbl)))
	cancelW := max(gtx.Dp(104), measureSecondaryButtonWidth(gtx, u.shaper, "", cancelLbl))

	if !r.creatingSet && r.selectedSetID != "" {
		dupLbl := u.t("routes.duplicateSet")
		dupW := measureSecondaryButtonWidth(gtx, u.shaper, "copy", dupLbl)
		if dupW+gtx.Dp(12) < w-sw-cancelW-gtx.Dp(10) {
			do := op.Offset(image.Pt(0, by)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(image.Pt(dupW, bh))
			drawSecondaryGradButton(dg, u.shaper, u.pal, &r.setDupBtn, "copy", dupLbl, true, false)
			do.Pop()
		}
	}

	svo := op.Offset(image.Pt(w-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, bh))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, saveBtn, "", saveLbl, true, u.pal.Bg)
	svo.Pop()

	cno := op.Offset(image.Pt(w-sw-cancelW-gtx.Dp(10), by)).Push(gtx.Ops)
	cng := gtx
	cng.Constraints = layout.Exact(image.Pt(cancelW, bh))
	drawSecondaryGradButton(cng, u.shaper, u.pal, &r.setCancelBtn, "", cancelLbl, true, false)
	cno.Pop()
}

// =============================================================================
// Desktop Per-App Split Tunneling Tab (F05)
// =============================================================================

func (u *UI) refreshDesktopAppsCatalogAsync() {
	r := &u.routesPage
	if r.appsCatalogBusy {
		return
	}
	r.appsCatalogBusy = true
	go func() {
		apps := u.backendListInstalledDesktopApps()
		u.frameMu.Lock()
		u.routesPage.appsCatalog = apps
		u.routesPage.appsCatalogLoaded = true
		u.routesPage.appsCatalogBusy = false
		u.frameMu.Unlock()
		u.invalidate()
	}()
}

func appSelectionKey(app platform.DesktopAppInfo) string {
	if s := strings.TrimSpace(app.Executable); s != "" {
		return s
	}
	if s := strings.TrimSpace(app.Path); s != "" {
		return s
	}
	return strings.TrimSpace(app.Name)
}

func appMatchesEntry(selectedEntry string, app platform.DesktopAppInfo) bool {
	e := strings.ToLower(strings.TrimSpace(selectedEntry))
	if e == "" {
		return false
	}
	exe := strings.ToLower(strings.TrimSpace(app.Executable))
	path := strings.ToLower(strings.TrimSpace(app.Path))
	if e == exe || (path != "" && e == path) {
		return true
	}
	if exe != "" && strings.TrimSuffix(e, ".exe") == strings.TrimSuffix(exe, ".exe") {
		return true
	}
	return false
}

func (u *UI) isDesktopAppSelected(app platform.DesktopAppInfo) bool {
	for _, s := range u.routesPage.appsSelected {
		if appMatchesEntry(s, app) {
			return true
		}
	}
	return false
}

func (u *UI) toggleDesktopAppSelected(app platform.DesktopAppInfo) {
	r := &u.routesPage
	next := make([]string, 0, len(r.appsSelected))
	removed := false
	for _, s := range r.appsSelected {
		if appMatchesEntry(s, app) {
			removed = true
			continue
		}
		next = append(next, s)
	}
	if !removed {
		if key := appSelectionKey(app); key != "" {
			next = append(next, key)
		}
	}
	r.appsSelected = next
}

func (u *UI) addManualAppEntry(raw string) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return
	}
	low := strings.ToLower(val)
	for _, existing := range u.routesPage.appsSelected {
		if strings.ToLower(strings.TrimSpace(existing)) == low {
			return
		}
	}
	u.routesPage.appsSelected = append(u.routesPage.appsSelected, val)
}

func (u *UI) saveAppsDraft(now time.Time) {
	r := &u.routesPage
	if r.profileID == "" {
		return
	}
	cfg := profiles.AppSplitConfig{
		Mode: r.appsMode,
		Apps: slices.Clone(r.appsSelected),
	}
	if err := u.backendSaveProfileAppSplit(r.profileID, r.rulesLoadedVer, cfg); err != nil {
		if errors.Is(err, profiles.ErrProfileConflict) {
			r.appsConflict = true
			r.appsErr = u.t("profiles.errConflict")
		} else {
			r.appsConflict = false
			r.appsErr = profiles.RedactError(err)
		}
		u.showToast(now, r.appsErr)
		return
	}
	r.appsErr = ""
	r.appsDirty = false
	r.appsConflict = false
	u.RefreshProfiles()
	for _, p := range u.profiles {
		if p.ID == r.profileID {
			r.rulesLoadedVer = p.SecretVer
			r.appsMode = p.AppSplit.NormalizedMode()
			r.appsSelected = slices.Clone(p.AppSplit.Apps)
			break
		}
	}
	u.showToast(now, u.t("toast.saved"))
}

func (u *UI) pinnedServerForApp(app platform.DesktopAppInfo) (srvID, srvName string, pinned bool) {
	for _, row := range u.routesPage.rules {
		if !row.enabled || normalizeMatchType(row.matchType) != profiles.RouteMatchApp || row.action != profiles.RouteActionServer {
			continue
		}
		if appMatchesEntry(row.valueEd.Text(), app) {
			name := strings.TrimSpace(row.serverName)
			if name == "" {
				name = strings.TrimSpace(row.serverID)
			}
			if name != "" {
				return row.serverID, name, true
			}
		}
	}
	return "", "", false
}

// setAppPinnedServer upserts or removes a RouteMatchApp -> RouteActionServer rule
// on the edited profile so users can pin any desktop app directly to a specific
// server in 2 clicks from Маршрутизация → Приложения.
func (u *UI) setAppPinnedServer(now time.Time, app platform.DesktopAppInfo, srvID, srvName string) {
	r := &u.routesPage
	if r.profileID == "" {
		return
	}
	if r.rulesLoadedID != r.profileID {
		u.loadRoutesDraftForProfile(r.profileID)
	}
	appKey := appSelectionKey(app)
	if appKey == "" {
		return
	}
	srvName = strings.TrimSpace(srvName)
	srvID = strings.TrimSpace(srvID)
	if srvName == "" && srvID == "" {
		kept := make([]*routeRowDraft, 0, len(r.rules))
		removed := false
		for _, row := range r.rules {
			if normalizeMatchType(row.matchType) == profiles.RouteMatchApp &&
				row.action == profiles.RouteActionServer &&
				appMatchesEntry(row.valueEd.Text(), app) {
				removed = true
				continue
			}
			kept = append(kept, row)
		}
		if !removed {
			return
		}
		r.rules = kept
		u.saveRoutesDraft(now)
		if r.rulesDraftErr == "" {
			u.showToast(now, u.tf("apps.unpinnedServer", app.Name))
		}
		return
	}
	updatedExisting := false
	for _, row := range r.rules {
		if normalizeMatchType(row.matchType) == profiles.RouteMatchApp &&
			row.action == profiles.RouteActionServer &&
			appMatchesEntry(row.valueEd.Text(), app) {
			row.enabled = true
			row.serverID = srvID
			row.serverName = srvName
			updatedExisting = true
			break
		}
	}
	if !updatedExisting {
		r.nextRuleSeq++
		row := &routeRowDraft{
			id:         fmt.Sprintf("app-pin-%d-%d", now.UnixNano(), r.nextRuleSeq),
			enabled:    true,
			matchType:  profiles.RouteMatchApp,
			action:     profiles.RouteActionServer,
			serverID:   srvID,
			serverName: srvName,
		}
		row.valueEd.SingleLine = true
		row.valueEd.MaxLen = 253
		row.valueEd.SetText(appKey)
		r.rules = append([]*routeRowDraft{row}, r.rules...)
	}
	u.saveRoutesDraft(now)
	if r.rulesDraftErr == "" {
		display := app.Name
		if display == "" {
			display = appKey
		}
		u.showToast(now, u.tf("apps.pinnedToServer", display, srvName))
	}
}

// layoutRoutesAppsTab renders the real Desktop Per-App Split Tunneling editor
// backed by platform.ListInstalledDesktopApps(), ProfileMeta.AppSplit, and
// direct per-app server pinning via RouteMatchApp -> RouteActionServer rules.
func (u *UI) layoutRoutesAppsTab(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint, bodyOrigin image.Point) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	r := &u.routesPage
	compact := bp == bpCompact || w < gtx.Dp(580)
	padH := gtx.Dp(PanelInset)
	if compact {
		padH = gtx.Dp(10)
	}
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	if !r.appsCatalogLoaded && !r.appsCatalogBusy {
		u.refreshDesktopAppsCatalogAsync()
	}

	capInfo := u.backendPerAppSupport()

	// Handle actions.
	modes := [3]string{profiles.AppSplitDisabled, profiles.AppSplitExclude, profiles.AppSplitInclude}
	modeLabels := [3]string{u.t("apps.modeDisabled"), u.t("apps.modeExclude"), u.t("apps.modeInclude")}
	for i := 0; i < 3; i++ {
		if r.appsModeBtns[i].Clicked(gtx) {
			r.appsMode = modes[i]
			r.appsDirty = true
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	if r.reloadAppsBtn.Clicked(gtx) {
		u.RefreshProfiles()
		u.loadRoutesDraftForProfile(r.profileID)
		u.loadAppsDraftForProfile(r.profileID)
		gtx.Execute(op.InvalidateCmd{})
	}
	addManual := r.appsManualAddBtn.Clicked(gtx)
	for {
		ev, ok := r.appsManualEd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			addManual = true
		}
	}
	if addManual {
		u.addManualAppEntry(r.appsManualEd.Text())
		r.appsDirty = true
		r.appsManualEd.SetText("")
	}
	if r.appsRefreshBtn.Clicked(gtx) {
		u.refreshDesktopAppsCatalogAsync()
	}
	if r.appsCancelBtn.Clicked(gtx) {
		u.loadAppsDraftForProfile(r.profileID)
	}
	if r.appsSaveBtn.Clicked(gtx) {
		u.saveAppsDraft(gtx.Now)
	}

	// 1. Compact honest OS mechanism & scope banner at top.
	infoH := gtx.Dp(62)
	if compact {
		infoH = gtx.Dp(74)
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, infoH))

	badgeCol := u.pal.Warn
	badgeTxt := u.t("routes.appsLimitedBadge")
	if capInfo.Supported {
		badgeCol = u.pal.Accent
		badgeTxt = u.t("routes.appsSupportedBadge")
	}
	scopeLine := badgeTxt + "  ·  " + u.tf("apps.scopeNote", capInfo.Platform, capInfo.Mechanism)
	bo := op.Offset(image.Pt(padH, gtx.Dp(12))).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(20))}
	layoutStyledText(bg, u.shaper, pmStyleMonoSmall, badgeCol, text.Start, 1, scopeLine)
	bo.Pop()

	summary := capInfo.SummaryEN
	if u.loc.Lang == LangRU && capInfo.SummaryRU != "" {
		summary = capInfo.SummaryRU
	}
	if summary == "" {
		summary = u.t("routes.appsUnsupportedFallback")
	}
	so := op.Offset(image.Pt(padH, gtx.Dp(34))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(innerW, infoH-gtx.Dp(40))}
	maxLines := 1
	if compact {
		maxLines = 2
	}
	layoutStyledText(sg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, maxLines, summary)
	so.Pop()

	// 2. Main Apps Split Editor card.
	cardY := infoH + gtx.Dp(PanelGap)
	bh := gtx.Dp(38)
	bottomGap := gtx.Dp(10)
	cardH := max(gtx.Dp(210), h-cardY-bh-bottomGap)
	drawPanelCard(gtx, u.pal, image.Rect(0, cardY, w, cardY+cardH))

	y := cardY + gtx.Dp(14)

	// Mode pills row + selected count badge.
	mx := padH
	pillH := gtx.Dp(34)
	for i, lbl := range modeLabels {
		mw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl).Size.X + gtx.Dp(22)
		if mx+mw > padH+innerW && mx > padH {
			mx = padH
			y += pillH + gtx.Dp(6)
		}
		mo := op.Offset(image.Pt(mx, y)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(mw, pillH))
		isSel := r.appsMode == modes[i] || (r.appsMode == "" && i == 0)
		r.appsModeBtns[i].Layout(mg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(isSel).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			box := image.Rect(0, 0, mw, pillH)
			if isSel {
				drawGradBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
			} else {
				drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
			}
			col := u.pal.Muted
			if isSel {
				col = u.pal.Accent
			}
			lo := op.Offset(image.Pt(gtx.Dp(11), gtx.Dp(7))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleButtonSec, col, text.Start, 1, lbl)
			lo.Pop()
			return layout.Dimensions{Size: image.Pt(mw, pillH)}
		})
		mo.Pop()
		mx += mw + gtx.Dp(8)
	}
	selCntTxt := u.tf("apps.selectedCount", len(r.appsSelected))
	selCntW := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, selCntTxt).Size.X
	if !compact && mx+selCntW+gtx.Dp(12) <= w-padH {
		co := op.Offset(image.Pt(w-padH-selCntW, y+gtx.Dp(8))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, selCntTxt)
		co.Pop()
	}
	y += pillH + gtx.Dp(8)

	// Clear dynamic explanation right below the mode pills describing what checkboxes currently do.
	modeDesc := u.t("apps.modeDescDisabled")
	switch r.appsMode {
	case profiles.AppSplitExclude:
		modeDesc = u.t("apps.modeDescExclude")
	case profiles.AppSplitInclude:
		modeDesc = u.t("apps.modeDescInclude")
	}
	descLines := 1
	if compact {
		descLines = 2
	}
	mdo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	mdg := gtx
	mdg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(38))}
	mdDims := layoutStyledText(mdg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, descLines, modeDesc)
	mdo.Pop()
	y += max(gtx.Dp(18), mdDims.Size.Y) + gtx.Dp(10)

	// Manual process/path input + Add button.
	addLbl := u.t("common.add")
	aw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, addLbl).Size.X + gtx.Dp(26)
	inH := gtx.Dp(34)
	edW := max(100, innerW-aw-gtx.Dp(8))
	drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+edW, y+inH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
	meo := op.Offset(image.Pt(padH+gtx.Dp(10), y+gtx.Dp(7))).Push(gtx.Ops)
	meg := gtx
	meg.Constraints = layout.Exact(image.Pt(max(40, edW-gtx.Dp(20)), inH-gtx.Dp(12)))
	med := theme.StyledEditor(u.mtheme, u.pal, &r.appsManualEd, u.t("apps.manualHint"))
	med.Font = theme.MonoRegular
	med.TextSize = 12
	med.Color = u.pal.Text
	med.HintColor = u.pal.Axis
	med.Layout(meg)
	meo.Pop()

	ao := op.Offset(image.Pt(padH+edW+gtx.Dp(8), y)).Push(gtx.Ops)
	ag := gtx
	ag.Constraints = layout.Exact(image.Pt(aw, inH))
	drawSecondaryGradButton(ag, u.shaper, u.pal, &r.appsManualAddBtn, "", addLbl, true, false)
	ao.Pop()
	y += inH + gtx.Dp(8)

	// Selected apps removable chips strip (when non-empty).
	if len(r.appsSelected) > 0 {
		for len(r.appsChipDel) < len(r.appsSelected) {
			r.appsChipDel = append(r.appsChipDel, widget.Clickable{})
		}
		cx := padH
		delAppIdx := -1
		for i, item := range r.appsSelected {
			if r.appsChipDel[i].Clicked(gtx) {
				delAppIdx = i
			}
			chipLbl := item + "  ×"
			cw := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, chipLbl).Size.X + gtx.Dp(16)
			if cx+cw > padH+innerW && cx > padH {
				break
			}
			co := op.Offset(image.Pt(cx, y)).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = layout.Exact(image.Pt(cw, gtx.Dp(26)))
			drawSecondaryGradButton(cg, u.shaper, u.pal, &r.appsChipDel[i], "", chipLbl, true, false)
			co.Pop()
			cx += cw + gtx.Dp(6)
		}
		if delAppIdx >= 0 && delAppIdx < len(r.appsSelected) {
			r.appsSelected = append(r.appsSelected[:delAppIdx], r.appsSelected[delAppIdx+1:]...)
			r.appsDirty = true
		}
		y += gtx.Dp(32)
	}

	// Search filter + Refresh button row.
	refLbl := u.t("apps.refresh")
	refW := min(innerW/2, measureSecondaryButtonWidth(gtx, u.shaper, "refresh", refLbl))
	sW := max(100, innerW-refW-gtx.Dp(8))
	drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+sW, y+inH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
	seo := op.Offset(image.Pt(padH+gtx.Dp(10), y+gtx.Dp(7))).Push(gtx.Ops)
	seg := gtx
	seg.Constraints = layout.Exact(image.Pt(max(40, sW-gtx.Dp(20)), inH-gtx.Dp(12)))
	sed := theme.StyledEditor(u.mtheme, u.pal, &r.appsSearchEd, u.t("apps.searchHint"))
	sed.Font = theme.SansRegular
	sed.TextSize = 13
	sed.Color = u.pal.Text
	sed.HintColor = u.pal.Axis
	sed.Layout(seg)
	seo.Pop()

	ro := op.Offset(image.Pt(padH+sW+gtx.Dp(8), y)).Push(gtx.Ops)
	rg := gtx
	rg.Constraints = layout.Exact(image.Pt(refW, inH))
	drawSecondaryGradButton(rg, u.shaper, u.pal, &r.appsRefreshBtn, "refresh", refLbl, !r.appsCatalogBusy, false)
	ro.Pop()
	y += inH + gtx.Dp(8)

	// Scrollable detected desktop apps list.
	errReserve := 0
	if r.appsErr != "" {
		errReserve = gtx.Dp(22)
	}
	listH := max(gtx.Dp(56), cardY+cardH-y-errReserve-gtx.Dp(10))
	listRect := image.Rect(padH, y, w-padH, y+listH)

	q := strings.ToLower(strings.TrimSpace(r.appsSearchEd.Text()))
	var filtered []platform.DesktopAppInfo
	seenInCatalog := make(map[string]bool, len(r.appsCatalog))
	for _, a := range r.appsCatalog {
		if k := strings.ToLower(appSelectionKey(a)); k != "" {
			seenInCatalog[k] = true
		}
		if q == "" ||
			strings.Contains(strings.ToLower(a.Name), q) ||
			strings.Contains(strings.ToLower(a.Executable), q) ||
			strings.Contains(strings.ToLower(a.Path), q) {
			filtered = append(filtered, a)
		}
	}
	// Include manually entered apps so users can pin them to a specific server too.
	for _, manual := range r.appsSelected {
		entry := strings.TrimSpace(manual)
		if entry == "" {
			continue
		}
		low := strings.ToLower(entry)
		if seenInCatalog[low] {
			continue
		}
		ma := platform.DesktopAppInfo{
			ID:         "manual:" + low,
			Name:       entry,
			Executable: entry,
		}
		already := false
		for _, a := range r.appsCatalog {
			if appMatchesEntry(entry, a) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		if q == "" || strings.Contains(low, q) {
			filtered = append(filtered, ma)
		}
	}

	if len(filtered) == 0 {
		eo := op.Offset(image.Pt(padH, y+gtx.Dp(12))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("apps.empty"))
		eo.Pop()
	} else {
		lClip := clip.Rect(listRect).Push(gtx.Ops)
		lo := op.Offset(listRect.Min).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(listRect.Size())
		r.appsList.Layout(lg, len(filtered), func(gtx layout.Context, i int) layout.Dimensions {
			app := filtered[i]
			key := app.ID
			if key == "" {
				key = appSelectionKey(app)
			}
			btn := ensureClickMap(r.appsRowClicks, key)
			if btn.Clicked(gtx) {
				u.toggleDesktopAppSelected(app)
				r.appsDirty = true
				gtx.Execute(op.InvalidateCmd{})
			}
			pinBtn := ensureClickMap(r.appsPinClicks, key)
			dropID := "apps-pin-" + key
			if pinBtn.Clicked(gtx) {
				u.toggleDropdown(dropID, gtx.Now)
			}

			checked := u.isDesktopAppSelected(app)
			pinnedID, pinnedName, isPinned := u.pinnedServerForApp(app)
			rowH := gtx.Dp(40)

			// Reserve right-hand slot for the per-app server pin dropdown (split hit region).
			pinH := gtx.Dp(28)
			pinY := (rowH - pinH) / 2
			pinLbl := u.t("apps.pinServerPlaceholder")
			if isPinned {
				pinLbl = pinnedName
			}
			pinW := min(gtx.Dp(168), max(gtx.Dp(108), measureSelectDropdownWidth(gtx, u.shaper, pinLbl)))
			if compact {
				pinW = min(gtx.Dp(128), max(gtx.Dp(92), innerW/3))
			}
			pinX := max(gtx.Dp(120), innerW-pinW-gtx.Dp(4))
			leftHitW := max(gtx.Dp(80), pinX-gtx.Dp(6))

			if checked {
				fillRRect(gtx.Ops, image.Rect(0, gtx.Dp(2), innerW, rowH-gtx.Dp(2)), gtx.Dp(8), u.pal.Selected)
			} else if btn.Hovered() || pinBtn.Hovered() {
				fillRRect(gtx.Ops, image.Rect(0, gtx.Dp(2), innerW, rowH-gtx.Dp(2)), gtx.Dp(8), u.pal.Hover)
			}

			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(leftHitW, rowH))
			btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
				semantic.Button.Add(gtx.Ops)
				semantic.SelectedOp(checked).Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)

				// Visual checkbox indicator.
				cbRect := image.Rect(gtx.Dp(6), (rowH-gtx.Dp(18))/2, gtx.Dp(24), (rowH+gtx.Dp(18))/2)
				if checked {
					fillRRect(gtx.Ops, cbRect, gtx.Dp(5), u.pal.Accent)
					co := op.Offset(image.Pt(cbRect.Min.X+gtx.Dp(2), cbRect.Min.Y+gtx.Dp(2))).Push(gtx.Ops)
					drawPMIcon(gtx, "check", unit.Dp(14), u.pal.InkOnAccent)
					co.Pop()
				} else {
					drawBorderedRRect(gtx.Ops, cbRect, gtx.Dp(5), hairline, u.pal.Strong, u.pal.Deep)
				}

				runBadgeW := 0
				if app.Running && !compact {
					runLbl := u.t("apps.runningBadge")
					runBadgeW = measureStyledText(gtx, u.shaper, pmStyleSmall, 1, runLbl).Size.X + gtx.Dp(14)
					bx := leftHitW - runBadgeW - gtx.Dp(4)
					if bx > gtx.Dp(150) {
						by := (rowH - gtx.Dp(22)) / 2
						drawBorderedRRect(gtx.Ops, image.Rect(bx, by, bx+runBadgeW, by+gtx.Dp(22)), gtx.Dp(6), hairline, u.pal.AccentEdge, u.pal.ActiveTop)
						rlo := op.Offset(image.Pt(bx+gtx.Dp(7), by+gtx.Dp(3))).Push(gtx.Ops)
						layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Accent, text.Start, 1, runLbl)
						rlo.Pop()
						runBadgeW += gtx.Dp(10)
					} else {
						runBadgeW = 0
					}
				}

				nameX := gtx.Dp(34)
				avail := max(60, leftHitW-nameX-runBadgeW-gtx.Dp(6))
				if compact {
					no := op.Offset(image.Pt(nameX, gtx.Dp(4))).Push(gtx.Ops)
					ng := gtx
					ng.Constraints = layout.Constraints{Max: image.Pt(avail, gtx.Dp(18))}
					layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, app.Name)
					no.Pop()
					if app.Executable != "" {
						eo := op.Offset(image.Pt(nameX, gtx.Dp(21))).Push(gtx.Ops)
						eg := gtx
						eg.Constraints = layout.Constraints{Max: image.Pt(avail, gtx.Dp(16))}
						layoutStyledText(eg, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, app.Executable)
						eo.Pop()
					}
				} else {
					nameW := min(gtx.Dp(220), avail/2)
					no := op.Offset(image.Pt(nameX, gtx.Dp(10))).Push(gtx.Ops)
					ng := gtx
					ng.Constraints = layout.Constraints{Max: image.Pt(nameW, gtx.Dp(20))}
					layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, app.Name)
					no.Pop()
					subTxt := app.Executable
					if app.Path != "" {
						subTxt = app.Executable + "  ·  " + app.Path
					}
					if subTxt != "" && avail-nameW-gtx.Dp(14) > gtx.Dp(50) {
						eo := op.Offset(image.Pt(nameX+nameW+gtx.Dp(10), gtx.Dp(11))).Push(gtx.Ops)
						eg := gtx
						eg.Constraints = layout.Constraints{Max: image.Pt(avail-nameW-gtx.Dp(14), gtx.Dp(18))}
						layoutStyledText(eg, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, subTxt)
						eo.Pop()
					}
				}
				return layout.Dimensions{Size: image.Pt(leftHitW, rowH)}
			})

			// Per-app server pin dropdown trigger on the right.
			po := op.Offset(image.Pt(pinX, pinY)).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Exact(image.Pt(pinW, pinH))
			pinBtn.Layout(pg, func(gtx layout.Context) layout.Dimensions {
				semantic.Button.Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				box := image.Rect(0, 0, pinW, pinH)
				borderCol := u.pal.Strong
				bgCol := u.pal.Deep
				txtCol := u.pal.Muted
				if isPinned {
					borderCol = u.pal.AccentEdge
					bgCol = u.pal.ActiveTop
					txtCol = u.pal.Accent
				} else if pinBtn.Hovered() {
					borderCol = u.pal.Edge
					bgCol = u.pal.Hover
					txtCol = u.pal.Text
				}
				drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, borderCol, bgCol)
				lo2 := op.Offset(image.Pt(gtx.Dp(9), (pinH-gtx.Dp(16))/2)).Push(gtx.Ops)
				lg2 := gtx
				lg2.Constraints = layout.Constraints{Max: image.Pt(max(24, pinW-gtx.Dp(28)), pinH)}
				layoutStyledText(lg2, u.shaper, pmStyleSmall, txtCol, text.Start, 1, pinLbl)
				lo2.Pop()
				co := op.Offset(image.Pt(pinW-gtx.Dp(19), (pinH-gtx.Dp(12))/2)).Push(gtx.Ops)
				drawPMIcon(gtx, "down", unit.Dp(12), txtCol)
				co.Pop()
				return layout.Dimensions{Size: image.Pt(pinW, pinH)}
			})
			po.Pop()

			if u.openDropdownID == dropID {
				rowTopLocal := listRect.Min.Y + (i-r.appsList.Position.First)*rowH - r.appsList.Position.Offset
				pinAnchorLocal := image.Rect(listRect.Min.X+pinX, rowTopLocal+pinY, listRect.Min.X+pinX+pinW, rowTopLocal+pinY+pinH)
				capturedApp := app
				items := []pmDropdownItem{
					{
						Label:    u.t("apps.pinServerDefault"),
						Selected: !isPinned,
						OnSelect: func() {
							u.setAppPinnedServer(gtx.Now, capturedApp, "", "")
						},
					},
				}
				for _, srv := range u.currentProfileServers(snap) {
					s := srv
					sel := isPinned && ((pinnedID != "" && pinnedID == s.ID) || strings.EqualFold(pinnedName, s.Name))
					items = append(items, pmDropdownItem{
						Label:    u.tf("routes.catchAllServer", s.Name),
						Selected: sel,
						OnSelect: func() {
							u.setAppPinnedServer(gtx.Now, capturedApp, s.ID, s.Name)
						},
					})
				}
				u.registerDropdownOverlay(dropID, pinAnchorLocal.Add(bodyOrigin), true, pinW, items)
			}

			if i < len(filtered)-1 {
				fillRect(gtx.Ops, image.Rect(0, rowH-hairline, innerW, rowH), u.pal.Line)
			}
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		})
		lo.Pop()
		lClip.Pop()
	}

	if r.appsErr != "" {
		relW := 0
		if r.appsConflict {
			relLbl := u.t("common.reload")
			relW = max(gtx.Dp(82), measureSecondaryButtonWidth(gtx, u.shaper, "refresh", relLbl))
			ro := op.Offset(image.Pt(padH+innerW-relW, cardY+cardH-gtx.Dp(26))).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(relW, gtx.Dp(24)))
			drawSecondaryGradButton(rg, u.shaper, u.pal, &r.reloadAppsBtn, "refresh", relLbl, true, false)
			ro.Pop()
			relW += gtx.Dp(10)
		}
		eo := op.Offset(image.Pt(padH, cardY+cardH-gtx.Dp(22))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-relW), gtx.Dp(20))}
		layoutStyledText(eg, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 1, r.appsErr)
		eo.Pop()
	}

	// Bottom-right Cancel / Save buttons.
	by := cardY + cardH + bottomGap
	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	sw := max(gtx.Dp(116), measureStyledText(gtx, u.shaper, pmStyleButton, 1, saveLbl).Size.X+gtx.Dp(28))
	cw := max(gtx.Dp(96), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, cancelLbl).Size.X+gtx.Dp(24))

	svo := op.Offset(image.Pt(w-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, bh))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, &r.appsSaveBtn, "", saveLbl, true, u.pal.Bg)
	svo.Pop()

	cno := op.Offset(image.Pt(w-sw-cw-gtx.Dp(10), by)).Push(gtx.Ops)
	cng := gtx
	cng.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cng, u.shaper, u.pal, &r.appsCancelBtn, "", cancelLbl, true, false)
	cno.Pop()
}
