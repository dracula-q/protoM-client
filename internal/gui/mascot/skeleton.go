package mascot

import (
	"math"

	"gioui.org/f32"
)

const (
	degToRad = float32(math.Pi / 180.0)
	radToDeg = float32(180.0 / math.Pi)
)

// Mat2D is a 2D affine transformation matrix:
//
//	x' = A*x + C*y + Tx
//	y' = B*x + D*y + Ty
type Mat2D struct {
	A, B, C, D, Tx, Ty float32
}

func Mat2DIdentity() Mat2D {
	return Mat2D{A: 1, D: 1}
}

func Mat2DTRS(tx, ty, rotRad, sx, sy float32) Mat2D {
	c := float32(math.Cos(float64(rotRad)))
	s := float32(math.Sin(float64(rotRad)))
	return Mat2D{
		A:  c * sx,
		B:  s * sx,
		C:  -s * sy,
		D:  c * sy,
		Tx: tx,
		Ty: ty,
	}
}

func (m Mat2D) Mul(o Mat2D) Mat2D {
	return Mat2D{
		A:  m.A*o.A + m.C*o.B,
		B:  m.B*o.A + m.D*o.B,
		C:  m.A*o.C + m.C*o.D,
		D:  m.B*o.C + m.D*o.D,
		Tx: m.A*o.Tx + m.C*o.Ty + m.Tx,
		Ty: m.B*o.Tx + m.D*o.Ty + m.Ty,
	}
}

func (m Mat2D) Apply(x, y float32) (float32, float32) {
	return m.A*x + m.C*y + m.Tx, m.B*x + m.D*y + m.Ty
}

func (m Mat2D) Invert() (Mat2D, bool) {
	det := m.A*m.D - m.B*m.C
	if math.Abs(float64(det)) < 1e-7 {
		return Mat2DIdentity(), false
	}
	invDet := 1.0 / det
	inv := Mat2D{
		A: m.D * invDet,
		B: -m.B * invDet,
		C: -m.C * invDet,
		D: m.A * invDet,
	}
	inv.Tx = -(inv.A*m.Tx + inv.C*m.Ty)
	inv.Ty = -(inv.B*m.Tx + inv.D*m.Ty)
	return inv, true
}

func (m Mat2D) ToGioAffine() f32.Affine2D {
	return f32.NewAffine2D(m.A, m.C, m.Tx, m.B, m.D, m.Ty)
}

// LocalBoneTransform is the animated local transform delta relative to a bone's rest pose.
type LocalBoneTransform struct {
	DX     float32 // additive translation X in parent local space
	DY     float32 // additive translation Y in parent local space
	RotRad float32 // additive rotation in radians
	ScaleX float32 // multiplicative scale X (0 treated as 1)
	ScaleY float32 // multiplicative scale Y (0 treated as 1)
}

func DefaultLocalBone() LocalBoneTransform {
	return LocalBoneTransform{ScaleX: 1, ScaleY: 1}
}

// SkeletonPose holds local bone deltas plus expression/prop channels.
type SkeletonPose struct {
	Bones            []LocalBoneTransform
	EyelidClose      float32 // [0..1] 0=open, 1=closed
	EyeHappy         float32 // [0..1] curved joyful eyes
	EyeSquint        float32 // [0..1] narrowed/affectionate squint
	EyeWide          float32 // [0..1] alert/surprised eyes
	GlobeAlpha       float32 // [0..1] visibility of server-select globe
	GlobeOrbit       float32 // radians orbital angle
	SparkleAlpha     float32 // [0..1] warm headpat sparkles
	MugAlpha         float32 // [0..1] warm mug + rising steam wisps
	LoupeAlpha       float32 // [0..1] server-search magnifying loupe
	KnockAlpha       float32 // [0..1] glass knock ripple rings
	WipeAlpha        float32 // [0..1] screen wipe cloth & sheen
	SeatWeight       float32 // 0 at standing position, 1 at cushion center
	CurledSleepAlpha float32 // [0..1] curled-up sleeping on pouf
	CoverEyes        float32 // 0 at rest, 1 when the palms cover the eyes
	HandsInFront     bool    // promote hands/lower-sleeves above hood/collar (grip, knock, wipe, mug, loupe)
	WrapScarfInward  float32 // [0..1] pulls scarf tails snugly around chin/face during hood hide
	HandLVariant     string  // "", "open", "grip", "point", "relaxed"
	HandRVariant     string  // "", "open", "grip", "point", "relaxed"
	ClipBottomY      float32 // >0 clips character below this canonical Y (e.g. bottom peek)
	ClipTopY         float32 // >0 clips character above this canonical Y (e.g. top peek)
	ClipLeftX        float32 // >0 clips character left of this canonical X (e.g. left side peek)
	ClipRightX       float32 // >0 clips character right of this canonical X (e.g. right side peek)
}

