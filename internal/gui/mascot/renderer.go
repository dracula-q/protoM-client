package mascot

import (
	"image"
	"image/color"
	"math"

	"gioui.org/f32"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

// RenderState captures the fully evaluated, interpolated frame ready for Gio drawing & alpha hit-testing.
type RenderState struct {
	Rig           *CompiledRig
	Pose          SkeletonPose
	World         []Mat2D // bone world transforms in canonical canvas space
	ScarfL        []Vec2  // interpolated physics ribbon nodes in canonical canvas space
	ScarfR        []Vec2
	Phase         float32 // monotonic animation clock for steam/sparkles/ripples
	PoufSquish    float32 // spring squash [-0.25..0.45] for cushion bounce
	FaceLeft      bool
	LightTheme    bool
	MirrorX       bool
	AtHomePouf    bool // true when positioned on the home-corner pouf (enables 1:1 pose_curled_sleep!)
	GlobeAlpha    float32
	EyeLidDarkCol color.NRGBA
}

// ComputeCanvasToBoxTransform maps canonical rig Bounds into the target px x px box with comfortable headroom.
func ComputeCanvasToBoxTransform(rig *CompiledRig, boxPx int) Mat2D {
	if boxPx <= 0 {
		boxPx = 1
	}
	cw := rig.Spec.CanvasWidth
	ch := rig.Spec.CanvasHeight
	if cw <= 0 {
		cw = 512
	}
	if ch <= 0 {
		ch = 512
	}
	b := rig.Spec.Bounds
	bw, bh := b[2], b[3]
	if bw <= 0 || bh <= 0 {
		bw, bh = cw, ch
	}
	// Fit bounding box with ~12% margin for S-curve scarves & bobbing.
	maxDim := maxf(bw, bh) * 1.12
	scale := float32(boxPx) / maxDim
	bcx := b[0] + bw*0.5
	bcy := b[1] + bh*0.5
	tx := float32(boxPx)*0.5 - bcx*scale
	ty := float32(boxPx)*0.5 - bcy*scale
	return Mat2D{A: scale, D: scale, Tx: tx, Ty: ty}
}

// ShouldMirrorX returns true when desired faceLeft differs from rig's canonical facing.
func ShouldMirrorX(rig *CompiledRig, faceLeft bool) bool {
	canonLeft := rig.Spec.CanonicalFacing == "left"
	return faceLeft != canonLeft
}

// Use the very same transform for drawing the cushion and sampling its alpha.
func poufSprite(rig *CompiledRig, boxPx int, squish float32) (*CompiledPart, Mat2D) {
	if rig == nil || boxPx <= 0 {
		return nil, Mat2D{}
	}
	idx, ok := rig.PartByID["pouf"]
	if !ok || idx < 0 || idx >= len(rig.Parts) {
		return nil, Mat2D{}
	}
	part := &rig.Parts[idx]
	if part.Width <= 0 || part.Height <= 0 {
		return nil, Mat2D{}
	}
	size := float32(boxPx)
	sq := clampf(squish, -0.18, 0.35)
	scale := size * minf(0.621/float32(part.Width), 0.312/float32(part.Height))
	sx, sy := scale*(1+sq*0.26), scale*(1-sq*0.30)
	return part, Mat2D{A: sx, D: sy,
		Tx: size*0.42 - float32(part.Width)*part.Spec.Pivot[0]*sx,
		Ty: size*0.88 - float32(part.Height)*part.Spec.Pivot[1]*sy}
}

func hasCurledSleepSprite(rig *CompiledRig) bool {
	if rig == nil {
		return false
	}
	idx, ok := rig.PartByID["pose_curled_sleep"]
	return ok && idx >= 0 && idx < len(rig.Parts) && rig.Parts[idx].Width > 0 && rig.Parts[idx].Height > 0
}

// curledSleepSprite computes the screen-space transform for atlas pose_curled_sleep
// aligned 1:1 (center X, equator width, and bottom Y) to poufSprite's exact pixels,
// with gentle breathing scale so DrawPoufPx can hand off seamlessly to one single pouf!
func curledSleepSprite(rs *RenderState, boxPx int) (*CompiledPart, Mat2D) {
	if rs == nil || rs.Rig == nil || boxPx <= 0 || !rs.AtHomePouf || rs.Pose.CurledSleepAlpha < 0.5 {
		return nil, Mat2D{}
	}
	rig := rs.Rig
	idx, ok := rig.PartByID["pose_curled_sleep"]
	if !ok || idx < 0 || idx >= len(rig.Parts) {
		return nil, Mat2D{}
	}
	part := &rig.Parts[idx]
	if part.Width <= 0 || part.Height <= 0 {
		return nil, Mat2D{}
	}
	var poufCushionW, poufCushionCX, poufCushionBotY float32
	if pPart, pMat := poufSprite(rig, boxPx, rs.PoufSquish); pPart != nil {
		poufCushionW = float32(pPart.Width) * (419.0 / 424.0) * pMat.A
		poufCushionCX = pMat.Tx + float32(pPart.Width)*0.4988*pMat.A
		poufCushionBotY = pMat.Ty + float32(pPart.Height)*0.9893*pMat.D
	} else {
		sz := float32(boxPx)
		poufCushionW = sz * 0.467
		poufCushionCX = sz * 0.42
		poufCushionBotY = sz * 0.914
	}
	// Measured cushion bounds inside pose_curled_sleep (516x424): x=[37..511] (w=474, cx=274.0), bot=421.
	const (
		sleepCushionWFrac   = float32(474.0 / 516.0)
		sleepCushionCXFrac  = float32(274.0 / 516.0)
		sleepCushionBotFrac = float32(421.0 / 424.0)
	)
	baseScale := poufCushionW / (float32(part.Width) * sleepCushionWFrac)
	breath := float32(math.Sin(float64(rs.Phase)*1.35)) * 0.014
	sx := baseScale * (1.0 - breath*0.30)
	sy := baseScale * (1.0 + breath)
	return part, Mat2D{
		A:  sx,
		D:  sy,
		Tx: poufCushionCX - float32(part.Width)*sleepCushionCXFrac*sx,
		Ty: poufCushionBotY - float32(part.Height)*sleepCushionBotFrac*sy,
	}
}

// DrawPouf renders the stationary cushion behind the animated character.
func DrawPouf(ops *op.Ops, rig *CompiledRig, boxPx int, lightTheme bool, squish float32) {
	if ops == nil || boxPx <= 0 {
		return
	}
	if part, transform := poufSprite(rig, boxPx, squish); part != nil {
		drawTexturedPart(ops, part, transform, lightTheme)
		return
	}
	sq := clampf(squish, -0.18, 0.35)
	cx := float32(boxPx) * 0.42
	baseY := float32(boxPx) * 0.88
	poufW := float32(boxPx) * 0.54 * (1 + sq*0.26)
	poufH := float32(boxPx) * 0.24 * (1 - sq*0.30)

	// Cozy tufted cream-and-terracotta pouf fallback (matches v3 cloak & rust trim palette!).
	rx := poufW * 0.50
	ry := poufH * 0.52
	cy := baseY - ry*0.55

	// Soft ground shadow.
	shadowCol := color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x48}
	if lightTheme {
		shadowCol = color.NRGBA{R: 0x5A, G: 0x45, B: 0x33, A: 0x26}
	}
	fillEllipsePath(ops, cx, baseY+ry*0.18, rx*1.02, ry*0.34, shadowCol)

	// Warm light-theme outline ring.
	if lightTheme {
		fillEllipsePath(ops, cx, cy, rx+2.0, ry+2.0, LightOutlineColor)
	}
	// Main terracotta-lined cream cushion body.
	fillEllipsePath(ops, cx, cy+ry*0.10, rx, ry*0.92, color.NRGBA{R: 0xC4, G: 0x5F, B: 0x28, A: 0xFF})
	fillEllipsePath(ops, cx, cy-ry*0.04, rx*0.93, ry*0.82, color.NRGBA{R: 0xEF, G: 0xE2, B: 0xCE, A: 0xFF})
	// Soft warm cream top highlight + center tuft dimple.
	fillEllipsePath(ops, cx, cy-ry*0.22, rx*0.72, ry*0.44, color.NRGBA{R: 0xFA, G: 0xF2, B: 0xE4, A: 0xDD})
	fillEllipsePath(ops, cx, cy-ry*0.16, rx*0.13, ry*0.13, color.NRGBA{R: 0xBA, G: 0x5B, B: 0x27, A: 0xCC})
}

