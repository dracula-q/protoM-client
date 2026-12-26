package icons

import (
	"encoding/xml"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

func TestAll42IconsRegisteredAndCompiled(t *testing.T) {
	ids := All()
	if len(ids) != 42 {
		t.Fatalf("len(All()) = %d, want 42", len(ids))
	}

	seen := make(map[ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate icon ID %q", id)
		}
		seen[id] = true
		if !Has(id) {
			t.Errorf("Has(%q) = false", id)
		}
		if PathData(id) == "" {
			t.Errorf("PathData(%q) is empty", id)
		}
		sp := registry[id]
		if len(sp.precompile.segs) == 0 {
			t.Errorf("icon %q compiled to 0 path segments", id)
		}
		wantStroke := float32(1.75)
		if id == Grip || id == More {
			wantStroke = 3.4
		}
		if got := StrokeWidthDp(id); got != wantStroke {
			t.Errorf("StrokeWidthDp(%q) = %v, want %v", id, got, wantStroke)
		}
	}

	if Has(ID("nonexistent")) {
		t.Errorf("Has(nonexistent) = true, want false")
	}
}

func TestClosedCircleArcEndpointSnapping(t *testing.T) {
	// Closed dual-arc circles must snap their final cubic endpoint to exact start
	// so Gio's stroker joins them seamlessly.
	for _, id := range []ID{Info, Search} {
		segs := registry[id].precompile.segs
		if len(segs) < 5 || segs[0].kind != segMoveTo {
			t.Fatalf("unexpected segments for %s: %d", id, len(segs))
		}
		start := segs[0].p1
		foundClosedLoop := false
		for _, seg := range segs[1:] {
			if seg.kind == segCubeTo && seg.p3 == start {
				foundClosedLoop = true
				break
			}
		}
		if !foundClosedLoop {
			t.Errorf("icon %s circle arc did not snap exact closing endpoint to %v", id, start)
		}
	}
}

func TestSVGPathParserEdgeCases(t *testing.T) {
	// Relative commands, smooth cubic S/s, smooth quad T/t, scientific notation.
	cp, err := compileSVGPath("M1 2 l3 4 h5 v-2 q2 2 4 0 t4 0 c1 2 3 4 5 0 s2 -2 4 0 z")
	if err != nil {
		t.Fatalf("compileSVGPath valid complex path failed: %v", err)
	}
	if len(cp.segs) == 0 || cp.segs[len(cp.segs)-1].kind != segClose {
		t.Fatalf("expected closed compiled path, got %+v", cp.segs)
	}

	if _, err := compileSVGPath("12 34"); err == nil {
		t.Errorf("expected error for path without leading command")
	}
	if _, err := compileSVGPath("M12"); err == nil {
		t.Errorf("expected error for truncated M command")
	}
	if _, err := compileSVGPath("M0 0 A5 5 0 2 0 10 10"); err == nil {
		t.Errorf("expected error for invalid arc flag '2'")
	}
}

func TestDrawIconsAndTopographyAcrossScales(t *testing.T) {
	scales := []float32{1.0, 1.5, 2.0}
	for _, pxPerDp := range scales {
		for _, id := range All() {
			var ops op.Ops
			gtx := layout.Context{
				Ops: &ops,
				Metric: unit.Metric{
					PxPerDp: pxPerDp,
					PxPerSp: pxPerDp,
				},
				Constraints: layout.Exact(image.Pt(100, 100)),
			}
			dims := Draw(gtx, id, 20, theme.Accent)
			wantPx := gtx.Dp(20)
			if dims.Size != image.Pt(wantPx, wantPx) {
				t.Fatalf("Draw(%s) @ %vx = %v, want %dx%d", id, pxPerDp, dims.Size, wantPx, wantPx)
			}
		}

		// Topography drawing
		var topoOps op.Ops
		gtx := layout.Context{
			Ops:         &topoOps,
			Metric:      unit.Metric{PxPerDp: pxPerDp, PxPerSp: pxPerDp},
			Constraints: layout.Exact(image.Pt(600, 300)),
		}
		target := image.Pt(int(444*pxPerDp), int(160*pxPerDp))
		tdims := DrawTopography(gtx, target)
		if tdims.Size != target {
			t.Fatalf("DrawTopography size = %v, want %v", tdims.Size, target)
		}
		ldims := DrawTopographyForPalette(gtx, target, theme.LightPalette())
		if ldims.Size != target {
			t.Fatalf("DrawTopographyForPalette(light) size = %v, want %v", ldims.Size, target)
		}
		adims := DrawTopographyAlpha(gtx, image.Point{}, 0.5)
		if adims.Size.X <= 0 || adims.Size.Y <= 0 {
			t.Fatalf("DrawTopographyAlpha default size invalid: %v", adims.Size)
		}
		ladims := DrawTopographyPaletteAlpha(gtx, image.Point{}, theme.LightPalette(), 0.65)
		if ladims.Size.X <= 0 || ladims.Size.Y <= 0 {
			t.Fatalf("DrawTopographyPaletteAlpha default size invalid: %v", ladims.Size)
		}
	}

	// Named helpers & zero-alpha / unknown-ID safety
	var ops op.Ops
	gtx := layout.Context{
		Ops:    &ops,
		Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
	}
	namedHelpers := []func(layout.Context, unit.Dp, color.NRGBA) layout.Dimensions{
		DrawAdd, DrawApps, DrawBack, DrawChart, DrawCheck, DrawClose,
		DrawConnections, DrawCopy, DrawDelete, DrawDiagnostics, DrawDown, DrawEdit,
		DrawExpand, DrawFilter, DrawFolder, DrawGrip, DrawImport, DrawInfo,
		DrawLink, DrawLock, DrawLogs, DrawMaximize, DrawMenu, DrawMinimize,
		DrawMore, DrawOverview, DrawPin, DrawPower, DrawProfiles, DrawRefresh,
		DrawRestore, DrawRight, DrawRoutes, DrawRx, DrawSearch, DrawServers,
		DrawSettings, DrawSplit, DrawStar, DrawSubscriptions, DrawTx, DrawWarning,
	}
	if len(namedHelpers) != 42 {
		t.Fatalf("named helpers count = %d, want 42", len(namedHelpers))
	}
	for _, fn := range namedHelpers {
		d := fn(gtx, 24, theme.Text)
		if d.Size != image.Pt(24, 24) {
			t.Fatalf("named helper size = %v, want 24x24", d.Size)
		}
	}
	if d := Draw(gtx, Overview, 0, color.NRGBA{}); d.Size != image.Pt(20, 20) {
		t.Fatalf("zero-alpha default size = %v, want 20x20", d.Size)
	}
	if d := Layout(Power, 18, theme.InkOnAccent)(gtx); d.Size != image.Pt(18, 18) {
		t.Fatalf("Layout widget size = %v, want 18x18", d.Size)
	}
}

func TestAndroidVectorDrawablesExistAndValidXML(t *testing.T) {
	resDir := filepath.Join("..", "..", "..", "android", "app", "src", "main", "res", "drawable")
	type vecXML struct {
		XMLName        xml.Name `xml:"vector"`
		Width          string   `xml:"http://schemas.android.com/apk/res/android width,attr"`
		Height         string   `xml:"http://schemas.android.com/apk/res/android height,attr"`
		ViewportWidth  string   `xml:"http://schemas.android.com/apk/res/android viewportWidth,attr"`
		ViewportHeight string   `xml:"http://schemas.android.com/apk/res/android viewportHeight,attr"`
		Paths          []struct {
			PathData    string `xml:"http://schemas.android.com/apk/res/android pathData,attr"`
			StrokeColor string `xml:"http://schemas.android.com/apk/res/android strokeColor,attr"`
			StrokeWidth string `xml:"http://schemas.android.com/apk/res/android strokeWidth,attr"`
		} `xml:"path"`
	}

	for _, id := range All() {
		p := filepath.Join(resDir, "ic_pm_"+string(id)+".xml")
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("missing Android vector drawable %s: %v", p, err)
		}
		var v vecXML
		if err := xml.Unmarshal(raw, &v); err != nil {
			t.Fatalf("invalid XML in %s: %v", p, err)
		}
		if len(v.Paths) == 0 || v.Paths[0].PathData == "" {
			t.Fatalf("empty <path> in %s", p)
		}
	}

	for _, tc := range []struct {
		file      string
		fgHex     string
		bgHex     string
	}{
		{"bg_pm_topography.xml", "#4D3D2D", "#30271F"},
		{"bg_pm_topography_light.xml", "#CBB796", "#E0D3BF"},
	} {
		topoPath := filepath.Join(resDir, tc.file)
		rawTopo, err := os.ReadFile(topoPath)
		if err != nil {
			t.Fatalf("missing Android topography drawable %s: %v", topoPath, err)
		}
		var vt vecXML
		if err := xml.Unmarshal(rawTopo, &vt); err != nil {
			t.Fatalf("invalid XML in %s: %v", topoPath, err)
		}
		if vt.Width != "444dp" || vt.Height != "160dp" || vt.ViewportWidth != "444" || vt.ViewportHeight != "160" {
			t.Fatalf("%s dimensions = (%s x %s, vp %s x %s), want 444dp x 160dp",
				tc.file, vt.Width, vt.Height, vt.ViewportWidth, vt.ViewportHeight)
		}
		if len(vt.Paths) != 15 {
			t.Fatalf("%s paths = %d, want 15", tc.file, len(vt.Paths))
		}
		for i, pth := range vt.Paths {
			wantCol := tc.bgHex
			if i < 2 {
				wantCol = tc.fgHex
			}
			if pth.StrokeColor != wantCol || pth.StrokeWidth != "0.85" || pth.PathData == "" {
				t.Errorf("%s path[%d] = (col=%q, w=%q), want (%q, 0.85)",
					tc.file, i, pth.StrokeColor, pth.StrokeWidth, wantCol)
			}
		}
	}
}
