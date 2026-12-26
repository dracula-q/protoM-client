package mascot

import (
	"image"
	"image/color"
	"math"
	"sync"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func TestRigIntegrityHierarchyAndValidation(t *testing.T) {
	rig := DefaultRig()
	if !rig.FromAtlas {
		t.Fatalf("expected DefaultRig() to load real embedded assets/rig.json + assets/atlas.png, got fallback")
	}
	if err := rig.Spec.Validate(); err != nil {
		t.Fatalf("DefaultRig Validate failed: %v", err)
	}
	wantOutline := color.NRGBA{R: 0x85, G: 0x6B, B: 0x52, A: 0xFF}
	if LightOutlineColor != wantOutline {
		t.Fatalf("LightOutlineColor = %+v, want #856B52", LightOutlineColor)
	}

	requiredBones := []string{
		"root", "pelvis", "torso", "neck", "head",
		"hood", "face", "eye_l", "eye_r", "bangs", "hair_l", "hair_r",
		"collar", "cloak_back", "cloak_body", "cloak_hem",
		"shoulder_l", "elbow_l", "hand_l", "shoulder_r", "elbow_r", "hand_r",
		"hip_l", "knee_l", "foot_l", "hip_r", "knee_r", "foot_r",
		"globe", "globe_ring_1", "globe_ring_2",
	}
	for _, id := range requiredBones {
		if _, ok := rig.BoneIndex[id]; !ok {
			t.Fatalf("missing required bone %q in rig", id)
		}
	}
	if len(rig.ScarfLIdx) < 5 || len(rig.ScarfLIdx) > 8 {
		t.Fatalf("ScarfL bone count = %d, want 5..8", len(rig.ScarfLIdx))
	}
	if len(rig.ScarfRIdx) < 5 || len(rig.ScarfRIdx) > 8 {
		t.Fatalf("ScarfR bone count = %d, want 5..8", len(rig.ScarfRIdx))
	}

	// Verify bangs z_order > eye z_order so bangs always mask eye glow!
	var maxEyeZ, minBangsZ int = -9999, 9999
	for _, p := range rig.Parts {
		if p.Spec.ID == "eye_l" || p.Spec.ID == "eye_r" || p.Spec.VariantGroup == "eye_l" || p.Spec.VariantGroup == "eye_r" {
			if p.Spec.ZOrder > maxEyeZ {
				maxEyeZ = p.Spec.ZOrder
			}
			if p.Spec.Outline {
				t.Errorf("eye part %q must not have light outline", p.Spec.ID)
			}
			if p.Spec.HitSolid {
				t.Errorf("eye glow part %q must not be hit_solid", p.Spec.ID)
			}
		}
		if p.Spec.ID == "bangs" && p.Spec.ZOrder < minBangsZ {
			minBangsZ = p.Spec.ZOrder
		}
	}
	if minBangsZ <= maxEyeZ {
		t.Fatalf("bangs z_order (%d) must be > eye z_order (%d) so bangs mask eye glow", minBangsZ, maxEyeZ)
	}

	// Verify invalid rig fails Validate (parent after child & inverted joint limits).
	bad := rig.Spec
	bad.Bones = []BoneSpec{
		{ID: "child", Parent: "root", MinAngle: -10, MaxAngle: 10},
		{ID: "root", Parent: "", MinAngle: -10, MaxAngle: 10},
	}
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected parent-after-child rig to fail validation")
	}
}

func TestJointLimitsEnforcedAcrossAllBehaviors(t *testing.T) {
	rig := DefaultRig()
	ctrl := NewShorohController()
	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
		RectDp{MinX: 1060, MinY: 20, MaxX: 1240, MaxY: 200},
	)
	_ = ctrl.Step(t0)

	debugStates := []string{
		"intro", "globe", "connecting", "brake", "happy", "lag", "error",
		"yawn", "sit", "rest", "sleep", "wake", "hang", "peek", "drag", "idle",
	}
	ts := t0
	for _, st := range debugStates {
		if !ctrl.TriggerDebugState(st, ts) {
			t.Fatalf("TriggerDebugState(%q) returned false", st)
		}
		for step := 0; step < 30; step++ {
			ts = ts.Add(16 * time.Millisecond)
			_ = ctrl.Step(ts)
			rs := ctrl.RenderStateCopy()
			for i, bs := range rig.Spec.Bones {
				deg := bs.Rotation + rs.Pose.Bones[i].RotRad*radToDeg
				if deg < bs.MinAngle-0.5 || deg > bs.MaxAngle+0.5 {
					t.Fatalf("behavior %q bone %q angle %.2f deg escaped limits [%.1f, %.1f]",
						st, bs.ID, deg, bs.MinAngle, bs.MaxAngle)
				}
			}
		}
	}
}

func TestContinuousEyeGazeLagEllipticalClampAndRelease(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 12, 10, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 0, MinY: 0, MaxX: 1440, MaxY: 900},
		RectDp{MinX: 1180, MinY: 40, MaxX: 1360, MaxY: 220},
	)
	_ = ctrl.Step(t0)

	// 1. Step response: move pointer far to the bottom-left of the client window (well outside mascot box!).
	// Verify layered follow lag: eyes lead head, head leads torso!
	ts := t0
	ctrl.OnWindowPointerMove(f32.Pt(120, 760), ts)
	var snap50 Snapshot
	for i := 1; i <= 3; i++ {
		ts = ts.Add(16 * time.Millisecond)
		snap50 = ctrl.Step(ts)
	}
	eyeMag := math.Hypot(float64(snap50.EyeGazeX), float64(snap50.EyeGazeY))
	headMag := math.Hypot(float64(snap50.HeadGazeX), float64(snap50.HeadGazeY))
	torsoMag := math.Hypot(float64(snap50.TorsoGazeX), float64(snap50.TorsoGazeY))
	if !(eyeMag > headMag && headMag > torsoMag && eyeMag > 0.15) {
		t.Fatalf("expected layered lag |eye| > |head| > |torso| at 48ms, got eye=%.3f head=%.3f torso=%.3f",
			eyeMag, headMag, torsoMag)
	}

	// 2. Sweep pointer slowly along a full circle + figure-8: verify continuous tracking with ZERO sector snapping
	// and strict elliptical clamping inside dark face mask!
	var prevX, prevY float32
	hasPrev := false
	for step := 0; step < 180; step++ {
		ang := float64(step) * 2.0 * math.Pi / 90.0
		px := float32(720 + 560*math.Cos(ang))
		py := float32(450 + 340*math.Sin(ang*2.0)) // figure-8
		ts = ts.Add(16 * time.Millisecond)
		ctrl.OnWindowPointerMove(f32.Pt(px, py), ts)
		s := ctrl.Step(ts)
		r := math.Hypot(float64(s.EyeGazeX), float64(s.EyeGazeY))
		if r > 1.005 {
			t.Fatalf("eye gaze escaped unit ellipse: r=%.4f (%v,%v)", r, s.EyeGazeX, s.EyeGazeY)
		}
		if hasPrev {
			jump := math.Hypot(float64(s.EyeGazeX-prevX), float64(s.EyeGazeY-prevY))
			if jump > 0.25 {
				t.Fatalf("sector snap / discontinuity detected at step %d: jump=%.4f", step, jump)
			}
		}
		prevX, prevY, hasPrev = s.EyeGazeX, s.EyeGazeY, true
	}

	// 3. Pointer leaves window -> gaze smoothly releases back toward neutral!
	ctrl.SetAutonomousFreq(FreqNever)
	ctrl.OnWindowPointerLeave(ts)
	for i := 0; i < 40; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	released := ctrl.Step(ts.Add(16 * time.Millisecond))
	if math.Hypot(float64(released.EyeGazeX), float64(released.EyeGazeY)) > 0.08 {
		t.Fatalf("expected smooth gaze release toward neutral after OnWindowPointerLeave, got (%v,%v)",
			released.EyeGazeX, released.EyeGazeY)
	}

	// 4. Verify blinking operates smoothly over active gaze (100-180ms close/open).
	ctrl.SetAutonomousFreq(FreqOften)
	ctrl.OnWindowPointerMove(f32.Pt(200, 200), ts)
	sawBlink := false
	for i := 0; i < 360; i++ {
		ts = ts.Add(16 * time.Millisecond)
		s := ctrl.Step(ts)
		if s.EyelidClose > 0.4 {
			sawBlink = true
			if math.Hypot(float64(s.EyeGazeX), float64(s.EyeGazeY)) < 0.2 {
				t.Fatalf("blink unexpectedly reset active eye gaze: (%v,%v)", s.EyeGazeX, s.EyeGazeY)
			}
			break
		}
	}
	if !sawBlink {
		t.Fatalf("expected smooth autonomous blink within ~5.7s")
	}
}

func TestIntermediateFrames16_50_100_200msAndPauseCatchupClamp(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 12, 20, 0, 0, time.UTC)
	ctrl := NewShorohController()
	_ = ctrl.Step(t0)

	// Trigger transition from Idle -> Connecting and sample at 16ms, 50ms, 100ms, 200ms.
	ctrl.SetVPNState(StateConnecting, t0)
	rig := DefaultRig()
	torsoIdx := rig.IdxTorso

	samples := make([]float32, 0, 4)
	checkpoints := []time.Duration{
		16 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
	}
	ts := t0
	for _, cp := range checkpoints {
		target := t0.Add(cp)
		for ts.Before(target) {
			next := ts.Add(16 * time.Millisecond)
			if next.After(target) {
				next = target
			}
			ts = next
			_ = ctrl.Step(ts)
		}
		rs := ctrl.RenderStateCopy()
		samples = append(samples, rs.Pose.Bones[torsoIdx].RotRad)
	}
	// Verify smooth progressive motion across intermediate frames (not frozen, not instant single-frame snap).
	if samples[0] == samples[3] {
		t.Fatalf("expected torso rotation to evolve across 16/50/100/200ms, got %v", samples)
	}
	if math.Abs(float64(samples[1]-samples[0])) < 1e-4 && math.Abs(float64(samples[2]-samples[1])) < 1e-4 {
		t.Fatalf("intermediate frames 16/50/100ms showed no progressive blending: %v", samples)
	}

	// Pause / sleep catch-up clamp: jump clock forward by 30 seconds in ONE frame!
	beforeSteps := ctrl.Metrics().PhysicsSteps
	_ = ctrl.Step(ts.Add(30 * time.Second))
	afterSteps := ctrl.Metrics().PhysicsSteps
	if afterSteps-beforeSteps > uint64(MaxSubsteps) {
		t.Fatalf("pause catch-up clamp violated: ran %d physics substeps after 30s pause, max=%d",
			afterSteps-beforeSteps, MaxSubsteps)
	}
	rs := ctrl.RenderStateCopy()
	for i := 1; i < len(rs.ScarfL); i++ {
		d := float32(math.Hypot(float64(rs.ScarfL[i].X-rs.ScarfL[i-1].X), float64(rs.ScarfL[i].Y-rs.ScarfL[i-1].Y)))
		if math.IsNaN(float64(d)) || d > 55 {
			t.Fatalf("scarf exploded or stretched after 30s pause: seg %d len=%.2f", i, d)
		}
	}
}

