package gui

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func dockRectsOverlap(a, b image.Rectangle) bool {
	return !a.Empty() && !b.Empty() && a.Intersect(b).Dx() > 0 && a.Intersect(b).Dy() > 0
}

func dockRectInside(r image.Rectangle, w, h int) bool {
	return !r.Empty() && r.Min.X >= 0 && r.Min.Y >= 0 && r.Max.X <= w && r.Max.Y <= h
}

func TestDockHeaderUnifiedPillTabsGeometry(t *testing.T) {
	ui, err := NewUI(newMockBackend(), nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	leafGroup := &DockNode{ID: "group", Panels: []PanelID{PanelCharts, PanelLogs}, ActiveTab: 0}
	leafCustom := &DockNode{ID: "custom", Panels: []PanelID{PanelLogs, PanelCharts}, ActiveTab: 0}
	leafAll := &DockNode{ID: "compact-tabs", Panels: append([]PanelID(nil), allPanelIDs...), ActiveTab: 0}
	leafSingle := &DockNode{ID: "single", Panels: []PanelID{PanelCharts}, ActiveTab: 0}

	checkPlan := func(t *testing.T, ui *UI, gtx layout.Context, plan dockHeaderPlan, leaf *DockNode, activeID PanelID, disableGrip, requireSingleRow bool) {
		t.Helper()
		if plan.truncated {
			t.Fatalf("header plan truncated at width=%d active=%s: %+v", plan.width, activeID, plan)
		}
		if plan.width != gtx.Constraints.Max.X {
			t.Fatalf("plan width=%d want %d", plan.width, gtx.Constraints.Max.X)
		}
		if plan.height < plan.rowH {
			t.Fatalf("plan height=%d < rowH=%d", plan.height, plan.rowH)
		}

		if disableGrip {
			if !plan.gripRect.Empty() {
				t.Fatalf("grip should be disabled, got %v", plan.gripRect)
			}
		} else {
			if !dockRectInside(plan.gripRect, plan.width, plan.height) {
				t.Fatalf("grip rect %v outside header %dx%d", plan.gripRect, plan.width, plan.height)
			}
			if !plan.gripIconRect.In(image.Rectangle{Max: image.Pt(plan.width, plan.height)}) {
				t.Fatalf("grip icon rect %v outside header", plan.gripIconRect)
			}
		}

		// Tabs: exactly one rounded pill per panel, in persisted/custom order.
		wantTabs := len(leaf.Panels)
		if wantTabs == 1 {
			wantTabs = 0
		}
		if len(plan.tabs) != wantTabs {
			t.Fatalf("got %d tabs, want %d (%v)", len(plan.tabs), wantTabs, leaf.Panels)
		}
		if plan.tabH != gtx.Dp(32) {
			t.Fatalf("tabH=%d want 32dp pill height %d", plan.tabH, gtx.Dp(32))
		}
		activeCount := 0
		firstTabY := -1
		for i, tb := range plan.tabs {
			if tb.panel != leaf.Panels[i] {
				t.Fatalf("tab %d panel=%s want %s (order changed)", i, tb.panel, leaf.Panels[i])
			}
			if tb.active {
				activeCount++
				if tb.panel != activeID {
					t.Fatalf("active tab=%s want %s", tb.panel, activeID)
				}
			}
			if !dockRectInside(tb.rect, plan.width, plan.height) {
				t.Fatalf("tab %s rect %v outside header %dx%d", tb.panel, tb.rect, plan.width, plan.height)
			}
			if tb.rect.Dy() != plan.tabH {
				t.Fatalf("tab %s height=%d want %d", tb.panel, tb.rect.Dy(), plan.tabH)
			}
			lbl := ui.panelTitle(tb.panel)
			m := measureStyledText(gtx, ui.shaper, pmStyleTableBold, 1, lbl)
			if tb.rect.Dx() < m.Size.X+2*plan.tabPad {
				t.Fatalf("tab %q text=%d clipped: rect=%d pad=%d", lbl, m.Size.X, tb.rect.Dx(), plan.tabPad)
			}
			if i == 0 {
				firstTabY = tb.rect.Min.Y
			} else if tb.rect.Min.Y != firstTabY {
				t.Fatalf("tab %s wrapped to y=%d while first tab y=%d at width=%d", tb.panel, tb.rect.Min.Y, firstTabY, plan.width)
			}
			if i > 0 && dockRectsOverlap(plan.tabs[i-1].rect, tb.rect) {
				t.Fatalf("tabs overlap: %v %v", plan.tabs[i-1].rect, tb.rect)
			}
		}
		if len(plan.tabs) > 0 && activeCount != 1 {
			t.Fatalf("got %d active tabs, want 1", activeCount)
		}
		if !disableGrip && len(plan.tabs) > 0 && plan.gripRect.Max.X > plan.tabs[0].rect.Min.X {
			t.Fatalf("grip %v overlaps tab area starting %d", plan.gripRect, plan.tabs[0].rect.Min.X)
		}

		// Tools: all expected actions present once, unclipped and non-overlapping.
		specs := ui.dockHeaderToolSpecs(gtx, activeID)
		specByKind := make(map[dockHeaderToolKind]dockToolSpec, len(specs))
		for _, s := range specs {
			specByKind[s.kind] = s
		}
		if len(plan.tools) != len(specs) {
			t.Fatalf("got %d tools, want %d for %s", len(plan.tools), len(specs), activeID)
		}
		seen := map[dockHeaderToolKind]bool{}
		for _, tool := range plan.tools {
			sp, ok := specByKind[tool.kind]
			if !ok {
				t.Fatalf("unexpected tool kind %v for %s", tool.kind, activeID)
			}
			if seen[tool.kind] {
				t.Fatalf("duplicate tool kind %v", tool.kind)
			}
			seen[tool.kind] = true
			if tool.rect.Dx() != sp.width {
				t.Fatalf("tool %v width=%d want %d (would clip)", tool.kind, tool.rect.Dx(), sp.width)
			}
			if tool.rect.Dy() != gtx.Dp(ToolSize) {
				t.Fatalf("tool %v height=%d want %d", tool.kind, tool.rect.Dy(), gtx.Dp(ToolSize))
			}
			if !dockRectInside(tool.rect, plan.width, plan.height) {
				t.Fatalf("tool %v rect %v outside header %dx%d", tool.kind, tool.rect, plan.width, plan.height)
			}
		}
		if activeID == PanelCharts {
			if !seen[dockHeaderToolChartPeriod] || !seen[dockHeaderToolChartPause] || !seen[dockHeaderToolMore] {
				t.Fatalf("missing Charts tools: %v", seen)
			}
			// Dropdown width must fit every period label in the current locale.
			periodRect := image.Rectangle{}
			for _, tool := range plan.tools {
				if tool.kind == dockHeaderToolChartPeriod {
					periodRect = tool.rect
				}
			}
			for _, key := range []string{"chart.1m", "chart.5m", "chart.15m"} {
				if need := measureSelectDropdownWidth(gtx, ui.shaper, ui.t(key)); periodRect.Dx() < need {
					t.Fatalf("period dropdown width=%d < needed=%d for %q", periodRect.Dx(), need, ui.t(key))
				}
			}
		}

		// Pairwise non-overlap across grip, tabs and all tools.
		all := make([]image.Rectangle, 0, len(plan.tabs)+len(plan.tools)+1)
		if !plan.gripRect.Empty() {
			all = append(all, plan.gripRect)
		}
		for _, tb := range plan.tabs {
			all = append(all, tb.rect)
		}
		for _, tool := range plan.tools {
			all = append(all, tool.rect)
		}
		for i := 0; i < len(all); i++ {
			for j := i + 1; j < len(all); j++ {
				if dockRectsOverlap(all[i], all[j]) {
					t.Fatalf("header rects overlap at width=%d active=%s: %v and %v", plan.width, activeID, all[i], all[j])
				}
			}
		}

		if requireSingleRow {
			if plan.height != plan.rowH || plan.wrappedTabs || plan.wrappedTools {
				t.Fatalf("width=%d active=%s expected unified single header row, got height=%d rowH=%d wrappedTabs=%v wrappedTools=%v",
					plan.width, activeID, plan.height, plan.rowH, plan.wrappedTabs, plan.wrappedTools)
			}
			for _, tool := range plan.tools {
				if tool.rect.Max.Y > plan.rowH {
					t.Fatalf("tool %v below single header row: %v rowH=%d", tool.kind, tool.rect, plan.rowH)
				}
			}
		}
	}

	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui.SetLanguageSetting(lang)
		for _, scale := range []float32{1.0, 1.25, 1.5} {
			for _, widthDP := range []int{360, 400, 440, 570, 740} {
				w := int(float32(widthDP) * scale)
				for _, activeID := range []PanelID{PanelCharts, PanelLogs} {
					leaf := leafGroup
					if activeID == PanelLogs {
						leaf = leafGroup
					}
					var ops op.Ops
					gtx := layout.Context{
						Ops:         &ops,
						Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
						Constraints: layout.Exact(image.Pt(w, 120)),
					}
					plan := ui.planDockHeader(gtx, leaf, activeID, w, false)
					leaf.ActiveTab = 0
					if activeID == PanelLogs {
						leaf.ActiveTab = 1
					}
					requireSingle := widthDP >= 440
					checkPlan(t, ui, gtx, plan, leaf, activeID, false, requireSingle)
					leaf.ActiveTab = 0
				}
			}

			// Custom persisted order (Logs before Charts) stays intact.
			{
				var ops op.Ops
				w := int(float32(460) * scale)
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(image.Pt(w, 120))}
				plan := ui.planDockHeader(gtx, leafCustom, PanelLogs, w, false)
				checkPlan(t, ui, gtx, plan, leafCustom, PanelLogs, false, true)
			}

			// Compact 408dp workspace (440x680 window) with all 4 panels.
			{
				var ops op.Ops
				w := int(float32(408) * scale)
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(image.Pt(w, 120))}
				for _, activeID := range []PanelID{PanelCharts, PanelLogs, PanelStats, PanelConnections} {
					plan := ui.planDockHeader(gtx, leafAll, activeID, w, true)
					checkPlan(t, ui, gtx, plan, leafAll, activeID, true, false)
					if plan.wrappedTabs {
						t.Fatalf("compact 4-tab header should keep tabs pill row intact: %+v", plan.tabs)
					}
				}
			}

			// Single-panel charts keeps title layout (no tabs) and never clips tools.
			{
				var ops op.Ops
				w := int(float32(360) * scale)
				gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(image.Pt(w, 120))}
				plan := ui.planDockHeader(gtx, leafSingle, PanelCharts, w, false)
				checkPlan(t, ui, gtx, plan, leafSingle, PanelCharts, false, true)
			}
		}
	}
}

