//go:build novulkan || headless_gpu

package mascot

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

func TestHeadlessRenderShorohStatesDarkAndLight(t *testing.T) {
	const (
		cell = 192
		cols = 5
		rows = 2
		winW = cols * cell
		winH = rows * cell
	)

	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()

	darkPal := theme.DarkPalette()
	lightPal := theme.LightPalette()
	var ops op.Ops
	paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, winW, cell)).Op())
	paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, cell, winW, winH)).Op())

	t0 := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	gtx := layout.Context{
		Ops:         &ops,
		Now:         t0,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(winW, winH)),
	}

	scenarios := []struct {
		debug string
		steps int
	}{
		{"idle", 12},
		{"connecting", 28},
		{"globe", 24},
		{"hang", 20},
		{"sleep", 24},
	}

	for row, isLight := range []bool{false, true} {
		for i, sc := range scenarios {
			ctrl := NewShorohController()
			_ = ctrl.Step(t0)
			if sc.debug != "idle" {
				ctrl.TriggerDebugState(sc.debug, t0.Add(16*time.Millisecond))
			}
			ctrl.OnWindowPointerMove(f32.Pt(60, 120), t0.Add(32*time.Millisecond))
			ts := t0
			for k := 0; k < sc.steps; k++ {
				ts = ts.Add(16 * time.Millisecond)
				_ = ctrl.Step(ts)
			}
			_, _ = ctrl.DrawWithOptions(gtx, DrawOptions{
				Size:       176,
				Now:        ts.Add(16 * time.Millisecond),
				LightTheme: isLight,
				Bounds:     image.Rect(i*cell+8, row*cell+8, i*cell+8+176, row*cell+8+176),
			})
		}
	}

	if err := w.Frame(&ops); err != nil {
		t.Fatalf("headless Frame: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless Screenshot: %v", err)
	}

	// Row 0: Dark theme (#0A0A0A) -> verify cream hood/cloak, rust trim/scarf, and glowing eyes render cleanly!
	for i := range scenarios {
		lit := 0
		for y := 8; y < 8+176; y++ {
			for x := i*cell + 8; x < i*cell+8+176; x++ {
				px := img.RGBAAt(x, y)
				if px.R > 35 || px.G > 35 {
					lit++
				}
			}
		}
		if lit < 800 {
			t.Errorf("dark mascot cell %d (%s) rendered too few pixels: %d", i, scenarios[i].debug, lit)
		}
	}

	// Row 1: Light theme "Лён" (#F8F5ED) -> verify warm #856B52 contour, dark face, and rust trim stand out!
	for i := range scenarios {
		contrasting := 0
		for y := cell + 8; y < cell+8+176; y++ {
			for x := i*cell + 8; x < i*cell+8+176; x++ {
				px := img.RGBAAt(x, y)
				if px.G < 0xC8 && px.B < 0xB0 {
					contrasting++
				}
			}
		}
		if contrasting < 300 {
			t.Errorf("light mascot cell %d (%s) rendered too few contrasting pixels: %d", i, scenarios[i].debug, contrasting)
		}
	}

	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		f, err := os.Create(filepath.Join(outDir, "mascot_states_preview.png"))
		if err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

func TestHeadlessRenderMotionAndGazeStrip(t *testing.T) {
	const (
		cell = 192
		cols = 4
		rows = 2
		winW = cols * cell
		winH = rows * cell
	)
	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()

	darkPal := theme.DarkPalette()
	lightPal := theme.LightPalette()
	var ops op.Ops
	paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, winW, cell)).Op())
	paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, cell, winW, winH)).Op())

	t0 := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	gtx := layout.Context{
		Ops:         &ops,
		Now:         t0,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(winW, winH)),
	}

	// 4 sequential motion & gaze frames:
	// 0: look left-up, calm curved scarf wave
	// 1: look right-down, scarf wave phase shift
	// 2: wind/traffic breeze fluttering curved scarf
	// 3: rapid hood-drag swing with trailing scarf
	gazeTargets := []f32.Point{
		f32.Pt(20, 10),
		f32.Pt(1100, 680),
		f32.Pt(600, 200),
		f32.Pt(900, 150),
	}

	for row, isLight := range []bool{false, true} {
		ctrl := NewShorohController()
		ctrl.SetWorkspaceBounds(
			RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
			RectDp{MinX: 500, MinY: 200, MaxX: 676, MaxY: 376},
		)
		ts := t0
		_ = ctrl.Step(ts)
		for col := 0; col < cols; col++ {
			ctrl.OnWindowPointerMove(gazeTargets[col], ts)
			if col == 2 {
				ctrl.NotifyTraffic(10_000_000, 5_000_000, ts)
			}
			if col == 3 {
				ctrl.BeginDrag(f32.Pt(580, 260), ts)
			}
			for k := 0; k < 22; k++ {
				ts = ts.Add(16 * time.Millisecond)
				if col == 3 {
					ctrl.UpdateDrag(f32.Pt(580+float32(k)*12, 260-float32(k)*2), ts)
				}
				_ = ctrl.Step(ts)
			}
			_, _ = ctrl.DrawWithOptions(gtx, DrawOptions{
				Size:       176,
				Now:        ts.Add(16 * time.Millisecond),
				LightTheme: isLight,
				Bounds:     image.Rect(col*cell+8, row*cell+8, col*cell+8+176, row*cell+8+176),
			})
		}
	}

	if err := w.Frame(&ops); err != nil {
		t.Fatalf("headless Frame: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless Screenshot: %v", err)
	}

	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		f, err := os.Create(filepath.Join(outDir, "mascot_motion_gaze_strip.png"))
		if err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