func TestFPSIndependence30_60_120FPS(t *testing.T) {
	runAtFPS := func(fps int) (RenderState, Snapshot) {
		t0 := time.Date(2026, 12, 19, 12, 30, 0, 0, time.UTC)
		ctrl := NewShorohController()
		ctrl.SetWorkspaceBounds(
			RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
			RectDp{MinX: 1040, MinY: 30, MaxX: 1220, MaxY: 210},
		)
		_ = ctrl.Step(t0)
		ctrl.SetVPNState(StateConnecting, t0)
		ctrl.OnWindowPointerMove(f32.Pt(220, 620), t0)

		stepDur := time.Second / time.Duration(fps)
		totalFrames := fps // exactly 1.0 second simulated
		var lastSnap Snapshot
		ts := t0
		for i := 0; i < totalFrames; i++ {
			ts = ts.Add(stepDur)
			lastSnap = ctrl.Step(ts)
		}
		return ctrl.RenderStateCopy(), lastSnap
	}

	rs30, s30 := runAtFPS(30)
	rs60, s60 := runAtFPS(60)
	rs120, s120 := runAtFPS(120)

	// Compare gaze & scarf tip trajectories across 30/60/120fps!
	if math.Abs(float64(s30.EyeGazeX-s120.EyeGazeX)) > 0.03 || math.Abs(float64(s60.EyeGazeX-s120.EyeGazeX)) > 0.02 {
		t.Fatalf("eye gaze drifted across FPS: 30fps=%.4f 60fps=%.4f 120fps=%.4f",
			s30.EyeGazeX, s60.EyeGazeX, s120.EyeGazeX)
	}
	tip30 := rs30.ScarfL[len(rs30.ScarfL)-1]
	tip60 := rs60.ScarfL[len(rs60.ScarfL)-1]
	tip120 := rs120.ScarfL[len(rs120.ScarfL)-1]
	d30 := math.Hypot(float64(tip30.X-tip120.X), float64(tip30.Y-tip120.Y))
	d60 := math.Hypot(float64(tip60.X-tip120.X), float64(tip60.Y-tip120.Y))
	if d30 > 6.0 || d60 > 4.0 {
		t.Fatalf("scarf trajectory diverged across FPS: |30-120|=%.2f |60-120|=%.2f", d30, d60)
	}
}

func TestScarfConstraintsNoStretchAndNoFacePenetration(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 12, 40, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 0, MinY: 0, MaxX: 1280, MaxY: 800},
		RectDp{MinX: 900, MinY: 40, MaxX: 1080, MaxY: 220},
	)
	_ = ctrl.Step(t0)

	// Rapid drag swing back and forth at peak acceleration!
	ctrl.BeginDrag(f32.Pt(980, 100), t0)
	ts := t0
	for i := 0; i < 90; i++ {
		ts = ts.Add(16 * time.Millisecond)
		x := float32(640 + 380*math.Sin(float64(i)*0.22))
		y := float32(300 + 160*math.Cos(float64(i)*0.17))
		ctrl.UpdateDrag(f32.Pt(x, y), ts)
		_ = ctrl.Step(ts)

		rs := ctrl.RenderStateCopy()
		rig := DefaultRig()
		fm := rig.Spec.FaceMask
		hx, hy := rs.World[rig.IdxHead].Apply(fm.CenterX, fm.CenterY)
		minHeadR := maxf(fm.Width, fm.Height)*0.56 - 2.5

		for _, chain := range [][]Vec2{rs.ScarfL, rs.ScarfR} {
			for k := 1; k < len(chain); k++ {
				seg := float32(math.Hypot(float64(chain[k].X-chain[k-1].X), float64(chain[k].Y-chain[k-1].Y)))
				if seg > 42 {
					t.Fatalf("scarf stretched at step %d seg %d: len=%.2f", i, k, seg)
				}
				hd := float32(math.Hypot(float64(chain[k].X-hx), float64(chain[k].Y-hy)))
				if hd < minHeadR {
					t.Fatalf("scarf node %d penetrated face mask at step %d: dist=%.2f < %.2f", k, i, hd, minHeadR)
				}
			}
		}
	}
}

func TestIKPanelAttachmentMovingPanelAndSmoothReleaseOnAnchorVanish(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 12, 50, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880},
		RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222},
	)
	panel := RectDp{MinX: 320, MinY: 360, MaxX: 980, MaxY: 660}
	ctrl.SetPanelAnchors([]RectDp{panel})
	_ = ctrl.Step(t0)

	// Trigger hang walk onto real panel top edge!
	if !ctrl.TriggerDebugState("hang", t0) {
		t.Fatalf("TriggerDebugState(hang) returned false")
	}
	ts := t0
	// Advance through depart + brake into hang action (~2.2s gentler pacing).
	for i := 0; i < 145; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() != BehaviorWalkHangPullUp {
		t.Fatalf("expected BehaviorWalkHangPullUp, got %s", ctrl.Behavior())
	}
	mBefore := ctrl.Metrics()
	if mBefore.IKHandLWeight < 0.8 || mBefore.IKHandRWeight < 0.8 {
		t.Fatalf("expected strong IK hand attach weights on ledge, got L=%.2f R=%.2f", mBefore.IKHandLWeight, mBefore.IKHandRWeight)
	}
	posBefore := ctrl.ResolveBoxDp(180)

	// Move panel downward by +60dp: mascot & anchor MUST move with the panel!
	panelMoved := RectDp{MinX: 320, MinY: 420, MaxX: 980, MaxY: 720}
	ctrl.SetPanelAnchors([]RectDp{panelMoved})
	for i := 0; i < 4; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	posAfterMove := ctrl.ResolveBoxDp(180)
	if posAfterMove.MinY <= posBefore.MinY+40 {
		t.Fatalf("expected mascot to track moving panel edge: beforeY=%.1f afterY=%.1f", posBefore.MinY, posAfterMove.MinY)
	}

	// Remove panel anchor completely: IK weight must release smoothly and transition cleanly to return flight!
	ctrl.SetPanelAnchors(nil)
	releasedCleanly := false
	for i := 0; i < 25; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
		if ctrl.Behavior() == BehaviorWalkFly {
			releasedCleanly = true
			break
		}
	}
	if !releasedCleanly {
		t.Fatalf("expected smooth release and return flight when panel anchor vanishes, stayed in %s", ctrl.Behavior())
	}
}

