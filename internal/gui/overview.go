package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

type chartMetricKind uint8

const (
	chartMetricTraffic chartMetricKind = iota
	chartMetricStreams
)

type connFilterKind uint8

const (
	connFilterAll connFilterKind = iota
	connFilterActive
	connFilterDirect
	connFilterProxied
)

type connSortKind uint8

const (
	connSortNewest connSortKind = iota
	connSortTraffic
	connSortHost
)

type overviewState struct {
	// Profile dropdown & right-click profile card & reconnect prompt.
	profileMenuOpen      bool
	profileCardOpen      bool
	profileCardID        string
	profileBtn           widget.Clickable
	profileRightTag      struct{}
	profileCardEditBtn   widget.Clickable
	profileCardCloseBtn  widget.Clickable
	profileDropClicks    []widget.Clickable
	profileDropRightTags []struct{}
	pendingSwitchID      string
	switchConfirmBtn     widget.Clickable
	switchCancelBtn      widget.Clickable

	// Mode sliding animation state.
	modeAnimFrom  float32
	modeAnimTo    float32
	modeAnimStart time.Time
	modeAnimInit  bool

	// Charts panel state.
	chartPeriodSec    int // 60, 300, 900
	chartPaused       bool
	chartPausedSnap   []logbuf.TrafficSample
	chartMetric       chartMetricKind
	chartServerFilter string // "" = all servers
	chartPeriodBtn    widget.Clickable
	chartPauseBtn     widget.Clickable
	chartMetricBtn    widget.Clickable
	chartServerBtn    widget.Clickable
	chartPlotTag      struct{}
	chartHovering     bool
	chartHoverX       float32

	// Statistics panel state.
	statsDetailed  bool
	statsDetailBtn widget.Clickable
	statsList      widget.List

	// Connections panel state.
	connSearchOpen   bool
	connSearchBtn    widget.Clickable
	connSearchEd     widget.Editor
	connPaused       bool
	connPausedSnap   []core.ConnectionRecord
	connFilter       connFilterKind
	connFilterBtn    widget.Clickable
	connSort         connSortKind
	connSortBtn      widget.Clickable
	connExpandedID   uint64
	connList         widget.List
	connRowClicks    map[uint64]*widget.Clickable
	connCopyBtn      widget.Clickable
	connDraftRuleBtn widget.Clickable

	// Logs panel state.
	logsToolbarOpen bool
	logsFilterBtn   widget.Clickable
	logsPaused      bool
	logsPausedSnap  []logbuf.Entry
	logsAutoFollow  bool
	logsLastCount   int
	logsLevel       int // 0=all, 1=info, 2=debug, 3=warn, 4=error
	logsLevelBtns   [5]widget.Clickable
	logsSearchEd    widget.Editor
	logsPauseBtn    widget.Clickable
	logsClearBtn    widget.Clickable
	logsCopyBtn     widget.Clickable
	logsExportBtn   widget.Clickable
	logsFollowBtn   widget.Clickable
	logsList        widget.List

	// Per-panel menu buttons & workspace context actions.
	panelMoreBtns   map[PanelID]*widget.Clickable
	panelMenuBtns   [10]widget.Clickable
	wsRestoreAllBtn widget.Clickable
	wsResetBtn      widget.Clickable
	wsCompactBtn    widget.Clickable
	wsBgTag         struct{}
	scrollList      widget.List // vertical scroll container on very compact heights
}

func (u *UI) initOverviewState() {
	o := &u.overview
	o.chartPeriodSec = 60
	o.logsAutoFollow = true
	o.statsList.Axis = layout.Vertical
	o.connList.Axis = layout.Vertical
	o.logsList.Axis = layout.Vertical
	o.scrollList.Axis = layout.Vertical
	o.connSearchEd.SingleLine = true
	o.connSearchEd.MaxLen = 120
	o.logsSearchEd.SingleLine = true
	o.logsSearchEd.MaxLen = 120
	o.connRowClicks = make(map[uint64]*widget.Clickable)
	o.panelMoreBtns = make(map[PanelID]*widget.Clickable)
	for _, pid := range allPanelIDs {
		o.panelMoreBtns[pid] = &widget.Clickable{}
	}
	u.dock = DefaultDockLayout()
}

func modeToIndex(m core.Mode) int {
	switch m {
	case core.ModeSystemProxy:
		return 1
	case core.ModeTUN:
		return 2
	default:
		return 0
	}
}

func indexToMode(i int) core.Mode {
	switch i {
	case 1:
		return core.ModeSystemProxy
	case 2:
		return core.ModeTUN
	default:
		return core.ModeLocal
	}
}

// layoutOverviewPage renders D1 (header, profile selector, mode slider, connect
// button, live Shoroh over topography) + D2 (4-panel dockable monitoring workspace).
func (u *UI) layoutOverviewPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) (animating bool) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(160, w-2*padH)

	// Note: processOverviewHeaderEvents runs in UI.Layout BEFORE sidebar & page
	// dispatch so navigating to Add Server takes effect on frame #1 (U2).
	u.processOverviewHeaderEvents(gtx, snap)
	if u.nav.active != PageOverview {
		return false
	}

	// Optional alert banner (Kill Switch, Restore Pending, Memory-only, Failed error).
	topY := gtx.Dp(48)
	if bp == bpCompact {
		topY = gtx.Dp(46)
	}
	if banner := u.currentBanner(snap); banner.show {
		bOff := op.Offset(image.Pt(padH, topY)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Constraints{Min: image.Pt(innerW, gtx.Dp(40)), Max: image.Pt(innerW, gtx.Dp(76))}
		bDims := u.layoutOverviewBanner(bg, banner)
		bOff.Pop()
		topY += bDims.Size.Y + gtx.Dp(10)
	}

	// Measure header controls first so mascot reserve scales smoothly from
	// actual remaining width instead of popping out abruptly at a fixed threshold (U5).
	btnLabel, btnIcon, _ := u.overviewPrimaryActionSpec(snap)
	btnW := max(gtx.Dp(PrimaryBtnW), measurePrimaryButtonWidth(gtx, u.shaper, btnIcon, btnLabel))
	modeLabels := [3]string{u.t("mode.local"), u.t("mode.proxy"), u.t("mode.tun")}
	modeW := measurePMModeTrackWidth(gtx, u.shaper, modeLabels)
	ctrlGap := gtx.Dp(16)
	inlineCtrlW := btnW + ctrlGap + modeW
	ctrlStacked := innerW < inlineCtrlW
	controlsNeedW := inlineCtrlW
	if ctrlStacked {
		controlsNeedW = min(innerW, max(btnW, modeW))
	}

	// Smooth mascot reserve: scale artW continuously down to 104dp whenever
	// genuine free header width exists to the right of controls (U5, A5).
	freeRightW := innerW - controlsNeedW - gtx.Dp(16)
	artW := 0
	if freeRightW >= gtx.Dp(104) {
		artW = min(gtx.Dp(444), freeRightW)
		topoH := gtx.Dp(160)
		if ctrlStacked {
			topoH = gtx.Dp(180)
		}
		topoRect := image.Rect(padH+innerW-artW, topY+gtx.Dp(4), padH+innerW, topY+gtx.Dp(4)+topoH)
		drawTopographyBg(gtx, u.pal, topoRect)
		u.shorohHomeRect = topoRect
	}

	// 1. Status line (dot + status label + uptime / local-mode note).
	curY := topY + gtx.Dp(8)
	headerLeftMaxW := innerW
	if artW > 0 {
		headerLeftMaxW = max(gtx.Dp(200), innerW-artW-gtx.Dp(12))
	}
	u.layoutOverviewStatusLine(gtx, snap, padH, curY, headerLeftMaxW)
	curY += gtx.Dp(26)

	// 2. Profile name (44/52 wide, 28/34 compact) + chevron + right-click card trigger.
	profH := u.layoutOverviewProfileHeader(gtx, snap, padH, curY, headerLeftMaxW, bp)
	curY += profH + gtx.Dp(18)

	// 3. Connect/Disconnect cream button + sliding Mode track.
	// Wrap ONLY based on actual measured content width, never prematurely on bpCompact (U5).
	ctrlH, ctrlAnim := u.layoutOverviewControlRow(gtx, snap, padH, curY, innerW, ctrlStacked, btnW, modeW)
	if ctrlAnim {
		animating = true
	}
	curY += ctrlH + gtx.Dp(20)

	// Optional inline reconnect confirmation when user picked another profile while running.
	if u.overview.pendingSwitchID != "" {
		swH := u.layoutProfileSwitchPrompt(gtx, padH, curY, innerW)
		curY += swH + gtx.Dp(12)
	}

	// Ensure default desktop workspace starts around y=234 on 1440x900 (no banner).
	minWsTop := gtx.Dp(234)
	if bp == bpWide && !u.currentBanner(snap).show && u.overview.pendingSwitchID == "" && curY < minWsTop {
		curY = minWsTop
	}

	// 4. Dockable Monitoring Workspace (y = curY .. h - botPad).
	// On very short windows, ensure usable panel height via vertical scroll (U5).
	botPad := gtx.Dp(ContentInset)
	if bp == bpCompact {
		botPad = gtx.Dp(16)
	}
	availWsH := h - curY - botPad
	minWsH := gtx.Dp(240)
	if availWsH < minWsH {
		// Short viewport: let workspace scroll vertically inside remaining height.
		scrollH := max(gtx.Dp(120), h-curY-botPad)
		sOff := op.Offset(image.Pt(padH, curY)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(innerW, scrollH))
		u.overview.scrollList.Layout(sg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			wsRect := image.Rect(0, 0, innerW, minWsH)
			if u.layoutDockWorkspace(gtx, snap, wsRect, bp) {
				animating = true
			}
			return layout.Dimensions{Size: image.Pt(innerW, minWsH)}
		})
		sOff.Pop()
	} else {
		wsRect := image.Rect(padH, curY, padH+innerW, curY+availWsH)
		if u.layoutDockWorkspace(gtx, snap, wsRect, bp) {
			animating = true
		}
	}

	// Observe presses above every panel, including lists, without blocking
	// their primary clicks. Use page coordinates even in the scrolling layout.
	wsRect := image.Rect(padH, curY, padH+innerW, h-botPad)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	bgArea := clip.Rect(wsRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &u.overview.wsBgTag)
	bgArea.Pop()
	pass.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &u.overview.wsBgTag,
			Kinds:  pointer.Press,
		})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok && pe.Buttons.Contain(pointer.ButtonSecondary) {
			u.dock.ctxOpen = true
			u.dock.ctxPos = image.Pt(int(pe.Position.X), int(pe.Position.Y))
			u.dock.menuOpen = ""
			u.overview.profileMenuOpen = false
			u.overview.profileCardOpen = false
			u.openDropdownID = ""
			u.popoverOpenedAt = gtx.Now
		}
	}

	// 5. Floating popovers rendered on top of workspace (Profile dropdown, Profile card, Panel menu, Context menu).
	u.layoutOverviewPopovers(gtx, snap, padH, topY+gtx.Dp(90), innerW)

	// Record full Overview workspace safe bounds so manual drag reaches anywhere
	// in the window (including over Connect / TUN / Proxy) and edge peeks align cleanly.
	u.shorohSafeRect = image.Rect(0, gtx.Dp(ChromeDragH), w, h)
	u.shorohAvoidRects = append(u.shorohAvoidRects,
		image.Rect(padH, topY, padH+min(innerW, controlsNeedW+gtx.Dp(12)), curY),
	)
	for _, pid := range allPanelIDs {
		if pr := u.dock.leafRects[pid]; !pr.Empty() {
			u.shorohPanelRects = append(u.shorohPanelRects, pr)
		}
	}

	return animating
}

func (u *UI) processOverviewHeaderEvents(gtx layout.Context, snap core.Snapshot) {
	if u.connectBtn.Clicked(gtx) {
		if len(u.profiles) == 0 && !isSessionLocked(snap.State) {
			u.openImportTabLocked()
		} else {
			u.triggerConnectAction(gtx.Now)
		}
	}
	locked := isSessionLocked(snap.State)
	for i := 0; i < 3; i++ {
		if u.modeSegmentBtns[i].Clicked(gtx) && !locked {
			u.selectModeAnimated(indexToMode(i), gtx.Now)
		}
	}
	if u.overview.profileBtn.Clicked(gtx) {
		if len(u.profiles) == 0 {
			u.openImportTabLocked()
		} else {
			u.overview.profileMenuOpen = !u.overview.profileMenuOpen
			u.popoverOpenedAt = gtx.Now
			u.overview.profileCardOpen = false
			u.dock.menuOpen = ""
			u.dock.ctxOpen = false
			u.openDropdownID = ""
		}
	}
	if u.overview.switchCancelBtn.Clicked(gtx) {
		u.overview.pendingSwitchID = ""
	}
	if u.overview.switchConfirmBtn.Clicked(gtx) && u.overview.pendingSwitchID != "" {
		targetID := u.overview.pendingSwitchID
		u.overview.pendingSwitchID = ""
		u.reconnectToProfile(targetID, gtx.Now)
	}
}

func (u *UI) selectModeAnimated(m core.Mode, now time.Time) {
	if m == u.selectedMode {
		return
	}
	prevIdx := float32(modeToIndex(u.selectedMode))
	u.SelectMode(m)
	if u.selectedMode == m && !u.ReducedMotion && !now.IsZero() {
		u.overview.modeAnimFrom = prevIdx
		u.overview.modeAnimTo = float32(modeToIndex(m))
		u.overview.modeAnimStart = now
		u.overview.modeAnimInit = true
	} else {
		u.overview.modeAnimTo = float32(modeToIndex(u.selectedMode))
		u.overview.modeAnimFrom = u.overview.modeAnimTo
		u.overview.modeAnimStart = time.Time{}
		u.overview.modeAnimInit = true
	}
}

func (u *UI) reconnectToProfile(profileID string, now time.Time) {
	u.activeProfileID = profileID
	u.routesPage.profileID = profileID
	u.reconnectNeeded = false
	u.persistSelection()
	mode := u.selectedMode
	elevCancelMsg := u.t("toast.elevationCancelled")
	go func() {
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = u.backend.StopSession(sctx)
		cancel()
		_, err := u.backend.StartSession(context.Background(), profileID, mode)
		if err != nil {
			if errors.Is(err, desktopshared.ErrElevationCancelled) {
				u.queueToastAsync(elevCancelMsg)
			} else {
				u.queueToastAsync(profiles.RedactError(err))
			}
		}
		u.invalidate()
	}()
	_ = now
}

