package gui

import (
	"context"
	"fmt"
	"image"
	"math"
	"runtime"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/mascot"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// DesktopBackendExt is an optional extension interface implemented by LiveBackend
// and test mock backends, exposing live connections, shared server library CRUD,
// editable connection profiles, reusable rule sets, multi-mode import, native
// OS file dialog, and honest per-app split capability probing.
type DesktopBackendExt interface {
	Connections() []core.ConnectionRecord
	ListServers() []profiles.ServerMeta
	UpdateServerName(id, newName string) error
	DuplicateServer(id, newName string) error
	DeleteServer(id string, opts profiles.DeleteServerOptions) error
	InspectServerImpact(id string) profiles.ServerImpact
	ProbeServerByID(ctx context.Context, serverID string) error

	CreateProfile(spec profiles.ProfileSpec) (ProfileSummary, error)
	SaveProfile(id string, spec profiles.ProfileSpec) error
	DuplicateProfile(id string) (ProfileSummary, error)
	SaveProfileRoutes(id string, rules []profiles.RouteRule) error

	ListRuleSets() []profiles.RuleSet
	UpsertRuleSet(rs profiles.RuleSet) (profiles.RuleSet, error)
	InspectRuleSetImpact(id string) profiles.RuleSetImpact

	PreviewImport(raw []byte, allowExternal bool) profiles.ImportPreview
	ImportBundle(raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error)

	OpenProfileFile(ctx context.Context, title string) ([]byte, string, error)
	PerAppSupport() platform.PerAppSplitCapability
}

// =============================================================================
// Shoroh Mascot Bridge (internal/gui/mascot)
// =============================================================================

func (u *UI) initShoroh() {
	u.shoroh = mascot.NewShorohController()
	u.syncShorohFromPrefs()
}

func (u *UI) syncShorohFromPrefs() {
	if u.shoroh == nil {
		return
	}
	sh := u.prefs.Shoroh
	reduced := u.ReducedMotion || sh.ReducedMotion
	if u.shorohSyncedInit && u.shorohSyncedPrefs == sh && u.shorohSyncedReduced == reduced {
		return
	}
	u.shorohSyncedInit = true
	u.shorohSyncedPrefs = sh
	u.shorohSyncedReduced = reduced
	u.shoroh.ApplySettings(
		sh.Enabled,
		sh.RoamOutsideHeader,
		sh.CursorReaction,
		reduced,
		sh.AutonomousFreq,
		sh.PosX,
		sh.PosY,
		sh.HasCustomPos,
	)
}

func (u *UI) resetShorohPosition(now time.Time) {
	if u.shoroh != nil {
		u.shoroh.ResetPosition(now)
	}
	u.updatePrefs(func(s *settings.Settings) { s.Shoroh.ResetPosition() })
	u.shorohSyncedPrefs = u.prefs.Shoroh
	u.shorohSyncedInit = true
	u.showToast(now, u.t("shoroh.returned"))
}

func (u *UI) shorohEnabled() bool {
	if u.shoroh == nil {
		return false
	}
	return u.prefs.Shoroh.Enabled
}

// TriggerMascotDebugState invokes a named mascot behavior at 1x speed for QA / video recording (A6).
func (u *UI) TriggerMascotDebugState(name string, now time.Time) bool {
	u.frameMu.Lock()
	defer u.frameMu.Unlock()
	if u.shoroh == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	ok := u.shoroh.TriggerDebugState(name, now)
	if ok {
		u.nav.invalidatePending = true
	}
	return ok
}

// MascotMetrics returns the current mascot animation & physics frame telemetry.
func (u *UI) MascotMetrics() mascot.FrameMetrics {
	u.frameMu.Lock()
	defer u.frameMu.Unlock()
	if u.shoroh == nil {
		return mascot.FrameMetrics{}
	}
	return u.shoroh.Metrics()
}

// trackMascotWindowPointer passively observes cursor motion across the entire
// client window (using pointer.PassOp so zero clicks/inputs are ever intercepted)
// and releases gaze smoothly when the pointer leaves the window (A3).
func (u *UI) trackMascotWindowPointer(gtx layout.Context, winSize image.Point) {
	if winSize.X <= 0 || winSize.Y <= 0 {
		return
	}
	pass := pointer.PassOp{}.Push(gtx.Ops)
	area := clip.Rect(image.Rectangle{Max: winSize}).Push(gtx.Ops)
	event.Op(gtx.Ops, &u.mascotWinPtrTag)
	area.Pop()
	pass.Pop()

	pxPerDp := max(0.5, gtx.Metric.PxPerDp)
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &u.mascotWinPtrTag,
			Kinds:  pointer.Enter | pointer.Move | pointer.Leave,
		})
		if !ok {
			break
		}
		pe, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch pe.Kind {
		case pointer.Enter, pointer.Move:
			ptPx := image.Pt(int(math.Round(float64(pe.Position.X))), int(math.Round(float64(pe.Position.Y))))
			u.shoroh.OnWindowPointerMovePx(ptPx, pxPerDp, gtx.Now)
		case pointer.Leave:
			u.shoroh.OnWindowPointerLeave(gtx.Now)
		}
	}
}

