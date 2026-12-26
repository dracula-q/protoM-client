package gui

import (
	"image"
	"image/color"
	"math"
	"sync"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/dracula-q/protoM-client/internal/gui/fonts"
	"github.com/dracula-q/protoM-client/internal/gui/icons"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// Desktop layout geometry tokens from tokens.json & 02-design.md.
const (
	DefaultWindowWidth  unit.Dp = 1440
	DefaultWindowHeight unit.Dp = 900
	MinWindowWidth      unit.Dp = 400
	MinWindowHeight     unit.Dp = 560

	SidebarFullW    unit.Dp = 240
	SidebarCompactW unit.Dp = 72
	NavRowH         unit.Dp = 48
	NavRowGap       unit.Dp = 8
	NavInsetH       unit.Dp = 12

	ChromeDragH   unit.Dp = 38
	ChromeBtnW    unit.Dp = 46
	ChromeBtnH    unit.Dp = 38
	ContentInset  unit.Dp = 24
	PanelRadius   unit.Dp = 16
	PanelInset    unit.Dp = 20
	PanelGap      unit.Dp = 12
	ButtonH       unit.Dp = 44
	ButtonRadius  unit.Dp = 14
	ToolSize      unit.Dp = 32
	ToolRadius    unit.Dp = 10
	InputRadius   unit.Dp = 12
	ModeTrackW    unit.Dp = 365
	ModeTrackH    unit.Dp = 44
	ModeTrackPad  unit.Dp = 4
	ModeThumbRad  unit.Dp = 10
	PrimaryBtnW   unit.Dp = 176
	FocusStrokeDp unit.Dp = 2
	FocusOffsetDp unit.Dp = 2
)

// Typography templates matching 02-design.md Desktop scale.
// Colors are ALWAYS supplied per-frame from u.pal (never hardcoded).
var (
	pmStyleLogo       = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 30, LineHeight: 36}
	pmStyleProfile    = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 44, LineHeight: 52}
	pmStyleProfileSm  = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 28, LineHeight: 34}
	pmStylePageTitle  = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 32, LineHeight: 40}
	pmStylePanelTitle = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 18, LineHeight: 24}
	pmStyleSection    = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 16, LineHeight: 22}
	pmStyleNav        = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Medium}, Size: 16, LineHeight: 22}
	pmStyleNavActive  = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 16, LineHeight: 22}
	pmStyleButton     = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 15, LineHeight: 20}
	pmStyleButtonSec  = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Medium}, Size: 14, LineHeight: 20}
	pmStyleStatVal    = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 20, LineHeight: 26}
	pmStyleStatLbl    = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}, Size: 15, LineHeight: 20}
	pmStyleTable      = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}, Size: 14, LineHeight: 20}
	pmStyleTableBold  = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}, Size: 14, LineHeight: 20}
	pmStyleCaption    = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}, Size: 13, LineHeight: 18}
	pmStyleSmall      = theme.TextStyle{Font: font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}, Size: 12, LineHeight: 16}
	pmStyleAxis       = theme.TextStyle{Font: font.Font{Typeface: fonts.MonoFamily, Weight: font.Normal}, Size: 11, LineHeight: 16}
	pmStyleMono       = theme.TextStyle{Font: font.Font{Typeface: fonts.MonoFamily, Weight: font.Normal}, Size: 14, LineHeight: 20}
	pmStyleMonoMed    = theme.TextStyle{Font: font.Font{Typeface: fonts.MonoFamily, Weight: font.Medium}, Size: 14, LineHeight: 20}
	pmStyleMonoStatus = theme.TextStyle{Font: font.Font{Typeface: fonts.MonoFamily, Weight: font.Normal}, Size: 15, LineHeight: 20}
	pmStyleMonoSmall  = theme.TextStyle{Font: font.Font{Typeface: fonts.MonoFamily, Weight: font.Normal}, Size: 12, LineHeight: 18}
)

// styledEditor constructs a material.EditorStyle strictly bound to the current
// immutable per-frame palette u.pal (text, hint, caret via u.mtheme, selection #EBD3B3 / #3D3830).
func (u *UI) styledEditor(ed *widget.Editor, hint string, f font.Font, size unit.Sp) material.EditorStyle {
	e := theme.StyledEditor(u.mtheme, u.pal, ed, hint)
	e.Font = f
	e.TextSize = size
	e.Color = u.pal.Text
	e.HintColor = u.pal.Axis
	e.SelectionColor = u.pal.Selection
	return e
}

// drawInputBox draws a standard themed field box with automatic focus border highlight.
func drawInputBox(gtx layout.Context, pal theme.Palette, box image.Rectangle, radiusDp unit.Dp, focused, hasErr bool) {
	hairline := max(1, gtx.Dp(1))
	border := pal.Strong
	if hasErr {
		border = pal.Error
	} else if focused {
		border = pal.Focus
		hairline = max(2, gtx.Dp(2))
	}
	drawBorderedRRect(gtx.Ops, box, gtx.Dp(radiusDp), hairline, border, pal.Deep)
}

// fillGradRRect fills a rounded rectangle with a vertical linear gradient.
func fillGradRRect(ops *op.Ops, r image.Rectangle, radiusPx int, topCol, botCol color.NRGBA) {
	if r.Empty() {
		return
	}
	var st clip.Stack
	if radiusPx > 0 {
		st = clip.UniformRRect(r, radiusPx).Push(ops)
	} else {
		st = clip.Rect(r).Push(ops)
	}
	paint.LinearGradientOp{
		Stop1:  f32.Pt(float32(r.Min.X), float32(r.Min.Y)),
		Color1: topCol,
		Stop2:  f32.Pt(float32(r.Min.X), float32(r.Max.Y)),
		Color2: botCol,
	}.Add(ops)
	paint.PaintOp{}.Add(ops)
	st.Pop()
}

// drawGradBorderedRRect draws a rounded rect with 1px hairline border and vertical gradient interior.
func drawGradBorderedRRect(ops *op.Ops, r image.Rectangle, radiusPx, hairlinePx int, borderCol, topCol, botCol color.NRGBA) {
	if r.Empty() {
		return
	}
	if hairlinePx <= 0 {
		fillGradRRect(ops, r, radiusPx, topCol, botCol)
		return
	}
	fillRRect(ops, r, radiusPx, borderCol)
	inner := r.Inset(hairlinePx)
	if !inner.Empty() {
		fillGradRRect(ops, inner, max(0, radiusPx-hairlinePx), topCol, botCol)
	}
}

// drawPanelCard renders a standard 16dp-radius panel container bound to pal.
func drawPanelCard(gtx layout.Context, pal theme.Palette, r image.Rectangle) {
	hairline := max(1, gtx.Dp(1))
	drawBorderedRRect(gtx.Ops, r, gtx.Dp(PanelRadius), hairline, pal.Line, pal.Panel)
}

