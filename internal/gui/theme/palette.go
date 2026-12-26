package theme

import (
	"image/color"
	"math"
	"strings"

	"gioui.org/font"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/dracula-q/protoM-client/internal/gui/fonts"
)

// Theme identifier constants matching settings.Settings.Theme and design-handoff/02-design.md.
const (
	ThemeDark      = "dark"
	ThemeLight     = "light"
	ThemeNameDark  = "Obsidian"
	ThemeNameLight = "Лён"
)

// NormalizeThemeID normalizes any raw theme string to ThemeDark ("dark") or ThemeLight ("light").
// Unknown, empty, or legacy values always default to ThemeDark per 02-design.md.
func NormalizeThemeID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case ThemeLight:
		return ThemeLight
	default:
		return ThemeDark
	}
}

// Palette is an immutable per-window / per-frame semantic color token set for
// both Dark ("Obsidian, bone, cream", ui/tokens.json) and Light ("Лён", light/palette.json).
// Never mutate package-level color globals concurrently; bind UI rendering to a Palette value.
type Palette struct {
	ID      string
	Name    string
	IsLight bool

	// Surface hierarchy (back to front)
	Bg       color.NRGBA // Window background, top header, sidebar (#0A0A0A / #F8F5ED)
	Deep     color.NRGBA // Wells, text fields, mode track (#060606 / #FFFEFA)
	Panel    color.NRGBA // Panels, cards, dropdown popovers (#111111 / #FFFCF6)
	Raised   color.NRGBA // Second layer, disabled fill (#161616 / #EEE9DE)
	Hover    color.NRGBA // Row / surface hover (#1C1C1C / #F1EBDD)
	Selected color.NRGBA // Selected row / item (#232323 / #E9DECA)

	// Hairlines & borders (1dp)
	Hair   color.NRGBA // Subtle row/section divider (#1F1F1F / #E9E3D7)
	Line   color.NRGBA // Panel / card default border (#2A2A2A / #DED7C8)
	Strong color.NRGBA // Interactive field, tool, secondary button, track border (#3A3A3A / #827969)
	Edge   color.NRGBA // Active segment edge, hovered control border (#4A4A4A / #716650)

	// Text hierarchy
	Text        color.NRGBA // Primary readable ink (#F2F0EB / #28231D)
	Muted       color.NRGBA // Secondary labels, captions, inactive tabs (#A8A49C / #625B51)
	Axis        color.NRGBA // Chart axis labels & timestamps (#99958E / #686155)
	Disabled    color.NRGBA // Disabled control text & icons (#77736C / #82796C)
	InkOnAccent color.NRGBA // Text & icons on primary accent button/switch (#0A0A0A / #FFFBF2)

	// Primary action & brand accent
	Accent      color.NRGBA // Primary button bottom stop, brand wordmark, active nav/icon (#EAE3D2 / #392F26)
	AccentHover color.NRGBA // Primary button top stop (#F1EBDD / #493B30)
	Highlight   color.NRGBA // Primary button hover fill (#F7F3EA / #594739)
	AccentPress color.NRGBA // Primary button pressed fill (#DDD3BE / #2C241E)
	AccentEdge  color.NRGBA // Primary button 1dp border (#C2B89F / #30271E)

	// Vertical control gradient stops
	ActiveTop          color.NRGBA // Selected nav / mode segment top (#30302F / #F1E8D8)
	ActiveBottom       color.NRGBA // Selected nav / mode segment bottom (#212120 / #E8DDC9)
	BtnPrimaryTop      color.NRGBA // Primary action top stop (= AccentHover)
	BtnPrimaryBottom   color.NRGBA // Primary action bottom stop (= Accent)
	BtnSecondaryTop    color.NRGBA // Secondary / tool button top stop (#222222 / #FFFEFB)
	BtnSecondaryBottom color.NRGBA // Secondary / tool button bottom stop (#151515 / #F4EFE5)

	// Secondary hover, switch thumb, and destructive surface tokens
	BtnSecondaryHoverTop    color.NRGBA
	BtnSecondaryHoverBottom color.NRGBA
	SwitchOffThumb          color.NRGBA
	DangerBg                color.NRGBA
	DangerHover             color.NRGBA
	DangerLine              color.NRGBA

	// Focus, text selection, and chart grid
	Focus     color.NRGBA // 2dp keyboard focus ring (#EAE3D2 / #80512F)
	Selection color.NRGBA // Editor text selection background (#3D3830 / #EBD3B3)
	Grid      color.NRGBA // Chart dashed gridline (#3A3A3A / #CFC6B6)

	// Telemetry series & log levels
	Rx    color.NRGBA // Receive ↓ series & legend (#EAE3D2 / #15645C)
	Tx    color.NRGBA // Transmit ↑ series & legend (#E89B72 / #9D4422)
	Info  color.NRGBA // INFO log badge (#8BD69A / #28623E)
	Debug color.NRGBA // DEBUG log badge (#C6AFE8 / #684B97)
	Warn  color.NRGBA // WARN log badge / banner (#F2CE68 / #885400)
	Error color.NRGBA // ERROR log badge / invalid field border (#FF8278 / #AA332D)

	// Shoroh mascot & topography contour lines
	Scarf         color.NRGBA // Shoroh rust-orange scarf (#B94C19 in both themes)
	Contour       color.NRGBA // Leading 2 topography contour ridges (#4D3D2D / #CBB796)
	ContourDeep   color.NRGBA // Receding 13 topography contour ridges (#30271F / #E0D3BF)
	SpriteOutline color.NRGBA // Shoroh 1px warm outline (transparent in Dark / #856B52 in Light)
	OverlayScrim  color.NRGBA // Modal / sheet backdrop scrim
}