func TestBehaviorsIntroNoRestartGlobeNo1HzErrorRetriggerIdleSleepAndWalkAlternation(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880},
		RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222},
	)
	ctrl.SetPanelAnchors([]RectDp{
		{MinX: 260, MinY: 280, MaxX: 880, MaxY: 560},
		{MinX: 900, MinY: 280, MaxX: 1360, MaxY: 560},
	})
	_ = ctrl.Step(t0)

	// 1. Intro plays once; repeated TriggerEntrance does NOT restart it!
	ctrl.TriggerEntrance(t0)
	ts := t0
	for i := 0; i < 30; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() != BehaviorIntro {
		t.Fatalf("expected BehaviorIntro, got %s", ctrl.Behavior())
	}
	for i := 0; i < 120; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() == BehaviorIntro {
		t.Fatalf("expected intro to complete into idle")
	}
	ctrl.TriggerEntrance(ts)
	_ = ctrl.Step(ts.Add(16 * time.Millisecond))
	if ctrl.Behavior() == BehaviorIntro {
		t.Fatalf("redraw / duplicate TriggerEntrance must NOT restart intro")
	}

	// 2. Profile select short turn.
	ctrl.OnProfileSelected(ts)
	if ctrl.Behavior() != BehaviorProfileTurn {
		t.Fatalf("expected BehaviorProfileTurn on profile select, got %s", ctrl.Behavior())
	}

	// 3. Server selection spawns glowing globe + orbiting rings + IK hands.
	ctrl.SetServerSelectActive(true, RectDp{}, ts)
	for i := 0; i < 20; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	sGlobe := ctrl.Step(ts.Add(16 * time.Millisecond))
	if sGlobe.Behavior != BehaviorGlobe || sGlobe.GlobeAlpha < 0.85 {
		t.Fatalf("expected active BehaviorGlobe with GlobeAlpha>=0.85, got %s alpha=%.2f", sGlobe.Behavior, sGlobe.GlobeAlpha)
	}
	mGlobe := ctrl.Metrics()
	if mGlobe.IKHandLWeight < 0.8 || mGlobe.IKHandRWeight < 0.8 {
		t.Fatalf("expected IK supporting/pointing hands active for globe, got L=%.2f R=%.2f", mGlobe.IKHandLWeight, mGlobe.IKHandRWeight)
	}
	ctrl.SetServerSelectActive(false, RectDp{}, ts)

	// 4. Error state triggers alert ONCE, settles into BehaviorError, and 1Hz telemetry NEVER retriggers alert!
	ctrl.SetCoreState("failed", true, ts)
	if ctrl.Behavior() != BehaviorAlert {
		t.Fatalf("expected initial BehaviorAlert on failure transition, got %s", ctrl.Behavior())
	}
	for i := 0; i < 80; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() != BehaviorError {
		t.Fatalf("expected settled BehaviorError, got %s", ctrl.Behavior())
	}
	// Simulate 5 seconds of 1Hz telemetry reporting "failed": must NOT retrigger BehaviorAlert!
	for sec := 0; sec < 5; sec++ {
		ts = ts.Add(time.Second)
		ctrl.SetCoreState("failed", true, ts)
		_ = ctrl.Step(ts)
		if ctrl.Behavior() != BehaviorError {
			t.Fatalf("1Hz repeated failed state retriggered %s instead of staying in BehaviorError", ctrl.Behavior())
		}
	}

	// 5. Recovery -> Happy, Multi-click -> Squint.
	ctrl.SetVPNState(StateConnected, ts)
	if ctrl.Behavior() != BehaviorHappy {
		t.Fatalf("expected BehaviorHappy on connect success, got %s", ctrl.Behavior())
	}
	ctrl.OnClick(ts)
	ctrl.OnClick(ts.Add(100 * time.Millisecond))
	ctrl.OnClick(ts.Add(200 * time.Millisecond))
	if ctrl.Behavior() != BehaviorHideHood && ctrl.Behavior() != BehaviorMultiClickSquint {
		t.Fatalf("expected BehaviorHideHood on 3 rapid clicks, got %s", ctrl.Behavior())
	}

	// 6. Autonomous walk alternation: verify zero immediate repeats across 8 consecutive walks!
	ctrl.SetVPNState(StateIdle, ts.Add(2*time.Second))
	ts = ts.Add(3 * time.Second)
	var prevAction walkActionKind
	for w := 0; w < 8; w++ {
		ctrl.mu.Lock()
		ctrl.abortWalkLocked()
		ctrl.clearTransientLocked()
		ctrl.mu.Unlock()
		if !ctrl.TriggerRoamExcursion(ts) {
			t.Fatalf("walk %d failed to start", w)
		}
		ctrl.mu.Lock()
		act := ctrl.walkAction
		ctrl.mu.Unlock()
		if w > 0 && act == prevAction {
			t.Fatalf("walk %d repeated previous action %d immediately", w, act)
		}
		prevAction = act
		ts = ts.Add(100 * time.Millisecond)
	}

	// 7. Long idle progression: Yawn -> SitDangle -> RestLie -> Sleep (parks timer) -> WakeStretch!
	ctrl.SetRoamOutsideHeader(false)
	ctrl.Wake(ts)
	baseIdle := ts
	// Step smoothly at 1s intervals? Set lastActiveAt and step enough frames so blend finishes.
	checkIdleAt := func(offset time.Duration, wants ...BehaviorID) {
		tCheck := baseIdle.Add(offset)
		for i := 0; i < 20; i++ {
			_ = ctrl.Step(tCheck.Add(time.Duration(i*16) * time.Millisecond))
		}
		got := ctrl.Behavior()
		for _, want := range wants {
			if got == want {
				return
			}
		}
		t.Fatalf("at idle +%v: got %s, want one of %v", offset, got, wants)
	}
	checkIdleAt(25*time.Second+200*time.Millisecond, BehaviorYawn)
	checkIdleAt(27*time.Second, BehaviorPoufSit, BehaviorSitDangle)
	checkIdleAt(36*time.Second, BehaviorRestLie)
	checkIdleAt(58*time.Second, BehaviorCurledSleep, BehaviorSleep)
	// Step 2.5s inside sleep so it settles and parks at Animating=false!
	tSleep := baseIdle.Add(59 * time.Second)
	var sSleep Snapshot
	for i := 0; i < 160; i++ {
		sSleep = ctrl.Step(tSleep.Add(time.Duration(i*16) * time.Millisecond))
	}
	if sSleep.Animating {
		t.Fatalf("expected settled sleep to stop frame timer (Animating=false)")
	}
	ctrl.OnHover(true, tSleep.Add(3*time.Second))
	if ctrl.Behavior() != BehaviorWakeStretch {
		t.Fatalf("expected BehaviorWakeStretch on hover wake, got %s", ctrl.Behavior())
	}
}

func TestAlphaSilhouetteHitTestDragCancelAvoidZonesAndZeroTimers(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	ctrl := NewShorohController()
	safe := RectDp{MinX: 240, MinY: 38, MaxX: 1416, MaxY: 876}
	home := RectDp{MinX: 1210, MinY: 42, MaxX: 1393, MaxY: 225}
	avoidBtn := RectDp{MinX: 264, MinY: 163, MaxX: 440, MaxY: 210}
	ctrl.SetWorkspaceBounds(safe, home)
	ctrl.SetAvoidRects([]RectDp{avoidBtn})
	_ = ctrl.Step(t0)

	// 1. Free drag clamps ONLY to safeBounds (never blocked by avoidBtn over Overview controls!),
	// while CancelDrag restores unpinned home!
	if !ctrl.BeginDrag(f32.Pt(1300, 120), t0.Add(16*time.Millisecond)) {
		t.Fatalf("BeginDrag failed")
	}
	px, py := ctrl.UpdateDrag(f32.Pt(-500, 5000), t0.Add(32*time.Millisecond))
	if px < safe.MinX || py+183 > safe.MaxY {
		t.Fatalf("drag escaped safe bounds: (%v,%v) vs %+v", px, py, safe)
	}
	px, py = ctrl.UpdateDrag(f32.Pt(350, 185), t0.Add(48*time.Millisecond))
	dragBox := RectDp{MinX: px, MinY: py, MaxX: px + 183, MaxY: py + 183}
	if !dragBox.Intersects(avoidBtn) {
		t.Fatalf("free drag should be allowed over avoidBtn %+v inside safeBounds, got %+v", avoidBtn, dragBox)
	}
	ctrl.CancelDrag(t0.Add(64 * time.Millisecond))
	if _, _, hasCustom := ctrl.Position(); hasCustom {
		t.Fatalf("CancelDrag must restore unpinned pre-drag state")
	}
	// Finish cancel return glide cleanly.
	ts := t0.Add(64 * time.Millisecond)
	for i := 0; i < 30; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}

	// 2. Exact alpha silhouette HitTest: body center hits, transparent corners & far workspace DO NOT!
	centerPt := f32.Pt((home.MinX+home.MaxX)*0.5, (home.MinY+home.MaxY)*0.5)
	if !ctrl.HitTest(centerPt, 183) {
		t.Fatalf("expected HitTest=true on solid body center %v", centerPt)
	}
	cornerPt := f32.Pt(home.MinX+1, home.MinY+1)
	if ctrl.HitTest(cornerPt, 183) {
		t.Fatalf("expected HitTest=false on transparent top-left corner %v (must pass clicks through!)", cornerPt)
	}
	if ctrl.HitTest(f32.Pt(400, 400), 183) {
		t.Fatalf("expected HitTest=false outside mascot box")
	}
	tight := ctrl.InteractiveBoxPx(183, 1.0, home.ToPx(1.0))
	if tight.Empty() || (tight.Dx() >= 183 && tight.Dy() >= 183) {
		t.Fatalf("expected tight InteractiveBoxPx trimming transparent margins, got %v", tight)
	}

	// 3. Zero-redraw / timer-stop guarantees: Background, PowerSave, ReducedMotion, Disabled!
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Now:         ts.Add(1 * time.Second),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(200, 200)),
	}

	ctrl.SetBackground(true)
	if _, anim := ctrl.DrawWithTheme(gtx, 183, gtx.Now, true); anim {
		t.Fatalf("InBackground must return animating=false")
	}
	ctrl.SetBackground(false)

	ctrl.SetPowerSave(true)
	if _, anim := ctrl.DrawWithTheme(gtx, 183, gtx.Now, true); anim {
		t.Fatalf("PowerSave must return animating=false")
	}
	ctrl.SetPowerSave(false)

	ctrl.SetReducedMotion(true)
	for _, st := range []VPNState{StateIdle, StateConnecting, StateConnected, StateDisconnecting, StateFailed} {
		ctrl.SetVPNState(st, gtx.Now)
		dims, anim := ctrl.DrawWithTheme(gtx, 183, gtx.Now, true)
		if anim {
			t.Fatalf("ReducedMotion (%s) must return animating=false", st)
		}
		if dims.Size != image.Pt(183, 183) {
			t.Fatalf("DrawWithTheme dims = %v, want 183x183", dims.Size)
		}
	}

	ctrl.SetEnabled(false)
	if dims, anim := ctrl.DrawWithTheme(gtx, 183, gtx.Now, true); dims.Size != (image.Point{}) || anim {
		t.Fatalf("Disabled must return (0x0, false), got (%v, %v)", dims.Size, anim)
	}
}