func NewSkeletonPose(boneCount int) SkeletonPose {
	bones := make([]LocalBoneTransform, boneCount)
	for i := range bones {
		bones[i] = DefaultLocalBone()
	}
	return SkeletonPose{Bones: bones}
}

func (p *SkeletonPose) Reset() {
	for i := range p.Bones {
		p.Bones[i] = DefaultLocalBone()
	}
	p.EyelidClose = 0
	p.EyeHappy = 0
	p.EyeSquint = 0
	p.EyeWide = 0
	p.GlobeAlpha = 0
	p.GlobeOrbit = 0
	p.SparkleAlpha = 0
	p.MugAlpha = 0
	p.LoupeAlpha = 0
	p.KnockAlpha = 0
	p.WipeAlpha = 0
	p.SeatWeight = 0
	p.CurledSleepAlpha = 0
	p.CoverEyes = 0
	p.HandsInFront = false
	p.WrapScarfInward = 0
	p.HandLVariant = ""
	p.HandRVariant = ""
	p.ClipBottomY = 0
	p.ClipTopY = 0
	p.ClipLeftX = 0
	p.ClipRightX = 0
}

func (p *SkeletonPose) CopyFrom(src *SkeletonPose) {
	if len(p.Bones) != len(src.Bones) {
		p.Bones = make([]LocalBoneTransform, len(src.Bones))
	}
	copy(p.Bones, src.Bones)
	p.EyelidClose = src.EyelidClose
	p.EyeHappy = src.EyeHappy
	p.EyeSquint = src.EyeSquint
	p.EyeWide = src.EyeWide
	p.GlobeAlpha = src.GlobeAlpha
	p.GlobeOrbit = src.GlobeOrbit
	p.SparkleAlpha = src.SparkleAlpha
	p.MugAlpha = src.MugAlpha
	p.LoupeAlpha = src.LoupeAlpha
	p.KnockAlpha = src.KnockAlpha
	p.WipeAlpha = src.WipeAlpha
	p.SeatWeight = src.SeatWeight
	p.CurledSleepAlpha = src.CurledSleepAlpha
	p.CoverEyes = src.CoverEyes
	p.HandsInFront = src.HandsInFront
	p.WrapScarfInward = src.WrapScarfInward
	p.HandLVariant = src.HandLVariant
	p.HandRVariant = src.HandRVariant
	p.ClipBottomY = src.ClipBottomY
	p.ClipTopY = src.ClipTopY
	p.ClipLeftX = src.ClipLeftX
	p.ClipRightX = src.ClipRightX
}

