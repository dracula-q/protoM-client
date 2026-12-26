//go:build novulkan || headless_gpu

package icons

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

func TestHeadlessRenderAll42IconsAndTopography(t *testing.T) {
	const (
		cols  = 7
		rows  = 6
		cellW = 64
		cellH = 56
		topoH = 360
		winW  = cols * cellW // 448
		winH  = rows*cellH + topoH
	)

	w, err := headless.NewWindow(winW, winH)
	if err != nil {
		t.Skipf("headless GPU unavailable: %v", err)
	}
	defer w.Release()

	lightPal := theme.LightPalette()
	var ops op.Ops
	paint.FillShape(&ops, theme.Bg, clip.Rect(image.Rect(0, 0, winW, rows*cellH+180)).Op())
	paint.FillShape(&ops, lightPal.Bg, clip.Rect(image.Rect(0, rows*cellH+180, winW, winH)).Op())

	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(winW, winH)),
	}

	ids := All()
	for i, id := range ids {
		cx := (i % cols) * cellW
		cy := (i / cols) * cellH
		st := op.Offset(image.Pt(cx+20, cy+16)).Push(&ops)
		Draw(gtx, id, 24, theme.Accent)
		st.Pop()
	}

	stTopo := op.Offset(image.Pt(2, rows*cellH+10)).Push(&ops)
	DrawTopography(gtx, image.Pt(444, 160))
	stTopo.Pop()

	stTopoLight := op.Offset(image.Pt(2, rows*cellH+190)).Push(&ops)
	DrawTopographyColors(gtx, image.Pt(444, 160), lightPal.Contour, lightPal.ContourDeep)
	stTopoLight.Pop()

	if err := w.Frame(&ops); err != nil {
		t.Fatalf("headless Frame: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless Screenshot: %v", err)
	}

	// Assert every single one of the 42 icon cells rendered bright cream pixels.
	for i, id := range ids {
		cx := (i % cols) * cellW
		cy := (i / cols) * cellH
		lit := 0
		for y := cy + 8; y < cy+cellH-8; y++ {
			for x := cx + 12; x < cx+cellW-12; x++ {
				px := img.RGBAAt(x, y)
				if px.R > 40 || px.G > 40 || px.B > 40 {
					lit++
				}
			}
		}
		if lit < 6 {
			t.Errorf("icon %q rendered too few lit pixels (%d) in cell (%d,%d)", id, lit, cx, cy)
		}
	}

	// Assert dark topography rendered warm contour pixels in middle band.
	topoLit := 0
	for y := rows*cellH + 10; y < rows*cellH+170; y++ {
		for x := 2; x < 446; x++ {
			px := img.RGBAAt(x, y)
			if px.R > 20 {
				topoLit++
			}
		}
	}
	if topoLit < 500 {
		t.Errorf("dark topography rendered too few contour pixels: %d", topoLit)
	}

	// Assert light topography rendered darker linen contour pixels against #F8F5ED background.
	topoLightCount := 0
	for y := rows*cellH + 190; y < winH-10; y++ {
		for x := 2; x < 446; x++ {
			px := img.RGBAAt(x, y)
			if px.R < 0xF0 && px.B < 0xE5 {
				topoLightCount++
			}
		}
	}
	if topoLightCount < 500 {
		t.Errorf("light topography rendered too few contour pixels: %d", topoLightCount)
	}

	if outDir := os.Getenv("PROTOM_ASSET_PREVIEW_DIR"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		f, err := os.Create(filepath.Join(outDir, "icons_topography_preview.png"))
		if err == nil {
			_ = png.Encode(f, img)
			_ = f.Close()
		}
	}
}
