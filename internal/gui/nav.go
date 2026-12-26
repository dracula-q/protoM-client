package gui

import (
	"image"
	"math"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/internal/settings"
)

// PageID identifies the single active page rendered on the right side of the
// desktop window (D1 — single-window navigation, no floating bottom sheets).
type PageID uint8

const (
	PageOverview PageID = iota
	PageProfiles
	PageServers
	PageRoutes
	PageSubscriptions
	PageDiagnostics
	PageSettings
	pageCount
)

type navItemSpec struct {
	page     PageID
	icon     string
	labelKey string
	hasAdd   bool
}

var primaryNavItems = []navItemSpec{
	{page: PageOverview, icon: "overview", labelKey: "nav.overview"},
	{page: PageProfiles, icon: "profiles", labelKey: "nav.profiles"},
	{page: PageServers, icon: "servers", labelKey: "nav.servers", hasAdd: true},
	{page: PageRoutes, icon: "routes", labelKey: "nav.routes"},
	{page: PageSubscriptions, icon: "subscriptions", labelKey: "nav.subscriptions"},
	{page: PageDiagnostics, icon: "diagnostics", labelKey: "nav.diagnostics"},
}

type navState struct {
	active            PageID
	compactPref       bool    // user-toggled compact sidebar preference
	widthDp           float32 // user-dragged expanded sidebar width (168..320dp, default 240dp)
	resizing          bool    // active mouse drag on sidebar right border
	resizeHovered     bool    // hover feedback on sidebar right border
	drawerOpen        bool    // narrow-screen (<960dp) overlay navigation drawer
	invalidatePending bool    // U2: schedule immediate frame after in-frame navigation
	itemBtns          [pageCount]widget.Clickable
	serversAddBtn     widget.Clickable
	drawerBtn         widget.Clickable
	drawerScrim       widget.Clickable
	resizeTag         int
}

// ActivePage returns the currently active desktop page.
func (u *UI) ActivePage() PageID {
	u.frameMu.Lock()
	defer u.frameMu.Unlock()
	return u.nav.active
}

// Navigate switches the single right-hand workspace page while preserving
// active VPN sessions and non-secret drafts/scroll positions. Leaving the
// Import view always wipes raw secret text from memory (D3).
func (u *UI) Navigate(page PageID) {
	u.frameMu.Lock()
	u.navigateLocked(page)
	u.frameMu.Unlock()
	u.invalidate()
}

func (u *UI) navigateLocked(page PageID) {
	if page >= pageCount {
		page = PageOverview
	}
	prev := u.nav.active
	if prev == PageServers && page != PageServers {
		u.clearImportSecrets()
	}
	u.nav.active = page
	u.nav.drawerOpen = false
	if page != prev {
		u.nav.invalidatePending = true
	}
	// Close transient dropdowns/menus on page change.
	u.closeAllPopups()
	if page == PageSettings {
		u.reloadPrefs()
	}
	if page == PageProfiles {
		u.syncProfileEditorSelection()
	}
	if page == PageRoutes {
		u.syncRoutesSelection()
	}
}

// OpenImportPage jumps directly to Servers -> Add (Import) tab and requests
// immediate editor focus and repaint (U2).
func (u *UI) OpenImportPage() {
	u.frameMu.Lock()
	u.openImportTabLocked()
	u.frameMu.Unlock()
	u.invalidate()
}

func (u *UI) openImportTabLocked() {
	u.serversPage.tab = serversTabAdd
	u.serversPage.focusImportEd = true
	u.nav.invalidatePending = true
	u.navigateLocked(PageServers)
}

// SetCompactSidebar toggles the 72dp compact sidebar mode.
func (u *UI) SetCompactSidebar(compact bool) {
	u.frameMu.Lock()
	defer u.frameMu.Unlock()
	u.nav.compactPref = compact
}

type windowBreakpoint uint8

const (
	bpWide    windowBreakpoint = iota // >= 1280dp
	bpMedium                          // 960..1279dp
	bpCompact                         // < 960dp (including 440x680)
)

