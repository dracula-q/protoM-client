package gui

import (
	"image"
	"image/color"
	"time"

	"gioui.org/f32"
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
	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// DotKind enumerates semantic indicator shapes + colors (§1.4, §4.4, §5.2).
type DotKind uint8

const (
	DotUnknown  DotKind = iota // hollow 1dp ring in status.unknown
	DotInactive                // hollow 1dp ring in text.disabled (inactive profile row)
	DotOK                      // filled cream (#EAE3D2)
	DotOKDim                   // filled cream at 40% (starting / stopping state line)
	DotWarning                 // filled ochre (#C29A55)
	DotDanger                  // filled brick (#C4664F)
)

func recordColorMaterial(ops *op.Ops, col color.NRGBA) op.CallOp {
	m := op.Record(ops)
	paint.ColorOp{Color: col}.Add(ops)
	return m.Stop()
}

func layoutStyledText(
	gtx layout.Context,
	shaper *text.Shaper,
	st theme.TextStyle,
	col color.NRGBA,
	align text.Alignment,
	maxLines int,
	str string,
) layout.Dimensions {
	str = st.ApplyCase(str)
	mat := recordColorMaterial(gtx.Ops, col)
	lbl := widget.Label{
		Alignment:       align,
		MaxLines:        maxLines,
		Truncator:       "…",
		LineHeight:      st.LineHeight,
		LineHeightScale: 1.0,
	}
	return lbl.Layout(gtx, shaper, st.Font, st.Size, str, mat)
}

// measureWrappedTextHeight measures the full wrapped height of str at width
// without drawing anything. It is used to reserve enough vertical space so
// hints and notes are never clipped on narrow layouts.
func measureWrappedTextHeight(gtx layout.Context, shaper *text.Shaper, st theme.TextStyle, width int, str string) int {
	if str == "" {
		return 0
	}
	m := op.Record(gtx.Ops)
	ng := gtx
	ng.Constraints = layout.Constraints{Max: image.Pt(max(20, width), 1<<20)}
	d := layoutStyledText(ng, shaper, st, st.Color, text.Start, 0, str)
	_ = m.Stop()
	return d.Size.Y
}

func measureStyledText(
	gtx layout.Context,
	shaper *text.Shaper,
	st theme.TextStyle,
	maxLines int,
	str string,
) layout.Dimensions {
	m := op.Record(gtx.Ops)
	ngtx := gtx
	ngtx.Constraints.Min = image.Point{}
	dims := layoutStyledText(ngtx, shaper, st, st.Color, text.Start, maxLines, str)
	_ = m.Stop() // discard draw calls
	return dims
}

func fillRect(ops *op.Ops, r image.Rectangle, col color.NRGBA) {
	if r.Empty() || col.A == 0 {
		return
	}
	paint.FillShape(ops, col, clip.Rect(r).Op())
}

func fillRRect(ops *op.Ops, r image.Rectangle, radiusPx int, col color.NRGBA) {
	if r.Empty() || col.A == 0 {
		return
	}
	if radiusPx <= 0 {
		fillRect(ops, r, col)
		return
	}
	paint.FillShape(ops, col, clip.UniformRRect(r, radiusPx).Op(ops))
}

// drawBorderedRRect renders a razor-sharp 1dp hairline rounded rectangle by
// filling the outer shape with borderCol and an inset shape with fillCol (§7.1).
func drawBorderedRRect(ops *op.Ops, r image.Rectangle, radiusPx, hairlinePx int, borderCol, fillCol color.NRGBA) {
	if r.Empty() {
		return
	}
	if hairlinePx <= 0 {
		fillRRect(ops, r, radiusPx, fillCol)
		return
	}
	fillRRect(ops, r, radiusPx, borderCol)
	inner := r.Inset(hairlinePx)
	if !inner.Empty() {
		fillRRect(ops, inner, max(0, radiusPx-hairlinePx), fillCol)
	}
}

// drawSheetSurface draws a bottom sheet surface with rounded top corners (12dp)
// and a 1dp line.default top edge (§5.4).
func drawSheetSurface(ops *op.Ops, r image.Rectangle, topRadiusPx, hairlinePx int) {
	if r.Empty() {
		return
	}
	outer := clip.RRect{Rect: r, NW: topRadiusPx, NE: topRadiusPx}
	paint.FillShape(ops, theme.LineDefault, outer.Op(ops))
	innerRect := image.Rect(r.Min.X, r.Min.Y+hairlinePx, r.Max.X, r.Max.Y)
	if !innerRect.Empty() {
		inR := max(0, topRadiusPx-hairlinePx)
		inner := clip.RRect{Rect: innerRect, NW: inR, NE: inR}
		paint.FillShape(ops, theme.SurfaceS1, inner.Op(ops))
	}
}

// drawFocusRing renders the 1dp accent.base keyboard-focus ring offset 2dp
// outside rect (§3).
func drawFocusRing(gtx layout.Context, r image.Rectangle, controlRadius unit.Dp, bgBehind color.NRGBA) {
	off := gtx.Dp(theme.FocusRingOffset)
	ring := gtx.Dp(theme.FocusRingWidth)
	outer := r.Inset(-off - ring)
	outerR := gtx.Dp(controlRadius) + off + ring
	fillRRect(gtx.Ops, outer, outerR, theme.AccentBase)
	cutout := r.Inset(-off)
	fillRRect(gtx.Ops, cutout, max(0, outerR-ring), bgBehind)
}

// drawStatusDot draws a filled circle for known states or a 1dp hollow ring for
// unknown/inactive states (§1.4, §4.4).
func drawStatusDot(gtx layout.Context, diameter unit.Dp, kind DotKind, bgBehind color.NRGBA) layout.Dimensions {
	d := max(2, gtx.Dp(diameter))
	box := image.Rect(0, 0, d, d)
	ring := max(1, gtx.Dp(theme.StatusRingWidth))

	switch kind {
	case DotOK:
		paint.FillShape(gtx.Ops, theme.StatusOK, clip.Ellipse(box).Op(gtx.Ops))
	case DotOKDim:
		paint.FillShape(gtx.Ops, theme.WithAlpha(theme.StatusOK, 0.40), clip.Ellipse(box).Op(gtx.Ops))
	case DotWarning:
		paint.FillShape(gtx.Ops, theme.StatusWarning, clip.Ellipse(box).Op(gtx.Ops))
	case DotDanger:
		paint.FillShape(gtx.Ops, theme.StatusDanger, clip.Ellipse(box).Op(gtx.Ops))
	case DotInactive:
		paint.FillShape(gtx.Ops, theme.TextDisabled, clip.Ellipse(box).Op(gtx.Ops))
		inner := box.Inset(ring)
		if !inner.Empty() {
			paint.FillShape(gtx.Ops, bgBehind, clip.Ellipse(inner).Op(gtx.Ops))
		}
	case DotUnknown:
		fallthrough
	default:
		paint.FillShape(gtx.Ops, theme.StatusUnknown, clip.Ellipse(box).Op(gtx.Ops))
		inner := box.Inset(ring)
		if !inner.Empty() {
			paint.FillShape(gtx.Ops, bgBehind, clip.Ellipse(inner).Op(gtx.Ops))
		}
	}
	return layout.Dimensions{Size: image.Pt(d, d)}
}

// Allowed 12dp 1.5dp-stroke glyphs (§0, design-tokens.json size.icon).

func strokeSegmentPath(ops *op.Ops, widthPx float32, col color.NRGBA, build func(p *clip.Path)) {
	var p clip.Path
	p.Begin(ops)
	build(&p)
	spec := p.End()
	paint.FillShape(ops, col, clip.Stroke{Path: spec, Width: widthPx}.Op())
}

func drawChevronDown(gtx layout.Context, col color.NRGBA) layout.Dimensions {
	sz := float32(max(8, gtx.Dp(theme.IconSize)))
	strokeW := max(1.0, float32(gtx.Metric.PxPerDp)*theme.IconStrokeWidthDp)
	s := sz / 12.0
	strokeSegmentPath(gtx.Ops, strokeW, col, func(p *clip.Path) {
		p.MoveTo(f32.Pt(2.2*s, 4.4*s))
		p.LineTo(f32.Pt(6.0*s, 8.2*s))
		p.LineTo(f32.Pt(9.8*s, 4.4*s))
	})
	px := int(sz)
	return layout.Dimensions{Size: image.Pt(px, px)}
}

func drawCloseGlyph(gtx layout.Context, col color.NRGBA) layout.Dimensions {
	sz := float32(max(8, gtx.Dp(theme.IconSize)))
	strokeW := max(1.0, float32(gtx.Metric.PxPerDp)*theme.IconStrokeWidthDp)
	s := sz / 12.0
	strokeSegmentPath(gtx.Ops, strokeW, col, func(p *clip.Path) {
		p.MoveTo(f32.Pt(2.5*s, 2.5*s))
		p.LineTo(f32.Pt(9.5*s, 9.5*s))
		p.MoveTo(f32.Pt(9.5*s, 2.5*s))
		p.LineTo(f32.Pt(2.5*s, 9.5*s))
	})
	px := int(sz)
	return layout.Dimensions{Size: image.Pt(px, px)}
}

func drawOverflowDots(gtx layout.Context, col color.NRGBA) layout.Dimensions {
	px := max(8, gtx.Dp(theme.IconSize))
	dotD := max(2, int(float32(px)*0.16+0.5))
	cy := px / 2
	xs := [3]int{px / 5, px / 2, px - px/5}
	for _, cx := range xs {
		r := image.Rect(cx-dotD/2, cy-dotD/2, cx-dotD/2+dotD, cy-dotD/2+dotD)
		paint.FillShape(gtx.Ops, col, clip.Ellipse(r).Op(gtx.Ops))
	}
	return layout.Dimensions{Size: image.Pt(px, px)}
}

func drawCheckGlyph(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	sz := float32(max(8, gtx.Dp(size)))
	strokeW := max(1.0, float32(gtx.Metric.PxPerDp)*theme.CheckboxStrokeDp)
	s := sz / 12.0
	strokeSegmentPath(gtx.Ops, strokeW, col, func(p *clip.Path) {
		p.MoveTo(f32.Pt(2.4*s, 6.2*s))
		p.LineTo(f32.Pt(5.0*s, 8.8*s))
		p.LineTo(f32.Pt(9.7*s, 3.5*s))
	})
	px := int(sz)
	return layout.Dimensions{Size: image.Pt(px, px)}
}

func drawReturnGlyph(gtx layout.Context, col color.NRGBA) layout.Dimensions {
	sz := float32(max(8, gtx.Dp(theme.IconSize)))
	strokeW := max(1.0, float32(gtx.Metric.PxPerDp)*theme.IconStrokeWidthDp)
	s := sz / 12.0
	strokeSegmentPath(gtx.Ops, strokeW, col, func(p *clip.Path) {
		p.MoveTo(f32.Pt(9.6*s, 2.8*s))
		p.LineTo(f32.Pt(9.6*s, 7.6*s))
		p.LineTo(f32.Pt(2.6*s, 7.6*s))
		p.MoveTo(f32.Pt(5.0*s, 5.2*s))
		p.LineTo(f32.Pt(2.6*s, 7.6*s))
		p.LineTo(f32.Pt(5.0*s, 10.0*s))
	})
	px := int(sz)
	return layout.Dimensions{Size: image.Pt(px, px)}
}

func setPointerCursor(gtx layout.Context) {
	defer clip.Rect(image.Rectangle{Max: gtx.Constraints.Min}).Push(gtx.Ops).Pop()
	pointer.CursorPointer.Add(gtx.Ops)
}

// connectKeySpec configures the 64dp latching hero Connect key (§4.1).
type connectKeySpec struct {
	State         core.State
	HasProfile    bool
	ModeAvailable bool
	ReducedMotion bool
	SweepStarted  time.Time
	Labels        connectKeyLabels
}

// connectKeyLabels holds the localized Connect key labels.
type connectKeyLabels struct {
	Import, Cancel, Disconnect, Disconnecting, Connect string
}

func (l connectKeyLabels) withDefaults() connectKeyLabels {
	if l.Import == "" {
		l.Import = "Import profile"
	}
	if l.Cancel == "" {
		l.Cancel = "Cancel"
	}
	if l.Disconnect == "" {
		l.Disconnect = "Disconnect"
	}
	if l.Disconnecting == "" {
		l.Disconnecting = "Disconnecting…"
	}
	if l.Connect == "" {
		l.Connect = "Connect"
	}
	return l
}

func drawConnectKey(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	spec connectKeySpec,
) (dims layout.Dimensions, animating bool) {
	w := gtx.Constraints.Max.X
	h := gtx.Dp(theme.ConnectKeyHeight)
	r := gtx.Dp(theme.ConnectKeyRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	box := image.Rect(0, 0, w, h)

	interactive := true
	lbls := spec.Labels.withDefaults()
	var label string
	switch {
	case !spec.HasProfile:
		label = lbls.Import
	case spec.State == core.StateStarting:
		label = lbls.Cancel
	case spec.State == core.StateRunning:
		label = lbls.Disconnect
	case spec.State == core.StateStopping:
		label = lbls.Disconnecting
		interactive = false
	default: // idle or failed
		label = lbls.Connect
		if !spec.ModeAvailable {
			interactive = false
		}
	}

	renderBody := func(gtx layout.Context) layout.Dimensions {
		hovered := interactive && btn.Hovered()
		pressed := interactive && btn.Pressed()
		yOff := 0
		if pressed {
			yOff = gtx.Dp(theme.ConnectKeyPressY)
		}

		switch {
		case !interactive && spec.State != core.StateStopping:
			// Disabled key (§4.1): fill surface.s2, border line.subtle, label disabled.
			drawBorderedRRect(gtx.Ops, box, r, hairline, theme.LineSubtle, theme.SurfaceS2)
			drawCenteredButtonLabel(gtx, shaper, box, 0, label, theme.TextDisabled)

		case !spec.HasProfile || spec.State == core.StateIdle || spec.State == core.StateFailed:
			// Raised warm cream key-cap (§4.1).
			fill := theme.AccentBase
			if pressed {
				fill = theme.AccentPressed
			} else if hovered {
				fill = theme.AccentHover
			}
			fillRRect(gtx.Ops, box, r, fill)
			if !pressed {
				st := clip.UniformRRect(box, r).Push(gtx.Ops)
				fillRect(gtx.Ops, image.Rect(0, 0, w, hairline), theme.AccentHighlight)
				fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), theme.AccentEdge)
				st.Pop()
			}
			drawCenteredButtonLabel(gtx, shaper, box, yOff, label, theme.TextOnAccent)

			// Desktop ↵ return keycap hint 20dp from right at 55% opacity (§4.1).
			iconPx := gtx.Dp(theme.IconSize)
			rightInset := gtx.Dp(theme.ConnectKeyLEDInset)
			gx := w - rightInset - iconPx
			gy := (h-iconPx)/2 + yOff
			off := op.Offset(image.Pt(gx, gy)).Push(gtx.Ops)
			drawReturnGlyph(gtx, theme.WithAlpha(theme.TextOnAccent, theme.OpacityKeyHintGlyph))
			off.Pop()

		case spec.State == core.StateStarting:
			// Engaged pushed-in dark key with 2dp animated cream progress sweep (§4.1).
			border := theme.LineStrong
			fill := theme.SurfaceS2
			if pressed {
				fill = theme.SurfaceS4
			} else if hovered {
				border = theme.LineHover
			}
			drawBorderedRRect(gtx.Ops, box, r, hairline, border, fill)
			inner := box.Inset(hairline)
			inR := max(0, r-hairline)
			st := clip.UniformRRect(inner, inR).Push(gtx.Ops)
			fillRect(gtx.Ops, image.Rect(inner.Min.X, inner.Min.Y, inner.Max.X, inner.Min.Y+hairline), theme.BgSunken)

			progH := max(1, gtx.Dp(theme.ProgressHeight))
			segW := max(16, (inner.Dx()*30)/100)
			var segX int
			if spec.ReducedMotion {
				segX = inner.Min.X
			} else {
				animating = true
				elapsed := gtx.Now.Sub(spec.SweepStarted)
				if elapsed < 0 {
					elapsed = 0
				}
				phase := float64(elapsed%theme.DurationProgressSweep) / float64(theme.DurationProgressSweep)
				travel := inner.Dx() + segW
				segX = inner.Min.X - segW + int(phase*float64(travel))
			}
			fillRect(gtx.Ops, image.Rect(segX, inner.Max.Y-progH, segX+segW, inner.Max.Y), theme.AccentBase)
			st.Pop()

			drawCenteredButtonLabel(gtx, shaper, box, yOff, label, theme.TextSecondary)

		case spec.State == core.StateRunning, spec.State == core.StateStopping:
			// Engaged pushed-in dark key with 6x6dp cream LED square 20dp from left (§4.1).
			border := theme.LineStrong
			fill := theme.SurfaceS2
			if interactive {
				if pressed {
					fill = theme.SurfaceS4
				} else if hovered {
					border = theme.LineHover
				}
			}
			drawBorderedRRect(gtx.Ops, box, r, hairline, border, fill)
			inner := box.Inset(hairline)
			inR := max(0, r-hairline)
			st := clip.UniformRRect(inner, inR).Push(gtx.Ops)
			fillRect(gtx.Ops, image.Rect(inner.Min.X, inner.Min.Y, inner.Max.X, inner.Min.Y+hairline), theme.BgSunken)
			st.Pop()

			ledSz := max(4, gtx.Dp(theme.ConnectKeyLEDSize))
			ledR := max(1, gtx.Dp(theme.RadiusXS))
			ledX := gtx.Dp(theme.ConnectKeyLEDInset)
			ledY := (h-ledSz)/2 + yOff
			ledCol := theme.AccentBase
			lblCol := theme.TextPrimary
			if spec.State == core.StateStopping {
				ledCol = theme.WithAlpha(theme.AccentBase, theme.OpacityLEDStopping)
				lblCol = theme.TextTertiary
			}
			fillRRect(gtx.Ops, image.Rect(ledX, ledY, ledX+ledSz, ledY+ledSz), ledR, ledCol)
			drawCenteredButtonLabel(gtx, shaper, box, yOff, label, lblCol)
		}

		if interactive {
			ngtx := gtx
			ngtx.Constraints.Min = box.Size()
			setPointerCursor(ngtx)
		}
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}

	if !interactive {
		return renderBody(gtx), animating
	}
	return btn.Layout(gtx, renderBody), animating
}