// BlendPose smoothly interpolates from a to b at factor t in [0..1] using shortest-arc angle blending.
func BlendPose(dst, a, b *SkeletonPose, t float32) {
	t = clampf(t, 0, 1)
	n := len(b.Bones)
	if len(dst.Bones) != n {
		dst.Bones = make([]LocalBoneTransform, n)
	}
	for i := 0; i < n; i++ {
		ba := DefaultLocalBone()
		if i < len(a.Bones) {
			ba = a.Bones[i]
		}
		bb := b.Bones[i]
		sax, say := ba.ScaleX, ba.ScaleY
		if sax == 0 {
			sax = 1
		}
		if say == 0 {
			say = 1
		}
		sbx, sby := bb.ScaleX, bb.ScaleY
		if sbx == 0 {
			sbx = 1
		}
		if sby == 0 {
			sby = 1
		}
		dst.Bones[i] = LocalBoneTransform{
			DX:     lerpf(ba.DX, bb.DX, t),
			DY:     lerpf(ba.DY, bb.DY, t),
			RotRad: lerpAngleRad(ba.RotRad, bb.RotRad, t),
			ScaleX: lerpf(sax, sbx, t),
			ScaleY: lerpf(say, sby, t),
		}
	}
	dst.EyelidClose = lerpf(a.EyelidClose, b.EyelidClose, t)
	dst.EyeHappy = lerpf(a.EyeHappy, b.EyeHappy, t)
	dst.EyeSquint = lerpf(a.EyeSquint, b.EyeSquint, t)
	dst.EyeWide = lerpf(a.EyeWide, b.EyeWide, t)
	dst.GlobeAlpha = lerpf(a.GlobeAlpha, b.GlobeAlpha, t)
	dst.GlobeOrbit = lerpf(a.GlobeOrbit, b.GlobeOrbit, t)
	dst.SparkleAlpha = lerpf(a.SparkleAlpha, b.SparkleAlpha, t)
	dst.MugAlpha = lerpf(a.MugAlpha, b.MugAlpha, t)
	dst.LoupeAlpha = lerpf(a.LoupeAlpha, b.LoupeAlpha, t)
	dst.KnockAlpha = lerpf(a.KnockAlpha, b.KnockAlpha, t)
	dst.WipeAlpha = lerpf(a.WipeAlpha, b.WipeAlpha, t)
	dst.SeatWeight = lerpf(a.SeatWeight, b.SeatWeight, t)
	dst.CurledSleepAlpha = lerpf(a.CurledSleepAlpha, b.CurledSleepAlpha, t)
	dst.CoverEyes = lerpf(a.CoverEyes, b.CoverEyes, t)
	dst.WrapScarfInward = lerpf(a.WrapScarfInward, b.WrapScarfInward, t)
	if t >= 0.45 {
		dst.HandsInFront = b.HandsInFront
		dst.HandLVariant = b.HandLVariant
		dst.HandRVariant = b.HandRVariant
		dst.ClipTopY = b.ClipTopY
		dst.ClipLeftX = b.ClipLeftX
		dst.ClipRightX = b.ClipRightX
	} else {
		dst.HandsInFront = a.HandsInFront
		dst.HandLVariant = a.HandLVariant
		dst.HandRVariant = a.HandRVariant
		dst.ClipTopY = a.ClipTopY
		dst.ClipLeftX = a.ClipLeftX
		dst.ClipRightX = a.ClipRightX
	}
	if a.ClipBottomY > 0 && b.ClipBottomY > 0 {
		dst.ClipBottomY = lerpf(a.ClipBottomY, b.ClipBottomY, t)
	} else if b.ClipBottomY > 0 {
		dst.ClipBottomY = lerpf(560, b.ClipBottomY, t)
	} else if a.ClipBottomY > 0 {
		dst.ClipBottomY = lerpf(a.ClipBottomY, 560, t)
		if t > 0.95 {
			dst.ClipBottomY = 0
		}
	} else {
		dst.ClipBottomY = 0
	}
}

// ClampJointLimits enforces every bone's [MinAngle, MaxAngle] limits in degrees.
func ClampJointLimits(rig *CompiledRig, pose *SkeletonPose) {
	for i, bs := range rig.Spec.Bones {
		if i >= len(pose.Bones) {
			break
		}
		totalDeg := bs.Rotation + pose.Bones[i].RotRad*radToDeg
		clamped := clampf(totalDeg, bs.MinAngle, bs.MaxAngle)
		pose.Bones[i].RotRad = (clamped - bs.Rotation) * degToRad
	}
}

