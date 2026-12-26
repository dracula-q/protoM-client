//go:build novulkan || headless_gpu

package gui

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// TestUpdateNoticeHeadlessScreenshot renders the non-modal top update notice in
// both themes/languages and at desktop + compact sizes. Set
// PROTOM_NOTICE_SCREENSHOT_DIR to keep the PNGs (otherwise it skips).
func TestUpdateNoticeHeadlessScreenshot(t *testing.T) {
	outDir := os.Getenv("PROTOM_NOTICE_SCREENSHOT_DIR")
	if outDir == "" {
		t.Skip("PROTOM_NOTICE_SCREENSHOT_DIR not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir screenshots: %v", err)
	}
	type shot struct {
		name    string
		lang    string
		themeID string
		w, h    int
	}
	var shots []shot
	for _, th := range []string{theme.ThemeDark, theme.ThemeLight} {
		for _, lang := range []string{LangSettingRU, LangSettingEN} {
			shots = append(shots,
				shot{fmt.Sprintf("update_notice_%s_1440x900_%s.png", th, lang), lang, th, 1440, 900},
				shot{fmt.Sprintf("update_notice_%s_440x680_%s.png", th, lang), lang, th, 440, 680},
			)
		}
	}
	for _, sc := range shots {
		ui, err := buildRedesignDemoUIWithTheme(sc.lang, sc.themeID, true)
		if err != nil {
			t.Fatalf("build scene: %v", err)
		}
		mb := ui.backend.(*mockBackend)
		mb.mu.Lock()
		rel := *sampleRelease()
		rel.Version = "v1.2.0"
		rel.ChecksumsURL = "https://example.invalid/SHA256SUMS"
		mb.latest = &rel
		mb.mu.Unlock()
		ui.SetReducedMotion(false)
		var router input.Router
		frame := func(now time.Time) *op.Ops {
			var ops op.Ops
			gtx := layout.Context{
				Ops: &ops, Source: router.Source(), Now: now,
				Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(sc.w, sc.h)),
			}
			ui.Layout(gtx)
			router.Frame(&ops)
			return &ops
		}
		_ = frame(testNow) // trigger entering notice
		ops := frame(testNow.Add(400 * time.Millisecond))
		if ui.updateNotice.phase != updateNoticeVisible || ui.updateNotice.cardRect.Empty() {
			t.Fatalf("%s: notice not fully visible: phase=%v rect=%v", sc.name, ui.updateNotice.phase, ui.updateNotice.cardRect)
		}
		hw, err := headless.NewWindow(sc.w, sc.h)
		if err != nil {
			t.Fatalf("headless window: %v", err)
		}
		if err := hw.Frame(ops); err != nil {
			hw.Release()
			t.Fatalf("headless frame: %v", err)
		}
		img := image.NewRGBA(image.Rect(0, 0, sc.w, sc.h))
		if err := hw.Screenshot(img); err != nil {
			hw.Release()
			t.Fatalf("headless screenshot: %v", err)
		}
		hw.Release()
		pal := theme.PaletteFor(sc.themeID)
		if got := countColor(img, ui.updateNotice.cardRect, pal.Panel); got < 200 {
			t.Fatalf("%s: notice card panel pixels missing (%d)", sc.name, got)
		}
		f, err := os.Create(filepath.Join(outDir, sc.name))
		if err != nil {
			t.Fatalf("create png: %v", err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode png: %v", err)
		}
		_ = f.Close()
		t.Logf("Screenshot: %s rect=%v", filepath.Join(outDir, sc.name), ui.updateNotice.cardRect)
	}
}