// drawPMFocusRing renders the 2dp focus ring (pal.Focus: #EAE3D2 in Dark, #80512F in Light) offset 2dp outside r.
func drawPMFocusRing(gtx layout.Context, pal theme.Palette, r image.Rectangle, radiusDp unit.Dp, bgBehind color.NRGBA) {
	off := gtx.Dp(FocusOffsetDp)
	ring := max(1, gtx.Dp(FocusStrokeDp))
	outer := r.Inset(-off - ring)
	outerR := gtx.Dp(radiusDp) + off + ring
	fillRRect(gtx.Ops, outer, outerR, pal.Focus)
	cutout := r.Inset(-off)
	fillRRect(gtx.Ops, cutout, max(0, outerR-ring), bgBehind)
}

// drawDashedHLine draws a horizontal 1dp dashed line (dash=2dp, gap=5dp).
func drawDashedHLine(gtx layout.Context, x0, x1, y int, col color.NRGBA) {
	if x1 <= x0 {
		return
	}
	h := max(1, gtx.Dp(1))
	dash := max(2, gtx.Dp(2))
	gap := max(3, gtx.Dp(5))
	step := dash + gap
	for x := x0; x < x1; x += step {
		end := min(x1, x+dash)
		fillRect(gtx.Ops, image.Rect(x, y, end, y+h), col)
	}
}

// drawCreamPrimaryButton draws the 44dp primary gradient button bound strictly to pal:
// Dark: cream gradient (#F1EBDD -> #EAE3D2, edge #C2B89F, ink #0A0A0A).
// Light "Лён": dark warm gradient (#493B30 -> #392F26, edge #30271E, ink #FFFBF2, hover #594739, press #2C241E).
func drawCreamPrimaryButton(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	btn *widget.Clickable,
	iconName string,
	label string,
	enabled bool,
	bgBehind color.NRGBA,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	if h <= 0 {
		h = gtx.Dp(ButtonH)
	}
	rad := gtx.Dp(ButtonRadius)
	hairline := max(1, gtx.Dp(1))
	box := image.Rect(0, 0, w, h)

	if !enabled {
		drawBorderedRRect(gtx.Ops, box, rad, hairline, pal.Line, pal.Raised)
		drawButtonLabelWithIcon(gtx, shaper, box, iconName, label, pmStyleButton, pal.Disabled)
		return layout.Dimensions{Size: image.Pt(w, h)}
	}

	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)

		topCol, botCol, borderCol := pal.BtnPrimaryTop, pal.BtnPrimaryBottom, pal.AccentEdge
		if btn.Pressed() {
			topCol, botCol = pal.AccentPress, pal.AccentPress
		} else if btn.Hovered() {
			topCol, botCol = pal.Highlight, pal.AccentHover
		}
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, box, ButtonRadius, bgBehind)
		}
		drawGradBorderedRRect(gtx.Ops, box, rad, hairline, borderCol, topCol, botCol)
		drawButtonLabelWithIcon(gtx, shaper, box, iconName, label, pmStyleButton, pal.InkOnAccent)
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

// drawSecondaryGradButton draws a secondary action button bound to pal.
func drawSecondaryGradButton(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	btn *widget.Clickable,
	iconName string,
	label string,
	enabled bool,
	danger bool,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	if h <= 0 {
		h = gtx.Dp(ButtonH)
	}
	rad := gtx.Dp(ButtonRadius)
	radDp := ButtonRadius
	if h <= gtx.Dp(36) {
		rad = gtx.Dp(ToolRadius)
		radDp = ToolRadius
	}
	hairline := max(1, gtx.Dp(1))
	box := image.Rect(0, 0, w, h)

	if !enabled {
		drawBorderedRRect(gtx.Ops, box, rad, hairline, pal.Line, pal.Raised)
		drawButtonLabelWithIcon(gtx, shaper, box, iconName, label, pmStyleButtonSec, pal.Disabled)
		return layout.Dimensions{Size: image.Pt(w, h)}
	}

	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(label).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)

		topCol, botCol, borderCol, fgCol := pal.BtnSecondaryTop, pal.BtnSecondaryBottom, pal.Strong, pal.Text
		if danger {
			topCol, botCol, borderCol, fgCol = pal.DangerBg, pal.DangerBg, pal.DangerLine, pal.Error
			if btn.Hovered() || btn.Pressed() {
				topCol, botCol, borderCol = pal.DangerHover, pal.DangerHover, pal.Error
			}
		} else if btn.Pressed() {
			topCol, botCol, borderCol = pal.Selected, pal.Hover, pal.Edge
		} else if btn.Hovered() {
			topCol, botCol, borderCol = pal.BtnSecondaryHoverTop, pal.BtnSecondaryHoverBottom, pal.Edge
		}
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, box, radDp, pal.Panel)
		}
		drawGradBorderedRRect(gtx.Ops, box, rad, hairline, borderCol, topCol, botCol)
		drawButtonLabelWithIcon(gtx, shaper, box, iconName, label, pmStyleButtonSec, fgCol)
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

type buttonContentMetrics struct {
	iconPx     int
	gapPx      int
	padLeftPx  int
	padRightPx int
	textW      int
	textH      int
	contentW   int
	minBoxW    int
}

// measureButtonContent is the single source of truth for measuring AND drawing
// text + optional 18dp icon inside primary and secondary buttons (U1).
func measureButtonContent(
	gtx layout.Context,
	shaper *text.Shaper,
	st theme.TextStyle,
	iconName string,
	label string,
) buttonContentMetrics {
	padH := gtx.Dp(14)
	iconPx := 0
	gapPx := 0
	if iconName != "" {
		iconPx = gtx.Dp(18)
		if label != "" {
			gapPx = gtx.Dp(8)
		}
	}
	textW := 0
	textH := 0
	if label != "" {
		lm := measureStyledText(gtx, shaper, st, 1, label)
		// +2px safety cushion prevents subpixel rounding truncation across DPI & font scale.
		textW = lm.Size.X + 2
		textH = lm.Size.Y
	}
	contentW := iconPx + gapPx + textW
	minBoxW := contentW + 2*padH
	return buttonContentMetrics{
		iconPx:     iconPx,
		gapPx:      gapPx,
		padLeftPx:  padH,
		padRightPx: padH,
		textW:      textW,
		textH:      textH,
		contentW:   contentW,
		minBoxW:    minBoxW,
	}
}

func measurePrimaryButtonWidth(gtx layout.Context, shaper *text.Shaper, iconName, label string) int {
	return measureButtonContent(gtx, shaper, pmStyleButton, iconName, label).minBoxW
}

func measureSecondaryButtonWidth(gtx layout.Context, shaper *text.Shaper, iconName, label string) int {
	return measureButtonContent(gtx, shaper, pmStyleButtonSec, iconName, label).minBoxW
}