// SolveFK computes world matrices (in canonical canvas space, with optional horizontal mirror around canvas center)
// for every bone in parent-before-child order.
func SolveFK(rig *CompiledRig, pose *SkeletonPose, mirrorX bool, outWorld []Mat2D) []Mat2D {
	n := len(rig.Spec.Bones)
	if len(outWorld) != n {
		outWorld = make([]Mat2D, n)
	}
	rootBase := Mat2DIdentity()
	if mirrorX {
		// Mirror horizontally around canonical canvas center X.
		cx := rig.Spec.CanvasWidth * 0.5
		rootBase = Mat2D{A: -1, D: 1, Tx: 2 * cx}
	}

	for i, bs := range rig.Spec.Bones {
		lb := DefaultLocalBone()
		if i < len(pose.Bones) {
			lb = pose.Bones[i]
		}
		sx, sy := lb.ScaleX, lb.ScaleY
		if sx == 0 {
			sx = 1
		}
		if sy == 0 {
			sy = 1
		}
		// During the eye-cover gesture the elbows travel out and back in
		// an arc. Apply the projection after blending so lowering the hands
		// retraces the same path, including interrupted gestures.
		if u := pose.CoverEyes; u > 0 && u < 1 {
			arc := 4 * u * (1 - u)
			spread := 10 * arc * u * u
			switch i {
			case rig.IdxShoulderL:
				lb.DX -= spread
				lb.RotRad += 37 * arc * degToRad
			case rig.IdxShoulderR:
				lb.DX += spread
				lb.RotRad -= 37 * arc * degToRad
			case rig.IdxElbowL:
				lb.DX -= 22*arc + spread
			case rig.IdxElbowR:
				lb.DX += 22*arc + spread
			}
		}
		local := Mat2DTRS(bs.X+lb.DX, bs.Y+lb.DY, bs.Rotation*degToRad+lb.RotRad, sx, sy)
		pIdx := rig.ParentIndex[i]
		if pIdx < 0 {
			outWorld[i] = rootBase.Mul(local)
		} else {
			outWorld[i] = outWorld[pIdx].Mul(local)
		}
	}
	return outWorld
}

// IKTarget specifies a 2-bone analytical IK world target in canonical canvas coordinates.
type IKTarget struct {
	Active  bool
	TargetX float32 // canonical canvas X (unmirrored space when Mirrored==false, screen canvas space when solved)
	TargetY float32 // canonical canvas Y
	Weight  float32 // [0..1] smooth attach/release weight
	BendDir float32 // +1 or -1 elbow/knee bend side
}

// SolveTwoBoneIK applies analytical Law-of-Cosines 2-bone IK to upperIdx -> midIdx -> endIdx
// in canonical canvas space, updating pose.Bones[upperIdx].RotRad and pose.Bones[midIdx].RotRad
// and blending smoothly by target.Weight while respecting joint limits.
func SolveTwoBoneIK(rig *CompiledRig, pose *SkeletonPose, mirrorX bool, upperIdx, midIdx, endIdx int, target IKTarget, world []Mat2D) {
	if !target.Active || target.Weight <= 0.001 {
		return
	}
	if upperIdx < 0 || midIdx < 0 || endIdx < 0 {
		return
	}
	parentIdx := rig.ParentIndex[upperIdx]
	if parentIdx < 0 {
		return
	}
	parentWorld := world[parentIdx]
	invParent, ok := parentWorld.Invert()
	if !ok {
		return
	}

	// Transform target into upper bone's parent local space so mirroring & parent rotation are exact!
	tx, ty := invParent.Apply(target.TargetX, target.TargetY)

	ub := rig.Spec.Bones[upperIdx]
	mb := rig.Spec.Bones[midIdx]
	eb := rig.Spec.Bones[endIdx]

	ox := ub.X + pose.Bones[upperIdx].DX
	oy := ub.Y + pose.Bones[upperIdx].DY

	l1 := float32(math.Hypot(float64(mb.X), float64(mb.Y)))
	if l1 < 1 {
		l1 = maxf(1, ub.Length)
	}
	l2 := float32(math.Hypot(float64(eb.X), float64(eb.Y)))
	if l2 < 1 {
		l2 = maxf(1, mb.Length)
	}

	dx := tx - ox
	dy := ty - oy
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	minD := float32(math.Abs(float64(l1-l2))) + 1.0
	maxD := l1 + l2 - 0.5
	if dist < minD {
		dist = minD
	}
	if dist > maxD {
		dist = maxD
	}

	phi := float32(math.Atan2(float64(dy), float64(dx)))
	cosA := clampf((l1*l1+dist*dist-l2*l2)/(2*l1*dist), -1, 1)
	cosB := clampf((l1*l1+l2*l2-dist*dist)/(2*l1*l2), -1, 1)

	bend := target.BendDir
	if bend == 0 {
		bend = 1
	}

	angUpperDir := phi - bend*float32(math.Acos(float64(cosA)))
	angMidBend := bend * (float32(math.Pi) - float32(math.Acos(float64(cosB))))

	// Convert desired limb direction angles into local deltas relative to each bone's rest child direction.
	restDir1 := rig.RestChildDir[upperIdx]
	restDir2 := rig.RestChildDir[midIdx]

	desiredUpperRot := wrapAngleRad(angUpperDir - restDir1 - ub.Rotation*degToRad)
	desiredMidRot := wrapAngleRad(angMidBend + (restDir1 - restDir2) - mb.Rotation*degToRad)

	w := clampf(target.Weight, 0, 1)
	pose.Bones[upperIdx].RotRad = lerpAngleRad(pose.Bones[upperIdx].RotRad, desiredUpperRot, w)
	pose.Bones[midIdx].RotRad = lerpAngleRad(pose.Bones[midIdx].RotRad, desiredMidRot, w)

	// Enforce joint limits cleanly.
	ClampJointLimits(rig, pose)

	// Recompute affected subtree world matrices immediately so subsequent IK/physics see exact end-effector pos.
	_ = SolveFK(rig, pose, mirrorX, world)
}