func (u *UI) layoutOverviewBanner(gtx layout.Context, b bannerSpec) layout.Dimensions {
	w := gtx.Constraints.Max.X
	rad := gtx.Dp(InputRadius)
	hairline := max(1, gtx.Dp(1))

	if u.bannerActionBtn.Clicked(gtx) {
		switch b.kind {
		case "restore":
			if err := u.backend.RetryRestore(); err != nil {
				u.showToast(gtx.Now, u.t("toast.restoreFailed"))
			} else {
				u.showToast(gtx.Now, u.t("toast.restored"))
			}
		case "kill":
			u.disengageKillSwitchAsync()
		case "storage":
			if err := u.backend.RetrySecureStorage(); err != nil {
				u.showToast(gtx.Now, u.t("toast.storageStill"))
			} else {
				u.RefreshProfiles()
				u.showToast(gtx.Now, u.t("toast.storageActive"))
			}
		case "exposed":
			u.navigateLocked(PageProfiles)
		}
	}

	isDanger := b.kind == "restore" || b.kind == "kill"
	borderCol := u.pal.Warn
	bgCol := theme.LerpColor(u.pal.Panel, u.pal.Warn, 0.10)
	fgCol := u.pal.Warn
	if isDanger {
		borderCol = u.pal.DangerLine
		bgCol = u.pal.DangerBg
		fgCol = u.pal.Error
	}

	actW := 0
	if b.actionLbl != "" {
		am := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, b.actionLbl)
		actW = am.Size.X + gtx.Dp(28)
	}
	padH := gtx.Dp(14)
	padV := gtx.Dp(10)
	textW := max(80, w-2*padH-actW-gtx.Dp(12))
	tm := measureStyledText(gtx, u.shaper, pmStyleCaption, 2, b.message)
	h := max(gtx.Dp(42), tm.Size.Y+2*padV)

	drawBorderedRRect(gtx.Ops, image.Rect(0, 0, w, h), rad, hairline, borderCol, bgCol)

	off := op.Offset(image.Pt(padH, (h-tm.Size.Y)/2)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(textW, h)}
	layoutStyledText(tg, u.shaper, pmStyleCaption, fgCol, text.Start, 2, b.message)
	off.Pop()

	if b.actionLbl != "" {
		bh := gtx.Dp(30)
		boff := op.Offset(image.Pt(w-padH-actW, (h-bh)/2)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(actW, bh))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.bannerActionBtn, "", b.actionLbl, true, isDanger)
		boff.Pop()
	}

	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (u *UI) layoutOverviewStatusLine(gtx layout.Context, snap core.Snapshot, x, y, maxW int) {
	dotCol := u.pal.Disabled
	statusText := u.t("ov.statusIdle")
	metaText := ""

	switch snap.State {
	case core.StateRunning:
		dotCol = u.pal.Accent
		statusText = u.t("ov.statusConnected")
		if !snap.StartedAt.IsZero() {
			sec := int64(gtx.Now.Sub(snap.StartedAt).Seconds())
			if sec < 0 {
				sec = 0
			}
			metaText = theme.FormatUptime(sec)
		}
		if snap.Mode == core.ModeLocal {
			if metaText != "" {
				metaText += "  ·  "
			}
			metaText += u.t("ov.localOnlyHint")
		}
	case core.StateStarting:
		dotCol = u.pal.Warn
		statusText = u.t("ov.statusConnecting")
	case core.StateStopping:
		dotCol = u.pal.Warn
		statusText = u.t("ov.statusDisconnecting")
	case core.StateFailed:
		dotCol = u.pal.Error
		statusText = u.t("ov.statusError")
		if snap.LastError != "" {
			metaText = profiles.SanitizeText(snap.LastError)
		}
	default:
		if len(u.profiles) == 0 {
			statusText = u.t("ov.statusNoProfile")
		} else if avail := u.backend.CheckMode(u.selectedMode); !avail.Available {
			dotCol = u.pal.Warn
			statusText = u.t("ov.statusModeUnavailable")
			if avail.Reason != "" {
				metaText = avail.Reason
			}
		}
	}

	dotSz := gtx.Dp(8)
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, dotCol, clip.Ellipse(image.Rect(0, gtx.Dp(6), dotSz, gtx.Dp(6)+dotSz)).Op(gtx.Ops))

	st := pmStyleSection
	sm := measureStyledText(gtx, u.shaper, st, 1, statusText)
	sCol := u.pal.Muted
	if snap.State == core.StateRunning {
		sCol = u.pal.Accent
	} else if snap.State == core.StateFailed {
		sCol = u.pal.Error
	} else if dotCol == u.pal.Warn {
		sCol = u.pal.Warn
	}
	tx := dotSz + gtx.Dp(10)
	sOff := op.Offset(image.Pt(tx, 0)).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(max(60, maxW-tx), gtx.Dp(24))}
	layoutStyledText(sg, u.shaper, st, sCol, text.Start, 1, statusText)
	sOff.Pop()

	if metaText != "" {
		mx := tx + sm.Size.X + gtx.Dp(16)
		if mx < maxW-gtx.Dp(40) {
			mOff := op.Offset(image.Pt(mx, gtx.Dp(1))).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Constraints{Max: image.Pt(maxW-mx, gtx.Dp(24))}
			layoutStyledText(mg, u.shaper, pmStyleMonoStatus, u.pal.Muted, text.Start, 1, metaText)
			mOff.Pop()
		}
	}
	off.Pop()
}

func (u *UI) layoutOverviewProfileHeader(gtx layout.Context, snap core.Snapshot, x, y, maxW int, bp windowBreakpoint) int {
	// Never show a different profile name over a running session (D1 invariant).
	title := u.t("ov.selectProfile")
	displayID := u.activeProfileID
	if isSessionLocked(snap.State) && snap.ProfileName != "" {
		title = profiles.SanitizeText(snap.ProfileName)
		displayID = snap.ProfileID
	} else if p, ok := u.activeProfile(); ok {
		title = p.Name
		displayID = p.ID
	}

	style := pmStyleProfile
	if maxW < gtx.Dp(480) {
		style = pmStyleProfileSm
	}
	chevDp := unit.Dp(24)
	chevPx := gtx.Dp(chevDp)
	maxTitleW := max(120, maxW-chevPx-gtx.Dp(24))

	tm := measureStyledText(gtx, u.shaper, style, 1, title)
	titleW := min(tm.Size.X, maxTitleW)
	totalW := titleW + gtx.Dp(12) + chevPx
	h := max(tm.Size.Y, chevPx+gtx.Dp(8))

	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	// Right-click listener to open concise profile info card (no keys).
	if displayID != "" {
		rArea := clip.Rect(image.Rect(0, 0, totalW, h)).Push(gtx.Ops)
		event.Op(gtx.Ops, &u.overview.profileRightTag)
		rArea.Pop()
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &u.overview.profileRightTag,
				Kinds:  pointer.Press,
			})
			if !ok {
				break
			}
			if pe, ok := ev.(pointer.Event); ok && pe.Buttons.Contain(pointer.ButtonSecondary) {
				u.overview.profileCardOpen = true
				u.overview.profileCardID = displayID
				u.overview.profileMenuOpen = false
				u.popoverOpenedAt = gtx.Now
				u.openDropdownID = ""
			}
		}
	}

	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(totalW, h))
	u.overview.profileBtn.Layout(bg, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(title).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)

		col := u.pal.Text
		if u.overview.profileBtn.Hovered() {
			col = u.pal.Highlight
		}
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(titleW+4, h)}
		layoutStyledText(tg, u.shaper, style, col, text.Start, 1, title)

		cOff := op.Offset(image.Pt(titleW+gtx.Dp(10), (h-chevPx)/2+gtx.Dp(2))).Push(gtx.Ops)
		drawPMIcon(gtx, "down", chevDp, u.pal.Accent)
		cOff.Pop()
		return layout.Dimensions{Size: image.Pt(totalW, h)}
	})
	off.Pop()
	return h
}

func (u *UI) overviewPrimaryActionSpec(snap core.Snapshot) (label, icon string, enabled bool) {
	label = u.t("btn.connect")
	icon = "power"
	enabled = true
	switch snap.State {
	case core.StateRunning:
		label = u.t("btn.disconnect")
	case core.StateStarting:
		label = u.t("btn.cancel")
	case core.StateStopping:
		label = u.t("btn.stopping")
		enabled = false
	default:
		if len(u.profiles) == 0 {
			label = u.t("btn.addServer")
			icon = "add"
		} else if !u.backend.CheckMode(u.selectedMode).Available {
			enabled = false
		}
	}
	return label, icon, enabled
}

func (u *UI) layoutOverviewControlRow(gtx layout.Context, snap core.Snapshot, x, y, maxW int, stacked bool, btnW, modeW int) (int, bool) {
	animating := false
	btnH := gtx.Dp(ButtonH)

	btnLabel, btnIcon, btnEnabled := u.overviewPrimaryActionSpec(snap)
	if btnW <= 0 {
		btnW = max(gtx.Dp(PrimaryBtnW), measurePrimaryButtonWidth(gtx, u.shaper, btnIcon, btnLabel))
	}
	btnW = min(maxW, btnW)

	// Compute smooth sliding mode track animation position.
	effMode := u.effectiveMode(snap)
	targetIdx := float32(modeToIndex(effMode))
	if !u.overview.modeAnimInit {
		u.overview.modeAnimFrom = targetIdx
		u.overview.modeAnimTo = targetIdx
		u.overview.modeAnimInit = true
	}
	animPos := targetIdx
	if !u.overview.modeAnimStart.IsZero() && !u.ReducedMotion {
		const dur = 200 * time.Millisecond
		elapsed := gtx.Now.Sub(u.overview.modeAnimStart)
		if elapsed < dur {
			t := theme.EaseStandard(float32(elapsed) / float32(dur))
			animPos = u.overview.modeAnimFrom + (u.overview.modeAnimTo-u.overview.modeAnimFrom)*t
			animating = true
		} else {
			u.overview.modeAnimStart = time.Time{}
			u.overview.modeAnimFrom = u.overview.modeAnimTo
			animPos = u.overview.modeAnimTo
		}
	}

	modeLabels := [3]string{u.t("mode.local"), u.t("mode.proxy"), u.t("mode.tun")}
	modeEnabled := !isSessionLocked(snap.State)
	gap := gtx.Dp(16)

	if stacked {
		// U5: align wrapped button and mode track cleanly to one unified width.
		groupW := min(maxW, max(btnW, modeW))
		off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(groupW, btnH))
		drawCreamPrimaryButton(bg, u.shaper, u.pal, &u.connectBtn, btnIcon, btnLabel, btnEnabled, u.pal.Bg)
		off.Pop()

		moff := op.Offset(image.Pt(x, y+btnH+gtx.Dp(10))).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(groupW, btnH)}
		drawPMModeTrack(mg, u.shaper, u.pal, modeLabels, modeToIndex(effMode), animPos, &u.modeSegmentBtns, modeEnabled)
		moff.Pop()
		return 2*btnH + gtx.Dp(10), animating
	}

	// Side-by-side whenever actual measured controls fit cleanly (U5).
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(btnW, btnH))
	drawCreamPrimaryButton(bg, u.shaper, u.pal, &u.connectBtn, btnIcon, btnLabel, btnEnabled, u.pal.Bg)
	off.Pop()

	moff := op.Offset(image.Pt(x+btnW+gap, y)).Push(gtx.Ops)
	mg := gtx
	mg.Constraints = layout.Constraints{Max: image.Pt(max(200, maxW-btnW-gap), btnH)}
	drawPMModeTrack(mg, u.shaper, u.pal, modeLabels, modeToIndex(effMode), animPos, &u.modeSegmentBtns, modeEnabled)
	moff.Pop()
	return btnH, animating
}

func (u *UI) layoutProfileSwitchPrompt(gtx layout.Context, x, y, maxW int) int {
	targetName := u.overview.pendingSwitchID
	for _, p := range u.profiles {
		if p.ID == u.overview.pendingSwitchID {
			targetName = p.Name
			break
		}
	}
	h := gtx.Dp(48)
	hairline := max(1, gtx.Dp(1))
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	drawBorderedRRect(gtx.Ops, image.Rect(0, 0, maxW, h), gtx.Dp(InputRadius), hairline, u.pal.AccentEdge, u.pal.Panel)

	msg := u.tf("ov.switchRunningPrompt", u.loc.Quote(targetName))
	cancelLbl := u.t("common.cancel")
	reconnLbl := u.t("ov.reconnectNow")
	cm := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, cancelLbl)
	rm := measureStyledText(gtx, u.shaper, pmStyleButton, 1, reconnLbl)
	cw := cm.Size.X + gtx.Dp(24)
	rw := rm.Size.X + gtx.Dp(28)
	bh := gtx.Dp(32)
	by := (h - bh) / 2
	rx := maxW - gtx.Dp(10) - rw
	cx := rx - gtx.Dp(8) - cw

	tm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, msg)
	tOff := op.Offset(image.Pt(gtx.Dp(14), (h-tm.Size.Y)/2)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(max(60, cx-gtx.Dp(22)), h)}
	layoutStyledText(tg, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, msg)
	tOff.Pop()

	cOff := op.Offset(image.Pt(cx, by)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cg, u.shaper, u.pal, &u.overview.switchCancelBtn, "", cancelLbl, true, false)
	cOff.Pop()

	rOff := op.Offset(image.Pt(rx, by)).Push(gtx.Ops)
	rg := gtx
	rg.Constraints = layout.Exact(image.Pt(rw, bh))
	drawCreamPrimaryButton(rg, u.shaper, u.pal, &u.overview.switchConfirmBtn, "", reconnLbl, true, u.pal.Panel)
	rOff.Pop()

	off.Pop()
	return h
}

// layoutOverviewShoroh renders Shoroh over the topography area on the right side
// of the Overview header. Wired directly to internal/gui/mascot once landed.
func (u *UI) layoutOverviewShoroh(gtx layout.Context, snap core.Snapshot, topoRect image.Rectangle) bool {
	if !u.shorohEnabled() {
		return false
	}
	return u.drawShorohWidget(gtx, snap, topoRect)
}

// =============================================================================
// D2: Dockable Monitoring Workspace
// =============================================================================

func (u *UI) layoutDockWorkspace(gtx layout.Context, snap core.Snapshot, wsRect image.Rectangle, bp windowBreakpoint) (animating bool) {
	u.dock.ensureMaps()
	clear(u.dock.leafRects)

	// Case A: All panels hidden -> show friendly recovery card.
	visible := u.dock.VisiblePanels()
	if len(visible) == 0 {
		u.dock.CancelDrag()
		u.layoutEmptyDockCard(gtx, wsRect)
		return false
	}

	// Case B: One panel maximized to full workspace.
	if u.dock.Maximized != "" && !u.dock.IsHidden(u.dock.Maximized) {
		u.dock.CancelDrag()
		if u.layoutDockLeaf(gtx, snap, &DockNode{Panels: []PanelID{u.dock.Maximized}}, wsRect, true) {
			animating = true
		}
		return animating
	}

	// Case C: Narrow/compact screen -> temporary unified tabs without mutating u.dock.Root.
	if bp == bpCompact || u.dock.ShouldUseCompactTabs(gtx, wsRect.Size()) {
		u.dock.CancelDrag()
		activeIdx := slices.Index(visible, u.dock.CompactActive)
		if activeIdx < 0 {
			activeIdx = 0
			u.dock.CompactActive = visible[0]
		}
		tempLeaf := &DockNode{
			ID:        "compact-tabs",
			Panels:    visible,
			ActiveTab: activeIdx,
		}
		if u.layoutDockLeaf(gtx, snap, tempLeaf, wsRect, true) {
			animating = true
		}
		if tempLeaf.ActiveTab >= 0 && tempLeaf.ActiveTab < len(visible) {
			u.dock.CompactActive = visible[tempLeaf.ActiveTab]
		}
		return animating
	}

	// Case D: Full binary split/tab dock tree.
	var layoutChanged bool
	var walk func(n *DockNode, r image.Rectangle)
	walk = func(n *DockNode, r image.Rectangle) {
		if n == nil || r.Empty() {
			return
		}
		if !n.Split {
			if u.layoutDockLeaf(gtx, snap, n, r, false) {
				animating = true
			}
			return
		}
		first, divider, second := n.splitRects(r, gtx.Dp(PanelGap))
		walk(n.First, first)
		walk(n.Second, second)
		if u.dock.layoutSplitter(gtx, u.pal, n, divider, r) {
			layoutChanged = true
		}
	}
	walk(u.dock.Root, wsRect)

	// All leaves must be measured before resolving either hover or release.
	if u.handleDockDrag(gtx, wsRect) {
		layoutChanged = true
	}

	// Draw smooth animated drop-zone overlay + lifted floating dragged panel preview card.
	if u.drawDockDragOverlay(gtx, wsRect) {
		animating = true
	}

	if layoutChanged {
		u.persistWorkspacePrefs()
	}
	return animating
}