func drawCenteredButtonLabel(
	gtx layout.Context,
	shaper *text.Shaper,
	box image.Rectangle,
	yOffset int,
	label string,
	col color.NRGBA,
) {
	st := theme.StyleButtonPrimary
	measured := measureStyledText(gtx, shaper, st, 1, label)
	x := (box.Dx() - measured.Size.X) / 2
	y := (box.Dy()-measured.Size.Y)/2 + yOffset
	off := op.Offset(image.Pt(max(0, x), max(0, y))).Push(gtx.Ops)
	ngtx := gtx
	ngtx.Constraints = layout.Exact(measured.Size.Add(image.Pt(4, 2)))
	layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
	off.Pop()
}

// Secondary button kinds (§4.3).

func drawSmallPrimaryButton(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	label string,
	enabled bool,
) layout.Dimensions {
	st := theme.StyleLabel
	m := measureStyledText(gtx, shaper, st, 1, label)
	padH := gtx.Dp(theme.ButtonSmallPadH)
	h := gtx.Dp(theme.ButtonSmallHeight)
	w := m.Size.X + 2*padH
	r := gtx.Dp(theme.ButtonSmallRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	box := image.Rect(0, 0, w, h)

	draw := func(gtx layout.Context) layout.Dimensions {
		pressed := enabled && btn.Pressed()
		hovered := enabled && btn.Hovered()
		yOff := 0
		if !enabled {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS2)
		} else {
			fill := theme.AccentBase
			if pressed {
				fill = theme.AccentPressed
				yOff = gtx.Dp(theme.ConnectKeyPressY)
			} else if hovered {
				fill = theme.AccentHover
			}
			fillRRect(gtx.Ops, box, r, fill)
			if !pressed {
				cs := clip.UniformRRect(box, r).Push(gtx.Ops)
				fillRect(gtx.Ops, image.Rect(0, 0, w, hairline), theme.AccentHighlight)
				fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), theme.AccentEdge)
				cs.Pop()
			}
		}
		col := theme.TextOnAccent
		if !enabled {
			col = theme.TextDisabled
		}
		off := op.Offset(image.Pt(padH, (h-m.Size.Y)/2+yOff)).Push(gtx.Ops)
		ngtx := gtx
		ngtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
		off.Pop()

		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}

	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