// DrawRig renders the posed 2D skeletal mascot, Catmull-Rom spline scarf ribbons, eye gaze/eyelids/bangs
// mask layering, optional props (globe, mug+steam, sparkles, loupe, knock ripples, wipe cloth),
// and light-theme warm outline into ops. Zero image decoding or atlas allocation occurs during DrawRig!
func DrawRig(ops *op.Ops, rs *RenderState, boxPx int) {
	if rs == nil || rs.Rig == nil || boxPx <= 0 {
		return
	}
	rig := rs.Rig
	c2b := ComputeCanvasToBoxTransform(rig, boxPx)

	// Edge clipping (intro peek / bottom, top, and side window/panel peeks).
	clipRect := image.Rect(0, 0, boxPx, boxPx)
	hasEdgeClip := false
	if rs.Pose.ClipBottomY > 0 && rs.Pose.ClipBottomY < rig.Spec.CanvasHeight+20 {
		_, clipY := c2b.Apply(0, rs.Pose.ClipBottomY)
		cy := int(math.Round(float64(clipY)))
		if cy < clipRect.Max.Y {
			clipRect.Max.Y = max(0, cy)
			hasEdgeClip = true
		}
	}
	if rs.Pose.ClipTopY > 0 && rs.Pose.ClipTopY < rig.Spec.CanvasHeight+20 {
		_, clipY := c2b.Apply(0, rs.Pose.ClipTopY)
		cy := int(math.Round(float64(clipY)))
		if cy > clipRect.Min.Y {
			clipRect.Min.Y = min(boxPx, cy)
			hasEdgeClip = true
		}
	}
	effLeftX := rs.Pose.ClipLeftX
	effRightX := rs.Pose.ClipRightX
	if rs.MirrorX {
		cw := rig.Spec.CanvasWidth
		newL, newR := float32(0), float32(0)
		if effRightX > 0 {
			newL = cw - effRightX
		}
		if effLeftX > 0 {
			newR = cw - effLeftX
		}
		effLeftX, effRightX = newL, newR
	}
	if effLeftX > 0 && effLeftX < rig.Spec.CanvasWidth+20 {
		clipX, _ := c2b.Apply(effLeftX, 0)
		cx := int(math.Round(float64(clipX)))
		if cx > clipRect.Min.X {
			clipRect.Min.X = min(boxPx, cx)
			hasEdgeClip = true
		}
	}
	if effRightX > 0 && effRightX < rig.Spec.CanvasWidth+20 {
		clipX, _ := c2b.Apply(effRightX, 0)
		cx := int(math.Round(float64(clipX)))
		if cx < clipRect.Max.X {
			clipRect.Max.X = max(0, cx)
			hasEdgeClip = true
		}
	}
	if hasEdgeClip {
		if clipRect.Empty() {
			return
		}
		defer clip.Rect(clipRect).Push(ops).Pop()
	}

	// When curled asleep at the home pouf, render the real cozy pose_curled_sleep sprite
	// aligned 1:1 onto poufSprite's exact cushion pixels (DrawPoufPx skips the standalone pouf
	// so exactly ONE plush terracotta pouf is visible at all times!).
	if sleepPart, sleepMat := curledSleepSprite(rs, boxPx); sleepPart != nil {
		drawTexturedPart(ops, sleepPart, sleepMat, rs.LightTheme)
		zx := sleepMat.Tx + float32(sleepPart.Width)*0.68*sleepMat.A
		zy := sleepMat.Ty + float32(sleepPart.Height)*0.08*sleepMat.D
		drawSleepZzz(ops, rs, c2b, zx, zy, rs.Pose.CurledSleepAlpha)
		return
	}

	eyeGlowDrawn := false
	drawEyeGlow := func() {
		if eyeGlowDrawn {
			return
		}
		eyeGlowDrawn = true
		drawWarmEyeGlow(ops, rs, c2b)
	}
	eyelidsDrawn := false
	drawEyelids := func() {
		if eyelidsDrawn {
			return
		}
		eyelidsDrawn = true
		if rs.Pose.EyelidClose <= 0.02 && rs.Pose.EyeSquint <= 0.02 && rs.Pose.EyeHappy <= 0.02 {
			return
		}
		drawProceduralEyelids(ops, rs, c2b)
	}

	var frontHandParts []*CompiledPart
	handsFront := rs.Pose.HandsInFront || rs.Pose.HandLVariant == "grip" || rs.Pose.HandRVariant == "grip"

	for i := range rig.Parts {
		part := &rig.Parts[i]

		// Standalone/special prop parts are rendered by their dedicated interactive hooks below.
		if isStandalonePropPart(part.Spec.ID) {
			continue
		}

		// Unified body already includes the full continuous cloak silhouette; skip legacy
		// cloak_back crescent completely on unified rigs (and when seated on legacy rigs).
		if part.Spec.ID == "cloak_back" && (rig.HasUnifiedBody || rs.Pose.SeatWeight > 0.25) {
			continue
		}

		// Handle variant groups (e.g. hand_l/hand_r/eye_l/eye_r/boot_l/boot_r) with guaranteed fallback.
		if !partVariantActive(rig, part, &rs.Pose) {
			continue
		}

		// Keep the cuffs and palms together when they pass in front of the scarf.
		if handsFront && (part.Spec.VariantGroup == "hand_l" || part.Spec.VariantGroup == "hand_r" ||
			((rs.Pose.WrapScarfInward > 0 || rs.Pose.MugAlpha > 0) && (part.Spec.ID == "sleeve_lower_l" || part.Spec.ID == "sleeve_lower_r"))) {
			frontHandParts = append(frontHandParts, part)
			continue
		}

		// Draw warm inner eye glow right AFTER dark face and strictly BEFORE eyes & bangs!
		if !eyeGlowDrawn && part.Spec.ZOrder >= 60 {
			drawEyeGlow()
		}

		// Draw eyelids right AFTER eyes and strictly BEFORE hair bangs so bangs mask eye glow!
		if !eyelidsDrawn && part.Spec.ZOrder >= 64 {
			drawEyelids()
		}

		// Globe parts fade smoothly with GlobeAlpha; skip completely when invisible.
		partOpacity := float32(1.0)
		if isGlobePart(part.Spec.ID) {
			if rs.GlobeAlpha <= 0.01 {
				continue
			}
			partOpacity = clampf(rs.GlobeAlpha, 0, 1)
		}

		// Deformable Catmull-Rom spline ribbon mesh (two independent scarf tails) via zero-crack bilinear rasterizer!
		if part.RibbonChain == 1 {
			drawRibbonMeshSoftware(ops, part, rs.ScarfL, c2b, rig.OutlineColor, rs.LightTheme, partOpacity)
			continue
		}
		if part.RibbonChain == 2 {
			drawRibbonMeshSoftware(ops, part, rs.ScarfR, c2b, rig.OutlineColor, rs.LightTheme, partOpacity)
			continue
		}

		// Unified linear-blend-skinned (LBS) 2D deformable mesh (unified_body / unified_bangs)!
		if part.Mesh != nil {
			drawDeformedMesh(ops, rs, part, c2b, partOpacity)
			continue
		}

		if part.BoneIdx < 0 || part.BoneIdx >= len(rs.World) {
			continue
		}

		// Skip atlas eyelid parts when eyes are fully open; draw them scaled/lowered with EyelidClose.
		if part.Spec.ID == "eyelid_l" || part.Spec.ID == "eyelid_r" {
			if rs.Pose.EyelidClose <= 0.04 {
				continue
			}
		}

		partMat := partWorldMatrix(part, rs.World[part.BoneIdx])
		screenMat := c2b.Mul(partMat)

		// Legacy multi-part fallback only: occlude dark lower lips of separate hood/face at collar.
		var collarClip clip.Stack
		behindCollar := !rig.HasUnifiedBody && rig.IdxCollar >= 0 && rig.IdxCollar < len(rs.World) &&
			(part.Spec.ID == "hood_back" || part.Spec.ID == "face" || part.Spec.ID == "hood_front")
		if behindCollar {
			m := c2b.Mul(rs.World[rig.IdxCollar])
			var p clip.Path
			p.Begin(ops)
			p.MoveTo(f32.Pt(m.Apply(-200, -240)))
			p.LineTo(f32.Pt(m.Apply(200, -240)))
			p.LineTo(f32.Pt(m.Apply(200, 80)))
			p.LineTo(f32.Pt(m.Apply(52, 0)))
			p.LineTo(f32.Pt(m.Apply(-52, 0)))
			p.LineTo(f32.Pt(m.Apply(-200, 80)))
			p.Close()
			collarClip = clip.Outline{Path: p.End()}.Op().Push(ops)
		}

		var faceClipStack clip.Stack
		hasFaceClip := false
		needsFaceClip := part.Spec.Mask == "face" ||
			part.Spec.VariantGroup == "eye_l" || part.Spec.VariantGroup == "eye_r" ||
			part.Spec.ID == "eye_l" || part.Spec.ID == "eye_r" ||
			part.Spec.ID == "eyelid_l" || part.Spec.ID == "eyelid_r"
		if needsFaceClip && rig.IdxHead >= 0 && rig.IdxHead < len(rs.World) {
			faceClipStack = pushFaceEllipseClip(ops, rig, rs.World[rig.IdxHead], c2b)
			hasFaceClip = true
		}

		if partOpacity < 0.995 {
			opSt := paint.PushOpacity(ops, partOpacity)
			drawTexturedPart(ops, part, screenMat, rs.LightTheme)
			opSt.Pop()
		} else {
			drawTexturedPart(ops, part, screenMat, rs.LightTheme)
		}

		if hasFaceClip {
			faceClipStack.Pop()
		}
		if behindCollar {
			collarClip.Pop()
		}
	}

	if !eyelidsDrawn {
		drawEyelids()
	}

	// 1. Front hands (grip, mug cupping, screen knock, screen wipe, loupe hold).
	for _, part := range frontHandParts {
		if part.BoneIdx < 0 || part.BoneIdx >= len(rs.World) {
			continue
		}
		screenMat := c2b.Mul(partWorldMatrix(part, rs.World[part.BoneIdx]))
		if rs.Pose.KnockAlpha > 0.05 {
			// Slight forward depth enlargement when pressing palms against glass!
			s := 1.0 + rs.Pose.KnockAlpha*0.18
			screenMat = screenMat.Mul(Mat2D{A: s, D: s, Tx: -float32(part.Width) * 0.5 * (s - 1), Ty: -float32(part.Height) * 0.5 * (s - 1)})
		}
		drawTexturedPart(ops, part, screenMat, rs.LightTheme)
	}

	// 2. Warm steaming mug cupped cleanly between both hands!
	if rs.Pose.MugAlpha > 0.02 {
		drawWarmMugProp(ops, rs, c2b)
	}

	// 3. Screen-knock concentric glass ripple rings around palms.
	if rs.Pose.KnockAlpha > 0.02 {
		drawKnockRipples(ops, rs, c2b)
	}

	// 4. Headpat floating warm golden sparkles rising around hood!
	if rs.Pose.SparkleAlpha > 0.02 {
		drawHeadpatSparkles(ops, rs, c2b)
	}

	// 5. Gentle floating sleep Zzz when dozing without the curled-sleep sprite.
	if rs.Pose.CurledSleepAlpha > 0.35 && rig.IdxHead >= 0 && rig.IdxHead < len(rs.World) {
		hx, hy := rs.World[rig.IdxHead].Apply(26, -56)
		sx, sy := c2b.Apply(hx, hy)
		drawSleepZzz(ops, rs, c2b, sx, sy, rs.Pose.CurledSleepAlpha)
	}
}