func classifyBreakpoint(gtx layout.Context, winW int) windowBreakpoint {
	dp := float32(winW) / gtx.Metric.PxPerDp
	switch {
	case dp >= 1280:
		return bpWide
	case dp >= 960:
		return bpMedium
	default:
		return bpCompact
	}
}

// effectiveSidebarWidth returns the sidebar width in px (0 when in compact
// drawer mode < 960dp, SidebarCompactW when compact, or user-resized widthDp when expanded).
func (u *UI) effectiveSidebarWidth(gtx layout.Context, bp windowBreakpoint) (widthPx int, compact bool) {
	expandedDp := u.nav.widthDp
	if expandedDp <= 0 {
		expandedDp = float32(SidebarFullW)
	}
	if expandedDp < float32(settings.MinSidebarWidthDp) {
		expandedDp = float32(settings.MinSidebarWidthDp)
	} else if expandedDp > float32(settings.MaxSidebarWidthDp) {
		expandedDp = float32(settings.MaxSidebarWidthDp)
	}
	switch bp {
	case bpCompact:
		return 0, false
	case bpMedium:
		if u.nav.compactPref {
			return gtx.Dp(SidebarCompactW), true
		}
		if !u.nav.resizing && u.nav.widthDp <= 0 && float32(gtx.Constraints.Max.X)/gtx.Metric.PxPerDp < 1120 {
			return gtx.Dp(SidebarCompactW), true
		}
		if expandedDp > 260 {
			expandedDp = 260
		}
		return gtx.Dp(unit.Dp(expandedDp)), false
	default:
		if u.nav.compactPref {
			return gtx.Dp(SidebarCompactW), true
		}
		return gtx.Dp(unit.Dp(expandedDp)), false
	}
}

// layoutSidebarResizeHandle renders and processes the draggable right border of
// the left sidebar in window coordinates: dragging smoothly resizes the sidebar
// (168..320dp) and snaps cleanly into compact icon-only mode below 128dp.
func (u *UI) layoutSidebarResizeHandle(gtx layout.Context, sideW, winH int) {
	if sideW <= 0 || winH <= 0 {
		return
	}
	hitHalf := gtx.Dp(5)
	handleRect := image.Rect(max(0, sideW-hitHalf), 0, sideW+hitHalf, winH)
	pxPerDp := max(0.5, gtx.Metric.PxPerDp)

	st := clip.Rect(handleRect).Push(gtx.Ops)
	pointer.CursorColResize.Add(gtx.Ops)
	event.Op(gtx.Ops, &u.nav.resizeTag)
	st.Pop()

	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &u.nav.resizeTag,
			Kinds:  pointer.Enter | pointer.Leave | pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
		})
		if !ok {
			break
		}
		pe, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch pe.Kind {
		case pointer.Enter:
			u.nav.resizeHovered = true
		case pointer.Leave:
			u.nav.resizeHovered = false
		case pointer.Press:
			if pe.Buttons.Contain(pointer.ButtonPrimary) {
				u.nav.resizing = true
				u.closeAllPopups()
			}
		case pointer.Drag:
			if u.nav.resizing {
				// pe.Position.X is in window coordinates because handle is registered in root ops.
				dragDp := pe.Position.X / pxPerDp
				const compactSnapDp = 128.0
				if dragDp < compactSnapDp {
					u.nav.compactPref = true
				} else {
					u.nav.compactPref = false
					if dragDp < float32(settings.MinSidebarWidthDp) {
						dragDp = float32(settings.MinSidebarWidthDp)
					} else if dragDp > float32(settings.MaxSidebarWidthDp) {
						dragDp = float32(settings.MaxSidebarWidthDp)
					}
					u.nav.widthDp = float32(math.Round(float64(dragDp)))
				}
				u.nav.invalidatePending = true
			}
		case pointer.Release, pointer.Cancel:
			if u.nav.resizing {
				u.nav.resizing = false
				u.persistWorkspacePrefs()
			}
		}
	}

	// Highlight border gently on hover or active drag.
	if u.nav.resizing || u.nav.resizeHovered {
		barW := max(2, gtx.Dp(2))
		col := u.pal.Edge
		if u.nav.resizing {
			col = u.pal.Accent
		}
		fillRect(gtx.Ops, image.Rect(sideW-barW/2, 0, sideW-barW/2+barW, winH), col)
	}
}