func TestHeadlessRenderPoufAnd11Behaviors(t *testing.T) {
	const cell = 192

	type stripCell struct {
		name     string
		withPouf bool
		setup    func(c *ShorohController, t0 time.Time) time.Time
	}

	renderStrip := func(fileName string, items []stripCell) {
		cols := len(items)
		rows := 2
		winW := cols * cell
		winH := rows * cell
		w, err := headless.NewWindow(winW, winH)
		if err != nil {
			t.Skipf("headless GPU unavailable: %v", err)
		}
		defer w.Release()

		darkPal := theme.DarkPalette()
		lightPal := theme.LightPalette()
		var ops op.Ops
		paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, winW, cell)).Op())
		paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, cell, winW, winH)).Op())

		t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		gtx := layout.Context{
			Ops:         &ops,
			Now:         t0,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(winW, winH)),
		}

		for row, isLight := range []bool{false, true} {
			for col, item := range items {
				ctrl := NewShorohController()
				ctrl.SetWorkspaceBounds(
					RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
					RectDp{MinX: 500, MinY: 200, MaxX: 676, MaxY: 376},
				)
				_ = ctrl.Step(t0)
				ts := item.setup(ctrl, t0)
				bounds := image.Rect(col*cell+8, row*cell+8, col*cell+8+176, row*cell+8+176)
				if item.withPouf {
					ctrl.DrawPoufPx(&ops, bounds, isLight)
				}
				_, _ = ctrl.DrawWithOptions(gtx, DrawOptions{
					Size:       176,
					Now:        ts.Add(16 * time.Millisecond),
					LightTheme: isLight,
					Bounds:     bounds,
				})
			}
		}

		if err := w.Frame(&ops); err != nil {
			t.Fatalf("headless Frame (%s): %v", fileName, err)
		}
		img := image.NewRGBA(image.Rect(0, 0, winW, winH))
		if err := w.Screenshot(img); err != nil {
			t.Fatalf("headless Screenshot (%s): %v", fileName, err)
		}

		if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
			_ = os.MkdirAll(outDir, 0o755)
			f, err := os.Create(filepath.Join(outDir, fileName))
			if err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}

	advance := func(c *ShorohController, ts time.Time, frames int) time.Time {
		for k := 0; k < frames; k++ {
			ts = ts.Add(16 * time.Millisecond)
			_ = c.Step(ts)
		}
		return ts
	}

	// Strip A: Standing Straight Legs + Tilted Head-Neck + Pouf Cozy States (Sit, Rise, Sleep, Warm Mug)
	renderStrip("mascot_pouf_cozy_strip.png", []stripCell{
		{"idle_straight", true, func(c *ShorohController, t0 time.Time) time.Time {
			return advance(c, t0, 18)
		}},
		{"head_tilt", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.OnWindowPointerMove(f32.Pt(20, 40), t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 30)
		}},
		{"pouf_sit", true, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("pouf_sit", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 26)
		}},
		{"pouf_rise", true, func(c *ShorohController, t0 time.Time) time.Time {
			c.OnPoufClick(t0)
			ts := advance(c, t0, 32)
			c.OnPoufClick(ts)
			return advance(c, ts, 24)
		}},
		{"curled_sleep", true, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("curled_sleep", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 30)
		}},
		{"warm_mug", true, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("mug", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 32)
		}},
	})

	// Strip B: Interactive Behaviors (Headpat, Poke, Hide Hood, Screen Knock, Screen Wipe, Server Search)
	renderStrip("mascot_interactions_strip.png", []stripCell{
		{"headpat", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("headpat", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 26)
		}},
		{"poke", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("poke", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 22)
		}},
		{"hide_hood", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.OnClick(t0.Add(16 * time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 30)
		}},
		{"screen_knock", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerScreenKnock(t0.Add(16 * time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 42)
		}},
		{"rest_lie", true, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorRestLie, 0.1)
			c.mu.Unlock()
			return advance(c, t0.Add(16*time.Millisecond), 30)
		}},
		{"globe", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("globe", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 30)
		}},
	})

	// Strip C: Peeks (Bottom, Side, Top) + Smooth Catmull-Rom Wind Scarf
	renderStrip("mascot_peeks_strip.png", []stripCell{
		{"peek_bottom", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekBottom, 0.1)
			c.mu.Unlock()
			return advance(c, t0.Add(16*time.Millisecond), 48)
		}},
		{"peek_side", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekSide, 0.1)
			c.mu.Unlock()
			return advance(c, t0.Add(16*time.Millisecond), 48)
		}},
		{"peek_top", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekTop, 0.1)
			c.mu.Unlock()
			return advance(c, t0.Add(16*time.Millisecond), 48)
		}},
		{"catmull_wind", false, func(c *ShorohController, t0 time.Time) time.Time {
			c.NotifyTraffic(12_000_000, 6_000_000, t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 42)
		}},
	})
}

type videoBenchMetrics struct {
	MainFrames      int     `json:"main_frames"`
	MainSimFPS      int     `json:"main_sim_fps"`
	SlowMoFrames    int     `json:"slowmo_frames"`
	SlowMoSimFPS    int     `json:"slowmo_sim_fps"`
	Resolution      string  `json:"resolution"`
	StepP50Ms       float64 `json:"step_p50_ms"`
	StepP95Ms       float64 `json:"step_p95_ms"`
	StepMaxMs       float64 `json:"step_max_ms"`
	DrawFrameP50Ms  float64 `json:"draw_frame_p50_ms"`
	DrawFrameP95Ms  float64 `json:"draw_frame_p95_ms"`
	DrawFrameMaxMs  float64 `json:"draw_frame_max_ms"`
	TotalFrameP50Ms float64 `json:"total_frame_p50_ms"`
	TotalFrameP95Ms float64 `json:"total_frame_p95_ms"`
	TotalFrameMaxMs float64 `json:"total_frame_max_ms"`
	EffectiveFPS    float64 `json:"effective_fps"`
	TransparentPass bool    `json:"transparent_corner_passthrough"`
	SolidBodyHit    bool    `json:"solid_body_hit"`
	PhysicsSubsteps uint64  `json:"physics_substeps"`
	FromAtlas       bool    `json:"from_atlas"`
}