func isStandalonePropPart(id string) bool {
	switch id {
	case "pouf", "mug", "steam_1", "steam_2", "loupe", "binoculars", "sparkle", "zzz", "wipe_cloth",
		"pose_curled_sleep", "pose_plop", "pose_sit_pouf", "pose_sit_mug", "pose_hood_hide",
		"pose_peek_bottom", "pose_peek_side", "pose_peek_top", "pose_knock", "pose_wipe", "pose_search":
		return true
	default:
		return false
	}
}

func partVariantActive(rig *CompiledRig, part *CompiledPart, pose *SkeletonPose) bool {
	vg := part.Spec.VariantGroup
	if vg == "" {
		return true
	}
	v := part.Spec.Variant
	if v == "" {
		v = "default"
	}
	avail := rig.VariantAvailable[vg]
	pick := func(desired string, fallbacks ...string) string {
		if desired != "" && avail[desired] {
			return desired
		}
		for _, fb := range fallbacks {
			if avail[fb] {
				return fb
			}
		}
		return desired
	}
	switch vg {
	case "hand_l":
		return v == pick(pose.HandLVariant, "relaxed", "open", "default")
	case "hand_r":
		return v == pick(pose.HandRVariant, "relaxed", "open", "default")
	case "eye_l", "eye_r":
		want := "normal"
		switch {
		case pose.EyelidClose >= 0.85:
			want = "sleep"
		case pose.EyeHappy >= 0.45:
			want = "happy"
		case pose.EyeSquint >= 0.45:
			want = "squint"
		case pose.EyeWide >= 0.45:
			want = "wide"
		}
		return v == pick(want, "normal", "default")
	case "boot_l", "boot_r":
		return v == pick("front", "default", "side")
	default:
		return v == pick("default", "normal", "open", "front")
	}
}

func isGlobePart(id string) bool {
	return id == "globe" || id == "globe_ring_1" || id == "globe_ring_2" || id == "globe_glow"
}

