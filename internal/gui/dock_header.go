package gui

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
)

// dockHeaderToolKind identifies one tool button in a dock panel header.
type dockHeaderToolKind uint8

const (
	dockHeaderToolMore dockHeaderToolKind = iota
	dockHeaderToolChartPeriod
	dockHeaderToolChartPause
	dockHeaderToolStatsDetail
	dockHeaderToolConnSearch
	dockHeaderToolLogsFilter
)

type dockHeaderTool struct {
	kind dockHeaderToolKind
	rect image.Rectangle // leaf-local pixel rectangle
}

type dockHeaderTab struct {
	panel  PanelID
	rect   image.Rectangle // leaf-local pixel rectangle
	active bool
}

// dockHeaderPlan is the single measured geometry source shared by rendering and
// regression tests. All rectangles are leaf-local pixels at the current Gio
// metric. The plan guarantees that inline tab pills, the single drag grip, the
// panel tools and the overflow "..." button never overlap or get clipped.
type dockHeaderPlan struct {
	width        int
	height       int
	rowH         int
	tabH         int
	tabPad       int
	compactTabs  bool
	wrappedTabs  bool
	wrappedTools bool
	truncated    bool

	gripRect     image.Rectangle
	gripIconRect image.Rectangle
	tabs         []dockHeaderTab
	tools        []dockHeaderTool
}

type dockToolSpec struct {
	kind  dockHeaderToolKind
	width int
}

type dockTabSpec struct {
	panel PanelID
	textW int
}

// dockToolGap mirrors the existing header spacing: 8dp between text controls,
// 6dp around compact icon controls.
func dockToolGap(gtx layout.Context, a, b dockHeaderToolKind) int {
	if a == dockHeaderToolConnSearch || a == dockHeaderToolLogsFilter ||
		b == dockHeaderToolConnSearch || b == dockHeaderToolLogsFilter {
		return gtx.Dp(6)
	}
	return gtx.Dp(8)
}

func dockToolSpecsWidth(gtx layout.Context, specs []dockToolSpec) int {
	total := 0
	for i, s := range specs {
		if i > 0 {
			total += dockToolGap(gtx, specs[i-1].kind, s.kind)
		}
		total += s.width
	}
	return total
}

// dockHeaderToolSpecs returns the active panel tools in left-to-right order.
// The "..." panel menu is always the rightmost item.
func (u *UI) dockHeaderToolSpecs(gtx layout.Context, activeID PanelID) []dockToolSpec {
	toolSz := gtx.Dp(ToolSize)
	var specs []dockToolSpec
	switch activeID {
	case PanelCharts:
		pauseLbl := u.t("panel.pause")
		if u.overview.chartPaused {
			pauseLbl = u.t("panel.resume")
		}
		pm := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, pauseLbl)
		specs = append(specs, dockToolSpec{kind: dockHeaderToolChartPause, width: pm.Size.X + gtx.Dp(26)})
		pw := gtx.Dp(92)
		for _, lbl := range []string{u.t("chart.1m"), u.t("chart.5m"), u.t("chart.15m")} {
			if mw := measureSelectDropdownWidth(gtx, u.shaper, lbl); mw > pw {
				pw = mw
			}
		}
		specs = append(specs, dockToolSpec{kind: dockHeaderToolChartPeriod, width: pw})
	case PanelStats:
		lbl := u.t("stats.details")
		if u.overview.statsDetailed {
			lbl = u.t("stats.compact")
		}
		dm := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl)
		specs = append(specs, dockToolSpec{kind: dockHeaderToolStatsDetail, width: dm.Size.X + gtx.Dp(26)})
	case PanelConnections:
		specs = append(specs, dockToolSpec{kind: dockHeaderToolConnSearch, width: toolSz})
	case PanelLogs:
		specs = append(specs, dockToolSpec{kind: dockHeaderToolLogsFilter, width: toolSz})
	}
	specs = append(specs, dockToolSpec{kind: dockHeaderToolMore, width: toolSz})
	return specs
}