func (u *UI) layoutEmptyDockCard(gtx layout.Context, r image.Rectangle) {
	if u.overview.wsResetBtn.Clicked(gtx) {
		u.dock.Reset()
		u.persistWorkspacePrefs()
		return
	}
	if u.overview.wsRestoreAllBtn.Clicked(gtx) {
		u.dock.ShowAllPanels()
		u.persistWorkspacePrefs()
		return
	}
	drawPanelCard(gtx, u.pal, r)
	cx := r.Min.X + r.Dx()/2
	cy := r.Min.Y + r.Dy()/2
	msg := u.t("dock.allHidden")
	mm := measureStyledText(gtx, u.shaper, pmStyleSection, 1, msg)
	off := op.Offset(image.Pt(cx-mm.Size.X/2, cy-gtx.Dp(34))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Muted, text.Start, 1, msg)
	off.Pop()

	lbl := u.t("dock.restoreDefault")
	bm := measureStyledText(gtx, u.shaper, pmStyleButton, 1, lbl)
	bw := bm.Size.X + gtx.Dp(36)
	bh := gtx.Dp(40)
	boff := op.Offset(image.Pt(cx-bw/2, cy+gtx.Dp(4))).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(bw, bh))
	drawCreamPrimaryButton(bg, u.shaper, u.pal, &u.overview.wsResetBtn, "", lbl, true, u.pal.Panel)
	boff.Pop()
}

func (u *UI) dockDropZoneLabel(z DockDropZone) string {
	switch z {
	case DropCenter:
		return u.t("dock.zoneTab")
	case DropLeft:
		return u.t("dock.zoneLeft")
	case DropRight:
		return u.t("dock.zoneRight")
	case DropTop:
		return u.t("dock.zoneTop")
	case DropBottom:
		return u.t("dock.zoneBottom")
	default:
		return ""
	}
}

// drawDockDragOverlay renders both the smoothly animated drop-zone highlight
// (140ms glide between target rects + drop mode pill) AND a crisp elevated
// floating preview card of the dragged panel tracking the cursor smoothly.
func (u *UI) drawDockDragOverlay(gtx layout.Context, wsRect image.Rectangle) bool {
	d := u.dock
	if d == nil || !d.Dragging || d.DragPanel == "" {
		return false
	}
	animating := false
	reduced := u.ReducedMotion || u.prefs.Shoroh.ReducedMotion
	rad := gtx.Dp(PanelRadius)
	hairline := max(1, gtx.Dp(1))

	// 1. Smooth animated drop-zone highlight over hovered target leaf.
	if d.HoverTarget != "" && d.HoverZone != DropNone {
		pr := d.previewRect(wsRect, gtx.Dp(PanelGap))
		if !pr.Empty() {
			tgtMin := f32.Pt(float32(pr.Min.X), float32(pr.Min.Y))
			tgtMax := f32.Pt(float32(pr.Max.X), float32(pr.Max.Y))
			if !d.animPreviewValid || reduced || gtx.Now.IsZero() {
				d.animPreviewMin = tgtMin
				d.animPreviewMax = tgtMax
				d.animPreviewValid = true
				d.animPreviewLast = gtx.Now
			} else {
				dt := gtx.Now.Sub(d.animPreviewLast).Seconds()
				if dt < 0 {
					dt = 0
				} else if dt > 0.05 {
					dt = 0.05
				}
				d.animPreviewLast = gtx.Now
				k := float32(1 - math.Exp(-dt/0.036))
				d.animPreviewMin.X += (tgtMin.X - d.animPreviewMin.X) * k
				d.animPreviewMin.Y += (tgtMin.Y - d.animPreviewMin.Y) * k
				d.animPreviewMax.X += (tgtMax.X - d.animPreviewMax.X) * k
				d.animPreviewMax.Y += (tgtMax.Y - d.animPreviewMax.Y) * k
				if math.Abs(float64(tgtMin.X-d.animPreviewMin.X)) > 0.8 ||
					math.Abs(float64(tgtMin.Y-d.animPreviewMin.Y)) > 0.8 ||
					math.Abs(float64(tgtMax.X-d.animPreviewMax.X)) > 0.8 ||
					math.Abs(float64(tgtMax.Y-d.animPreviewMax.Y)) > 0.8 {
					animating = true
				}
			}
			ar := image.Rect(
				int(math.Round(float64(d.animPreviewMin.X))),
				int(math.Round(float64(d.animPreviewMin.Y))),
				int(math.Round(float64(d.animPreviewMax.X))),
				int(math.Round(float64(d.animPreviewMax.Y))),
			)
			fillRRect(gtx.Ops, ar, rad, theme.WithAlpha(u.pal.Accent, 0.14))
			drawRRectStroke(gtx.Ops, ar.Inset(1), rad, float32(max(2, gtx.Dp(2))), u.pal.Accent)

			// Centered drop-mode badge (e.g. "Вкладка" / "Слева" / "Справа").
			lbl := u.dockDropZoneLabel(d.HoverZone)
			if d.HoverTarget == dockWorkspace {
				if d.HoverZone == DropTop || d.HoverZone == DropBottom {
					lbl = u.t("dock.fullWidth")
				} else {
					lbl = u.t("dock.fullHeight")
				}
			}
			if lbl != "" && ar.Dx() >= gtx.Dp(90) && ar.Dy() >= gtx.Dp(48) {
				lm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, lbl)
				bw := lm.Size.X + gtx.Dp(20)
				bh := gtx.Dp(26)
				bx := ar.Min.X + (ar.Dx()-bw)/2
				by := ar.Min.Y + (ar.Dy()-bh)/2
				drawBorderedRRect(gtx.Ops, image.Rect(bx, by, bx+bw, by+bh), gtx.Dp(8), hairline, u.pal.AccentEdge, u.pal.Raised)
				lo := op.Offset(image.Pt(bx+gtx.Dp(10), by+(bh-lm.Size.Y)/2)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Accent, text.Start, 1, lbl)
				lo.Pop()
			}
		}
	} else {
		d.animPreviewValid = false
	}

	// 2. Floating lifted preview card of the dragged panel tracking DragPos smoothly.
	liftProg := popupAnimProgress(gtx, d.DragStartedAt, reduced)
	if liftProg < 1 {
		animating = true
	}
	cardW := gtx.Dp(300)
	cardH := gtx.Dp(126)
	cx := int(math.Round(float64(d.DragPos.X))) - gtx.Dp(32)
	cy := int(math.Round(float64(d.DragPos.Y))) - gtx.Dp(22)
	if cy+cardH > wsRect.Max.Y {
		cy = int(d.DragPos.Y) - cardH - gtx.Dp(12)
	}
	cx = clampInt(cx, gtx.Dp(8), max(gtx.Dp(8), gtx.Constraints.Max.X-cardW-gtx.Dp(8)))
	cy = clampInt(cy, gtx.Dp(42), max(gtx.Dp(42), gtx.Constraints.Max.Y-cardH-gtx.Dp(8)))
	cardR := image.Rect(cx, cy, cx+cardW, cy+cardH)

	shadowCol := color.NRGBA{R: 0, G: 0, B: 0, A: uint8(math.Round(108 * float64(liftProg)))}
	if u.pal.IsLight {
		shadowCol = color.NRGBA{R: 28, G: 22, B: 16, A: uint8(math.Round(48 * float64(liftProg)))}
	}
	fillRRect(gtx.Ops, image.Rect(cardR.Min.X-2, cardR.Min.Y+gtx.Dp(6), cardR.Max.X+2, cardR.Max.Y+gtx.Dp(8)), rad+1, shadowCol)
	drawBorderedRRect(gtx.Ops, cardR, rad, max(hairline, gtx.Dp(1)), scaleAlpha(u.pal.AccentEdge, liftProg), scaleAlpha(u.pal.Raised, 0.94*liftProg))

	// Card header: accent 6-dot grip + panel title.
	goff := op.Offset(image.Pt(cardR.Min.X+gtx.Dp(14), cardR.Min.Y+gtx.Dp(14))).Push(gtx.Ops)
	drawPMIcon(gtx, "grip", unit.Dp(16), scaleAlpha(u.pal.Accent, liftProg))
	goff.Pop()
	toff := op.Offset(image.Pt(cardR.Min.X+gtx.Dp(38), cardR.Min.Y+gtx.Dp(12))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, scaleAlpha(u.pal.Text, liftProg), text.Start, 1, u.panelTitle(d.DragPanel))
	toff.Pop()
	fillRect(gtx.Ops, image.Rect(cardR.Min.X+gtx.Dp(12), cardR.Min.Y+gtx.Dp(42), cardR.Max.X-gtx.Dp(12), cardR.Min.Y+gtx.Dp(42)+hairline), scaleAlpha(u.pal.Line, liftProg))

	// Keep the drop gestures visible even when the pointer is over the source.
	for i, key := range []string{"dock.hintPanel", "dock.hintWorkspace"} {
		off := op.Offset(image.Pt(cardR.Min.X+gtx.Dp(14), cardR.Min.Y+gtx.Dp(55)+i*gtx.Dp(30))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleSmall, scaleAlpha(u.pal.Text, liftProg), text.Start, 1, u.t(key))
		off.Pop()
	}

	return animating
}

func (u *UI) panelTitle(id PanelID) string {
	switch id {
	case PanelCharts:
		return u.t("panel.charts")
	case PanelStats:
		return u.t("panel.stats")
	case PanelConnections:
		return u.t("panel.connections")
	case PanelLogs:
		return u.t("panel.logs")
	default:
		return string(id)
	}
}

func (u *UI) layoutDockLeaf(gtx layout.Context, snap core.Snapshot, leaf *DockNode, r image.Rectangle, disableGrip bool) (animating bool) {
	if len(leaf.Panels) == 0 || r.Empty() {
		return false
	}
	// U3: process dock tab clicks BEFORE resolving activeID, drawing tab bars,
	// panel header tools, or panel content so frame #1 renders the selected tab!
	if len(leaf.Panels) > 1 {
		for i, pid := range leaf.Panels {
			if btn := u.dock.tabClicks[pid]; btn != nil && btn.Clicked(gtx) {
				leaf.ActiveTab = i
				if leaf.ID == "compact-tabs" {
					u.dock.CompactActive = pid
				} else {
					u.persistWorkspacePrefs()
				}
			}
		}
	}
	if leaf.ActiveTab < 0 || leaf.ActiveTab >= len(leaf.Panels) {
		leaf.ActiveTab = 0
	}
	activeID := leaf.Panels[leaf.ActiveTab]
	for _, p := range leaf.Panels {
		u.dock.leafRects[p] = r
	}

	// Draw 16dp-radius obsidian panel container (#111111, border #2A2A2A).
	drawPanelCard(gtx, u.pal, r)

	// Clip all interior drawing cleanly to the panel bounds.
	innerClip := clip.UniformRRect(r.Inset(1), max(0, gtx.Dp(PanelRadius)-1)).Push(gtx.Ops)
	off := op.Offset(r.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(r.Size())

	hdrH := gtx.Dp(52)
	extraTabH := 0
	if len(leaf.Panels) > 1 {
		// Measure actual inline tabs width + tools reserve to decide whether tabs move to top strip (U5).
		tabsNeedW := gtx.Dp(40)
		for _, pid := range leaf.Panels {
			m := measureStyledText(gtx, u.shaper, pmStyleTableBold, 1, u.panelTitle(pid))
			tabsNeedW += m.Size.X + gtx.Dp(20)
		}
		toolsReserve := gtx.Dp(220)
		if activeID == PanelConnections || activeID == PanelLogs {
			toolsReserve = gtx.Dp(96)
		}
		if r.Dx() < tabsNeedW+toolsReserve {
			extraTabH = gtx.Dp(38)
			hdrH = gtx.Dp(44)
			u.layoutCompactLeafTabBar(lg, leaf, r.Dx(), extraTabH)
		}
	}
	hOff := op.Offset(image.Pt(0, extraTabH)).Push(lg.Ops)
	u.layoutDockPanelHeader(lg, leaf, activeID, r.Add(image.Pt(0, extraTabH)), hdrH, disableGrip, extraTabH > 0)
	hOff.Pop()

	// Panel body starts below header.
	bodyTop := extraTabH + hdrH
	bodyRect := image.Rect(0, bodyTop, r.Dx(), r.Dy())
	boff := op.Offset(bodyRect.Min).Push(lg.Ops)
	bg := lg
	bg.Constraints = layout.Exact(bodyRect.Size())
	switch activeID {
	case PanelCharts:
		if u.layoutChartsBody(bg, snap) {
			animating = true
		}
	case PanelStats:
		u.layoutStatsBody(bg, snap)
	case PanelConnections:
		u.layoutConnectionsBody(bg, snap)
	case PanelLogs:
		u.layoutLogsBody(bg, snap)
	}
	boff.Pop()
	off.Pop()
	innerClip.Pop()

	// Dim source panel subtly while it is being dragged out so it visibly feels "lifted".
	if u.dock.Dragging && u.dock.DragPanel == activeID {
		fillRRect(gtx.Ops, r, gtx.Dp(PanelRadius), theme.WithAlpha(u.pal.Bg, 0.55))
		drawRRectStroke(gtx.Ops, r.Inset(1), gtx.Dp(PanelRadius), float32(max(1, gtx.Dp(1))), theme.WithAlpha(u.pal.Accent, 0.45))
	}
	// Smooth 160ms warm settle border pulse after dropping a panel into its new dock slot.
	if u.dock.DropFlashPanel == activeID && !u.dock.DropFlashAt.IsZero() && !gtx.Now.IsZero() {
		const flashDur = 160 * time.Millisecond
		el := gtx.Now.Sub(u.dock.DropFlashAt)
		if el >= 0 && el < flashDur && !(u.ReducedMotion || u.prefs.Shoroh.ReducedMotion) {
			alpha := 0.75 * (1 - easeOutCubic(float32(el)/float32(flashDur)))
			drawRRectStroke(gtx.Ops, r.Inset(1), gtx.Dp(PanelRadius), float32(max(2, gtx.Dp(2))), theme.WithAlpha(u.pal.Accent, alpha))
			animating = true
		} else {
			u.dock.DropFlashPanel = ""
		}
	}

	return animating
}

func (u *UI) layoutCompactLeafTabBar(gtx layout.Context, leaf *DockNode, w, h int) {
	hairline := max(1, gtx.Dp(1))
	pad := gtx.Dp(12)
	x := pad
	for i, pid := range leaf.Panels {
		btn := u.dock.tabClicks[pid]
		isAct := i == leaf.ActiveTab
		lbl := u.panelTitle(pid)
		st := pmStyleSmall
		col := u.pal.Muted
		if isAct {
			col = u.pal.Accent
		}
		m := measureStyledText(gtx, u.shaper, st, 1, lbl)
		tw := m.Size.X + gtx.Dp(12)
		if x+tw > w-pad && i > 0 {
			break
		}
		toff := op.Offset(image.Pt(x, gtx.Dp(4))).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Exact(image.Pt(tw, h-gtx.Dp(6)))
		if btn != nil {
			btn.Layout(tg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				lo := op.Offset(image.Pt(gtx.Dp(6), (h-gtx.Dp(6)-m.Size.Y)/2)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, st, col, text.Start, 1, lbl)
				lo.Pop()
				if isAct {
					fillRect(gtx.Ops, image.Rect(0, h-gtx.Dp(8), tw, h-gtx.Dp(6)), u.pal.Accent)
				}
				return layout.Dimensions{Size: image.Pt(tw, h-gtx.Dp(6))}
			})
		}
		toff.Pop()
		x += tw + gtx.Dp(4)
	}
	fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), u.pal.Line)
}