// syncMascotNetworkEvents dispatches edge-triggered lag/drop/error/recover
// reactions to the mascot ONLY on state transitions (never repeating at 1Hz, A4).
func (u *UI) syncMascotNetworkEvents(snap core.Snapshot, now time.Time) {
	if u.shoroh == nil {
		return
	}
	u.shoroh.SetHasProfile(len(u.profiles) > 0, now)
	if !u.mascotNetInit {
		u.mascotNetInit = true
		u.mascotLastState = snap.State
		u.mascotLastErr = snap.LastError
		u.mascotLastFailures = uint64(snap.Counters.Failures)
		u.mascotLastCooling = snap.Counters.Cooling
		return
	}
	if snap.State == core.StateFailed && u.mascotLastState != core.StateFailed {
		u.shoroh.OnNetworkEvent("error", now)
		u.shoroh.TriggerScreenKnock(now)
	} else if snap.LastError != "" && snap.LastError != u.mascotLastErr {
		u.shoroh.OnNetworkEvent("error", now)
		u.shoroh.TriggerScreenKnock(now)
	} else if snap.Counters.Cooling > u.mascotLastCooling {
		u.shoroh.OnNetworkEvent("drop", now)
		u.shoroh.TriggerScreenKnock(now)
	} else if uint64(snap.Counters.Failures) > u.mascotLastFailures {
		u.shoroh.OnNetworkEvent("lag", now)
	} else if snap.State == core.StateRunning && (u.mascotLastState == core.StateFailed || (u.mascotLastCooling > 0 && snap.Counters.Cooling == 0)) {
		u.shoroh.OnNetworkEvent("recover", now)
	}
	if u.availableUpdate() != nil && !u.mascotUpdateNotified {
		u.mascotUpdateNotified = true
		u.shoroh.TriggerScreenKnock(now)
	}
	u.mascotLastState = snap.State
	u.mascotLastErr = snap.LastError
	u.mascotLastFailures = uint64(snap.Counters.Failures)
	u.mascotLastCooling = snap.Counters.Cooling
}

// triggerMascotScreenWipe plays the glass-wiping animation on connection check / cache / log clear.
func (u *UI) triggerMascotScreenWipe(now time.Time) {
	if u.shoroh != nil && u.prefs.Shoroh.Enabled {
		u.shoroh.TriggerScreenWipe(now)
	}
}

// SetMascotPrivacyMode toggles the mascot's hood-pull / scarf-wrap privacy visualization.
func (u *UI) SetMascotPrivacyMode(enabled bool, now time.Time) {
	u.frameMu.Lock()
	u.mascotPrivacyForced = enabled
	if u.shoroh != nil {
		u.shoroh.SetPrivacyMode(enabled, now)
	}
	u.frameMu.Unlock()
	u.invalidate()
}

// drawShorohWidget renders a clean, upright, distortion-free Settings preview
// mascot using isolated preview state and properly mapped local pointer coordinates.
func (u *UI) drawShorohWidget(gtx layout.Context, snap core.Snapshot, area image.Rectangle) bool {
	if u.shoroh == nil || !u.prefs.Shoroh.Enabled || area.Empty() {
		return false
	}
	u.syncShorohFromPrefs()
	u.shoroh.SetBackground(u.chrome.windowMode == app.Minimized)

	pxPerDp := max(0.5, gtx.Metric.PxPerDp)
	szPx := min(area.Dx(), area.Dy())
	szPx = max(gtx.Dp(96), min(szPx, gtx.Dp(188)))
	szDp := unit.Dp(float32(szPx) / pxPerDp)

	// Center preview cleanly inside area.
	sx := area.Min.X + (area.Dx()-szPx)/2
	sy := area.Min.Y + (area.Dy()-szPx)/2
	box := image.Rect(sx, sy, sx+szPx, sy+szPx)

	// Passive pointer tracking over the preview area mapped strictly to local [0..sizeDp].
	var localPtr *f32.Point
	if u.prefs.Shoroh.CursorReaction {
		trackArea := area.Inset(-gtx.Dp(40))
		pass := pointer.PassOp{}.Push(gtx.Ops)
		st := clip.Rect(trackArea).Push(gtx.Ops)
		event.Op(gtx.Ops, &u.mascotPreviewTag)
		st.Pop()
		pass.Pop()
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &u.mascotPreviewTag,
				Kinds:  pointer.Enter | pointer.Leave | pointer.Move,
			})
			if !ok {
				break
			}
			pe, ok := ev.(pointer.Event)
			if !ok {
				continue
			}
			switch pe.Kind {
			case pointer.Enter, pointer.Move:
				u.mascotPreviewPtr = f32.Pt(
					(pe.Position.X-float32(box.Min.X))/pxPerDp,
					(pe.Position.Y-float32(box.Min.Y))/pxPerDp,
				)
				u.mascotPreviewPtrOK = true
			case pointer.Leave:
				u.mascotPreviewPtrOK = false
			}
		}
		if u.mascotPreviewPtrOK {
			pt := u.mascotPreviewPtr
			localPtr = &pt
		}
	}

	off := op.Offset(box.Min).Push(gtx.Ops)
	mg := gtx
	mg.Constraints = layout.Exact(box.Size())
	_, anim := u.shoroh.DrawPreview(mg, szDp, gtx.Now, u.pal.IsLight, localPtr)
	off.Pop()
	return anim
}