func TestShorohControllerConcurrentRaceSafety(t *testing.T) {
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 240, MinY: 38, MaxX: 1416, MaxY: 876},
		RectDp{MinX: 1210, MinY: 42, MaxX: 1393, MaxY: 225},
	)
	base := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				ts := base.Add(time.Duration(id*100+i*16) * time.Millisecond)
				switch i % 8 {
				case 0:
					ctrl.SetVPNState(VPNState(i%5), ts)
				case 1:
					ctrl.NotifyTraffic(int64(i*250_000), int64(i*80_000), ts)
				case 2:
					ctrl.OnWindowPointerMove(f32.Pt(float32(250+i*12), float32(120+i*8)), ts)
				case 3:
					ctrl.OnClick(ts)
				case 4:
					ctrl.SetServerSelectActive(i%4 == 0, RectDp{}, ts)
				case 5:
					_ = ctrl.HitTest(f32.Pt(1290, 130), 183)
				case 6:
					_ = ctrl.Metrics()
				case 7:
					var ops op.Ops
					gtx := layout.Context{
						Ops:    &ops,
						Now:    ts,
						Metric: unit.Metric{PxPerDp: 1.5, PxPerSp: 1.5},
					}
					_, _ = ctrl.DrawWithTheme(gtx, 160, ts, i%2 == 1)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestStraightLegsSeatedHeadAndNoArmWavingNearCursor(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880},
		RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222},
	)
	_ = ctrl.Step(t0)

	// Move pointer right beside mascot and advance 1.5s:
	// 1. Should NOT trigger arm-waving; shoulders must remain relaxed (< 14 deg).
	// 2. Head bone must NOT slide away from neck (|head.DX| < 0.1, |head.DY| <= 2.5).
	// 3. Standing legs must be straight & symmetric (|hip world angle| < 4 deg, |knee world angle| < 4 deg).
	ts := t0
	for i := 0; i < 90; i++ {
		ts = ts.Add(16 * time.Millisecond)
		ctrl.OnWindowPointerMove(f32.Pt(1140+float32(i%20), 120), ts)
		_ = ctrl.Step(ts)
	}

	ctrl.mu.Lock()
	rig := ctrl.rig
	pose := ctrl.currPose
	shL := math.Abs(float64(pose.Bones[rig.IdxShoulderL].RotRad)) * 180.0 / math.Pi
	shR := math.Abs(float64(pose.Bones[rig.IdxShoulderR].RotRad)) * 180.0 / math.Pi
	headDX := math.Abs(float64(pose.Bones[rig.IdxHead].DX))
	headDY := math.Abs(float64(pose.Bones[rig.IdxHead].DY))
	hipLTotal := math.Abs(float64(rig.Spec.Bones[rig.IdxHipL].Rotation) + float64(pose.Bones[rig.IdxHipL].RotRad)*180.0/math.Pi)
	kneeLTotal := math.Abs(float64(rig.Spec.Bones[rig.IdxKneeL].Rotation) + float64(pose.Bones[rig.IdxKneeL].RotRad)*180.0/math.Pi)
	hipRTotal := math.Abs(float64(rig.Spec.Bones[rig.IdxHipR].Rotation) + float64(pose.Bones[rig.IdxHipR].RotRad)*180.0/math.Pi)
	kneeRTotal := math.Abs(float64(rig.Spec.Bones[rig.IdxKneeR].Rotation) + float64(pose.Bones[rig.IdxKneeR].RotRad)*180.0/math.Pi)
	ctrl.mu.Unlock()

	if shL > 14 || shR > 14 {
		t.Fatalf("arms waved near cursor! expected calm shoulders <= 14 deg, got L=%.1f R=%.1f", shL, shR)
	}
	if headDX > 0.1 || headDY > 3.0 {
		t.Fatalf("head drifted off neck socket on gaze tilt: DX=%.2f DY=%.2f", headDX, headDY)
	}
	if hipLTotal > 4 || kneeLTotal > 4 || hipRTotal > 4 || kneeRTotal > 4 {
		t.Fatalf("legs not straight in idle standing pose: hipL=%.1f kneeL=%.1f hipR=%.1f kneeR=%.1f",
			hipLTotal, kneeLTotal, hipRTotal, kneeRTotal)
	}
}

func TestCatmullRomScarfSplineSmoothness(t *testing.T) {
	nodes := []Vec2{
		{X: 250, Y: 200},
		{X: 225, Y: 235},
		{X: 195, Y: 255},
		{X: 165, Y: 250},
		{X: 140, Y: 270},
		{X: 118, Y: 292},
		{X: 98, Y: 300},
	}
	var buf [32]Vec2
	smooth := subdivideCatmullRom(nodes, 4, buf[:0])
	if len(smooth) != 25 {
		t.Fatalf("expected 25 smooth Catmull-Rom points for 7 nodes (subSteps=4), got %d", len(smooth))
	}
	// Verify smooth tangent progression (no sharp elbow > 35 deg between adjacent subdivided segments).
	for i := 1; i < len(smooth)-1; i++ {
		v1x, v1y := smooth[i].X-smooth[i-1].X, smooth[i].Y-smooth[i-1].Y
		v2x, v2y := smooth[i+1].X-smooth[i].X, smooth[i+1].Y-smooth[i].Y
		l1 := math.Hypot(float64(v1x), float64(v1y))
		l2 := math.Hypot(float64(v2x), float64(v2y))
		if l1 < 1e-4 || l2 < 1e-4 {
			continue
		}
		cosA := clampf(float32((float64(v1x)*float64(v2x)+float64(v1y)*float64(v2y))/(l1*l2)), -1, 1)
		deg := math.Acos(float64(cosA)) * 180.0 / math.Pi
		if deg > 35 {
			t.Fatalf("sharp scarf spline kink %.1f deg at point %d", deg, i)
		}
	}
}

func TestAutonomousOftenTriggersEvenWithPointerMovement(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 10, 0, 0, time.UTC)
	ctrl := NewShorohController()
	ctrl.SetWorkspaceBounds(
		RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880},
		RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222},
	)
	ctrl.SetPanelAnchors([]RectDp{
		{MinX: 260, MinY: 280, MaxX: 880, MaxY: 560},
	})
	// Start with "never", then switch to "often" via ApplySettings (reproduces user live bug!).
	ctrl.ApplySettings(true, true, true, false, "never", 0, 0, false)
	_ = ctrl.Step(t0)
	ctrl.ApplySettings(true, true, true, false, "often", 0, 0, false)

	// Keep moving pointer gently every 500ms: must NEVER starve autonomous actions!
	ts := t0
	triggered := false
	for step := 0; step < 420; step++ { // 21s at 50ms steps (often cadence is 10..18s)
		ts = ts.Add(50 * time.Millisecond)
		if step%10 == 0 {
			ctrl.OnWindowPointerMove(f32.Pt(500+float32(step%80), 400), ts)
		}
		_ = ctrl.Step(ts)
		if ctrl.Behavior() != BehaviorIdle {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatalf("autonomous 'often' failed to trigger within 21s after ApplySettings switch (stayed %s)", ctrl.Behavior())
	}

	// Also verify autonomous "often" works when RoamOutsideHeader=false (cozy home actions: pouf sit, mug, peek, etc.).
	ctrl2 := NewShorohController()
	ctrl2.SetWorkspaceBounds(
		RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880},
		RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222},
	)
	ctrl2.ApplySettings(true, false, true, false, "often", 0, 0, false)
	ts2 := t0
	_ = ctrl2.Step(ts2)
	triggeredHome := false
	for step := 0; step < 420; step++ {
		ts2 = ts2.Add(50 * time.Millisecond)
		_ = ctrl2.Step(ts2)
		if ctrl2.Behavior() != BehaviorIdle {
			triggeredHome = true
			break
		}
	}
	if !triggeredHome {
		t.Fatalf("autonomous 'often' with RoamOutsideHeader=false never triggered a cozy home action")
	}
}

func TestPoufClickSitAnimatedLiftAndPreviewIsolation(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 20, 0, 0, time.UTC)
	ctrl := NewShorohController()
	home := RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222}
	ctrl.SetWorkspaceBounds(RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880}, home)
	_ = ctrl.Step(t0)

	// 1. Pouf box & hit-testing in home corner.
	homePx := home.ToPx(1.0)
	pbox := ctrl.PoufBoxPx(180, 1.0, homePx)
	if pbox.Empty() {
		t.Fatalf("PoufBoxPx returned empty rect")
	}
	center := image.Pt((pbox.Min.X+pbox.Max.X)/2, (pbox.Min.Y+pbox.Max.Y)/2)
	if !ctrl.HitTestPoufPx(center, 180, 1.0, homePx) {
		t.Fatalf("expected HitTestPoufPx=true at pouf center %v inside %v", center, pbox)
	}
	if ctrl.HitTestPoufPx(image.Pt(10, 10), 180, 1.0, homePx) {
		t.Fatalf("expected HitTestPoufPx=false far outside pouf")
	}

	// 2. Clicking pouf while mascot is in header seats her directly.
	if !ctrl.OnPoufClick(t0.Add(16 * time.Millisecond)) {
		t.Fatalf("OnPoufClick returned false when mascot was in home slot")
	}
	if ctrl.Behavior() != BehaviorPoufSit {
		t.Fatalf("expected BehaviorPoufSit on pouf click, got %s", ctrl.Behavior())
	}
	ts := t0.Add(16 * time.Millisecond)
	for i := 0; i < 110; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() != BehaviorPoufSit {
		t.Fatalf("expected BehaviorPoufSit after settling, got %s", ctrl.Behavior())
	}

	// 3. Dragging her while seated smoothly lifts her off pouf into drag!
	if !ctrl.BeginDrag(f32.Pt(1270, 130), ts) {
		t.Fatalf("BeginDrag failed while seated on pouf")
	}
	if ctrl.Behavior() != BehaviorDrag {
		t.Fatalf("expected BehaviorDrag on lift off pouf, got %s", ctrl.Behavior())
	}
	ctrl.EndDrag(ts.Add(200 * time.Millisecond))

	// 4. Settings DrawPreview renders clean isolated upright preview without perturbing main controller state!
	ctrl.SetPrivacyMode(true, ts.Add(300*time.Millisecond))
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Now:         ts.Add(400 * time.Millisecond),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(140, 140)),
	}
	ptr := f32.Pt(100, 50)
	dims, _ := ctrl.DrawPreview(gtx, 140, gtx.Now, true, &ptr)
	if dims.Size != image.Pt(140, 140) {
		t.Fatalf("DrawPreview dims = %v, want 140x140", dims.Size)
	}
	if ctrl.Behavior() != BehaviorHideHood {
		t.Fatalf("DrawPreview mutated main controller behavior to %s", ctrl.Behavior())
	}
}

