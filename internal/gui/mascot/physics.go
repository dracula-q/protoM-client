package mascot

import "math"

const (
	// FixedPhysicsDt is the fixed secondary physics step (1/120s) guaranteeing
	// strict 30/60/120fps trajectory parity and stable distance constraints.
	FixedPhysicsDt float32 = 1.0 / 120.0

	// MaxFrameDt clamps huge frame deltas after OS pause, sleep, or tab switch
	// so physics & animations never jump or explode on resume.
	MaxFrameDt float32 = 0.05

	// MaxSubsteps caps physics substeps per frame after catch-up clamping.
	MaxSubsteps = 6

	// DefaultScarfNodes is the node count per scarf tail (5-8 nodes per A2 spec).
	DefaultScarfNodes = 7
)

// Vec2 is a lightweight 2D vector in canonical canvas units.
type Vec2 struct {
	X, Y float32
}

// ScarfChain simulates one 7-node Verlet/PBD cloth ribbon with distance constraints,
// gravity, aerodynamic damping, wind/acceleration response, and head/face exclusion.
type ScarfChain struct {
	Nodes       []Vec2
	PrevNodes   []Vec2
	RenderPos   []Vec2 // interpolated positions for current render frame
	LastStep    []Vec2 // previous fixed-step positions for alpha interpolation
	SegLens     []float32
	SideSign    float32 // -1 for left tail, +1 for right tail
	Initialized bool
}

func NewScarfChain(count int, segLen, sideSign float32) ScarfChain {
	if count < 5 {
		count = 5
	}
	if count > 8 {
		count = 8
	}
	lens := make([]float32, count-1)
	for i := range lens {
		lens[i] = segLen
	}
	return ScarfChain{
		Nodes:     make([]Vec2, count),
		PrevNodes: make([]Vec2, count),
		RenderPos: make([]Vec2, count),
		LastStep:  make([]Vec2, count),
		SegLens:   lens,
		SideSign:  sideSign,
	}
}

// ResetAt places the scarf cleanly along a lush S-curve drape matching the reference JPEG.
func (s *ScarfChain) ResetAt(anchor Vec2, facingSign float32) {
	dirX := s.SideSign * facingSign
	px, py := anchor.X, anchor.Y
	s.Nodes[0] = anchor
	s.PrevNodes[0] = anchor
	s.LastStep[0] = anchor
	s.RenderPos[0] = anchor
	// Per-segment S-curve rest direction angles from +Y downward (positive = outward):
	// arches wide outward at shoulder, curves downward, swoops softly inward mid-tail, flares outward at tip!
	restAngles := [6]float64{1.22, 0.86, 0.28, -0.34, 0.18, 0.72}
	for i := 1; i < len(s.Nodes); i++ {
		seg := s.SegLens[i-1]
		ang := restAngles[min(i-1, len(restAngles)-1)]
		px += dirX * seg * float32(math.Sin(ang))
		py += seg * float32(math.Cos(ang))
		s.Nodes[i] = Vec2{X: px, Y: py}
		s.PrevNodes[i] = s.Nodes[i]
		s.LastStep[i] = s.Nodes[i]
		s.RenderPos[i] = s.Nodes[i]
	}
	s.Initialized = true
}