func percentileFloat64(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// TestHeadlessRenderMascotVideoFrames renders the A6 verification reels (main 30s @ 30fps +
// 0.25x slow-motion transition reel) on a 960x540 split Dark/Light stage and writes frame-time
// benchmark telemetry to metrics.json when PROTOM_MASCOT_VIDEO_DIR is set.
func TestHeadlessRenderMascotVideoFrames(t *testing.T) {
	outDir := os.Getenv("PROTOM_MASCOT_VIDEO_DIR")
	if outDir == "" {
		t.Skip("PROTOM_MASCOT_VIDEO_DIR not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	const (
		winW       = 960
		winH       = 540
		halfW      = 480
		mascotSize = 176
	)
	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()

	darkPal := theme.DarkPalette()
	lightPal := theme.LightPalette()
	fastPNG := png.Encoder{CompressionLevel: png.BestSpeed}
	frameBuf := image.NewRGBA(image.Rect(0, 0, winW, winH))

	drawDot := func(ops *op.Ops, cx, cy, r float32, col color.NRGBA) {
		var p clip.Path
		p.Begin(ops)
		const segs = 16
		for i := 0; i < segs; i++ {
			a := float64(i) * 2.0 * math.Pi / float64(segs)
			x := cx + float32(math.Cos(a))*r
			y := cy + float32(math.Sin(a))*r
			if i == 0 {
				p.MoveTo(f32.Pt(x, y))
			} else {
				p.LineTo(f32.Pt(x, y))
			}
		}
		p.Close()
		paint.FillShape(ops, col, clip.Outline{Path: p.End()}.Op())
	}

	renderSplitFrame := func(
		ctrl *ShorohController,
		ts time.Time,
		progress float32,
		ptr *f32.Point,
		ptrCol color.NRGBA,
		panel *RectDp,
	) (stepMs, drawMs float64) {
		tStart := time.Now()
		snap := ctrl.Step(ts)
		stepMs = float64(time.Since(tStart).Microseconds()) / 1000.0

		tDraw := time.Now()
		var ops op.Ops
		// Split background: Dark (#0A0A0A) left, Light (#F8F5ED) right + subtle divider.
		paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, halfW, winH)).Op())
		paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(halfW, 0, winW, winH)).Op())
		paint.FillShape(&ops, color.NRGBA{R: 0x85, G: 0x6B, B: 0x52, A: 0x88}, clip.Rect(image.Rect(halfW-1, 0, halfW+1, winH)).Op())

		// Phase progress bar along bottom edge.
		barW := int(math.Round(float64(clampf(progress, 0, 1) * float32(winW))))
		paint.FillShape(&ops, color.NRGBA{R: 0x33, G: 0x2A, B: 0x24, A: 0x80}, clip.Rect(image.Rect(0, winH-6, winW, winH)).Op())
		if barW > 0 {
			paint.FillShape(&ops, color.NRGBA{R: 0xD4, G: 0x7A, B: 0x32, A: 0xFF}, clip.Rect(image.Rect(0, winH-6, barW, winH)).Op())
		}

		// Render on both Dark (offset 0) and Light (offset +480) stages using identical live RenderState!
		rs := ctrl.RenderStateCopy()
		box := ctrl.ResolveBoxDp(mascotSize)
		bx := int(math.Round(float64(box.MinX)))
		by := int(math.Round(float64(box.MinY)))

		for side, isLight := range []bool{false, true} {
			ox := side * halfW
			// Optional visible panel-edge ledge bar during Hang/Perch IK!
			if panel != nil && !panel.Empty() {
				pr := image.Rect(
					ox+int(math.Round(float64(panel.MinX))),
					int(math.Round(float64(panel.MinY))),
					ox+int(math.Round(float64(panel.MaxX))),
					int(math.Round(float64(panel.MaxY))),
				)
				fillCol := color.NRGBA{R: 0x1E, G: 0x1B, B: 0x18, A: 0xFF}
				edgeCol := color.NRGBA{R: 0xD4, G: 0x7A, B: 0x32, A: 0xFF}
				if isLight {
					fillCol = color.NRGBA{R: 0xEB, G: 0xE3, B: 0xD5, A: 0xFF}
					edgeCol = color.NRGBA{R: 0x85, G: 0x6B, B: 0x52, A: 0xFF}
				}
				paint.FillShape(&ops, fillCol, clip.Rect(pr).Op())
				paint.FillShape(&ops, edgeCol, clip.Rect(image.Rect(pr.Min.X, pr.Min.Y, pr.Max.X, pr.Min.Y+3)).Op())
			}

			if snap.Enabled {
				rsSide := rs
				rsSide.LightTheme = isLight
				st := op.Offset(image.Pt(ox+bx, by)).Push(&ops)
				cl := clip.Rect(image.Rect(0, 0, mascotSize, mascotSize)).Push(&ops)
				DrawRig(&ops, &rsSide, mascotSize)
				cl.Pop()
				st.Pop()
			}

			// Optional pointer target reticle during gaze / drag / click-through probe!
			if ptr != nil {
				drawDot(&ops, float32(ox)+ptr.X, ptr.Y, 7.5, color.NRGBA{R: ptrCol.R, G: ptrCol.G, B: ptrCol.B, A: 0x55})
				drawDot(&ops, float32(ox)+ptr.X, ptr.Y, 3.2, ptrCol)
			}
		}

		if err := w.Frame(&ops); err != nil {
			t.Fatalf("headless Frame: %v", err)
		}
		drawMs = float64(time.Since(tDraw).Microseconds()) / 1000.0
		if err := w.Screenshot(frameBuf); err != nil {
			t.Fatalf("headless Screenshot: %v", err)
		}
		return stepMs, drawMs
	}

	writeFrame := func(name string) {
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if err := fastPNG.Encode(f, frameBuf); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", name, err)
		}
		_ = f.Close()
	}

	// --- 1. MAIN REEL: 900 frames @ 30fps (30.0s real-time covering all A6 scenarios) ---
	const mainFrames = 900
	const mainFPS = 30
	mainDt := time.Second / mainFPS

	safe := RectDp{MinX: 12, MinY: 16, MaxX: halfW - 12, MaxY: winH - 18}
	home := RectDp{MinX: halfW - mascotSize - 24, MinY: 36, MaxX: halfW - 24, MaxY: 36 + mascotSize}
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(safe, home)
	ctrl.SetAutonomousFreq(FreqOften)

	t0 := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	ts := t0
	_ = ctrl.Step(ts)
	ctrl.TriggerEntrance(ts)

	stepTimes := make([]float64, 0, mainFrames+180)
	drawTimes := make([]float64, 0, mainFrames+180)
	totalTimes := make([]float64, 0, mainFrames+180)

	var (
		startedHang    bool
		startedDrag    bool
		endedDrag      bool
		startedGlobe   bool
		stoppedGlobe   bool
		startedConn    bool
		startedOK      bool
		startedErr     bool
		startedRecov   bool
		startedYawn    bool
		startedSleep   bool
		startedWake    bool
		transparentOK  = true
		solidBodyHitOK = false
	)

	for i := 0; i < mainFrames; i++ {
		sec := float64(i) / float64(mainFPS)
		ts = ts.Add(mainDt)

		var ptr *f32.Point
		ptrCol := color.NRGBA{R: 0xFF, G: 0xA8, B: 0x3E, A: 0xFF}
		var panel *RectDp

		switch {
		case sec < 2.2:
			// Intro peek -> grip -> pull-up -> hover.
		case sec < 6.0:
			// Slow figure-8 gaze sweep across entire stage + natural blinks!
			u := (sec - 2.2) / 3.8
			ang := u * 2.0 * math.Pi
			p := f32.Pt(
				float32(240+190*math.Cos(ang)),
				float32(270+175*math.Sin(ang*2.0)),
			)
			ctrl.OnWindowPointerMove(p, ts)
			ptr = &p
		case sec < 9.8:
			// Flight -> dash -> brake -> Ledge Hang IK with moving & vanishing panel!
			ctrl.OnWindowPointerLeave(ts)
			if !startedHang {
				startedHang = true
				pRect := RectDp{MinX: 60, MinY: 280, MaxX: 340, MaxY: 440}
				ctrl.SetPanelAnchors([]RectDp{pRect})
				ctrl.TriggerDebugState("hang", ts)
			}
			if sec < 9.0 {
				shiftY := float32(0)
				if sec > 7.8 {
					shiftY = float32((sec - 7.8) / 1.2 * 48.0)
				}
				pRect := RectDp{MinX: 60, MinY: 280 + shiftY, MaxX: 340, MaxY: 440 + shiftY}
				ctrl.SetPanelAnchors([]RectDp{pRect})
				panel = &pRect
			} else {
				// Panel vanishes -> smooth IK release!
				ctrl.SetPanelAnchors(nil)
			}
		case sec < 13.0:
			// User hood-drag swing with leg/scarf pendulum inertia + soft landing + return!
			if !startedDrag {
				startedDrag = true
				ctrl.ResetPosition(ts)
				_ = ctrl.Step(ts.Add(time.Millisecond))
				box := ctrl.ResolveBoxDp(mascotSize)
				ctrl.BeginDrag(f32.Pt(box.MinX+mascotSize*0.5, box.MinY+mascotSize*0.28), ts)
			}
			if sec < 12.1 {
				u := (sec - 9.8) / 2.3
				dp := f32.Pt(
					float32(240+130*math.Sin(u*2.4*math.Pi)),
					float32(220+65*math.Cos(u*2.0*math.Pi)),
				)
				ctrl.UpdateDrag(dp, ts)
				ptr = &dp
				ptrCol = color.NRGBA{R: 0x52, G: 0xC4, B: 0xFF, A: 0xFF}
			} else if !endedDrag {
				endedDrag = true
				ctrl.EndDrag(ts)
				ctrl.ResetPosition(ts)
			}
		case sec < 16.5:
			// Server-select glowing globe + orbiting rings + supporting/pointing IK!
			if !startedGlobe {
				startedGlobe = true
				ctrl.SetServerSelectActive(true, RectDp{}, ts)
			}
		case sec < 18.5:
			if !stoppedGlobe {
				stoppedGlobe = true
				ctrl.SetServerSelectActive(false, RectDp{}, ts)
			}
			if !startedConn {
				startedConn = true
				ctrl.SetVPNState(StateConnecting, ts)
			}
		case sec < 20.5:
			if !startedOK {
				startedOK = true
				ctrl.SetVPNState(StateConnected, ts)
			}
			ctrl.NotifyTraffic(11_000_000, 6_000_000, ts)
		case sec < 22.0:
			if !startedErr {
				startedErr = true
				ctrl.SetVPNState(StateFailed, ts)
			}
		case sec < 23.0:
			if !startedRecov {
				startedRecov = true
				ctrl.SetVPNState(StateIdle, ts)
			}
		case sec < 24.6:
			if !startedYawn {
				startedYawn = true
				ctrl.TriggerDebugState("yawn", ts)
			}
		case sec < 27.0:
			if !startedSleep {
				startedSleep = true
				ctrl.TriggerDebugState("sleep", ts)
			}
		case sec < 28.2:
			if !startedWake {
				startedWake = true
				ctrl.TriggerDebugState("wake", ts)
			}
		default:
			// Click-through transparent corner vs solid body hit-test verification!
			box := ctrl.ResolveBoxDp(mascotSize)
			if sec < 29.1 {
				corner := f32.Pt(box.MinX+3, box.MinY+3)
				hit := ctrl.HitTest(corner, mascotSize)
				if hit {
					transparentOK = false
				}
				ptr = &corner
				ptrCol = color.NRGBA{R: 0x3D, G: 0xD6, B: 0x8C, A: 0xFF} // green = click passes through!
			} else {
				center := f32.Pt(box.MinX+mascotSize*0.5, box.MinY+mascotSize*0.5)
				if ctrl.HitTest(center, mascotSize) {
					solidBodyHitOK = true
				}
				ptr = &center
				ptrCol = color.NRGBA{R: 0xFF, G: 0x5C, B: 0x5C, A: 0xFF} // red = solid body hit!
			}
		}

		sMs, dMs := renderSplitFrame(ctrl, ts, float32(i)/float32(mainFrames-1), ptr, ptrCol, panel)
		stepTimes = append(stepTimes, sMs)
		drawTimes = append(drawTimes, dMs)
		totalTimes = append(totalTimes, sMs+dMs)
		writeFrame(fmt.Sprintf("main_%04d.png", i))
	}

	// --- 2. SLOW-MOTION TRANSITION REEL: 180 frames @ 1/60s sim (3.0s -> 12s @ 15fps = 0.25x) ---
	const slowFrames = 180
	const slowSimFPS = 60
	slowDt := time.Second / slowSimFPS

	slowCtrl := NewShorohController()
	slowCtrl.SetWorkspaceBounds(safe, home)
	slowCtrl.SetPanelAnchors([]RectDp{{MinX: 60, MinY: 280, MaxX: 340, MaxY: 440}})
	tsSlow := t0
	_ = slowCtrl.Step(tsSlow)

	for i := 0; i < slowFrames; i++ {
		sec := float64(i) / float64(slowSimFPS)
		tsSlow = tsSlow.Add(slowDt)

		var ptr *f32.Point
		var panel *RectDp
		switch {
		case sec < 0.7:
			ang := (sec / 0.7) * math.Pi
			p := f32.Pt(float32(120+260*math.Cos(ang)), float32(160+180*math.Sin(ang)))
			slowCtrl.OnWindowPointerMove(p, tsSlow)
			ptr = &p
		case sec < 1.5:
			if i == 42 {
				slowCtrl.SetVPNState(StateConnecting, tsSlow)
			}
		case sec < 2.3:
			if i == 90 {
				slowCtrl.TriggerDebugState("hang", tsSlow)
			}
			pRect := RectDp{MinX: 60, MinY: 280, MaxX: 340, MaxY: 440}
			panel = &pRect
		default:
			if i == 138 {
				slowCtrl.SetServerSelectActive(true, RectDp{}, tsSlow)
			}
		}

		sMs, dMs := renderSplitFrame(slowCtrl, tsSlow, float32(i)/float32(slowFrames-1), ptr, color.NRGBA{R: 0xFF, G: 0xA8, B: 0x3E, A: 0xFF}, panel)
		stepTimes = append(stepTimes, sMs)
		drawTimes = append(drawTimes, dMs)
		totalTimes = append(totalTimes, sMs+dMs)
		writeFrame(fmt.Sprintf("slowmo_%04d.png", i))
	}

	sort.Float64s(stepTimes)
	sort.Float64s(drawTimes)
	sort.Float64s(totalTimes)

	totalP50 := percentileFloat64(totalTimes, 0.50)
	effFPS := 0.0
	if totalP50 > 0 {
		effFPS = 1000.0 / totalP50
	}

	m := videoBenchMetrics{
		MainFrames:      mainFrames,
		MainSimFPS:      mainFPS,
		SlowMoFrames:    slowFrames,
		SlowMoSimFPS:    slowSimFPS,
		Resolution:      fmt.Sprintf("%dx%d", winW, winH),
		StepP50Ms:       percentileFloat64(stepTimes, 0.50),
		StepP95Ms:       percentileFloat64(stepTimes, 0.95),
		StepMaxMs:       stepTimes[len(stepTimes)-1],
		DrawFrameP50Ms:  percentileFloat64(drawTimes, 0.50),
		DrawFrameP95Ms:  percentileFloat64(drawTimes, 0.95),
		DrawFrameMaxMs:  drawTimes[len(drawTimes)-1],
		TotalFrameP50Ms: totalP50,
		TotalFrameP95Ms: percentileFloat64(totalTimes, 0.95),
		TotalFrameMaxMs: totalTimes[len(totalTimes)-1],
		EffectiveFPS:    effFPS,
		TransparentPass: transparentOK,
		SolidBodyHit:    solidBodyHitOK,
		PhysicsSubsteps: ctrl.Metrics().PhysicsSteps,
		FromAtlas:       ctrl.Metrics().FromAtlas,
	}

	if !m.TransparentPass || !m.SolidBodyHit {
		t.Fatalf("hit-test verification failed: transparentPass=%v solidBodyHit=%v", m.TransparentPass, m.SolidBodyHit)
	}

	rawJSON, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal metrics: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "metrics.json"), rawJSON, 0o644); err != nil {
		t.Fatalf("write metrics.json: %v", err)
	}
	t.Logf("A6 Mascot Headless Video Benchmark (%s, %d+%d frames): step p50=%.3fms p95=%.3fms | draw+GPU p50=%.3fms p95=%.3fms | total p50=%.3fms p95=%.3fms max=%.3fms (~%.1f FPS)",
		m.Resolution, m.MainFrames, m.SlowMoFrames,
		m.StepP50Ms, m.StepP95Ms, m.DrawFrameP50Ms, m.DrawFrameP95Ms,
		m.TotalFrameP50Ms, m.TotalFrameP95Ms, m.TotalFrameMaxMs, m.EffectiveFPS)
}