func drawOutlineButton(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	label string,
	enabled bool,
) layout.Dimensions {
	st := theme.StyleLabel
	m := measureStyledText(gtx, shaper, st, 1, label)
	padH := gtx.Dp(theme.ButtonOutlinePadH)
	h := gtx.Dp(theme.ButtonOutlineHeight)
	w := m.Size.X + 2*padH
	r := gtx.Dp(theme.ButtonOutlineRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	box := image.Rect(0, 0, w, h)

	draw := func(gtx layout.Context) layout.Dimensions {
		border := theme.LineStrong
		fill := theme.BgBase
		col := theme.TextPrimary
		if !enabled {
			border = theme.LineSubtle
			col = theme.TextDisabled
		} else if btn.Pressed() {
			fill = theme.SurfaceS3
		} else if btn.Hovered() {
			border = theme.LineHover
		}
		drawBorderedRRect(gtx.Ops, box, r, hairline, border, fill)
		off := op.Offset(image.Pt(padH, (h-m.Size.Y)/2)).Push(gtx.Ops)
		ngtx := gtx
		ngtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
		off.Pop()

		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}

	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

func drawOutlineButtonOnSurface(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	label string,
	enabled bool,
	surfaceBg color.NRGBA,
) layout.Dimensions {
	st := theme.StyleLabel
	m := measureStyledText(gtx, shaper, st, 1, label)
	padH := gtx.Dp(theme.ButtonOutlinePadH)
	h := gtx.Dp(theme.ButtonOutlineHeight)
	w := m.Size.X + 2*padH
	r := gtx.Dp(theme.ButtonOutlineRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	box := image.Rect(0, 0, w, h)

	draw := func(gtx layout.Context) layout.Dimensions {
		border := theme.LineStrong
		fill := surfaceBg
		col := theme.TextPrimary
		if !enabled {
			border = theme.LineSubtle
			col = theme.TextDisabled
		} else if btn.Pressed() {
			fill = theme.SurfaceS3
		} else if btn.Hovered() {
			border = theme.LineHover
		}
		drawBorderedRRect(gtx.Ops, box, r, hairline, border, fill)
		off := op.Offset(image.Pt(padH, (h-m.Size.Y)/2)).Push(gtx.Ops)
		ngtx := gtx
		ngtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
		off.Pop()

		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}

	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

func drawGhostButton(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	label string,
	enabled bool,
	activeLatched bool,
) layout.Dimensions {
	st := theme.StyleLabelSmall
	m := measureStyledText(gtx, shaper, st, 1, label)
	padH := gtx.Dp(theme.ButtonGhostPadH)
	h := gtx.Dp(theme.ButtonGhostHeight)
	w := m.Size.X + 2*padH
	r := gtx.Dp(theme.ButtonGhostRadius)
	box := image.Rect(0, 0, w, h)

	draw := func(gtx layout.Context) layout.Dimensions {
		col := theme.TextSecondary
		if !enabled {
			col = theme.TextDisabled
		} else if activeLatched || btn.Pressed() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS3)
			col = theme.TextPrimary
		} else if btn.Hovered() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS2)
			col = theme.TextPrimary
		}
		off := op.Offset(image.Pt(padH, (h-m.Size.Y)/2)).Push(gtx.Ops)
		ngtx := gtx
		ngtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
		off.Pop()

		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}

	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

func drawOverflowIconButton(
	gtx layout.Context,
	btn *widget.Clickable,
	enabled bool,
	active bool,
) layout.Dimensions {
	sz := gtx.Dp(theme.OverflowBtnSize)
	r := gtx.Dp(theme.ButtonGhostRadius)
	box := image.Rect(0, 0, sz, sz)

	draw := func(gtx layout.Context) layout.Dimensions {
		col := theme.TextSecondary
		if !enabled {
			col = theme.TextDisabled
		} else if active || btn.Pressed() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS3)
			col = theme.TextPrimary
		} else if btn.Hovered() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS2)
			col = theme.TextPrimary
		}
		iconPx := gtx.Dp(theme.IconSize)
		off := op.Offset(image.Pt((sz-iconPx)/2, (sz-iconPx)/2)).Push(gtx.Ops)
		drawOverflowDots(gtx, col)
		off.Pop()
		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}
	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

