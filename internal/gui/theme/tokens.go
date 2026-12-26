// Package theme defines exact design tokens, typography styles, layout metrics,
// motion curves, and number formatters from design-handoff/ui/tokens.json and
// design-handoff/02-design.md ("Obsidian, bone, cream").
package theme

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"

	"github.com/dracula-q/protoM-client/internal/gui/fonts"
)

// Exact sRGB color tokens from design-handoff/ui/tokens.json and 02-design.md.
var (
	// 1.1 Surface hierarchy (back to front)
	Bg       = color.NRGBA{R: 0x0A, G: 0x0A, B: 0x0A, A: 0xFF} // #0A0A0A window bg, header, sidebar
	Deep     = color.NRGBA{R: 0x06, G: 0x06, B: 0x06, A: 0xFF} // #060606 wells, fields, mode track
	Panel    = color.NRGBA{R: 0x11, G: 0x11, B: 0x11, A: 0xFF} // #111111 panels, cards
	Raised   = color.NRGBA{R: 0x16, G: 0x16, B: 0x16, A: 0xFF} // #161616 raised layer, disabled fill
	Hover    = color.NRGBA{R: 0x1C, G: 0x1C, B: 0x1C, A: 0xFF} // #1C1C1C row/surface hover
	Selected = color.NRGBA{R: 0x23, G: 0x23, B: 0x23, A: 0xFF} // #232323 selected item

	// 1.2 Lines & borders (1dp hairlines)
	Hair   = color.NRGBA{R: 0x1F, G: 0x1F, B: 0x1F, A: 0xFF} // #1F1F1F subtle divider
	Line   = color.NRGBA{R: 0x2A, G: 0x2A, B: 0x2A, A: 0xFF} // #2A2A2A panel/default border
	Strong = color.NRGBA{R: 0x3A, G: 0x3A, B: 0x3A, A: 0xFF} // #3A3A3A control/input/track border, grid
	Edge   = color.NRGBA{R: 0x4A, G: 0x4A, B: 0x4A, A: 0xFF} // #4A4A4A active mode edge, hover border

	// 1.3 Text (bone scale)
	Text        = color.NRGBA{R: 0xF2, G: 0xF0, B: 0xEB, A: 0xFF} // #F2F0EB primary text
	Muted       = color.NRGBA{R: 0xA8, G: 0xA4, B: 0x9C, A: 0xFF} // #A8A49C secondary text
	Axis        = color.NRGBA{R: 0x99, G: 0x95, B: 0x8E, A: 0xFF} // #99958E chart axes
	Disabled    = color.NRGBA{R: 0x77, G: 0x73, B: 0x6C, A: 0xFF} // #77736C disabled controls/text
	InkOnAccent = color.NRGBA{R: 0x0A, G: 0x0A, B: 0x0A, A: 0xFF} // #0A0A0A ink on cream accent

	// 1.4 Cream accent & interactive surfaces
	Accent      = color.NRGBA{R: 0xEA, G: 0xE3, B: 0xD2, A: 0xFF} // #EAE3D2 cream accent, RX, active dot
	Highlight   = color.NRGBA{R: 0xF7, G: 0xF3, B: 0xEA, A: 0xFF} // #F7F3EA light bevel, primary hover fill
	AccentHover = color.NRGBA{R: 0xF1, G: 0xEB, B: 0xDD, A: 0xFF} // #F1EBDD primary button top gradient stop
	AccentPress = color.NRGBA{R: 0xDD, G: 0xD3, B: 0xBE, A: 0xFF} // #DDD3BE primary button pressed fill
	AccentEdge  = color.NRGBA{R: 0xC2, G: 0xB8, B: 0x9F, A: 0xFF} // #C2B89F primary button border

	// 1.5 Telemetry, log levels, mascot & contour tokens
	Rx          = Accent                                          // #EAE3D2 receive series
	Tx          = color.NRGBA{R: 0xE8, G: 0x9B, B: 0x72, A: 0xFF} // #E89B72 transmit series
	Info        = color.NRGBA{R: 0x8B, G: 0xD6, B: 0x9A, A: 0xFF} // #8BD69A INFO level
	Debug       = color.NRGBA{R: 0xC6, G: 0xAF, B: 0xE8, A: 0xFF} // #C6AFE8 DEBUG level
	Warn        = color.NRGBA{R: 0xF2, G: 0xCE, B: 0x68, A: 0xFF} // #F2CE68 WARN level
	Error       = color.NRGBA{R: 0xFF, G: 0x82, B: 0x78, A: 0xFF} // #FF8278 ERROR level / field error
	Scarf       = color.NRGBA{R: 0xB9, G: 0x4C, B: 0x19, A: 0xFF} // #B94C19 Shoroh scarf rust
	Contour     = color.NRGBA{R: 0x4D, G: 0x3D, B: 0x2D, A: 0xFF} // #4D3D2D warm contour foreground lines
	ContourDeep = color.NRGBA{R: 0x30, G: 0x27, B: 0x1F, A: 0xFF} // #30271F warm contour background lines

	// 1.6 Control vertical gradient stops (02-design.md & ui/controls/*.svg)
	BtnPrimaryTop      = AccentHover                                     // #F1EBDD
	BtnPrimaryBottom   = Accent                                          // #EAE3D2
	BtnSecondaryTop    = color.NRGBA{R: 0x22, G: 0x22, B: 0x22, A: 0xFF} // #222222
	BtnSecondaryBottom = color.NRGBA{R: 0x15, G: 0x15, B: 0x15, A: 0xFF} // #151515
	ActiveTop          = color.NRGBA{R: 0x30, G: 0x30, B: 0x2F, A: 0xFF} // #30302F
	ActiveBottom       = color.NRGBA{R: 0x21, G: 0x21, B: 0x20, A: 0xFF} // #212120

	// Legacy compatibility aliases preserved for smooth migration.
	BgBase    = Bg
	BgSunken  = Deep
	SurfaceS1 = Panel
	SurfaceS2 = Raised
	SurfaceS3 = Hover
	SurfaceS4 = Selected

	LineSubtle    = Hair
	LineDefault   = Line
	LineHighlight = color.NRGBA{R: 0x2E, G: 0x2E, B: 0x2E, A: 0xFF}
	LineStrong    = Strong
	LineHover     = Edge

	TextPrimary   = Text
	TextSecondary = Muted
	TextTertiary  = Axis
	TextDisabled  = Disabled
	TextOnAccent  = InkOnAccent

	AccentBase      = Accent
	AccentPressed   = AccentPress
	AccentHighlight = Highlight

	StatusOK            = Accent
	StatusWarning       = Warn
	StatusDanger        = Error
	StatusDangerLine    = color.NRGBA{R: 0x42, G: 0x26, B: 0x1F, A: 0xFF}
	StatusDangerHover   = color.NRGBA{R: 0x20, G: 0x15, B: 0x12, A: 0xFF}
	StatusDangerPressed = color.NRGBA{R: 0x2B, G: 0x1B, B: 0x16, A: 0xFF}
	StatusUnknown       = Disabled

	OverlayScrim = color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xB8} // 72% flat black
)

