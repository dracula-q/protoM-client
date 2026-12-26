// Package fonts embeds the SIL OFL 1.1 Inter (400/500/600) and JetBrains Mono
// (400/500) TrueType fonts for the protoM desktop Gio interface, with Go fonts
// appended last as a glyph fallback.
package fonts

import (
	_ "embed"
	"fmt"
	"sync"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/text"
)

const (
	SansFamily font.Typeface = "Inter"
	MonoFamily font.Typeface = "JetBrains Mono"
)

var (
	//go:embed Inter-Regular.ttf
	interRegularTTF []byte

	//go:embed Inter-Medium.ttf
	interMediumTTF []byte

	//go:embed Inter-SemiBold.ttf
	interSemiBoldTTF []byte

	//go:embed JetBrainsMono-Regular.ttf
	jetBrainsMonoRegularTTF []byte

	//go:embed JetBrainsMono-Medium.ttf
	jetBrainsMonoMediumTTF []byte
)

var (
	collectionOnce sync.Once
	collection     []font.FontFace
	collectionErr  error
)

type embeddedFontSpec struct {
	name     string
	data     []byte
	typeface font.Typeface
	weight   font.Weight
}

// Collection parses the embedded Inter and JetBrains Mono TTF faces once and
// appends gofont.Collection() last for missing-glyph fallback.
func Collection() ([]font.FontFace, error) {
	collectionOnce.Do(func() {
		specs := []embeddedFontSpec{
			{name: "Inter-Regular.ttf", data: interRegularTTF, typeface: SansFamily, weight: font.Normal},
			{name: "Inter-Medium.ttf", data: interMediumTTF, typeface: SansFamily, weight: font.Medium},
			{name: "Inter-SemiBold.ttf", data: interSemiBoldTTF, typeface: SansFamily, weight: font.SemiBold},
			{name: "JetBrainsMono-Regular.ttf", data: jetBrainsMonoRegularTTF, typeface: MonoFamily, weight: font.Normal},
			{name: "JetBrainsMono-Medium.ttf", data: jetBrainsMonoMediumTTF, typeface: MonoFamily, weight: font.Medium},
		}

		faces := make([]font.FontFace, 0, len(specs)+len(gofont.Collection()))
		for _, sp := range specs {
			parsed, err := opentype.Parse(sp.data)
			if err != nil {
				collectionErr = fmt.Errorf("fonts: parse %s: %w", sp.name, err)
				return
			}
			faces = append(faces, font.FontFace{
				Font: font.Font{
					Typeface: sp.typeface,
					Style:    font.Regular,
					Weight:   sp.weight,
				},
				Face: parsed,
			})
		}
		faces = append(faces, gofont.Collection()...)
		collection = faces
	})
	if collectionErr != nil {
		return nil, collectionErr
	}
	out := make([]font.FontFace, len(collection))
	copy(out, collection)
	return out, nil
}

// NewShaper constructs a dedicated text.Shaper for a single window or render
// goroutine backed by the embedded Inter + JetBrains Mono + gofont collection.
func NewShaper() (*text.Shaper, error) {
	col, err := Collection()
	if err != nil {
		return nil, err
	}
	return text.NewShaper(
		text.NoSystemFonts(),
		text.WithCollection(col),
	), nil
}

// MustNewShaper constructs a text.Shaper and panics only if an embedded font
// resource is corrupt.
func MustNewShaper() *text.Shaper {
	sh, err := NewShaper()
	if err != nil {
		panic(err)
	}
	return sh
}