func (u *UI) layoutDockPanelHeader(
	gtx layout.Context,
	leaf *DockNode,
	activeID PanelID,
	globalRect image.Rectangle,
	hdrH int,
	disableGrip bool,
	tabsAbove bool,
) {
	w := gtx.Constraints.Max.X
	moreBtn := u.overview.panelMoreBtns[activeID]
	if moreBtn != nil && moreBtn.Clicked(gtx) {
		if u.dock.menuOpen == activeID {
			u.dock.menuOpen = ""
		} else {
			u.dock.menuOpen = activeID
			u.popoverOpenedAt = gtx.Now
		}
		u.dock.ctxOpen = false
		u.overview.profileMenuOpen = false
		u.overview.profileCardOpen = false
		u.openDropdownID = ""
	}

	// Keep the active tab draggable even when tabs occupy a separate strip.
	if !disableGrip {
		gripSz := gtx.Dp(20)
		gripRect := image.Rect(gtx.Dp(12), (hdrH-gripSz)/2, gtx.Dp(36), (hdrH+gripSz)/2)
		gArea := clip.Rect(gripRect).Push(gtx.Ops)
		pointer.CursorGrab.Add(gtx.Ops)
		event.Op(gtx.Ops, &u.dock.gripTags[activeID].tag)
		gArea.Pop()
		u.dock.gripTags[activeID].origin = globalRect.Min
		gripCol := u.pal.Muted
		if u.dock.Dragging && u.dock.DragPanel == activeID {
			gripCol = u.pal.Accent
		}
		goff := op.Offset(image.Pt(gtx.Dp(14), (hdrH-gtx.Dp(18))/2)).Push(gtx.Ops)
		drawPMIcon(gtx, "grip", unit.Dp(18), gripCol)
		goff.Pop()
	}

	// 2. Right-side header tools (right-aligned from w - 14dp).
	toolSz := gtx.Dp(ToolSize)
	toolY := (hdrH - toolSz) / 2
	curRight := w - gtx.Dp(14)
	if !disableGrip {
		curRight = max(curRight, gtx.Dp(38)+toolSz)
	}

	// `...` panel menu button (always rightmost).
	curRight -= toolSz
	if moreBtn != nil {
		moff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, moreBtn, "more", u.t("dock.panelMenu"), u.dock.menuOpen == activeID)
		moff.Pop()
	}

	// Keep the grip and menu usable even when a divider leaves a narrow pane.
	if !disableGrip && curRight < gtx.Dp(48)+toolSz {
		return
	}
	// Panel-specific header tool buttons matching desktop.png!
	switch activeID {
	case PanelCharts:
		if u.overview.chartPeriodBtn.Clicked(gtx) {
			u.toggleDropdown("chart-period", gtx.Now)
		}
		pLbl := u.chartPeriodLabel()
		// Measure across all period labels using shared dropdown metrics so "15 мин" NEVER clips.
		pw := gtx.Dp(92)
		for _, lbl := range []string{u.t("chart.1m"), u.t("chart.5m"), u.t("chart.15m")} {
			if mw := measureSelectDropdownWidth(gtx, u.shaper, lbl); mw > pw {
				pw = mw
			}
		}
		// Leave the grip accessible in narrow columns.
		pw = min(pw, max(gtx.Dp(32), curRight-gtx.Dp(48)))
		curRight -= gtx.Dp(8) + pw
		poff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(pw, toolSz))
		drawSelectDropdown(pg, u.shaper, u.pal, &u.overview.chartPeriodBtn, pLbl, true)
		poff.Pop()
		if u.openDropdownID == "chart-period" {
			anchor := image.Rect(globalRect.Min.X+curRight, globalRect.Min.Y+toolY, globalRect.Min.X+curRight+pw, globalRect.Min.Y+toolY+toolSz)
			periods := []struct {
				sec int
				lbl string
			}{
				{60, u.t("chart.1m")},
				{300, u.t("chart.5m")},
				{900, u.t("chart.15m")},
			}
			items := make([]pmDropdownItem, 0, len(periods))
			for _, per := range periods {
				sec := per.sec
				items = append(items, pmDropdownItem{
					Label:    per.lbl,
					Selected: u.overview.chartPeriodSec == sec,
					OnSelect: func() {
						u.overview.chartPeriodSec = sec
						u.persistWorkspacePrefs()
					},
				})
			}
			u.registerDropdownOverlay("chart-period", anchor, true, pw, items)
		}

		if u.overview.chartPauseBtn.Clicked(gtx) {
			u.overview.chartPaused = !u.overview.chartPaused
			if u.overview.chartPaused {
				u.overview.chartPausedSnap = u.backend.TrafficHistory()
			} else {
				u.overview.chartPausedSnap = nil
			}
		}
		pauseLbl := u.t("panel.pause")
		if u.overview.chartPaused {
			pauseLbl = u.t("panel.resume")
		}
		bm := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, pauseLbl)
		bw := bm.Size.X + gtx.Dp(26)
		if curRight-gtx.Dp(8)-bw > gtx.Dp(150) {
			curRight -= gtx.Dp(8) + bw
			boff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(bw, toolSz))
			drawSecondaryGradButton(bg, u.shaper, u.pal, &u.overview.chartPauseBtn, "", pauseLbl, true, false)
			boff.Pop()
		}
	case PanelStats:
		if u.overview.statsDetailBtn.Clicked(gtx) {
			u.overview.statsDetailed = !u.overview.statsDetailed
		}
		lbl := u.t("stats.details")
		if u.overview.statsDetailed {
			lbl = u.t("stats.compact")
		}
		dm := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl)
		dw := dm.Size.X + gtx.Dp(26)
		if curRight-gtx.Dp(8)-dw > gtx.Dp(160) {
			curRight -= gtx.Dp(8) + dw
			doff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(image.Pt(dw, toolSz))
			drawSecondaryGradButton(dg, u.shaper, u.pal, &u.overview.statsDetailBtn, "", lbl, true, false)
			doff.Pop()
		}
	case PanelConnections:
		if u.overview.connSearchBtn.Clicked(gtx) {
			u.overview.connSearchOpen = !u.overview.connSearchOpen
		}
		curRight -= gtx.Dp(6) + toolSz
		soff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &u.overview.connSearchBtn, "search", u.t("common.search"), u.overview.connSearchOpen)
		soff.Pop()
	case PanelLogs:
		if u.overview.logsFilterBtn.Clicked(gtx) {
			u.overview.logsToolbarOpen = !u.overview.logsToolbarOpen
		}
		curRight -= gtx.Dp(6) + toolSz
		foff := op.Offset(image.Pt(curRight, toolY)).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &u.overview.logsFilterBtn, "filter", u.t("logs.filter"), u.overview.logsToolbarOpen)
		foff.Pop()
	}

	// 3. Title (single panel) OR Inline Tabs. When tabsAbove is true, the tab strip
	// above replaces the standalone panel title (01-product.md D2 — never duplicate).
	if tabsAbove {
		return
	}
	titleX := gtx.Dp(40)
	availTitleW := curRight - titleX - gtx.Dp(8)
	if availTitleW < gtx.Dp(24) {
		return
	}
	if len(leaf.Panels) == 1 {
		title := u.panelTitle(activeID)
		tm := measureStyledText(gtx, u.shaper, pmStylePanelTitle, 1, title)
		toff := op.Offset(image.Pt(titleX, (hdrH-tm.Size.Y)/2)).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(availTitleW, hdrH)}
		layoutStyledText(tg, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, title)
		toff.Pop()
	} else {
		tx := titleX
		for i, pid := range leaf.Panels {
			btn := u.dock.tabClicks[pid]
			isAct := i == leaf.ActiveTab
			st := pmStyleTable
			col := u.pal.Muted
			if isAct {
				st = pmStyleTableBold
				col = u.pal.Accent
			}
			lbl := u.panelTitle(pid)
			m := measureStyledText(gtx, u.shaper, st, 1, lbl)
			tw := m.Size.X + gtx.Dp(16)
			if tx+tw > titleX+availTitleW && i > 0 {
				break
			}
			toff := op.Offset(image.Pt(tx, gtx.Dp(10))).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Exact(image.Pt(tw, gtx.Dp(32)))
			if btn != nil {
				btn.Layout(tg, func(gtx layout.Context) layout.Dimensions {
					pointer.CursorPointer.Add(gtx.Ops)
					if isAct {
						drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, tw, gtx.Dp(32)), gtx.Dp(ToolRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.ActiveTop, u.pal.ActiveBottom)
					} else if btn.Hovered() {
						fillRRect(gtx.Ops, image.Rect(0, 0, tw, gtx.Dp(32)), gtx.Dp(ToolRadius), u.pal.Hover)
					}
					lo := op.Offset(image.Pt(gtx.Dp(8), (gtx.Dp(32)-m.Size.Y)/2)).Push(gtx.Ops)
					layoutStyledText(gtx, u.shaper, st, col, text.Start, 1, lbl)
					lo.Pop()
					return layout.Dimensions{Size: image.Pt(tw, gtx.Dp(32))}
				})
			}
			toff.Pop()
			tx += tw + gtx.Dp(4)
		}
	}
}

func (u *UI) handleDockDrag(gtx layout.Context, ws image.Rectangle) (changed bool) {
	d := u.dock
	for _, id := range allPanelIDs {
		gs := d.gripTags[id]
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &gs.tag,
				Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
			})
			if !ok {
				break
			}
			pe := ev.(pointer.Event)
			switch pe.Kind {
			case pointer.Press:
				gs.pressed = pe.Buttons.Contain(pointer.ButtonPrimary)
			case pointer.Drag, pointer.Release:
				if !gs.pressed {
					continue
				}
				if pe.Kind == pointer.Drag && !d.Dragging {
					d.Dragging = true
					d.DragPanel = id
					d.DragStartedAt = gtx.Now
					d.animPreviewValid = false
				}
				if d.DragPanel == id {
					d.DragPos = pe.Position.Add(f32.Pt(float32(gs.origin.X), float32(gs.origin.Y)))
					d.HoverTarget, d.HoverZone = d.dropTarget(ws, gtx.Dp(24), d.DragPos)
					if pe.Kind == pointer.Release {
						if d.MovePanel(id, d.HoverTarget, d.HoverZone) {
							d.DropFlashPanel, d.DropFlashAt = id, gtx.Now
							changed = true
						}
						d.CancelDrag()
					}
					gtx.Execute(op.InvalidateCmd{})
				}
				gs.pressed = pe.Kind != pointer.Release
			case pointer.Cancel:
				if !gs.pressed {
					continue
				}
				gs.pressed = false
				if d.DragPanel == id {
					d.CancelDrag()
				}
			}
		}
	}
	return changed
}

func (d *DockLayout) dropTarget(ws image.Rectangle, edge int, pos f32.Point) (PanelID, DockDropZone) {
	pt := image.Pt(int(pos.X), int(pos.Y))
	// The outer strip and the adjacent padding split the entire tree.
	// Further inside, split one pane or merge into its center as a tab.
	if pt.In(ws.Inset(-edge)) && !pt.In(ws.Inset(edge)) && len(d.leafRects) > 1 {
		switch {
		case pt.Y >= ws.Max.Y-edge:
			return dockWorkspace, DropBottom
		case pt.Y < ws.Min.Y+edge:
			return dockWorkspace, DropTop
		case pt.X < ws.Min.X+edge:
			return dockWorkspace, DropLeft
		default:
			return dockWorkspace, DropRight
		}
	}
	for _, pid := range allPanelIDs {
		rect := d.leafRects[pid]
		if pid != d.DragPanel && pt.In(rect) {
			zone := computeDropZone(rect, pos)
			if zone == DropCenter && rect == d.leafRects[d.DragPanel] {
				return "", DropNone
			}
			return pid, zone
		}
	}
	return "", DropNone
}

func (u *UI) chartPeriodLabel() string {
	switch u.overview.chartPeriodSec {
	case 300:
		return u.t("chart.5m")
	case 900:
		return u.t("chart.15m")
	default:
		return u.t("chart.1m")
	}
}

// =============================================================================
// Panel 1: Charts (RX #EAE3D2, TX #E89B72, dashed grid, hover cursor, gaps)
// =============================================================================