// StepFixed advances one 1/120s Verlet + distance-constraint substep with organic S-curve billowing.
func (s *ScarfChain) StepFixed(
	dt float32,
	anchor Vec2,
	headCenter Vec2,
	headRadius float32,
	wind Vec2,
	bodyAccel Vec2,
	facingSign float32,
	phase float32,
	wrapInward float32,
) {
	if !s.Initialized {
		s.ResetAt(anchor, facingSign)
		return
	}
	copy(s.LastStep, s.Nodes)

	const damping = float32(0.962)
	const gravity = float32(185.0)
	dt2 := dt * dt
	dirX := s.SideSign * facingSign

	// Pin root node to collar anchor.
	s.Nodes[0] = anchor
	s.PrevNodes[0] = anchor

	// Compute dynamic S-curve target ribbon silhouette relative to anchor (yields cleanly under strong wind/accel).
	windMag := float32(math.Hypot(float64(wind.X), float64(wind.Y)))
	accelMag := float32(math.Hypot(float64(bodyAccel.X), float64(bodyAccel.Y)))
	shapeYield := 1.0 / (1.0 + (windMag+accelMag*0.45)/260.0)

	// Keep the roots outside the shoulders. Curl the free ends inward
	// without crossing behind the torso and hanging between the knees.
	restAngles := [6]float64{1.24, 0.88, 0.24, -0.38, 0.20, 0.76}
	wrapAngles := [6]float64{1.28, 1.04, 0.34, -0.12, -0.32, -0.46}
	wIn := float64(clampf(wrapInward, 0, 1))
	targetX, targetY := anchor.X, anchor.Y

	for i := 1; i < len(s.Nodes); i++ {
		t := float32(i) / float32(len(s.Nodes)-1)
		seg := s.SegLens[i-1]
		waveAng := math.Sin(float64(phase*2.2-t*4.2+s.SideSign*1.1)) * (0.14 + 0.20*float64(t)) * (1.0 - 0.65*wIn)
		baseAng := restAngles[min(i-1, len(restAngles)-1)]*(1.0-wIn) + wrapAngles[min(i-1, len(wrapAngles)-1)]*wIn
		ang := baseAng + waveAng
		targetX += dirX * seg * float32(math.Sin(ang))
		targetY += seg * float32(math.Cos(ang))

		cur := s.Nodes[i]
		prev := s.PrevNodes[i]
		vx := (cur.X - prev.X) * damping
		vy := (cur.Y - prev.Y) * damping

		const maxStepDisp = float32(10.0)
		spd := float32(math.Hypot(float64(vx), float64(vy)))
		if spd > maxStepDisp {
			scale := maxStepDisp / spd
			vx *= scale
			vy *= scale
		}

		// Soft spring toward flowing S-curve (strongest near shoulder exit, looser toward billowing tip).
		stiff := (48.0 - 20.0*t) * (0.28 + 0.72*shapeYield)
		shapeFX := (targetX - cur.X) * stiff
		shapeFY := (targetY - cur.Y) * stiff

		// Travelling aerodynamic flutter proportional to wind & natural breeze.
		wavePhase := float64(phase*2.9 - t*4.8 + s.SideSign*0.9)
		flutterX := float32(math.Cos(wavePhase)) * (55.0 + 135.0*absf(wind.X)/240.0) * t
		flutterY := float32(math.Sin(wavePhase*1.35)) * (42.0 + 95.0*absf(wind.X)/240.0) * t

		ax := shapeFX + wind.X*(0.70+0.65*t) - bodyAccel.X*(0.55+0.55*t) + flutterX
		ay := shapeFY + gravity*(0.45+0.55*t) + wind.Y - bodyAccel.Y*(0.45+0.45*t) + flutterY

		next := Vec2{
			X: cur.X + vx + ax*dt2,
			Y: cur.Y + vy + ay*dt2,
		}
		s.PrevNodes[i] = cur
		s.Nodes[i] = next
	}

	// Solve exact distance constraints + head/face exclusion (NO straight-line ironing!).
	for iter := 0; iter < 5; iter++ {
		s.Nodes[0] = anchor
		for i := 1; i < len(s.Nodes); i++ {
			a := s.Nodes[i-1]
			b := s.Nodes[i]
			dx := b.X - a.X
			dy := b.Y - a.Y
			dist := float32(math.Hypot(float64(dx), float64(dy)))
			if dist < 1e-4 {
				dx, dy, dist = dirX, 1, 1.414
			}
			target := s.SegLens[i-1]
			diff := (dist - target) / dist
			if i == 1 {
				b.X -= dx * diff
				b.Y -= dy * diff
			} else {
				a.X += dx * diff * 0.35
				a.Y += dy * diff * 0.35
				b.X -= dx * diff * 0.65
				b.Y -= dy * diff * 0.65
				s.Nodes[i-1] = a
			}
			s.Nodes[i] = b
		}

		// Head/face exclusion circle: scarf tails NEVER pass through the face!
		if headRadius > 1 {
			for i := 1; i < len(s.Nodes); i++ {
				dx := s.Nodes[i].X - headCenter.X
				dy := s.Nodes[i].Y - headCenter.Y
				d := float32(math.Hypot(float64(dx), float64(dy)))
				if d < headRadius {
					if d < 1e-3 {
						dx = dirX
						dy = 0.5
						d = float32(math.Hypot(float64(dx), float64(dy)))
					}
					push := headRadius / d
					s.Nodes[i].X = headCenter.X + dx*push
					s.Nodes[i].Y = headCenter.Y + dy*push
				}
			}
		}
	}
}