func TestElevenInteractiveBehaviorsAndHeadpatStroke(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	ctrl := NewShorohController()
	home := RectDp{MinX: 1180, MinY: 42, MaxX: 1360, MaxY: 222}
	ctrl.SetWorkspaceBounds(RectDp{MinX: 200, MinY: 38, MaxX: 1400, MaxY: 880}, home)
	_ = ctrl.Step(t0)

	// 1. Headpat: stroke pointer back-and-forth across hood -> BehaviorHeadpat + warm sparkles!
	ts := t0
	xs := []float32{1235, 1305, 1240, 1300, 1245, 1295}
	for _, x := range xs {
		ts = ts.Add(70 * time.Millisecond)
		ctrl.OnWindowPointerMove(f32.Pt(x, 82), ts)
		_ = ctrl.Step(ts)
	}
	if ctrl.Behavior() != BehaviorHeadpat {
		t.Fatalf("expected BehaviorHeadpat after hood stroking, got %s", ctrl.Behavior())
	}
	for i := 0; i < 15; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	ctrl.mu.Lock()
	spAlpha := ctrl.currPose.SparkleAlpha
	ctrl.mu.Unlock()
	if spAlpha <= 0.3 {
		t.Fatalf("expected visible headpat SparkleAlpha > 0.3, got %.2f", spAlpha)
	}

	// 2. Privacy mode -> Hide in hood with inward scarf wrap!
	ctrl.SetPrivacyMode(true, ts)
	for i := 0; i < 25; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	ctrl.mu.Lock()
	beh := ctrl.currBehavior
	wrap := ctrl.currPose.WrapScarfInward
	ctrl.mu.Unlock()
	if beh != BehaviorHideHood || wrap < 0.5 {
		t.Fatalf("expected BehaviorHideHood with WrapScarfInward>=0.5, got %s wrap=%.2f", beh, wrap)
	}
	ctrl.SetPrivacyMode(false, ts)

	// 3. Server search / loupe was removed: SetServerSearchActive is a clean no-op (zero magnifying glass!).
	ctrl.SetServerSearchActive(true, ts)
	for i := 0; i < 10; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	ctrl.mu.Lock()
	loupeA := ctrl.currPose.LoupeAlpha
	ctrl.mu.Unlock()
	if ctrl.Behavior() == BehaviorServerSearch || loupeA > 0.01 {
		t.Fatalf("SetServerSearchActive must be a no-op, got %s loupeAlpha=%.2f", ctrl.Behavior(), loupeA)
	}
	ctrl.SetServerSearchActive(false, ts)

	// 4. Screen knock -> KnockAlpha > 0 during knock pulse (t = 0.52..2.08s).
	ctrl.TriggerScreenKnock(ts)
	maxKnockA := float32(0)
	for i := 0; i < 55; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
		ctrl.mu.Lock()
		if ctrl.currPose.KnockAlpha > maxKnockA {
			maxKnockA = ctrl.currPose.KnockAlpha
		}
		ctrl.mu.Unlock()
	}
	if ctrl.Behavior() != BehaviorScreenKnock || maxKnockA <= 0.3 {
		t.Fatalf("expected BehaviorScreenKnock with KnockAlpha>0.3, got %s maxAlpha=%.2f", ctrl.Behavior(), maxKnockA)
	}

	// 5. Screen wipe was removed: TriggerScreenWipe is a clean no-op (zero floating cloth/arm!).
	prevBeh := ctrl.Behavior()
	ctrl.TriggerScreenWipe(ts)
	for i := 0; i < 10; i++ {
		ts = ts.Add(16 * time.Millisecond)
		_ = ctrl.Step(ts)
	}
	ctrl.mu.Lock()
	wipeA := ctrl.currPose.WipeAlpha
	ctrl.mu.Unlock()
	if ctrl.Behavior() == BehaviorScreenWipe || wipeA > 0.01 {
		t.Fatalf("TriggerScreenWipe must be a no-op (prev=%s), got %s wipeAlpha=%.2f", prevBeh, ctrl.Behavior(), wipeA)
	}

	// 6. Warm mug, Curled sleep, and Bottom/Side/Top peeks via TriggerDebugState.
	for _, tc := range []struct {
		name   string
		want   BehaviorID
		frames int
	}{
		{"mug", BehaviorWarmMug, 25},
		{"curled_sleep", BehaviorCurledSleep, 25},
		{"peek_bottom", BehaviorWalkPeekBottom, 160},
		{"peek_side", BehaviorWalkPeekSide, 160},
		{"peek_top", BehaviorWalkPeekTop, 160},
	} {
		if !ctrl.TriggerDebugState(tc.name, ts) {
			t.Fatalf("TriggerDebugState(%q) returned false", tc.name)
		}
		reached := false
		for i := 0; i < tc.frames; i++ {
			ts = ts.Add(16 * time.Millisecond)
			_ = ctrl.Step(ts)
			if ctrl.Behavior() == tc.want {
				reached = true
				break
			}
		}
		if !reached {
			t.Fatalf("TriggerDebugState(%q): never reached %s (ended in %s)", tc.name, tc.want, ctrl.Behavior())
		}
	}
}

func TestManualSeatPersistsThroughIdleAndClickReactions(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		c := NewShorohController()
		c.SetAutonomousFreq(FreqOften)
		c.SetReducedMotion(reduced)
		now := time.Unix(1800000000, 0)
		c.SetHasProfile(false, now)
		c.Step(now)
		if !c.OnPoufClick(now) {
			t.Fatal("pouf ignored")
		}
		advance := func(frames int) Snapshot {
			var s Snapshot
			for range frames {
				now = now.Add(16 * time.Millisecond)
				s = c.Step(now)
			}
			return s
		}
		// Before sleep timeout, manual seat stays firmly seated on the pouf.
		if s := advance(500); s.Behavior != BehaviorPoufSit || !s.SeatedOnPouf || s.Roaming || (reduced && s.Animating) {
			t.Fatalf("seat changed while active (reduced=%t): %+v", reduced, s)
		}
		if !reduced {
			for _, want := range []BehaviorID{BehaviorHideHood, BehaviorHeadpat, BehaviorPoke, BehaviorPoke} {
				c.OnClick(now)
				s := advance(32)
				if s.Behavior != want || !s.SeatedOnPouf {
					t.Fatalf("expected seated %v, got %+v", want, s)
				}
				rs := c.RenderStateCopy()
				if want == BehaviorHideHood {
					for _, side := range [][2]int{{rs.Rig.IdxHandL, rs.Rig.IdxEyeL}, {rs.Rig.IdxHandR, rs.Rig.IdxEyeR}} {
						hx, hy := rs.World[side[0]].Apply(0, 18)
						ex, ey := rs.World[side[1]].Apply(0, 0)
						if !rs.Pose.HandsInFront || math.Hypot(float64(hx-ex), float64(hy-ey)) > 20 {
							t.Fatalf("palm (%g,%g) missed eye (%g,%g)", hx, hy, ex, ey)
						}
					}
				}
				if want == BehaviorHeadpat && s.SparkleAlpha < 0.5 {
					t.Fatal("no sparkles on click")
				}
				if s := advance(100); s.Behavior != BehaviorPoufSit {
					t.Fatalf("did not return to sitting after %v", want)
				}
			}
			// After 60s of zero user input while manually seated, she curls up asleep ON the pouf!
			s := advance(3800)
			if s.Behavior != BehaviorCurledSleep || !s.SeatedOnPouf || s.Roaming || s.Animating {
				t.Fatalf("expected settled BehaviorCurledSleep on pouf after 60s inactivity, got %+v", s)
			}
			// Explicit click wakes her smoothly back onto her seat!
			c.OnClick(now)
			if sw := advance(10); sw.Behavior != BehaviorWakeStretch || !sw.SeatedOnPouf {
				t.Fatalf("expected seated BehaviorWakeStretch on click, got %+v", sw)
			}
			if sr := advance(110); sr.Behavior != BehaviorPoufSit || !sr.SeatedOnPouf {
				t.Fatalf("expected return to BehaviorPoufSit after waking, got %+v", sr)
			}
		} else {
			if s := advance(4000); s.Behavior != BehaviorPoufSit || !s.SeatedOnPouf || s.Roaming || s.Animating {
				t.Fatalf("seat changed while idle (reduced=true): %+v", s)
			}
		}
		c.OnPoufClick(now)
		if s := advance(70); s.SeatedOnPouf || s.Behavior != BehaviorNoProfile {
			t.Fatalf("did not stand up: %+v", s)
		}
	}
}

func TestOftenWithoutProfiles(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		roam, custom, seat, reduced bool
	}{
		{name: "header"},
		{name: "free", roam: true},
		{name: "custom", roam: true, custom: true},
		{name: "seat", roam: true, seat: true},
		{name: "reduced", roam: true, reduced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewShorohController()
			now := time.Unix(1800000000, 0)
			c.SetWorkspaceBounds(RectDp{MaxX: 1280, MaxY: 800}, RectDp{MinX: 1000, MinY: 48, MaxX: 1160, MaxY: 208})
			c.SetHasProfile(false, now)
			c.ApplySettings(true, tc.roam, true, tc.reduced, FreqNever, 430, 330, tc.custom)
			c.Step(now)
			if tc.seat {
				c.OnPoufClick(now)
			}
			base := BehaviorNoProfile
			if tc.seat {
				base = BehaviorPoufSit
			}
			for range 400 {
				now = now.Add(50 * time.Millisecond)
				c.Step(now)
			}
			if b := c.Behavior(); b != base || c.hasLastAuto {
				t.Fatalf("unexpected action with frequency never: %s", b)
			}
			c.ApplySettings(true, tc.roam, true, tc.reduced, FreqOften, 430, 330, tc.custom)
			seen := map[BehaviorID]int{}
			for step := 1; step <= 1000; step++ {
				now = now.Add(50 * time.Millisecond)
				c.SetHasProfile(false, now)
				c.OnWindowPointerMove(f32.Pt(100, 50), now)
				s := c.Step(now)
				if tc.seat && (!s.SeatedOnPouf || s.Roaming || s.PosXDp != 1000) {
					t.Fatalf("left seat: %+v", s)
				}
				if tc.custom && (s.PosXDp != 430 || s.PosYDp != 330 || s.Roaming) {
					t.Fatalf("lost user position: %+v", s)
				}
				if !tc.roam && s.Roaming {
					t.Fatal("left header while roaming disabled")
				}
				if s.Behavior != base {
					seen[s.Behavior]++
				}
				if step == 361 && !tc.reduced && len(seen) == 0 {
					t.Fatal("no action within 18 seconds")
				}
			}
			if tc.reduced {
				if len(seen) != 0 {
					t.Fatalf("actions despite reduced motion: %v", seen)
				}
				return
			}
			if seen[BehaviorHeadpat] > 0 || seen[BehaviorHideHood] > 0 {
				t.Fatalf("unprovoked headpat/hide_hood emitted autonomously: %v", seen)
			}
			visible := 0
			for _, frames := range seen {
				if frames >= 10 {
					visible++
				}
			}
			if visible < 2 {
				t.Fatalf("expected at least two sustained actions: %v", seen)
			}
		})
	}
}