var (
	darkPalette = Palette{
		ID:      ThemeDark,
		Name:    ThemeNameDark,
		IsLight: false,

		Bg:       color.NRGBA{R: 0x0A, G: 0x0A, B: 0x0A, A: 0xFF}, // #0A0A0A
		Deep:     color.NRGBA{R: 0x06, G: 0x06, B: 0x06, A: 0xFF}, // #060606
		Panel:    color.NRGBA{R: 0x11, G: 0x11, B: 0x11, A: 0xFF}, // #111111
		Raised:   color.NRGBA{R: 0x16, G: 0x16, B: 0x16, A: 0xFF}, // #161616
		Hover:    color.NRGBA{R: 0x1C, G: 0x1C, B: 0x1C, A: 0xFF}, // #1C1C1C
		Selected: color.NRGBA{R: 0x23, G: 0x23, B: 0x23, A: 0xFF}, // #232323

		Hair:   color.NRGBA{R: 0x1F, G: 0x1F, B: 0x1F, A: 0xFF}, // #1F1F1F
		Line:   color.NRGBA{R: 0x2A, G: 0x2A, B: 0x2A, A: 0xFF}, // #2A2A2A
		Strong: color.NRGBA{R: 0x3A, G: 0x3A, B: 0x3A, A: 0xFF}, // #3A3A3A
		Edge:   color.NRGBA{R: 0x4A, G: 0x4A, B: 0x4A, A: 0xFF}, // #4A4A4A

		Text:        color.NRGBA{R: 0xF2, G: 0xF0, B: 0xEB, A: 0xFF}, // #F2F0EB
		Muted:       color.NRGBA{R: 0xA8, G: 0xA4, B: 0x9C, A: 0xFF}, // #A8A49C
		Axis:        color.NRGBA{R: 0x99, G: 0x95, B: 0x8E, A: 0xFF}, // #99958E
		Disabled:    color.NRGBA{R: 0x77, G: 0x73, B: 0x6C, A: 0xFF}, // #77736C
		InkOnAccent: color.NRGBA{R: 0x0A, G: 0x0A, B: 0x0A, A: 0xFF}, // #0A0A0A

		Accent:      color.NRGBA{R: 0xEA, G: 0xE3, B: 0xD2, A: 0xFF}, // #EAE3D2
		AccentHover: color.NRGBA{R: 0xF1, G: 0xEB, B: 0xDD, A: 0xFF}, // #F1EBDD
		Highlight:   color.NRGBA{R: 0xF7, G: 0xF3, B: 0xEA, A: 0xFF}, // #F7F3EA
		AccentPress: color.NRGBA{R: 0xDD, G: 0xD3, B: 0xBE, A: 0xFF}, // #DDD3BE
		AccentEdge:  color.NRGBA{R: 0xC2, G: 0xB8, B: 0x9F, A: 0xFF}, // #C2B89F

		ActiveTop:          color.NRGBA{R: 0x30, G: 0x30, B: 0x2F, A: 0xFF}, // #30302F
		ActiveBottom:       color.NRGBA{R: 0x21, G: 0x21, B: 0x20, A: 0xFF}, // #212120
		BtnPrimaryTop:      color.NRGBA{R: 0xF1, G: 0xEB, B: 0xDD, A: 0xFF}, // #F1EBDD
		BtnPrimaryBottom:   color.NRGBA{R: 0xEA, G: 0xE3, B: 0xD2, A: 0xFF}, // #EAE3D2
		BtnSecondaryTop:    color.NRGBA{R: 0x22, G: 0x22, B: 0x22, A: 0xFF}, // #222222
		BtnSecondaryBottom: color.NRGBA{R: 0x15, G: 0x15, B: 0x15, A: 0xFF}, // #151515

		BtnSecondaryHoverTop:    color.NRGBA{R: 0x2A, G: 0x2A, B: 0x2A, A: 0xFF},
		BtnSecondaryHoverBottom: color.NRGBA{R: 0x1B, G: 0x1B, B: 0x1B, A: 0xFF},
		SwitchOffThumb:          color.NRGBA{R: 0xF2, G: 0xF0, B: 0xEB, A: 0xFF}, // #F2F0EB
		DangerBg:                color.NRGBA{R: 0x2A, G: 0x16, B: 0x15, A: 0xFF},
		DangerHover:             color.NRGBA{R: 0x3D, G: 0x1D, B: 0x1B, A: 0xFF},
		DangerLine:              color.NRGBA{R: 0x6B, G: 0x31, B: 0x2E, A: 0xFF},

		Focus:     color.NRGBA{R: 0xEA, G: 0xE3, B: 0xD2, A: 0xFF}, // #EAE3D2
		Selection: color.NRGBA{R: 0x3D, G: 0x38, B: 0x30, A: 0xFF}, // #3D3830
		Grid:      color.NRGBA{R: 0x3A, G: 0x3A, B: 0x3A, A: 0xFF}, // #3A3A3A

		Rx:    color.NRGBA{R: 0xEA, G: 0xE3, B: 0xD2, A: 0xFF}, // #EAE3D2
		Tx:    color.NRGBA{R: 0xE8, G: 0x9B, B: 0x72, A: 0xFF}, // #E89B72
		Info:  color.NRGBA{R: 0x8B, G: 0xD6, B: 0x9A, A: 0xFF}, // #8BD69A
		Debug: color.NRGBA{R: 0xC6, G: 0xAF, B: 0xE8, A: 0xFF}, // #C6AFE8
		Warn:  color.NRGBA{R: 0xF2, G: 0xCE, B: 0x68, A: 0xFF}, // #F2CE68
		Error: color.NRGBA{R: 0xFF, G: 0x82, B: 0x78, A: 0xFF}, // #FF8278

		Scarf:         color.NRGBA{R: 0xB9, G: 0x4C, B: 0x19, A: 0xFF}, // #B94C19
		Contour:       color.NRGBA{R: 0x4D, G: 0x3D, B: 0x2D, A: 0xFF}, // #4D3D2D
		ContourDeep:   color.NRGBA{R: 0x30, G: 0x27, B: 0x1F, A: 0xFF}, // #30271F
		SpriteOutline: color.NRGBA{},                                    // transparent in dark mode
		OverlayScrim:  color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0xB8}, // 72% black
	}

	// Exact canonical sRGB values from design-handoff/light/palette.json ("Лён").
	lightPalette = Palette{
		ID:      ThemeLight,
		Name:    ThemeNameLight,
		IsLight: true,

		Bg:       color.NRGBA{R: 0xF8, G: 0xF5, B: 0xED, A: 0xFF}, // #F8F5ED
		Deep:     color.NRGBA{R: 0xFF, G: 0xFE, B: 0xFA, A: 0xFF}, // #FFFEFA
		Panel:    color.NRGBA{R: 0xFF, G: 0xFC, B: 0xF6, A: 0xFF}, // #FFFCF6
		Raised:   color.NRGBA{R: 0xEE, G: 0xE9, B: 0xDE, A: 0xFF}, // #EEE9DE
		Hover:    color.NRGBA{R: 0xF1, G: 0xEB, B: 0xDD, A: 0xFF}, // #F1EBDD
		Selected: color.NRGBA{R: 0xE9, G: 0xDE, B: 0xCA, A: 0xFF}, // #E9DECA

		Hair:   color.NRGBA{R: 0xE9, G: 0xE3, B: 0xD7, A: 0xFF}, // #E9E3D7
		Line:   color.NRGBA{R: 0xDE, G: 0xD7, B: 0xC8, A: 0xFF}, // #DED7C8
		Strong: color.NRGBA{R: 0x82, G: 0x79, B: 0x69, A: 0xFF}, // #827969
		Edge:   color.NRGBA{R: 0x71, G: 0x66, B: 0x50, A: 0xFF}, // #716650

		Text:        color.NRGBA{R: 0x28, G: 0x23, B: 0x1D, A: 0xFF}, // #28231D
		Muted:       color.NRGBA{R: 0x62, G: 0x5B, B: 0x51, A: 0xFF}, // #625B51
		Axis:        color.NRGBA{R: 0x68, G: 0x61, B: 0x55, A: 0xFF}, // #686155
		Disabled:    color.NRGBA{R: 0x82, G: 0x79, B: 0x6C, A: 0xFF}, // #82796C
		InkOnAccent: color.NRGBA{R: 0xFF, G: 0xFB, B: 0xF2, A: 0xFF}, // #FFFBF2

		Accent:      color.NRGBA{R: 0x39, G: 0x2F, B: 0x26, A: 0xFF}, // #392F26
		AccentHover: color.NRGBA{R: 0x49, G: 0x3B, B: 0x30, A: 0xFF}, // #493B30
		Highlight:   color.NRGBA{R: 0x59, G: 0x47, B: 0x39, A: 0xFF}, // #594739
		AccentPress: color.NRGBA{R: 0x2C, G: 0x24, B: 0x1E, A: 0xFF}, // #2C241E
		AccentEdge:  color.NRGBA{R: 0x30, G: 0x27, B: 0x1E, A: 0xFF}, // #30271E

		ActiveTop:          color.NRGBA{R: 0xF1, G: 0xE8, B: 0xD8, A: 0xFF}, // #F1E8D8
		ActiveBottom:       color.NRGBA{R: 0xE8, G: 0xDD, B: 0xC9, A: 0xFF}, // #E8DDC9
		BtnPrimaryTop:      color.NRGBA{R: 0x49, G: 0x3B, B: 0x30, A: 0xFF}, // #493B30
		BtnPrimaryBottom:   color.NRGBA{R: 0x39, G: 0x2F, B: 0x26, A: 0xFF}, // #392F26
		BtnSecondaryTop:    color.NRGBA{R: 0xFF, G: 0xFE, B: 0xFB, A: 0xFF}, // #FFFEFB (btnTop)
		BtnSecondaryBottom: color.NRGBA{R: 0xF4, G: 0xEF, B: 0xE5, A: 0xFF}, // #F4EFE5 (btnBottom)

		BtnSecondaryHoverTop:    color.NRGBA{R: 0xF6, G: 0xEF, B: 0xE1, A: 0xFF},
		BtnSecondaryHoverBottom: color.NRGBA{R: 0xEC, G: 0xE3, B: 0xD1, A: 0xFF},
		SwitchOffThumb:          color.NRGBA{R: 0xFF, G: 0xFB, B: 0xF2, A: 0xFF}, // #FFFBF2
		DangerBg:                color.NRGBA{R: 0xFB, G: 0xEA, B: 0xE8, A: 0xFF},
		DangerHover:             color.NRGBA{R: 0xF5, G: 0xD6, B: 0xD3, A: 0xFF},
		DangerLine:              color.NRGBA{R: 0xC9, G: 0x7A, B: 0x75, A: 0xFF},

		Focus:     color.NRGBA{R: 0x80, G: 0x51, B: 0x2F, A: 0xFF}, // #80512F
		Selection: color.NRGBA{R: 0xEB, G: 0xD3, B: 0xB3, A: 0xFF}, // #EBD3B3
		Grid:      color.NRGBA{R: 0xCF, G: 0xC6, B: 0xB6, A: 0xFF}, // #CFC6B6

		Rx:    color.NRGBA{R: 0x15, G: 0x64, B: 0x5C, A: 0xFF}, // #15645C
		Tx:    color.NRGBA{R: 0x9D, G: 0x44, B: 0x22, A: 0xFF}, // #9D4422
		Info:  color.NRGBA{R: 0x28, G: 0x62, B: 0x3E, A: 0xFF}, // #28623E
		Debug: color.NRGBA{R: 0x68, G: 0x4B, B: 0x97, A: 0xFF}, // #684B97
		Warn:  color.NRGBA{R: 0x88, G: 0x54, B: 0x00, A: 0xFF}, // #885400
		Error: color.NRGBA{R: 0xAA, G: 0x33, B: 0x2D, A: 0xFF}, // #AA332D

		Scarf:         color.NRGBA{R: 0xB9, G: 0x4C, B: 0x19, A: 0xFF}, // #B94C19
		Contour:       color.NRGBA{R: 0xCB, G: 0xB7, B: 0x96, A: 0xFF}, // #CBB796
		ContourDeep:   color.NRGBA{R: 0xE0, G: 0xD3, B: 0xBF, A: 0xFF}, // #E0D3BF
		SpriteOutline: color.NRGBA{R: 0x85, G: 0x6B, B: 0x52, A: 0xFF}, // #856B52
		OverlayScrim:  color.NRGBA{R: 0x28, G: 0x23, B: 0x1D, A: 0x6B}, // 42% warm ink scrim
	}
)