// Opacity tokens.
const (
	OpacityDisabled     = 0.40
	OpacityLEDStopping  = 0.40
	OpacityScrim        = 0.72
	OpacityKeyHintGlyph = 0.55
)

// WithAlpha multiplies c's alpha channel by a in [0, 1].
func WithAlpha(c color.NRGBA, a float32) color.NRGBA {
	if a <= 0 {
		return color.NRGBA{R: c.R, G: c.G, B: c.B, A: 0}
	}
	if a >= 1 {
		return c
	}
	out := c
	out.A = uint8(math.Round(float64(c.A) * float64(a)))
	return out
}

// LerpColor linearly interpolates between two NRGBA colors in sRGB space for t in [0, 1].
func LerpColor(a, b color.NRGBA, t float32) color.NRGBA {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	lerp := func(x, y uint8) uint8 {
		return uint8(math.Round(float64(x) + (float64(y)-float64(x))*float64(t)))
	}
	return color.NRGBA{
		R: lerp(a.R, b.R),
		G: lerp(a.G, b.G),
		B: lerp(a.B, b.B),
		A: lerp(a.A, b.A),
	}
}

// Spacing scale (strictly 4dp grid values from design-handoff/ui/tokens.json).
const (
	Space0  unit.Dp = 0
	Space2  unit.Dp = 2
	Space4  unit.Dp = 4
	Space8  unit.Dp = 8
	Space12 unit.Dp = 12
	Space16 unit.Dp = 16
	Space20 unit.Dp = 20
	Space24 unit.Dp = 24
	Space32 unit.Dp = 32
	Space40 unit.Dp = 40
	Space48 unit.Dp = 48
	Space64 unit.Dp = 64

	PageMargin    unit.Dp = 24
	GutterDesktop unit.Dp = 24
	Inset         unit.Dp = 20
	PanelInset    unit.Dp = 20
	CellGap       unit.Dp = 12
)