// partWorldMatrix computes the matrix mapping part pixel coordinates [0..W, 0..H] to canonical canvas coordinates.
func partWorldMatrix(part *CompiledPart, boneWorld Mat2D) Mat2D {
	sx := part.Spec.Scale[0]
	sy := part.Spec.Scale[1]
	if sx == 0 {
		sx = 1
	}
	if sy == 0 {
		sy = 1
	}
	px := part.Spec.Pivot[0] * float32(part.Width)
	py := part.Spec.Pivot[1] * float32(part.Height)
	local := Mat2D{
		A:  sx,
		D:  sy,
		Tx: part.Spec.Offset[0] - px*sx,
		Ty: part.Spec.Offset[1] - py*sy,
	}
	return boneWorld.Mul(local)
}

func drawTexturedPart(ops *op.Ops, part *CompiledPart, screenMat Mat2D, lightTheme bool) {
	if lightTheme && part.LightPad > 0 {
		pad := float32(part.LightPad)
		screenMat = screenMat.Mul(Mat2D{A: 1, D: 1, Tx: -pad, Ty: -pad})
	}
	aff := op.Affine(screenMat.ToGioAffine()).Push(ops)
	if lightTheme {
		part.LightOp.Add(ops)
	} else {
		part.DarkOp.Add(ops)
	}
	paint.PaintOp{}.Add(ops)
	aff.Pop()
}

func pushFaceEllipseClip(ops *op.Ops, rig *CompiledRig, headWorld Mat2D, c2b Mat2D) clip.Stack {
	fm := rig.Spec.FaceMask
	m := c2b.Mul(headWorld)
	// Slightly generous 0.54x ellipse keeps eyes symmetrically visible on moderate tilts while
	// remaining strictly inside the dark face cavity and strictly beneath hair bangs!
	var p clip.Path
	p.Begin(ops)
	rx := fm.Width * 0.54
	ry := fm.Height * 0.54
	const segs = 24
	for i := 0; i < segs; i++ {
		ang := float64(i) * 2.0 * math.Pi / float64(segs)
		lx := fm.CenterX + float32(math.Cos(ang))*rx
		ly := fm.CenterY + float32(math.Sin(ang))*ry
		sx, sy := m.Apply(lx, ly)
		if i == 0 {
			p.MoveTo(f32.Pt(sx, sy))
		} else {
			p.LineTo(f32.Pt(sx, sy))
		}
	}
	p.Close()
	return clip.Outline{Path: p.End()}.Op().Push(ops)
}

func drawWarmEyeGlow(ops *op.Ops, rs *RenderState, c2b Mat2D) {
	rig := rs.Rig
	if rig.IdxHead < 0 || rig.IdxHead >= len(rs.World) {
		return
	}
	openFactor := clampf(1.0-rs.Pose.EyelidClose*0.92, 0, 1)
	if openFactor <= 0.05 {
		return
	}
	faceClip := pushFaceEllipseClip(ops, rig, rs.World[rig.IdxHead], c2b)
	defer faceClip.Pop()

	drawGlowFor := func(eyeIdx int) {
		if eyeIdx < 0 || eyeIdx >= len(rs.World) {
			return
		}
		m := c2b.Mul(rs.World[eyeIdx])
		rings := []struct {
			rx, ry float32
			col    color.NRGBA
		}{
			{17.5, 10.0, color.NRGBA{R: 0xFF, G: 0xB2, B: 0x4E, A: clampByte(float64(46 * openFactor))}},
			{12.5, 7.0, color.NRGBA{R: 0xFF, G: 0xDF, B: 0x90, A: clampByte(float64(96 * openFactor))}},
		}
		const segs = 18
		for _, rg := range rings {
			var p clip.Path
			p.Begin(ops)
			for i := 0; i < segs; i++ {
				ang := float64(i) * 2.0 * math.Pi / float64(segs)
				sx, sy := m.Apply(float32(math.Cos(ang))*rg.rx, float32(math.Sin(ang))*rg.ry)
				if i == 0 {
					p.MoveTo(f32.Pt(sx, sy))
				} else {
					p.LineTo(f32.Pt(sx, sy))
				}
			}
			p.Close()
			paint.FillShape(ops, rg.col, clip.Outline{Path: p.End()}.Op())
		}
	}
	drawGlowFor(rig.IdxEyeL)
	drawGlowFor(rig.IdxEyeR)
}

func drawProceduralEyelids(ops *op.Ops, rs *RenderState, c2b Mat2D) {
	rig := rs.Rig
	if rig.IdxHead < 0 || rig.IdxHead >= len(rs.World) {
		return
	}
	faceClip := pushFaceEllipseClip(ops, rig, rs.World[rig.IdxHead], c2b)
	defer faceClip.Pop()

	lidCol := rs.EyeLidDarkCol
	if lidCol.A == 0 {
		if rig.HasUnifiedBody {
			lidCol = color.NRGBA{R: 0x27, G: 0x1E, B: 0x16, A: 0xFF}
		} else {
			lidCol = color.NRGBA{R: 0x16, G: 0x13, B: 0x12, A: 0xFF}
		}
	}

	fm := rig.Spec.FaceMask
	halfW := maxf(20, fm.Width*0.28)
	eyeH := maxf(14, fm.Height*0.24)

	drawLidForEye := func(eyeIdx int) {
		if eyeIdx < 0 || eyeIdx >= len(rs.World) {
			return
		}
		m := c2b.Mul(rs.World[eyeIdx])
		closeAmt := clampf(rs.Pose.EyelidClose, 0, 1)
		squint := clampf(rs.Pose.EyeSquint, 0, 1)
		happy := clampf(rs.Pose.EyeHappy, 0, 1)

		upperDrop := maxf(closeAmt, squint*0.48)
		if upperDrop > 0.02 {
			topY := -eyeH * 1.45
			botY := lerpf(-eyeH*0.85, eyeH*0.95, upperDrop)
			var p clip.Path
			p.Begin(ops)
			x0, y0 := m.Apply(-halfW, topY)
			x1, y1 := m.Apply(halfW, topY)
			x2, y2 := m.Apply(halfW, botY)
			x3, y3 := m.Apply(-halfW, botY)
			p.MoveTo(f32.Pt(x0, y0))
			p.LineTo(f32.Pt(x1, y1))
			p.LineTo(f32.Pt(x2, y2))
			p.LineTo(f32.Pt(x3, y3))
			p.Close()
			paint.FillShape(ops, lidCol, clip.Outline{Path: p.End()}.Op())
		}

		lowerRise := maxf(happy*0.58, squint*0.36)
		if lowerRise > 0.02 {
			botY := eyeH * 1.45
			topY := lerpf(eyeH*0.85, -eyeH*0.10, lowerRise)
			var p clip.Path
			p.Begin(ops)
			x0, y0 := m.Apply(-halfW, topY)
			x1, y1 := m.Apply(halfW, topY)
			x2, y2 := m.Apply(halfW, botY)
			x3, y3 := m.Apply(-halfW, botY)
			p.MoveTo(f32.Pt(x0, y0))
			p.LineTo(f32.Pt(x1, y1))
			p.LineTo(f32.Pt(x2, y2))
			p.LineTo(f32.Pt(x3, y3))
			p.Close()
			paint.FillShape(ops, lidCol, clip.Outline{Path: p.End()}.Op())
		}
	}

	drawLidForEye(rig.IdxEyeL)
	drawLidForEye(rig.IdxEyeR)
}