func placeDockToolsLine(gtx layout.Context, specs []dockToolSpec, rightEdge, y, toolH int) []dockHeaderTool {
	if len(specs) == 0 {
		return nil
	}
	total := dockToolSpecsWidth(gtx, specs)
	x := rightEdge - total
	out := make([]dockHeaderTool, 0, len(specs))
	for i, s := range specs {
		if i > 0 {
			x += dockToolGap(gtx, specs[i-1].kind, s.kind)
		}
		w := s.width
		if w < 0 {
			w = 0
		}
		out = append(out, dockHeaderTool{
			kind: s.kind,
			rect: image.Rect(x, y, x+w, y+toolH),
		})
		x += w
	}
	return out
}

// planDockHeader computes the complete responsive header geometry for a leaf.
// A single-row layout is always attempted first with natural pill metrics,
// then with compact pill metrics. Only when even that cannot fit are panel
// tools wrapped below the unified tab row (never a separate underlined tab bar),
// and tabs finally wrap to additional pill rows on very narrow panes.
func (u *UI) planDockHeader(gtx layout.Context, leaf *DockNode, activeID PanelID, w int, disableGrip bool) dockHeaderPlan {
	rowH := gtx.Dp(52)
	tabH := gtx.Dp(32)
	toolSz := gtx.Dp(ToolSize)
	padRight := gtx.Dp(14)
	tabStartX := gtx.Dp(40)
	tabGapNatural := gtx.Dp(4)
	tabGapTight := gtx.Dp(2)
	padNatural := gtx.Dp(8)
	padTight := gtx.Dp(4)
	if w < 0 {
		w = 0
	}

	p := dockHeaderPlan{
		width:  w,
		height: rowH,
		rowH:   rowH,
		tabH:   tabH,
		tabPad: padNatural,
	}
	if !disableGrip {
		gripSz := gtx.Dp(20)
		p.gripRect = image.Rect(gtx.Dp(12), (rowH-gripSz)/2, gtx.Dp(36), (rowH+gripSz)/2)
		iconSz := gtx.Dp(18)
		p.gripIconRect = image.Rect(gtx.Dp(14), (rowH-iconSz)/2, gtx.Dp(14)+iconSz, (rowH-iconSz)/2+iconSz)
	}

	specs := u.dockHeaderToolSpecs(gtx, activeID)
	toolsY := (rowH - toolSz) / 2
	toolsTotal := dockToolSpecsWidth(gtx, specs)
	toolsLeft := w - padRight - toolsTotal

	multi := leaf != nil && len(leaf.Panels) > 1
	var tabSpecs []dockTabSpec
	if multi {
		for _, pid := range leaf.Panels {
			lbl := u.panelTitle(pid)
			m := measureStyledText(gtx, u.shaper, pmStyleTableBold, 1, lbl)
			tabSpecs = append(tabSpecs, dockTabSpec{panel: pid, textW: m.Size.X})
		}
	}

	tabWidth := func(ts dockTabSpec, pad int) int {
		tw := ts.textW + 2*pad
		if tw < tabH {
			tw = tabH
		}
		return tw
	}
	tabsWidth := func(pad, gap int) int {
		sum := 0
		for i, ts := range tabSpecs {
			if i > 0 {
				sum += gap
			}
			sum += tabWidth(ts, pad)
		}
		return sum
	}
	placeSingleRowTabs := func(pad, gap int) {
		x := tabStartX
		y := (rowH - tabH) / 2
		for _, ts := range tabSpecs {
			tw := tabWidth(ts, pad)
			if x+tw > w-padRight {
				tw = max(0, w-padRight-x)
				p.truncated = true
			}
			p.tabs = append(p.tabs, dockHeaderTab{
				panel:  ts.panel,
				rect:   image.Rect(x, y, x+tw, y+tabH),
				active: ts.panel == activeID,
			})
			x += tw + gap
		}
	}

	minRow1Left := gtx.Dp(40)
	if disableGrip {
		minRow1Left = gtx.Dp(12)
	}

	if !multi {
		// Single panel: title + tools in one row whenever the tools do not
		// crowd the single drag grip.
		if toolsLeft >= minRow1Left {
			p.tools = placeDockToolsLine(gtx, specs, w-padRight, toolsY, toolSz)
			return p
		}
		// Narrow single panel: keep grip/title + "..." on row 1 and move
		// panel-specific tools to a right-aligned secondary row.
		return u.planSplitDockTools(gtx, p, specs, nil, activeID, tabStartX, padRight, toolSz, rowH, tabH, tabGapTight, padTight)
	}

	// Attempt 1: unified single row, natural pill padding/gap with all tools.
	avail := toolsLeft - gtx.Dp(8) - tabStartX
	if tabsWidth(padNatural, tabGapNatural) <= avail {
		placeSingleRowTabs(padNatural, tabGapNatural)
		p.tools = placeDockToolsLine(gtx, specs, w-padRight, toolsY, toolSz)
		return p
	}
	// Attempt 2: same unified row with compact (but unclipped) pill metrics.
	if tabsWidth(padTight, tabGapTight) <= avail {
		p.compactTabs = true
		p.tabPad = padTight
		placeSingleRowTabs(padTight, tabGapTight)
		p.tools = placeDockToolsLine(gtx, specs, w-padRight, toolsY, toolSz)
		return p
	}

	// Fallback: keep the unified pill tabs in the main header row with the
	// single grip and "..." button; wrap panel-specific tools underneath.
	return u.planSplitDockTools(gtx, p, specs, tabSpecs, activeID, tabStartX, padRight, toolSz, rowH, tabH, tabGapTight, padTight)
}