func (u *UI) layoutChartsBody(gtx layout.Context, snap core.Snapshot) bool {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(PanelInset)

	// Metric & server selector chips (compact inline right of legend if space allows).
	if u.overview.chartMetricBtn.Clicked(gtx) {
		if u.overview.chartMetric == chartMetricTraffic {
			u.overview.chartMetric = chartMetricStreams
		} else {
			u.overview.chartMetric = chartMetricTraffic
		}
		u.persistWorkspacePrefs()
	}
	if u.overview.chartServerBtn.Clicked(gtx) {
		servers := u.currentProfileServerNames(snap)
		if len(servers) == 0 {
			u.overview.chartServerFilter = ""
		} else if u.overview.chartServerFilter == "" {
			u.overview.chartServerFilter = servers[0]
		} else {
			idx := slices.Index(servers, u.overview.chartServerFilter)
			if idx < 0 || idx+1 >= len(servers) {
				u.overview.chartServerFilter = ""
			} else {
				u.overview.chartServerFilter = servers[idx+1]
			}
		}
	}

	samples := u.backend.TrafficHistory()
	if u.overview.chartPaused {
		samples = u.overview.chartPausedSnap
	}

	// Slice to selected period window (1m / 5m / 15m).
	periodDur := time.Duration(u.overview.chartPeriodSec) * time.Second
	if periodDur <= 0 {
		periodDur = 60 * time.Second
	}
	var windowSamples []logbuf.TrafficSample
	endTime := gtx.Now
	if len(samples) > 0 {
		lastT := samples[len(samples)-1].Time
		if !lastT.IsZero() && (u.overview.chartPaused || lastT.After(endTime) || endTime.Sub(lastT) > 2*time.Second) {
			endTime = lastT
		}
		cutoff := endTime.Add(-periodDur)
		for _, s := range samples {
			if s.Time.IsZero() || !s.Time.Before(cutoff) {
				windowSamples = append(windowSamples, s)
			}
		}
	}

	// Compute current latest RX/TX rate for legend (from latest real sample, zero if none).
	var latestRxBps, latestTxBps float64
	if len(windowSamples) > 0 {
		last := windowSamples[len(windowSamples)-1]
		latestRxBps = last.RxBps
		latestTxBps = last.TxBps
	}

	// 1. Legend row (y = 10..34).
	legY := gtx.Dp(8)
	rxIconSz := gtx.Dp(16)
	off := op.Offset(image.Pt(padH, legY+gtx.Dp(2))).Push(gtx.Ops)
	drawPMIcon(gtx, "rx", unit.Dp(16), u.pal.Rx)
	off.Pop()

	rxTxt := u.t("chart.rx") + "  " + u.formatRate(latestRxBps)
	if u.overview.chartMetric == chartMetricStreams {
		rxTxt = u.t("chart.streams") + fmt.Sprintf("  %d", snap.Counters.ActiveStreams)
	}
	rxM := measureStyledText(gtx, u.shaper, pmStyleSection, 1, rxTxt)
	rxOff := op.Offset(image.Pt(padH+rxIconSz+gtx.Dp(6), legY)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Rx, text.Start, 1, rxTxt)
	rxOff.Pop()

	legendEndX := padH + rxIconSz + gtx.Dp(6) + rxM.Size.X
	wrappedLegend := false
	if u.overview.chartMetric == chartMetricTraffic {
		txTxt := u.t("chart.tx") + "  " + u.formatRate(latestTxBps)
		txM := measureStyledText(gtx, u.shaper, pmStyleSection, 1, txTxt)
		txNeedW := rxIconSz + gtx.Dp(6) + txM.Size.X
		txStartX := legendEndX + gtx.Dp(20)
		if txStartX+txNeedW <= w-padH {
			tio := op.Offset(image.Pt(txStartX, legY+gtx.Dp(2))).Push(gtx.Ops)
			drawPMIcon(gtx, "tx", unit.Dp(16), u.pal.Tx)
			tio.Pop()
			txOff := op.Offset(image.Pt(txStartX+rxIconSz+gtx.Dp(6), legY)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Tx, text.Start, 1, txTxt)
			txOff.Pop()
			legendEndX = txStartX + txNeedW
		} else {
			// Narrow viewport: wrap TX legend cleanly onto a second line so it never clips.
			wrappedLegend = true
			txY := legY + gtx.Dp(24)
			tio := op.Offset(image.Pt(padH, txY+gtx.Dp(2))).Push(gtx.Ops)
			drawPMIcon(gtx, "tx", unit.Dp(16), u.pal.Tx)
			tio.Pop()
			txOff := op.Offset(image.Pt(padH+rxIconSz+gtx.Dp(6), txY)).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Constraints{Max: image.Pt(max(40, w-2*padH-rxIconSz-gtx.Dp(6)), gtx.Dp(24))}
			layoutStyledText(tg, u.shaper, pmStyleSection, u.pal.Tx, text.Start, 1, txTxt)
			txOff.Pop()
		}
	}

	// Right-aligned compact metric & server toggle pills; wrap neatly to a second row when narrow (U5).
	srvLbl := u.t("chart.allServers")
	if u.overview.chartServerFilter != "" {
		srvLbl = u.overview.chartServerFilter
	}
	metLbl := u.t("chart.metricTraffic")
	if u.overview.chartMetric == chartMetricStreams {
		metLbl = u.t("chart.metricStreams")
	}
	sw := measureSecondaryButtonWidth(gtx, u.shaper, "", srvLbl)
	mw := measureSecondaryButtonWidth(gtx, u.shaper, "", metLbl)
	pillsWrapped := false
	if !wrappedLegend && legendEndX+gtx.Dp(16)+mw+gtx.Dp(8)+sw <= w-padH {
		pillX := w - padH - sw
		sOff := op.Offset(image.Pt(pillX, legY-gtx.Dp(4))).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(sw, gtx.Dp(28)))
		drawSecondaryGradButton(sg, u.shaper, u.pal, &u.overview.chartServerBtn, "", srvLbl, true, false)
		sOff.Pop()

		pillX -= gtx.Dp(8) + mw
		mOff := op.Offset(image.Pt(pillX, legY-gtx.Dp(4))).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(mw, gtx.Dp(28)))
		drawSecondaryGradButton(mg, u.shaper, u.pal, &u.overview.chartMetricBtn, "", metLbl, true, false)
		mOff.Pop()
	} else {
		pillsWrapped = true
		pillY := legY + gtx.Dp(28)
		if wrappedLegend {
			pillY = legY + gtx.Dp(52)
		}
		availPillW := max(80, w-2*padH)
		mwClamped := min(mw, availPillW)
		mOff := op.Offset(image.Pt(padH, pillY)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Exact(image.Pt(mwClamped, gtx.Dp(28)))
		drawSecondaryGradButton(mg, u.shaper, u.pal, &u.overview.chartMetricBtn, "", metLbl, true, false)
		mOff.Pop()

		if padH+mwClamped+gtx.Dp(8)+sw <= w-padH {
			sOff := op.Offset(image.Pt(padH+mwClamped+gtx.Dp(8), pillY)).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Exact(image.Pt(sw, gtx.Dp(28)))
			drawSecondaryGradButton(sg, u.shaper, u.pal, &u.overview.chartServerBtn, "", srvLbl, true, false)
			sOff.Pop()
		}
	}

	// 2. Plot area below legend/pills.
	plotTop := gtx.Dp(52)
	if wrappedLegend && pillsWrapped {
		plotTop = gtx.Dp(96)
	} else if wrappedLegend || pillsWrapped {
		plotTop = gtx.Dp(78)
	}

	// Empty state when no real samples exist (U5): never draw gridlines crossing
	// "Нет данных", keep a calm compact readable frame without bogus Y-axis ticks!
	if len(windowSamples) < 2 {
		availH := max(gtx.Dp(64), h-plotTop-gtx.Dp(16))
		boxH := min(availH, gtx.Dp(140))
		boxTop := plotTop + max(0, (availH-boxH)/2)
		emptyRect := image.Rect(padH, boxTop, max(padH+gtx.Dp(120), w-padH), boxTop+boxH)
		drawBorderedRRect(gtx.Ops, emptyRect, gtx.Dp(InputRadius), max(1, gtx.Dp(1)), u.pal.Hair, u.pal.Deep)

		emptyMsg := u.t("chart.noData")
		msgMaxW := max(80, emptyRect.Dx()-gtx.Dp(32))
		em := measureStyledText(gtx, u.shaper, pmStyleCaption, 2, emptyMsg)
		msgW := min(msgMaxW, em.Size.X)
		eOff := op.Offset(image.Pt(emptyRect.Min.X+(emptyRect.Dx()-msgW)/2, emptyRect.Min.Y+(emptyRect.Dy()-em.Size.Y)/2)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(msgMaxW, emptyRect.Dy()-gtx.Dp(12))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Muted, text.Middle, 2, emptyMsg)
		eOff.Pop()
		return false
	}

	axisLeftW := gtx.Dp(42)
	// Reserve a dedicated row above the top gridline for the Y-axis unit label
	// ("Мбит/с" / "Mbps") so it never collides with filter pills above or the
	// top numeric tick ("40") below (U5).
	unitY := plotTop
	if u.overview.chartMetric == chartMetricTraffic {
		plotTop += gtx.Dp(20)
	}
	plotBot := max(plotTop+gtx.Dp(60), h-gtx.Dp(30))
	plotLeft := padH + axisLeftW
	plotRight := max(plotLeft+gtx.Dp(80), w-padH)
	plotRect := image.Rect(plotLeft, plotTop, plotRight, plotBot)

	// Determine Y scale cleanly (nice rounded max in Mbps or Kbps or Streams).
	maxVal := 0.0
	if u.overview.chartMetric == chartMetricTraffic {
		for _, s := range windowSamples {
			if s.RxBps > maxVal {
				maxVal = s.RxBps
			}
			if s.TxBps > maxVal {
				maxVal = s.TxBps
			}
		}
	} else {
		maxVal = float64(max(4, snap.Counters.ActiveStreams))
	}
	yMax, yDiv := niceChartScale(maxVal, u.overview.chartMetric == chartMetricTraffic)

	// Draw unit hint cleanly above Y-axis so scale values are self-explanatory (U5).
	yUnit := ""
	if u.overview.chartMetric == chartMetricTraffic {
		if yDiv >= 100_000 {
			yUnit = u.t("unit.mbps")
		} else {
			yUnit = u.t("unit.kbps")
		}
	}
	if yUnit != "" {
		uOff := op.Offset(image.Pt(padH, unitY)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleAxis, u.pal.Axis, text.Start, 1, yUnit)
		uOff.Pop()
	}

	// Draw 5 horizontal dashed gridlines + Y labels.
	for i := 0; i <= 4; i++ {
		frac := float32(i) / 4.0
		gy := plotTop + int(math.Round(float64(plotRect.Dy())*float64(frac)))
		drawDashedHLine(gtx, plotLeft, plotRight, gy, u.pal.Grid)

		val := yMax * (1.0 - float64(frac))
		yLabel := formatAxisVal(val / yDiv)
		ym := measureStyledText(gtx, u.shaper, pmStyleAxis, 1, yLabel)
		yOff := op.Offset(image.Pt(plotLeft-gtx.Dp(8)-ym.Size.X, gy-ym.Size.Y/2)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleAxis, u.pal.Axis, text.Start, 1, yLabel)
		yOff.Pop()
	}

	// Shared bottom time axis labels (-60s, -45s, -30s, -15s, Now).
	timeLabels := u.chartTimeAxisLabels(u.overview.chartPeriodSec)
	for i, lbl := range timeLabels {
		frac := float32(i) / float32(len(timeLabels)-1)
		tx := plotLeft + int(math.Round(float64(plotRect.Dx())*float64(frac)))
		tm := measureStyledText(gtx, u.shaper, pmStyleAxis, 1, lbl)
		lx := tx - tm.Size.X/2
		if i == 0 {
			lx = plotLeft
		} else if i == len(timeLabels)-1 {
			lx = plotRight - tm.Size.X
		}
		tOff := op.Offset(image.Pt(lx, plotBot+gtx.Dp(8))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleAxis, u.pal.Axis, text.Start, 1, lbl)
		tOff.Pop()
	}

	// Hover cursor tracking over plotRect.
	pArea := clip.Rect(plotRect).Push(gtx.Ops)
	event.Op(gtx.Ops, &u.overview.chartPlotTag)
	pArea.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &u.overview.chartPlotTag,
			Kinds:  pointer.Move | pointer.Enter | pointer.Leave,
		})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok {
			switch pe.Kind {
			case pointer.Enter, pointer.Move:
				u.overview.chartHovering = true
				u.overview.chartHoverX = pe.Position.X
			case pointer.Leave:
				u.overview.chartHovering = false
			}
		}
	}

	// Draw RX (#EAE3D2) and TX (#E89B72) polylines (1.65dp stroke) with gap detection & 6dp end dots.
	strokeW := max(1.5, float32(gtx.Metric.PxPerDp)*1.65)
	startTime := endTime.Add(-periodDur)
	spanSec := periodDur.Seconds()
	if spanSec <= 0 {
		spanSec = 60
	}

	pointFor := func(t time.Time, val float64) f32.Point {
		elapsed := t.Sub(startTime).Seconds()
		fx := float32(elapsed / spanSec)
		if fx < 0 {
			fx = 0
		} else if fx > 1 {
			fx = 1
		}
		fy := float32(val / yMax)
		if fy < 0 {
			fy = 0
		} else if fy > 1 {
			fy = 1
		}
		return f32.Pt(
			float32(plotLeft)+fx*float32(plotRect.Dx()),
			float32(plotBot)-fy*float32(plotRect.Dy()),
		)
	}

	drawSeries := func(col color.NRGBA, valueOf func(logbuf.TrafficSample) float64) {
		var p clip.Path
		p.Begin(gtx.Ops)
		var lastPt f32.Point
		hasLast := false
		var prevT time.Time
		gapThresh := max(5*time.Second, periodDur/15)

		for i, s := range windowSamples {
			st := s.Time
			if st.IsZero() {
				st = startTime.Add(time.Duration(float64(i) / float64(max(1, len(windowSamples)-1)) * float64(periodDur)))
			}
			pt := pointFor(st, valueOf(s))
			if !hasLast || (!prevT.IsZero() && st.Sub(prevT) > gapThresh) {
				p.MoveTo(pt)
			} else {
				p.LineTo(pt)
			}
			prevT = st
			lastPt = pt
			hasLast = true
		}
		spec := p.End()
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: spec, Width: strokeW}.Op())

		if hasLast {
			dotD := gtx.Dp(6)
			dx := int(math.Round(float64(lastPt.X))) - dotD/2
			dy := int(math.Round(float64(lastPt.Y))) - dotD/2
			paint.FillShape(gtx.Ops, col, clip.Ellipse(image.Rect(dx, dy, dx+dotD, dy+dotD)).Op(gtx.Ops))
		}
	}

	if u.overview.chartMetric == chartMetricTraffic {
		drawSeries(u.pal.Tx, func(s logbuf.TrafficSample) float64 { return s.TxBps })
		drawSeries(u.pal.Rx, func(s logbuf.TrafficSample) float64 { return s.RxBps })
	} else {
		drawSeries(u.pal.Rx, func(_ logbuf.TrafficSample) float64 { return float64(snap.Counters.ActiveStreams) })
	}

	// Render hover time cursor + readout pill.
	if u.overview.chartHovering {
		hx := int(math.Round(float64(u.overview.chartHoverX)))
		if hx >= plotLeft && hx <= plotRight {
			fillRect(gtx.Ops, image.Rect(hx, plotTop, hx+max(1, gtx.Dp(1)), plotBot), u.pal.Edge)
			frac := float64(hx-plotLeft) / float64(max(1, plotRect.Dx()))
			hoverT := startTime.Add(time.Duration(frac * float64(periodDur)))
			nearest := windowSamples[0]
			bestDiff := math.Abs(nearest.Time.Sub(hoverT).Seconds())
			for _, s := range windowSamples[1:] {
				d := math.Abs(s.Time.Sub(hoverT).Seconds())
				if d < bestDiff {
					bestDiff = d
					nearest = s
				}
			}
			tip := fmt.Sprintf("%s  ↓ %s  ↑ %s", nearest.Time.Local().Format("15:04:05"), u.formatRate(nearest.RxBps), u.formatRate(nearest.TxBps))
			tm := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, tip)
			tw := tm.Size.X + gtx.Dp(16)
			th := gtx.Dp(26)
			tx := clampInt(hx-tw/2, plotLeft, max(plotLeft, plotRight-tw))
			ty := plotTop + gtx.Dp(4)
			drawBorderedRRect(gtx.Ops, image.Rect(tx, ty, tx+tw, ty+th), gtx.Dp(8), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.Bg)
			tOff := op.Offset(image.Pt(tx+gtx.Dp(8), ty+(th-tm.Size.Y)/2)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, u.pal.Text, text.Start, 1, tip)
			tOff.Pop()
		}
	}

	return false
}