// DarkPalette returns an immutable copy of the canonical Dark ("Obsidian, bone, cream") palette.
func DarkPalette() Palette {
	return darkPalette
}

// LightPalette returns an immutable copy of the canonical Light ("Лён") palette.
func LightPalette() Palette {
	return lightPalette
}

// PaletteFor returns LightPalette() when id is "light" (case-insensitive) and
// DarkPalette() for "dark", empty, or any unrecognized value.
func PaletteFor(id string) Palette {
	if NormalizeThemeID(id) == ThemeLight {
		return lightPalette
	}
	return darkPalette
}

// NewMaterialThemeForPalette creates a Gio material.Theme wired to shaper and configured
// with p's foreground, background, and contrast colors for Material editors, carets, and scrollbars.
func NewMaterialThemeForPalette(shaper *text.Shaper, p Palette) *material.Theme {
	if shaper == nil {
		shaper = fonts.MustNewShaper()
	}
	if p.ID == "" {
		p = darkPalette
	}
	th := material.NewTheme()
	th.Shaper = shaper
	th.Face = fonts.SansFamily
	th.TextSize = 14
	th.FingerSize = TouchTargetDesktop
	th.Palette = material.Palette{
		Bg:         p.Bg,
		Fg:         p.Text,
		ContrastBg: p.Accent,
		ContrastFg: p.InkOnAccent,
	}
	return th
}