// Interpolate computes smooth render positions between LastStep and Nodes at alpha in [0..1].
func (s *ScarfChain) Interpolate(alpha float32) {
	if !s.Initialized {
		return
	}
	alpha = clampf(alpha, 0, 1)
	for i := range s.Nodes {
		s.RenderPos[i] = Vec2{
			X: lerpf(s.LastStep[i].X, s.Nodes[i].X, alpha),
			Y: lerpf(s.LastStep[i].Y, s.Nodes[i].Y, alpha),
		}
	}
}

// AngularSpring is a short-inertia 2nd-order spring-damper for hair strands, cloak hem, and drag swing.
type AngularSpring struct {
	Value     float32
	PrevValue float32
	Velocity  float32
	RenderVal float32
	Stiffness float32
	Damping   float32
	MinVal    float32
	MaxVal    float32
}

func NewAngularSpring(stiffness, damping, minVal, maxVal float32) AngularSpring {
	return AngularSpring{
		Stiffness: stiffness,
		Damping:   damping,
		MinVal:    minVal,
		MaxVal:    maxVal,
	}
}

func (a *AngularSpring) StepFixed(dt, target, externalImpulse float32) {
	a.PrevValue = a.Value
	force := (target-a.Value)*a.Stiffness - a.Velocity*a.Damping + externalImpulse
	a.Velocity += force * dt
	a.Velocity = clampf(a.Velocity, -14, 14)
	a.Value += a.Velocity * dt
	if a.Value < a.MinVal {
		a.Value = a.MinVal
		if a.Velocity < 0 {
			a.Velocity *= -0.2
		}
	}
	if a.Value > a.MaxVal {
		a.Value = a.MaxVal
		if a.Velocity > 0 {
			a.Velocity *= -0.2
		}
	}
}

func (a *AngularSpring) Interpolate(alpha float32) {
	a.RenderVal = lerpf(a.PrevValue, a.Value, clampf(alpha, 0, 1))
}

func (a *AngularSpring) Reset() {
	a.Value = 0
	a.PrevValue = 0
	a.Velocity = 0
	a.RenderVal = 0
}

// PhysicsWorld holds the fixed-timestep secondary physics state (scarf chains, hair, cloak, drag swing).
type PhysicsWorld struct {
	Accumulator float32
	Phase       float32
	TotalSteps  uint64

	ScarfL ScarfChain
	ScarfR ScarfChain

	HairL      AngularSpring
	HairR      AngularSpring
	Bangs      AngularSpring
	CloakHem   AngularSpring
	CloakBack  AngularSpring
	DragBody   AngularSpring
	DragLegs   AngularSpring
	PoufSquish AngularSpring
}