func niceChartScale(maxVal float64, isTraffic bool) (yMax float64, unitDiv float64) {
	if !isTraffic {
		yMax = math.Ceil(max(4, maxVal*1.2)/4.0) * 4.0
		return yMax, 1.0
	}
	// Convert bytes/sec to Mbit/s or Kbit/s for crisp axis ticks.
	mbps := (maxVal * 8.0) / 1_000_000.0
	if mbps >= 1.0 {
		steps := []float64{2, 4, 8, 12, 20, 40, 80, 120, 200, 400, 1000, 2000}
		chosen := 120.0
		for _, s := range steps {
			if mbps*1.15 <= s {
				chosen = s
				break
			}
		}
		if mbps*1.15 > steps[len(steps)-1] {
			chosen = math.Ceil(mbps*1.15/100) * 100
		}
		return (chosen * 1_000_000.0) / 8.0, 1_000_000.0 / 8.0
	}
	kbps := (maxVal * 8.0) / 1_000.0
	chosen := 100.0
	for _, s := range []float64{20, 40, 80, 120, 200, 400, 800, 1000} {
		if kbps*1.15 <= s {
			chosen = s
			break
		}
	}
	return (chosen * 1_000.0) / 8.0, 1_000.0 / 8.0
}

func formatAxisVal(v float64) string {
	if v < 0.05 {
		return "0"
	}
	if v >= 10 || math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func (u *UI) chartTimeAxisLabels(periodSec int) [5]string {
	nowLbl := u.t("chart.now")
	if periodSec >= 300 {
		fmtMinSec := func(sec int) string {
			m := sec / 60
			s := sec % 60
			if s == 0 {
				return fmt.Sprintf("−%d %s", m, u.t("chart.unitMin"))
			}
			return fmt.Sprintf("−%d:%02d", m, s)
		}
		return [5]string{
			fmtMinSec(periodSec),
			fmtMinSec(periodSec * 3 / 4),
			fmtMinSec(periodSec / 2),
			fmtMinSec(periodSec / 4),
			nowLbl,
		}
	}
	unit := u.t("chart.unitSec")
	return [5]string{
		fmt.Sprintf("−60 %s", unit),
		fmt.Sprintf("−45 %s", unit),
		fmt.Sprintf("−30 %s", unit),
		fmt.Sprintf("−15 %s", unit),
		nowLbl,
	}
}

func (u *UI) formatRate(bytesPerSec float64) string {
	bits := bytesPerSec * 8.0
	if bits < 0 {
		bits = 0
	}
	sep := "."
	if u.loc.Lang == LangRU {
		sep = ","
	}
	var s string
	switch {
	case bits >= 1_000_000_000:
		s = fmt.Sprintf("%.1f %s", bits/1_000_000_000, u.t("unit.gbps"))
	case bits >= 1_000_000:
		s = fmt.Sprintf("%.1f %s", bits/1_000_000, u.t("unit.mbps"))
	case bits >= 1_000:
		s = fmt.Sprintf("%.1f %s", bits/1_000, u.t("unit.kbps"))
	default:
		s = fmt.Sprintf("%.0f %s", bits, u.t("unit.bps"))
	}
	if sep == "," {
		s = strings.ReplaceAll(s, ".", ",")
	}
	return s
}

// =============================================================================
// Panel 2: Statistics (Payload RX/TX, Active streams, Profile servers + Details)
// =============================================================================

type statRow struct {
	label  string
	value  string
	source string
}

func (u *UI) layoutStatsBody(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	hairline := max(1, gtx.Dp(1))

	cnt := snap.Counters
	if !isSessionLocked(snap.State) && u.hasRetained {
		cnt = u.retainedCnt
	}
	srvCount := 0
	if isSessionLocked(snap.State) && len(snap.Servers) > 0 {
		srvCount = len(snap.Servers)
	} else if p, ok := u.activeProfile(); ok {
		srvCount = p.ServerCount
	}

	rows := []statRow{
		{label: u.t("stats.received"), value: u.formatBytesLocalized(cnt.PayloadRxBytes), source: u.t("src.engine")},
		{label: u.t("stats.sent"), value: u.formatBytesLocalized(cnt.PayloadTxBytes), source: u.t("src.engine")},
		{label: u.t("stats.activeStreams"), value: fmt.Sprintf("%d", cnt.ActiveStreams), source: u.t("src.engine")},
		{label: u.t("stats.profileServers"), value: fmt.Sprintf("%d", srvCount), source: u.t("src.profile")},
	}

	if u.overview.statsDetailed {
		rows = append(rows,
			statRow{label: u.t("stats.wireRx"), value: u.formatBytesLocalized(cnt.TransportRxBytes), source: u.t("src.transport")},
			statRow{label: u.t("stats.wireTx"), value: u.formatBytesLocalized(cnt.TransportTxBytes), source: u.t("src.transport")},
			statRow{label: u.t("stats.poolConns"), value: fmt.Sprintf("%d", cnt.PoolConns), source: u.t("src.pool")},
			statRow{label: u.t("stats.failures"), value: fmt.Sprintf("%d", cnt.Failures), source: u.t("src.engine")},
		)
		if cnt.DirectUDPRxBytes > 0 || cnt.DirectUDPTxBytes > 0 {
			rows = append(rows, statRow{
				label:  u.t("stats.directUDP"),
				value:  u.formatBytesLocalized(cnt.DirectUDPRxBytes + cnt.DirectUDPTxBytes),
				source: u.t("src.udp"),
			})
		}
		for _, srv := range snap.Servers {
			st := u.t("srv.healthy")
			if srv.Cooling {
				st = u.t("srv.cooling")
			}
			rows = append(rows, statRow{
				label:  profiles.SanitizeText(srv.Name),
				value:  fmt.Sprintf("%s · %d", st, srv.ActiveStreams),
				source: u.t("src.server"),
			})
		}
	}

	rowH := gtx.Dp(58)
	if u.overview.statsDetailed {
		rowH = gtx.Dp(46)
	}
	listOff := op.Offset(image.Pt(padH, gtx.Dp(12))).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(max(80, w-2*padH), max(40, gtx.Constraints.Max.Y-gtx.Dp(20))))
	u.overview.statsList.Layout(lg, len(rows), func(gtx layout.Context, i int) layout.Dimensions {
		rw := gtx.Constraints.Max.X
		row := rows[i]
		fillRect(gtx.Ops, image.Rect(0, 0, rw, hairline), u.pal.Line)

		vm := measureStyledText(gtx, u.shaper, pmStyleStatVal, 1, row.value)
		vOff := op.Offset(image.Pt(max(0, rw-vm.Size.X), (rowH-vm.Size.Y)/2)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleStatVal, u.pal.Text, text.Start, 1, row.value)
		vOff.Pop()

		availL := max(40, rw-vm.Size.X-gtx.Dp(12))
		if u.overview.statsDetailed && row.source != "" {
			lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, row.label)
			lOff := op.Offset(image.Pt(0, gtx.Dp(6))).Push(gtx.Ops)
			lg2 := gtx
			lg2.Constraints = layout.Constraints{Max: image.Pt(availL, rowH)}
			layoutStyledText(lg2, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, row.label)
			lOff.Pop()

			sOff := op.Offset(image.Pt(0, gtx.Dp(6)+lm.Size.Y)).Push(gtx.Ops)
			sg2 := gtx
			sg2.Constraints = layout.Constraints{Max: image.Pt(availL, rowH)}
			layoutStyledText(sg2, u.shaper, pmStyleSmall, u.pal.Axis, text.Start, 1, row.source)
			sOff.Pop()
		} else {
			lm := measureStyledText(gtx, u.shaper, pmStyleStatLbl, 1, row.label)
			lOff := op.Offset(image.Pt(0, (rowH-lm.Size.Y)/2)).Push(gtx.Ops)
			lg2 := gtx
			lg2.Constraints = layout.Constraints{Max: image.Pt(availL, rowH)}
			layoutStyledText(lg2, u.shaper, pmStyleStatLbl, u.pal.Muted, text.Start, 1, row.label)
			lOff.Pop()
		}
		return layout.Dimensions{Size: image.Pt(rw, rowH)}
	})
	listOff.Pop()
}

func (u *UI) formatBytesLocalized(b int64) string {
	v, unitStr := theme.FormatBytes(b)
	if u.loc.Lang == LangRU {
		v = strings.ReplaceAll(v, ".", ",")
	}
	return v + " " + u.loc.Unit(unitStr)
}

// =============================================================================
// Panel 3: Connections (Virtualized live list + details + Create rule draft)
// =============================================================================

func (u *UI) layoutConnectionsBody(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(PanelInset)
	hairline := max(1, gtx.Dp(1))
	y := gtx.Dp(4)

	// Optional search/filter/sort/pause bar when search icon toggled.
	if u.overview.connSearchOpen {
		if u.overview.connFilterBtn.Clicked(gtx) {
			u.overview.connFilter = (u.overview.connFilter + 1) % 4
		}
		if u.overview.connSortBtn.Clicked(gtx) {
			u.overview.connSort = (u.overview.connSort + 1) % 3
		}
		barH := gtx.Dp(34)
		rowW := max(120, w-2*padH)
		fLbl := u.connFilterLabel()
		sLbl := u.connSortLabel()
		fm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, fLbl)
		sm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, sLbl)
		fw := fm.Size.X + gtx.Dp(18)
		sw := sm.Size.X + gtx.Dp(18)
		edW := max(80, rowW-fw-sw-gtx.Dp(12))

		eBox := image.Rect(padH, y, padH+edW, y+barH)
		drawBorderedRRect(gtx.Ops, eBox, gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
		eOff := op.Offset(image.Pt(padH+gtx.Dp(10), y+gtx.Dp(7))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, edW-gtx.Dp(20)), barH-gtx.Dp(12)))
		ed := theme.StyledEditor(u.mtheme, u.pal, &u.overview.connSearchEd, u.t("conn.searchHint"))
		ed.Font = theme.SansRegular
		ed.TextSize = 13
		ed.Color = u.pal.Text
		ed.HintColor = u.pal.Axis
		ed.Layout(eg)
		eOff.Pop()

		fOff := op.Offset(image.Pt(padH+edW+gtx.Dp(6), y)).Push(gtx.Ops)
		fg := gtx
		fg.Constraints = layout.Exact(image.Pt(fw, barH))
		drawSecondaryGradButton(fg, u.shaper, u.pal, &u.overview.connFilterBtn, "", fLbl, true, false)
		fOff.Pop()

		sOff := op.Offset(image.Pt(padH+edW+fw+gtx.Dp(12), y)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(sw, barH))
		drawSecondaryGradButton(sg, u.shaper, u.pal, &u.overview.connSortBtn, "", sLbl, true, false)
		sOff.Pop()
		y += barH + gtx.Dp(8)
	}

	// Fetch live (or paused) connections and apply search/filter/sort.
	raw := u.backendConnections()
	if u.overview.connPaused {
		raw = u.overview.connPausedSnap
	}
	query := strings.ToLower(strings.TrimSpace(u.overview.connSearchEd.Text()))
	conns := make([]core.ConnectionRecord, 0, len(raw))
	seenIDs := make(map[uint64]struct{}, len(raw))
	for _, c := range raw {
		if c.ID != 0 {
			if _, dup := seenIDs[c.ID]; dup {
				continue
			}
			seenIDs[c.ID] = struct{}{}
		}
		switch u.overview.connFilter {
		case connFilterActive:
			if !c.Active {
				continue
			}
		case connFilterDirect:
			if strings.ToLower(c.Outbound) != "direct" {
				continue
			}
		case connFilterProxied:
			if strings.ToLower(c.Outbound) == "direct" || strings.ToLower(c.Outbound) == "block" {
				continue
			}
		}
		if query != "" {
			hay := strings.ToLower(c.Destination + " " + c.DestIP + " " + c.Outbound + " " + c.Rule + " " + c.App)
			if !strings.Contains(hay, query) {
				continue
			}
		}
		conns = append(conns, c)
	}
	sort.SliceStable(conns, func(i, j int) bool {
		switch u.overview.connSort {
		case connSortTraffic:
			return (conns[i].RxBytes + conns[i].TxBytes) > (conns[j].RxBytes + conns[j].TxBytes)
		case connSortHost:
			return conns[i].Destination < conns[j].Destination
		default:
			if conns[i].Active != conns[j].Active {
				return conns[i].Active
			}
			return conns[i].StartedAt.After(conns[j].StartedAt)
		}
	})

	// Table header row: Destination | App (wide, R4) | Type | Server.
	innerW := max(120, w-2*padH)
	showAppCol := innerW >= gtx.Dp(460)
	colAppX := int(float32(innerW) * 0.36)
	colTypeX := int(float32(innerW) * 0.48)
	colSrvX := int(float32(innerW) * 0.64)
	if showAppCol {
		colTypeX = int(float32(innerW) * 0.58)
		colSrvX = int(float32(innerW) * 0.72)
	}
	hdrH := gtx.Dp(32)
	hOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, u.t("conn.colDest"))
	if showAppCol {
		ao := op.Offset(image.Pt(colAppX, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, u.t("conn.colApp"))
		ao.Pop()
	}
	to := op.Offset(image.Pt(colTypeX, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, u.t("conn.colType"))
	to.Pop()
	so := op.Offset(image.Pt(colSrvX, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, u.t("conn.colServer"))
	so.Pop()
	fillRect(gtx.Ops, image.Rect(0, hdrH-hairline, innerW, hdrH), u.pal.Line)
	hOff.Pop()
	y += hdrH

	if len(conns) == 0 {
		msg := u.t("conn.emptyIdle")
		if snap.State == core.StateRunning {
			msg = u.t("conn.emptyActive")
		}
		if query != "" {
			msg = u.t("conn.noMatches")
		}
		eOff := op.Offset(image.Pt(padH, y+gtx.Dp(20))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(48))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, msg)
		eOff.Pop()
		return
	}

	// Virtualized rows.
	listOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(innerW, max(40, h-y-gtx.Dp(12))))
	u.overview.connList.Layout(lg, len(conns), func(gtx layout.Context, i int) layout.Dimensions {
		c := conns[i]
		btn, ok := u.overview.connRowClicks[c.ID]
		if !ok {
			btn = &widget.Clickable{}
			u.overview.connRowClicks[c.ID] = btn
		}
		if btn.Clicked(gtx) {
			if u.overview.connExpandedID == c.ID {
				u.overview.connExpandedID = 0
			} else {
				u.overview.connExpandedID = c.ID
			}
		}

		rowH := gtx.Dp(38)
		expanded := u.overview.connExpandedID == c.ID
		totalH := rowH
		if expanded {
			totalH += gtx.Dp(82)
		}

		fg := u.pal.Text
		if !c.Active {
			fg = u.pal.Muted
		}
		outLbl := formatConnectionOutbound(u, c.Outbound)
		destLbl := profiles.SanitizeText(c.Destination)
		if destLbl == "" {
			destLbl = profiles.SanitizeText(c.DestIP)
		}
		if destLbl == "" {
			destLbl = "—"
		}
		protoLbl := strings.ToUpper(c.Network)
		if protoLbl == "" {
			protoLbl = "TCP"
		}

		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(innerW, rowH))
		btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			if btn.Hovered() || expanded {
				fillRect(gtx.Ops, image.Rect(0, 0, innerW, rowH), u.pal.Raised)
			}
			ty := gtx.Dp(9)
			destMaxW := colTypeX - gtx.Dp(8)
			if showAppCol {
				destMaxW = colAppX - gtx.Dp(8)
			}
			dOff := op.Offset(image.Pt(0, ty)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Constraints{Max: image.Pt(max(40, destMaxW), rowH)}
			layoutStyledText(dg, u.shaper, pmStyleTable, fg, text.Start, 1, destLbl)
			dOff.Pop()

			if showAppCol {
				appCell := profiles.SanitizeText(strings.TrimSpace(c.App))
				if appCell == "" {
					appCell = u.t("conn.appUnknown")
				}
				aOff := op.Offset(image.Pt(colAppX, ty)).Push(gtx.Ops)
				ag := gtx
				ag.Constraints = layout.Constraints{Max: image.Pt(max(36, colTypeX-colAppX-gtx.Dp(8)), rowH)}
				layoutStyledText(ag, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, appCell)
				aOff.Pop()
			}

			pOff := op.Offset(image.Pt(colTypeX, ty)).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Constraints{Max: image.Pt(max(30, colSrvX-colTypeX-gtx.Dp(8)), rowH)}
			layoutStyledText(pg, u.shaper, pmStyleTable, fg, text.Start, 1, protoLbl)
			pOff.Pop()

			sOff := op.Offset(image.Pt(colSrvX, ty)).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Constraints{Max: image.Pt(max(40, innerW-colSrvX), rowH)}
			layoutStyledText(sg, u.shaper, pmStyleTable, fg, text.Start, 1, outLbl)
			sOff.Pop()
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		})

		if expanded {
			u.layoutConnectionDetailDrawer(gtx, c, destLbl, rowH, innerW)
		}
		fillRect(gtx.Ops, image.Rect(0, totalH-hairline, innerW, totalH), u.pal.Line)
		return layout.Dimensions{Size: image.Pt(innerW, totalH)}
	})
	listOff.Pop()
}