// GazeState implements A3 continuous eye tracking with layered lag (eyes 60-110ms, head 130-220ms,
// torso 220-350ms), elliptical clamping, far-eye perspective narrowing, smooth blinking & double-blinking,
// and autonomous idle glances.
type GazeState struct {
	// Target normalized gaze [-1..1] in head-local frame.
	TargetX float32
	TargetY float32
	HasUser bool

	// Layered filtered responses (updated at fixed 1/120s for strict FPS independence!).
	EyeX, EyeY     float32
	HeadX, HeadY   float32
	TorsoX, TorsoY float32

	// Smooth blinking state (100-180ms close+open, occasional double blink).
	BlinkTimerSec  float32
	NextBlinkSec   float32
	BlinkActive    bool
	BlinkElapsed   float32
	BlinkDuration  float32
	DoubleBlinkDue bool
	DoubleBlinkGap float32
	EyelidBlink    float32 // [0..1]

	// Autonomous idle glance when user pointer is absent or stationary.
	GlanceTargetX float32
	GlanceTargetY float32
	GlanceHoldSec float32
	IdlePointer   float32

	rng uint64
}

func NewGazeState(seed uint64) GazeState {
	if seed == 0 {
		seed = 0x47415A455F313233
	}
	return GazeState{
		NextBlinkSec:  2.8,
		BlinkDuration: 0.145, // 145ms close+open (squarely inside 100-180ms!)
		GlanceHoldSec: 2.2,
		rng:           seed,
	}
}

func (g *GazeState) randFloat() float32 {
	x := g.rng
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	g.rng = x
	return float32((x*2685821657736338717)>>40) / float32(1<<24)
}

// SetUserTarget sets the normalized desired gaze vector in head-local space (clamped to unit ellipse).
func (g *GazeState) SetUserTarget(nx, ny float32) {
	nx, ny = clampUnitCircle(nx, ny)
	g.TargetX = nx
	g.TargetY = ny
	g.HasUser = true
	g.IdlePointer = 0
}

// ReleaseUserTarget smoothly releases the pointer target (e.g. cursor left client window).
func (g *GazeState) ReleaseUserTarget() {
	g.HasUser = false
}