// A correct pivot alone does not prevent the bottom shadow of the hood
// from showing below the scarf. Check actual pixels while looking down.
func TestHeadlessCollarAndHands(t *testing.T) {
	const size, width, count = 420, 270, 5
	w, err := headless.NewWindow(width*count, size)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()
	var ops op.Ops
	paint.Fill(&ops, theme.DarkPalette().Bg)
	var collars [count]Mat2D
	for i, action := range []string{"idle", "pouf_sit", "hide_hood", "headpat", "mug"} {
		c := NewShorohController()
		now := time.Unix(1800000000, 0)
		c.Step(now)
		if action == "hide_hood" {
			c.OnClick(now)
		} else {
			c.TriggerDebugState(action, now)
		}
		c.OnWindowPointerMove(f32.Pt(130, 155), now)
		for range 40 {
			now = now.Add(16 * time.Millisecond)
			c.Step(now)
		}
		rs := c.RenderStateCopy()
		region := image.Rect(i*width, 0, (i+1)*width, size)
		origin := region.Min.Add(image.Pt((width-size)/2, 0))
		if rs.Pose.SeatWeight > 0 {
			origin.X += int(size * 8 / 100)
		}
		cl := clip.Rect(region).Push(&ops)
		off := op.Offset(origin).Push(&ops)
		if rs.Pose.SeatWeight > 0 {
			DrawPouf(&ops, rs.Rig, size, false, rs.PoufSquish)
		}
		DrawRig(&ops, &rs, size)
		off.Pop()
		cl.Pop()
		collars[i] = Mat2DTRS(float32(origin.X), 0, 0, 1, 1).Mul(ComputeCanvasToBoxTransform(rs.Rig, size)).Mul(rs.World[rs.Rig.IdxCollar])
	}
	if err = w.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, width*count, size))
	if err = w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(outDir, "mascot_collar_and_hands.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err = png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
	for i, m := range collars[:4] {
		if DefaultRig().HasUnifiedBody {
			// Across the folded scarf collar wrap (y=-6..+10 around collar) there must be
			// ZERO dark face gap or background bleed even when gazing down or tilting!
			for y := -6; y <= 10; y++ {
				for x := -18; x <= 18; x++ {
					px, py := m.Apply(float32(x), float32(y))
					if img.RGBAAt(int(px), int(py)).R < 65 {
						t.Fatalf("dark seam across unified scarf collar in pose %d at (%d,%d)", i, x, y)
					}
				}
			}
		} else {
			// Legacy multi-part rig check.
			for y := 24; y <= 35; y++ {
				for x := -16; x <= 16; x++ {
					px, py := m.Apply(float32(x), float32(y))
					if img.RGBAAt(int(px), int(py)).R < 65 {
						t.Fatalf("dark seam under collar in pose %d at (%d,%d)", i, x, y)
					}
				}
			}
		}
	}
}