func TestDockHeaderUnifiedTabsRealFrameBothTabs(t *testing.T) {
	type scene struct {
		name      string
		winW      int
		winH      int
		ratio     float32
		wantSplit bool
	}
	scenes := []scene{
		{name: "wide-single-group", winW: 1280, winH: 800},
		{name: "narrow-split-group", winW: 1024, winH: 800, ratio: 0.42, wantSplit: true},
	}
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			for _, lang := range []string{LangSettingRU, LangSettingEN} {
				ui, err := NewUI(newMockBackend(), nil)
				if err != nil {
					t.Fatalf("NewUI: %v", err)
				}
				ui.SetReducedMotion(true)
				ui.SetLanguageSetting(lang)
				ui.Navigate(PageOverview)
				group := &DockNode{ID: "leaf-group", Panels: []PanelID{PanelCharts, PanelLogs}, ActiveTab: 0}
				if sc.wantSplit {
					ui.dock.Root = &DockNode{
						ID:       "root-split",
						Split:    true,
						Vertical: false,
						Ratio:    sc.ratio,
						First:    group,
						Second:   &DockNode{ID: "leaf-stats-conn", Panels: []PanelID{PanelStats, PanelConnections}, ActiveTab: 0},
					}
				} else {
					ui.dock.Root = group
				}
				ui.dock.Hidden = nil

				var router input.Router
				var ops op.Ops
				now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
				metric := unit.Metric{PxPerDp: 1, PxPerSp: 1}
				renderFrame := func() {
					ops.Reset()
					gtx := layout.Context{
						Ops:         &ops,
						Source:      router.Source(),
						Metric:      metric,
						Constraints: layout.Exact(image.Pt(sc.winW, sc.winH)),
						Now:         now,
					}
					ui.Layout(gtx)
					router.Frame(&ops)
				}
				clickTab := func(panel PanelID) {
					t.Helper()
					r, ok := ui.dock.leafRects[panel]
					if !ok || r.Empty() {
						t.Fatalf("leaf rect for %s missing", panel)
					}
					activeID := group.Panels[group.ActiveTab]
					var pOps op.Ops
					gtx := layout.Context{
						Ops:         &pOps,
						Metric:      metric,
						Constraints: layout.Exact(image.Pt(r.Dx(), 120)),
					}
					plan := ui.planDockHeader(gtx, group, activeID, r.Dx(), false)
					var target image.Rectangle
					for _, tb := range plan.tabs {
						if tb.panel == panel {
							target = tb.rect
						}
					}
					if target.Empty() {
						t.Fatalf("tab %s not present in plan: %+v", panel, plan.tabs)
					}
					if plan.truncated || plan.height < plan.rowH {
						t.Fatalf("invalid real frame header plan: %+v", plan)
					}
					localCenter := target.Min.Add(target.Max).Div(2)
					center := r.Min.Add(localCenter).Add(image.Pt(ui.pageOriginX, 0))
					pos := f32.Pt(float32(center.X), float32(center.Y))
					now = now.Add(16 * time.Millisecond)
					router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary})
					renderFrame()
					now = now.Add(16 * time.Millisecond)
					router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary})
					renderFrame()
					renderFrame()
				}

				renderFrame()
				// Narrow split scene must exercise the real fallback while keeping
				// the unified pill tabs in the main header row (no underline strip).
				if sc.wantSplit {
					r := ui.dock.leafRects[PanelCharts]
					var pOps op.Ops
					gtx := layout.Context{Ops: &pOps, Metric: metric, Constraints: layout.Exact(image.Pt(r.Dx(), 120))}
					plan := ui.planDockHeader(gtx, group, PanelCharts, r.Dx(), false)
					if !plan.wrappedTools || len(plan.tabs) != 2 || plan.gripRect.Empty() {
						t.Fatalf("expected narrow split fallback with single grip + unified tabs + secondary tools, got %+v", plan)
					}
					if plan.wrappedTabs {
						t.Fatalf("tabs should stay on one unified pill row at narrow split width %d: %+v", r.Dx(), plan.tabs)
					}
				}

				clickTab(PanelLogs)
				if group.ActiveTab != 1 {
					t.Fatalf("%s: click on Logs tab did not activate it, ActiveTab=%d", lang, group.ActiveTab)
				}
				renderFrame()

				clickTab(PanelCharts)
				if group.ActiveTab != 0 {
					t.Fatalf("%s: click on Charts tab did not activate it, ActiveTab=%d", lang, group.ActiveTab)
				}
				renderFrame()
			}
		})
	}
}