func drawButtonLabelWithIcon(
	gtx layout.Context,
	shaper *text.Shaper,
	box image.Rectangle,
	iconName string,
	label string,
	st theme.TextStyle,
	fg color.NRGBA,
) {
	m := measureButtonContent(gtx, shaper, st, iconName, label)
	leftPad := gtx.Dp(8)
	rightPad := gtx.Dp(6)
	if box.Dx() >= m.minBoxW {
		leftPad = m.padLeftPx
		rightPad = m.padRightPx
	}
	startX := box.Min.X + max(leftPad, (box.Dx()-m.contentW)/2)
	if iconName != "" {
		iy := box.Min.Y + (box.Dy()-m.iconPx)/2
		off := op.Offset(image.Pt(startX, iy)).Push(gtx.Ops)
		drawPMIcon(gtx, iconName, unit.Dp(18), fg)
		off.Pop()
		startX += m.iconPx + m.gapPx
	}
	if label == "" {
		return
	}
	ty := box.Min.Y + (box.Dy()-m.textH)/2
	availW := max(16, box.Max.X-startX-rightPad)
	if box.Dx() >= m.minBoxW && availW < m.textW {
		availW = m.textW
	}
	off := op.Offset(image.Pt(startX, ty)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(availW, box.Dy())}
	layoutStyledText(tg, shaper, st, fg, text.Start, 1, label)
	off.Pop()
}

// drawToolIconButton draws a 32x32 (radius 10) gradient icon button bound to pal.
func drawToolIconButton(
	gtx layout.Context,
	pal theme.Palette,
	btn *widget.Clickable,
	iconName string,
	tooltip string,
	active bool,
) layout.Dimensions {
	sz := gtx.Dp(ToolSize)
	rad := gtx.Dp(ToolRadius)
	hairline := max(1, gtx.Dp(1))
	box := image.Rect(0, 0, sz, sz)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(sz, sz))

	return btn.Layout(cg, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		if tooltip != "" {
			semantic.LabelOp(tooltip).Add(gtx.Ops)
		}
		pointer.CursorPointer.Add(gtx.Ops)

		topCol, botCol, borderCol := pal.BtnSecondaryTop, pal.BtnSecondaryBottom, pal.Strong
		iconCol := pal.Accent
		if active {
			topCol, botCol, borderCol = pal.ActiveTop, pal.ActiveBottom, pal.Edge
		} else if btn.Pressed() {
			topCol, botCol, borderCol = pal.Selected, pal.Hover, pal.Edge
		} else if btn.Hovered() {
			topCol, botCol, borderCol = pal.BtnSecondaryHoverTop, pal.BtnSecondaryHoverBottom, pal.Edge
		}
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, box, ToolRadius, pal.Panel)
		}
		drawGradBorderedRRect(gtx.Ops, box, rad, hairline, borderCol, topCol, botCol)
		iconDp := unit.Dp(16)
		iconPx := gtx.Dp(iconDp)
		off := op.Offset(image.Pt((sz-iconPx)/2, (sz-iconPx)/2)).Push(gtx.Ops)
		drawPMIcon(gtx, iconName, iconDp, iconCol)
		off.Pop()
		return layout.Dimensions{Size: image.Pt(sz, sz)}
	})
}

// =============================================================================
// Micro-Animation & Popup Primitives (Smooth 120-160ms Ease-Out + LMB Dismiss)
// =============================================================================

const (
	switchAnimDuration   = 150 * time.Millisecond
	tabUnderlineDuration = 130 * time.Millisecond
	popupOpenDuration    = 120 * time.Millisecond
)

func easeOutCubic(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	inv := 1 - t
	return 1 - inv*inv*inv
}

func lerpNRGBA(a, b color.NRGBA, t float32) color.NRGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	lerpU8 := func(x, y uint8) uint8 {
		v := float32(x) + (float32(y)-float32(x))*t
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(math.Round(float64(v)))
	}
	return color.NRGBA{
		R: lerpU8(a.R, b.R),
		G: lerpU8(a.G, b.G),
		B: lerpU8(a.B, b.B),
		A: lerpU8(a.A, b.A),
	}
}

func scaleAlpha(c color.NRGBA, alpha float32) color.NRGBA {
	if alpha >= 1 {
		return c
	}
	if alpha <= 0 {
		c.A = 0
		return c
	}
	c.A = uint8(math.Round(float64(c.A) * float64(alpha)))
	return c
}

// popupAnimProgress returns the eased 0..1 open transition progress for a
// floating dropdown or context menu (~120ms ease-out), scheduling frames until
// settled without emitting extra redraws once complete.
func popupAnimProgress(gtx layout.Context, openedAt time.Time, reducedMotion bool) float32 {
	if reducedMotion || openedAt.IsZero() || gtx.Now.IsZero() {
		return 1
	}
	elapsed := gtx.Now.Sub(openedAt)
	if elapsed <= 0 {
		gtx.Execute(op.InvalidateCmd{})
		return 0.15
	}
	if elapsed >= popupOpenDuration {
		return 1
	}
	gtx.Execute(op.InvalidateCmd{})
	return easeOutCubic(float32(elapsed) / float32(popupOpenDuration))
}

// drawPopupDismissBackdrop installs a transparent full-area pointer catcher
// behind an open floating menu or dropdown so ANY left-click (or right-click)
// outside the menu immediately closes it. Because the menu itself is drawn
// AFTER this backdrop, clicks inside the menu are handled normally.
func drawPopupDismissBackdrop(gtx layout.Context, area image.Rectangle, tag any, onDismiss func()) bool {
	if area.Empty() || tag == nil {
		return false
	}
	dismissed := false
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: tag,
			Kinds:  pointer.Press,
		})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok && (pe.Buttons.Contain(pointer.ButtonPrimary) || pe.Buttons.Contain(pointer.ButtonSecondary)) {
			dismissed = true
		}
	}
	if dismissed {
		if onDismiss != nil {
			onDismiss()
		}
		gtx.Execute(op.InvalidateCmd{})
		return true
	}
	cl := clip.Rect(area).Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	cl.Pop()
	return false
}

type switchAnimState struct {
	startVal float32
	target   bool
	startAt  time.Time
	lastSeen time.Time
}

var (
	switchAnimMu  sync.Mutex
	switchAnimMap = map[*widget.Clickable]*switchAnimState{}
)

func advanceSwitchAnim(gtx layout.Context, btn *widget.Clickable, on bool) float32 {
	targetF := float32(0)
	if on {
		targetF = 1
	}
	if btn == nil || gtx.Now.IsZero() {
		return targetF
	}
	switchAnimMu.Lock()
	defer switchAnimMu.Unlock()

	if len(switchAnimMap) > 256 {
		for k, v := range switchAnimMap {
			if gtx.Now.Sub(v.lastSeen) > 5*time.Second {
				delete(switchAnimMap, k)
			}
		}
	}

	st, ok := switchAnimMap[btn]
	if !ok {
		switchAnimMap[btn] = &switchAnimState{
			startVal: targetF,
			target:   on,
			startAt:  gtx.Now.Add(-switchAnimDuration),
			lastSeen: gtx.Now,
		}
		return targetF
	}
	st.lastSeen = gtx.Now

	curVal := func(now time.Time) float32 {
		tgt := float32(0)
		if st.target {
			tgt = 1
		}
		el := now.Sub(st.startAt)
		if el <= 0 {
			return st.startVal
		}
		if el >= switchAnimDuration {
			return tgt
		}
		t := easeOutCubic(float32(el) / float32(switchAnimDuration))
		return st.startVal + (tgt-st.startVal)*t
	}

	if st.target != on {
		st.startVal = curVal(gtx.Now)
		st.target = on
		st.startAt = gtx.Now
	}

	el := gtx.Now.Sub(st.startAt)
	if el < switchAnimDuration {
		gtx.Execute(op.InvalidateCmd{})
	}
	return curVal(gtx.Now)
}

