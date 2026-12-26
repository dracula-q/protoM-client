package mascot

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gioui.org/op/paint"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

//go:embed assets/atlas.png assets/rig.json
var embeddedAssets embed.FS

// LightOutlineColor is the canonical warm contour color (#856B52) for the mascot in Light theme ("Лён").
var LightOutlineColor = theme.LightPalette().SpriteOutline

// HitAlphaThreshold excludes faint eye/globe glow and anti-aliased fringe from solid hit-testing.
const HitAlphaThreshold uint8 = 48

// CanvasSize is the legacy nominal square canvas reference (kept for backwards compatibility).
const CanvasSize = 160

// RigSpec is the single-source-of-truth 2D skeletal rig & atlas manifest loaded from rig.json.
type RigSpec struct {
	Version           int          `json:"version"`
	Atlas             string       `json:"atlas"`
	AtlasWidth        int          `json:"atlas_width"`
	AtlasHeight       int          `json:"atlas_height"`
	CanvasWidth       float32      `json:"canvas_width"`
	CanvasHeight      float32      `json:"canvas_height"`
	CanonicalFacing   string       `json:"canonical_facing"` // "right" or "left"
	Bounds            [4]float32   `json:"bounds"`           // [x, y, w, h] in canonical canvas units
	LightOutlineColor string       `json:"light_outline_color"`
	FaceMask          FaceMaskSpec `json:"face_mask"`
	Bones             []BoneSpec   `json:"bones"`
	Parts             []PartSpec   `json:"parts"`
}

// FaceMaskSpec describes the dark face cavity and continuous eye-gaze ellipse in head-local space.
type FaceMaskSpec struct {
	CenterX  float32    `json:"center_x"`
	CenterY  float32    `json:"center_y"`
	Width    float32    `json:"width"`
	Height   float32    `json:"height"`
	GazeRX   float32    `json:"gaze_rx"`
	GazeRY   float32    `json:"gaze_ry"`
	EyeLRest [2]float32 `json:"eye_l_rest"`
	EyeRRest [2]float32 `json:"eye_r_rest"`
}

// BoneSpec defines one joint in the skeleton hierarchy (parent-before-child).
type BoneSpec struct {
	ID       string  `json:"id"`
	Parent   string  `json:"parent"`
	X        float32 `json:"x"`
	Y        float32 `json:"y"`
	Rotation float32 `json:"rotation"` // rest local rotation in degrees
	Length   float32 `json:"length"`
	MinAngle float32 `json:"min_angle"` // local rotation clamp min in degrees
	MaxAngle float32 `json:"max_angle"` // local rotation clamp max in degrees
}

// RibbonChainName unmarshals either a chain string ("scarf_l") or an array of bone IDs (["scarf_l_0", ...]).
type RibbonChainName string

func (r *RibbonChainName) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*r = RibbonChainName(s)
		return nil
	}
	var arr []string
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	if len(arr) > 0 {
		first := strings.ToLower(arr[0])
		switch {
		case strings.HasPrefix(first, "scarf_l"):
			*r = "scarf_l"
		case strings.HasPrefix(first, "scarf_r"):
			*r = "scarf_r"
		default:
			*r = RibbonChainName(arr[0])
		}
	}
	return nil
}

// RibbonSpec describes a multi-bone deformable mesh ribbon (e.g. scarf tails, cloak hem).
type RibbonSpec struct {
	Chain      RibbonChainName `json:"chain"` // "scarf_l", "scarf_r", or bone-ID array
	Segments   int             `json:"segments"`
	WidthStart float32         `json:"width_start"`
	WidthEnd   float32         `json:"width_end"`
	UVAxis     string          `json:"uv_axis"` // "x" or "y"
}

// UnifiedMeshSpec describes a 2D linear-blend-skinned (LBS) deformable mesh grid
// over a continuous frontal torso/scarf/hood cutout so head tilt, gaze, and breathing
// deform the entire silhouette as one seamless organic piece.
type UnifiedMeshSpec struct {
	Cols        int     `json:"cols"`
	Rows        int     `json:"rows"`
	HeadBone    string  `json:"head_bone"`
	TorsoBone   string  `json:"torso_bone"`
	HemBone     string  `json:"hem_bone,omitempty"`
	HeadEndY    float32 `json:"head_end_y"`
	TorsoStartY float32 `json:"torso_start_y"`
	HemStartY   float32 `json:"hem_start_y,omitempty"`
	HemEndY     float32 `json:"hem_end_y,omitempty"`
}

// PartSpec maps one padded RGBA region of atlas.png onto a bone or deformable ribbon.
type PartSpec struct {
	ID           string           `json:"id"`
	Bone         string           `json:"bone"`
	Rect         [4]int           `json:"rect"`   // [x, y, w, h] in atlas pixels
	Pivot        [2]float32       `json:"pivot"`  // [px, py] normalized [0..1] pivot inside rect
	Scale        [2]float32       `json:"scale"`  // [sx, sy] scale from atlas px to canvas units
	Offset       [2]float32       `json:"offset"` // [ox, oy] extra offset in bone local space
	ZOrder       int              `json:"z_order"`
	Outline      bool             `json:"outline"`   // true for solid silhouette parts in light theme
	HitSolid     bool             `json:"hit_solid"` // true for parts participating in alpha hit-test (false for faint glow)
	VariantGroup string           `json:"variant_group,omitempty"`
	Variant      string           `json:"variant,omitempty"`
	Ribbon       *RibbonSpec      `json:"ribbon,omitempty"`
	Mesh         *UnifiedMeshSpec `json:"mesh,omitempty"`
	Mask         string           `json:"mask,omitempty"` // optional mask e.g. "face"
}