func formatConnectionOutbound(u *UI, outbound string) string {
	outLbl := strings.TrimSpace(profiles.SanitizeText(outbound))
	switch {
	case outLbl == "":
		return "—"
	case strings.EqualFold(outLbl, "direct"):
		return u.t("conn.direct")
	case strings.EqualFold(outLbl, "block"):
		return u.t("conn.blocked")
	default:
		return outLbl
	}
}

func (u *UI) layoutConnectionDetailDrawer(gtx layout.Context, c core.ConnectionRecord, destLbl string, y, w int) {
	if u.overview.connCopyBtn.Clicked(gtx) {
		safe := fmt.Sprintf("%s:%d (%s -> %s)", destLbl, c.DestPort, strings.ToUpper(c.Network), formatConnectionOutbound(u, c.Outbound))
		gtx.Execute(clipboardWrite(safe))
		u.showToast(gtx.Now, u.t("toast.copied"))
	}
	if u.overview.connDraftRuleBtn.Clicked(gtx) {
		u.openRouteDraftFromConnection(c)
	}

	drawerH := gtx.Dp(80)
	fillRect(gtx.Ops, image.Rect(0, y, w, y+drawerH), u.pal.Deep)

	dur := time.Duration(0)
	if !c.StartedAt.IsZero() {
		end := gtx.Now
		if !c.Active && !c.ClosedAt.IsZero() {
			end = c.ClosedAt
		}
		if end.After(c.StartedAt) {
			dur = end.Sub(c.StartedAt).Round(time.Second)
		}
	}
	appLbl := strings.TrimSpace(c.App)
	if appLbl == "" {
		appLbl = u.t("conn.appUnknown")
	}
	ruleLbl := c.Rule
	if ruleLbl == "" {
		ruleLbl = c.Reason
	}
	if ruleLbl == "" {
		ruleLbl = "—"
	}
	line1 := fmt.Sprintf("%s: %d  ·  %s: %s  ·  %s: %s",
		u.t("conn.port"), c.DestPort,
		u.t("conn.app"), profiles.SanitizeText(appLbl),
		u.t("conn.duration"), dur.String(),
	)
	line2 := fmt.Sprintf("↓ %s  ↑ %s  ·  %s: %s",
		u.formatBytesLocalized(c.RxBytes),
		u.formatBytesLocalized(c.TxBytes),
		u.t("conn.rule"), profiles.SanitizeText(ruleLbl),
	)

	o1 := op.Offset(image.Pt(gtx.Dp(10), y+gtx.Dp(6))).Push(gtx.Ops)
	g1 := gtx
	g1.Constraints = layout.Constraints{Max: image.Pt(max(60, w-gtx.Dp(20)), gtx.Dp(20))}
	layoutStyledText(g1, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, line1)
	o1.Pop()

	o2 := op.Offset(image.Pt(gtx.Dp(10), y+gtx.Dp(26))).Push(gtx.Ops)
	g2 := gtx
	g2.Constraints = layout.Constraints{Max: image.Pt(max(60, w-gtx.Dp(20)), gtx.Dp(20))}
	layoutStyledText(g2, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, line2)
	o2.Pop()

	// Action buttons: Copy safe field + Create rule draft.
	bh := gtx.Dp(26)
	by := y + gtx.Dp(48)
	copyLbl := u.t("common.copy")
	draftLbl := u.t("conn.createRule")
	cm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, copyLbl)
	dm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, draftLbl)
	cw := cm.Size.X + gtx.Dp(22)
	dw := dm.Size.X + gtx.Dp(22)

	co := op.Offset(image.Pt(gtx.Dp(10), by)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cg, u.shaper, u.pal, &u.overview.connCopyBtn, "", copyLbl, true, false)
	co.Pop()

	do := op.Offset(image.Pt(gtx.Dp(18)+cw, by)).Push(gtx.Ops)
	dg := gtx
	dg.Constraints = layout.Exact(image.Pt(dw, bh))
	drawSecondaryGradButton(dg, u.shaper, u.pal, &u.overview.connDraftRuleBtn, "", draftLbl, true, false)
	do.Pop()
}

func (u *UI) connFilterLabel() string {
	switch u.overview.connFilter {
	case connFilterActive:
		return u.t("conn.filterActive")
	case connFilterDirect:
		return u.t("conn.direct")
	case connFilterProxied:
		return u.t("conn.filterProxied")
	default:
		return u.t("conn.filterAll")
	}
}

func (u *UI) connSortLabel() string {
	switch u.overview.connSort {
	case connSortTraffic:
		return u.t("conn.sortTraffic")
	case connSortHost:
		return u.t("conn.sortHost")
	default:
		return u.t("conn.sortNewest")
	}
}

// =============================================================================
// Panel 4: Logs (INFO/DEBUG/WARN/ERROR color + text, pin-to-bottom auto-scroll)
// =============================================================================

var overviewLogLevels = [5]string{"", "info", "debug", "warn", "error"}

func (u *UI) layoutLogsBody(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))
	y := gtx.Dp(4)

	// Expandable filter / search / pause / clear / copy / export toolbar.
	if u.overview.logsToolbarOpen {
		for i := range overviewLogLevels {
			if u.overview.logsLevelBtns[i].Clicked(gtx) {
				u.overview.logsLevel = i
			}
		}
		if u.overview.logsPauseBtn.Clicked(gtx) {
			u.overview.logsPaused = !u.overview.logsPaused
			if u.overview.logsPaused {
				u.overview.logsPausedSnap = u.backend.Logs(overviewLogLevels[u.overview.logsLevel], strings.TrimSpace(u.overview.logsSearchEd.Text()))
			} else {
				u.overview.logsPausedSnap = nil
			}
		}
		if u.overview.logsClearBtn.Clicked(gtx) {
			u.backend.ClearLogs()
			u.overview.logsPausedSnap = nil
			u.triggerMascotScreenWipe(gtx.Now)
			u.showToast(gtx.Now, u.t("toast.logsCleared"))
		}
		if u.overview.logsCopyBtn.Clicked(gtx) {
			entries := u.filteredLogs()
			var b strings.Builder
			for _, e := range entries {
				fmt.Fprintf(&b, "%s %-5s %s %s\n", e.Time.Local().Format("15:04:05"), strings.ToUpper(string(e.Level)), e.Component, e.Message)
			}
			if b.Len() > 0 {
				gtx.Execute(clipboardWrite(b.String()))
				u.showToast(gtx.Now, u.t("toast.copied"))
			}
		}
		if u.overview.logsExportBtn.Clicked(gtx) {
			u.exportBundleAsync()
		}

		// Row 1: Level chips (All | INFO | DEBUG | WARN | ERROR).
		chipH := gtx.Dp(26)
		cx := padH
		chipLabels := [5]string{u.t("logs.all"), "INFO", "DEBUG", "WARN", "ERROR"}
		for i, lbl := range chipLabels {
			cm := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, lbl)
			cw := cm.Size.X + gtx.Dp(16)
			if cx+cw > w-padH && i > 0 {
				break
			}
			co := op.Offset(image.Pt(cx, y)).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = layout.Exact(image.Pt(cw, chipH))
			isAct := u.overview.logsLevel == i
			u.overview.logsLevelBtns[i].Layout(cg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if isAct {
					drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, cw, chipH), gtx.Dp(8), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, image.Rect(0, 0, cw, chipH), gtx.Dp(8), hairline, u.pal.Line, u.pal.Deep)
				}
				col := u.pal.Muted
				if isAct {
					col = u.pal.Accent
				}
				lo := op.Offset(image.Pt(gtx.Dp(8), (chipH-cm.Size.Y)/2)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, col, text.Start, 1, lbl)
				lo.Pop()
				return layout.Dimensions{Size: image.Pt(cw, chipH)}
			})
			co.Pop()
			cx += cw + gtx.Dp(6)
		}
		y += chipH + gtx.Dp(6)

		// Row 2: Search input + Pause + Clear + Copy + Export.
		// Always allocate FULL intrinsic measureSecondaryButtonWidth to every
		// action button FIRST so labels (Пауза / Очистить / Копировать / Экспорт)
		// are NEVER truncated; search flexes in remaining space or sits cleanly above.
		barH := gtx.Dp(32)
		pauseLbl := u.t("panel.pause")
		if u.overview.logsPaused {
			pauseLbl = u.t("panel.resume")
		}
		acts := []struct {
			btn     *widget.Clickable
			lbl     string
			enabled bool
		}{
			{&u.overview.logsPauseBtn, pauseLbl, true},
			{&u.overview.logsClearBtn, u.t("logs.clear"), true},
			{&u.overview.logsCopyBtn, u.t("common.copy"), true},
			{&u.overview.logsExportBtn, u.t("logs.export"), !u.isExporting()},
		}
		actGap := gtx.Dp(6)
		actWs := make([]int, len(acts))
		totalActW := 0
		for i, a := range acts {
			aw := measureSecondaryButtonWidth(gtx, u.shaper, "", a.lbl)
			actWs[i] = aw
			totalActW += aw
			if i > 0 {
				totalActW += actGap
			}
		}
		minSearchW := gtx.Dp(140)
		wrapActs := innerW < totalActW+actGap+minSearchW
		edW := innerW
		if !wrapActs {
			edW = innerW - totalActW - actGap
		}
		drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+edW, y+barH), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
		eo := op.Offset(image.Pt(padH+gtx.Dp(10), y+gtx.Dp(7))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, edW-gtx.Dp(20)), barH-gtx.Dp(12)))
		ed := theme.StyledEditor(u.mtheme, u.pal, &u.overview.logsSearchEd, u.t("logs.searchHint"))
		ed.Font = theme.SansRegular
		ed.TextSize = 12
		ed.Color = u.pal.Text
		ed.HintColor = u.pal.Axis
		ed.Layout(eg)
		eo.Pop()

		ax := padH + edW + actGap
		if wrapActs {
			y += barH + gtx.Dp(6)
			ax = padH
		}
		for i, a := range acts {
			bw := min(actWs[i], innerW)
			if ax+bw > w-padH+2 && ax > padH {
				y += barH + gtx.Dp(6)
				ax = padH
			}
			ao := op.Offset(image.Pt(ax, y)).Push(gtx.Ops)
			ag := gtx
			ag.Constraints = layout.Exact(image.Pt(bw, barH))
			drawSecondaryGradButton(ag, u.shaper, u.pal, a.btn, "", a.lbl, a.enabled, false)
			ao.Pop()
			ax += bw + actGap
		}
		y += barH + gtx.Dp(8)
	}

	entries := u.filteredLogs()
	if len(entries) == 0 {
		msg := u.t("logs.empty")
		if u.overview.logsLevel != 0 || strings.TrimSpace(u.overview.logsSearchEd.Text()) != "" {
			msg = u.t("logs.noMatches")
		}
		eOff := op.Offset(image.Pt(padH, y+gtx.Dp(20))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(48))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, msg)
		eOff.Pop()
		return
	}

	// Auto-scroll ONLY when pinned to bottom (D2 invariant):
	// Before laying out, check if user scrolled away from bottom; if pinned and
	// count grew, scroll smoothly to the latest entry.
	pos := u.overview.logsList.Position
	atBottom := pos.BeforeEnd == false
	if u.overview.logsFollowBtn.Clicked(gtx) {
		u.overview.logsAutoFollow = true
		u.overview.logsList.ScrollToEnd = true
	} else if pos.Count > 0 {
		if !atBottom {
			u.overview.logsAutoFollow = false
			u.overview.logsList.ScrollToEnd = false
		} else {
			u.overview.logsAutoFollow = true
		}
	}
	if u.overview.logsAutoFollow && len(entries) != u.overview.logsLastCount {
		u.overview.logsList.ScrollToEnd = true
	}
	u.overview.logsLastCount = len(entries)

	rowH := gtx.Dp(42)
	listOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(innerW, max(40, h-y-gtx.Dp(12))))
	u.overview.logsList.Layout(lg, len(entries), func(gtx layout.Context, i int) layout.Dimensions {
		e := entries[i]
		ts := e.Time.Local().Format("15:04:05")
		lvl := strings.ToUpper(string(e.Level))
		if lvl == "" {
			lvl = "INFO"
		}
		lvlCol := u.pal.Info
		switch lvl {
		case "DEBUG":
			lvlCol = u.pal.Debug
		case "WARN", "WARNING":
			lvl = "WARN"
			lvlCol = u.pal.Warn
		case "ERROR", "ERR":
			lvl = "ERROR"
			lvlCol = u.pal.Error
		}
		msg := e.Message
		if e.Component != "" && !strings.HasPrefix(msg, "["+e.Component+"]") {
			msg = e.Component + ": " + msg
		}

		ty := gtx.Dp(10)
		tsOff := op.Offset(image.Pt(0, ty)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleMono, u.pal.Muted, text.Start, 1, ts)
		tsOff.Pop()

		lvlX := gtx.Dp(88)
		lOff := op.Offset(image.Pt(lvlX, ty)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleMonoMed, lvlCol, text.Start, 1, lvl)
		lOff.Pop()

		msgX := gtx.Dp(152)
		mOff := op.Offset(image.Pt(msgX, ty)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(max(60, innerW-msgX), rowH)}
		layoutStyledText(mg, u.shaper, pmStyleMono, u.pal.Text, text.Start, 1, msg)
		mOff.Pop()

		fillRect(gtx.Ops, image.Rect(0, rowH-hairline, innerW, rowH), u.pal.Line)
		return layout.Dimensions{Size: image.Pt(innerW, rowH)}
	})
	listOff.Pop()
	_ = snap
}

func (u *UI) filteredLogs() []logbuf.Entry {
	if u.overview.logsPaused {
		return u.overview.logsPausedSnap
	}
	lvl := overviewLogLevels[u.overview.logsLevel]
	q := strings.TrimSpace(u.overview.logsSearchEd.Text())
	return u.backend.Logs(lvl, q)
}

// =============================================================================
// Floating Popovers on Overview (Profile Dropdown, Profile Card, Dock Menus)
// =============================================================================