// layoutShorohOverlay renders Shoroh on a dedicated free-roaming overlay layer
// above the inner Overview workspace (F06): honors SetPosition, RoamOutsideHeader
// (perching on panel borders, peeking from behind panels, returning home),
// mouse drag & drop + Escape cancel, safe visible clamping, avoid-rects for
// controls/inputs, tight silhouette hit-testing (never intercepting clicks outside
// Shoroh's own sprite), and zero redraws when disabled, reduced-motion, or minimized.
func (u *UI) layoutShorohOverlay(gtx layout.Context, snap core.Snapshot) bool {
	if u.shoroh == nil || !u.prefs.Shoroh.Enabled || u.shorohHomeRect.Empty() {
		return false
	}
	u.syncShorohFromPrefs()
	u.shoroh.SetBackground(u.chrome.windowMode == app.Minimized)
	u.shoroh.SetCoreState(string(snap.State), snap.State == core.StateFailed || snap.LastError != "", gtx.Now)
	u.syncMascotNetworkEvents(snap, gtx.Now)
	if hist := u.backend.TrafficHistory(); len(hist) > 0 {
		last := hist[len(hist)-1]
		u.shoroh.NotifyTraffic(int64(last.RxBps), int64(last.TxBps), gtx.Now)
	}

	pxPerDp := max(0.5, gtx.Metric.PxPerDp)
	area := u.shorohHomeRect
	// Smooth scaling in 64..180dp matching A2/U5 so mascot scales gently without sudden pop-out.
	szPx := min(area.Dx(), area.Dy())
	szPx = max(gtx.Dp(64), min(szPx, gtx.Dp(180)))
	szDp := unit.Dp(float32(szPx) / pxPerDp)

	// Server-selection globe cue when profile picker is active on Overview.
	globeAnchor := mascot.RectDpFromPx(area, pxPerDp)
	u.shoroh.SetServerSelectActive(u.overview.profileMenuOpen, globeAnchor, gtx.Now)
	u.shoroh.SetPrivacyMode(u.mascotPrivacyForced || u.backend.InMemoryOnly(), gtx.Now)

	// Default home placement matching desktop.png (right half of header art).
	sx := area.Max.X - szPx - gtx.Dp(12)
	if sx < area.Min.X {
		sx = area.Min.X + (area.Dx()-szPx)/2
	}
	sy := area.Min.Y + (area.Dy()-szPx)/2 - gtx.Dp(10)
	if sy < area.Min.Y-gtx.Dp(16) {
		sy = area.Min.Y - gtx.Dp(16)
	}
	fallbackBox := image.Rect(sx, sy, sx+szPx, sy+szPx)

	// Feed safe workspace bounds and panel borders to the kinematics engine.
	// Note: manual dragging is freely allowed ANYWHERE inside safeBounds (including over hero Connect/TUN/Proxy!).
	// In wide headers she stands beside the pouf. Narrow headers keep both
	// inside the art area, clear of the connection controls.
	standGap := min(szPx*3/5, max(0, sx-area.Min.X))
	standingBox := fallbackBox.Sub(image.Pt(standGap, 0))
	u.shoroh.SetHeaderBoundsPx(u.shorohSafeRect, standingBox, fallbackBox, pxPerDp)
	u.shoroh.SetPanelAnchorsPx(u.shorohPanelRects, pxPerDp)
	u.shoroh.SetAvoidRectsPx(u.shorohAvoidRects, pxPerDp)

	// Draw home-corner pouf BEFORE mascot + handle pouf click-to-sit.
	u.shoroh.DrawPoufPx(gtx.Ops, fallbackBox, u.pal.IsLight)
	poufRect := u.shoroh.PoufBoxPx(szDp, pxPerDp, fallbackBox)
	if !poufRect.Empty() && !u.shoroh.IsDragging() {
		pSt := clip.Rect(poufRect).Push(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		event.Op(gtx.Ops, &u.shorohTag)
		pSt.Pop()
	}

	boxPx := u.shoroh.ResolveBoxPx(szDp, pxPerDp, fallbackBox)
	hitBox := u.shoroh.InteractiveBoxPx(szDp, pxPerDp, fallbackBox)
	if hitBox.Empty() {
		hitBox = boxPx
	}

	// Register pointer filter ONLY on Shoroh's tight non-transparent sprite rect
	// (or full window while actively dragging) so transparent overlay space
	// NEVER intercepts clicks on panels, buttons, or editors below!
	if !hitBox.Empty() || u.shoroh.IsDragging() {
		inputRect := hitBox
		if u.shoroh.IsDragging() {
			inputRect = image.Rectangle{Max: gtx.Constraints.Max}
		}
		st := clip.Rect(inputRect).Push(gtx.Ops)
		if u.shoroh.IsDragging() {
			pointer.CursorGrabbing.Add(gtx.Ops)
		} else if u.prefs.Shoroh.CursorReaction && u.prefs.Shoroh.RoamOutsideHeader {
			pointer.CursorGrab.Add(gtx.Ops)
		} else {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		event.Op(gtx.Ops, &u.shorohTag)
		st.Pop()

		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &u.shorohTag,
				Kinds:  pointer.Enter | pointer.Leave | pointer.Move | pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
			})
			if !ok {
				break
			}
			pe, ok := ev.(pointer.Event)
			if !ok {
				continue
			}
			ptPx := image.Pt(int(math.Round(float64(pe.Position.X))), int(math.Round(float64(pe.Position.Y))))
			ptDp := f32.Pt(pe.Position.X/pxPerDp, pe.Position.Y/pxPerDp)
			switch pe.Kind {
			case pointer.Enter:
				u.shoroh.OnHover(true, gtx.Now)
			case pointer.Leave:
				if !u.shoroh.IsDragging() {
					u.shoroh.OnHover(false, gtx.Now)
				}
			case pointer.Move:
				nx := ((pe.Position.X-float32(boxPx.Min.X))/float32(max(1, boxPx.Dx())))*2 - 1
				ny := ((pe.Position.Y-float32(boxPx.Min.Y))/float32(max(1, boxPx.Dy())))*2 - 1
				u.shoroh.OnPointerMove(nx, ny, gtx.Now)
			case pointer.Press:
				if u.shoroh.HitTestPx(ptPx, szDp, pxPerDp, fallbackBox) {
					if pe.Buttons.Contain(pointer.ButtonSecondary) {
						u.resetShorohPosition(gtx.Now)
					} else if pe.Buttons.Contain(pointer.ButtonPrimary) {
						u.shorohPointerDown = true
						u.shorohDragged = false
						u.shorohDragOrigin = pe.Position
					}
				} else if pe.Buttons.Contain(pointer.ButtonPrimary) && u.shoroh.HitTestPoufPx(ptPx, szDp, pxPerDp, fallbackBox) {
					// The sprite's bounding rectangle may cover exposed cushion pixels.
					u.shoroh.OnPoufClick(gtx.Now)
				}
			case pointer.Drag:
				if u.shorohPointerDown && u.prefs.Shoroh.RoamOutsideHeader {
					dx := pe.Position.X - u.shorohDragOrigin.X
					dy := pe.Position.Y - u.shorohDragOrigin.Y
					if !u.shorohDragged && math.Hypot(float64(dx), float64(dy)) >= float64(gtx.Dp(5)) {
						if u.shoroh.BeginDrag(ptDp, gtx.Now) {
							u.shorohDragged = true
						}
					}
					if u.shorohDragged {
						u.shoroh.UpdateDrag(ptDp, gtx.Now)
					}
				}
			case pointer.Release:
				if u.shorohDragged {
					posX, posY, hasCustom := u.shoroh.EndDrag(gtx.Now)
					u.updatePrefs(func(s *settings.Settings) {
						s.Shoroh.PosX = posX
						s.Shoroh.PosY = posY
						s.Shoroh.HasCustomPos = hasCustom
					})
					u.shorohSyncedPrefs = u.prefs.Shoroh
					u.shorohSyncedInit = true
				} else if u.shorohPointerDown {
					u.shoroh.OnClick(gtx.Now)
				}
				u.shorohPointerDown = false
				u.shorohDragged = false
			case pointer.Cancel:
				if u.shorohDragged {
					u.shoroh.CancelDrag(gtx.Now)
				}
				u.shorohPointerDown = false
				u.shorohDragged = false
			}
		}
		// Refresh resolved box immediately after drag update so rendering tracks pointer zero-lag.
		boxPx = u.shoroh.ResolveBoxPx(szDp, pxPerDp, fallbackBox)
	}

	off := op.Offset(boxPx.Min).Push(gtx.Ops)
	mg := gtx
	mg.Constraints = layout.Exact(boxPx.Size())
	_, anim := u.shoroh.DrawWithTheme(mg, szDp, gtx.Now, u.pal.IsLight)
	off.Pop()
	return anim
}