func NewPhysicsWorld(rig *CompiledRig) PhysicsWorld {
	buildChain := func(indices []int, side float32) ScarfChain {
		cnt := DefaultScarfNodes
		if len(indices) >= 5 && len(indices) <= 8 {
			cnt = len(indices)
		}
		chain := NewScarfChain(cnt, 29.0, side)
		for i := 0; i < len(chain.SegLens) && i+1 < len(indices); i++ {
			bNext := rig.Spec.Bones[indices[i+1]]
			if l := float32(math.Hypot(float64(bNext.X), float64(bNext.Y))); l >= 8 {
				chain.SegLens[i] = l
			} else if rig.Spec.Bones[indices[i]].Length >= 8 {
				chain.SegLens[i] = rig.Spec.Bones[indices[i]].Length
			}
		}
		return chain
	}
	return PhysicsWorld{
		ScarfL:     buildChain(rig.ScarfLIdx, -1),
		ScarfR:     buildChain(rig.ScarfRIdx, 1),
		HairL:      NewAngularSpring(95, 11, -0.45, 0.45),
		HairR:      NewAngularSpring(95, 11, -0.45, 0.45),
		Bangs:      NewAngularSpring(130, 14, -0.22, 0.22),
		CloakHem:   NewAngularSpring(78, 9.5, -0.42, 0.42),
		CloakBack:  NewAngularSpring(65, 8.5, -0.48, 0.48),
		DragBody:   NewAngularSpring(42, 5.2, -0.55, 0.55),
		DragLegs:   NewAngularSpring(30, 3.8, -0.68, 0.68),
		PoufSquish: NewAngularSpring(68, 6.2, -0.25, 0.45),
	}
}

// StepInput holds external accelerations, wind, and anchor positions for one physics tick.
type PhysicsStepInput struct {
	CollarL          Vec2
	CollarR          Vec2
	HeadCenter       Vec2
	HeadRadius       float32
	Wind             Vec2
	BodyAccel        Vec2 // canonical canvas units/sec^2
	FacingSign       float32
	Dragging         bool
	WrapScarfInward  float32
	PoufSquishTarget float32
}

// StepFixed executes one 1/120s secondary-physics substep.
func (pw *PhysicsWorld) StepFixed(dt float32, in PhysicsStepInput) {
	pw.Phase += dt
	pw.TotalSteps++

	pw.ScarfL.StepFixed(dt, in.CollarL, in.HeadCenter, in.HeadRadius, in.Wind, in.BodyAccel, in.FacingSign, pw.Phase, in.WrapScarfInward)
	pw.ScarfR.StepFixed(dt, in.CollarR, in.HeadCenter, in.HeadRadius, in.Wind, in.BodyAccel, in.FacingSign, pw.Phase+0.45, in.WrapScarfInward)

	// Shorter inertia for hair strands & cloak hem.
	accelDrive := clampf(-in.BodyAccel.X*0.0028+in.Wind.X*0.0012, -4.5, 4.5)
	breeze := float32(math.Sin(float64(pw.Phase*1.7))) * 0.025

	pw.HairL.StepFixed(dt, breeze*0.7, accelDrive*1.0)
	pw.HairR.StepFixed(dt, -breeze*0.7, accelDrive*1.0)
	pw.Bangs.StepFixed(dt, breeze*0.30, accelDrive*0.55)
	pw.CloakHem.StepFixed(dt, breeze*1.0, accelDrive*1.25)
	pw.CloakBack.StepFixed(dt, breeze*1.2, accelDrive*1.45)
	pw.PoufSquish.StepFixed(dt, in.PoufSquishTarget, 0)

	if in.Dragging {
		dragDrive := clampf(-in.BodyAccel.X*0.0042, -6.5, 6.5)
		pw.DragBody.StepFixed(dt, 0, dragDrive)
		pw.DragLegs.StepFixed(dt, pw.DragBody.Value*0.6, dragDrive*1.25)
	} else {
		pw.DragBody.StepFixed(dt, 0, 0)
		pw.DragLegs.StepFixed(dt, 0, 0)
	}
}

// Interpolate blends previous and current physics substeps for smooth rendering at any FPS.
func (pw *PhysicsWorld) Interpolate(alpha float32) {
	pw.ScarfL.Interpolate(alpha)
	pw.ScarfR.Interpolate(alpha)
	pw.HairL.Interpolate(alpha)
	pw.HairR.Interpolate(alpha)
	pw.Bangs.Interpolate(alpha)
	pw.CloakHem.Interpolate(alpha)
	pw.CloakBack.Interpolate(alpha)
	pw.DragBody.Interpolate(alpha)
	pw.DragLegs.Interpolate(alpha)
	pw.PoufSquish.Interpolate(alpha)
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