// StepFixed advances gaze lag, blinking, and autonomous idle glances by fixed dt (1/120s).
func (g *GazeState) StepFixed(dt float32, allowAutonomous bool, sleeping bool) {
	if dt <= 0 {
		return
	}

	// Determine effective target: active user pointer OR smooth autonomous idle glance OR neutral.
	goalX, goalY := float32(0), float32(0)
	if g.HasUser && !sleeping {
		goalX, goalY = g.TargetX, g.TargetY
	} else if allowAutonomous && !sleeping {
		g.GlanceHoldSec -= dt
		if g.GlanceHoldSec <= 0 {
			if g.randFloat() < 0.42 {
				// Return near center.
				g.GlanceTargetX = (g.randFloat()*2 - 1) * 0.15
				g.GlanceTargetY = (g.randFloat()*2 - 1) * 0.10
				g.GlanceHoldSec = 1.6 + g.randFloat()*2.2
			} else {
				// Gentle curious glance.
				ang := g.randFloat() * 2 * float32(math.Pi)
				mag := 0.35 + g.randFloat()*0.50
				g.GlanceTargetX = float32(math.Cos(float64(ang))) * mag
				g.GlanceTargetY = float32(math.Sin(float64(ang))) * mag * 0.72
				g.GlanceHoldSec = 1.0 + g.randFloat()*1.6
			}
		}
		goalX, goalY = g.GlanceTargetX, g.GlanceTargetY
	}

	goalX, goalY = clampUnitCircle(goalX, goalY)

	// Frame-rate-independent exponential lag:
	//   Eyes:  tau = 0.035s -> 90% settle in ~80ms  (spec: 60-110ms)
	//   Head:  tau = 0.078s -> 90% settle in ~180ms (spec: 130-220ms)
	//   Torso: tau = 0.125s -> 90% settle in ~288ms (spec: 220-350ms)
	eyeAlpha := expAlpha(dt, 0.035)
	headAlpha := expAlpha(dt, 0.078)
	torsoAlpha := expAlpha(dt, 0.125)

	g.EyeX += (goalX - g.EyeX) * eyeAlpha
	g.EyeY += (goalY - g.EyeY) * eyeAlpha
	g.HeadX += (goalX - g.HeadX) * headAlpha
	g.HeadY += (goalY - g.HeadY) * headAlpha
	g.TorsoX += (goalX - g.TorsoX) * torsoAlpha
	g.TorsoY += (goalY - g.TorsoY) * torsoAlpha

	// Enforce strict elliptical safety invariant on eye output.
	g.EyeX, g.EyeY = clampUnitCircle(g.EyeX, g.EyeY)

	// Smooth blinking (100-180ms close/open) with occasional double blinks.
	if sleeping {
		g.BlinkActive = false
		g.DoubleBlinkDue = false
		g.EyelidBlink = 0
		return
	}

	if g.BlinkActive {
		g.BlinkElapsed += dt
		if g.BlinkElapsed >= g.BlinkDuration {
			g.BlinkActive = false
			g.EyelidBlink = 0
			if g.DoubleBlinkDue {
				g.DoubleBlinkDue = false
				g.DoubleBlinkGap = 0.13 + g.randFloat()*0.06
			}
		} else {
			// Asymmetric smooth blink: 42% close, 58% open using smooth sine curve.
			u := g.BlinkElapsed / g.BlinkDuration
			if u < 0.42 {
				p := u / 0.42
				g.EyelidBlink = float32(math.Sin(float64(p) * math.Pi * 0.5))
			} else {
				p := (u - 0.42) / 0.58
				g.EyelidBlink = float32(math.Cos(float64(p) * math.Pi * 0.5))
			}
		}
	} else if g.DoubleBlinkGap > 0 {
		g.DoubleBlinkGap -= dt
		if g.DoubleBlinkGap <= 0 {
			g.BlinkActive = true
			g.BlinkElapsed = 0
			g.BlinkDuration = 0.125 // quick second blink (125ms)
		}
	} else if allowAutonomous {
		g.NextBlinkSec -= dt
		if g.NextBlinkSec <= 0 {
			g.BlinkActive = true
			g.BlinkElapsed = 0
			g.BlinkDuration = 0.12 + g.randFloat()*0.05 // 120-170ms
			g.DoubleBlinkDue = g.randFloat() < 0.22
			g.NextBlinkSec = 2.6 + g.randFloat()*3.2
		}
	}
}