// --- New Cozy Interactive Props & FX ---

func fillEllipsePath(ops *op.Ops, cx, cy, rx, ry float32, col color.NRGBA) {
	if col.A == 0 || rx <= 0.5 || ry <= 0.5 {
		return
	}
	var p clip.Path
	p.Begin(ops)
	const segs = 20
	for i := 0; i < segs; i++ {
		ang := float64(i) * 2.0 * math.Pi / float64(segs)
		sx := cx + float32(math.Cos(ang))*rx
		sy := cy + float32(math.Sin(ang))*ry
		if i == 0 {
			p.MoveTo(f32.Pt(sx, sy))
		} else {
			p.LineTo(f32.Pt(sx, sy))
		}
	}
	p.Close()
	paint.FillShape(ops, col, clip.Outline{Path: p.End()}.Op())
}

func fill4PointStar(ops *op.Ops, cx, cy, rOuter, rInner float32, col color.NRGBA) {
	if col.A == 0 || rOuter <= 0.5 {
		return
	}
	var p clip.Path
	p.Begin(ops)
	for i := 0; i < 8; i++ {
		ang := float64(i) * math.Pi / 4.0
		rad := rOuter
		if i%2 == 1 {
			rad = rInner
		}
		x := cx + float32(math.Cos(ang))*rad
		y := cy + float32(math.Sin(ang))*rad
		if i == 0 {
			p.MoveTo(f32.Pt(x, y))
		} else {
			p.LineTo(f32.Pt(x, y))
		}
	}
	p.Close()
	paint.FillShape(ops, col, clip.Outline{Path: p.End()}.Op())
}

func drawHeadpatSparkles(ops *op.Ops, rs *RenderState, c2b Mat2D) {
	rig := rs.Rig
	if rig.IdxHead < 0 || rig.IdxHead >= len(rs.World) {
		return
	}
	alpha := clampf(rs.Pose.SparkleAlpha, 0, 1)
	hx, hy := rs.World[rig.IdxHead].Apply(0, -68)
	scx, scy := c2b.Apply(hx, hy)
	scale := c2b.A

	offsets := [5][3]float32{
		{-72, -26, 0.0},
		{68, -32, 0.28},
		{-40, -68, 0.56},
		{42, -64, 0.78},
		{0, -69, 0.14},
	}
	var sparklePart *CompiledPart
	if idx, ok := rig.PartByID["sparkle"]; ok && idx >= 0 && idx < len(rig.Parts) && rig.Parts[idx].Width > 0 {
		sparklePart = &rig.Parts[idx]
	}

	for _, o := range offsets {
		cycle := float32(math.Mod(float64(rs.Phase*0.85+o[2]), 1.0))
		env := float32(math.Sin(float64(cycle)*math.Pi)) * alpha
		if env <= 0.08 {
			continue
		}
		x := scx + (o[0]+float32(math.Sin(float64(rs.Phase*2.2+o[2]*6)))*6)*scale
		y := scy + (o[1]-cycle*28)*scale
		if sparklePart != nil {
			pSc := ((30.0 + 14.0*env) * scale) / float32(sparklePart.Width)
			opSt := paint.PushOpacity(ops, env)
			drawTexturedPart(ops, sparklePart, Mat2D{
				A:  pSc,
				D:  pSc,
				Tx: x - float32(sparklePart.Width)*0.5*pSc,
				Ty: y - float32(sparklePart.Height)*0.5*pSc,
			}, false)
			opSt.Pop()
			continue
		}
		rOut := (8.5 + 3.5*env) * scale
		glowCol := color.NRGBA{R: 0xFF, G: 0xD2, B: 0x70, A: clampByte(float64(90 * env))}
		starCol := color.NRGBA{R: 0xFF, G: 0xF4, B: 0xC8, A: clampByte(float64(235 * env))}
		fillEllipsePath(ops, x, y, rOut*1.2, rOut*1.2, glowCol)
		fill4PointStar(ops, x, y, rOut, rOut*0.32, starCol)
	}
}

func drawSleepZzz(ops *op.Ops, rs *RenderState, c2b Mat2D, anchorX, anchorY, alpha float32) {
	rig := rs.Rig
	if alpha <= 0.05 || rig == nil {
		return
	}
	sc := c2b.A
	var zzzPart *CompiledPart
	if idx, ok := rig.PartByID["zzz"]; ok && idx >= 0 && idx < len(rig.Parts) && rig.Parts[idx].Width > 0 {
		zzzPart = &rig.Parts[idx]
	}
	for k := 0; k < 2; k++ {
		cycle := float32(math.Mod(float64(rs.Phase*0.42+float32(k)*0.5), 1.0))
		env := float32(math.Sin(float64(cycle)*math.Pi)) * alpha * 0.85
		if env <= 0.05 {
			continue
		}
		x := anchorX + (float32(k)*12.0+cycle*16.0)*sc
		y := anchorY - cycle*38.0*sc
		if zzzPart != nil {
			pSc := ((18.0 + 10.0*cycle) * sc) / float32(zzzPart.Width)
			opSt := paint.PushOpacity(ops, env)
			drawTexturedPart(ops, zzzPart, Mat2D{
				A:  pSc,
				D:  pSc,
				Tx: x - float32(zzzPart.Width)*0.5*pSc,
				Ty: y - float32(zzzPart.Height)*0.5*pSc,
			}, false)
			opSt.Pop()
		} else {
			r := (4.0 + 3.0*cycle) * sc
			col := color.NRGBA{R: 0xFF, G: 0xE6, B: 0xA8, A: clampByte(float64(150 * env))}
			fillEllipsePath(ops, x, y, r, r, col)
		}
	}
}