// TestHeadlessUnifiedComparisonAndMotionSequence renders the unified-body acceptance sheets:
//  1) Close-up (420px) & Header (160px) Dark + Light showcase: Standing, Sitting on Pouf, Warm Mug,
//     Head Tilt, and Hands Covering Eyes.
//  2) Real continuous motion sequence: Gaze Left -> Gaze Right -> Sit on Pouf -> Cover Eyes Raise ->
//     Cover Eyes Peak -> Return to Seated Lap -> Stand Up -> Standing Idle.
func TestHeadlessUnifiedComparisonAndMotionSequence(t *testing.T) {
	if !DefaultRig().HasUnifiedBody {
		t.Skip("unified_body mesh not active")
	}
	darkPal := theme.DarkPalette()
	lightPal := theme.LightPalette()

	renderPoseStrip := func(fileName string, cellSize, cellW int, lightTheme bool) {
		const cols = 5
		winW := cols * cellW
		winH := cellSize
		w, err := headless.NewWindow(winW, winH)
		if err != nil {
			t.Skipf("headless GPU unavailable: %v", err)
		}
		defer w.Release()

		var ops op.Ops
		bg := darkPal.Bg
		if lightTheme {
			bg = lightPal.Bg
		}
		paint.FillShape(&ops, bg, clip.Rect(image.Rect(0, 0, winW, winH)).Op())

		type poseCase struct {
			setup func(c *ShorohController, t0 time.Time) time.Time
			pouf  bool
		}
		stepN := func(c *ShorohController, ts time.Time, n int) time.Time {
			for range n {
				ts = ts.Add(16 * time.Millisecond)
				c.Step(ts)
			}
			return ts
		}
		cases := []poseCase{
			{pouf: true, setup: func(c *ShorohController, t0 time.Time) time.Time {
				return stepN(c, t0, 16)
			}},
			{pouf: true, setup: func(c *ShorohController, t0 time.Time) time.Time {
				c.OnPoufClick(t0)
				return stepN(c, t0, 36)
			}},
			{pouf: true, setup: func(c *ShorohController, t0 time.Time) time.Time {
				c.TriggerDebugState("mug", t0)
				return stepN(c, t0, 36)
			}},
			{pouf: false, setup: func(c *ShorohController, t0 time.Time) time.Time {
				c.OnWindowPointerMove(f32.Pt(10, 40), t0)
				return stepN(c, t0, 34)
			}},
			{pouf: false, setup: func(c *ShorohController, t0 time.Time) time.Time {
				c.OnClick(t0)
				return stepN(c, t0, 34)
			}},
		}

		for i, pc := range cases {
			c := NewShorohController()
			c.SetAutonomousFreq(FreqNever)
			c.SetWorkspaceBounds(RectDp{MaxX: 1280, MaxY: 800}, RectDp{MinX: 1000, MinY: 48, MaxX: 1160, MaxY: 208})
			t0 := time.Unix(1800000000, 0)
			c.Step(t0)
			pc.setup(c, t0)
			rs := c.RenderStateCopy()
			rs.LightTheme = lightTheme
			region := image.Rect(i*cellW, 0, (i+1)*cellW, cellSize)
			origin := region.Min.Add(image.Pt((cellW-cellSize)/2, 0))
			if rs.Pose.SeatWeight > 0 {
				origin.X += int(cellSize * 8 / 100)
			}
			cl := clip.Rect(region).Push(&ops)
			off := op.Offset(origin).Push(&ops)
			if pc.pouf {
				DrawPouf(&ops, rs.Rig, cellSize, lightTheme, rs.PoufSquish)
			}
			DrawRig(&ops, &rs, cellSize)
			off.Pop()
			cl.Pop()
		}

		if err := w.Frame(&ops); err != nil {
			t.Fatalf("Frame %s: %v", fileName, err)
		}
		img := image.NewRGBA(image.Rect(0, 0, winW, winH))
		if err := w.Screenshot(img); err != nil {
			t.Fatalf("Screenshot %s: %v", fileName, err)
		}
		if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
			_ = os.MkdirAll(outDir, 0o755)
			if f, err := os.Create(filepath.Join(outDir, fileName)); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}

	renderPoseStrip("mascot_unified_closeup_dark.png", 420, 270, false)
	renderPoseStrip("mascot_unified_closeup_light.png", 420, 270, true)
	renderPoseStrip("mascot_unified_header_dark.png", 160, 140, false)
	renderPoseStrip("mascot_unified_header_light.png", 160, 140, true)

	// Continuous 8-frame motion sequence: Gaze Left -> Gaze Right -> Sit -> Cover Eyes Mid ->
	// Cover Eyes Peak -> Return to Seated Lap -> Rising -> Standing Idle!
	const (
		seqCols = 8
		seqCell = 180
		winW    = seqCols * seqCell
		winH    = 2 * seqCell
	)
	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()
	var ops op.Ops
	paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, winW, seqCell)).Op())
	paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, seqCell, winW, winH)).Op())

	for row, isLight := range []bool{false, true} {
		c := NewShorohController()
		c.SetAutonomousFreq(FreqNever)
		c.SetWorkspaceBounds(RectDp{MaxX: 1280, MaxY: 800}, RectDp{MinX: 1000, MinY: 48, MaxX: 1160, MaxY: 208})
		now := time.Unix(1800000000, 0)
		c.Step(now)
		advance := func(frames int) {
			for range frames {
				now = now.Add(16 * time.Millisecond)
				c.Step(now)
			}
		}
		drawFrame := func(col int) {
			rs := c.RenderStateCopy()
			rs.LightTheme = isLight
			origin := image.Pt(col*seqCell, row*seqCell)
			cl := clip.Rect(image.Rect(origin.X, origin.Y, origin.X+seqCell, origin.Y+seqCell)).Push(&ops)
			off := op.Offset(origin).Push(&ops)
			DrawPouf(&ops, rs.Rig, seqCell, isLight, rs.PoufSquish)
			DrawRig(&ops, &rs, seqCell)
			off.Pop()
			cl.Pop()
		}

		// 0: Gaze extreme left
		c.OnWindowPointerMove(f32.Pt(20, 100), now)
		advance(24)
		drawFrame(0)
		// 1: Gaze extreme right
		c.OnWindowPointerMove(f32.Pt(1260, 120), now)
		advance(24)
		drawFrame(1)
		// 2: Click pouf -> smoothly sit on pouf
		c.OnWindowPointerMove(f32.Pt(640, 260), now)
		c.OnPoufClick(now)
		advance(30)
		drawFrame(2)
		// 3: Click -> hands rising to cover eyes (mid-gesture)
		c.OnClick(now)
		advance(12)
		drawFrame(3)
		// 4: Cover eyes peak
		advance(22)
		drawFrame(4)
		// 5: Smooth return to seated lap pose (still seated!)
		advance(100)
		drawFrame(5)
		// 6: Repeat pouf click -> smoothly standing up
		c.OnPoufClick(now)
		advance(22)
		drawFrame(6)
		// 7: Returned to standing beside pouf
		advance(50)
		drawFrame(7)
	}

	if err := w.Frame(&ops); err != nil {
		t.Fatalf("Frame motion sequence: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("Screenshot motion sequence: %v", err)
	}
	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		if f, err := os.Create(filepath.Join(outDir, "mascot_unified_motion_sequence.png")); err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}