// =============================================================================
// Workspace & Dock Layout Persistence (internal/settings/workspace.go)
// =============================================================================

func (u *UI) restoreWorkspacePrefs() {
	ws := u.prefs.Workspace
	u.nav.compactPref = ws.CompactSidebar
	if ws.SidebarWidthDp >= settings.MinSidebarWidthDp && ws.SidebarWidthDp <= settings.MaxSidebarWidthDp {
		u.nav.widthDp = float32(ws.SidebarWidthDp)
	}
	if ws.ChartPeriodSec == 60 || ws.ChartPeriodSec == 300 || ws.ChartPeriodSec == 900 {
		u.overview.chartPeriodSec = ws.ChartPeriodSec
	}
	if ws.ChartMetric == settings.ChartMetricStreams {
		u.overview.chartMetric = chartMetricStreams
	} else {
		u.overview.chartMetric = chartMetricTraffic
	}
	if ws.Dock.Root != nil || len(ws.Dock.HiddenPanels) > 0 {
		u.dock = dockFromSettings(ws.Dock)
	}
	if u.prefs.Shoroh.ReducedMotion {
		u.ReducedMotion = true
	}
}

func (u *UI) persistWorkspacePrefs() {
	compact := u.nav.compactPref
	sideWidth := int(math.Round(float64(u.nav.widthDp)))
	if sideWidth <= 0 {
		sideWidth = settings.DefaultSidebarWidthDp
	}
	period := u.overview.chartPeriodSec
	metric := settings.ChartMetricTraffic
	if u.overview.chartMetric == chartMetricStreams {
		metric = settings.ChartMetricStreams
	}
	dockCfg := dockToSettings(u.dock)
	u.prefs.Workspace.CompactSidebar = compact
	u.prefs.Workspace.SidebarWidthDp = sideWidth
	u.prefs.Workspace.ChartPeriodSec = period
	u.prefs.Workspace.ChartMetric = metric
	u.prefs.Workspace.Dock = dockCfg
	if updated, err := u.backend.UpdateSettings(func(s *settings.Settings) error {
		s.Workspace.CompactSidebar = compact
		s.Workspace.SidebarWidthDp = sideWidth
		s.Workspace.ChartPeriodSec = period
		s.Workspace.ChartMetric = metric
		s.Workspace.Dock = dockCfg.Clone()
		return nil
	}); err == nil {
		u.prefs = updated
	}
}