func drawDestructiveButton(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	label string,
	enabled bool,
	surfaceBg color.NRGBA,
) layout.Dimensions {
	st := theme.StyleLabelSmall
	m := measureStyledText(gtx, shaper, st, 1, label)
	padH := gtx.Dp(theme.ButtonGhostPadH)
	h := gtx.Dp(theme.ButtonDestructH)
	w := m.Size.X + 2*padH
	r := gtx.Dp(theme.ButtonGhostRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	box := image.Rect(0, 0, w, h)

	draw := func(gtx layout.Context) layout.Dimensions {
		border := theme.StatusDangerLine
		fill := surfaceBg
		col := theme.StatusDanger
		if !enabled {
			border = theme.LineSubtle
			col = theme.TextDisabled
		} else if btn.Pressed() {
			fill = theme.StatusDangerPressed
		} else if btn.Hovered() {
			fill = theme.StatusDangerHover
		}
		drawBorderedRRect(gtx.Ops, box, r, hairline, border, fill)
		off := op.Offset(image.Pt(padH, (h-m.Size.Y)/2)).Push(gtx.Ops)
		ngtx := gtx
		ngtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ngtx, shaper, st, col, text.Start, 1, label)
		off.Pop()

		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}
	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

// drawSegmentedModes renders the 36dp desktop mode selector (`Local` / `Proxy` / `TUN`)
// with tactile selected dark key-cap and 40% locked state while a session exists (§4.2).
func drawSegmentedModes(
	gtx layout.Context,
	shaper *text.Shaper,
	btns *[3]widget.Clickable,
	labels [3]string,
	selected core.Mode,
	locked bool,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Dp(theme.SegmentedHeight)
	r := gtx.Dp(theme.SegmentedRadius)
	pad := gtx.Dp(theme.SegmentedPad)
	segH := gtx.Dp(theme.SegmentHeight)
	segR := gtx.Dp(theme.SegmentRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))

	alpha := float32(1.0)
	if locked {
		alpha = theme.OpacityDisabled
	}

	trackBox := image.Rect(0, 0, w, h)
	drawBorderedRRect(
		gtx.Ops,
		trackBox,
		r,
		hairline,
		theme.WithAlpha(theme.LineDefault, alpha),
		theme.WithAlpha(theme.SurfaceS1, alpha),
	)

	modes := [3]core.Mode{core.ModeLocal, core.ModeSystemProxy, core.ModeTUN}
	innerW := w - 2*pad
	segW := innerW / 3

	for i := 0; i < 3; i++ {
		sx := pad + i*segW
		sw := segW
		if i == 2 {
			sw = (w - pad) - sx
		}
		segRect := image.Rect(0, 0, sw, segH)
		isSel := selected == modes[i]
		idx := i

		off := op.Offset(image.Pt(sx, pad)).Push(gtx.Ops)
		sgtx := gtx
		sgtx.Constraints = layout.Exact(segRect.Size())

		renderSeg := func(gtx layout.Context) layout.Dimensions {
			hovered := !locked && btns[idx].Hovered()
			pressed := !locked && btns[idx].Pressed()
			lblCol := theme.WithAlpha(theme.TextTertiary, alpha)

			if isSel {
				fill := theme.SurfaceS3
				if pressed {
					fill = theme.SurfaceS4
				}
				fillRRect(gtx.Ops, segRect, segR, theme.WithAlpha(fill, alpha))
				cs := clip.UniformRRect(segRect, segR).Push(gtx.Ops)
				fillRect(gtx.Ops, image.Rect(0, 0, sw, hairline), theme.WithAlpha(theme.LineHighlight, alpha))
				cs.Pop()
				lblCol = theme.WithAlpha(theme.TextPrimary, alpha)
			} else if hovered {
				lblCol = theme.WithAlpha(theme.TextSecondary, alpha)
			}

			m := measureStyledText(gtx, shaper, theme.StyleLabelSmall, 1, labels[idx])
			lx := (sw - m.Size.X) / 2
			ly := (segH - m.Size.Y) / 2
			loff := op.Offset(image.Pt(max(0, lx), max(0, ly))).Push(gtx.Ops)
			lgtx := gtx
			lgtx.Constraints = layout.Exact(m.Size.Add(image.Pt(4, 2)))
			layoutStyledText(lgtx, shaper, theme.StyleLabelSmall, lblCol, text.Start, 1, labels[idx])
			loff.Pop()

			if !locked {
				cg := gtx
				cg.Constraints.Min = segRect.Size()
				setPointerCursor(cg)
			}
			return layout.Dimensions{Size: segRect.Size()}
		}

		if locked {
			renderSeg(sgtx)
		} else {
			btns[idx].Layout(sgtx, renderSeg)
		}
		off.Pop()
	}

	return layout.Dimensions{Size: trackBox.Size()}
}

