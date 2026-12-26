package gui

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/mascot"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func mouseFrames(draw func(layout.Context)) func(pointer.Kind, pointer.Buttons, image.Point) {
	var router input.Router
	now := testNow
	return func(kind pointer.Kind, buttons pointer.Buttons, pos image.Point) {
		if kind != 0 {
			router.Queue(pointer.Event{Source: pointer.Mouse, Kind: kind, Buttons: buttons,
				Position: f32.Pt(float32(pos.X), float32(pos.Y))})
		}
		now = now.Add(16 * time.Millisecond)
		ops := new(op.Ops)
		draw(layout.Context{Ops: ops, Source: router.Source(), Now: now,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900))})
		router.Frame(ops)
	}
}

func TestRouteDragStableAcrossFrames(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingRU, true)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(false)
	ui.Navigate(PageRoutes)
	layoutFrame(ui, 1440, 900, 1)
	r := &ui.routesPage
	frame := mouseFrames(func(g layout.Context) { ui.layoutRoutesServerTab(g, ui.backend.Snapshot(), "single", bpWide, image.Point{}) })
	frame(0, 0, image.Point{})
	if len(r.rules) != 3 {
		t.Fatalf("got %d rules", len(r.rules))
	}
	before := slices.Clone(r.rules)
	h := r.dragRowH
	start := r.dragListRect.Min.Add(image.Pt(9, 2*h+h/2))
	frame(pointer.Press, pointer.ButtonPrimary, start)
	if r.dragRowID != before[2].id {
		t.Fatalf("did not grab third row: %q", r.dragRowID)
	}
	dest := start.Sub(image.Pt(0, h))
	frame(pointer.Move, pointer.ButtonPrimary, dest)
	if r.rules[1] != before[2] || r.dragRowAnimY[before[1].id] != -float32(h) || len(r.dragRowAnimY) != 1 {
		t.Fatalf("expected a single downward slide starting at old position: %v", r.dragRowAnimY)
	}
	// Tremble by a pixel around the midpoint and then hold the mouse still.
	for i := range 18 {
		frame(pointer.Move, pointer.ButtonPrimary, dest.Add(image.Pt(0, h/2+i%2)))
		if r.rules[0] != before[0] || r.rules[1] != before[2] || r.dragRowAnimY[before[0].id] != 0 {
			t.Fatalf("unintended reorder on frame %d", i)
		}
	}
	frame(pointer.Release, 0, dest)
	if r.dragSettleToY != float32(dest.Y-h/2) || !r.dragSettling {
		t.Fatal("incorrect landing slot")
	}
	for range 12 {
		frame(0, 0, image.Point{})
	}
	if r.dragSettling || len(r.dragRowAnimY) != 0 {
		t.Fatal("slide did not settle")
	}
	frame(pointer.Press, pointer.ButtonPrimary, start)
	frame(pointer.Move, pointer.ButtonPrimary, start.Sub(image.Pt(0, 2*h)))
	if r.rules[0] != before[1] || len(r.dragRowAnimY) != 2 {
		t.Fatal("fast drag missed a slot")
	}
	if !ui.cancelRouteDrag() || !slices.Equal(r.rules, []*routeRowDraft{before[0], before[2], before[1]}) {
		t.Fatal("cancel lost original order")
	}
}