func dockToSettings(d *DockLayout) settings.DockLayout {
	if d == nil {
		return settings.DefaultDockLayout()
	}
	var conv func(n *DockNode) *settings.DockNode
	conv = func(n *DockNode) *settings.DockNode {
		if n == nil {
			return nil
		}
		if n.Split {
			axis := settings.DockSplitHorizontal
			if n.Vertical {
				axis = settings.DockSplitVertical
			}
			return &settings.DockNode{
				Kind:         settings.DockNodeSplit,
				Axis:         axis,
				Ratio:        float64(n.Ratio),
				DefaultRatio: float64(n.DefaultRatio),
				First:        conv(n.First),
				Second:       conv(n.Second),
			}
		}
		tabs := make([]string, 0, len(n.Panels))
		for _, p := range n.Panels {
			tabs = append(tabs, string(p))
		}
		active := ""
		if n.ActiveTab >= 0 && n.ActiveTab < len(tabs) {
			active = tabs[n.ActiveTab]
		}
		return &settings.DockNode{
			Kind:      settings.DockNodeTabs,
			Tabs:      tabs,
			ActiveTab: active,
		}
	}
	hidden := make([]string, 0, len(d.Hidden))
	for _, h := range d.Hidden {
		hidden = append(hidden, string(h))
	}
	compactActive := string(d.CompactActive)
	if compactActive == "" {
		compactActive = settings.PanelCharts
	}
	out := settings.DockLayout{
		Root:               conv(d.Root),
		HiddenPanels:       hidden,
		MaximizedPanel:     string(d.Maximized),
		CompactActivePanel: compactActive,
	}
	return out
}

func dockFromSettings(s settings.DockLayout) *DockLayout {
	idSeq := 0
	var conv func(n *settings.DockNode) *DockNode
	conv = func(n *settings.DockNode) *DockNode {
		if n == nil {
			return nil
		}
		idSeq++
		if n.Kind == settings.DockNodeSplit {
			return &DockNode{
				ID:           fmt.Sprintf("n-%d", idSeq),
				Split:        true,
				Vertical:     n.Axis == settings.DockSplitVertical,
				Ratio:        float32(n.Ratio),
				DefaultRatio: float32(n.DefaultRatio),
				First:        conv(n.First),
				Second:       conv(n.Second),
			}
		}
		panels := make([]PanelID, 0, len(n.Tabs))
		activeIdx := 0
		for i, t := range n.Tabs {
			panels = append(panels, PanelID(t))
			if t == n.ActiveTab {
				activeIdx = i
			}
		}
		return &DockNode{
			ID:        fmt.Sprintf("leaf-%d", idSeq),
			Panels:    panels,
			ActiveTab: activeIdx,
		}
	}
	hidden := make([]PanelID, 0, len(s.HiddenPanels))
	for _, h := range s.HiddenPanels {
		hidden = append(hidden, PanelID(h))
	}
	compactActive := PanelID(s.CompactActivePanel)
	if !isKnownPanel(compactActive) {
		compactActive = PanelCharts
	}
	dl := &DockLayout{
		Root:          conv(s.Root),
		Hidden:        hidden,
		Maximized:     PanelID(s.MaximizedPanel),
		CompactActive: compactActive,
	}
	dl.ValidateAndRepair()
	return dl
}

// =============================================================================
// DesktopBackendExt Dispatch Helpers (graceful fallback for minimal test fakes)
// =============================================================================

func (u *UI) extBackend() DesktopBackendExt {
	if ext, ok := u.backend.(DesktopBackendExt); ok {
		return ext
	}
	return nil
}

func (u *UI) backendConnections() []core.ConnectionRecord {
	if ext := u.extBackend(); ext != nil {
		return ext.Connections()
	}
	return nil
}