// drawCheckboxRow renders a 16dp flat checkbox + caption row (§4.4, §5.5).
func drawCheckboxRow(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	checked bool,
	label string,
	surfaceBg color.NRGBA,
) layout.Dimensions {
	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		cbSz := gtx.Dp(theme.CheckboxSize)
		cbR := gtx.Dp(theme.RadiusSM)
		hairline := max(1, gtx.Dp(theme.BorderHairline))
		gap := gtx.Dp(theme.Space8)

		maxW := gtx.Constraints.Max.X
		txtMaxW := max(40, maxW-cbSz-gap)
		tgtx := gtx
		tgtx.Constraints = layout.Constraints{Max: image.Pt(txtMaxW, 200)}

		m := op.Record(gtx.Ops)
		tdims := layoutStyledText(tgtx, shaper, theme.StyleCaption, theme.TextPrimary, text.Start, 2, label)
		tcall := m.Stop()

		rowH := max(cbSz, tdims.Size.Y) + gtx.Dp(theme.Space4)
		cbY := (rowH - cbSz) / 2
		cbBox := image.Rect(0, cbY, cbSz, cbY+cbSz)
		if checked {
			fillRRect(gtx.Ops, cbBox, cbR, theme.AccentBase)
			coff := op.Offset(image.Pt(cbBox.Min.X+gtx.Dp(2), cbBox.Min.Y+gtx.Dp(2))).Push(gtx.Ops)
			drawCheckGlyph(gtx, 12, theme.TextOnAccent)
			coff.Pop()
		} else {
			border := theme.LineStrong
			if btn.Hovered() {
				border = theme.LineHover
			}
			drawBorderedRRect(gtx.Ops, cbBox, cbR, hairline, border, surfaceBg)
		}

		toff := op.Offset(image.Pt(cbSz+gap, (rowH-tdims.Size.Y)/2)).Push(gtx.Ops)
		tcall.Add(gtx.Ops)
		toff.Pop()

		cg := gtx
		cg.Constraints.Min = image.Pt(maxW, rowH)
		setPointerCursor(cg)
		return layout.Dimensions{Size: image.Pt(maxW, rowH)}
	})
}