func (u *UI) planSplitDockTools(
	gtx layout.Context,
	p dockHeaderPlan,
	specs []dockToolSpec,
	tabSpecs []dockTabSpec,
	activeID PanelID,
	tabStartX, padRight, toolSz, rowH, tabH, tabGap, pad int,
) dockHeaderPlan {
	// Split "..." (always kept in row 1) from panel-specific tools.
	var moreSpec *dockToolSpec
	var panelSpecs []dockToolSpec
	for i := range specs {
		if specs[i].kind == dockHeaderToolMore {
			s := specs[i]
			moreSpec = &s
		} else {
			panelSpecs = append(panelSpecs, specs[i])
		}
	}
	toolsY := (rowH - toolSz) / 2
	morePlaced := false
	if moreSpec != nil && p.width >= padRight+toolSz {
		mx := p.width - padRight - toolSz
		p.tools = append(p.tools, dockHeaderTool{
			kind: dockHeaderToolMore,
			rect: image.Rect(mx, toolsY, mx+toolSz, toolsY+toolSz),
		})
		morePlaced = true
	}

	p.tabPad = pad
	p.compactTabs = true
	lineH := gtx.Dp(40)

	// Row 1 has the grip, tabs and the "..." button. If even the tabs do not
	// fit there, wrap them onto additional rows; every tab keeps the same
	// rounded pill style and start alignment as the inline switcher.
	row1Right := p.width - padRight
	if morePlaced {
		row1Right = p.width - padRight - toolSz - gtx.Dp(8)
	}
	lastLine := 0
	if len(tabSpecs) > 0 {
		x := tabStartX
		line := 0
		for _, ts := range tabSpecs {
			tw := ts.textW + 2*pad
			if tw < tabH {
				tw = tabH
			}
			right := p.width - padRight
			if line == 0 {
				right = row1Right
			}
			cap := max(0, right-tabStartX)
			if x > tabStartX && (x-tabStartX)+tabGap+tw > cap {
				line++
				x = tabStartX
				right = p.width - padRight
				cap = max(0, right-tabStartX)
			}
			if tw > cap {
				tw = cap
				p.truncated = true
			}
			y := (rowH - tabH) / 2
			if line > 0 {
				y = rowH + (line-1)*lineH + (lineH-tabH)/2
			}
			p.tabs = append(p.tabs, dockHeaderTab{
				panel:  ts.panel,
				rect:   image.Rect(x, y, x+tw, y+tabH),
				active: ts.panel == activeID,
			})
			x += tw + tabGap
			lastLine = line
		}
	}
	p.wrappedTabs = lastLine > 0
	tabAreaH := rowH
	if lastLine > 0 {
		tabAreaH = rowH + lastLine*lineH
	}
	p.height = tabAreaH

	// Panel-specific tools wrap into right-aligned rows below the tab rows.
	availToolW := max(0, p.width-padRight-gtx.Dp(12))
	var lines [][]dockToolSpec
	if len(panelSpecs) > 0 {
		var cur []dockToolSpec // right-to-left
		used := 0
		for i := len(panelSpecs) - 1; i >= 0; i-- {
			s := panelSpecs[i]
			gap := 0
			if len(cur) > 0 {
				gap = dockToolGap(gtx, s.kind, cur[len(cur)-1].kind)
			}
			if len(cur) > 0 && used+gap+s.width > availToolW {
				lines = append(lines, cur)
				cur = nil
				used = 0
				gap = 0
			}
			if s.width > availToolW {
				s.width = availToolW
				p.truncated = true
			}
			cur = append(cur, s)
			used += gap + s.width
		}
		if len(cur) > 0 {
			lines = append(lines, cur)
		}
	}
	p.wrappedTools = len(lines) > 0
	for li, revLine := range lines {
		line := make([]dockToolSpec, 0, len(revLine))
		for i := len(revLine) - 1; i >= 0; i-- {
			line = append(line, revLine[i])
		}
		y := tabAreaH + li*lineH + (lineH-toolSz)/2
		p.tools = append(p.tools, placeDockToolsLine(gtx, line, p.width-padRight, y, toolSz)...)
	}
	if len(lines) > 0 {
		p.height = tabAreaH + len(lines)*lineH
	}
	return p
}