func (u *UI) backendListServers() []profiles.ServerMeta {
	if ext := u.extBackend(); ext != nil {
		return ext.ListServers()
	}
	// Derive non-secret fallback list from profile summaries if backend lacks ext.
	seen := make(map[string]bool)
	var out []profiles.ServerMeta
	for _, p := range u.profiles {
		for _, name := range p.ServerNames {
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, profiles.ServerMeta{ID: "srv-" + name, Name: name})
		}
	}
	return out
}

func (u *UI) backendUpdateServerName(id, newName string) error {
	if ext := u.extBackend(); ext != nil {
		return ext.UpdateServerName(id, newName)
	}
	return nil
}

func (u *UI) backendDuplicateServer(id, newName string) error {
	if ext := u.extBackend(); ext != nil {
		return ext.DuplicateServer(id, newName)
	}
	return nil
}

func (u *UI) backendDeleteServer(id string, opts profiles.DeleteServerOptions) error {
	if ext := u.extBackend(); ext != nil {
		return ext.DeleteServer(id, opts)
	}
	return nil
}

func (u *UI) backendInspectServerImpact(id string) profiles.ServerImpact {
	if ext := u.extBackend(); ext != nil {
		return ext.InspectServerImpact(id)
	}
	return profiles.ServerImpact{ServerID: id}
}

func (u *UI) backendProbeServerByID(ctx context.Context, serverID string) error {
	if ext := u.extBackend(); ext != nil {
		return ext.ProbeServerByID(ctx, serverID)
	}
	return nil
}

func (u *UI) backendCreateProfile(spec profiles.ProfileSpec) (string, error) {
	if ext := u.extBackend(); ext != nil {
		ps, err := ext.CreateProfile(spec)
		return ps.ID, err
	}
	return "", fmt.Errorf("create profile unavailable")
}

// VersionedProfileSaver is an optional interface implemented by LiveBackend
// for F02 optimistic revision checking on profile and route saves.
type VersionedProfileSaver interface {
	SaveProfileVersioned(id string, expectedVer uint64, spec profiles.ProfileSpec) error
	SaveProfileRoutesVersioned(id string, expectedVer uint64, rules []profiles.RouteRule) error
}

// RoutingBackendExt is an optional interface implemented by LiveBackend and
// test backends for Throne-style presets, RuleSet attachment/toggle, catch-all
// DefaultRouteAction, desktop per-app split tunneling, and rule-set file import.
type RoutingBackendExt interface {
	SaveProfileRoutingConfig(id string, expectedVer uint64, rules []profiles.RouteRule, defaultAction string) error
	SaveProfileAppSplit(id string, expectedVer uint64, appSplit profiles.AppSplitConfig) error
	ApplyRoutingPreset(profileID, presetID string) (ProfileSummary, error)
	AttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (ProfileSummary, profiles.RuleSet, error)
	SetRuleSetEnabled(ruleSetID string, enabled bool) (profiles.RuleSet, error)
	OpenRuleSetFile(ctx context.Context, title string) ([]byte, string, error)
	ListInstalledDesktopApps() []platform.DesktopAppInfo
}

func (u *UI) backendSaveProfile(id string, spec profiles.ProfileSpec) error {
	return u.backendSaveProfileVersioned(id, 0, spec)
}

func (u *UI) backendSaveProfileVersioned(id string, expectedVer uint64, spec profiles.ProfileSpec) error {
	if vs, ok := u.backend.(VersionedProfileSaver); ok {
		return vs.SaveProfileVersioned(id, expectedVer, spec)
	}
	if ext := u.extBackend(); ext != nil {
		return ext.SaveProfile(id, spec)
	}
	_, err := u.backend.RenameProfile(id, spec.Name)
	return err
}

func (u *UI) backendDuplicateProfile(id string) error {
	if ext := u.extBackend(); ext != nil {
		_, err := ext.DuplicateProfile(id)
		return err
	}
	return nil
}

func (u *UI) backendSaveProfileRoutes(id string, rules []profiles.RouteRule) error {
	return u.backendSaveProfileRoutesVersioned(id, 0, rules)
}

func (u *UI) backendSaveProfileRoutesVersioned(id string, expectedVer uint64, rules []profiles.RouteRule) error {
	if vs, ok := u.backend.(VersionedProfileSaver); ok {
		return vs.SaveProfileRoutesVersioned(id, expectedVer, rules)
	}
	if ext := u.extBackend(); ext != nil {
		return ext.SaveProfileRoutes(id, rules)
	}
	return nil
}

// RoutingV2BackendExt exposes R1–R3 decoupled routing layers, per-profile
// rule-set links, core-confirmed live atomic policy reload, active-session route
// evaluation, Throne Level-1 index sync, and legacy AntiZapret migration.
type RoutingV2BackendExt interface {
	ApplyRoutingLayer(profileID, presetID string, opts profiles.ApplyPresetOptions) (ProfileSummary, error)
	SetRoutingLayerEnabled(profileID, layerID string, enabled bool) (ProfileSummary, error)
	RemoveRoutingLayer(profileID, layerID string) (ProfileSummary, error)
	SetProfileRuleSetLink(profileID string, link profiles.ProfileRuleSetLink) (ProfileSummary, error)
	SetRuleSetGloballyDisabled(ruleSetID string, disabled bool) (profiles.RuleSet, profiles.RuleSetImpact, error)
	DuplicateRuleSetForEdit(ruleSetID, newName string) (profiles.RuleSet, error)
	ReloadActiveRouting(profileID string) (core.RoutingReloadResult, error)
	EvaluateActiveRoute(target core.RouteTarget) (core.RouteDecision, bool)
	SyncThroneProfileIndex(ctx context.Context, country string, opts profiles.ThroneIndexSyncOptions) (profiles.ThroneIndexSyncResult, error)
	MigrateLegacyAntiZapretSource(target string) (profiles.RuleSet, error)
}