// ApplyToPose layers continuous gaze, head turn, torso subtle turn, perspective narrowing
// of the far eye, and blink eyelids cleanly over the active SkeletonPose.
func (g *GazeState) ApplyToPose(rig *CompiledRig, pose *SkeletonPose, strength float32) {
	if strength <= 0.001 {
		return
	}
	fm := rig.Spec.FaceMask
	ex := g.EyeX * fm.GazeRX * strength
	ey := g.EyeY * fm.GazeRY * strength

	// Perspective narrowing of the far eye when looking horizontally:
	// Looking right (EyeX > 0) narrows right (far) slightly? In 3/4 view turning toward +X,
	// the trailing/far eye on the turn edge foreshortens subtly (~14-18%).
	gx := g.EyeX * strength
	narrowL := float32(1.0)
	narrowR := float32(1.0)
	if gx > 0 {
		narrowR = 1.0 - 0.16*gx
		narrowL = 1.0 + 0.04*gx
	} else if gx < 0 {
		narrowL = 1.0 - 0.16*(-gx)
		narrowR = 1.0 + 0.04*(-gx)
	}

	// Vertical squash for subtle organic eye expression + eyelids operating OVER active gaze.
	lidClose := maxf(pose.EyelidClose, g.EyelidBlink)
	pose.EyelidClose = clampf(lidClose, 0, 1)

	eyeScaleY := float32(1.0)
	eyeScaleY *= 1.0 - 0.42*pose.EyeSquint
	eyeScaleY *= 1.0 + 0.16*pose.EyeWide
	eyeScaleY *= 1.0 - 0.88*pose.EyelidClose
	eyeScaleY = clampf(eyeScaleY, 0.08, 1.25)

	if rig.IdxEyeL >= 0 {
		b := &pose.Bones[rig.IdxEyeL]
		b.DX += ex
		b.DY += ey
		b.ScaleX *= narrowL * (1.0 + 0.08*pose.EyeHappy)
		b.ScaleY *= eyeScaleY
		b.RotRad += (-0.12*pose.EyeHappy + 0.14*pose.EyeSquint)
	}
	if rig.IdxEyeR >= 0 {
		b := &pose.Bones[rig.IdxEyeR]
		b.DX += ex
		b.DY += ey
		b.ScaleX *= narrowR * (1.0 + 0.08*pose.EyeHappy)
		b.ScaleY *= eyeScaleY
		b.RotRad += (0.12*pose.EyeHappy - 0.14*pose.EyeSquint)
	}
	// Move atlas eyelid bones smoothly over active eye gaze when blinking/squinting/sleeping.
	lidDrop := maxf(pose.EyelidClose, pose.EyeSquint*0.45) * 18.0
	if rig.IdxEyelidL >= 0 {
		b := &pose.Bones[rig.IdxEyelidL]
		b.DX += ex
		b.DY += ey + lidDrop
	}
	if rig.IdxEyelidR >= 0 {
		b := &pose.Bones[rig.IdxEyelidR]
		b.DX += ex
		b.DY += ey + lidDrop
	}

	// Head follow lag (130-220ms): pure seated rotation around neck/collar socket (NO DX/DY detachment!).
	if rig.IdxNeck >= 0 {
		b := &pose.Bones[rig.IdxNeck]
		b.RotRad += clampf(g.HeadX*0.045*strength, -0.09, 0.09)
	}
	if rig.IdxHead >= 0 {
		b := &pose.Bones[rig.IdxHead]
		b.RotRad += clampf((g.HeadX*0.105+g.HeadY*0.055)*strength, -0.20, 0.20)
	}
	// Torso follow lag (220-350ms): subtle upper-body tilt (extra cozy lean when seated on pouf).
	if rig.IdxTorso >= 0 {
		b := &pose.Bones[rig.IdxTorso]
		b.RotRad += clampf(g.TorsoX*0.045*strength, -0.10, 0.10)
	}
}

func expAlpha(dt, tau float32) float32 {
	if tau <= 1e-5 {
		return 1
	}
	return 1.0 - float32(math.Exp(float64(-dt/tau)))
}

func clampUnitCircle(x, y float32) (float32, float32) {
	r := float32(math.Hypot(float64(x), float64(y)))
	if r > 1.0 {
		return x / r, y / r
	}
	return x, y
}

func lerpf(a, b, t float32) float32 {
	return a + (b-a)*t
}

func smoothstep(t float32) float32 {
	t = clampf(t, 0, 1)
	return t * t * (3 - 2*t)
}

func wrapAngleRad(a float32) float32 {
	const twoPi = float32(2 * math.Pi)
	const pi = float32(math.Pi)
	for a > pi {
		a -= twoPi
	}
	for a < -pi {
		a += twoPi
	}
	return a
}

func lerpAngleRad(a, b, t float32) float32 {
	diff := wrapAngleRad(b - a)
	return a + diff*t
}