// StyledEditor builds a material.EditorStyle bound cleanly to Palette p, ensuring
// primary text, placeholder hint, caret, and text selection highlight match p in both themes.
func StyledEditor(th *material.Theme, p Palette, ed *widget.Editor, hint string) material.EditorStyle {
	if p.ID == "" {
		p = darkPalette
	}
	e := material.Editor(th, ed, hint)
	e.Font = font.Font{Typeface: fonts.SansFamily, Weight: font.Normal}
	e.Color = p.Text
	e.HintColor = p.Muted
	e.SelectionColor = p.Selection
	return e
}

// WithColor returns a shallow copy of st with Color replaced by c.
func (st TextStyle) WithColor(c color.NRGBA) TextStyle {
	st.Color = c
	return st
}

// RelativeLuminance computes the WCAG 2.1 relative luminance in [0, 1] for an sRGB color.
func RelativeLuminance(c color.NRGBA) float64 {
	chanLin := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	r := chanLin(c.R)
	g := chanLin(c.G)
	b := chanLin(c.B)
	return 0.2126*r + 0.7152*g + 0.0722*b
}

// ContrastRatio computes the WCAG 2.1 contrast ratio in [1, 21] between two opaque sRGB colors.
func ContrastRatio(a, b color.NRGBA) float64 {
	la := RelativeLuminance(a)
	lb := RelativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}