// Corner radii tokens (tokens.json & 02-design.md).
const (
	RadiusNone         unit.Dp = 0
	RadiusXS           unit.Dp = 2
	RadiusSM           unit.Dp = 4
	RadiusSegment      unit.Dp = 6
	RadiusMD           unit.Dp = 8
	ToolRadius         unit.Dp = 10
	SelectedModeRadius unit.Dp = 10
	RadiusLG           unit.Dp = 12
	FieldRadius        unit.Dp = 12
	SwitchRadius       unit.Dp = 12
	ButtonRadius       unit.Dp = 14
	NavRowRadius       unit.Dp = 14
	ModeTrackRadius    unit.Dp = 14
	CardRadius         unit.Dp = 16
)

// Border, chart, and icon stroke widths (tokens.json & 02-design.md).
const (
	BorderHairline       unit.Dp = 1
	FocusRingWidth       unit.Dp = 2
	FocusRingOffset      unit.Dp = 2
	ProgressHeight       unit.Dp = 2
	ActiveBarWidth       unit.Dp = 3
	ActiveBarHeight      unit.Dp = 28
	ActiveBarRadius      unit.Dp = 2
	BannerBarWidth       unit.Dp = 2
	StatusRingWidth      unit.Dp = 1
	IconSize             unit.Dp = 20
	NavIconSize          unit.Dp = 22
	ToolIconSize         unit.Dp = 18
	WindowIconSize       unit.Dp = 18
	IconViewBoxDp        float32 = 24.0
	IconStrokeWidthDp    float32 = 1.75
	IconDotStrokeWidthDp float32 = 3.4
	CheckboxStrokeDp     float32 = 1.75
	ChartLineWidthDp     float32 = 1.65
	ChartGridWidthDp     float32 = 1.0
	ChartGridDashOnDp    float32 = 2.0
	ChartGridDashOffDp   float32 = 5.0
	ChartEndDotSize      unit.Dp = 6
	TopographyStrokeDp   float32 = 0.85
)