func (u *UI) layoutOverviewPopovers(gtx layout.Context, snap core.Snapshot, padH, dropY, innerW int) {
	hairline := max(1, gtx.Dp(1))
	anyOpen := (u.overview.profileMenuOpen && len(u.profiles) > 0) ||
		u.overview.profileCardOpen ||
		u.dock.menuOpen != "" ||
		u.dock.ctxOpen
	if !anyOpen {
		return
	}

	// LMB/RMB click anywhere outside an open Overview popover/menu dismisses it immediately.
	if drawPopupDismissBackdrop(gtx, image.Rectangle{Max: gtx.Constraints.Max}, &u.popoverDismissTag, func() {
		u.overview.profileMenuOpen = false
		u.overview.profileCardOpen = false
		u.dock.menuOpen = ""
		u.dock.ctxOpen = false
	}) {
		u.nav.invalidatePending = true
		return
	}

	prog := popupAnimProgress(gtx, u.popoverOpenedAt, u.ReducedMotion || u.prefs.Shoroh.ReducedMotion)
	slideY := -int(math.Round(float64(1-prog) * float64(gtx.Dp(6))))

	// 1. Profile selector dropdown.
	if u.overview.profileMenuOpen && len(u.profiles) > 0 {
		for len(u.overview.profileDropClicks) < len(u.profiles) {
			u.overview.profileDropClicks = append(u.overview.profileDropClicks, widget.Clickable{})
			u.overview.profileDropRightTags = append(u.overview.profileDropRightTags, struct{}{})
		}
		menuW := min(gtx.Dp(340), innerW)
		rowH := gtx.Dp(54)
		menuH := min(gtx.Dp(320), len(u.profiles)*rowH+gtx.Dp(12))
		rect := image.Rect(padH, dropY+slideY, padH+menuW, dropY+slideY+menuH)
		drawBorderedRRect(gtx.Ops, rect, gtx.Dp(PanelRadius), hairline, scaleAlpha(u.pal.Strong, prog), scaleAlpha(u.pal.Panel, prog))

		for i, p := range u.profiles {
			ry := rect.Min.Y + gtx.Dp(6) + i*rowH
			if ry+rowH > rect.Max.Y {
				break
			}
			rBtn := &u.overview.profileDropClicks[i]
			if rBtn.Clicked(gtx) {
				u.overview.profileMenuOpen = false
				if isSessionLocked(snap.State) && snap.ProfileID != p.ID {
					u.overview.pendingSwitchID = p.ID
				} else {
					u.selectActiveProfile(p.ID, snap)
				}
			}
			rowRect := image.Rect(rect.Min.X+gtx.Dp(6), ry, rect.Max.X-gtx.Dp(6), ry+rowH)
			// Right-click on row opens concise profile info card.
			rtArea := clip.Rect(rowRect).Push(gtx.Ops)
			event.Op(gtx.Ops, &u.overview.profileDropRightTags[i])
			rtArea.Pop()
			for {
				ev, ok := gtx.Event(pointer.Filter{Target: &u.overview.profileDropRightTags[i], Kinds: pointer.Press})
				if !ok {
					break
				}
				if pe, ok := ev.(pointer.Event); ok && pe.Buttons.Contain(pointer.ButtonSecondary) {
					u.overview.profileMenuOpen = false
					u.overview.profileCardOpen = true
					u.overview.profileCardID = p.ID
				}
			}

			off := op.Offset(rowRect.Min).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(rowRect.Size())
			rBtn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				isRunning := isSessionLocked(snap.State) && snap.ProfileID == p.ID
				isSel := p.ID == u.activeProfileID
				if rBtn.Hovered() || isSel {
					fillRRect(gtx.Ops, image.Rect(0, 0, rowRect.Dx(), rowRect.Dy()), gtx.Dp(ToolRadius), u.pal.Hover)
				}
				dotCol := u.pal.Disabled
				if isRunning {
					dotCol = u.pal.Accent
				} else if isSel {
					dotCol = u.pal.Muted
				}
				paint.FillShape(gtx.Ops, dotCol, clip.Ellipse(image.Rect(gtx.Dp(10), gtx.Dp(23), gtx.Dp(18), gtx.Dp(31))).Op(gtx.Ops))

				nameOff := op.Offset(image.Pt(gtx.Dp(26), gtx.Dp(7))).Push(gtx.Ops)
				ng := gtx
				ng.Constraints = layout.Constraints{Max: image.Pt(rowRect.Dx()-gtx.Dp(36), gtx.Dp(22))}
				layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, p.Name)
				nameOff.Pop()

				meta := fmt.Sprintf("%s · %s", u.loc.N("servers", p.ServerCount), u.balanceModeLabel(p.BalanceMode))
				if isRunning {
					meta += " · " + u.t("ov.runningBadge")
				} else if isSel {
					meta += " · " + u.t("ov.selectedBadge")
				}
				mOff := op.Offset(image.Pt(gtx.Dp(26), gtx.Dp(29))).Push(gtx.Ops)
				mg := gtx
				mg.Constraints = layout.Constraints{Max: image.Pt(rowRect.Dx()-gtx.Dp(36), gtx.Dp(18))}
				layoutStyledText(mg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, meta)
				mOff.Pop()
				return layout.Dimensions{Size: rowRect.Size()}
			})
			off.Pop()
		}
	}

	// 2. Concise Profile Info Card (right-click / Shift+F10, zero keys + Edit button).
	if u.overview.profileCardOpen {
		if u.overview.profileCardCloseBtn.Clicked(gtx) {
			u.overview.profileCardOpen = false
		}
		if u.overview.profileCardEditBtn.Clicked(gtx) {
			u.overview.profileCardOpen = false
			u.profilesPage.selectedID = u.overview.profileCardID
			u.navigateLocked(PageProfiles)
		}
		var prof ProfileSummary
		found := false
		for _, p := range u.profiles {
			if p.ID == u.overview.profileCardID {
				prof = p
				found = true
				break
			}
		}
		if found {
			cw := min(gtx.Dp(380), innerW)
			ch := gtx.Dp(220)
			rect := image.Rect(padH, dropY, padH+cw, dropY+ch)
			drawBorderedRRect(gtx.Ops, rect, gtx.Dp(PanelRadius), hairline, u.pal.AccentEdge, u.pal.Panel)

			off := op.Offset(rect.Min).Push(gtx.Ops)
			tOff := op.Offset(image.Pt(gtx.Dp(18), gtx.Dp(16))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, prof.Name)
			tOff.Pop()

			clOff := op.Offset(image.Pt(cw-gtx.Dp(46), gtx.Dp(10))).Push(gtx.Ops)
			drawToolIconButton(gtx, u.pal, &u.overview.profileCardCloseBtn, "close", u.t("common.close"), false)
			clOff.Pop()

			serversStr := strings.Join(prof.ServerNames, ", ")
			if serversStr == "" {
				serversStr = "—"
			}
			infoLines := []string{
				u.t("prof.servers") + ": " + serversStr,
				u.t("prof.balance") + ": " + u.balanceModeLabel(prof.BalanceMode),
				u.t("prof.localEndpoints") + ": " + nonEmptyOrDash(prof.SOCKS5) + " / " + nonEmptyOrDash(prof.HTTP),
				u.t("prof.noKeysNotice"),
			}
			ly := gtx.Dp(54)
			for _, ln := range infoLines {
				lo := op.Offset(image.Pt(gtx.Dp(18), ly)).Push(gtx.Ops)
				lg := gtx
				lg.Constraints = layout.Constraints{Max: image.Pt(cw-gtx.Dp(36), gtx.Dp(22))}
				layoutStyledText(lg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, ln)
				lo.Pop()
				ly += gtx.Dp(24)
			}

			editLbl := u.t("common.edit")
			em := measureStyledText(gtx, u.shaper, pmStyleButton, 1, editLbl)
			ew := em.Size.X + gtx.Dp(32)
			eh := gtx.Dp(36)
			eOff := op.Offset(image.Pt(cw-gtx.Dp(18)-ew, ch-gtx.Dp(16)-eh)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Exact(image.Pt(ew, eh))
			drawCreamPrimaryButton(eg, u.shaper, u.pal, &u.overview.profileCardEditBtn, "edit", editLbl, true, u.pal.Panel)
			eOff.Pop()
			off.Pop()
		}
	}

	// 3. Dock panel `...` menu (keyboard & mouse accessible: Maximize/Restore, Move/Split, Hide, Restore hidden, Reset).
	if u.dock.menuOpen != "" {
		pid := u.dock.menuOpen
		r, ok := u.dock.leafRects[pid]
		if ok {
			type menuAct struct {
				lbl string
				fn  func()
			}
			maxLbl := u.t("dock.maximize")
			if u.dock.Maximized == pid {
				maxLbl = u.t("dock.restoreSize")
			}
			acts := []menuAct{
				{lbl: maxLbl, fn: func() { u.dock.ToggleMaximize(pid) }},
			}
			// Offer move/split next to another visible panel without needing drag-and-drop.
			for _, other := range u.dock.VisiblePanels() {
				if other != pid {
					o := other
					acts = append(acts,
						menuAct{lbl: u.tf("dock.mergeWith", u.panelTitle(o)), fn: func() { u.dock.MovePanel(pid, o, DropCenter); u.persistWorkspacePrefs() }},
						menuAct{lbl: u.tf("dock.splitRightOf", u.panelTitle(o)), fn: func() { u.dock.MovePanel(pid, o, DropRight); u.persistWorkspacePrefs() }},
					)
					break
				}
			}
			acts = append(acts,
				menuAct{lbl: u.t("dock.hidePanel"), fn: func() { u.dock.HidePanel(pid); u.persistWorkspacePrefs() }},
			)
			if len(u.dock.Hidden) > 0 {
				acts = append(acts, menuAct{lbl: u.t("dock.restoreHidden"), fn: func() { u.dock.ShowAllPanels(); u.persistWorkspacePrefs() }})
			}
			acts = append(acts, menuAct{lbl: u.t("dock.restoreDefault"), fn: func() { u.dock.Reset(); u.persistWorkspacePrefs() }})

			// Measure widest menu item so labels like "Разместить справа от «Статистика»" NEVER truncate!
			mw := gtx.Dp(200)
			for _, a := range acts {
				lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, a.lbl)
				if need := lm.Size.X + gtx.Dp(36); need > mw {
					mw = need
				}
			}
			mw = min(mw, max(gtx.Dp(160), gtx.Constraints.Max.X-gtx.Dp(24)))
			itemH := gtx.Dp(34)
			mh := len(acts)*itemH + gtx.Dp(12)
			mx := clampInt(r.Max.X-mw-gtx.Dp(12), gtx.Dp(12), max(gtx.Dp(12), gtx.Constraints.Max.X-mw-gtx.Dp(12)))
			my := clampInt(r.Min.Y+gtx.Dp(46), gtx.Dp(44), max(gtx.Dp(44), gtx.Constraints.Max.Y-mh-gtx.Dp(12)))
			mRect := image.Rect(mx, my+slideY, mx+mw, my+slideY+mh)
			drawBorderedRRect(gtx.Ops, mRect, gtx.Dp(InputRadius), hairline, scaleAlpha(u.pal.Strong, prog), scaleAlpha(u.pal.Raised, prog))

			for i, a := range acts {
				if i >= len(u.overview.panelMenuBtns) {
					break
				}
				btn := &u.overview.panelMenuBtns[i]
				if btn.Clicked(gtx) {
					u.dock.menuOpen = ""
					a.fn()
					break
				}
				iy := mRect.Min.Y + gtx.Dp(6) + i*itemH
				ioff := op.Offset(image.Pt(mRect.Min.X+gtx.Dp(6), iy)).Push(gtx.Ops)
				ig := gtx
				ig.Constraints = layout.Exact(image.Pt(mw-gtx.Dp(12), itemH))
				btn.Layout(ig, func(gtx layout.Context) layout.Dimensions {
					pointer.CursorPointer.Add(gtx.Ops)
					if btn.Hovered() {
						fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), itemH), gtx.Dp(8), u.pal.Hover)
					}
					lo := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
					layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, a.lbl)
					lo.Pop()
					return layout.Dimensions{Size: image.Pt(mw-gtx.Dp(12), itemH)}
				})
				ioff.Pop()
			}
		}
	}

	// 4. Workspace context menu (right-click — panel recovery/reset only; compact sidebar is resized via sidebar border or Settings).
	if u.dock.ctxOpen {
		if u.overview.wsRestoreAllBtn.Clicked(gtx) {
			u.dock.ShowAllPanels()
			u.dock.ctxOpen = false
			u.persistWorkspacePrefs()
		}
		if u.overview.wsResetBtn.Clicked(gtx) {
			u.dock.Reset()
			u.dock.ctxOpen = false
			u.persistWorkspacePrefs()
		}
		items := []struct {
			btn *widget.Clickable
			lbl string
		}{
			{&u.overview.wsRestoreAllBtn, u.t("dock.restoreHidden")},
			{&u.overview.wsResetBtn, u.t("dock.restoreDefault")},
		}
		mw := gtx.Dp(190)
		for _, it := range items {
			lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, it.lbl)
			if need := lm.Size.X + gtx.Dp(36); need > mw {
				mw = need
			}
		}
		mw = min(mw, max(gtx.Dp(160), gtx.Constraints.Max.X-gtx.Dp(24)))
		ih := gtx.Dp(34)
		mh := len(items)*ih + gtx.Dp(12)
		mx := clampInt(u.dock.ctxPos.X, gtx.Dp(12), max(gtx.Dp(12), gtx.Constraints.Max.X-mw-gtx.Dp(12)))
		my := clampInt(u.dock.ctxPos.Y, gtx.Dp(44), max(gtx.Dp(44), gtx.Constraints.Max.Y-mh-gtx.Dp(12)))
		mRect := image.Rect(mx, my+slideY, mx+mw, my+slideY+mh)
		drawBorderedRRect(gtx.Ops, mRect, gtx.Dp(InputRadius), hairline, scaleAlpha(u.pal.Strong, prog), scaleAlpha(u.pal.Raised, prog))
		for i, it := range items {
			ioff := op.Offset(image.Pt(mRect.Min.X+gtx.Dp(6), mRect.Min.Y+gtx.Dp(6)+i*ih)).Push(gtx.Ops)
			ig := gtx
			ig.Constraints = layout.Exact(image.Pt(mw-gtx.Dp(12), ih))
			it.btn.Layout(ig, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if it.btn.Hovered() {
					fillRRect(gtx.Ops, image.Rect(0, 0, mw-gtx.Dp(12), ih), gtx.Dp(8), u.pal.Hover)
				}
				lo := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, it.lbl)
				lo.Pop()
				return layout.Dimensions{Size: image.Pt(mw-gtx.Dp(12), ih)}
			})
			ioff.Pop()
		}
	}
}

func (u *UI) currentProfileServerNames(snap core.Snapshot) []string {
	if len(snap.Servers) > 0 {
		out := make([]string, 0, len(snap.Servers))
		for _, s := range snap.Servers {
			out = append(out, s.Name)
		}
		return out
	}
	if p, ok := u.activeProfile(); ok {
		return p.ServerNames
	}
	return nil
}

func (u *UI) balanceModeLabel(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "single":
		return u.t("balance.single")
	case "random":
		return u.t("balance.random")
	default:
		return u.t("balance.site")
	}
}

func nonEmptyOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