// layoutDockPanelHeader renders the plan produced by planDockHeader: one drag
// grip on the left, the unified inline pill tab switcher, active panel tools
// on the right, and the "..." panel menu.
func (u *UI) layoutDockPanelHeader(gtx layout.Context, leaf *DockNode, activeID PanelID, globalRect image.Rectangle, plan dockHeaderPlan) {
	// 1. Single drag handle on the left.
	if !plan.gripRect.Empty() {
		gArea := clip.Rect(plan.gripRect).Push(gtx.Ops)
		pointer.CursorGrab.Add(gtx.Ops)
		event.Op(gtx.Ops, &u.dock.gripTags[activeID].tag)
		gArea.Pop()
		u.dock.gripTags[activeID].origin = globalRect.Min
		gripCol := u.pal.Muted
		if u.dock.Dragging && u.dock.DragPanel == activeID {
			gripCol = u.pal.Accent
		}
		goff := op.Offset(plan.gripIconRect.Min).Push(gtx.Ops)
		drawPMIcon(gtx, "grip", unit.Dp(18), gripCol)
		goff.Pop()
	}

	// 2. Panel tools (including the always-rightmost "..." menu).
	for _, tool := range plan.tools {
		if tool.rect.Empty() {
			continue
		}
		switch tool.kind {
		case dockHeaderToolMore:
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
			if moreBtn != nil {
				moff := op.Offset(tool.rect.Min).Push(gtx.Ops)
				mg := gtx
				mg.Constraints = layout.Exact(tool.rect.Size())
				drawToolIconButton(mg, u.pal, moreBtn, "more", u.t("dock.panelMenu"), u.dock.menuOpen == activeID)
				moff.Pop()
			}
		case dockHeaderToolChartPeriod:
			if u.overview.chartPeriodBtn.Clicked(gtx) {
				u.toggleDropdown("chart-period", gtx.Now)
			}
			pLbl := u.chartPeriodLabel()
			pw := tool.rect.Dx()
			poff := op.Offset(tool.rect.Min).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Exact(image.Pt(pw, tool.rect.Dy()))
			drawSelectDropdown(pg, u.shaper, u.pal, &u.overview.chartPeriodBtn, pLbl, true)
			poff.Pop()
			if u.openDropdownID == "chart-period" {
				anchor := image.Rect(
					globalRect.Min.X+tool.rect.Min.X,
					globalRect.Min.Y+tool.rect.Min.Y,
					globalRect.Min.X+tool.rect.Max.X,
					globalRect.Min.Y+tool.rect.Max.Y,
				)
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
		case dockHeaderToolChartPause:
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
			boff := op.Offset(tool.rect.Min).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(tool.rect.Size())
			drawSecondaryGradButton(bg, u.shaper, u.pal, &u.overview.chartPauseBtn, "", pauseLbl, true, false)
			boff.Pop()
		case dockHeaderToolStatsDetail:
			if u.overview.statsDetailBtn.Clicked(gtx) {
				u.overview.statsDetailed = !u.overview.statsDetailed
			}
			lbl := u.t("stats.details")
			if u.overview.statsDetailed {
				lbl = u.t("stats.compact")
			}
			doff := op.Offset(tool.rect.Min).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(tool.rect.Size())
			drawSecondaryGradButton(dg, u.shaper, u.pal, &u.overview.statsDetailBtn, "", lbl, true, false)
			doff.Pop()
		case dockHeaderToolConnSearch:
			if u.overview.connSearchBtn.Clicked(gtx) {
				u.overview.connSearchOpen = !u.overview.connSearchOpen
			}
			soff := op.Offset(tool.rect.Min).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Exact(tool.rect.Size())
			drawToolIconButton(sg, u.pal, &u.overview.connSearchBtn, "search", u.t("common.search"), u.overview.connSearchOpen)
			soff.Pop()
		case dockHeaderToolLogsFilter:
			if u.overview.logsFilterBtn.Clicked(gtx) {
				u.overview.logsToolbarOpen = !u.overview.logsToolbarOpen
			}
			foff := op.Offset(tool.rect.Min).Push(gtx.Ops)
			fg := gtx
			fg.Constraints = layout.Exact(tool.rect.Size())
			drawToolIconButton(fg, u.pal, &u.overview.logsFilterBtn, "filter", u.t("logs.filter"), u.overview.logsToolbarOpen)
			foff.Pop()
		}
	}

	// 3. Unified inline pill tabs (same style as Statistics / Connections).
	for _, tab := range plan.tabs {
		tab := tab
		btn := u.dock.tabClicks[tab.panel]
		if btn == nil {
			continue
		}
		lbl := u.panelTitle(tab.panel)
		isAct := tab.active
		st := pmStyleTable
		col := u.pal.Muted
		if isAct {
			st = pmStyleTableBold
			col = u.pal.Accent
		}
		toff := op.Offset(tab.rect.Min).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Exact(tab.rect.Size())
		btn.Layout(tg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(isAct).Add(gtx.Ops)
			semantic.LabelOp(lbl).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			box := image.Rect(0, 0, tab.rect.Dx(), tab.rect.Dy())
			if gtx.Focused(btn) {
				drawPMFocusRing(gtx, u.pal, box, ToolRadius, u.pal.Panel)
			}
			if isAct {
				drawGradBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.ActiveTop, u.pal.ActiveBottom)
			} else if btn.Hovered() {
				fillRRect(gtx.Ops, box, gtx.Dp(ToolRadius), u.pal.Hover)
			}
			m := measureStyledText(gtx, u.shaper, st, 1, lbl)
			lx := plan.tabPad
			if lx+m.Size.X > box.Dx() {
				lx = max(0, (box.Dx()-m.Size.X)/2)
			}
			ly := max(0, (box.Dy()-m.Size.Y)/2)
			lo := op.Offset(image.Pt(lx, ly)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(max(0, box.Dx()-lx), box.Dy())}
			layoutStyledText(lg, u.shaper, st, col, text.Start, 1, lbl)
			lo.Pop()
			return layout.Dimensions{Size: box.Size()}
		})
		toff.Pop()
	}

	// 4. Single panel title (never duplicated for tabbed leaves).
	if leaf == nil || len(leaf.Panels) != 1 {
		return
	}
	titleX := gtx.Dp(40)
	titleRight := plan.width
	for _, tool := range plan.tools {
		if tool.rect.Max.Y <= plan.rowH && tool.rect.Min.X < titleRight {
			titleRight = tool.rect.Min.X
		}
	}
	availTitleW := titleRight - titleX - gtx.Dp(8)
	if availTitleW < gtx.Dp(24) {
		return
	}
	title := u.panelTitle(activeID)
	tm := measureStyledText(gtx, u.shaper, pmStylePanelTitle, 1, title)
	toff := op.Offset(image.Pt(titleX, (plan.rowH-tm.Size.Y)/2)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(availTitleW, plan.rowH)}
	layoutStyledText(tg, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, title)
	toff.Pop()
}