// drawPMSwitch draws a crisp animated toggle switch (~150ms ease-out thumb
// travel + track fill color interpolation) matching ui/controls/switch-*.svg
// and design-handoff/light/catalog.png.
func drawPMSwitch(gtx layout.Context, pal theme.Palette, btn *widget.Clickable, on, enabled bool, label string) layout.Dimensions {
	w := gtx.Dp(42)
	h := gtx.Dp(24)
	r := h / 2
	box := image.Rect(0, 0, w, h)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(w, h))
	pos := advanceSwitchAnim(gtx, btn, on)
	return btn.Layout(cg, func(gtx layout.Context) layout.Dimensions {
		semantic.Switch.Add(gtx.Ops)
		semantic.SelectedOp(on).Add(gtx.Ops)
		if label != "" {
			semantic.LabelOp(label).Add(gtx.Ops)
		}
		if enabled {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		hairline := max(1, gtx.Dp(1))
		offBg := pal.Selected
		offBorder := pal.Strong
		offKnob := pal.SwitchOffThumb
		if pal.IsLight {
			offBg = pal.Strong
			offBorder = pal.Edge
		}
		onBg := pal.Accent
		onBorder := pal.AccentEdge
		onKnob := pal.InkOnAccent

		trackBg := lerpNRGBA(offBg, onBg, pos)
		trackBorder := lerpNRGBA(offBorder, onBorder, pos)
		knobCol := lerpNRGBA(offKnob, onKnob, pos)
		if !enabled {
			trackBg = pal.Raised
			trackBorder = pal.Line
			knobCol = pal.Disabled
		}
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, box, unit.Dp(12), pal.Panel)
		}
		drawBorderedRRect(gtx.Ops, box, r, hairline, trackBorder, trackBg)
		knobD := h - gtx.Dp(6)
		minKX := float32(gtx.Dp(3))
		maxKX := float32(w - knobD - gtx.Dp(3))
		kx := int(math.Round(float64(minKX + (maxKX-minKX)*pos)))
		ky := (h - knobD) / 2
		paint.FillShape(gtx.Ops, knobCol, clip.Ellipse(image.Rect(kx, ky, kx+knobD, ky+knobD)).Op(gtx.Ops))
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

// measureSelectDropdownWidth returns the exact minimum width needed so
// drawSelectDropdown renders value + chevron with balanced padding and ZERO
// ellipsis truncation across RU/EN, DPI, and font scale.
func measureSelectDropdownWidth(gtx layout.Context, shaper *text.Shaper, value string) int {
	padH := gtx.Dp(14)
	chevPx := gtx.Dp(16)
	gap := gtx.Dp(8)
	tm := measureStyledText(gtx, shaper, pmStyleTable, 1, value)
	return tm.Size.X + 2*padH + chevPx + gap + gtx.Dp(6)
}

// pmDropdownItem defines one selectable row in a floating dropdown menu.
type pmDropdownItem struct {
	Label    string
	Selected bool
	Disabled bool
	Danger   bool
	OnSelect func()
}

// pmDropdownOverlaySpec holds the active floating dropdown menu registered
// during page layout and rendered in full window coordinates with LMB outside
// dismissal, auto-measured unclipped width, and 120ms fade+slide-in animation.
type pmDropdownOverlaySpec struct {
	id         string
	anchorWin  image.Rectangle
	alignRight bool
	minWidth   int
	items      []pmDropdownItem
}

// drawSelectDropdown draws a 44dp (or constrained height) dropdown button bound to pal.
func drawSelectDropdown(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	btn *widget.Clickable,
	value string,
	enabled bool,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	if h <= 0 {
		h = gtx.Dp(ButtonH)
	}
	rad := gtx.Dp(InputRadius)
	radDp := InputRadius
	if h <= gtx.Dp(36) {
		rad = gtx.Dp(ToolRadius)
		radDp = ToolRadius
	}
	hairline := max(1, gtx.Dp(1))
	box := image.Rect(0, 0, w, h)

	return btn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.Button.Add(gtx.Ops)
		semantic.LabelOp(value).Add(gtx.Ops)
		if enabled {
			pointer.CursorPointer.Add(gtx.Ops)
		}
		borderCol := pal.Strong
		bgCol := pal.Deep
		fgCol := pal.Text
		if !enabled {
			borderCol = pal.Line
			bgCol = pal.Raised
			fgCol = pal.Disabled
		} else if btn.Hovered() || btn.Pressed() {
			borderCol = pal.Edge
			bgCol = pal.Hover
		}
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, box, radDp, pal.Panel)
		}
		drawBorderedRRect(gtx.Ops, box, rad, hairline, borderCol, bgCol)

		padH := gtx.Dp(14)
		chevDp := unit.Dp(16)
		chevPx := gtx.Dp(chevDp)
		tm := measureStyledText(gtx, shaper, pmStyleTable, 1, value)
		off := op.Offset(image.Pt(padH, (h-tm.Size.Y)/2)).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(max(20, w-2*padH-chevPx-gtx.Dp(6)), h)}
		layoutStyledText(tg, shaper, pmStyleTable, fgCol, text.Start, 1, value)
		off.Pop()

		chevCol := pal.Accent
		if !enabled {
			chevCol = pal.Disabled
		}
		cOff := op.Offset(image.Pt(w-padH-chevPx, (h-chevPx)/2)).Push(gtx.Ops)
		drawPMIcon(gtx, "down", chevDp, chevCol)
		cOff.Pop()
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

// measurePMCheckboxWidth returns the exact minimum width needed so
// drawPMCheckbox renders its 18dp box + 10dp gap + full label with ZERO
// clipping across RU/EN, DPI, and font scale.
func measurePMCheckboxWidth(gtx layout.Context, shaper *text.Shaper, label string) int {
	boxSz := gtx.Dp(18)
	if label == "" {
		return boxSz + gtx.Dp(4)
	}
	gap := gtx.Dp(10)
	lm := measureStyledText(gtx, shaper, pmStyleTable, 1, label)
	return boxSz + gap + lm.Size.X + gtx.Dp(12)
}