func drawWarmMugProp(ops *op.Ops, rs *RenderState, c2b Mat2D) {
	rig := rs.Rig
	alpha := clampf(rs.Pose.MugAlpha, 0, 1)
	cx, cy := float32(256), float32(286)
	if rig.IdxHandL >= 0 && rig.IdxHandR >= 0 && rig.IdxHandL < len(rs.World) && rig.IdxHandR < len(rs.World) {
		lx, ly := rs.World[rig.IdxHandL].Apply(0, 0)
		rx, ry := rs.World[rig.IdxHandR].Apply(0, 0)
		cx = (lx + rx) * 0.5
		cy = (ly + ry) * 0.5
	}
	sx, sy := c2b.Apply(cx, cy)
	sc := c2b.A

	if idx, ok := rig.PartByID["mug"]; ok && idx >= 0 && idx < len(rig.Parts) {
		part := &rig.Parts[idx]
		if part.Width > 0 && part.Height > 0 {
			pSc := (56 * sc) / float32(part.Width)
			opSt := paint.PushOpacity(ops, alpha)
			drawTexturedPart(ops, part, Mat2D{
				A:  pSc,
				D:  pSc,
				Tx: sx - float32(part.Width)*0.5*pSc,
				Ty: sy - float32(part.Height)*0.5*pSc,
			}, rs.LightTheme)
			opSt.Pop()
		}
	} else {
		// Warm ceramic mug matching v3 cream + terracotta band.
		w := 24 * sc
		h := 26 * sc
		if rs.LightTheme {
			fillEllipsePath(ops, sx, sy, w*0.72+1.5, h*0.64+1.5, color.NRGBA{R: 0x85, G: 0x6B, B: 0x52, A: clampByte(float64(220 * alpha))})
		}
		fillEllipsePath(ops, sx, sy, w*0.68, h*0.60, color.NRGBA{R: 0xF5, G: 0xE9, B: 0xD6, A: clampByte(float64(250 * alpha))})
		fillEllipsePath(ops, sx, sy+h*0.05, w*0.64, h*0.18, color.NRGBA{R: 0xC8, G: 0x5E, B: 0x28, A: clampByte(float64(235 * alpha))})
		fillEllipsePath(ops, sx, sy-h*0.40, w*0.58, h*0.18, color.NRGBA{R: 0x4A, G: 0x2B, B: 0x1A, A: clampByte(float64(235 * alpha))})
	}

	// 3 soft curling warm steam wisps rising smoothly above the mug (uses atlas steam_1/steam_2 when packed)!
	var steamParts [2]*CompiledPart
	if idx, ok := rig.PartByID["steam_1"]; ok && idx >= 0 && idx < len(rig.Parts) && rig.Parts[idx].Width > 0 {
		steamParts[0] = &rig.Parts[idx]
	}
	if idx, ok := rig.PartByID["steam_2"]; ok && idx >= 0 && idx < len(rig.Parts) && rig.Parts[idx].Width > 0 {
		steamParts[1] = &rig.Parts[idx]
	}
	for k := 0; k < 3; k++ {
		cycle := float32(math.Mod(float64(rs.Phase*0.55+float32(k)*0.33), 1.0))
		env := float32(math.Sin(float64(cycle)*math.Pi)) * alpha
		if env <= 0.05 {
			continue
		}
		wx := sx + (float32(k-1)*9.0+float32(math.Sin(float64(cycle*5.0+float32(k))))*5.5)*sc
		wy := sy - (20.0+cycle*44.0)*sc
		sp := steamParts[k%2]
		if sp != nil {
			pSc := ((22.0 + cycle*14.0) * sc) / float32(sp.Width)
			opSt := paint.PushOpacity(ops, env*0.85)
			drawTexturedPart(ops, sp, Mat2D{
				A:  pSc,
				D:  pSc,
				Tx: wx - float32(sp.Width)*0.5*pSc,
				Ty: wy - float32(sp.Height)*0.9*pSc,
			}, false)
			opSt.Pop()
			continue
		}
		r := (4.0 + cycle*4.5) * sc
		steamCol := color.NRGBA{R: 0xFF, G: 0xF4, B: 0xE2, A: clampByte(float64(115 * env))}
		if rs.LightTheme {
			steamCol = color.NRGBA{R: 0x9E, G: 0x84, B: 0x6C, A: clampByte(float64(95 * env))}
		}
		fillEllipsePath(ops, wx, wy, r*0.85, r*1.35, steamCol)
	}
}

func drawKnockRipples(ops *op.Ops, rs *RenderState, c2b Mat2D) {
	rig := rs.Rig
	a := clampf(rs.Pose.KnockAlpha, 0, 1)
	sc := c2b.A
	for _, hIdx := range []int{rig.IdxHandL, rig.IdxHandR} {
		if hIdx < 0 || hIdx >= len(rs.World) {
			continue
		}
		hx, hy := rs.World[hIdx].Apply(0, 0)
		sx, sy := c2b.Apply(hx, hy)
		r1 := (14 + (1-a)*22) * sc
		col := color.NRGBA{R: 0xFF, G: 0xDA, B: 0x9C, A: clampByte(float64(95 * a))}
		if rs.LightTheme {
			col = color.NRGBA{R: 0xB8, G: 0x6A, B: 0x2E, A: clampByte(float64(85 * a))}
		}
		fillEllipsePath(ops, sx, sy, r1, r1, col)
	}
}

// subdivideCatmullRom smoothly subdivides a 5-8 node physics chain into 18-25 C1-continuous
// spline points (zero heap allocations via caller-provided stack buffer) eliminating polygon kinks!
func subdivideCatmullRom(nodes []Vec2, subSteps int, out []Vec2) []Vec2 {
	n := len(nodes)
	if n < 2 {
		return nodes
	}
	if subSteps < 1 {
		subSteps = 1
	}
	res := out[:0]
	for i := 0; i < n-1; i++ {
		p1 := nodes[i]
		p2 := nodes[i+1]
		var p0, p3 Vec2
		if i == 0 {
			p0 = Vec2{X: 2*p1.X - p2.X, Y: 2*p1.Y - p2.Y}
		} else {
			p0 = nodes[i-1]
		}
		if i+2 >= n {
			p3 = Vec2{X: 2*p2.X - p1.X, Y: 2*p2.Y - p1.Y}
		} else {
			p3 = nodes[i+2]
		}
		for s := 0; s < subSteps; s++ {
			t := float32(s) / float32(subSteps)
			t2 := t * t
			t3 := t2 * t
			x := 0.5 * ((2 * p1.X) +
				(-p0.X+p2.X)*t +
				(2*p0.X-5*p1.X+4*p2.X-p3.X)*t2 +
				(-p0.X+3*p1.X-3*p2.X+p3.X)*t3)
			y := 0.5 * ((2 * p1.Y) +
				(-p0.Y+p2.Y)*t +
				(2*p0.Y-5*p1.Y+4*p2.Y-p3.Y)*t2 +
				(-p0.Y+3*p1.Y-3*p2.Y+p3.Y)*t3)
			res = append(res, Vec2{X: x, Y: y})
		}
	}
	res = append(res, nodes[n-1])
	return res
}