// Desktop & Android component and layout metrics (tokens.json & 02-design.md).
const (
	WindowTitle               = "protoM"
	WindowWidth       unit.Dp = 1440
	WindowHeight      unit.Dp = 900
	CompactWindowW    unit.Dp = 440
	CompactWindowH    unit.Dp = 680
	WindowMinW        unit.Dp = 400
	WindowMinH        unit.Dp = 600
	BreakpointWide    unit.Dp = 1280
	BreakpointMedium  unit.Dp = 960
	MinChartWidth     unit.Dp = 340
	MinTableWidth     unit.Dp = 360
	MinStatsWidth     unit.Dp = 260
	SplitterHitMin    unit.Dp = 8

	// Frameless window chrome (02-design.md: 38dp top drag strip, 3x 46x38 buttons)
	DragStripHeight unit.Dp = 38
	WindowBtnWidth  unit.Dp = 46
	WindowBtnHeight unit.Dp = 38

	// Navigation sidebar (02-design.md: 240dp full, 72dp compact, 216x48 row step 56 inset 12)
	Sidebar            unit.Dp = 240
	SidebarWidth       unit.Dp = 240
	CompactSidebar     unit.Dp = 72
	CompactSidebarW    unit.Dp = 72
	SidebarInset       unit.Dp = 12
	NavRow             unit.Dp = 48
	NavRowHeight       unit.Dp = 48
	NavRowWidth        unit.Dp = 216
	NavRowStep         unit.Dp = 56
	ContentStartX      unit.Dp = 264
	WorkspaceTopY      unit.Dp = 234

	// Default overview dock panel geometry at 1440x900
	DefaultChartsWidth       unit.Dp = 740
	DefaultStatsWidth        unit.Dp = 400
	DefaultTopPairHeight     unit.Dp = 326
	DefaultConnectionsWidth  unit.Dp = 570
	DefaultLogsWidth         unit.Dp = 570
	DefaultBottomPairHeight  unit.Dp = 304
	OverviewShorohSize       unit.Dp = 183
	OverviewTopographyWidth  unit.Dp = 444
	OverviewTopographyHeight unit.Dp = 160

	// Controls: buttons, tools, inputs, switches, mode track
	Button              unit.Dp = 44
	ButtonHeight        unit.Dp = 44
	ButtonPrimaryWidth  unit.Dp = 176
	Tool                unit.Dp = 32
	ToolSize            unit.Dp = 32
	FieldHeight         unit.Dp = 44
	FieldPaddingH       unit.Dp = 14
	SwitchWidth         unit.Dp = 42
	SwitchHeight        unit.Dp = 24
	SwitchThumbSize     unit.Dp = 18
	SwitchPadding       unit.Dp = 3
	ModeTrackWidth      unit.Dp = 365
	ModeTrackHeight     unit.Dp = 44
	ModePadding         unit.Dp = 4
	ModeIndicatorHeight unit.Dp = 36

	// Android reference tokens from tokens.json & 02-design.md
	AndroidBaseWidth  unit.Dp = 412
	AndroidBaseHeight unit.Dp = 892
	AndroidTouch      unit.Dp = 48
	AndroidPadding    unit.Dp = 16

	// Legacy layout dimensions preserved for compilation compatibility during migration.
	ContentMaxW        unit.Dp = 440
	TopBarHeight       unit.Dp = 52
	DividerHeight      unit.Dp = 1
	BannerMinHeight    unit.Dp = 44
	BannerPaddingH     unit.Dp = 16
	HeroHeight         unit.Dp = 384
	TelemetryRowHeight unit.Dp = 36
	TelemetryPaddingV  unit.Dp = 8
	TelemetryHeight    unit.Dp = 161
	FooterHeight       unit.Dp = 36

	SheetDesktopTop   unit.Dp = 52
	SheetHeaderHeight unit.Dp = 52
	SheetTopRadius    unit.Dp = 12

	ConnectKeyHeight   unit.Dp = 64
	ConnectKeyRadius   unit.Dp = 14
	ConnectKeyLEDSize  unit.Dp = 6
	ConnectKeyLEDInset unit.Dp = 20
	ConnectKeyPressY   unit.Dp = 1
	ConnectKeyHint     string  = "↵"

	SegmentedHeight unit.Dp = 44
	SegmentedPad    unit.Dp = 4
	SegmentHeight   unit.Dp = 36
	SegmentedRadius unit.Dp = 14
	SegmentRadius   unit.Dp = 10

	ButtonSmallHeight   unit.Dp = 44
	ButtonSmallRadius   unit.Dp = 14
	ButtonSmallPadH     unit.Dp = 16
	ButtonOutlineHeight unit.Dp = 44
	ButtonOutlineRadius unit.Dp = 14
	ButtonOutlinePadH   unit.Dp = 16
	ButtonGhostHeight   unit.Dp = 32
	ButtonGhostRadius   unit.Dp = 10
	ButtonGhostPadH     unit.Dp = 12
	ButtonDestructH     unit.Dp = 32
	TouchTargetDesktop  unit.Dp = 32

	ProfileRowHeight unit.Dp = 56
	ProfileRowDot    unit.Dp = 6
	OverflowBtnSize  unit.Dp = 32
	ServerRowHeight  unit.Dp = 48
	ServerRowDot     unit.Dp = 6
	ServerActiveBarH unit.Dp = 24
	PasteFieldMinH   unit.Dp = 88
	PasteFieldPad    unit.Dp = 14
	InputHeight      unit.Dp = 44
	InputPadH        unit.Dp = 14
	CheckboxSize     unit.Dp = 18
	StatusDotHero    unit.Dp = 8
	StatusDotTopBar  unit.Dp = 8
	StatusDotRow     unit.Dp = 6
	ReportWellPadH   unit.Dp = 16
	ReportWellPadV   unit.Dp = 12
	ReportWellMaxH   unit.Dp = 280
	CounterColumnGap unit.Dp = 24
)