// drawPMCheckbox draws an 18dp rounded checkbox matching dark & light import.png.
func drawPMCheckbox(gtx layout.Context, shaper *text.Shaper, pal theme.Palette, btn *widget.Clickable, checked bool, label string) layout.Dimensions {
	boxSz := gtx.Dp(18)
	gap := gtx.Dp(10)
	lm := measureStyledText(gtx, shaper, pmStyleTable, 1, label)
	wantW := measurePMCheckboxWidth(gtx, shaper, label)
	totalW := wantW
	if gtx.Constraints.Max.X > 0 && totalW > gtx.Constraints.Max.X {
		totalW = gtx.Constraints.Max.X
	}
	totalH := max(boxSz, lm.Size.Y) + gtx.Dp(6)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(totalW, totalH))
	return btn.Layout(cg, func(gtx layout.Context) layout.Dimensions {
		semantic.CheckBox.Add(gtx.Ops)
		semantic.SelectedOp(checked).Add(gtx.Ops)
		if label != "" {
			semantic.LabelOp(label).Add(gtx.Ops)
		}
		pointer.CursorPointer.Add(gtx.Ops)

		by := (totalH - boxSz) / 2
		rect := image.Rect(0, by, boxSz, by+boxSz)
		rad := gtx.Dp(5)
		hairline := max(1, gtx.Dp(1))
		if gtx.Focused(btn) {
			drawPMFocusRing(gtx, pal, rect, unit.Dp(5), pal.Panel)
		}
		if checked {
			drawBorderedRRect(gtx.Ops, rect, rad, hairline, pal.AccentEdge, pal.Accent)
			off := op.Offset(image.Pt(2, by+2)).Push(gtx.Ops)
			drawPMIcon(gtx, "check", unit.Dp(14), pal.InkOnAccent)
			off.Pop()
		} else {
			border := pal.Strong
			if btn.Hovered() {
				border = pal.Edge
			}
			drawBorderedRRect(gtx.Ops, rect, rad, hairline, border, pal.Deep)
		}
		if label != "" {
			off := op.Offset(image.Pt(boxSz+gap, (totalH-lm.Size.Y)/2)).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Constraints{Max: image.Pt(max(20, totalW-boxSz-gap), totalH)}
			layoutStyledText(tg, shaper, pmStyleTable, pal.Text, text.Start, 1, label)
			off.Pop()
		}
		return layout.Dimensions{Size: image.Pt(totalW, totalH)}
	})
}

// pollPMTabs drains click events for all tab buttons BEFORE any header,
// contextual actions, tab measurement, or tab content is drawn (U3), producing
// one unified active index on the very first frame without waiting for another
// pointer event or telemetry tick.
func pollPMTabs(gtx layout.Context, active int, btns []widget.Clickable) (next int, changed bool) {
	n := len(btns)
	if n == 0 {
		return active, false
	}
	if active < 0 || active >= n {
		active = 0
	}
	next = active
	for i := 0; i < n; i++ {
		if btns[i].Clicked(gtx) {
			next = i
			changed = true
		}
	}
	return next, changed
}

type tabUnderlineAnimState struct {
	startX   float32
	startW   float32
	targetX  float32
	targetW  float32
	row      int
	startAt  time.Time
	lastSeen time.Time
}

var (
	tabAnimMu  sync.Mutex
	tabAnimMap = map[*widget.Clickable]*tabUnderlineAnimState{}
)

func advanceTabUnderlineAnim(gtx layout.Context, key *widget.Clickable, targetX, targetW, row int) (x, w int) {
	if key == nil || gtx.Now.IsZero() {
		return targetX, targetW
	}
	tabAnimMu.Lock()
	defer tabAnimMu.Unlock()

	if len(tabAnimMap) > 128 {
		for k, v := range tabAnimMap {
			if gtx.Now.Sub(v.lastSeen) > 5*time.Second {
				delete(tabAnimMap, k)
			}
		}
	}

	st, ok := tabAnimMap[key]
	if !ok || st.row != row {
		tabAnimMap[key] = &tabUnderlineAnimState{
			startX:   float32(targetX),
			startW:   float32(targetW),
			targetX:  float32(targetX),
			targetW:  float32(targetW),
			row:      row,
			startAt:  gtx.Now.Add(-tabUnderlineDuration),
			lastSeen: gtx.Now,
		}
		return targetX, targetW
	}
	st.lastSeen = gtx.Now

	curVals := func(now time.Time) (float32, float32) {
		el := now.Sub(st.startAt)
		if el <= 0 {
			return st.startX, st.startW
		}
		if el >= tabUnderlineDuration {
			return st.targetX, st.targetW
		}
		t := easeOutCubic(float32(el) / float32(tabUnderlineDuration))
		return st.startX + (st.targetX-st.startX)*t, st.startW + (st.targetW-st.startW)*t
	}

	if int(math.Round(float64(st.targetX))) != targetX || int(math.Round(float64(st.targetW))) != targetW {
		cx, cw := curVals(gtx.Now)
		st.startX, st.startW = cx, cw
		st.targetX, st.targetW = float32(targetX), float32(targetW)
		st.startAt = gtx.Now
	}

	if gtx.Now.Sub(st.startAt) < tabUnderlineDuration {
		gtx.Execute(op.InvalidateCmd{})
	}
	cx, cw := curVals(gtx.Now)
	return int(math.Round(float64(cx))), max(4, int(math.Round(float64(cw))))
}