// CompiledRig holds validated rig data, fast bone indices, and pre-decoded GPU-ready textures.
// All atlas decoding and outline generation happen ONCE outside frame draw.
type CompiledRig struct {
	Spec             RigSpec
	BoneIndex        map[string]int
	ParentIndex      []int
	RestChildDir     []float32 // rest direction angle (rad) to primary child, for 2-bone IK
	RestWorld        []Mat2D   // canonical unmirrored rest world transforms for LBS skinning
	InvRestWorld     []Mat2D   // inverse rest world transforms for LBS delta D = World * InvRestWorld
	Parts            []CompiledPart
	PartByID         map[string]int
	VariantAvailable map[string]map[string]bool
	OutlineColor     color.NRGBA
	FromAtlas        bool // true when loaded from real assets/rig.json + assets/atlas.png
	HasUnifiedBody   bool // true when unified_body deformable LBS mesh is active

	// Cached common bone indices (-1 if absent).
	IdxRoot      int
	IdxPelvis    int
	IdxTorso     int
	IdxNeck      int
	IdxHead      int
	IdxHood      int
	IdxFace      int
	IdxEyeL      int
	IdxEyeR      int
	IdxEyelidL   int
	IdxEyelidR   int
	IdxBangs     int
	IdxHairL     int
	IdxHairR     int
	IdxCollar    int
	IdxCloakBody int
	IdxCloakHem  int
	IdxCloakBack int
	IdxShoulderL int
	IdxElbowL    int
	IdxHandL     int
	IdxShoulderR int
	IdxElbowR    int
	IdxHandR     int
	IdxHipL      int
	IdxKneeL     int
	IdxFootL     int
	IdxHipR      int
	IdxKneeR     int
	IdxFootR     int
	IdxGlobe     int
	IdxGlobeR1   int
	IdxGlobeR2   int
	ScarfLIdx    []int
	ScarfRIdx    []int
}

// CompiledPart caches pre-decoded premultiplied RGBA images and Gio ImageOps for one part.
type CompiledPart struct {
	Spec          PartSpec
	BoneIdx       int
	Width         int
	Height        int
	LightPad      int          // pixel padding added around LightImg for warm outer outline
	StraightNRGBA *image.NRGBA // retained for bilinear LBS mesh & ribbon software rasterization
	DarkImg       *image.RGBA  // premultiplied RGBA for dark theme
	LightImg      *image.RGBA  // premultiplied RGBA with warm silhouette outline for light theme
	DarkOp        paint.ImageOp
	LightOp       paint.ImageOp
	Alpha         []uint8 // straight alpha [0..255] W*H for fast exact hit-testing
	OpaqueRect    image.Rectangle
	RibbonChain   int // 0=none, 1=scarf_l, 2=scarf_r
	Mesh          *CompiledMesh
}

var (
	defaultRigOnce sync.Once
	defaultRig     *CompiledRig
)

// DefaultRig returns the singleton pre-decoded rig and atlas cache.
func DefaultRig() *CompiledRig {
	defaultRigOnce.Do(func() {
		rig, err := loadEmbeddedRig()
		if err != nil {
			// Fallback procedural rig ensures compilation & tests remain resilient if atlas is in-flight.
			rig = buildFallbackProceduralRig()
		}
		defaultRig = rig
	})
	return defaultRig
}