// Legacy Hero Y-offsets preserved for compilation compatibility during migration.
const (
	HeroOverlineY    unit.Dp = 32
	HeroTitleRowY    unit.Dp = 50
	HeroSegmentedY   unit.Dp = 96
	HeroConnectKeyY  unit.Dp = 156
	HeroStateLineY   unit.Dp = 244
	HeroCounterCapY  unit.Dp = 284
	HeroCounterValY  unit.Dp = 304
	HeroCounterWireY unit.Dp = 336
)

// Motion durations from design-handoff/ui/tokens.json (motionMs).
const (
	DurationPress    = 80 * time.Millisecond
	DurationHover    = 120 * time.Millisecond
	DurationSlider   = 200 * time.Millisecond
	DurationDropdown = 160 * time.Millisecond
	DurationRoute    = 260 * time.Millisecond
	DurationDrop     = 180 * time.Millisecond
	DurationChart    = 240 * time.Millisecond
	DurationBlink    = 120 * time.Millisecond

	// Legacy motion durations preserved for compatibility.
	DurationState         = DurationDrop
	DurationSheetEnter    = DurationChart
	DurationSheetExit     = DurationSlider
	DurationProgressSweep = 1200 * time.Millisecond
	DurationInlineConfirm = 5000 * time.Millisecond
	DurationToast         = 3200 * time.Millisecond
	TelemetryTick         = 1000 * time.Millisecond
)

// TextStyle describes one entry in the design system typography scale.
type TextStyle struct {
	Font       font.Font
	Size       unit.Sp
	LineHeight unit.Sp
	Uppercase  bool
	Color      color.NRGBA
}