// TestHeadlessRenderLiveFixesQAStrip renders all #72 live-fix visual checks across Dark & Light themes:
// 0: Standing + Pouf, 1: PoufSit, 2: RestLie, 3: CurledSleep (single pouf 1:1), 4: CustomPos Doze (no saucer),
// 5: PeekBottom (flush bottom), 6: PeekSide (flush right), 7: PeekTop (flush top).
func TestHeadlessRenderLiveFixesQAStrip(t *testing.T) {
	const (
		cell   = 224
		boxSz  = 200
		pad    = (cell - boxSz) / 2
		cols   = 8
		rows   = 2
		winW   = cols * cell
		winH   = rows * cell
	)
	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()

	darkPal := theme.DarkPalette()
	lightPal := theme.LightPalette()
	var ops op.Ops
	paint.FillShape(&ops, darkPal.Bg, clip.Rect(image.Rect(0, 0, winW, cell)).Op())
	paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, cell, winW, winH)).Op())

	t0 := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	gtx := layout.Context{
		Ops:         &ops,
		Now:         t0,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(winW, winH)),
	}

	advance := func(c *ShorohController, ts time.Time, frames int) time.Time {
		for range frames {
			ts = ts.Add(16 * time.Millisecond)
			_ = c.Step(ts)
		}
		return ts
	}

	type qaCell struct {
		name      string
		withPouf  bool
		drawFrame bool
		setup     func(c *ShorohController, t0 time.Time) time.Time
	}
	items := []qaCell{
		{"standing_pouf", true, false, func(c *ShorohController, t0 time.Time) time.Time {
			return advance(c, t0, 18)
		}},
		{"pouf_sit", true, false, func(c *ShorohController, t0 time.Time) time.Time {
			c.OnPoufClick(t0)
			return advance(c, t0, 32)
		}},
		{"rest_lie", true, false, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorRestLie, 0.1)
			c.mu.Unlock()
			return advance(c, t0, 32)
		}},
		{"curled_sleep_single_pouf", true, false, func(c *ShorohController, t0 time.Time) time.Time {
			c.TriggerDebugState("curled_sleep", t0.Add(16*time.Millisecond))
			return advance(c, t0.Add(16*time.Millisecond), 36)
		}},
		{"custom_pos_flew_to_pouf_sleep", true, false, func(c *ShorohController, t0 time.Time) time.Time {
			c.ApplySettings(true, true, true, false, FreqOften, 140, 420, true)
			ts := t0
			for range 1220 { // 61s at 50ms -> flies smoothly back to home pouf & curls up asleep!
				ts = ts.Add(50 * time.Millisecond)
				_ = c.Step(ts)
			}
			return ts
		}},
		{"peek_bottom_flush", false, true, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekBottom, 0.1)
			c.mu.Unlock()
			return advance(c, t0, 50)
		}},
		{"peek_side_flush", false, true, func(c *ShorohController, t0 time.Time) time.Time {
			c.SetFaceLeft(false) // MirrorX=false -> peeks left from right edge!
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekSide, 0.1)
			c.mu.Unlock()
			return advance(c, t0, 50)
		}},
		{"peek_top_flush", false, true, func(c *ShorohController, t0 time.Time) time.Time {
			c.mu.Lock()
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekTop, 0.1)
			c.mu.Unlock()
			return advance(c, t0, 50)
		}},
	}

	for row, isLight := range []bool{false, true} {
		frameCol := color.NRGBA{R: 0x38, G: 0x38, B: 0x38, A: 0xFF}
		if isLight {
			frameCol = color.NRGBA{R: 0xC8, G: 0xBE, B: 0xAE, A: 0xFF}
		}
		for col, item := range items {
			bounds := image.Rect(col*cell+pad, row*cell+pad, col*cell+pad+boxSz, row*cell+pad+boxSz)
			if item.drawFrame {
				// Draw 1px window-edge reference border around peek cells to verify flush contact!
				paint.FillShape(&ops, frameCol, clip.Rect(image.Rect(bounds.Min.X-1, bounds.Min.Y-1, bounds.Max.X+1, bounds.Min.Y)).Op())
				paint.FillShape(&ops, frameCol, clip.Rect(image.Rect(bounds.Min.X-1, bounds.Max.Y, bounds.Max.X+1, bounds.Max.Y+1)).Op())
				paint.FillShape(&ops, frameCol, clip.Rect(image.Rect(bounds.Min.X-1, bounds.Min.Y, bounds.Min.X, bounds.Max.Y)).Op())
				paint.FillShape(&ops, frameCol, clip.Rect(image.Rect(bounds.Max.X, bounds.Min.Y, bounds.Max.X+1, bounds.Max.Y)).Op())
			}
			ctrl := NewShorohController()
			ctrl.SetWorkspaceBounds(
				RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
				RectDp{MinX: 500, MinY: 200, MaxX: 500 + boxSz, MaxY: 200 + boxSz},
			)
			_ = ctrl.Step(t0)
			ts := item.setup(ctrl, t0)
			if item.withPouf {
				ctrl.DrawPoufPx(&ops, bounds, isLight)
			}
			_, _ = ctrl.DrawWithOptions(gtx, DrawOptions{
				Size:       unit.Dp(boxSz),
				Now:        ts.Add(16 * time.Millisecond),
				LightTheme: isLight,
				Bounds:     bounds,
			})
		}
	}

	if err := w.Frame(&ops); err != nil {
		t.Fatalf("headless Frame live-fixes QA: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless Screenshot live-fixes QA: %v", err)
	}

	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		if f, err := os.Create(filepath.Join(outDir, "mascot_live_fixes_qa.png")); err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}