func TestDockHeaderUnifiedTabsPreservePanelActionsOnCompact(t *testing.T) {
	ui, err := NewUI(newMockBackend(), nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 440, 680, 1.0)

	r := ui.dock.leafRects[PanelCharts]
	if r.Empty() {
		t.Fatal("compact workspace rect missing")
	}
	var pOps op.Ops
	gtx := layout.Context{
		Ops:         &pOps,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(r.Dx(), 120)),
	}
	leaf := &DockNode{ID: "compact-tabs", Panels: append([]PanelID(nil), allPanelIDs...), ActiveTab: 0}
	plan := ui.planDockHeader(gtx, leaf, PanelCharts, r.Dx(), true)
	if !plan.wrappedTools || len(plan.tabs) != 4 || len(plan.tools) != 3 {
		t.Fatalf("expected compact fallback with 4 pill tabs and 3 chart tools, got %+v", plan)
	}

	ui.overview.chartPeriodBtn.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.openDropdownID != "chart-period" {
		t.Fatalf("chart period dropdown did not open in compact unified header: %q", ui.openDropdownID)
	}
	ui.overview.chartPauseBtn.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if !ui.overview.chartPaused {
		t.Fatal("chart pause button did not toggle in compact unified header")
	}

	ui.dock.tabClicks[PanelLogs].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.dock.CompactActive != PanelLogs {
		t.Fatalf("compact tab click did not select Logs: got %s", ui.dock.CompactActive)
	}
	ui.overview.logsFilterBtn.Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if !ui.overview.logsToolbarOpen {
		t.Fatal("logs filter button did not toggle in compact unified header")
	}
}