// drawPMTabs draws horizontal underline tabs matching servers.png / routes.png / settings.png.
// Events are processed BEFORE measuring and drawing so bold label, underline,
// semantic.SelectedOp, and caller content all reflect the newly clicked tab in
// the very first frame (U3), while the 2dp accent underline glides smoothly
// (~130ms ease-out) between tabs.
func drawPMTabs(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	labels []string,
	active int,
	btns []widget.Clickable,
) (clicked int, dims layout.Dimensions) {
	clicked = -1
	w := gtx.Constraints.Max.X
	hairline := max(1, gtx.Dp(1))

	n := min(len(labels), len(btns))
	if n == 0 {
		h := gtx.Dp(38)
		fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), pal.Line)
		return clicked, layout.Dimensions{Size: image.Pt(w, h)}
	}

	if next, changed := pollPMTabs(gtx, active, btns[:n]); changed {
		active = next
		clicked = next
	}
	if active < 0 || active >= n {
		active = 0
	}

	widths := make([]int, n)
	sumW := 0
	for i := 0; i < n; i++ {
		st := pmStyleTable
		if i == active {
			st = pmStyleTableBold
		}
		m := measureStyledText(gtx, shaper, st, 1, labels[i])
		tw := m.Size.X + gtx.Dp(4)
		if w > 0 && tw > w {
			tw = w
		}
		widths[i] = tw
		sumW += tw
	}

	gap := gtx.Dp(24)
	rowH := gtx.Dp(38)
	if w > 0 && sumW+gap*(n-1) > w {
		tightGap := gtx.Dp(12)
		if sumW+tightGap*(n-1) <= w {
			gap = tightGap
		} else {
			// Wrap overflowing tabs onto additional rows so every tab remains reachable on narrow windows.
			gap = gtx.Dp(16)
			rowH = gtx.Dp(32)
		}
	}

	x := 0
	row := 0
	activeX, activeW, activeRow := 0, widths[0], 0
	for i := 0; i < n; i++ {
		isAct := i == active
		st := pmStyleTable
		col := pal.Muted
		if isAct {
			st = pmStyleTableBold
			col = pal.Text
		}
		tabW := widths[i]
		if w > 0 && x+tabW > w && x > 0 {
			row++
			x = 0
		}
		if isAct {
			activeX, activeW, activeRow = x, tabW, row
		}
		rowY := row * rowH
		tOff := op.Offset(image.Pt(x, rowY)).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Exact(image.Pt(tabW, rowH))
		btns[i].Layout(tg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(isAct).Add(gtx.Ops)
			semantic.LabelOp(labels[i]).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			if gtx.Focused(&btns[i]) {
				drawPMFocusRing(gtx, pal, image.Rect(0, 0, tabW, rowH-hairline), unit.Dp(6), pal.Bg)
			}
			c := col
			if !isAct && btns[i].Hovered() {
				c = pal.Text
			}
			topPad := gtx.Dp(4)
			if rowH < gtx.Dp(36) {
				topPad = gtx.Dp(2)
			}
			off := op.Offset(image.Pt(0, topPad)).Push(gtx.Ops)
			layoutStyledText(gtx, shaper, st, c, text.Start, 1, labels[i])
			off.Pop()
			return layout.Dimensions{Size: image.Pt(tabW, rowH)}
		})
		tOff.Pop()
		x += tabW + gap
	}
	numRows := row + 1
	totalH := numRows * rowH
	for r := 0; r < numRows; r++ {
		ry := (r + 1) * rowH
		fillRect(gtx.Ops, image.Rect(0, ry-hairline, w, ry), pal.Line)
	}
	// Smoothly animated active tab underline drawn above row divider.
	barH := max(2, gtx.Dp(2))
	ux, uw := advanceTabUnderlineAnim(gtx, &btns[0], activeX, activeW, activeRow)
	uy := (activeRow + 1) * rowH
	fillRect(gtx.Ops, image.Rect(ux, uy-barH, ux+uw, uy), pal.Accent)
	return clicked, layout.Dimensions{Size: image.Pt(w, totalH)}
}

// measurePMModeTrackWidth computes the natural horizontal width of the 3-segment
// mode track for the active locale and font scale so callers only wrap when
// actual content width requires it (U5).
func measurePMModeTrackWidth(gtx layout.Context, shaper *text.Shaper, labels [3]string) int {
	pad := gtx.Dp(ModeTrackPad)
	sumW := 0
	for i := 0; i < 3; i++ {
		m := measureStyledText(gtx, shaper, pmStyleButtonSec, 1, labels[i])
		sumW += m.Size.X + gtx.Dp(28)
	}
	return max(sumW+2*pad, gtx.Dp(ModeTrackW))
}

// drawPMModeTrack draws the single 3-segment sliding mode track bound to pal.
func drawPMModeTrack(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	labels [3]string,
	active int,
	animPos float32, // 0..2 smoothly interpolated active index
	btns *[3]widget.Clickable,
	enabled bool,
) layout.Dimensions {
	pad := gtx.Dp(ModeTrackPad)
	h := gtx.Dp(ModeTrackH)
	rad := gtx.Dp(ButtonRadius)
	thumbRad := gtx.Dp(ModeThumbRad)
	hairline := max(1, gtx.Dp(1))

	var widths [3]int
	var sumW int
	for i := 0; i < 3; i++ {
		m := measureStyledText(gtx, shaper, pmStyleButtonSec, 1, labels[i])
		widths[i] = m.Size.X + gtx.Dp(28)
		sumW += widths[i]
	}
	availW := gtx.Constraints.Max.X
	trackW := max(sumW+2*pad, gtx.Dp(ModeTrackW))
	if availW > 0 && trackW > availW {
		trackW = availW
		innerAvail := max(60, trackW-2*pad)
		if sumW > 0 {
			used := 0
			for i := 0; i < 3; i++ {
				if i == 2 {
					widths[i] = max(20, innerAvail-used)
				} else {
					widths[i] = max(20, widths[i]*innerAvail/sumW)
					used += widths[i]
				}
			}
		}
	} else {
		extra := (trackW - 2*pad) - sumW
		if extra > 0 {
			for i := 0; i < 3; i++ {
				widths[i] += extra / 3
			}
			widths[1] += extra % 3
		}
	}

	var segX [3]int
	curX := pad
	for i := 0; i < 3; i++ {
		segX[i] = curX
		curX += widths[i]
	}

	box := image.Rect(0, 0, trackW, h)
	drawBorderedRRect(gtx.Ops, box, rad, hairline, pal.Strong, pal.Deep)

	pos := animPos
	if pos < 0 {
		pos = 0
	} else if pos > 2 {
		pos = 2
	}
	lo := int(math.Floor(float64(pos)))
	hi := min(2, lo+1)
	frac := pos - float32(lo)
	thumbX := int(math.Round(float64(segX[lo])*(1-float64(frac)) + float64(segX[hi])*float64(frac)))
	thumbW := int(math.Round(float64(widths[lo])*(1-float64(frac)) + float64(widths[hi])*float64(frac)))
	thumbRect := image.Rect(thumbX, pad, thumbX+thumbW, h-pad)
	if enabled {
		drawGradBorderedRRect(gtx.Ops, thumbRect, thumbRad, hairline, pal.Edge, pal.ActiveTop, pal.ActiveBottom)
	} else {
		drawBorderedRRect(gtx.Ops, thumbRect, thumbRad, hairline, pal.Line, pal.Raised)
	}

	for i := 0; i < 3; i++ {
		off := op.Offset(image.Pt(segX[i], pad)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(widths[i], h-2*pad))
		btns[i].Layout(sg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(i == active).Add(gtx.Ops)
			semantic.LabelOp(labels[i]).Add(gtx.Ops)
			if enabled {
				pointer.CursorPointer.Add(gtx.Ops)
			}
			st := pmStyleButtonSec
			col := pal.Muted
			if i == active {
				st = pmStyleTableBold
				col = pal.Text
			} else if enabled && btns[i].Hovered() {
				col = pal.Text
			}
			if !enabled {
				col = pal.Disabled
			}
			if gtx.Focused(&btns[i]) {
				drawPMFocusRing(gtx, pal, image.Rect(0, 0, widths[i], h-2*pad), ModeThumbRad, pal.Deep)
			}
			lm := measureStyledText(gtx, shaper, st, 1, labels[i])
			lx := max(2, (widths[i]-lm.Size.X)/2)
			ly := max(0, (h-2*pad-lm.Size.Y)/2)
			lo2 := op.Offset(image.Pt(lx, ly)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(max(12, widths[i]-4), h-2*pad)}
			layoutStyledText(lg, shaper, st, col, text.Start, 1, labels[i])
			lo2.Pop()
			return layout.Dimensions{Size: image.Pt(widths[i], h-2*pad)}
		})
		off.Pop()
	}

	return layout.Dimensions{Size: image.Pt(trackW, h)}
}