// drawRibbonMesh deforms a textured scarf/cloth strip along Catmull-Rom subdivided physics nodes
// (24 smooth segments => zero sharp polygon elbows!) using exact per-triangle UV-to-screen affine mapping.
func drawRibbonMesh(ops *op.Ops, part *CompiledPart, nodes []Vec2, c2b Mat2D, lightTheme bool, opacity float32) {
	if len(nodes) < 2 || part.Width <= 0 || part.Height <= 0 || opacity <= 0.01 {
		return
	}
	wStart := float32(28)
	wEnd := float32(36)
	uvAlongY := false
	if part.Spec.Ribbon != nil {
		if part.Spec.Ribbon.WidthStart > 0 {
			wStart = part.Spec.Ribbon.WidthStart
		}
		if part.Spec.Ribbon.WidthEnd > 0 {
			wEnd = part.Spec.Ribbon.WidthEnd
		}
		if part.Spec.Ribbon.UVAxis == "y" {
			uvAlongY = true
		}
	}

	var splineBuf [32]Vec2
	smoothNodes := subdivideCatmullRom(nodes, 4, splineBuf[:0])
	n := len(smoothNodes)
	if n < 2 {
		return
	}

	var leftBuf [32]Vec2
	var rightBuf [32]Vec2
	leftPts := leftBuf[:n]
	rightPts := rightBuf[:n]

	for i := 0; i < n; i++ {
		var tx, ty float32
		if i == 0 {
			tx = smoothNodes[1].X - smoothNodes[0].X
			ty = smoothNodes[1].Y - smoothNodes[0].Y
		} else if i == n-1 {
			tx = smoothNodes[n-1].X - smoothNodes[n-2].X
			ty = smoothNodes[n-1].Y - smoothNodes[n-2].Y
		} else {
			tx = smoothNodes[i+1].X - smoothNodes[i-1].X
			ty = smoothNodes[i+1].Y - smoothNodes[i-1].Y
		}
		l := float32(math.Hypot(float64(tx), float64(ty)))
		if l < 1e-4 {
			tx, ty, l = 1, 0, 1
		}
		nx := -ty / l
		ny := tx / l

		u := float32(i) / float32(n-1)
		halfW := lerpf(wStart, wEnd, u) * 0.5
		pLx, pLy := c2b.Apply(smoothNodes[i].X+nx*halfW, smoothNodes[i].Y+ny*halfW)
		pRx, pRy := c2b.Apply(smoothNodes[i].X-nx*halfW, smoothNodes[i].Y-ny*halfW)
		leftPts[i] = Vec2{X: pLx, Y: pLy}
		rightPts[i] = Vec2{X: pRx, Y: pRy}
	}

	var opStack paint.OpacityStack
	if opacity < 0.995 {
		opStack = paint.PushOpacity(ops, opacity)
		defer opStack.Pop()
	}

	// Clip the entire scarf ribbon to ONE continuous razor-smooth 48-vertex Catmull-Rom spline hull
	// so adjacent slice overlap never creates scalloped sawtooth steps along the outer silhouette!
	var hull clip.Path
	hull.Begin(ops)
	hull.MoveTo(f32.Pt(leftPts[0].X, leftPts[0].Y))
	for i := 1; i < n; i++ {
		hull.LineTo(f32.Pt(leftPts[i].X, leftPts[i].Y))
	}
	for i := n - 1; i >= 0; i-- {
		hull.LineTo(f32.Pt(rightPts[i].X, rightPts[i].Y))
	}
	hull.Close()
	hullClip := clip.Outline{Path: hull.End()}.Op().Push(ops)
	defer hullClip.Pop()

	imgW := float32(part.Width)
	imgH := float32(part.Height)
	pad := float32(0)
	if lightTheme && part.LightPad > 0 {
		pad = float32(part.LightPad)
	}

	for i := 0; i < n-1; i++ {
		u0 := float32(i) / float32(n-1)
		u1 := float32(i+1) / float32(n-1)

		var s0L, s0R, s1L, s1R Vec2
		if !uvAlongY {
			s0L = Vec2{X: pad + u0*imgW, Y: 0}
			s0R = Vec2{X: pad + u0*imgW, Y: imgH + 2*pad}
			s1L = Vec2{X: pad + u1*imgW, Y: 0}
			s1R = Vec2{X: pad + u1*imgW, Y: imgH + 2*pad}
		} else {
			s0L = Vec2{X: 0, Y: pad + u0*imgH}
			s0R = Vec2{X: imgW + 2*pad, Y: pad + u0*imgH}
			s1L = Vec2{X: 0, Y: pad + u1*imgH}
			s1R = Vec2{X: imgW + 2*pad, Y: pad + u1*imgH}
		}

		d0L, d0R := leftPts[i], rightPts[i]
		d1L, d1R := leftPts[i+1], rightPts[i+1]

		// Extend each quad slice ONLY along the tangent direction (ZERO perpendicular normal flare!)
		// so consecutive slices overlap smoothly with zero hairline gaps AND zero scalloped alpha edges!
		tLx, tLy := d1L.X-d0L.X, d1L.Y-d0L.Y
		tLL := float32(math.Hypot(float64(tLx), float64(tLy)))
		if tLL > 1e-4 {
			tLx, tLy = tLx/tLL*0.55, tLy/tLL*0.55
		}
		tRx, tRy := d1R.X-d0R.X, d1R.Y-d0R.Y
		tRL := float32(math.Hypot(float64(tRx), float64(tRy)))
		if tRL > 1e-4 {
			tRx, tRy = tRx/tRL*0.55, tRy/tRL*0.55
		}
		e0L := Vec2{X: d0L.X - tLx, Y: d0L.Y - tLy}
		e1L := Vec2{X: d1L.X + tLx, Y: d1L.Y + tLy}
		e0R := Vec2{X: d0R.X - tRx, Y: d0R.Y - tRy}
		e1R := Vec2{X: d1R.X + tRx, Y: d1R.Y + tRy}

		// Draw one full quad (clipped cleanly to the extended quad, sharing exact affine transform per triangle)
		drawTexturedTriangleExact(ops, part, lightTheme, s0L, s1L, s1R, d0L, d1L, d1R, e0L, e1L, e1R)
		drawTexturedTriangleExact(ops, part, lightTheme, s0L, s1R, s0R, d0L, d1R, d0R, e0L, e1R, e0R)
	}
}

func drawTexturedTriangleExact(ops *op.Ops, part *CompiledPart, lightTheme bool, s0, s1, s2, d0, d1, d2, c0, c1, c2 Vec2) {
	mat, ok := triangleAffine(s0, s1, s2, d0, d1, d2)
	if !ok {
		return
	}
	var p clip.Path
	p.Begin(ops)
	p.MoveTo(f32.Pt(c0.X, c0.Y))
	p.LineTo(f32.Pt(c1.X, c1.Y))
	p.LineTo(f32.Pt(c2.X, c2.Y))
	p.Close()

	cl := clip.Outline{Path: p.End()}.Op().Push(ops)
	aff := op.Affine(mat.ToGioAffine()).Push(ops)
	if lightTheme {
		part.LightOp.Add(ops)
	} else {
		part.DarkOp.Add(ops)
	}
	paint.PaintOp{}.Add(ops)
	aff.Pop()
	cl.Pop()
}

func triangleAffine(s0, s1, s2, d0, d1, d2 Vec2) (Mat2D, bool) {
	u1x := s1.X - s0.X
	u1y := s1.Y - s0.Y
	u2x := s2.X - s0.X
	u2y := s2.Y - s0.Y
	det := u1x*u2y - u1y*u2x
	if math.Abs(float64(det)) < 1e-5 {
		return Mat2DIdentity(), false
	}
	invDet := 1.0 / det

	v1x := d1.X - d0.X
	v1y := d1.Y - d0.Y
	v2x := d2.X - d0.X
	v2y := d2.Y - d0.Y

	a := (v1x*u2y - v2x*u1y) * invDet
	c := (-v1x*u2x + v2x*u1x) * invDet
	b := (v1y*u2y - v2y*u1y) * invDet
	d := (-v1y*u2x + v2y*u1x) * invDet
	tx := d0.X - a*s0.X - c*s0.Y
	ty := d0.Y - b*s0.X - d*s0.Y
	return Mat2D{A: a, B: b, C: c, D: d, Tx: tx, Ty: ty}, true
}