// layoutSidebar renders the left navigation rail (240dp full or 72dp compact)
// matching design-handoff/layout/desktop.svg.
func (u *UI) layoutSidebar(gtx layout.Context, widthPx int, compact bool) {
	h := gtx.Constraints.Max.Y
	hairline := max(1, gtx.Dp(1))

	// Process clicks.
	for _, it := range primaryNavItems {
		if u.nav.itemBtns[it.page].Clicked(gtx) {
			if it.page == PageServers && u.nav.active == PageServers && u.serversPage.tab == serversTabAdd {
				u.clearImportSecrets()
				u.serversPage.tab = serversTabLibrary
			}
			u.navigateLocked(it.page)
		}
	}
	if u.nav.serversAddBtn.Clicked(gtx) {
		u.openImportTabLocked()
	}
	if u.nav.itemBtns[PageSettings].Clicked(gtx) {
		u.navigateLocked(PageSettings)
	}

	// Background + right 1dp vertical divider.
	fillRect(gtx.Ops, image.Rect(0, 0, widthPx, h), u.pal.Bg)
	fillRect(gtx.Ops, image.Rect(widthPx-hairline, 0, widthPx, h), u.pal.Line)

	// Wordmark at top (x=28, y=22 when expanded; centered "M" when compact).
	if compact {
		lm := measureStyledText(gtx, u.shaper, pmStyleLogo, 1, "M")
		off := op.Offset(image.Pt((widthPx-lm.Size.X)/2, gtx.Dp(22))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleLogo, u.pal.Accent, text.Start, 1, "M")
		off.Pop()
	} else {
		off := op.Offset(image.Pt(gtx.Dp(28), gtx.Dp(22))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleLogo, u.pal.Accent, text.Start, 1, "protoM")
		off.Pop()
	}

	// Primary nav items starting at y=90, step 56dp (48dp row + 8dp gap).
	insetX := gtx.Dp(NavInsetH)
	rowW := widthPx - 2*insetX
	rowH := gtx.Dp(NavRowH)
	stepY := rowH + gtx.Dp(NavRowGap)
	y := gtx.Dp(90)

	for _, it := range primaryNavItems {
		u.layoutNavRow(gtx, image.Rect(insetX, y, insetX+rowW, y+rowH), it, compact)
		y += stepY
	}

	// Settings pinned at bottom (y = h - 70dp).
	setY := max(y+gtx.Dp(12), h-rowH-gtx.Dp(22))
	u.layoutNavRow(gtx, image.Rect(insetX, setY, insetX+rowW, setY+rowH), navItemSpec{
		page:     PageSettings,
		icon:     "settings",
		labelKey: "nav.settings",
	}, compact)
}