var (
	SansRegular  = font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}
	SansMedium   = font.Font{Typeface: fonts.SansFamily, Weight: font.Medium}
	SansSemiBold = font.Font{Typeface: fonts.SansFamily, Weight: font.SemiBold}
	MonoRegular  = font.Font{Typeface: fonts.MonoFamily, Weight: font.Normal}
	MonoMedium   = font.Font{Typeface: fonts.MonoFamily, Weight: font.Medium}

	// Desktop typography scale from design-handoff/02-design.md:
	// logo 30/36, profile 44/52, pageTitle 32/40, panel 18/24, nav 16/22,
	// button 15/20, table/log 14/20, caption 12-14/18, axis 11/16.
	StyleLogo            = TextStyle{Font: SansSemiBold, Size: 30, LineHeight: 36, Color: Accent}
	StyleProfile         = TextStyle{Font: SansSemiBold, Size: 44, LineHeight: 52, Color: Text}
	StylePageTitle       = TextStyle{Font: SansSemiBold, Size: 32, LineHeight: 40, Color: Text}
	StylePanel           = TextStyle{Font: SansSemiBold, Size: 18, LineHeight: 24, Color: Text}
	StyleStatValue       = TextStyle{Font: SansSemiBold, Size: 20, LineHeight: 26, Color: Text}
	StyleNav             = TextStyle{Font: SansMedium, Size: 16, LineHeight: 22, Color: Text}
	StyleNavActive       = TextStyle{Font: SansSemiBold, Size: 16, LineHeight: 22, Color: Accent}
	StyleStatusHero      = TextStyle{Font: SansSemiBold, Size: 16, LineHeight: 22, Color: Accent}
	StyleUptime          = TextStyle{Font: MonoRegular, Size: 15, LineHeight: 20, Color: Muted}
	StyleButton          = TextStyle{Font: SansSemiBold, Size: 15, LineHeight: 20, Color: InkOnAccent}
	StyleButtonPrimary   = StyleButton
	StyleButtonSecondary = TextStyle{Font: SansSemiBold, Size: 15, LineHeight: 20, Color: Accent}
	StyleField           = TextStyle{Font: SansRegular, Size: 15, LineHeight: 20, Color: Text}
	StyleMode            = TextStyle{Font: SansMedium, Size: 14, LineHeight: 20, Color: Muted}
	StyleModeActive      = TextStyle{Font: SansSemiBold, Size: 14, LineHeight: 20, Color: Text}
	StyleTable           = TextStyle{Font: SansRegular, Size: 14, LineHeight: 20, Color: Text}
	StyleTableHeader     = TextStyle{Font: SansRegular, Size: 14, LineHeight: 20, Color: Muted}
	StyleLog             = TextStyle{Font: MonoRegular, Size: 14, LineHeight: 20, Color: Text}
	StyleBody            = StyleTable
	StyleLabel           = TextStyle{Font: SansMedium, Size: 14, LineHeight: 20, Color: Text}
	StyleLabelSmall      = TextStyle{Font: SansMedium, Size: 13, LineHeight: 18, Color: Muted}
	StyleCaptionLarge    = TextStyle{Font: SansRegular, Size: 14, LineHeight: 18, Color: Muted}
	StyleCaption         = TextStyle{Font: SansRegular, Size: 12, LineHeight: 18, Color: Muted}
	StyleAxis            = TextStyle{Font: MonoRegular, Size: 11, LineHeight: 16, Color: Axis}
	StyleAxisSans        = TextStyle{Font: SansRegular, Size: 11, LineHeight: 16, Color: Axis}

	// Legacy typography styles preserved for compatibility during migration.
	StyleWordmark    = TextStyle{Font: SansSemiBold, Size: 16, LineHeight: 20, Color: Text}
	StyleTitle       = TextStyle{Font: SansSemiBold, Size: 20, LineHeight: 26, Color: Text}
	StyleHeading     = TextStyle{Font: SansMedium, Size: 15, LineHeight: 20, Color: Text}
	StyleState       = TextStyle{Font: SansMedium, Size: 15, LineHeight: 20, Color: Text}
	StyleOverline    = TextStyle{Font: SansMedium, Size: 11, LineHeight: 14, Uppercase: true, Color: Axis}
	StyleMonoDisplay = TextStyle{Font: MonoRegular, Size: 22, LineHeight: 28, Color: Text}
	StyleMonoState   = TextStyle{Font: MonoRegular, Size: 15, LineHeight: 20, Color: Muted}
	StyleMonoBody    = TextStyle{Font: MonoRegular, Size: 14, LineHeight: 20, Color: Text}
	StyleMonoReport  = TextStyle{Font: MonoRegular, Size: 12, LineHeight: 18, Color: Text}
	StyleMonoSmall   = TextStyle{Font: MonoRegular, Size: 11, LineHeight: 16, Color: Axis}
	StyleMonoUnit    = TextStyle{Font: MonoRegular, Size: 13, LineHeight: 18, Color: Muted}
)

// NewMaterialTheme builds a Gio material.Theme wired to our embedded Shaper and
// overridden with the Dark Obsidian/Bone/Cream palette (for Editor/Scrollbar plumbing).
func NewMaterialTheme(shaper *text.Shaper) *material.Theme {
	return NewMaterialThemeForPalette(shaper, DarkPalette())
}

// EaseEnter evaluates tokens.json easing.enter cubic-bezier(0.2, 0.0, 0.0, 1.0) at t in [0, 1].
func EaseEnter(t float32) float32 {
	return cubicBezier(0.2, 0.0, 0.0, 1.0, t)
}