// drawSegmentedTabs renders an N-way 36dp segmented track (Settings section
// tabs, language and split-tunnel pickers) in the same tactile key-cap
// language as the mode selector (§4.2). Segments share the width equally when
// every localized label fits, otherwise widths follow the label lengths so no
// label is ever truncated.
func drawSegmentedTabs(
	gtx layout.Context,
	shaper *text.Shaper,
	btns []widget.Clickable,
	labels []string,
	selected int,
	enabled bool,
) layout.Dimensions {
	n := min(len(btns), len(labels))
	w := gtx.Constraints.Max.X
	h := gtx.Dp(theme.SegmentedHeight)
	if n == 0 {
		return layout.Dimensions{Size: image.Pt(w, h)}
	}
	r := gtx.Dp(theme.SegmentedRadius)
	pad := gtx.Dp(theme.SegmentedPad)
	segH := gtx.Dp(theme.SegmentHeight)
	segR := gtx.Dp(theme.SegmentRadius)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	alpha := float32(1.0)
	if !enabled {
		alpha = theme.OpacityDisabled
	}

	trackBox := image.Rect(0, 0, w, h)
	drawBorderedRRect(gtx.Ops, trackBox, r, hairline,
		theme.WithAlpha(theme.LineDefault, alpha), theme.WithAlpha(theme.SurfaceS1, alpha))

	innerW := w - 2*pad
	labelPad := gtx.Dp(theme.Space16)
	lw := make([]int, n)
	need := 0
	maxNeed := 0
	for i := 0; i < n; i++ {
		lw[i] = measureStyledText(gtx, shaper, theme.StyleLabelSmall, 1, labels[i]).Size.X + labelPad
		need += lw[i]
		maxNeed = max(maxNeed, lw[i])
	}
	widths := make([]int, n)
	if maxNeed*n <= innerW {
		for i := range widths {
			widths[i] = innerW / n
		}
	} else {
		extra := max(0, innerW-need) / n
		for i := range widths {
			widths[i] = lw[i] + extra
		}
	}
	// Give rounding slack to the last segment so the track is filled exactly.
	sum := 0
	for i := 0; i < n-1; i++ {
		sum += widths[i]
	}
	widths[n-1] = max(1, innerW-sum)

	sx := pad
	for i := 0; i < n; i++ {
		sw := widths[i]
		segRect := image.Rect(0, 0, sw, segH)
		isSel := i == selected
		idx := i
		off := op.Offset(image.Pt(sx, pad)).Push(gtx.Ops)
		sgtx := gtx
		sgtx.Constraints = layout.Exact(segRect.Size())
		render := func(gtx layout.Context) layout.Dimensions {
			hovered := enabled && btns[idx].Hovered()
			pressed := enabled && btns[idx].Pressed()
			lblCol := theme.WithAlpha(theme.TextTertiary, alpha)
			if isSel {
				fill := theme.SurfaceS3
				if pressed {
					fill = theme.SurfaceS4
				}
				fillRRect(gtx.Ops, segRect, segR, theme.WithAlpha(fill, alpha))
				cs := clip.UniformRRect(segRect, segR).Push(gtx.Ops)
				fillRect(gtx.Ops, image.Rect(0, 0, sw, hairline), theme.WithAlpha(theme.LineHighlight, alpha))
				cs.Pop()
				lblCol = theme.WithAlpha(theme.TextPrimary, alpha)
			} else if hovered {
				lblCol = theme.WithAlpha(theme.TextSecondary, alpha)
			}
			m := measureStyledText(gtx, shaper, theme.StyleLabelSmall, 1, labels[idx])
			loff := op.Offset(image.Pt(max(0, (sw-m.Size.X)/2), max(0, (segH-m.Size.Y)/2))).Push(gtx.Ops)
			lgtx := gtx
			lgtx.Constraints = layout.Constraints{Max: image.Pt(sw, segH)}
			layoutStyledText(lgtx, shaper, theme.StyleLabelSmall, lblCol, text.Start, 1, labels[idx])
			loff.Pop()
			if enabled {
				cg := gtx
				cg.Constraints.Min = segRect.Size()
				setPointerCursor(cg)
			}
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(isSel).Add(gtx.Ops)
			return layout.Dimensions{Size: segRect.Size()}
		}
		if enabled {
			btns[idx].Layout(sgtx, render)
		} else {
			render(sgtx)
		}
		off.Pop()
		sx += sw
	}
	return layout.Dimensions{Size: trackBox.Size()}
}