func TestDockDragFourColumnsAndContextMenu(t *testing.T) {
	for _, full := range []bool{false, true} {
		ui, err := buildRedesignDemoUI(LangSettingRU, true)
		if err != nil {
			t.Fatal(err)
		}
		d := ui.dock
		d.Root.Vertical = false
		frame := mouseFrames(func(g layout.Context) { ui.Layout(g) })
		frame(0, 0, image.Point{})
		window := func(p image.Point) image.Point { return p.Add(image.Pt(ui.pageOriginX, 0)) }
		src, dst := d.leafRects[PanelCharts], d.leafRects[PanelLogs]
		if dst.Empty() || src.Min.Y != dst.Min.Y {
			t.Fatal("expected four columns")
		}
		start := window(src.Min.Add(image.Pt(20, 26)))
		end := window(image.Pt(dst.Min.X+dst.Dx()/2, dst.Max.Y-70))
		want := PanelLogs
		if full {
			end = window(image.Pt(src.Min.X+src.Dx()/2, src.Max.Y-8))
			want = dockWorkspace
		}
		frame(pointer.Press, pointer.ButtonPrimary, start)
		frame(pointer.Move, pointer.ButtonPrimary, end)
		if d.HoverTarget != want || d.HoverZone != DropBottom {
			t.Fatalf("want bottom of %s, got %s zone %d", want, d.HoverTarget, d.HoverZone)
		}
		preview := d.previewRect(src.Union(dst), int(PanelGap))
		frame(pointer.Release, 0, end)
		frame(0, 0, image.Point{})
		placed := d.leafRects[PanelCharts]
		if preview != placed {
			t.Fatalf("preview %v disagrees with placement %v", preview, placed)
		}
		if placed.Min.Y <= src.Min.Y || (placed.Dx() == dst.Max.X-src.Min.X) != full || d.Dragging {
			t.Fatalf("unexpected placement %v, full=%v", placed, full)
		}
		if restored := dockFromSettings(ui.prefs.Workspace.Dock); restored.Root.Vertical != full || len(restored.VisiblePanels()) != 4 {
			t.Fatal("layout did not persist")
		}
		for _, pid := range allPanelIDs {
			r := d.leafRects[pid]
			pt := r.Min.Add(r.Size().Div(2))
			frame(pointer.Press, pointer.ButtonSecondary, window(pt))
			if !d.ctxOpen || d.ctxPos != pt {
				t.Fatalf("context menu failed over %s: %v", pid, d.ctxPos)
			}
			frame(pointer.Release, 0, window(pt))
			d.ctxOpen = false
			frame(0, 0, image.Point{})
		}
	}
}

func TestOverviewPoufAndMascotPointerDispatch(t *testing.T) {
	ui, err := buildRedesignDemoUI(LangSettingRU, false)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(false)
	ui.updatePrefs(func(s *settings.Settings) {
		s.Shoroh.Enabled = true
		s.Shoroh.ReducedMotion = false
		s.Shoroh.CursorReaction = true
		s.Shoroh.RoamOutsideHeader = true
		s.Shoroh.PosX, s.Shoroh.PosY, s.Shoroh.HasCustomPos = 500, 300, true
	})
	frame := mouseFrames(func(g layout.Context) { ui.Layout(g) })
	advance := func(n int) {
		for range n {
			frame(0, 0, image.Point{})
		}
	}
	click := func(pt image.Point) {
		frame(pointer.Press, pointer.ButtonPrimary, pt)
		frame(pointer.Release, 0, pt)
	}
	advance(3)
	art := ui.shorohHomeRect
	home := image.Rect(art.Max.X-172, art.Min.Y-10, art.Max.X-12, art.Min.Y+150)
	seat := ui.shoroh.PoufBoxPx(160, 1, home)
	click(seat.Min.Add(seat.Size().Div(2)))
	advance(35)
	if b := ui.shoroh.Behavior(); b != mascot.BehaviorPoufSit {
		t.Fatalf("pouf click resulted in %v", b)
	}
	if got := ui.shoroh.ResolveBoxPx(160, 1, home); got != home {
		t.Fatalf("seated at %v instead of %v", got, home)
	}
	// A click on the hood should hide the eyes, without standing up.
	click(home.Min.Add(image.Pt(68, 45)))
	advance(30)
	if b := ui.shoroh.Behavior(); b != mascot.BehaviorHideHood {
		t.Fatalf("hood click resulted in %v", b)
	}
	advance(100)
	if b := ui.shoroh.Behavior(); b != mascot.BehaviorPoufSit {
		t.Fatalf("lost seat after click: %v", b)
	}
	// Find exposed cushion within the mascot's rectangular pointer handler.
	overlap := seat.Intersect(ui.shoroh.InteractiveBoxPx(160, 1, home))
	for x := overlap.Min.X; x < overlap.Max.X; x++ {
		pt := image.Pt(x, seat.Min.Y+seat.Dy()/2)
		if !ui.shoroh.HitTestPoufPx(pt, 160, 1, home) || ui.shoroh.HitTestPx(pt, 160, 1, home) {
			continue
		}
		click(pt)
		if b := ui.shoroh.Behavior(); b != mascot.BehaviorPoufRise {
			t.Fatalf("exposed seat click resulted in %v", b)
		}
		advance(60)
		if box := ui.shoroh.ResolveBoxPx(160, 1, home); box.Min != image.Pt(500, 300) {
			t.Fatalf("lost custom position: %v", box)
		}
		return
	}
	t.Fatal("no exposed cushion pixels")
}