func (u *UI) routingV2Backend() RoutingV2BackendExt {
	if ext, ok := u.backend.(RoutingV2BackendExt); ok {
		return ext
	}
	return nil
}

func (u *UI) backendApplyRoutingLayer(profileID, presetID string, opts profiles.ApplyPresetOptions) (ProfileSummary, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.ApplyRoutingLayer(profileID, presetID, opts)
	}
	return u.backendApplyRoutingPreset(profileID, presetID)
}

func (u *UI) backendSetRoutingLayerEnabled(profileID, layerID string, enabled bool) (ProfileSummary, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.SetRoutingLayerEnabled(profileID, layerID, enabled)
	}
	return ProfileSummary{}, fmt.Errorf("routing layers unavailable")
}

func (u *UI) backendRemoveRoutingLayer(profileID, layerID string) (ProfileSummary, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.RemoveRoutingLayer(profileID, layerID)
	}
	return ProfileSummary{}, fmt.Errorf("routing layers unavailable")
}

func (u *UI) backendDuplicateRuleSetForEdit(ruleSetID, newName string) (profiles.RuleSet, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.DuplicateRuleSetForEdit(ruleSetID, newName)
	}
	return profiles.RuleSet{}, fmt.Errorf("duplicate rule set unavailable")
}

func (u *UI) backendReloadActiveRouting(profileID string) (core.RoutingReloadResult, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.ReloadActiveRouting(profileID)
	}
	snap := u.backend.Snapshot()
	if snap.State == core.StateRunning && snap.ProfileID == profileID {
		return core.RoutingReloadResult{Status: core.RoutingStatusPendingApply}, nil
	}
	return core.RoutingReloadResult{Status: core.RoutingStatusSaved}, nil
}

func (u *UI) backendEvaluateActiveRoute(target core.RouteTarget) (core.RouteDecision, bool) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.EvaluateActiveRoute(target)
	}
	return core.RouteDecision{}, false
}

func (u *UI) backendSyncThroneProfileIndex(ctx context.Context, country string, opts profiles.ThroneIndexSyncOptions) (profiles.ThroneIndexSyncResult, error) {
	if sb, ok := u.backend.(interface {
		SyncThroneProfileIndex(context.Context, string, profiles.ThroneIndexSyncOptions) (profiles.ThroneIndexSyncResult, error)
	}); ok {
		return sb.SyncThroneProfileIndex(ctx, country, opts)
	}
	return profiles.ThroneIndexSyncResult{}, fmt.Errorf("throne index sync unavailable")
}

func (u *UI) backendMigrateLegacyAntiZapret(target string) (profiles.RuleSet, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.MigrateLegacyAntiZapretSource(target)
	}
	return profiles.RuleSet{}, fmt.Errorf("legacy migration unavailable")
}

func (u *UI) routingExtBackend() RoutingBackendExt {
	if ext, ok := u.backend.(RoutingBackendExt); ok {
		return ext
	}
	return nil
}

func (u *UI) backendSaveProfileRoutingConfig(id string, expectedVer uint64, rules []profiles.RouteRule, defaultAction string) error {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.SaveProfileRoutingConfig(id, expectedVer, rules, defaultAction)
	}
	return u.backendSaveProfileRoutesVersioned(id, expectedVer, rules)
}

func (u *UI) backendSaveProfileAppSplit(id string, expectedVer uint64, appSplit profiles.AppSplitConfig) error {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.SaveProfileAppSplit(id, expectedVer, appSplit)
	}
	return nil
}

func (u *UI) backendApplyRoutingPreset(profileID, presetID string) (ProfileSummary, error) {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.ApplyRoutingPreset(profileID, presetID)
	}
	return ProfileSummary{}, fmt.Errorf("routing presets unavailable")
}

func (u *UI) backendAttachRuleSetToProfile(profileID, ruleSetID string, attach bool) (ProfileSummary, profiles.RuleSet, error) {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.AttachRuleSetToProfile(profileID, ruleSetID, attach)
	}
	return ProfileSummary{}, profiles.RuleSet{}, fmt.Errorf("rule set attach unavailable")
}

func (u *UI) backendSetRuleSetEnabled(ruleSetID string, enabled bool) (profiles.RuleSet, error) {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.SetRuleSetEnabled(ruleSetID, enabled)
	}
	return profiles.RuleSet{}, fmt.Errorf("rule set toggle unavailable")
}