// Key switch geometry: a flat 36x20 key with a 14dp cap (radius sm/xs, never
// pill-shaped). Off: dark cap on the left. On: cream cap on the right.
const (
	keySwitchW unit.Dp = 36
	keySwitchH unit.Dp = 20
	keySwitchK unit.Dp = 14
)

func drawKeySwitch(gtx layout.Context, on, enabled, hovered bool, surfaceBg color.NRGBA) layout.Dimensions {
	w, h := gtx.Dp(keySwitchW), gtx.Dp(keySwitchH)
	k := gtx.Dp(keySwitchK)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	alpha := float32(1)
	if !enabled {
		alpha = theme.OpacityDisabled
	}
	border, fill, capCol := theme.LineStrong, surfaceBg, theme.TextTertiary
	if on {
		border, fill, capCol = theme.LineHover, theme.SurfaceS3, theme.AccentBase
	}
	if hovered && enabled {
		border = theme.LineHover
	}
	box := image.Rect(0, 0, w, h)
	drawBorderedRRect(gtx.Ops, box, gtx.Dp(theme.RadiusSM), hairline,
		theme.WithAlpha(border, alpha), theme.WithAlpha(fill, alpha))
	inset := (h - k) / 2
	x := inset
	if on {
		x = w - inset - k
	}
	fillRRect(gtx.Ops, image.Rect(x, inset, x+k, inset+k), gtx.Dp(theme.RadiusXS), theme.WithAlpha(capCol, alpha))
	return layout.Dimensions{Size: box.Size()}
}

// drawSwitchRow renders a full-width preference row: `body` title, optional
// `caption` helper below it and a key switch on the right. The whole row is
// one hit target (hover s2, pressed s3), min 56dp, growing with wrapped text.
func drawSwitchRow(
	gtx layout.Context,
	shaper *text.Shaper,
	btn *widget.Clickable,
	title, caption string,
	on, enabled bool,
	surfaceBg color.NRGBA,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	swW := gtx.Dp(keySwitchW)
	txtW := max(60, w-2*gutter-swW-gtx.Dp(theme.Space16))

	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(txtW, gtx.Dp(200))}
	rec := op.Record(gtx.Ops)
	titleCol := theme.TextPrimary
	if !enabled {
		titleCol = theme.TextDisabled
	}
	tDims := layoutStyledText(tg, shaper, theme.StyleBody, titleCol, text.Start, 2, title)
	tCall := rec.Stop()
	var cDims layout.Dimensions
	var cCall op.CallOp
	if caption != "" {
		rec = op.Record(gtx.Ops)
		cDims = layoutStyledText(tg, shaper, theme.StyleCaption, theme.TextTertiary, text.Start, 3, caption)
		cCall = rec.Stop()
	}
	contentH := tDims.Size.Y
	if caption != "" {
		contentH += gtx.Dp(theme.Space2) + cDims.Size.Y
	}
	rowH := max(gtx.Dp(56), contentH+2*gtx.Dp(theme.Space12))

	draw := func(gtx layout.Context) layout.Dimensions {
		bg := surfaceBg
		if enabled && btn.Pressed() {
			bg = theme.SurfaceS3
			fillRect(gtx.Ops, image.Rect(0, 0, w, rowH), bg)
		} else if enabled && btn.Hovered() {
			bg = theme.SurfaceS2
			fillRect(gtx.Ops, image.Rect(0, 0, w, rowH), bg)
		}
		y := (rowH - contentH) / 2
		o := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
		tCall.Add(gtx.Ops)
		o.Pop()
		if caption != "" {
			o = op.Offset(image.Pt(gutter, y+tDims.Size.Y+gtx.Dp(theme.Space2))).Push(gtx.Ops)
			cCall.Add(gtx.Ops)
			o.Pop()
		}
		so := op.Offset(image.Pt(w-gutter-swW, (rowH-gtx.Dp(keySwitchH))/2)).Push(gtx.Ops)
		drawKeySwitch(gtx, on, enabled, enabled && btn.Hovered(), bg)
		so.Pop()
		if enabled {
			cg := gtx
			cg.Constraints.Min = image.Pt(w, rowH)
			setPointerCursor(cg)
		}
		semantic.Switch.Add(gtx.Ops)
		semantic.SelectedOp(on).Add(gtx.Ops)
		semantic.LabelOp(title).Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(w, rowH)}
	}
	gtx.Constraints = layout.Exact(image.Pt(w, rowH))
	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

// drawProgressBar draws the 2dp determinate progress bar (§4.4): line.default
// track with a cream fill for frac in [0, 1].
func drawProgressBar(gtx layout.Context, r image.Rectangle, frac float32) {
	rad := gtx.Dp(theme.RadiusXS)
	fillRRect(gtx.Ops, r, rad, theme.LineDefault)
	if frac <= 0 {
		return
	}
	if frac > 1 {
		frac = 1
	}
	fw := int(float32(r.Dx()) * frac)
	if fw > 0 {
		fillRRect(gtx.Ops, image.Rect(r.Min.X, r.Min.Y, r.Min.X+fw, r.Max.Y), rad, theme.AccentBase)
	}
}

// drawCloseIconButton renders a 32dp ghost key holding the 12dp close glyph
// (list item removal).
func drawCloseIconButton(gtx layout.Context, btn *widget.Clickable, enabled bool) layout.Dimensions {
	sz := gtx.Dp(theme.OverflowBtnSize)
	r := gtx.Dp(theme.ButtonGhostRadius)
	box := image.Rect(0, 0, sz, sz)
	draw := func(gtx layout.Context) layout.Dimensions {
		col := theme.TextTertiary
		if !enabled {
			col = theme.TextDisabled
		} else if btn.Pressed() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS3)
			col = theme.TextPrimary
		} else if btn.Hovered() {
			fillRRect(gtx.Ops, box, r, theme.SurfaceS2)
			col = theme.TextPrimary
		}
		iconPx := gtx.Dp(theme.IconSize)
		off := op.Offset(image.Pt((sz-iconPx)/2, (sz-iconPx)/2)).Push(gtx.Ops)
		drawCloseGlyph(gtx, col)
		off.Pop()
		if enabled {
			cg := gtx
			cg.Constraints.Min = box.Size()
			setPointerCursor(cg)
		}
		semantic.Button.Add(gtx.Ops)
		return layout.Dimensions{Size: box.Size()}
	}
	gtx.Constraints = layout.Exact(box.Size())
	if !enabled {
		return draw(gtx)
	}
	return btn.Layout(gtx, draw)
}