func TestHoodAndHandAlignmentWhileSittingAndStanding(t *testing.T) {
	for _, sit := range []bool{false, true} {
		c := NewShorohController()
		now := time.Unix(1800000000, 0)
		c.SetAutonomousFreq(FreqNever)
		c.SetHasProfile(false, now)
		c.Step(now)
		if sit {
			c.OnPoufClick(now)
		}
		for frame := 0; frame < 170; frame++ {
			if frame == 32 {
				c.OnClick(now)
			}
			now = now.Add(16 * time.Millisecond)
			c.Step(now)
			rs := c.RenderStateCopy()
			r := rs.Rig
			torso, _ := rs.World[r.IdxTorso].Invert()
			head := torso.Mul(rs.World[r.IdxHead])
			collar := torso.Mul(rs.World[r.IdxCollar])
			if !r.HasUnifiedBody {
				if math.Abs(float64(head.Tx-collar.Tx)) > 1 || math.Abs(float64(collar.Ty-head.Ty-18)) > 1 {
					t.Fatalf("head drifted from raised position at frame %d, seated=%t", frame, sit)
				}
			} else {
				// On unified frontal mesh, head stays anchored at its natural collar-socket pivot with zero drift.
				if math.Hypot(float64(head.Tx-collar.Tx), float64(head.Ty-collar.Ty)) > 48 {
					t.Fatalf("unified head detached from collar at frame %d, seated=%t: head=(%.1f,%.1f) collar=(%.1f,%.1f)",
						frame, sit, head.Tx, head.Ty, collar.Tx, collar.Ty)
				}
			}
			for _, eye := range []int{r.IdxEyeL, r.IdxEyeR} {
				if clearance := collar.Ty - torso.Mul(rs.World[eye]).Ty; clearance < 54 {
					t.Fatalf("eye too close to scarf at frame %d, seated=%t: %.1f", frame, sit, clearance)
				}
			}
			for _, arm := range []struct {
				wrist int
				sign  float32
			}{{r.IdxHandL, -1}, {r.IdxHandR, 1}} {
				hand := torso.Mul(rs.World[arm.wrist])
				x, y := hand.Apply(0, 16)
				if x*arm.sign < 5 {
					t.Fatalf("hands crossed at frame %d seated=%t: x=%v", frame, sit, x)
				}
				if rs.Pose.CoverEyes == 0 && (y < 45 || hand.D < 0.6) {
					t.Fatalf("wrist inverted at rest at frame %d seated=%t: %+v", frame, sit, hand)
				}
			}
		}
	}
}