// HitTestRenderState performs exact alpha silhouette hit-testing in box-local pixel space (0..boxPx)
// across all solid posed parts (part.Spec.HitSolid == true, EXCLUDING faint eye/globe glow!)
// and live scarf physics ribbons!
func HitTestRenderState(rs *RenderState, boxPx int, localX, localY float32) bool {
	if rs == nil || rs.Rig == nil || boxPx <= 0 {
		return false
	}
	if localX < 0 || localY < 0 || localX > float32(boxPx) || localY > float32(boxPx) {
		return false
	}
	if sleepPart, sleepMat := curledSleepSprite(rs, boxPx); sleepPart != nil {
		if inv, ok := sleepMat.Invert(); ok {
			px, py := inv.Apply(localX, localY)
			ix := int(math.Floor(float64(px)))
			iy := int(math.Floor(float64(py)))
			if ix >= -1 && ix <= sleepPart.Width && iy >= -1 && iy <= sleepPart.Height {
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						if sleepPart.AlphaAt(ix+dx, iy+dy) >= HitAlphaThreshold {
							return true
						}
					}
				}
			}
		}
		return false
	}
	rig := rs.Rig
	c2b := ComputeCanvasToBoxTransform(rig, boxPx)

	if rs.Pose.ClipBottomY > 0 {
		_, clipY := c2b.Apply(0, rs.Pose.ClipBottomY)
		if localY > clipY {
			return false
		}
	}

	invC2B, ok := c2b.Invert()
	if !ok {
		return false
	}
	canvasX, canvasY := invC2B.Apply(localX, localY)

	for i := len(rig.Parts) - 1; i >= 0; i-- {
		part := &rig.Parts[i]
		if isStandalonePropPart(part.Spec.ID) || !part.Spec.HitSolid || !partVariantActive(rig, part, &rs.Pose) {
			continue
		}
		if part.Spec.ID == "cloak_back" && (rig.HasUnifiedBody || rs.Pose.SeatWeight > 0.25) {
			continue
		}
		if part.RibbonChain == 1 || part.RibbonChain == 2 {
			nodes := rs.ScarfL
			if part.RibbonChain == 2 {
				nodes = rs.ScarfR
			}
			if hitTestRibbon(part, nodes, canvasX, canvasY) {
				return true
			}
			continue
		}
		if part.Mesh != nil {
			if hitTestDeformedMesh(rs, part, canvasX, canvasY) {
				return true
			}
			continue
		}
		if part.BoneIdx < 0 || part.BoneIdx >= len(rs.World) {
			continue
		}
		partMat := partWorldMatrix(part, rs.World[part.BoneIdx])
		invPart, ok := partMat.Invert()
		if !ok {
			continue
		}
		px, py := invPart.Apply(canvasX, canvasY)
		ix := int(math.Floor(float64(px)))
		iy := int(math.Floor(float64(py)))
		if ix < -1 || ix > part.Width || iy < -1 || iy > part.Height {
			continue
		}
		for dy := -1; dy <= 1; dy++ {
			for dx := -1; dx <= 1; dx++ {
				if part.AlphaAt(ix+dx, iy+dy) >= HitAlphaThreshold {
					return true
				}
			}
		}
	}
	return false
}

func hitTestRibbon(part *CompiledPart, nodes []Vec2, cx, cy float32) bool {
	if len(nodes) < 2 {
		return false
	}
	wStart := float32(28)
	wEnd := float32(36)
	if part.Spec.Ribbon != nil {
		if part.Spec.Ribbon.WidthStart > 0 {
			wStart = part.Spec.Ribbon.WidthStart
		}
		if part.Spec.Ribbon.WidthEnd > 0 {
			wEnd = part.Spec.Ribbon.WidthEnd
		}
	}
	for i := 0; i < len(nodes)-1; i++ {
		a, b := nodes[i], nodes[i+1]
		abx, aby := b.X-a.X, b.Y-a.Y
		len2 := abx*abx + aby*aby
		var t float32
		if len2 > 1e-4 {
			t = clampf(((cx-a.X)*abx+(cy-a.Y)*aby)/len2, 0, 1)
		}
		px := a.X + abx*t
		py := a.Y + aby*t
		u := (float32(i) + t) / float32(len(nodes)-1)
		halfW := lerpf(wStart, wEnd, u) * 0.5
		if float32(math.Hypot(float64(cx-px), float64(cy-py))) <= halfW {
			return true
		}
	}
	return false
}

// ComputeTightInteractiveBoundsPx computes the tight pixel bounding box around all live solid
// character parts (excluding transparent margins and faint glow) inside [0..boxPx, 0..boxPx].
func ComputeTightInteractiveBoundsPx(rs *RenderState, boxPx int) image.Rectangle {
	if rs == nil || rs.Rig == nil || boxPx <= 0 {
		return image.Rectangle{}
	}
	if sleepPart, sleepMat := curledSleepSprite(rs, boxPx); sleepPart != nil && !sleepPart.OpaqueRect.Empty() {
		r := sleepPart.OpaqueRect
		x0, y0 := sleepMat.Apply(float32(r.Min.X), float32(r.Min.Y))
		x1, y1 := sleepMat.Apply(float32(r.Max.X), float32(r.Max.Y))
		return image.Rect(
			int(math.Floor(float64(minf(x0, x1)))),
			int(math.Floor(float64(minf(y0, y1)))),
			int(math.Ceil(float64(maxf(x0, x1)))),
			int(math.Ceil(float64(maxf(y0, y1)))),
		).Intersect(image.Rect(0, 0, boxPx, boxPx))
	}
	rig := rs.Rig
	c2b := ComputeCanvasToBoxTransform(rig, boxPx)

	minX, minY := float32(boxPx), float32(boxPx)
	maxX, maxY := float32(0), float32(0)
	expandPt := func(x, y float32) {
		if x < minX {
			minX = x
		}
		if y < minY {
			minY = y
		}
		if x > maxX {
			maxX = x
		}
		if y > maxY {
			maxY = y
		}
	}

	for i := range rig.Parts {
		part := &rig.Parts[i]
		if isStandalonePropPart(part.Spec.ID) || !part.Spec.HitSolid || !partVariantActive(rig, part, &rs.Pose) {
			continue
		}
		if part.Spec.ID == "cloak_back" && (rig.HasUnifiedBody || rs.Pose.SeatWeight > 0.25) {
			continue
		}
		if part.RibbonChain == 1 || part.RibbonChain == 2 {
			nodes := rs.ScarfL
			if part.RibbonChain == 2 {
				nodes = rs.ScarfR
			}
			for _, nd := range nodes {
				sx, sy := c2b.Apply(nd.X, nd.Y)
				expandPt(sx-12, sy-12)
				expandPt(sx+12, sy+12)
			}
			continue
		}
		if part.Mesh != nil {
			deformedMeshBoundsPx(rs, part, c2b, expandPt)
			continue
		}
		if part.BoneIdx < 0 || part.BoneIdx >= len(rs.World) || part.OpaqueRect.Empty() {
			continue
		}
		m := c2b.Mul(partWorldMatrix(part, rs.World[part.BoneIdx]))
		r := part.OpaqueRect
		corners := [4][2]float32{
			{float32(r.Min.X), float32(r.Min.Y)},
			{float32(r.Max.X), float32(r.Min.Y)},
			{float32(r.Max.X), float32(r.Max.Y)},
			{float32(r.Min.X), float32(r.Max.Y)},
		}
		for _, c := range corners {
			sx, sy := m.Apply(c[0], c[1])
			expandPt(sx, sy)
		}
	}

	if minX >= maxX || minY >= maxY {
		return image.Rectangle{}
	}
	clipMaxY := boxPx
	if rs.Pose.ClipBottomY > 0 {
		_, cy := c2b.Apply(0, rs.Pose.ClipBottomY)
		if int(math.Ceil(float64(cy))) < clipMaxY {
			clipMaxY = max(0, int(math.Ceil(float64(cy))))
		}
	}
	res := image.Rect(
		int(math.Floor(float64(minX))),
		int(math.Floor(float64(minY))),
		int(math.Ceil(float64(maxX))),
		int(math.Ceil(float64(maxY))),
	)
	return res.Intersect(image.Rect(0, 0, boxPx, clipMaxY))
}