func (u *UI) backendSetProfileRuleSetLink(profileID string, link profiles.ProfileRuleSetLink) (ProfileSummary, error) {
	if ext := u.routingV2Backend(); ext != nil {
		return ext.SetProfileRuleSetLink(profileID, link)
	}
	// Fallback for lightweight test backends: attach/detach via legacy RuleSetIDs.
	if rext := u.routingExtBackend(); rext != nil {
		sum, _, err := rext.AttachRuleSetToProfile(profileID, link.RuleSetID, link.Enabled)
		return sum, err
	}
	return ProfileSummary{}, fmt.Errorf("rule set link unavailable")
}

func (u *UI) backendOpenRuleSetFile(ctx context.Context, title string) ([]byte, string, error) {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.OpenRuleSetFile(ctx, title)
	}
	return u.backendOpenProfileFile(ctx, title)
}

func (u *UI) backendListInstalledDesktopApps() []platform.DesktopAppInfo {
	if rext := u.routingExtBackend(); rext != nil {
		return rext.ListInstalledDesktopApps()
	}
	return platform.ListInstalledDesktopApps()
}

func (u *UI) backendListRuleSets() []profiles.RuleSet {
	if ext := u.extBackend(); ext != nil {
		return ext.ListRuleSets()
	}
	return profiles.BuiltinRuleSetTemplates()
}

func (u *UI) backendUpsertRuleSet(rs profiles.RuleSet) (profiles.RuleSet, error) {
	if ext := u.extBackend(); ext != nil {
		return ext.UpsertRuleSet(rs)
	}
	return rs, nil
}

func (u *UI) backendInspectRuleSetImpact(id string) profiles.RuleSetImpact {
	if ext := u.extBackend(); ext != nil {
		return ext.InspectRuleSetImpact(id)
	}
	return profiles.RuleSetImpact{RuleSetID: id}
}

// AsyncImportBackend is an optional context-aware extension implemented by
// LiveBackend and test doubles for non-blocking U2 import preview & save.
type AsyncImportBackend interface {
	PreviewImportContext(ctx context.Context, raw []byte, allowExternal bool) (profiles.ImportPreview, error)
	ImportBundleContext(ctx context.Context, raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error)
}

func (u *UI) backendPreviewImport(raw []byte, allowExternal bool) profiles.ImportPreview {
	if ext := u.extBackend(); ext != nil {
		return ext.PreviewImport(raw, allowExternal)
	}
	return profiles.PreviewImportRaw(raw, profiles.BundleImportOptions{AllowExternalListen: allowExternal})
}

func (u *UI) backendPreviewImportContext(ctx context.Context, raw []byte, allowExternal bool) (profiles.ImportPreview, error) {
	if ab, ok := u.backend.(AsyncImportBackend); ok {
		return ab.PreviewImportContext(ctx, raw, allowExternal)
	}
	if ctx != nil && ctx.Err() != nil {
		return profiles.ImportPreview{}, ctx.Err()
	}
	return u.backendPreviewImport(raw, allowExternal), nil
}

func (u *UI) backendImportBundle(raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	return u.backendImportBundleContext(context.Background(), raw, opts, forceMemory)
}

func (u *UI) backendImportBundleContext(ctx context.Context, raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	if ab, ok := u.backend.(AsyncImportBackend); ok {
		return ab.ImportBundleContext(ctx, raw, opts, forceMemory)
	}
	if ctx != nil && ctx.Err() != nil {
		return profiles.BundleImportResult{}, ctx.Err()
	}
	if ext := u.extBackend(); ext != nil {
		return ext.ImportBundle(raw, opts, forceMemory)
	}
	ps, err := u.backend.ImportProfile("", raw, opts.AllowExternalListen, forceMemory)
	if err != nil {
		return profiles.BundleImportResult{}, err
	}
	return profiles.BundleImportResult{
		CreatedProfiles:  []profiles.ProfileMeta{{ID: ps.ID, Name: ps.Name}},
		PrimaryProfileID: ps.ID,
		AddedServers:     make([]profiles.ServerMeta, max(1, ps.ServerCount)),
	}, nil
}

// DiagnosticExportBackend is an optional U4 extension implemented by LiveBackend
// and test doubles for interactive native Save-As diagnostic bundle exports.
type DiagnosticExportBackend interface {
	ExportDiagnosticBundleInteractive(ctx context.Context, diagText string, opts platform.SaveFileDialogOptions) (path string, content string, err error)
}

func (u *UI) backendOpenProfileFile(ctx context.Context, title string) ([]byte, string, error) {
	if ext := u.extBackend(); ext != nil {
		return ext.OpenProfileFile(ctx, title)
	}
	return platform.OpenProfileFileDialog(ctx, platform.FileDialogOptions{Title: title})
}

func (u *UI) backendPerAppSupport() platform.PerAppSplitCapability {
	if ext := u.extBackend(); ext != nil {
		return ext.PerAppSupport()
	}
	return platform.PerAppSplitCapability{
		Supported: false,
		Platform:  runtime.GOOS,
		Mechanism: "desktop",
		SummaryEN: "Per-app split tunneling is natively supported on Android VpnService; on desktop, use Local Proxy mode to route individual applications.",
		SummaryRU: "Выбор приложений поддерживается на Android через VpnService; на ПК используйте режим «Локальный» для маршрутизации отдельных приложений.",
	}
}
