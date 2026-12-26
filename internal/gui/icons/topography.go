package icons

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

const (
	// TopographyViewBoxW and TopographyViewBoxH match design-handoff/ui/topography.svg (444x160).
	TopographyViewBoxW float32 = 444.0
	TopographyViewBoxH float32 = 160.0
)

type contourLine struct {
	foreground bool
	path       compiledPath
}

var rawTopographyLines = []struct {
	fg bool
	d  string
}{
	{true, "M0 160 C133.2 160 71.04 80 208.68 116.8 S333 52.8 444 67.2"},
	{true, "M0 155 C133.2 158 71.04 74 208.68 109.8 S333 51.8 444 61.2"},
	{false, "M0 150 C133.2 156 71.04 68 208.68 102.8 S333 50.8 444 55.2"},
	{false, "M0 145 C133.2 154 71.04 62 208.68 95.8 S333 49.8 444 49.2"},
	{false, "M0 140 C133.2 152 71.04 56 208.68 88.8 S333 48.8 444 43.2"},
	{false, "M0 135 C133.2 150 71.04 50 208.68 81.8 S333 47.8 444 37.2"},
	{false, "M0 130 C133.2 148 71.04 44 208.68 74.8 S333 46.8 444 31.2"},
	{false, "M0 125 C133.2 146 71.04 38 208.68 67.8 S333 45.8 444 25.2"},
	{false, "M0 120 C133.2 144 71.04 32 208.68 60.8 S333 44.8 444 19.2"},
	{false, "M0 115 C133.2 142 71.04 26 208.68 53.8 S333 43.8 444 13.2"},
	{false, "M0 110 C133.2 140 71.04 20 208.68 46.8 S333 42.8 444 7.2"},
	{false, "M0 105 C133.2 138 71.04 14 208.68 39.8 S333 41.8 444 1.2"},
	{false, "M0 100 C133.2 136 71.04 8 208.68 32.8 S333 40.8 444 -4.8"},
	{false, "M0 95 C133.2 134 71.04 2 208.68 25.8 S333 39.8 444 -10.8"},
	{false, "M0 90 C133.2 132 71.04 -4 208.68 18.8 S333 38.8 444 -16.8"},
}

var topographyLines []contourLine

func init() {
	topographyLines = make([]contourLine, len(rawTopographyLines))
	for i, l := range rawTopographyLines {
		topographyLines[i] = contourLine{
			foreground: l.fg,
			path:       mustCompileSVGPath(l.d),
		}
	}
}

// DrawTopography renders the 15 warm contour splines from design-handoff/ui/topography.svg
// (#4D3D2D foreground + #30271F background, 0.85dp stroke) inside size (in pixels).
// If size.X <= 0 or size.Y <= 0, the default 444x160dp box is used.
func DrawTopography(gtx layout.Context, size image.Point) layout.Dimensions {
	return DrawTopographyColors(gtx, size, theme.Contour, theme.ContourDeep)
}

// DrawTopographyForPalette renders the 15 topography contour splines using pal.Contour
// and pal.ContourDeep (#4D3D2D/#30271F in Dark, #CBB796/#E0D3BF in Light "Лён").
func DrawTopographyForPalette(gtx layout.Context, size image.Point, pal theme.Palette) layout.Dimensions {
	if pal.ID == "" {
		pal = theme.DarkPalette()
	}
	return DrawTopographyColors(gtx, size, pal.Contour, pal.ContourDeep)
}

// DrawTopographyPaletteAlpha renders the 15 topography contour splines for pal with
// multiplied alpha in [0, 1].
func DrawTopographyPaletteAlpha(gtx layout.Context, size image.Point, pal theme.Palette, alpha float32) layout.Dimensions {
	if pal.ID == "" {
		pal = theme.DarkPalette()
	}
	if alpha <= 0 {
		if size.X <= 0 || size.Y <= 0 {
			size = image.Pt(gtx.Dp(theme.OverviewTopographyWidth), gtx.Dp(theme.OverviewTopographyHeight))
		}
		return layout.Dimensions{Size: size}
	}
	return DrawTopographyColors(
		gtx,
		size,
		theme.WithAlpha(pal.Contour, alpha),
		theme.WithAlpha(pal.ContourDeep, alpha),
	)
}

// DrawTopographyAlpha renders the Overview topography contour lines with multiplied alpha in [0, 1]
// (useful for fading decorative contour lines on compact viewports before overlap).
func DrawTopographyAlpha(gtx layout.Context, size image.Point, alpha float32) layout.Dimensions {
	return DrawTopographyPaletteAlpha(gtx, size, theme.DarkPalette(), alpha)
}

// DrawTopographyColors renders the 15 topography contour splines into size (in pixels)
// using fgCol for the two leading ridges and bgCol for the 13 receding ridges.
func DrawTopographyColors(gtx layout.Context, size image.Point, fgCol, bgCol color.NRGBA) layout.Dimensions {
	if size.X <= 0 || size.Y <= 0 {
		size = image.Pt(
			max(1, gtx.Dp(theme.OverviewTopographyWidth)),
			max(1, gtx.Dp(theme.OverviewTopographyHeight)),
		)
	}
	if fgCol.A == 0 && bgCol.A == 0 {
		return layout.Dimensions{Size: size}
	}

	sx := float32(size.X) / TopographyViewBoxW
	sy := float32(size.Y) / TopographyViewBoxH
	pxPerDp := gtx.Metric.PxPerDp
	if pxPerDp <= 0 {
		pxPerDp = 1.0
	}
	strokeW := max(0.85, theme.TopographyStrokeDp*pxPerDp)

	// Clip to the target viewport box, matching <svg viewBox="0 0 444 160">.
	defer clip.Rect(image.Rectangle{Max: size}).Push(gtx.Ops).Pop()

	if fgCol.A > 0 {
		var pFg clip.Path
		pFg.Begin(gtx.Ops)
		for _, cl := range topographyLines {
			if cl.foreground {
				cl.path.emit(&pFg, sx, sy)
			}
		}
		paint.FillShape(gtx.Ops, fgCol, clip.Stroke{Path: pFg.End(), Width: strokeW}.Op())
	}

	if bgCol.A > 0 {
		var pBg clip.Path
		pBg.Begin(gtx.Ops)
		for _, cl := range topographyLines {
			if !cl.foreground {
				cl.path.emit(&pBg, sx, sy)
			}
		}
		paint.FillShape(gtx.Ops, bgCol, clip.Stroke{Path: pBg.End(), Width: strokeW}.Op())
	}

	return layout.Dimensions{Size: size}
}