// EaseShift evaluates tokens.json easing.shift cubic-bezier(0.4, 0.0, 0.2, 1.0) at t in [0, 1].
func EaseShift(t float32) float32 {
	return cubicBezier(0.4, 0.0, 0.2, 1.0, t)
}

// EaseStandard is an alias for EaseEnter cubic-bezier(0.2, 0.0, 0.0, 1.0).
func EaseStandard(t float32) float32 {
	return EaseEnter(t)
}

// EaseExit evaluates cubic-bezier(0.4, 0.0, 1.0, 1.0) at t in [0, 1].
func EaseExit(t float32) float32 {
	return cubicBezier(0.4, 0.0, 1.0, 1.0, t)
}

func cubicBezier(x1, y1, x2, y2, x float32) float32 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	// Newton-Raphson solve for curve parameter u where B_x(u) = x.
	u := x
	for i := 0; i < 6; i++ {
		bx := bezierSample(x1, x2, u) - x
		if math.Abs(float64(bx)) < 1e-5 {
			break
		}
		dbx := bezierSlope(x1, x2, u)
		if math.Abs(float64(dbx)) < 1e-5 {
			break
		}
		u -= bx / dbx
		if u < 0 {
			u = 0
		} else if u > 1 {
			u = 1
		}
	}
	return bezierSample(y1, y2, u)
}

func bezierSample(p1, p2, t float32) float32 {
	inv := 1 - t
	return 3*inv*inv*t*p1 + 3*inv*t*t*p2 + t*t*t
}

func bezierSlope(p1, p2, t float32) float32 {
	inv := 1 - t
	return 3*inv*inv*p1 + 6*inv*t*(p2-p1) + 3*t*t*(1-p2)
}

// FormatBytes formats byte counts using SI 1000 steps (B, KB, MB, GB, TB):
// integers for < 1000 B, 1 decimal place at >= 1 KB.
func FormatBytes(b int64) (value, unitStr string) {
	if b < 0 {
		b = 0
	}
	if b < 1000 {
		return fmt.Sprintf("%d", b), "B"
	}
	units := []string{"KB", "MB", "GB", "TB"}
	val := float64(b) / 1000.0
	idx := 0
	for val >= 999.95 && idx < len(units)-1 {
		val /= 1000.0
		idx++
	}
	return fmt.Sprintf("%.1f", val), units[idx]
}

// FormatBytesJoined formats bytes with a single space ("12.4 MB", "0 B") for
// inline captions and wire byte lines.
func FormatBytesJoined(b int64) string {
	v, u := FormatBytes(b)
	return v + " " + u
}

// FormatKBHeld formats memory buffer byte length for the write-only import summary
// (e.g. "0.6 KB held in memory").
func FormatKBHeld(n int) string {
	if n <= 0 {
		return "0.0 KB held in memory"
	}
	kb := float64(n) / 1000.0
	if kb < 0.1 {
		kb = 0.1
	}
	return fmt.Sprintf("%.1f KB held in memory", kb)
}

// FormatLatency formats probe latency:
// "84 ms" below 1000 ms, "1.24 s" at >= 1000 ms, "timeout" on timeout, "—" when unknown.
func FormatLatency(ms int64, known bool, timedOut bool) string {
	if timedOut {
		return "timeout"
	}
	if !known || ms < 0 {
		return "—"
	}
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.2f s", float64(ms)/1000.0)
}

// FormatUptime formats elapsed session seconds as "HH:MM:SS" or "Nd HH:MM:SS" beyond 24h.
func FormatUptime(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	days := sec / 86400
	rem := sec % 86400
	hours := rem / 3600
	mins := (rem % 3600) / 60
	secs := rem % 60
	if days > 0 {
		return fmt.Sprintf("%dd %02d:%02d:%02d", days, hours, mins, secs)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hours, mins, secs)
}

// ApplyCase transforms s according to st.Uppercase.
func (st TextStyle) ApplyCase(s string) string {
	if st.Uppercase {
		return strings.ToUpper(s)
	}
	return s
}
