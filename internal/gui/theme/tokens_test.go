package theme

import (
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/widget"
)

func mustHex(r, g, b uint8) color.NRGBA {
	return color.NRGBA{R: r, G: g, B: b, A: 0xFF}
}

func parseHexColor(t *testing.T, hexStr string) color.NRGBA {
	t.Helper()
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(s) != 6 {
		t.Fatalf("invalid hex color %q", hexStr)
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		t.Fatalf("parseHexColor(%q): %v", hexStr, err)
	}
	return color.NRGBA{
		R: uint8(v >> 16),
		G: uint8(v >> 8),
		B: uint8(v),
		A: 0xFF,
	}
}

func hexOf(c color.NRGBA) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

func TestColorTokensMatchSpec(t *testing.T) {
	cases := []struct {
		name string
		got  color.NRGBA
		want color.NRGBA
	}{
		{"bg", Bg, mustHex(0x0A, 0x0A, 0x0A)},
		{"deep", Deep, mustHex(0x06, 0x06, 0x06)},
		{"panel", Panel, mustHex(0x11, 0x11, 0x11)},
		{"raised", Raised, mustHex(0x16, 0x16, 0x16)},
		{"hover", Hover, mustHex(0x1C, 0x1C, 0x1C)},
		{"selected", Selected, mustHex(0x23, 0x23, 0x23)},
		{"hair", Hair, mustHex(0x1F, 0x1F, 0x1F)},
		{"line", Line, mustHex(0x2A, 0x2A, 0x2A)},
		{"strong", Strong, mustHex(0x3A, 0x3A, 0x3A)},
		{"edge", Edge, mustHex(0x4A, 0x4A, 0x4A)},
		{"text", Text, mustHex(0xF2, 0xF0, 0xEB)},
		{"muted", Muted, mustHex(0xA8, 0xA4, 0x9C)},
		{"axis", Axis, mustHex(0x99, 0x95, 0x8E)},
		{"disabled", Disabled, mustHex(0x77, 0x73, 0x6C)},
		{"accent", Accent, mustHex(0xEA, 0xE3, 0xD2)},
		{"highlight", Highlight, mustHex(0xF7, 0xF3, 0xEA)},
		{"accentHover", AccentHover, mustHex(0xF1, 0xEB, 0xDD)},
		{"accentPress", AccentPress, mustHex(0xDD, 0xD3, 0xBE)},
		{"accentEdge", AccentEdge, mustHex(0xC2, 0xB8, 0x9F)},
		{"tx", Tx, mustHex(0xE8, 0x9B, 0x72)},
		{"info", Info, mustHex(0x8B, 0xD6, 0x9A)},
		{"debug", Debug, mustHex(0xC6, 0xAF, 0xE8)},
		{"warn", Warn, mustHex(0xF2, 0xCE, 0x68)},
		{"error", Error, mustHex(0xFF, 0x82, 0x78)},
		{"scarf", Scarf, mustHex(0xB9, 0x4C, 0x19)},
		{"contour", Contour, mustHex(0x4D, 0x3D, 0x2D)},
		{"contourDeep", ContourDeep, mustHex(0x30, 0x27, 0x1F)},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
}

func TestLightPaletteMatchesCanonicalJSONAndImmutability(t *testing.T) {
	lp := LightPalette()
	if lp.ID != ThemeLight || lp.Name != ThemeNameLight || !lp.IsLight {
		t.Fatalf("LightPalette header = (%q, %q, %v), want (light, Лён, true)", lp.ID, lp.Name, lp.IsLight)
	}

	// Verify against every exact hex value specified in design-handoff/light/palette.json.
	exactLight := []struct {
		key  string
		got  color.NRGBA
		want string
	}{
		{"bg", lp.Bg, "#F8F5ED"},
		{"deep", lp.Deep, "#FFFEFA"},
		{"panel", lp.Panel, "#FFFCF6"},
		{"raised", lp.Raised, "#EEE9DE"},
		{"hover", lp.Hover, "#F1EBDD"},
		{"selected", lp.Selected, "#E9DECA"},
		{"hair", lp.Hair, "#E9E3D7"},
		{"line", lp.Line, "#DED7C8"},
		{"strong", lp.Strong, "#827969"},
		{"edge", lp.Edge, "#716650"},
		{"text", lp.Text, "#28231D"},
		{"muted", lp.Muted, "#625B51"},
		{"axis", lp.Axis, "#686155"},
		{"disabled", lp.Disabled, "#82796C"},
		{"inkOnAccent", lp.InkOnAccent, "#FFFBF2"},
		{"accent", lp.Accent, "#392F26"},
		{"accentHover", lp.AccentHover, "#493B30"},
		{"highlight", lp.Highlight, "#594739"},
		{"accentPress", lp.AccentPress, "#2C241E"},
		{"accentEdge", lp.AccentEdge, "#30271E"},
		{"activeTop", lp.ActiveTop, "#F1E8D8"},
		{"activeBottom", lp.ActiveBottom, "#E8DDC9"},
		{"btnPrimaryTop", lp.BtnPrimaryTop, "#493B30"},
		{"btnPrimaryBottom", lp.BtnPrimaryBottom, "#392F26"},
		{"btnTop", lp.BtnSecondaryTop, "#FFFEFB"},
		{"btnBottom", lp.BtnSecondaryBottom, "#F4EFE5"},
		{"focus", lp.Focus, "#80512F"},
		{"selection", lp.Selection, "#EBD3B3"},
		{"grid", lp.Grid, "#CFC6B6"},
		{"rx", lp.Rx, "#15645C"},
		{"tx", lp.Tx, "#9D4422"},
		{"info", lp.Info, "#28623E"},
		{"debug", lp.Debug, "#684B97"},
		{"warn", lp.Warn, "#885400"},
		{"error", lp.Error, "#AA332D"},
		{"scarf", lp.Scarf, "#B94C19"},
		{"contour", lp.Contour, "#CBB796"},
		{"contourDeep", lp.ContourDeep, "#E0D3BF"},
		{"spriteOutline", lp.SpriteOutline, "#856B52"},
	}
	for _, tc := range exactLight {
		wantCol := parseHexColor(t, tc.want)
		if tc.got != wantCol {
			t.Errorf("LightPalette.%s = %s, want %s", tc.key, hexOf(tc.got), tc.want)
		}
	}

	// Cross-check directly against design-handoff/light/palette.json if present in repo.
	palettePath := filepath.Join("..", "..", "..", "design-handoff", "light", "palette.json")
	if raw, err := os.ReadFile(palettePath); err == nil {
		var doc struct {
			Name  string            `json:"name"`
			ID    string            `json:"id"`
			Color map[string]string `json:"color"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", palettePath, err)
		}
		if doc.ID != lp.ID || doc.Name != lp.Name {
			t.Errorf("palette.json metadata (%q,%q) != (%q,%q)", doc.ID, doc.Name, lp.ID, lp.Name)
		}
		for _, tc := range exactLight {
			if tc.key == "btnPrimaryTop" || tc.key == "btnPrimaryBottom" {
				continue
			}
			jsonHex, ok := doc.Color[tc.key]
			if !ok {
				t.Errorf("missing key %q in palette.json", tc.key)
				continue
			}
			if parseHexColor(t, jsonHex) != tc.got {
				t.Errorf("LightPalette.%s = %s, palette.json has %s", tc.key, hexOf(tc.got), jsonHex)
			}
		}
	}

	// PaletteFor resolution & default fallback to dark.
	for _, raw := range []string{"", "dark", "DARK", "unknown", "system", "auto"} {
		p := PaletteFor(raw)
		if p.IsLight || p.ID != ThemeDark || p.Bg != Bg {
			t.Errorf("PaletteFor(%q) did not fall back to DarkPalette: got ID=%q IsLight=%v", raw, p.ID, p.IsLight)
		}
	}
	for _, raw := range []string{"light", "LIGHT", "  Light \n"} {
		p := PaletteFor(raw)
		if !p.IsLight || p.ID != ThemeLight || p.Bg != lp.Bg {
			t.Errorf("PaletteFor(%q) did not resolve LightPalette: got ID=%q IsLight=%v", raw, p.ID, p.IsLight)
		}
	}

	// Value immutability: mutating a local Palette copy must never affect future calls or globals.
	mut := LightPalette()
	mut.Bg = color.NRGBA{R: 1, G: 2, B: 3, A: 255}
	if LightPalette().Bg != lp.Bg {
		t.Fatalf("LightPalette was mutated through returned copy")
	}
	if Bg != DarkPalette().Bg {
		t.Fatalf("global dark Bg drifted from DarkPalette().Bg")
	}
}

func TestMaterialThemeAndStyledEditorForBothPalettes(t *testing.T) {
	for _, pal := range []Palette{DarkPalette(), LightPalette()} {
		mth := NewMaterialThemeForPalette(nil, pal)
		if mth.Palette.Bg != pal.Bg || mth.Palette.Fg != pal.Text ||
			mth.Palette.ContrastBg != pal.Accent || mth.Palette.ContrastFg != pal.InkOnAccent {
			t.Fatalf("NewMaterialThemeForPalette(%s) palette mismatch: %+v", pal.ID, mth.Palette)
		}
		var rawEd widget.Editor
		ed := StyledEditor(mth, pal, &rawEd, "placeholder")
		if ed.Color != pal.Text || ed.HintColor != pal.Muted || ed.SelectionColor != pal.Selection {
			t.Fatalf("StyledEditor(%s) colors mismatch: color=%v hint=%v sel=%v",
				pal.ID, ed.Color, ed.HintColor, ed.SelectionColor)
		}
	}
}

func TestWCAGContrastRatiosDarkAndLight(t *testing.T) {
	for _, pal := range []Palette{DarkPalette(), LightPalette()} {
		t.Run(pal.ID, func(t *testing.T) {
			// 1. Readable text pairs MUST meet WCAG AA >= 4.5:1 against all intended surfaces.
			textChecks := []struct {
				name string
				fg   color.NRGBA
				bg   color.NRGBA
			}{
				{"Text on Bg", pal.Text, pal.Bg},
				{"Text on Deep", pal.Text, pal.Deep},
				{"Text on Panel", pal.Text, pal.Panel},
				{"Text on Raised", pal.Text, pal.Raised},
				{"Text on Hover", pal.Text, pal.Hover},
				{"Text on Selected", pal.Text, pal.Selected},
				{"Text on ActiveTop", pal.Text, pal.ActiveTop},
				{"Text on ActiveBottom", pal.Text, pal.ActiveBottom},
				{"Text on BtnSecondaryTop", pal.Text, pal.BtnSecondaryTop},
				{"Text on BtnSecondaryBottom", pal.Text, pal.BtnSecondaryBottom},
				{"Text on Selection", pal.Text, pal.Selection},
				{"Muted on Bg", pal.Muted, pal.Bg},
				{"Muted on Deep", pal.Muted, pal.Deep},
				{"Muted on Panel", pal.Muted, pal.Panel},
				{"Muted on Raised", pal.Muted, pal.Raised},
				{"Axis on Bg", pal.Axis, pal.Bg},
				{"Axis on Panel", pal.Axis, pal.Panel},
				{"InkOnAccent on Accent", pal.InkOnAccent, pal.Accent},
				{"InkOnAccent on AccentHover", pal.InkOnAccent, pal.AccentHover},
				{"InkOnAccent on Highlight", pal.InkOnAccent, pal.Highlight},
				{"InkOnAccent on AccentPress", pal.InkOnAccent, pal.AccentPress},
				{"Accent on Bg", pal.Accent, pal.Bg},
				{"Accent on Panel", pal.Accent, pal.Panel},
				{"Accent on ActiveBottom", pal.Accent, pal.ActiveBottom},
				{"Accent on BtnSecondaryBottom", pal.Accent, pal.BtnSecondaryBottom},
				{"Rx on Panel", pal.Rx, pal.Panel},
				{"Rx on Bg", pal.Rx, pal.Bg},
				{"Tx on Panel", pal.Tx, pal.Panel},
				{"Tx on Bg", pal.Tx, pal.Bg},
				{"Info on Panel", pal.Info, pal.Panel},
				{"Debug on Panel", pal.Debug, pal.Panel},
				{"Warn on Panel", pal.Warn, pal.Panel},
				{"Error on Panel", pal.Error, pal.Panel},
				{"Error on Deep", pal.Error, pal.Deep},
			}
			for _, tc := range textChecks {
				ratio := ContrastRatio(tc.fg, tc.bg)
				if ratio < 4.5 {
					t.Errorf("[%s] WCAG text contrast %s (%s on %s) = %.2f:1, want >= 4.50:1",
						pal.ID, tc.name, hexOf(tc.fg), hexOf(tc.bg), ratio)
				}
			}

			// 2. Functional indicators, focus rings, and interactive strokes MUST meet WCAG >= 3.0:1.
			nonTextChecks := []struct {
				name string
				fg   color.NRGBA
				bg   color.NRGBA
			}{
				{"Focus on Bg", pal.Focus, pal.Bg},
				{"Focus on Panel", pal.Focus, pal.Panel},
				{"Focus on Deep", pal.Focus, pal.Deep},
				{"Accent indicator on Bg", pal.Accent, pal.Bg},
				{"AccentEdge on Bg", pal.AccentEdge, pal.Bg},
				{"Error border on Deep", pal.Error, pal.Deep},
				{"Error border on Panel", pal.Error, pal.Panel},
				{"Rx series on Panel", pal.Rx, pal.Panel},
				{"Tx series on Panel", pal.Tx, pal.Panel},
			}
			if pal.IsLight {
				// Per 02-design.md: Light theme ("Лён") functional field/control borders
				// and Shoroh warm sprite outline must also meet >= 3.0:1!
				nonTextChecks = append(nonTextChecks,
					struct {
						name   string
						fg, bg color.NRGBA
					}{"Strong field border on Deep", pal.Strong, pal.Deep},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"Strong control border on Panel", pal.Strong, pal.Panel},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"Strong control border on Bg", pal.Strong, pal.Bg},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"Edge active border on Bg", pal.Edge, pal.Bg},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"Edge active border on ActiveBottom", pal.Edge, pal.ActiveBottom},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"SpriteOutline on Bg", pal.SpriteOutline, pal.Bg},
					struct {
						name   string
						fg, bg color.NRGBA
					}{"SpriteOutline on Panel", pal.SpriteOutline, pal.Panel},
				)
			}
			for _, tc := range nonTextChecks {
				ratio := ContrastRatio(tc.fg, tc.bg)
				if ratio < 3.0 {
					t.Errorf("[%s] WCAG non-text contrast %s (%s on %s) = %.2f:1, want >= 3.00:1",
						pal.ID, tc.name, hexOf(tc.fg), hexOf(tc.bg), ratio)
				}
			}
		})
	}
}

func TestTypographyAndSizesMatchSpec(t *testing.T) {
	if StyleLogo.Size != 30 || StyleLogo.LineHeight != 36 {
		t.Fatalf("StyleLogo = %v/%v, want 30/36", StyleLogo.Size, StyleLogo.LineHeight)
	}
	if StyleProfile.Size != 44 || StyleProfile.LineHeight != 52 {
		t.Fatalf("StyleProfile = %v/%v, want 44/52", StyleProfile.Size, StyleProfile.LineHeight)
	}
	if StylePageTitle.Size != 32 || StylePageTitle.LineHeight != 40 {
		t.Fatalf("StylePageTitle = %v/%v, want 32/40", StylePageTitle.Size, StylePageTitle.LineHeight)
	}
	if StylePanel.Size != 18 || StylePanel.LineHeight != 24 {
		t.Fatalf("StylePanel = %v/%v, want 18/24", StylePanel.Size, StylePanel.LineHeight)
	}
	if StyleNav.Size != 16 || StyleNav.LineHeight != 22 {
		t.Fatalf("StyleNav = %v/%v, want 16/22", StyleNav.Size, StylePanel.LineHeight)
	}
	if StyleButton.Size != 15 || StyleButton.LineHeight != 20 {
		t.Fatalf("StyleButton = %v/%v, want 15/20", StyleButton.Size, StyleButton.LineHeight)
	}
	if StyleTable.Size != 14 || StyleTable.LineHeight != 20 || StyleLog.Size != 14 || StyleLog.LineHeight != 20 {
		t.Fatalf("StyleTable/StyleLog mismatch")
	}
	if StyleAxis.Size != 11 || StyleAxis.LineHeight != 16 {
		t.Fatalf("StyleAxis = %v/%v, want 11/16", StyleAxis.Size, StyleAxis.LineHeight)
	}
	if Sidebar != 240 || CompactSidebar != 72 || NavRow != 48 || Button != 44 || ButtonRadius != 14 ||
		Tool != 32 || ToolRadius != 10 || CardRadius != 16 || ModeTrackWidth != 365 || ModeTrackHeight != 44 {
		t.Fatalf("size tokens mismatch")
	}
	if DurationPress != 80*time.Millisecond || DurationHover != 120*time.Millisecond ||
		DurationSlider != 200*time.Millisecond || DurationDropdown != 160*time.Millisecond ||
		DurationRoute != 260*time.Millisecond || DurationDrop != 180*time.Millisecond ||
		DurationChart != 240*time.Millisecond || DurationBlink != 120*time.Millisecond {
		t.Fatalf("motion durations mismatch")
	}
}

func TestEasingAndColorHelpers(t *testing.T) {
	if EaseEnter(0) != 0 || EaseEnter(1) != 1 {
		t.Fatalf("EaseEnter endpoints invalid")
	}
	if EaseShift(0) != 0 || EaseShift(1) != 1 {
		t.Fatalf("EaseShift endpoints invalid")
	}
	mid := EaseEnter(0.5)
	if mid <= 0.5 || mid >= 1.0 {
		t.Fatalf("EaseEnter(0.5) = %v, expected ease-out > 0.5", mid)
	}
	c := LerpColor(Bg, Text, 0.5)
	if c.R <= Bg.R || c.R >= Text.R {
		t.Fatalf("LerpColor midpoint unexpected: %+v", c)
	}
	if WithAlpha(Accent, 0).A != 0 || WithAlpha(Accent, 1).A != 255 {
		t.Fatalf("WithAlpha bounds invalid")
	}
	recol := StyleLogo.WithColor(LightPalette().Accent)
	if recol.Color != LightPalette().Accent || StyleLogo.Color != Accent {
		t.Fatalf("TextStyle.WithColor mutated original or failed")
	}
}