// LoadRigFromBytes decodes and validates a rig.json + atlas.png pair from memory.
func LoadRigFromBytes(rigJSON, atlasPNG []byte) (*CompiledRig, error) {
	var spec RigSpec
	if err := json.Unmarshal(rigJSON, &spec); err != nil {
		return nil, fmt.Errorf("mascot: parse rig.json: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	decoded, err := png.Decode(bytes.NewReader(atlasPNG))
	if err != nil {
		return nil, fmt.Errorf("mascot: decode atlas.png: %w", err)
	}
	nrgba := toNRGBA(decoded)
	if nrgba.Bounds().Dx() < spec.AtlasWidth || nrgba.Bounds().Dy() < spec.AtlasHeight {
		return nil, fmt.Errorf("mascot: atlas image %dx%d smaller than declared %dx%d",
			nrgba.Bounds().Dx(), nrgba.Bounds().Dy(), spec.AtlasWidth, spec.AtlasHeight)
	}
	return compileRig(spec, nrgba, true)
}

func loadEmbeddedRig() (*CompiledRig, error) {
	rigJSON, err := embeddedAssets.ReadFile("assets/rig.json")
	if err != nil {
		return nil, err
	}
	atlasPNG, err := embeddedAssets.ReadFile("assets/atlas.png")
	if err != nil {
		return nil, err
	}
	return LoadRigFromBytes(rigJSON, atlasPNG)
}

// Validate checks rig structural integrity, parent-before-child ordering, joint limits, and atlas rects.
func (s *RigSpec) Validate() error {
	if s.Version <= 0 {
		return fmt.Errorf("mascot: invalid rig version %d", s.Version)
	}
	if s.CanvasWidth <= 0 || s.CanvasHeight <= 0 {
		return fmt.Errorf("mascot: invalid canvas dimensions %.1fx%.1f", s.CanvasWidth, s.CanvasHeight)
	}
	if s.AtlasWidth <= 0 || s.AtlasHeight <= 0 {
		return fmt.Errorf("mascot: invalid atlas dimensions %dx%d", s.AtlasWidth, s.AtlasHeight)
	}
	if len(s.Bones) == 0 {
		return fmt.Errorf("mascot: rig has no bones")
	}
	seen := make(map[string]int, len(s.Bones))
	for i, b := range s.Bones {
		if b.ID == "" {
			return fmt.Errorf("mascot: bone %d has empty id", i)
		}
		if _, dup := seen[b.ID]; dup {
			return fmt.Errorf("mascot: duplicate bone id %q", b.ID)
		}
		if b.Parent != "" {
			if _, ok := seen[b.Parent]; !ok {
				return fmt.Errorf("mascot: bone %q parent %q must appear earlier in bones array", b.ID, b.Parent)
			}
		} else if i != 0 {
			return fmt.Errorf("mascot: non-root bone %q has empty parent", b.ID)
		}
		if b.MinAngle > b.MaxAngle {
			return fmt.Errorf("mascot: bone %q invalid joint limits [%.1f, %.1f]", b.ID, b.MinAngle, b.MaxAngle)
		}
		seen[b.ID] = i
	}
	partSeen := make(map[string]bool, len(s.Parts))
	for i, p := range s.Parts {
		if p.ID == "" {
			return fmt.Errorf("mascot: part %d has empty id", i)
		}
		if partSeen[p.ID] {
			return fmt.Errorf("mascot: duplicate part id %q", p.ID)
		}
		partSeen[p.ID] = true
		if p.Bone != "" {
			if _, ok := seen[p.Bone]; !ok {
				return fmt.Errorf("mascot: part %q references unknown bone %q", p.ID, p.Bone)
			}
		}
		x, y, w, h := p.Rect[0], p.Rect[1], p.Rect[2], p.Rect[3]
		if w <= 0 || h <= 0 || x < 0 || y < 0 || x+w > s.AtlasWidth || y+h > s.AtlasHeight {
			return fmt.Errorf("mascot: part %q rect %v outside atlas %dx%d", p.ID, p.Rect, s.AtlasWidth, s.AtlasHeight)
		}
	}
	if s.FaceMask.Width <= 0 || s.FaceMask.Height <= 0 || s.FaceMask.GazeRX <= 0 || s.FaceMask.GazeRY <= 0 {
		return fmt.Errorf("mascot: invalid face_mask %+v", s.FaceMask)
	}
	return nil
}

func compileRig(spec RigSpec, atlas *image.NRGBA, fromAtlas bool) (*CompiledRig, error) {
	outlineCol := parseHexColor(spec.LightOutlineColor, LightOutlineColor)
	cr := &CompiledRig{
		Spec:         spec,
		BoneIndex:    make(map[string]int, len(spec.Bones)),
		ParentIndex:  make([]int, len(spec.Bones)),
		RestChildDir: make([]float32, len(spec.Bones)),
		OutlineColor: outlineCol,
		FromAtlas:    fromAtlas,
	}

	for i, b := range spec.Bones {
		cr.BoneIndex[b.ID] = i
		if b.Parent == "" {
			cr.ParentIndex[i] = -1
		} else {
			cr.ParentIndex[i] = cr.BoneIndex[b.Parent]
		}
		cr.RestChildDir[i] = float32(math.Pi * 0.5) // default downward (+Y)
	}

	// Compute primary child direction in parent local space for analytical 2-bone IK.
	hasChildDir := make([]bool, len(spec.Bones))
	for i, b := range spec.Bones {
		pIdx := cr.ParentIndex[i]
		if pIdx >= 0 && !hasChildDir[pIdx] && (b.X != 0 || b.Y != 0) {
			cr.RestChildDir[pIdx] = float32(math.Atan2(float64(b.Y), float64(b.X)))
			hasChildDir[pIdx] = true
		}
	}

	idx := func(name string) int {
		if i, ok := cr.BoneIndex[name]; ok {
			return i
		}
		return -1
	}
	cr.IdxRoot = idx("root")
	cr.IdxPelvis = idx("pelvis")
	cr.IdxTorso = idx("torso")
	cr.IdxNeck = idx("neck")
	cr.IdxHead = idx("head")
	cr.IdxHood = idx("hood")
	cr.IdxFace = idx("face")
	cr.IdxEyeL = idx("eye_l")
	cr.IdxEyeR = idx("eye_r")
	cr.IdxEyelidL = idx("eyelid_l")
	cr.IdxEyelidR = idx("eyelid_r")
	cr.IdxBangs = idx("bangs")
	cr.IdxHairL = idx("hair_l")
	cr.IdxHairR = idx("hair_r")
	cr.IdxCollar = idx("collar")
	cr.IdxCloakBody = idx("cloak_body")
	cr.IdxCloakHem = idx("cloak_hem")
	cr.IdxCloakBack = idx("cloak_back")
	cr.IdxShoulderL = idx("shoulder_l")
	cr.IdxElbowL = idx("elbow_l")
	cr.IdxHandL = idx("hand_l")
	cr.IdxShoulderR = idx("shoulder_r")
	cr.IdxElbowR = idx("elbow_r")
	cr.IdxHandR = idx("hand_r")
	cr.IdxHipL = idx("hip_l")
	cr.IdxKneeL = idx("knee_l")
	cr.IdxFootL = idx("foot_l")
	cr.IdxHipR = idx("hip_r")
	cr.IdxKneeR = idx("knee_r")
	cr.IdxFootR = idx("foot_r")
	cr.IdxGlobe = idx("globe")
	cr.IdxGlobeR1 = idx("globe_ring_1")
	cr.IdxGlobeR2 = idx("globe_ring_2")

	for i := 0; i < 12; i++ {
		if li := idx(fmt.Sprintf("scarf_l_%d", i)); li >= 0 {
			cr.ScarfLIdx = append(cr.ScarfLIdx, li)
		}
		if ri := idx(fmt.Sprintf("scarf_r_%d", i)); ri >= 0 {
			cr.ScarfRIdx = append(cr.ScarfRIdx, ri)
		}
	}

	// Precompute canonical unmirrored rest world matrices & inverses for exact LBS skinning.
	restPose := NewSkeletonPose(len(spec.Bones))
	cr.RestWorld = SolveFK(cr, &restPose, false, nil)
	cr.InvRestWorld = make([]Mat2D, len(cr.RestWorld))
	for i, m := range cr.RestWorld {
		if inv, ok := m.Invert(); ok {
			cr.InvRestWorld[i] = inv
		} else {
			cr.InvRestWorld[i] = Mat2DIdentity()
		}
	}

	// Sort parts by ZOrder stably so renderer simply iterates cr.Parts in order.
	sortedParts := make([]PartSpec, len(spec.Parts))
	copy(sortedParts, spec.Parts)
	sort.SliceStable(sortedParts, func(i, j int) bool {
		return sortedParts[i].ZOrder < sortedParts[j].ZOrder
	})

	cr.Parts = make([]CompiledPart, 0, len(sortedParts))
	cr.PartByID = make(map[string]int, len(sortedParts))
	cr.VariantAvailable = make(map[string]map[string]bool)
	for _, p := range sortedParts {
		if p.VariantGroup != "" {
			v := p.Variant
			if v == "" {
				v = "default"
			}
			if cr.VariantAvailable[p.VariantGroup] == nil {
				cr.VariantAvailable[p.VariantGroup] = make(map[string]bool)
			}
			cr.VariantAvailable[p.VariantGroup][v] = true
		}
		if p.Scale[0] == 0 {
			p.Scale[0] = 1
		}
		if p.Scale[1] == 0 {
			p.Scale[1] = 1
		}
		crop := cropNRGBA(atlas, image.Rect(p.Rect[0], p.Rect[1], p.Rect[0]+p.Rect[2], p.Rect[1]+p.Rect[3]))
		w, h := crop.Bounds().Dx(), crop.Bounds().Dy()
		alphaBuf := make([]uint8, w*h)
		for y := 0; y < h; y++ {
			row := y * crop.Stride
			off := y * w
			for x := 0; x < w; x++ {
				alphaBuf[off+x] = crop.Pix[row+x*4+3]
			}
		}

		darkPremul := premultiplyNRGBA(crop)
		var lightPremul *image.RGBA
		lightPad := 0
		if p.Outline {
			// Scale outline dilation radius inversely with part scale so 2x-density atlas parts
			// still produce a crisp ~1.5px warm contour on Light theme (#F8F5ED) at 64-180dp!
			maxScale := maxf(absf(p.Scale[0]), absf(p.Scale[1]))
			if maxScale < 0.2 {
				maxScale = 0.5
			}
			rad := int(math.Round(2.0 / float64(maxScale)))
			if rad < 2 {
				rad = 2
			}
			if rad > 5 {
				rad = 5
			}
			lightPad = rad
			outlined := buildOutlinedNRGBARadius(crop, outlineCol, rad)
			lightPremul = premultiplyNRGBA(outlined)
		} else {
			lightPremul = darkPremul
		}

		darkOp := paint.NewImageOp(darkPremul)
		darkOp.Filter = paint.FilterLinear
		lightOp := paint.NewImageOp(lightPremul)
		lightOp.Filter = paint.FilterLinear

		ribbonChain := 0
		if p.Ribbon != nil {
			switch p.Ribbon.Chain {
			case "scarf_l":
				ribbonChain = 1
			case "scarf_r":
				ribbonChain = 2
			}
		}

		boneIdx := -1
		if p.Bone != "" {
			boneIdx = cr.BoneIndex[p.Bone]
		}

		cr.PartByID[p.ID] = len(cr.Parts)
		cp := CompiledPart{
			Spec:        p,
			BoneIdx:     boneIdx,
			Width:       w,
			Height:      h,
			LightPad:    lightPad,
			DarkImg:     darkPremul,
			LightImg:    lightPremul,
			DarkOp:      darkOp,
			LightOp:     lightOp,
			Alpha:       alphaBuf,
			OpaqueRect:  computeOpaqueBoundsThreshold(crop, HitAlphaThreshold),
			RibbonChain: ribbonChain,
		}
		if p.Mesh != nil || ribbonChain != 0 {
			cp.StraightNRGBA = crop
		}
		if p.Mesh != nil {
			cp.Mesh = compileUnifiedMesh(cr, &cp, p.Mesh)
			if cp.Mesh != nil && p.ID == "unified_body" {
				cr.HasUnifiedBody = true
			}
		}
		cr.Parts = append(cr.Parts, cp)
	}

	return cr, nil
}

// AlphaAt returns straight alpha [0..255] at part-local pixel (px, py).
func (p *CompiledPart) AlphaAt(px, py int) uint8 {
	if px < 0 || px >= p.Width || py < 0 || py >= p.Height {
		return 0
	}
	return p.Alpha[py*p.Width+px]
}

func cropNRGBA(src *image.NRGBA, r image.Rectangle) *image.NRGBA {
	w, h := r.Dx(), r.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := r.Min.Y + y
		if sy < src.Rect.Min.Y || sy >= src.Rect.Max.Y {
			continue
		}
		srcOff := (sy-src.Rect.Min.Y)*src.Stride + (r.Min.X-src.Rect.Min.X)*4
		dstOff := y * dst.Stride
		copy(dst.Pix[dstOff:dstOff+w*4], src.Pix[srcOff:srcOff+w*4])
	}
	return dst
}

// premultiplyNRGBA converts straight-alpha NRGBA into premultiplied RGBA
// so Gio linear texture filtering has zero dark/white edge fringing on both dark and light themes.
func premultiplyNRGBA(src *image.NRGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sRow := y * src.Stride
		dRow := y * dst.Stride
		for x := 0; x < w; x++ {
			si := sRow + x*4
			di := dRow + x*4
			a := uint32(src.Pix[si+3])
			if a == 0 {
				continue
			}
			if a == 255 {
				dst.Pix[di+0] = src.Pix[si+0]
				dst.Pix[di+1] = src.Pix[si+1]
				dst.Pix[di+2] = src.Pix[si+2]
				dst.Pix[di+3] = 255
				continue
			}
			dst.Pix[di+0] = uint8((uint32(src.Pix[si+0])*a + 127) / 255)
			dst.Pix[di+1] = uint8((uint32(src.Pix[si+1])*a + 127) / 255)
			dst.Pix[di+2] = uint8((uint32(src.Pix[si+2])*a + 127) / 255)
			dst.Pix[di+3] = uint8(a)
		}
	}
	return dst
}