// drawPMThemeSegmented draws the 2-segment sliding control (Dark / Light)
// matching the mode track design system for Settings -> General -> Appearance -> Theme (T01).
func drawPMThemeSegmented(
	gtx layout.Context,
	shaper *text.Shaper,
	pal theme.Palette,
	labels [2]string,
	active int,
	animPos float32, // 0..1 smoothly interpolated active index
	btns *[2]widget.Clickable,
) layout.Dimensions {
	pad := gtx.Dp(ModeTrackPad)
	h := gtx.Dp(38)
	rad := gtx.Dp(InputRadius)
	thumbRad := gtx.Dp(8)
	hairline := max(1, gtx.Dp(1))

	var widths [2]int
	maxSeg := gtx.Dp(92)
	for i := 0; i < 2; i++ {
		m := measureStyledText(gtx, shaper, pmStyleButtonSec, 1, labels[i])
		w := m.Size.X + gtx.Dp(26)
		if w > maxSeg {
			maxSeg = w
		}
	}
	widths[0], widths[1] = maxSeg, maxSeg
	trackW := widths[0] + widths[1] + 2*pad
	if gtx.Constraints.Max.X > 0 && trackW > gtx.Constraints.Max.X {
		trackW = gtx.Constraints.Max.X
		half := max(48, (trackW-2*pad)/2)
		widths[0] = half
		widths[1] = max(48, trackW-2*pad-half)
	}
	segX := [2]int{pad, pad + widths[0]}

	box := image.Rect(0, 0, trackW, h)
	drawBorderedRRect(gtx.Ops, box, rad, hairline, pal.Strong, pal.Deep)

	pos := clampFloat32(animPos, 0, 1)
	thumbX := int(math.Round(float64(segX[0])*(1-float64(pos)) + float64(segX[1])*float64(pos)))
	thumbW := int(math.Round(float64(widths[0])*(1-float64(pos)) + float64(widths[1])*float64(pos)))
	thumbRect := image.Rect(thumbX, pad, thumbX+thumbW, h-pad)
	drawGradBorderedRRect(gtx.Ops, thumbRect, thumbRad, hairline, pal.Edge, pal.ActiveTop, pal.ActiveBottom)

	for i := 0; i < 2; i++ {
		off := op.Offset(image.Pt(segX[i], pad)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(widths[i], h-2*pad))
		btns[i].Layout(sg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(i == active).Add(gtx.Ops)
			semantic.LabelOp(labels[i]).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			st := pmStyleButtonSec
			col := pal.Muted
			if i == active {
				st = pmStyleTableBold
				col = pal.Text
			} else if btns[i].Hovered() {
				col = pal.Text
			}
			if gtx.Focused(&btns[i]) {
				drawPMFocusRing(gtx, pal, image.Rect(0, 0, widths[i], h-2*pad), unit.Dp(8), pal.Deep)
			}
			lm := measureStyledText(gtx, shaper, st, 1, labels[i])
			lx := max(2, (widths[i]-lm.Size.X)/2)
			ly := max(0, (h-2*pad-lm.Size.Y)/2)
			lo2 := op.Offset(image.Pt(lx, ly)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(max(12, widths[i]-4), h-2*pad)}
			layoutStyledText(lg, shaper, st, col, text.Start, 1, labels[i])
			lo2.Pop()
			return layout.Dimensions{Size: image.Pt(widths[i], h-2*pad)}
		})
		off.Pop()
	}

	return layout.Dimensions{Size: image.Pt(trackW, h)}
}

// drawPMIcon delegates directly to internal/gui/icons (all 42 exact design-handoff SVGs).
func drawPMIcon(gtx layout.Context, name string, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return icons.Draw(gtx, icons.ID(name), size, col)
}

// drawRRectStroke draws a true hollow rounded-rectangle outline without filling
// the interior (safe over translucent fills and underlying content).
func drawRRectStroke(ops *op.Ops, r image.Rectangle, rad int, strokeW float32, col color.NRGBA) {
	if r.Empty() || col.A == 0 || strokeW <= 0 {
		return
	}
	rr := clip.UniformRRect(r, rad)
	paint.FillShape(ops, col, clip.Stroke{Path: rr.Path(ops), Width: strokeW}.Op())
}

// drawTopographyBg delegates directly to internal/gui/icons.DrawTopographyForPalette.
func drawTopographyBg(gtx layout.Context, pal theme.Palette, r image.Rectangle) {
	if r.Dx() < 120 || r.Dy() < 60 {
		return
	}
	off := op.Offset(r.Min).Push(gtx.Ops)
	icons.DrawTopographyForPalette(gtx, r.Size(), pal)
	off.Pop()
}

// =============================================================================
// Unified Top-Level Animated Dropdown Overlay (LMB Outside Dismiss + Zero Clip)
// =============================================================================

func (u *UI) closeAllPopups() {
	u.openDropdownID = ""
	u.pendingDropdown = nil
	u.overview.profileMenuOpen = false
	u.overview.profileCardOpen = false
	if u.dock != nil {
		u.dock.menuOpen = ""
		u.dock.ctxOpen = false
	}
	u.profilesPage.ruleSetMenuOpen = false
	u.profilesPage.addServerOpen = false
	u.closeRoutesDropdowns()
}

func (u *UI) toggleDropdown(id string, now time.Time) {
	if u.openDropdownID == id {
		u.openDropdownID = ""
		u.nav.invalidatePending = true
		return
	}
	u.closeAllPopups()
	u.openDropdownID = id
	u.dropdownOpenedAt = now
	u.nav.invalidatePending = true
}

func (u *UI) registerDropdownOverlay(id string, anchorPageRect image.Rectangle, alignRight bool, minWidth int, items []pmDropdownItem) {
	if u.openDropdownID != id || len(items) == 0 {
		return
	}
	u.pendingDropdown = &pmDropdownOverlaySpec{
		id:         id,
		anchorWin:  anchorPageRect.Add(image.Pt(u.pageOriginX, 0)),
		alignRight: alignRight,
		minWidth:   minWidth,
		items:      items,
	}
}

func (u *UI) registerDropdownOverlayWin(id string, anchorWinRect image.Rectangle, alignRight bool, minWidth int, items []pmDropdownItem) {
	if u.openDropdownID != id || len(items) == 0 {
		return
	}
	u.pendingDropdown = &pmDropdownOverlaySpec{
		id:         id,
		anchorWin:  anchorWinRect,
		alignRight: alignRight,
		minWidth:   minWidth,
		items:      items,
	}
}