func (u *UI) layoutNavRow(gtx layout.Context, r image.Rectangle, it navItemSpec, compact bool) {
	active := u.nav.active == it.page
	btn := &u.nav.itemBtns[it.page]
	label := u.t(it.labelKey)
	rad := gtx.Dp(ButtonRadius)
	hairline := max(1, gtx.Dp(1))

	// Reserve right side of the Servers row for the inline `+` quick-add button
	// when expanded so clicks never collide.
	addBtnSz := gtx.Dp(ToolSize)
	showInlineAdd := it.hasAdd && !compact && r.Dx() >= gtx.Dp(180)
	mainRect := r
	if showInlineAdd {
		mainRect.Max.X -= addBtnSz + gtx.Dp(12)
	}

	off := op.Offset(r.Min).Push(gtx.Ops)
	rowBox := image.Rect(0, 0, r.Dx(), r.Dy())

	// Draw full-row active/hover surface first.
	if active {
		drawGradBorderedRRect(gtx.Ops, rowBox, rad, hairline, u.pal.Strong, u.pal.ActiveTop, u.pal.ActiveBottom)
		// 3x28dp vertical accent bar at left edge (x=4, y=10).
		barW := max(3, gtx.Dp(3))
		barH := gtx.Dp(28)
		barY := (r.Dy() - barH) / 2
		fillRRect(gtx.Ops, image.Rect(gtx.Dp(4), barY, gtx.Dp(4)+barW, barY+barH), max(1, barW/2), u.pal.Accent)
	} else if btn.Hovered() || btn.Pressed() {
		bg := u.pal.Hover
		if btn.Pressed() {
			bg = u.pal.Selected
		}
		fillRRect(gtx.Ops, rowBox, rad, bg)
	}

	// Clickable hit area for the nav item itself.
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(mainRect.Dx(), mainRect.Dy()))
	btn.Layout(bg, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.SelectedOp(active).Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)

		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, u.pal, rowBox, ButtonRadius, u.pal.Bg)
		}

		iconCol := u.pal.Text
		textSt := pmStyleNav
		if active {
			iconCol = u.pal.Accent
			textSt = pmStyleNavActive
		}
		iconDp := unit.Dp(20)
		iconPx := gtx.Dp(iconDp)
		if compact {
			ioff := op.Offset(image.Pt((r.Dx()-iconPx)/2, (r.Dy()-iconPx)/2)).Push(gtx.Ops)
			drawPMIcon(gtx, it.icon, iconDp, iconCol)
			ioff.Pop()
		} else {
			ioff := op.Offset(image.Pt(gtx.Dp(16), (r.Dy()-iconPx)/2)).Push(gtx.Ops)
			drawPMIcon(gtx, it.icon, iconDp, iconCol)
			ioff.Pop()

			lm := measureStyledText(gtx, u.shaper, textSt, 1, label)
			toff := op.Offset(image.Pt(gtx.Dp(48), (r.Dy()-lm.Size.Y)/2)).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Constraints{Max: image.Pt(max(20, mainRect.Dx()-gtx.Dp(52)), r.Dy())}
			layoutStyledText(tg, u.shaper, textSt, iconCol, text.Start, 1, label)
			toff.Pop()
		}
		return layout.Dimensions{Size: image.Pt(mainRect.Dx(), mainRect.Dy())}
	})

	// Inline `+` button on the Servers row (x = r.Dx() - 40, y = 8).
	if showInlineAdd {
		ax := r.Dx() - addBtnSz - gtx.Dp(8)
		ay := (r.Dy() - addBtnSz) / 2
		aOff := op.Offset(image.Pt(ax, ay)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(addBtnSz, addBtnSz))
		drawToolIconButton(ag, u.pal, &u.nav.serversAddBtn, "add", u.t("nav.addServer"), u.nav.active == PageServers && u.serversPage.tab == serversTabAdd)
		aOff.Pop()
	}

	off.Pop()
}

// layoutCompactDrawerOverlay renders the slide-out navigation drawer when
// window width < 960dp and the user tapped the top-left menu button.
func (u *UI) layoutCompactDrawerOverlay(gtx layout.Context) {
	if !u.nav.drawerOpen {
		return
	}
	winW := gtx.Constraints.Max.X
	winH := gtx.Constraints.Max.Y
	drawerW := min(gtx.Dp(SidebarFullW), winW-gtx.Dp(48))
	if drawerW < gtx.Dp(200) {
		drawerW = min(winW, gtx.Dp(240))
	}

	if u.nav.drawerScrim.Clicked(gtx) {
		u.nav.drawerOpen = false
		return
	}

	// Translucent scrim to the right of drawer.
	scrimRect := image.Rect(drawerW, 0, winW, winH)
	fillRect(gtx.Ops, scrimRect, u.pal.OverlayScrim)
	sOff := op.Offset(scrimRect.Min).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Exact(scrimRect.Size())
	u.nav.drawerScrim.Layout(sg, func(gtx layout.Context) layout.Dimensions {
		return layout.Dimensions{Size: scrimRect.Size()}
	})
	sOff.Pop()

	// Drawer surface.
	dg := gtx
	dg.Constraints = layout.Exact(image.Pt(drawerW, winH))
	u.layoutSidebar(dg, drawerW, false)
}