func computeOpaqueBoundsThreshold(src *image.NRGBA, thresh uint8) image.Rectangle {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	minX, minY := w, h
	maxX, maxY := 0, 0
	for y := 0; y < h; y++ {
		row := y * src.Stride
		for x := 0; x < w; x++ {
			if src.Pix[row+x*4+3] >= thresh {
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x+1 > maxX {
					maxX = x + 1
				}
				if y+1 > maxY {
					maxY = y + 1
				}
			}
		}
	}
	if minX >= maxX || minY >= maxY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

func parseHexColor(hex string, fallback color.NRGBA) color.NRGBA {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 && len(s) != 8 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	if len(s) == 6 {
		return color.NRGBA{
			R: uint8((v >> 16) & 0xFF),
			G: uint8((v >> 8) & 0xFF),
			B: uint8(v & 0xFF),
			A: 0xFF,
		}
	}
	return color.NRGBA{
		R: uint8((v >> 24) & 0xFF),
		G: uint8((v >> 16) & 0xFF),
		B: uint8((v >> 8) & 0xFF),
		A: uint8(v & 0xFF),
	}
}

func toNRGBA(src image.Image) *image.NRGBA {
	if nrgba, ok := src.(*image.NRGBA); ok && nrgba.Bounds().Min == (image.Point{}) {
		return nrgba
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

// buildOutlinedNRGBARadius computes a smooth circular Euclidean outer silhouette contour
// of radius rad pixels in outlineCol (#856B52) underneath src (padded by rad on all sides so
// contour never clips). Interior opaque artwork remains 100% untouched (zero color inversion).
func buildOutlinedNRGBARadius(src *image.NRGBA, outlineCol color.NRGBA, rad int) *image.NRGBA {
	if rad < 1 {
		rad = 1
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw+2*rad, sh+2*rad
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	outAlphaScale := float64(outlineCol.A) / 255.0
	if outAlphaScale <= 0 {
		draw.Draw(dst, image.Rect(rad, rad, rad+sw, rad+sh), src, image.Point{}, draw.Src)
		return dst
	}

	type tap struct {
		dx, dy int
		w      float64
	}
	var taps []tap
	rf := float64(rad) + 0.35
	for dy := -rad; dy <= rad; dy++ {
		for dx := -rad; dx <= rad; dx++ {
			d := math.Hypot(float64(dx), float64(dy))
			if d <= rf {
				// Smooth circular falloff at outer 1px fringe for anti-aliased warm contour.
				weight := 1.0
				if d > float64(rad)-0.65 {
					weight = math.Max(0, (rf-d)/1.0)
				}
				taps = append(taps, tap{dx: dx, dy: dy, w: weight})
			}
		}
	}

	alphaAt := func(sx, sy int) uint8 {
		if sx < 0 || sx >= sw || sy < 0 || sy >= sh {
			return 0
		}
		return src.Pix[sy*src.Stride+sx*4+3]
	}

	for y := 0; y < dh; y++ {
		sy := y - rad
		dRow := y * dst.Stride
		for x := 0; x < dw; x++ {
			sx := x - rad
			var sr, sg, sb, sa uint8
			if sx >= 0 && sx < sw && sy >= 0 && sy < sh {
				si := sy*src.Stride + sx*4
				sr = src.Pix[si+0]
				sg = src.Pix[si+1]
				sb = src.Pix[si+2]
				sa = src.Pix[si+3]
			}
			di := dRow + x*4
			if sa == 0xFF {
				dst.Pix[di+0] = sr
				dst.Pix[di+1] = sg
				dst.Pix[di+2] = sb
				dst.Pix[di+3] = 0xFF
				continue
			}

			maxDil := float64(sa)
			for _, tp := range taps {
				if a := alphaAt(sx+tp.dx, sy+tp.dy); a > 0 {
					v := float64(a) * tp.w
					if v > maxDil {
						maxDil = v
						if maxDil >= 254.9 {
							break
						}
					}
				}
			}
			oa := (maxDil / 255.0) * outAlphaScale
			if oa <= 1e-4 && sa == 0 {
				continue
			}
			if sa == 0 {
				dst.Pix[di+0] = outlineCol.R
				dst.Pix[di+1] = outlineCol.G
				dst.Pix[di+2] = outlineCol.B
				dst.Pix[di+3] = clampByte(oa * 255.0)
				continue
			}
			fa := float64(sa) / 255.0
			combA := fa + oa*(1.0-fa)
			if combA <= 1e-6 {
				continue
			}
			bgFactor := oa * (1.0 - fa)
			dst.Pix[di+0] = clampByte((float64(sr)*fa + float64(outlineCol.R)*bgFactor) / combA)
			dst.Pix[di+1] = clampByte((float64(sg)*fa + float64(outlineCol.G)*bgFactor) / combA)
			dst.Pix[di+2] = clampByte((float64(sb)*fa + float64(outlineCol.B)*bgFactor) / combA)
			dst.Pix[di+3] = clampByte(combA * 255.0)
		}
	}
	return dst
}

// buildOutlinedNRGBA keeps compatibility with 1px radius calls.
func buildOutlinedNRGBA(src *image.NRGBA, outlineCol color.NRGBA) *image.NRGBA {
	return buildOutlinedNRGBARadius(src, outlineCol, 1)
}

func clampByte(v float64) uint8 {
	n := math.Round(v)
	if n <= 0 {
		return 0
	}
	if n >= 255 {
		return 255
	}
	return uint8(n)
}

// buildFallbackProceduralRig synthesizes a clean, proportionally accurate v3-colored
// hooded traveler rig & atlas ONLY if assets/rig.json + assets/atlas.png are absent.
func buildFallbackProceduralRig() *CompiledRig {
	const atlasW, atlasH = 1024, 1024
	atlas := image.NewNRGBA(image.Rect(0, 0, atlasW, atlasH))

	cream := color.NRGBA{R: 0xF5, G: 0xEC, B: 0xDC, A: 0xFF}
	creamShade := color.NRGBA{R: 0xDC, G: 0xCB, B: 0xB4, A: 0xFF}
	rust := color.NRGBA{R: 0xC8, G: 0x5A, B: 0x22, A: 0xFF}
	darkFace := color.NRGBA{R: 0x16, G: 0x13, B: 0x12, A: 0xFF}
	glove := color.NRGBA{R: 0x24, G: 0x1F, B: 0x1C, A: 0xFF}
	eyeGlow := color.NRGBA{R: 0xFF, G: 0xE6, B: 0xAE, A: 0xFF}
	globeCore := color.NRGBA{R: 0xF2, G: 0x8E, B: 0x38, A: 0xDC}
	globeRing := color.NRGBA{R: 0xFF, G: 0xD2, B: 0x88, A: 0xCC}

	fillEllipse := func(rx, ry, rw, rh int, fill, border color.NRGBA, borderPx float64) {
		cx := float64(rx) + float64(rw)*0.5
		cy := float64(ry) + float64(rh)*0.5
		radX := math.Max(1, float64(rw)*0.46)
		radY := math.Max(1, float64(rh)*0.46)
		for y := ry; y < ry+rh; y++ {
			for x := rx; x < rx+rw; x++ {
				dx := (float64(x) + 0.5 - cx) / radX
				dy := (float64(y) + 0.5 - cy) / radY
				d := math.Hypot(dx, dy)
				if d <= 1.0 {
					c := fill
					if borderPx > 0 && d > 1.0-(borderPx/math.Min(radX, radY)) {
						c = border
					}
					atlas.SetNRGBA(x, y, c)
				}
			}
		}
	}

	fillCapsule := func(rx, ry, rw, rh int, fill, trim color.NRGBA) {
		cx := float64(rx) + float64(rw)*0.5
		rad := math.Max(1, float64(rw)*0.38)
		yTop := float64(ry) + rad + 2
		yBot := float64(ry+rh) - rad - 2
		if yBot < yTop {
			yTop = float64(ry) + float64(rh)*0.5
			yBot = yTop
		}
		for y := ry; y < ry+rh; y++ {
			for x := rx; x < rx+rw; x++ {
				cy := math.Max(yTop, math.Min(yBot, float64(y)+0.5))
				d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
				if d <= rad {
					c := fill
					if y > ry+rh-int(rad*0.7)-4 && y < ry+rh-int(rad*0.3)-2 {
						c = trim
					}
					atlas.SetNRGBA(x, y, c)
				}
			}
		}
	}

	// Hood back & front
	fillEllipse(16, 16, 176, 168, cream, rust, 7)
	// Dark face
	fillEllipse(208, 16, 112, 96, darkFace, darkFace, 0)
	// Eyes (almond glow)
	fillEllipse(336, 16, 40, 26, eyeGlow, eyeGlow, 0)
	fillEllipse(392, 16, 40, 26, eyeGlow, eyeGlow, 0)
	// Bangs & hair strands
	fillEllipse(448, 16, 128, 64, cream, creamShade, 4)
	fillCapsule(592, 16, 40, 84, cream, creamShade)
	fillCapsule(648, 16, 40, 84, cream, creamShade)
	// Collar
	fillEllipse(16, 200, 136, 56, cream, rust, 6)
	// Cloak body & back & hem
	fillEllipse(168, 200, 144, 152, cream, rust, 7)
	fillEllipse(328, 200, 152, 156, creamShade, rust, 6)
	fillEllipse(496, 200, 156, 72, cream, rust, 8)
	// Sleeves & hands
	fillCapsule(16, 376, 56, 84, cream, rust)
	fillCapsule(88, 376, 56, 84, cream, rust)
	fillCapsule(160, 376, 56, 84, cream, rust)
	fillCapsule(232, 376, 56, 84, cream, rust)
	fillEllipse(304, 376, 44, 44, glove, glove, 0)
	fillEllipse(364, 376, 44, 44, glove, glove, 0)
	// Legs & boots
	fillCapsule(16, 480, 44, 72, darkFace, rust)
	fillCapsule(76, 480, 44, 72, darkFace, rust)
	fillCapsule(136, 480, 40, 84, cream, rust)
	fillCapsule(192, 480, 40, 84, cream, rust)
	fillEllipse(248, 480, 56, 56, cream, rust, 6)
	fillEllipse(320, 480, 56, 56, cream, rust, 6)
	// Scarf ribbons (horizontal strips along X with cream top and rust underside)
	for y := 600; y < 644; y++ {
		for x := 16; x < 280; x++ {
			t := float64(x-16) / 264.0
			halfH := 20.0 * (1.0 - 0.55*t)
			dy := math.Abs(float64(y) - 622.0)
			if dy <= halfH {
				c := cream
				if float64(y) > 622.0+halfH*0.25 {
					c = rust
				}
				atlas.SetNRGBA(x, y, c)
			}
		}
	}
	for y := 660; y < 704; y++ {
		for x := 16; x < 280; x++ {
			t := float64(x-16) / 264.0
			halfH := 20.0 * (1.0 - 0.55*t)
			dy := math.Abs(float64(y) - 682.0)
			if dy <= halfH {
				c := cream
				if float64(y) > 682.0+halfH*0.25 {
					c = rust
				}
				atlas.SetNRGBA(x, y, c)
			}
		}
	}
	// Glowing globe + rings
	fillEllipse(320, 600, 96, 96, globeCore, eyeGlow, 6)
	for y := 600; y < 712; y++ {
		for x := 440; x < 584; x++ {
			dx := (float64(x) - 512.0) / 64.0
			dy := (float64(y) - 656.0) / 22.0
			d := math.Hypot(dx, dy)
			if d >= 0.84 && d <= 1.0 {
				atlas.SetNRGBA(x, y, globeRing)
			}
		}
	}

	spec := RigSpec{
		Version:           1,
		Atlas:             "atlas.png",
		AtlasWidth:        atlasW,
		AtlasHeight:       atlasH,
		CanvasWidth:       512,
		CanvasHeight:      512,
		CanonicalFacing:   "right",
		Bounds:            [4]float32{96, 28, 320, 456},
		LightOutlineColor: "#856B52",
		FaceMask: FaceMaskSpec{
			CenterX:  6,
			CenterY:  0,
			Width:    104,
			Height:   88,
			GazeRX:   11,
			GazeRY:   7,
			EyeLRest: [2]float32{-16, 2},
			EyeRRest: [2]float32{22, 2},
		},
		Bones: []BoneSpec{
			{ID: "root", Parent: "", X: 256, Y: 296, Length: 1, MinAngle: -180, MaxAngle: 180},
			{ID: "pelvis", Parent: "root", X: 0, Y: 0, Length: 24, MinAngle: -45, MaxAngle: 45},
			{ID: "torso", Parent: "pelvis", X: 0, Y: -26, Length: 78, MinAngle: -45, MaxAngle: 45},
			{ID: "neck", Parent: "torso", X: 0, Y: -76, Length: 16, MinAngle: -30, MaxAngle: 30},
			{ID: "head", Parent: "neck", X: 0, Y: -44, Length: 72, MinAngle: -42, MaxAngle: 42},
			{ID: "hood", Parent: "head", X: -4, Y: -8, Length: 80, MinAngle: -15, MaxAngle: 15},
			{ID: "face", Parent: "head", X: 6, Y: 0, Length: 44, MinAngle: -5, MaxAngle: 5},
			{ID: "eye_l", Parent: "head", X: -16, Y: 2, Length: 16, MinAngle: -25, MaxAngle: 25},
			{ID: "eye_r", Parent: "head", X: 22, Y: 2, Length: 16, MinAngle: -25, MaxAngle: 25},
			{ID: "eyelid_l", Parent: "eye_l", X: 0, Y: 0, Length: 16, MinAngle: -25, MaxAngle: 25},
			{ID: "eyelid_r", Parent: "eye_r", X: 0, Y: 0, Length: 16, MinAngle: -25, MaxAngle: 25},
			{ID: "bangs", Parent: "head", X: 4, Y: -24, Length: 28, MinAngle: -25, MaxAngle: 25},
			{ID: "hair_l", Parent: "head", X: -38, Y: 8, Length: 48, MinAngle: -35, MaxAngle: 35},
			{ID: "hair_r", Parent: "head", X: 42, Y: 8, Length: 48, MinAngle: -35, MaxAngle: 35},
			{ID: "collar", Parent: "torso", X: 0, Y: -68, Length: 24, MinAngle: -20, MaxAngle: 20},
			{ID: "cloak_back", Parent: "torso", X: -4, Y: -24, Length: 108, MinAngle: -35, MaxAngle: 35},
			{ID: "cloak_body", Parent: "torso", X: 0, Y: -20, Length: 104, MinAngle: -25, MaxAngle: 25},
			{ID: "cloak_hem", Parent: "cloak_body", X: 0, Y: 72, Length: 42, MinAngle: -35, MaxAngle: 35},
			{ID: "shoulder_l", Parent: "torso", X: -26, Y: -54, Length: 54, MinAngle: -165, MaxAngle: 165},
			{ID: "elbow_l", Parent: "shoulder_l", X: -12, Y: 52, Length: 48, MinAngle: -155, MaxAngle: 155},
			{ID: "hand_l", Parent: "elbow_l", X: -8, Y: 46, Length: 24, MinAngle: -90, MaxAngle: 90},
			{ID: "shoulder_r", Parent: "torso", X: 26, Y: -54, Length: 54, MinAngle: -165, MaxAngle: 165},
			{ID: "elbow_r", Parent: "shoulder_r", X: 14, Y: 52, Length: 48, MinAngle: -155, MaxAngle: 155},
			{ID: "hand_r", Parent: "elbow_r", X: 10, Y: 46, Length: 24, MinAngle: -90, MaxAngle: 90},
			{ID: "hip_l", Parent: "pelvis", X: -18, Y: 16, Length: 56, MinAngle: -120, MaxAngle: 120},
			{ID: "knee_l", Parent: "hip_l", X: -2, Y: 56, Length: 66, MinAngle: -140, MaxAngle: 140},
			{ID: "foot_l", Parent: "knee_l", X: 0, Y: 66, Length: 30, MinAngle: -60, MaxAngle: 60},
			{ID: "hip_r", Parent: "pelvis", X: 18, Y: 16, Length: 56, MinAngle: -120, MaxAngle: 120},
			{ID: "knee_r", Parent: "hip_r", X: 2, Y: 56, Length: 66, MinAngle: -140, MaxAngle: 140},
			{ID: "foot_r", Parent: "knee_r", X: 0, Y: 66, Length: 30, MinAngle: -60, MaxAngle: 60},
			{ID: "scarf_l_0", Parent: "collar", X: -28, Y: 6, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_1", Parent: "scarf_l_0", X: -28, Y: 8, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_2", Parent: "scarf_l_1", X: -28, Y: 10, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_3", Parent: "scarf_l_2", X: -26, Y: 14, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_4", Parent: "scarf_l_3", X: -22, Y: 18, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_5", Parent: "scarf_l_4", X: -18, Y: 20, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_l_6", Parent: "scarf_l_5", X: -14, Y: 22, Length: 26, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_0", Parent: "collar", X: 28, Y: 6, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_1", Parent: "scarf_r_0", X: 28, Y: 8, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_2", Parent: "scarf_r_1", X: 28, Y: 10, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_3", Parent: "scarf_r_2", X: 26, Y: 14, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_4", Parent: "scarf_r_3", X: 22, Y: 18, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_5", Parent: "scarf_r_4", X: 18, Y: 20, Length: 28, MinAngle: -180, MaxAngle: 180},
			{ID: "scarf_r_6", Parent: "scarf_r_5", X: 14, Y: 22, Length: 26, MinAngle: -180, MaxAngle: 180},
			{ID: "globe", Parent: "root", X: 112, Y: -36, Length: 48, MinAngle: -180, MaxAngle: 180},
			{ID: "globe_ring_1", Parent: "globe", X: 0, Y: 0, Length: 64, MinAngle: -180, MaxAngle: 180},
			{ID: "globe_ring_2", Parent: "globe", X: 0, Y: 0, Length: 64, MinAngle: -180, MaxAngle: 180},
		},
		Parts: []PartSpec{
			{ID: "cloak_back", Bone: "cloak_back", Rect: [4]int{328, 200, 152, 156}, Pivot: [2]float32{0.5, 0.22}, Scale: [2]float32{1, 1}, ZOrder: 10, Outline: true, HitSolid: true},
			{ID: "scarf_tail_l", Bone: "scarf_l_0", Rect: [4]int{16, 600, 264, 44}, Pivot: [2]float32{0, 0.5}, Scale: [2]float32{1, 1}, ZOrder: 15, Outline: true, HitSolid: true, Ribbon: &RibbonSpec{Chain: "scarf_l", Segments: 6, WidthStart: 28, WidthEnd: 12, UVAxis: "x"}},
			{ID: "sleeve_upper_l", Bone: "shoulder_l", Rect: [4]int{16, 376, 56, 84}, Pivot: [2]float32{0.5, 0.16}, Scale: [2]float32{0.9, 0.9}, ZOrder: 20, Outline: true, HitSolid: true},
			{ID: "sleeve_lower_l", Bone: "elbow_l", Rect: [4]int{88, 376, 56, 84}, Pivot: [2]float32{0.5, 0.16}, Scale: [2]float32{0.85, 0.85}, ZOrder: 22, Outline: true, HitSolid: true},
			{ID: "hand_l", Bone: "hand_l", Rect: [4]int{304, 376, 44, 44}, Pivot: [2]float32{0.5, 0.25}, Scale: [2]float32{0.8, 0.8}, ZOrder: 24, Outline: true, HitSolid: true, VariantGroup: "hand_l", Variant: "default"},
			{ID: "thigh_l", Bone: "hip_l", Rect: [4]int{16, 480, 44, 72}, Pivot: [2]float32{0.5, 0.14}, Scale: [2]float32{0.9, 0.95}, ZOrder: 26, Outline: true, HitSolid: true},
			{ID: "shin_l", Bone: "knee_l", Rect: [4]int{136, 480, 40, 84}, Pivot: [2]float32{0.5, 0.12}, Scale: [2]float32{0.9, 0.95}, ZOrder: 27, Outline: true, HitSolid: true},
			{ID: "boot_l", Bone: "foot_l", Rect: [4]int{248, 480, 56, 56}, Pivot: [2]float32{0.42, 0.25}, Scale: [2]float32{0.85, 0.85}, ZOrder: 28, Outline: true, HitSolid: true},
			{ID: "thigh_r", Bone: "hip_r", Rect: [4]int{76, 480, 44, 72}, Pivot: [2]float32{0.5, 0.14}, Scale: [2]float32{0.9, 0.95}, ZOrder: 30, Outline: true, HitSolid: true},
			{ID: "shin_r", Bone: "knee_r", Rect: [4]int{192, 480, 40, 84}, Pivot: [2]float32{0.5, 0.12}, Scale: [2]float32{0.9, 0.95}, ZOrder: 31, Outline: true, HitSolid: true},
			{ID: "boot_r", Bone: "foot_r", Rect: [4]int{320, 480, 56, 56}, Pivot: [2]float32{0.42, 0.25}, Scale: [2]float32{0.85, 0.85}, ZOrder: 32, Outline: true, HitSolid: true},
			{ID: "cloak_body", Bone: "cloak_body", Rect: [4]int{168, 200, 144, 152}, Pivot: [2]float32{0.5, 0.24}, Scale: [2]float32{1, 1}, ZOrder: 40, Outline: true, HitSolid: true},
			{ID: "cloak_hem", Bone: "cloak_hem", Rect: [4]int{496, 200, 156, 72}, Pivot: [2]float32{0.5, 0.25}, Scale: [2]float32{1, 0.9}, ZOrder: 42, Outline: true, HitSolid: true},
			{ID: "hood", Bone: "hood", Rect: [4]int{16, 16, 176, 168}, Pivot: [2]float32{0.52, 0.56}, Scale: [2]float32{1, 1}, ZOrder: 50, Outline: true, HitSolid: true},
			{ID: "face", Bone: "face", Rect: [4]int{208, 16, 112, 96}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.92, 0.92}, ZOrder: 55, Outline: false, HitSolid: true},
			{ID: "eye_l", Bone: "eye_l", Rect: [4]int{336, 16, 40, 26}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.72, 0.72}, ZOrder: 60, Outline: false, HitSolid: false, Mask: "face"},
			{ID: "eye_r", Bone: "eye_r", Rect: [4]int{392, 16, 40, 26}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.72, 0.72}, ZOrder: 61, Outline: false, HitSolid: false, Mask: "face"},
			{ID: "hair_l", Bone: "hair_l", Rect: [4]int{592, 16, 40, 84}, Pivot: [2]float32{0.5, 0.15}, Scale: [2]float32{0.85, 0.85}, ZOrder: 66, Outline: true, HitSolid: true},
			{ID: "hair_r", Bone: "hair_r", Rect: [4]int{648, 16, 40, 84}, Pivot: [2]float32{0.5, 0.15}, Scale: [2]float32{0.85, 0.85}, ZOrder: 67, Outline: true, HitSolid: true},
			{ID: "bangs", Bone: "bangs", Rect: [4]int{448, 16, 128, 64}, Pivot: [2]float32{0.5, 0.35}, Scale: [2]float32{0.95, 0.95}, ZOrder: 70, Outline: true, HitSolid: true},
			{ID: "collar", Bone: "collar", Rect: [4]int{16, 200, 136, 56}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.95, 0.95}, ZOrder: 75, Outline: true, HitSolid: true},
			{ID: "scarf_tail_r", Bone: "scarf_r_0", Rect: [4]int{16, 660, 264, 44}, Pivot: [2]float32{0, 0.5}, Scale: [2]float32{1, 1}, ZOrder: 78, Outline: true, HitSolid: true, Ribbon: &RibbonSpec{Chain: "scarf_r", Segments: 6, WidthStart: 28, WidthEnd: 12, UVAxis: "x"}},
			{ID: "sleeve_upper_r", Bone: "shoulder_r", Rect: [4]int{160, 376, 56, 84}, Pivot: [2]float32{0.5, 0.16}, Scale: [2]float32{0.9, 0.9}, ZOrder: 82, Outline: true, HitSolid: true},
			{ID: "sleeve_lower_r", Bone: "elbow_r", Rect: [4]int{232, 376, 56, 84}, Pivot: [2]float32{0.5, 0.16}, Scale: [2]float32{0.85, 0.85}, ZOrder: 84, Outline: true, HitSolid: true},
			{ID: "hand_r", Bone: "hand_r", Rect: [4]int{364, 376, 44, 44}, Pivot: [2]float32{0.5, 0.25}, Scale: [2]float32{0.8, 0.8}, ZOrder: 86, Outline: true, HitSolid: true, VariantGroup: "hand_r", Variant: "default"},
			{ID: "globe", Bone: "globe", Rect: [4]int{320, 600, 96, 96}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.9, 0.9}, ZOrder: 92, Outline: false, HitSolid: false},
			{ID: "globe_ring_1", Bone: "globe_ring_1", Rect: [4]int{440, 600, 144, 112}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.9, 0.9}, ZOrder: 94, Outline: false, HitSolid: false},
			{ID: "globe_ring_2", Bone: "globe_ring_2", Rect: [4]int{440, 600, 144, 112}, Pivot: [2]float32{0.5, 0.5}, Scale: [2]float32{0.78, 0.78}, ZOrder: 95, Outline: false, HitSolid: false},
		},
	}

	cr, err := compileRig(spec, atlas, false)
	if err != nil {
		panic(fmt.Sprintf("mascot: fallback rig invalid: %v", err))
	}
	return cr
}