// =============================================================================
// Live throughput sparkline (TX / RX bytes per second)
// =============================================================================

// sparkScaleFloorBps keeps near-idle traffic (keepalives, DNS) visually flat
// instead of auto-scaling a few hundred bytes into full-height spikes.
const sparkScaleFloorBps = 8_000.0

// sparkline stroke widths in dp: RX is the primary (cream) series.
const (
	sparkRxStrokeDp float32 = 1.5
	sparkTxStrokeDp float32 = 1.0
)

// sparklineSpec describes one throughput sparkline frame. Samples are
// chronological (oldest first); Slots is the fixed horizontal capacity
// (60 one-second samples) so the newest point always sits on the right edge
// and the line fills in from the right while a session warms up.
type sparklineSpec struct {
	Rx    []float64
	Tx    []float64
	Slots int
	// Live draws cream RX / bone TX; retained (stopped) sessions draw both in
	// the tertiary bone so the band reads as history, not activity.
	Live bool
}

// sparklineScale returns the shared vertical scale (bytes/s mapped to the
// full plot height): the peak of both series with 15% headroom, never below
// sparkScaleFloorBps.
func sparklineScale(rx, tx []float64) float64 {
	peak := 0.0
	for _, v := range rx {
		peak = max(peak, v)
	}
	for _, v := range tx {
		peak = max(peak, v)
	}
	return max(sparkScaleFloorBps, peak*1.15)
}

// sparklinePoints maps a series onto the plot box. It is pure (no ops) so it
// can be unit-tested: x is right-aligned across slots, y grows downward with
// 0 B/s on bottomY and scale on topY.
func sparklinePoints(series []float64, slots int, w, topY, bottomY, scale float32) []f32.Point {
	n := len(series)
	if n == 0 {
		return nil
	}
	if slots < n {
		slots = n
	}
	pts := make([]f32.Point, n)
	span := bottomY - topY
	for i, v := range series {
		var x float32
		if slots <= 1 {
			x = w
		} else {
			x = float32(slots-n+i) / float32(slots-1) * w
		}
		if !(v > 0) { // negative / NaN
			v = 0
		}
		frac := float32(v) / scale
		if frac > 1 {
			frac = 1
		}
		pts[i] = f32.Pt(x, bottomY-frac*span)
	}
	return pts
}

// drawThroughputSparkline renders the quiet monochrome sparkline inside
// gtx.Constraints.Max: a 1dp line.subtle top frame, a 1dp line.default
// baseline, the TX polyline in muted bone and the RX polyline in cream over a
// barely-there cream wash. Nothing animates: the band repaints only on the 1s
// telemetry tick, which keeps it calm and ReducedMotion-safe by construction.
func drawThroughputSparkline(gtx layout.Context, spec sparklineSpec) layout.Dimensions {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	size := image.Pt(w, h)
	if w <= 0 || h <= 0 {
		return layout.Dimensions{Size: size}
	}
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	fillRect(gtx.Ops, image.Rect(0, 0, w, hairline), theme.LineSubtle)
	fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), theme.LineDefault)
	if len(spec.Rx) == 0 && len(spec.Tx) == 0 {
		return layout.Dimensions{Size: size}
	}

	area := clip.Rect(image.Rect(0, hairline, w, h-hairline)).Push(gtx.Ops)
	defer area.Pop()

	pxPerDp := gtx.Metric.PxPerDp
	if pxPerDp <= 0 {
		pxPerDp = 1
	}
	rxW := sparkRxStrokeDp * pxPerDp
	txW := sparkTxStrokeDp * pxPerDp
	scale := float32(sparklineScale(spec.Rx, spec.Tx))
	topY := float32(hairline) + float32(gtx.Dp(theme.Space4))
	// 0 B/s rests exactly on the baseline so an idle line *is* the baseline.
	bottomY := float32(h-hairline) - rxW/2
	fw := float32(w) - rxW/2

	// Wash alphas are tiny on purpose: Gio blends in linear light, so ~1.6%
	// cream over obsidian lands near surface.s3 — a hint of area, not a fill.
	rxStroke, rxWash, txStroke := theme.AccentBase, theme.WithAlpha(theme.AccentBase, 0.016), theme.WithAlpha(theme.TextSecondary, 0.85)
	if !spec.Live {
		rxStroke, rxWash, txStroke = theme.TextTertiary, theme.WithAlpha(theme.TextTertiary, 0.02), theme.TextDisabled
	}

	rxPts := sparklinePoints(spec.Rx, spec.Slots, fw, topY, bottomY, scale)
	txPts := sparklinePoints(spec.Tx, spec.Slots, fw, topY, bottomY, scale)

	if len(rxPts) > 1 {
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(rxPts[0].X, float32(h-hairline)))
		for _, pt := range rxPts {
			p.LineTo(pt)
		}
		p.LineTo(f32.Pt(rxPts[len(rxPts)-1].X, float32(h-hairline)))
		p.Close()
		paint.FillShape(gtx.Ops, rxWash, clip.Outline{Path: p.End()}.Op())
	}
	strokePolyline(gtx.Ops, txPts, txW, txStroke)
	strokePolyline(gtx.Ops, rxPts, rxW, rxStroke)
	return layout.Dimensions{Size: size}
}

func strokePolyline(ops *op.Ops, pts []f32.Point, widthPx float32, col color.NRGBA) {
	if len(pts) < 2 {
		return
	}
	strokeSegmentPath(ops, widthPx, col, func(p *clip.Path) {
		p.MoveTo(pts[0])
		for _, pt := range pts[1:] {
			p.LineTo(pt)
		}
	})
}