func (u *UI) layoutRegisteredDropdownOverlay(gtx layout.Context) bool {
	spec := u.pendingDropdown
	if spec == nil || len(spec.items) == 0 {
		return false
	}
	winW := gtx.Constraints.Max.X
	winH := gtx.Constraints.Max.Y
	if winW <= 0 || winH <= 0 {
		return false
	}

	// 1. Full-window transparent LMB/RMB dismiss backdrop behind the floating menu.
	if drawPopupDismissBackdrop(gtx, image.Rect(0, 0, winW, winH), &u.dropdownDismissTag, func() {
		if u.openDropdownID == "routes-catchall" {
			u.routesPage.openCatchAllMenu = false
		}
		u.openDropdownID = ""
		u.pendingDropdown = nil
	}) {
		u.nav.invalidatePending = true
		return false
	}

	// Ensure per-item clickables exist.
	for len(u.dropdownClicks) < len(spec.items) {
		u.dropdownClicks = append(u.dropdownClicks, widget.Clickable{})
	}

	// 2. Auto-measure width from the widest actual item text so labels NEVER truncate!
	hairline := max(1, gtx.Dp(1))
	pad := gtx.Dp(6)
	itemH := gtx.Dp(34)
	checkSpace := gtx.Dp(22)
	maxTextW := 0
	hasAnySelected := false
	for _, it := range spec.items {
		if it.Selected {
			hasAnySelected = true
		}
		m := measureStyledText(gtx, u.shaper, pmStyleTable, 1, it.Label)
		if m.Size.X > maxTextW {
			maxTextW = m.Size.X
		}
	}
	extraRight := gtx.Dp(28)
	if hasAnySelected {
		extraRight += checkSpace
	}
	menuW := max(spec.minWidth, maxTextW+2*pad+extraRight)
	maxMenuW := max(gtx.Dp(120), winW-gtx.Dp(24))
	if menuW > maxMenuW {
		menuW = maxMenuW
	}

	maxVis := min(len(spec.items), 8)
	menuH := maxVis*itemH + 2*pad
	if menuH > winH-gtx.Dp(56) {
		menuH = max(itemH+2*pad, winH-gtx.Dp(56))
	}

	// 3. Position below anchor (or flip above if near bottom edge), clamped inside window.
	mx := spec.anchorWin.Min.X
	if spec.alignRight {
		mx = spec.anchorWin.Max.X - menuW
	}
	mx = clampInt(mx, gtx.Dp(12), max(gtx.Dp(12), winW-menuW-gtx.Dp(12)))

	my := spec.anchorWin.Max.Y + gtx.Dp(4)
	slideSign := -1 // slides gently down into place
	if my+menuH > winH-gtx.Dp(12) && spec.anchorWin.Min.Y-menuH-gtx.Dp(4) >= gtx.Dp(42) {
		my = spec.anchorWin.Min.Y - menuH - gtx.Dp(4)
		slideSign = 1 // slides gently up into place
	}
	my = clampInt(my, gtx.Dp(42), max(gtx.Dp(42), winH-menuH-gtx.Dp(12)))

	// 4. Smooth 120ms ease-out fade + 6dp slide-in animation.
	prog := popupAnimProgress(gtx, u.dropdownOpenedAt, u.ReducedMotion || u.prefs.Shoroh.ReducedMotion)
	slideY := int(math.Round(float64(slideSign) * float64(1-prog) * float64(gtx.Dp(6))))
	mRect := image.Rect(mx, my+slideY, mx+menuW, my+slideY+menuH)

	// Subtle outer shadow ring for floating depth.
	shadowCol := color.NRGBA{R: 0, G: 0, B: 0, A: uint8(math.Round(72 * float64(prog)))}
	if u.pal.IsLight {
		shadowCol = color.NRGBA{R: 28, G: 22, B: 16, A: uint8(math.Round(36 * float64(prog)))}
	}
	fillRRect(gtx.Ops, image.Rect(mRect.Min.X-1, mRect.Min.Y+2, mRect.Max.X+1, mRect.Max.Y+4), gtx.Dp(InputRadius)+1, shadowCol)
	drawBorderedRRect(gtx.Ops, mRect, gtx.Dp(InputRadius), hairline, scaleAlpha(u.pal.Strong, prog), scaleAlpha(u.pal.Raised, prog))

	// 5. Render clickable items inside vertical list.
	innerRect := image.Rect(mRect.Min.X+pad, mRect.Min.Y+pad, mRect.Max.X-pad, mRect.Max.Y-pad)
	cl := clip.Rect(innerRect).Push(gtx.Ops)
	ioff := op.Offset(innerRect.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(innerRect.Size())
	u.dropdownList.Layout(lg, len(spec.items), func(gtx layout.Context, i int) layout.Dimensions {
		it := spec.items[i]
		btn := &u.dropdownClicks[i]
		if !it.Disabled && btn.Clicked(gtx) {
			u.openDropdownID = ""
			u.pendingDropdown = nil
			u.nav.invalidatePending = true
			if it.OnSelect != nil {
				it.OnSelect()
			}
		}
		rw := innerRect.Dx()
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(rw, itemH))
		return btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.SelectedOp(it.Selected).Add(gtx.Ops)
			semantic.LabelOp(it.Label).Add(gtx.Ops)
			if !it.Disabled {
				pointer.CursorPointer.Add(gtx.Ops)
			}
			if !it.Disabled && (btn.Hovered() || it.Selected) {
				bg := u.pal.Hover
				if it.Selected && !btn.Hovered() {
					bg = u.pal.Selected
				}
				fillRRect(gtx.Ops, image.Rect(0, 0, rw, itemH), gtx.Dp(8), scaleAlpha(bg, prog))
			}
			txtCol := u.pal.Text
			if it.Disabled {
				txtCol = u.pal.Disabled
			} else if it.Danger {
				txtCol = u.pal.Error
			} else if it.Selected {
				txtCol = u.pal.Accent
			}
			st := pmStyleTable
			if it.Selected {
				st = pmStyleTableBold
			}
			txtCol = scaleAlpha(txtCol, prog)
			textMaxW := rw - gtx.Dp(20)
			if hasAnySelected {
				textMaxW -= checkSpace
			}
			tm := measureStyledText(gtx, u.shaper, st, 1, it.Label)
			lo := op.Offset(image.Pt(gtx.Dp(10), max(0, (itemH-tm.Size.Y)/2))).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Constraints{Max: image.Pt(max(24, textMaxW), itemH)}
			layoutStyledText(tg, u.shaper, st, txtCol, text.Start, 1, it.Label)
			lo.Pop()

			if it.Selected {
				iconDp := unit.Dp(14)
				iconPx := gtx.Dp(iconDp)
				co := op.Offset(image.Pt(rw-gtx.Dp(10)-iconPx, (itemH-iconPx)/2)).Push(gtx.Ops)
				drawPMIcon(gtx, "check", iconDp, scaleAlpha(u.pal.Accent, prog))
				co.Pop()
			}
			return layout.Dimensions{Size: image.Pt(rw, itemH)}
		})
	})
	ioff.Pop()
	cl.Pop()

	return prog < 1
}