func TestUnifiedBodyMeshLBSIdentityTiltContinuityAndHitTest(t *testing.T) {
	// Build a clean synthetic unified_body part with LBS mesh over a solid opaque rectangle
	// to verify mathematically exact rest identity, zero fold-over on ±20° head tilt (mirrored & unmirrored),
	// zero interior cracks in 16.4 fixed-point bilinear rasterization, and exact deformed alpha hit-testing!
	baseRig := DefaultRig()
	spec := baseRig.Spec
	atlas := image.NewNRGBA(image.Rect(0, 0, spec.AtlasWidth, spec.AtlasHeight))
	// Fill an opaque 180x300 cream rectangle at (10, 10) for unified_body.
	for y := 10; y < 310; y++ {
		for x := 10; x < 190; x++ {
			atlas.SetNRGBA(x, y, color.NRGBA{R: 0xF5, G: 0xEC, B: 0xDC, A: 0xFF})
		}
	}
	spec.Parts = []PartSpec{{
		ID:       "unified_body",
		Bone:     "torso",
		Rect:     [4]int{10, 10, 180, 300},
		Pivot:    [2]float32{0.5, 0.5},
		Scale:    [2]float32{1.0, 1.0},
		ZOrder:   50,
		Outline:  true,
		HitSolid: true,
		Mesh: &UnifiedMeshSpec{
			Cols:        12,
			Rows:        20,
			HeadBone:    "head",
			TorsoBone:   "torso",
			HemBone:     "cloak_hem",
			HeadEndY:    175,
			TorsoStartY: 230,
			HemStartY:   310,
			HemEndY:     370,
		},
	}}
	rig, err := compileRig(spec, atlas, true)
	if err != nil {
		t.Fatalf("compileRig synthetic unified_body: %v", err)
	}
	if !rig.HasUnifiedBody || len(rig.Parts) != 1 || rig.Parts[0].Mesh == nil {
		t.Fatalf("expected HasUnifiedBody=true with compiled mesh")
	}
	part := &rig.Parts[0]
	mesh := part.Mesh

	// 1. Exact rest-pose identity (< 1e-4 canvas unit error).
	restPose := NewSkeletonPose(len(rig.Spec.Bones))
	restWorld := SolveFK(rig, &restPose, false, nil)
	defRest := evalDeformedMeshCanvas(rig, restWorld, mesh, nil)
	for i, v := range mesh.Verts {
		d := math.Hypot(float64(defRest[i].X-v.RestX), float64(defRest[i].Y-v.RestY))
		if d > 1e-3 {
			t.Fatalf("rest vertex %d drifted by %.5f (want 0)", i, d)
		}
	}

	// 2. Under ±20° head tilt (both unmirrored and mirrored), EVERY mesh triangle keeps consistent
	// non-degenerate orientation (zero fold-over, zero seam tear!) and deformed hit-test succeeds.
	for _, mirror := range []bool{false, true} {
		for _, deg := range []float32{-20, 0, 20} {
			pose := NewSkeletonPose(len(rig.Spec.Bones))
			pose.Bones[rig.IdxHead].RotRad = deg * degToRad
			world := SolveFK(rig, &pose, mirror, nil)
			deformed := evalDeformedMeshCanvas(rig, world, mesh, nil)

			for ti := 0; ti+2 < len(mesh.Indices); ti += 3 {
				a := deformed[mesh.Indices[ti]]
				b := deformed[mesh.Indices[ti+1]]
				c := deformed[mesh.Indices[ti+2]]
				area := (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
				if !mirror && area <= 0.1 {
					t.Fatalf("unmirrored mesh fold-over/degenerate tri %d at %.0f°: area=%.3f", ti/3, deg, area)
				}
				if mirror && area >= -0.1 {
					t.Fatalf("mirrored mesh fold-over/degenerate tri %d at %.0f°: area=%.3f", ti/3, deg, area)
				}
			}

			rs := RenderState{Rig: rig, Pose: pose, World: world, MirrorX: mirror}
			// Center of torso must hit; far transparent corner must miss!
			c2b := ComputeCanvasToBoxTransform(rig, 200)
			tx, ty := world[rig.IdxTorso].Apply(0, 0)
			sx, sy := c2b.Apply(tx, ty)
			if !HitTestRenderState(&rs, 200, sx, sy) {
				t.Fatalf("deformed unified_body center missed hit-test (mirror=%v deg=%.0f)", mirror, deg)
			}
			if HitTestRenderState(&rs, 200, 2, 2) {
				t.Fatalf("transparent corner falsely hit deformed unified_body (mirror=%v deg=%.0f)", mirror, deg)
			}
		}
	}

	// 3. Zero interior cracks in 16.4 fixed-point bilinear rasterization!
	dst := image.NewNRGBA(image.Rect(0, 0, 220, 340))
	for ti := 0; ti+2 < len(mesh.Indices); ti += 3 {
		v0 := mesh.Verts[mesh.Indices[ti]]
		v1 := mesh.Verts[mesh.Indices[ti+1]]
		v2 := mesh.Verts[mesh.Indices[ti+2]]
		rasterizeBilinearTriangle(
			dst, part.StraightNRGBA,
			v0.U+20, v0.V+20, v0.U, v0.V,
			v1.U+20, v1.V+20, v1.U, v1.V,
			v2.U+20, v2.V+20, v2.U, v2.V,
		)
	}
	for y := 24; y < 316; y++ {
		for x := 24; x < 196; x++ {
			if a := dst.NRGBAAt(x, y).A; a != 255 {
				t.Fatalf("interior crack detected in 16.4 bilinear mesh rasterizer at (%d,%d): alpha=%d", x, y, a)
			}
		}
	}
}

func TestUnifiedBodyRealAtlasTiltContinuityGazeSweepAndMidGestureReclick(t *testing.T) {
	rig := DefaultRig()
	if !rig.FromAtlas {
		t.Fatalf("expected real embedded atlas (FromAtlas=true), got fallback")
	}
	if !rig.HasUnifiedBody {
		t.Fatalf("expected Desktop unified_body deformable mesh (HasUnifiedBody=true)")
	}
	ubIdx, ok := rig.PartByID["unified_body"]
	if !ok || rig.Parts[ubIdx].Mesh == nil {
		t.Fatalf("missing compiled unified_body mesh in DefaultRig")
	}
	mesh := rig.Parts[ubIdx].Mesh

	ctrl := NewShorohController()
	now := time.Unix(1800000000, 0)
	ctrl.SetWorkspaceBounds(RectDp{MaxX: 1280, MaxY: 800}, RectDp{MinX: 1000, MinY: 48, MaxX: 1160, MaxY: 208})
	ctrl.SetAutonomousFreq(FreqNever)
	ctrl.Step(now)

	// 1. Extreme gaze directions (left, right, up, down) + fast left-to-right sweep:
	// verify zero mesh fold-over across scarf/neck band AND eyes stay cleanly above collar!
	targets := []f32.Point{
		f32.Pt(10, 120),   // extreme left
		f32.Pt(1270, 120), // extreme right (fast left->right sweep)
		f32.Pt(1080, 5),   // extreme up
		f32.Pt(1080, 795), // extreme down
	}
	for _, pt := range targets {
		ctrl.OnWindowPointerMove(pt, now)
		for range 18 {
			now = now.Add(16 * time.Millisecond)
			ctrl.Step(now)
			rs := ctrl.RenderStateCopy()
			deformed := evalDeformedMeshCanvas(rig, rs.World, mesh, nil)
			for ti := 0; ti+2 < len(mesh.Indices); ti += 3 {
				a := deformed[mesh.Indices[ti]]
				b := deformed[mesh.Indices[ti+1]]
				c := deformed[mesh.Indices[ti+2]]
				area := (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
				if rs.MirrorX && area >= -0.05 {
					t.Fatalf("real unified_body mirrored mesh fold-over at gaze %v: tri %d area=%.3f", pt, ti/3, area)
				}
				if !rs.MirrorX && area <= 0.05 {
					t.Fatalf("real unified_body mesh fold-over at gaze %v: tri %d area=%.3f", pt, ti/3, area)
				}
			}
			// Eyes stay cleanly above collar wrap at all gaze extremes.
			torsoInv, _ := rs.World[rig.IdxTorso].Invert()
			collarY := torsoInv.Mul(rs.World[rig.IdxCollar]).Ty
			for _, eyeIdx := range []int{rig.IdxEyeL, rig.IdxEyeR} {
				eyeY := torsoInv.Mul(rs.World[eyeIdx]).Ty
				if collarY-eyeY < 45 {
					t.Fatalf("eye sank too close to scarf wrap at gaze %v: clearance=%.1f", pt, collarY-eyeY)
				}
			}
		}
	}

	// 2. Sit on pouf -> click to cover eyes -> mid-gesture re-click at 240ms -> smooth transition,
	// zero wrist inversion, returns cleanly to seated pose, then repeat pouf click stands up!
	if !ctrl.OnPoufClick(now) {
		t.Fatal("OnPoufClick failed")
	}
	for range 25 {
		now = now.Add(16 * time.Millisecond)
		ctrl.Step(now)
	}
	ctrl.OnClick(now) // HideHood (cover eyes)
	for range 15 {    // ~240ms mid-gesture!
		now = now.Add(16 * time.Millisecond)
		ctrl.Step(now)
	}
	if ctrl.Behavior() != BehaviorHideHood {
		t.Fatalf("expected BehaviorHideHood mid-gesture, got %s", ctrl.Behavior())
	}
	prevRS := ctrl.RenderStateCopy()
	prevHandLX, prevHandLY := prevRS.World[rig.IdxHandL].Apply(0, 16)

	// Re-click right in the middle of the gesture!
	ctrl.OnClick(now)
	now = now.Add(16 * time.Millisecond)
	ctrl.Step(now)
	nextRS := ctrl.RenderStateCopy()
	nextHandLX, nextHandLY := nextRS.World[rig.IdxHandL].Apply(0, 16)
	if jump := math.Hypot(float64(nextHandLX-prevHandLX), float64(nextHandLY-prevHandLY)); jump > 22 {
		t.Fatalf("mid-gesture re-click caused abrupt hand jump of %.1f canvas units", jump)
	}
	// Let reaction finish -> MUST return to seated BehaviorPoufSit (staying seated!).
	for range 120 {
		now = now.Add(16 * time.Millisecond)
		ctrl.Step(now)
	}
	if s := ctrl.Step(now); s.Behavior != BehaviorPoufSit || !s.SeatedOnPouf {
		t.Fatalf("expected mascot to remain seated after mid-gesture re-click, got %+v", s)
	}
	// Repeat pouf click -> stands smoothly back up (no plop!).
	ctrl.OnPoufClick(now)
	for range 70 {
		now = now.Add(16 * time.Millisecond)
		ctrl.Step(now)
	}
	if s := ctrl.Step(now); s.SeatedOnPouf || s.Behavior != BehaviorIdle {
		t.Fatalf("repeat pouf click must stand smoothly back to idle, got %+v", s)
	}
}

func TestOftenEmptyProfileOverviewWalksPeeksAnd60sSleep(t *testing.T) {
	safe := RectDp{MinX: 0, MinY: 38, MaxX: 1220, MaxY: 860}
	home := RectDp{MinX: 1010, MinY: 44, MaxX: 1193, MaxY: 227}
	// Realistic Overview hero avoid rect covering Connect / TUN / Proxy / Profile controls.
	heroAvoid := []RectDp{{MinX: 24, MinY: 44, MaxX: 650, MaxY: 224}}
	dockPanels := []RectDp{
		{MinX: 24, MinY: 232, MaxX: 610, MaxY: 536},
		{MinX: 622, MinY: 232, MaxX: 1196, MaxY: 536},
		{MinX: 24, MinY: 548, MaxX: 1196, MaxY: 836},
	}

	// 1. Live Overview layout with empty profile & FreqOften:
	//    - First autonomous action fires within 10..18s.
	//    - Walks & window/panel-edge peeks ACTUALLY execute (even with hero avoidRects & 0 panels!).
	//    - NEVER emits unprovoked BehaviorHeadpat or BehaviorHideHood!
	for _, tc := range []struct {
		name   string
		panels []RectDp
	}{
		{name: "overview_with_panels", panels: dockPanels},
		{name: "overview_empty_workspace", panels: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewShorohController()
			now := time.Unix(1850000000, 0)
			c.SetWorkspaceBounds(safe, home)
			c.SetAvoidRects(heroAvoid)
			c.SetPanelAnchors(tc.panels)
			c.SetHasProfile(false, now)
			c.ApplySettings(true, true, true, false, FreqOften, 0, 0, false)
			c.Step(now)

			seen := map[BehaviorID]int{}
			firstActionAt := time.Duration(-1)
			sawFly := false
			sawWalkAction := false
			for step := 1; step <= 680; step++ { // 34s at 50ms
				now = now.Add(50 * time.Millisecond)
				c.SetHasProfile(false, now)
				// Passive window pointer motion (outside hood) must NEVER block walks or trigger headpat.
				c.OnWindowPointerMove(f32.Pt(120+float32(step%80), 420), now)
				s := c.Step(now)
				if s.Behavior == BehaviorHeadpat || s.Behavior == BehaviorHideHood {
					t.Fatalf("unprovoked %s fired autonomously at step %d", s.Behavior, step)
				}
				if s.Behavior != BehaviorNoProfile {
					seen[s.Behavior]++
					if firstActionAt < 0 {
						firstActionAt = time.Duration(step) * 50 * time.Millisecond
					}
				}
				if s.Behavior == BehaviorWalkFly {
					sawFly = true
				}
				switch s.Behavior {
				case BehaviorWalkPerchSit, BehaviorWalkHangPullUp, BehaviorWalkPeekTop, BehaviorWalkPeekSide, BehaviorWalkPeekBottom:
					sawWalkAction = true
				}
			}
			if firstActionAt < 10*time.Second || firstActionAt > 18500*time.Millisecond {
				t.Fatalf("expected first autonomous action in 10..18s, got %v (seen=%v)", firstActionAt, seen)
			}
			if !sawFly || !sawWalkAction {
				t.Fatalf("expected real walk + edge peek/perch to execute in Overview, got sawFly=%t sawWalkAction=%t seen=%v", sawFly, sawWalkAction, seen)
			}

			// Verify ALL 5 walk/peek kinds succeed in this Overview layout, and peek_side faces inward!
			for _, kind := range []walkActionKind{walkActPerchSit, walkActHangPullUp, walkActPeekTop, walkActPeekSide, walkActPeekBottom} {
				c.mu.Lock()
				c.abortWalkLocked()
				c.clearTransientLocked()
				c.lastUserInputAt = now
				ok := c.startWalkExcursionLocked(now, true, kind)
				tx := c.walkTargetX
				hasPanel := c.walkHasPanel
				panelLeft := c.walkPanelLeft
				c.mu.Unlock()
				if !ok {
					t.Fatalf("walk kind %d failed to find safe target in %s", kind, tc.name)
				}
				// Advance through depart + brake into walkAction.
				for range 150 {
					now = now.Add(16 * time.Millisecond)
					c.Step(now)
				}
				want := behaviorForWalkAction(kind)
				if got := c.Behavior(); got != want {
					t.Fatalf("walk kind %d: got %s, want %s", kind, got, want)
				}
				if kind == walkActPeekSide {
					rs := c.RenderStateCopy()
					midX := safe.MinX + safe.Width()*0.5
					sz := c.defaultSizeDpLocked()
					wantWallOnLeft := (hasPanel && !panelLeft) || (!hasPanel && tx+sz*0.5 < midX)
					if rs.MirrorX != wantWallOnLeft {
						t.Fatalf("peek_side orientation wrong: tx=%.1f hasPanel=%t panelLeft=%t MirrorX=%t wantWallOnLeft=%t",
							tx, hasPanel, panelLeft, rs.MirrorX, wantWallOnLeft)
					}
				}
			}
		})
	}

	// 2. 60s idle sleep regression: empty profile + Often, configured profile + Often, and manualSeat + Often.
	for _, tc := range []struct {
		name       string
		hasProfile bool
		manualSeat bool
	}{
		{name: "sleep_empty_profile_often", hasProfile: false, manualSeat: false},
		{name: "sleep_configured_profile_often", hasProfile: true, manualSeat: false},
		{name: "sleep_manual_seat_often", hasProfile: false, manualSeat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewShorohController()
			now := time.Unix(1860000000, 0)
			c.SetWorkspaceBounds(safe, home)
			c.SetAvoidRects(heroAvoid)
			c.SetPanelAnchors(dockPanels)
			c.SetHasProfile(tc.hasProfile, now)
			c.ApplySettings(true, true, true, false, FreqOften, 0, 0, false)
			c.Step(now)
			if tc.manualSeat && !c.OnPoufClick(now) {
				t.Fatal("OnPoufClick failed")
			}

			// Run 60s with ZERO explicit user input (only passive window pointer movement!).
			var snap Snapshot
			for step := 1; step <= 1200; step++ { // 60.0s at 50ms
				now = now.Add(50 * time.Millisecond)
				c.SetHasProfile(tc.hasProfile, now)
				c.OnWindowPointerMove(f32.Pt(180+float32(step%120), 460), now)
				snap = c.Step(now)
				if snap.Behavior == BehaviorHeadpat || snap.Behavior == BehaviorHideHood {
					t.Fatalf("unprovoked %s fired during idle in %s", snap.Behavior, tc.name)
				}
			}
			if snap.Behavior != BehaviorCurledSleep {
				t.Fatalf("%s: expected BehaviorCurledSleep at 60s, got %s (snap=%+v)", tc.name, snap.Behavior, snap)
			}
			if tc.manualSeat && !snap.SeatedOnPouf {
				t.Fatalf("%s: expected SeatedOnPouf=true while asleep on pouf", tc.name)
			}

			// Advance another 10s -> MUST stay peacefully curled asleep and settled (Animating=false)!
			for range 200 {
				now = now.Add(50 * time.Millisecond)
				c.OnWindowPointerMove(f32.Pt(300, 500), now)
				snap = c.Step(now)
				if snap.Behavior != BehaviorCurledSleep {
					t.Fatalf("%s: woke up unexpectedly without click: %s", tc.name, snap.Behavior)
				}
			}
			if snap.Animating {
				t.Fatalf("%s: expected settled sleep to pause animation timer (Animating=false)", tc.name)
			}

			// Explicit click wakes her cleanly!
			c.OnClick(now)
			now = now.Add(50 * time.Millisecond)
			woke := c.Step(now)
			if woke.Behavior != BehaviorWakeStretch {
				t.Fatalf("%s: expected BehaviorWakeStretch on click, got %s", tc.name, woke.Behavior)
			}
		})
	}
}

func TestCurledSleepSinglePoufCustomPosDozingAndFlushPeeks(t *testing.T) {
	safe := RectDp{MinX: 0, MinY: 38, MaxX: 1220, MaxY: 860}
	home := RectDp{MinX: 1010, MinY: 44, MaxX: 1193, MaxY: 227}

	// 1. Curled sleep at home pouf uses real pose_curled_sleep aligned 1:1 to poufSprite,
	//    hides standalone DrawPoufPx (single pouf invariant!), and supports exact alpha hit-test.
	c := NewShorohController()
	now := time.Unix(1870000000, 0)
	c.SetWorkspaceBounds(safe, home)
	c.Step(now)
	c.TriggerDebugState("curled_sleep", now)
	for range 30 {
		now = now.Add(16 * time.Millisecond)
		c.Step(now)
	}
	rs := c.RenderStateCopy()
	if !rs.AtHomePouf || rs.Pose.CurledSleepAlpha < 0.9 {
		t.Fatalf("expected AtHomePouf=true and CurledSleepAlpha>=0.9, got AtHomePouf=%t alpha=%.2f", rs.AtHomePouf, rs.Pose.CurledSleepAlpha)
	}
	if hasCurledSleepSprite(rs.Rig) {
		sp, sm := curledSleepSprite(&rs, 192)
		if sp == nil {
			t.Fatal("expected curledSleepSprite to be active at home pouf")
		}
		// Verify 1:1 cushion bottom and center X alignment against poufSprite (<1.5px tolerance).
		if pp, pm := poufSprite(rs.Rig, 192, rs.PoufSquish); pp != nil {
			poufCX := pm.Tx + float32(pp.Width)*0.4988*pm.A
			poufBot := pm.Ty + float32(pp.Height)*0.9893*pm.D
			sleepCX := sm.Tx + float32(sp.Width)*(274.0/516.0)*sm.A
			sleepBot := sm.Ty + float32(sp.Height)*(421.0/424.0)*sm.D
			if math.Abs(float64(sleepCX-poufCX)) > 1.0 || math.Abs(float64(sleepBot-poufBot)) > 1.0 {
				t.Fatalf("curledSleepSprite misaligned with poufSprite: sleep=(%.2f,%.2f) pouf=(%.2f,%.2f)",
					sleepCX, sleepBot, poufCX, poufBot)
			}
		}
		// Exact alpha hit-test: center of sleeping mascot hits, top-left transparent corner misses!
		if !HitTestRenderState(&rs, 192, 82, 140) {
			t.Fatal("expected HitTestRenderState to hit curled sleeping mascot center")
		}
		if HitTestRenderState(&rs, 192, 4, 4) {
			t.Fatal("expected HitTestRenderState to miss transparent top-left corner")
		}
	}

	// 2. Dragged away from home pouf (hasCustomPos=true): when bedtime approaches, she MUST smoothly
	//    fly/walk from (420, 340) back to her home pouf (ZERO teleport!) and curl up asleep on the single pouf!
	c2 := NewShorohController()
	now2 := time.Unix(1880000000, 0)
	c2.SetWorkspaceBounds(safe, home)
	c2.ApplySettings(true, true, true, false, FreqOften, 420, 340, true)
	prevSnap := c2.Step(now2)
	sawReturnFlight := false
	maxStepJump := float32(0)
	for range 1220 { // 61s at 50ms
		now2 = now2.Add(50 * time.Millisecond)
		s := c2.Step(now2)
		if s.Behavior == BehaviorWalkFly {
			sawReturnFlight = true
		}
		if d := float32(math.Hypot(float64(s.PosXDp-prevSnap.PosXDp), float64(s.PosYDp-prevSnap.PosYDp))); d > maxStepJump {
			maxStepJump = d
		}
		prevSnap = s
	}
	rs2 := c2.RenderStateCopy()
	if !sawReturnFlight {
		t.Fatal("expected custom-pos mascot to smoothly fly back (BehaviorWalkFly) to home pouf before sleeping")
	}
	// Smooth ~1.45s flight over ~650dp is <= 55dp per 50ms tick (far below an instant 650dp teleport!).
	if maxStepJump > 85 {
		t.Fatalf("expected smooth flight to home pouf without teleport, max 50ms jump=%.1fdp", maxStepJump)
	}
	if c2.Behavior() != BehaviorCurledSleep {
		t.Fatalf("expected custom-pos mascot to reach BehaviorCurledSleep on home pouf at 61s, got %s", c2.Behavior())
	}
	if !rs2.AtHomePouf || !prevSnap.SeatedOnPouf {
		t.Fatalf("expected mascot to arrive at home pouf to sleep: AtHomePouf=%t SeatedOnPouf=%t pos=(%.1f,%.1f)",
			rs2.AtHomePouf, prevSnap.SeatedOnPouf, prevSnap.PosXDp, prevSnap.PosYDp)
	}
	if math.Hypot(float64(prevSnap.PosXDp-home.MinX), float64(prevSnap.PosYDp-home.MinY)) > 4 {
		t.Fatalf("expected mascot at home pouf (%.1f,%.1f), got (%.1f,%.1f)", home.MinX, home.MinY, prevSnap.PosXDp, prevSnap.PosYDp)
	}
	if hasCurledSleepSprite(rs2.Rig) {
		if sp, _ := curledSleepSprite(&rs2, 192); sp == nil {
			t.Fatal("expected 1:1 pose_curled_sleep on single home pouf after flying home from customPos")
		}
	}

	// 3. Flush window-edge clips (zero floating gap away from box border!).
	for _, tc := range []struct {
		beh   BehaviorID
		check func(p *SkeletonPose) bool
		desc  string
	}{
		{BehaviorWalkPeekBottom, func(p *SkeletonPose) bool { return p.ClipBottomY >= 508 }, "ClipBottomY flush at bottom (>=508)"},
		{BehaviorWalkPeekTop, func(p *SkeletonPose) bool { return p.ClipTopY > 0 && p.ClipTopY <= 12 }, "ClipTopY flush at top (<=12)"},
		{BehaviorWalkPeekSide, func(p *SkeletonPose) bool { return p.ClipRightX >= 504 }, "ClipRightX flush at side (>=504)"},
	} {
		var pose SkeletonPose
		EvaluateClip(DefaultRig(), ClipEvalParams{Behavior: tc.beh, Elapsed: 1.0, Phase: 1.0}, &pose)
		if !tc.check(&pose) {
			t.Fatalf("%s failed: %s (ClipBottom=%.1f ClipTop=%.1f ClipRight=%.1f)",
				tc.beh, tc.desc, pose.ClipBottomY, pose.ClipTopY, pose.ClipRightX)
		}
	}

	// 4. Bulletproof panel tracking: shuffling 4 dock panels in SetPanelAnchors EVERY frame must NEVER
	//    teleport or flicker the mascot across panels during a peek/perch!
	c3 := NewShorohController()
	now3 := time.Unix(1890000000, 0)
	fourPanels := []RectDp{
		{MinX: 24, MinY: 232, MaxX: 600, MaxY: 530},
		{MinX: 620, MinY: 232, MaxX: 1196, MaxY: 530},
		{MinX: 24, MinY: 548, MaxX: 600, MaxY: 836},
		{MinX: 620, MinY: 548, MaxX: 1196, MaxY: 836},
	}
	c3.SetWorkspaceBounds(safe, home)
	c3.SetAvoidRects([]RectDp{{MinX: 24, MinY: 44, MaxX: 650, MaxY: 224}})
	c3.SetPanelAnchors(fourPanels)
	c3.Step(now3)
	c3.mu.Lock()
	okWalk := c3.startWalkExcursionLocked(now3, true, walkActPeekBottom)
	c3.mu.Unlock()
	if !okWalk {
		t.Fatal("failed to start panel walk excursion")
	}
	// Advance into walkAction.
	for range 150 {
		now3 = now3.Add(16 * time.Millisecond)
		c3.Step(now3)
	}
	if c3.Behavior() != BehaviorWalkPeekBottom {
		t.Fatalf("expected BehaviorWalkPeekBottom, got %s", c3.Behavior())
	}
	anchorPos := c3.ResolveBoxDp(183)
	perms := [][]int{{3, 1, 0, 2}, {2, 0, 3, 1}, {1, 3, 2, 0}, {0, 2, 1, 3}}
	for f := range 80 {
		p := perms[f%len(perms)]
		shuffled := []RectDp{fourPanels[p[0]], fourPanels[p[1]], fourPanels[p[2]], fourPanels[p[3]]}
		c3.SetPanelAnchors(shuffled)
		now3 = now3.Add(16 * time.Millisecond)
		s := c3.Step(now3)
		if math.Hypot(float64(s.PosXDp-anchorPos.MinX), float64(s.PosYDp-anchorPos.MinY)) > 1.0 {
			t.Fatalf("panel shuffle frame %d teleported mascot from (%.1f,%.1f) to (%.1f,%.1f)",
				f, anchorPos.MinX, anchorPos.MinY, s.PosXDp, s.PosYDp)
		}
	}

	// 5. Removed loupe & wipe animations never activate.
	c3.SetServerSearchActive(true, now3)
	c3.TriggerScreenWipe(now3)
	c3.TriggerDebugState("loupe", now3)
	c3.TriggerDebugState("wipe", now3)
	now3 = now3.Add(16 * time.Millisecond)
	sNoProps := c3.Step(now3)
	if sNoProps.LoupeAlpha > 0.01 {
		t.Fatalf("expected zero LoupeAlpha, got %.2f", sNoProps.LoupeAlpha)
	}
	if rs3 := c3.RenderStateCopy(); rs3.Pose.WipeAlpha > 0.01 || rs3.Pose.LoupeAlpha > 0.01 {
		t.Fatalf("expected zero WipeAlpha/LoupeAlpha, got wipe=%.2f loupe=%.2f", rs3.Pose.WipeAlpha, rs3.Pose.LoupeAlpha)
	}
}
