package mascot

import "math"

// BehaviorID identifies the active high-level skeletal animation behavior.
type BehaviorID uint8

const (
	BehaviorIdle BehaviorID = iota
	BehaviorIntro
	BehaviorNoProfile
	BehaviorProfileTurn
	BehaviorGlobe
	BehaviorConnecting
	BehaviorBrake
	BehaviorHappy
	BehaviorAlert
	BehaviorError
	BehaviorCursorCurious // kept as alias for calm attentive gaze (NO arm-waving!)
	BehaviorClickReact    // single poke reaction (calm, expressive pacing)
	BehaviorMultiClickSquint
	BehaviorYawn
	BehaviorSitDangle
	BehaviorRestLie
	BehaviorSleep
	BehaviorWakeStretch
	BehaviorWalkFly
	BehaviorWalkBrake
	BehaviorWalkPerchSit
	BehaviorWalkHangPullUp
	BehaviorWalkPeekTop
	BehaviorWalkPeekSide
	BehaviorWalkPeekBottom
	BehaviorDrag
	BehaviorLand

	// New pouf & 11 interactive behaviors:
	BehaviorPoufSit
	BehaviorPoufRise
	BehaviorCurledSleep
	BehaviorWarmMug
	BehaviorHeadpat
	BehaviorPoke
	BehaviorHideHood
	BehaviorScreenKnock
	BehaviorScreenWipe
	BehaviorServerSearch
)

func (b BehaviorID) String() string {
	switch b {
	case BehaviorIdle:
		return "idle"
	case BehaviorIntro:
		return "intro"
	case BehaviorNoProfile:
		return "no_profile"
	case BehaviorProfileTurn:
		return "profile_turn"
	case BehaviorGlobe:
		return "globe"
	case BehaviorConnecting:
		return "connecting"
	case BehaviorBrake:
		return "brake"
	case BehaviorHappy:
		return "happy"
	case BehaviorAlert:
		return "alert"
	case BehaviorError:
		return "error"
	case BehaviorCursorCurious:
		return "cursor_curious"
	case BehaviorClickReact, BehaviorPoke:
		return "poke"
	case BehaviorMultiClickSquint, BehaviorHideHood:
		return "hide_hood"
	case BehaviorYawn:
		return "yawn"
	case BehaviorSitDangle:
		return "sit_dangle"
	case BehaviorRestLie:
		return "rest_lie"
	case BehaviorSleep, BehaviorCurledSleep:
		return "curled_sleep"
	case BehaviorWakeStretch:
		return "wake_stretch"
	case BehaviorWalkFly:
		return "walk_fly"
	case BehaviorWalkBrake:
		return "walk_brake"
	case BehaviorWalkPerchSit:
		return "walk_perch_sit"
	case BehaviorWalkHangPullUp:
		return "walk_hang_pullup"
	case BehaviorWalkPeekTop:
		return "walk_peek_top"
	case BehaviorWalkPeekSide:
		return "walk_peek_side"
	case BehaviorWalkPeekBottom:
		return "walk_peek_bottom"
	case BehaviorDrag:
		return "drag"
	case BehaviorLand:
		return "land"
	case BehaviorPoufSit:
		return "pouf_sit"
	case BehaviorPoufRise:
		return "pouf_rise"
	case BehaviorWarmMug:
		return "warm_mug"
	case BehaviorHeadpat:
		return "headpat"
	case BehaviorScreenKnock:
		return "screen_knock"
	case BehaviorScreenWipe:
		return "screen_wipe"
	case BehaviorServerSearch:
		return "server_search"
	default:
		return "idle"
	}
}

// IsSeatedOnPouf reports whether the behavior rests on the home-corner pouf.
func (b BehaviorID) IsSeatedOnPouf() bool {
	switch b {
	case BehaviorPoufSit, BehaviorCurledSleep, BehaviorSleep, BehaviorWarmMug, BehaviorRestLie, BehaviorSitDangle:
		return true
	default:
		return false
	}
}

// ClipEvalParams carries contextual motion parameters into procedural skeletal clip evaluation.
type ClipEvalParams struct {
	Behavior       BehaviorID
	Elapsed        float32 // seconds since current behavior started
	Phase          float32 // continuous monotonic animation clock (never reset on events!)
	TrafficWind    float32 // [0..1] smoothed local throughput modulation
	ReducedMotion  bool
	PokeVariant    int  // 0=gentle startle recoil, 1=pouting tuck behind collar
	HeadpatActive  bool // true while user is actively stroking hood
	MirrorX        bool
	SeatedOnPouf   bool    // true when resting on home pouf
	AtHomePouf     bool    // true when positioned at the home-corner pouf (never true when dragged away!)
	DragBodySwing  float32 // radians from physics DragBody
	DragLegSwing   float32 // radians from physics DragLegs
	HairLSwing     float32
	HairRSwing     float32
	BangsSwing     float32
	CloakHemSwing  float32
	CloakBackSwing float32
	GlobeAlpha     float32 // [0..1] smoothly faded globe visibility
	GlobeOrbit     float32 // monotonic globe ring orbit angle (rad)
}

// ClipIKRequests holds optional 2-bone analytical IK targets requested by the current behavior.
type ClipIKRequests struct {
	HandL IKTarget
	HandR IKTarget
	FootL IKTarget
	FootR IKTarget
}

// EvaluateClip populates pose with smooth, calm, continuous skeletal bone transforms.
// Standing default is straight, symmetric, poised, and deeply seated inside the collar socket
// (zero neck detachment, zero knock-kneed legs, zero jittery micro-twitch, zero arm-waving near cursor).
func EvaluateClip(rig *CompiledRig, p ClipEvalParams, pose *SkeletonPose) ClipIKRequests {
	pose.Reset()
	var ik ClipIKRequests

	setBone := func(idx int, dx, dy, rotDeg, sx, sy float32) {
		if idx < 0 || idx >= len(pose.Bones) {
			return
		}
		if sx == 0 {
			sx = 1
		}
		if sy == 0 {
			sy = 1
		}
		pose.Bones[idx] = LocalBoneTransform{
			DX:     dx,
			DY:     dy,
			RotRad: rotDeg * degToRad,
			ScaleX: sx,
			ScaleY: sy,
		}
	}

	addBone := func(idx int, dx, dy, rotDeg float32) {
		if idx < 0 || idx >= len(pose.Bones) {
			return
		}
		pose.Bones[idx].DX += dx
		pose.Bones[idx].DY += dy
		pose.Bones[idx].RotRad += rotDeg * degToRad
	}

	t := p.Elapsed
	ph := float64(p.Phase)

	// Calm, slow, synchronized breathing & gentle poise (ZERO multi-frequency twitch!).
	breath := float32(math.Sin(ph * 1.55))
	hover := float32(math.Sin(ph * 1.15))
	counterNod := float32(math.Sin(ph*1.55 - 0.5))
	if p.ReducedMotion {
		breath = 0
		hover = 0
		counterNod = 0
	}

	// On the legacy multi-part rig, lift head & lower collar to clear separate edges.
	// On the unified frontal mesh (rig.HasUnifiedBody), rest proportions already match
	// turnaround_part_3 pixel-for-pixel (ZERO artificial offset!).
	collarOffset := float32(14)
	headLift := float32(18)
	headRestDY := float32(2)
	collarSX, collarSY := float32(1.14), float32(1.16)
	bangsDY := float32(-2)
	eyeDY := float32(1)
	eyeSX, eyeSY := float32(1.08), float32(1.02)
	if rig.HasUnifiedBody {
		collarOffset = 0
		headLift = 0
		headRestDY = 0
		collarSX, collarSY = 1, 1
		bangsDY = 0
		eyeDY = 0
		eyeSX, eyeSY = 1, 1
	}
	neckOffset := collarOffset - headLift
	tiltHead := func(angle float32) {
		setBone(rig.IdxHead, 0, headRestDY, angle, 1, 1)
	}
	hoverAmp := float32(5.5 + 2.5*p.TrafficWind)
	setBone(rig.IdxRoot, 0, hover*hoverAmp, 0, 1, 1)
	setBone(rig.IdxPelvis, 0, breath*0.8, 0, 1, 1)
	setBone(rig.IdxTorso, 0, -breath*0.9, breath*0.6, 1, 1+breath*0.014)
	setBone(rig.IdxNeck, 0, neckOffset, counterNod*0.8, 1, 1)
	tiltHead(-counterNod * 1.4)
	setBone(rig.IdxCollar, 0, collarOffset, 0, collarSX, collarSY)
	if !rig.HasUnifiedBody {
		setBone(rig.IdxCloakHem, 0, -10, 0, 1, 1.08)
	} else {
		setBone(rig.IdxCloakHem, 0, 0, 0, 1, 1)
	}
	setBone(rig.IdxBangs, 0, bangsDY, 0, 1, 1)
	setBone(rig.IdxEyeL, 0, eyeDY, 0, eyeSX, eyeSY)
	setBone(rig.IdxEyeR, 0, eyeDY, 0, eyeSX, eyeSY)

	// Relaxed symmetric arms (on unified_body, rest angles match turnaround_part_3 directly!).
	if rig.HasUnifiedBody {
		setBone(rig.IdxShoulderL, 0, breath*0.6, breath*1.0, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -breath*1.0, 1, 1)
		setBone(rig.IdxShoulderR, 0, breath*0.6, -breath*1.0, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, breath*1.0, 1, 1)
	} else {
		setBone(rig.IdxShoulderL, -5, -4+breath*0.6, -5+breath, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -24-breath, 1, 1)
		setBone(rig.IdxShoulderR, 5, -4+breath*0.6, 5-breath, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 24+breath, 1, 1)
	}
	pose.HandLVariant = "open"
	pose.HandRVariant = "open"

	// Straight, poised, symmetric standing legs (zero inward knee kink!).
	// Account cleanly for rig.json rest rotations so total world thigh/shin angles stay straight ~0 deg.
	hipLComp := float32(0)
	kneeLComp := float32(0)
	hipRComp := float32(0)
	kneeRComp := float32(0)
	if rig.IdxHipL >= 0 {
		hipLComp = -rig.Spec.Bones[rig.IdxHipL].Rotation
	}
	if rig.IdxKneeL >= 0 {
		kneeLComp = -rig.Spec.Bones[rig.IdxKneeL].Rotation
	}
	if rig.IdxHipR >= 0 {
		hipRComp = -rig.Spec.Bones[rig.IdxHipR].Rotation
	}
	if rig.IdxKneeR >= 0 {
		kneeRComp = -rig.Spec.Bones[rig.IdxKneeR].Rotation
	}
	setBone(rig.IdxHipL, 0, 0, hipLComp, 1, 1)
	setBone(rig.IdxKneeL, 0, 0, kneeLComp, 1, 1)
	setBone(rig.IdxFootL, 0, 0, 0, 1, 1)
	setBone(rig.IdxHipR, 0, 0, hipRComp, 1, 1)
	setBone(rig.IdxKneeR, 0, 0, kneeRComp, 1, 1)
	setBone(rig.IdxFootR, 0, 0, 0, 1, 1)

	switch p.Behavior {
	case BehaviorIdle, BehaviorCursorCurious:
		// Calm poised upright stance; eyes & gentle head track cursor (ZERO arm-waving!).

	case BehaviorIntro:
		// Window open intro (2.2s gentle pacing):
		// 0.00..0.75s: Hood & glowing eyes peek up from bottom edge
		// 0.75..1.25s: Fingers grip the edge (grip variant + IK hands)
		// 1.25..1.90s: Smooth pull-up over edge
		// 1.90..2.20s: Soft hover settle
		const edgeY = float32(420)
		switch {
		case t < 0.75:
			u := smoothstep(t / 0.75)
			setBone(rig.IdxRoot, 0, lerpf(275, 162, u), 0, 1, 1)
			tiltHead(lerpf(6, -2, u))
			pose.ClipBottomY = edgeY
		case t < 1.25:
			u := smoothstep((t - 0.75) / 0.50)
			setBone(rig.IdxRoot, 0, lerpf(162, 124, u), 0, 1, 1)
			pose.HandLVariant = "grip"
			pose.HandRVariant = "grip"
			pose.HandsInFront = true
			ik.HandL = IKTarget{Active: true, TargetX: 190, TargetY: edgeY - 6, Weight: u, BendDir: -1}
			ik.HandR = IKTarget{Active: true, TargetX: 322, TargetY: edgeY - 6, Weight: u, BendDir: 1}
			pose.ClipBottomY = edgeY
		case t < 1.90:
			u := smoothstep((t - 1.25) / 0.65)
			setBone(rig.IdxRoot, 0, lerpf(124, -8, u), 0, 1, 1)
			setBone(rig.IdxTorso, 0, 0, lerpf(4, -3, u), 1, 1)
			pose.HandLVariant = "grip"
			pose.HandRVariant = "grip"
			pose.HandsInFront = u < 0.7
			gripW := 1.0 - smoothstep(clampf((u-0.55)/0.45, 0, 1))
			ik.HandL = IKTarget{Active: gripW > 0.02, TargetX: 190, TargetY: edgeY - 6, Weight: gripW, BendDir: -1}
			ik.HandR = IKTarget{Active: gripW > 0.02, TargetX: 322, TargetY: edgeY - 6, Weight: gripW, BendDir: 1}
			if u < 0.72 {
				pose.ClipBottomY = lerpf(edgeY, 540, u/0.72)
			}
		default:
			u := smoothstep(clampf((t-1.90)/0.30, 0, 1))
			setBone(rig.IdxRoot, 0, lerpf(-8, hover*hoverAmp, u), 0, 1, 1)
			pose.EyeHappy = (1 - u) * 0.45
		}

	case BehaviorNoProfile:
		// Calm poised standing/waiting posture with gentle breathing.
		setBone(rig.IdxRoot, 0, 6+hover*3.5, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, 2+breath*0.8, 1, 1+breath*0.014)
		tiltHead(-2 - counterNod*1.5)

	case BehaviorProfileTurn:
		// Gentle attentive turn (~0.90s) when selecting a profile.
		u := float32(math.Sin(float64(clampf(t/0.90, 0, 1)) * math.Pi))
		addBone(rig.IdxTorso, 0, -u*2, u*7)
		addBone(rig.IdxHead, 0, 0, u*9)
		pose.EyeWide = u * 0.30

	case BehaviorGlobe:
		// Server selection: glowing globe hovers beside character; left hand supports underneath,
		// right hand points toward it; two orbital rings rotate smoothly.
		setBone(rig.IdxRoot, -14, hover*4.5, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, 4+breath*0.8, 1, 1+breath*0.014)
		tiltHead(5 - counterNod*1.2)
		pose.HandLVariant = "open"
		pose.HandRVariant = "point"

		globeBob := float32(math.Sin(ph*1.7)) * 5.0
		if p.ReducedMotion {
			globeBob = 0
		}
		setBone(rig.IdxGlobe, 0, globeBob, 0, 1, 1)
		setBone(rig.IdxGlobeR1, 0, 0, p.GlobeOrbit*radToDeg, 1.0, 0.38+0.12*float32(math.Sin(float64(p.GlobeOrbit))))
		setBone(rig.IdxGlobeR2, 0, 0, -p.GlobeOrbit*0.72*radToDeg+52, 0.92, 0.42+0.12*float32(math.Cos(float64(p.GlobeOrbit))))

		gx := float32(364)
		gy := float32(258) + globeBob
		ik.HandL = IKTarget{Active: true, TargetX: gx - 24, TargetY: gy + 44, Weight: 0.92, BendDir: 1}
		ik.HandR = IKTarget{Active: true, TargetX: gx - 52, TargetY: gy - 10, Weight: 0.88, BendDir: 1}

	case BehaviorConnecting:
		// 0..0.36s anticipation crouch -> forward dash & sustained flight hold loop.
		if t < 0.36 && !p.ReducedMotion {
			u := smoothstep(t / 0.36)
			setBone(rig.IdxRoot, -u*12, u*18, 0, 1, 1)
			setBone(rig.IdxTorso, 0, u*4, lerpf(0, 14, u), 1, 1-u*0.04)
			tiltHead(lerpf(0, -10, u))
			setBone(rig.IdxHipL, 0, 0, -u*24, 1, 1)
			setBone(rig.IdxKneeL, 0, 0, u*46, 1, 1)
			setBone(rig.IdxHipR, 0, 0, -u*20, 1, 1)
			setBone(rig.IdxKneeR, 0, 0, u*42, 1, 1)
			setBone(rig.IdxShoulderL, 0, 0, u*38, 1, 1)
			setBone(rig.IdxShoulderR, 0, 0, u*34, 1, 1)
		} else {
			rush := float32(math.Sin(ph * 5.6))
			if p.ReducedMotion {
				rush = 0
			}
			setBone(rig.IdxRoot, 12+rush*3.0, -6+float32(math.Cos(ph*3.8))*4.5, 0, 1, 1)
			setBone(rig.IdxPelvis, 0, 0, 14, 1, 1)
			setBone(rig.IdxTorso, 0, 0, 16+rush*1.8, 1, 1)
			setBone(rig.IdxNeck, 0, neckOffset, -6, 1, 1)
			tiltHead(-12 - rush*1.0)
			setBone(rig.IdxShoulderL, 0, 0, 50+rush*4, 1, 1)
			setBone(rig.IdxElbowL, 0, 0, -16, 1, 1)
			setBone(rig.IdxShoulderR, 0, 0, 44-rush*4, 1, 1)
			setBone(rig.IdxElbowR, 0, 0, -14, 1, 1)
			setBone(rig.IdxHipL, 0, 0, 26+rush*3.5, 1, 1)
			setBone(rig.IdxKneeL, 0, 0, 38, 1, 1)
			setBone(rig.IdxHipR, 0, 0, 14-rush*3.5, 1, 1)
			setBone(rig.IdxKneeR, 0, 0, 46, 1, 1)
		}

	case BehaviorBrake:
		// Smooth air-brake recoil (~0.95s).
		u := float32(math.Sin(float64(clampf(t/0.95, 0, 1)) * math.Pi))
		setBone(rig.IdxRoot, -u*12, u*5, 0, 1, 1)
		setBone(rig.IdxPelvis, 0, 0, -u*12, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -u*14, 1, 1)
		tiltHead(u * 10)
		setBone(rig.IdxShoulderL, 0, 0, -u*48, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -u*16, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, -u*42, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, -u*12, 1, 1)
		pose.HandLVariant = "open"
		pose.HandRVariant = "open"

	case BehaviorHappy:
		// Straighten proudly, happy curved eyes & relieved exhale lift (~1.55s).
		env := float32(math.Sin(float64(clampf(t/1.55, 0, 1)) * math.Pi))
		setBone(rig.IdxRoot, 0, -env*14+hover*4, 0, 1, 1)
		setBone(rig.IdxTorso, 0, -env*3, -env*4, 1, 1+env*0.03)
		tiltHead(-env * 4)
		setBone(rig.IdxShoulderL, 0, 0, -env*18+4, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -env*24-6, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, env*18-4, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, env*24+6, 1, 1)
		pose.EyeHappy = clampf(env*1.15, 0, 1)

	case BehaviorAlert:
		// Edge-triggered lag/drop recoil (~1.15s, gentle damped motion).
		env := float32(math.Sin(float64(clampf(t/1.15, 0, 1)) * math.Pi))
		setBone(rig.IdxRoot, -env*10, -env*6, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -env*9, 1, 1)
		tiltHead(env * 6)
		setBone(rig.IdxShoulderL, 0, 0, -36*env, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -52*env, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, 36*env, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 52*env, 1, 1)
		pose.EyeWide = clampf(env*1.1, 0, 1)

	case BehaviorError:
		// Vigilant crossed-arms stance on VPN error/offline (straight balanced legs!).
		setBone(rig.IdxRoot, 0, 4+hover*2.5, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -2+breath*0.6, 1, 1+breath*0.012)
		tiltHead(3)
		setBone(rig.IdxShoulderL, 0, 0, -32, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -88, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, 32, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 88, 1, 1)
		pose.EyeSquint = 0.28

	case BehaviorClickReact, BehaviorPoke:
		// Slower, expressive single-click Poke reaction (~1.35s):
		// Variant 0: gentle startled hop & shy recoil.
		// Variant 1: pouting tuck behind her scarf collar!
		u := clampf(t/1.35, 0, 1)
		env := float32(math.Sin(float64(u) * math.Pi))
		if p.PokeVariant%2 == 0 {
			hop := float32(math.Sin(float64(clampf(u/0.42, 0, 1)) * math.Pi))
			setBone(rig.IdxRoot, -env*6, -hop*14, 0, 1, 1)
			setBone(rig.IdxTorso, 0, 0, -env*6, 1, 1+hop*0.025)
			tiltHead(env * 7)
			setBone(rig.IdxShoulderL, 0, 0, -env*24, 1, 1)
			setBone(rig.IdxElbowL, 0, 0, -env*38, 1, 1)
			setBone(rig.IdxShoulderR, 0, 0, env*24, 1, 1)
			setBone(rig.IdxElbowR, 0, 0, env*38, 1, 1)
			pose.EyeWide = clampf(hop*0.85, 0, 1)
			pose.EyeSquint = clampf((u-0.45)*1.2, 0, 0.45)
		} else {
			// Pouting tuck behind collar!
			tuck := smoothstep(clampf(u/0.28, 0, 1)) * (1.0 - smoothstep(clampf((u-0.72)/0.28, 0, 1)))
			setBone(rig.IdxRoot, 0, tuck*10, 0, 1, 1)
			setBone(rig.IdxTorso, 0, tuck*3, -tuck*4, 1, 1-tuck*0.02)
			tiltHead(tuck * 6)
			setBone(rig.IdxCollar, 0, collarOffset-tuck*5, 0, collarSX, collarSY)
			setBone(rig.IdxShoulderL, -5, -4, -5+tuck*22, 1, 1)
			setBone(rig.IdxElbowL, 0, 0, -24-tuck*105, 1, 1)
			setBone(rig.IdxShoulderR, 5, -4, 5-tuck*22, 1, 1)
			setBone(rig.IdxElbowR, 0, 0, 24+tuck*105, 1, 1)
			pose.HandLVariant, pose.HandRVariant = "grip", "grip"
			pose.EyeSquint = tuck * 0.78
			pose.WrapScarfInward = tuck * 0.55
		}

	case BehaviorHeadpat:
		// Affectionate headpat: happy squinted eyes, gentle head dip & sway, warm rising sparkles!
		sway := float32(math.Sin(ph * 2.8))
		dip := smoothstep(clampf(t/0.28, 0, 1))
		setBone(rig.IdxRoot, 0, 4+hover*3.0, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, sway*2.5, 1, 1+breath*0.018)
		tiltHead(dip*4 + sway*5.5)
		setBone(rig.IdxShoulderL, -5, -4, -5+dip*7, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -14-dip*14, 1, 1)
		setBone(rig.IdxShoulderR, 5, -4, 5-dip*7, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 14+dip*14, 1, 1)
		pose.EyeHappy = dip
		pose.EyeSquint = dip * 0.55
		pose.SparkleAlpha = dip

	case BehaviorMultiClickSquint, BehaviorHideHood:
		// Fold the forearms inward in front of the chest, then lift the
		// elbows toward the viewer as the palms reach the eyes.
		u := smoothstep(clampf(t/0.42, 0, 1))
		setBone(rig.IdxRoot, 0, u*8, 0, 1, 1)
		setBone(rig.IdxTorso, 0, u*3, -u*3, 1, 1-u*0.03)
		tiltHead(u * 4)
		setBone(rig.IdxHood, 0, u*4, 0, 1, 1)
		// Share the extra reach between shoulder and elbow so the palms
		// meet the eyes cleanly without stretching sleeves or inverting elbows!
		if rig.HasUnifiedBody {
			setBone(rig.IdxShoulderL, -12*u, -24*u, -52*u, 1, 1)
			setBone(rig.IdxElbowL, 0, -26*u, -138*u, 1, 1)
			setBone(rig.IdxHandL, 0, 0, -10*u, 1.08, 1.08)
			setBone(rig.IdxShoulderR, 12*u, -24*u, 52*u, 1, 1)
			setBone(rig.IdxElbowR, 0, -26*u, 138*u, 1, 1)
			setBone(rig.IdxHandR, 0, 0, 10*u, 1.08, 1.08)
		} else {
			armLift := headLift * u / 2
			setBone(rig.IdxShoulderL, -5-7*u, -4+u-armLift, -5-35*u, 1, 1)
			setBone(rig.IdxElbowL, 0, -10*u-armLift, -24-124*u, 1, 1)
			setBone(rig.IdxHandL, 0, 0, -u*32, 1.10, 1.10)
			setBone(rig.IdxShoulderR, 5+7*u, -4+u-armLift, 5+35*u, 1, 1)
			setBone(rig.IdxElbowR, 0, -10*u-armLift, 24+124*u, 1, 1)
			setBone(rig.IdxHandR, 0, 0, u*32, 1.10, 1.10)
		}
		pose.HandLVariant = "open"
		pose.HandRVariant = "open"
		pose.HandsInFront = true
		pose.EyeSquint = u * 0.78
		pose.EyelidClose = u * 0.35
		pose.WrapScarfInward = u
		pose.CoverEyes = u

	case BehaviorPoufSit:
		setBone(rig.IdxTorso, 0, 0, 3+breath*0.8, 1, 1+breath*0.015)
		tiltHead(-2 - counterNod*1.4)

	case BehaviorPoufRise:
		u := smoothstep(clampf(t/0.78, 0, 1))
		setBone(rig.IdxTorso, 0, 0, (1-u)*5, 1, 1)

	case BehaviorWarmMug:
		// Cozy seated pose IN the pouf warming both hands around a steaming ceramic mug (stable VPN!).
		sip := float32(math.Sin(ph*0.95))*0.5 + 0.5
		if p.ReducedMotion {
			sip = 0
		}
		setBone(rig.IdxTorso, 0, 0, 3+breath*0.7, 1, 1+breath*0.015)
		tiltHead(3 - sip*3)
		pose.HandLVariant = "grip"
		pose.HandRVariant = "grip"
		pose.HandsInFront = true
		// Hold the cup between the cuffs. Keep both elbows outside the
		// torso as the forearms lift, independent of facing direction.
		setBone(rig.IdxShoulderL, -6, -3, 19, 1, 1)
		setBone(rig.IdxShoulderR, 6, -3, -19, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -117-sip*13, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 117+sip*13, 1, 1)
		pose.MugAlpha = smoothstep(clampf(t/0.35, 0, 1))
		pose.EyeHappy = 0.45

	case BehaviorScreenKnock:
		// Presses both open gloved palms forward against invisible screen glass & knocks 3 times (~2.6s)!
		u := clampf(t/2.60, 0, 1)
		lean := smoothstep(clampf(u/0.16, 0, 1)) * (1.0 - smoothstep(clampf((u-0.84)/0.16, 0, 1)))
		// 3 distinct gentle knocks between u=0.20..0.80.
		knockPulse := float32(0)
		if u >= 0.20 && u <= 0.80 {
			kPhase := (u - 0.20) / 0.20 // 0..3
			frac := kPhase - float32(math.Floor(float64(kPhase)))
			knockPulse = float32(math.Sin(float64(frac) * math.Pi))
		}
		setBone(rig.IdxRoot, 0, -lean*6, 0, 1+lean*0.04, 1+lean*0.04)
		setBone(rig.IdxTorso, 0, 0, lean*5, 1, 1)
		tiltHead(-lean*3 + knockPulse*2)
		pose.HandLVariant = "open"
		pose.HandRVariant = "open"
		pose.HandsInFront = true
		ik.HandL = IKTarget{Active: true, TargetX: 192, TargetY: 222 - knockPulse*8, Weight: lean, BendDir: -1}
		ik.HandR = IKTarget{Active: true, TargetX: 320, TargetY: 222 - knockPulse*8, Weight: lean, BendDir: 1}
		pose.KnockAlpha = clampf(knockPulse*lean, 0, 1)
		pose.EyeWide = lean * 0.45

	case BehaviorScreenWipe:
		// Removed per live UX feedback: keep calm idle posture with zero flying cloth/arm.
		setBone(rig.IdxRoot, 0, hover*hoverAmp, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, breath*0.8, 1, 1+breath*0.016)
		tiltHead(-counterNod * 1.4)

	case BehaviorServerSearch:
		// Removed per live UX feedback (no magnifying glass / loupe): keep calm idle posture.
		setBone(rig.IdxRoot, 0, hover*hoverAmp, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, breath*0.8, 1, 1+breath*0.016)
		tiltHead(-counterNod * 1.4)

	case BehaviorYawn:
		// Long idle yawn (~1.8s): head tilts gently back, arms stretch, drowsy eyes.
		env := float32(math.Sin(float64(clampf(t/1.80, 0, 1)) * math.Pi))
		setBone(rig.IdxRoot, 0, 16-env*4, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -env*8, 1, 1+env*0.035)
		tiltHead(-env * 12)
		setBone(rig.IdxShoulderL, 0, 0, -env*62, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -env*38, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, env*62, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, env*38, 1, 1)
		pose.EyelidClose = clampf(env*0.72, 0, 1)

	case BehaviorSitDangle, BehaviorWalkPerchSit:
		// Sitting on ledge: weight on pelvis, hips flexed, legs dangling & swinging gently!
		swing := float32(math.Sin(ph * 1.75))
		if p.ReducedMotion {
			swing = 0
		}
		setBone(rig.IdxRoot, 0, 32, 0, 1, 1)
		setBone(rig.IdxPelvis, 0, 0, -6, 1, 1)
		setBone(rig.IdxTorso, 0, 0, 4+breath*1.0, 1, 1+breath*0.016)
		tiltHead(-2 - counterNod*1.5)
		setBone(rig.IdxShoulderL, 0, 0, 20, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -16, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, -20, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 16, 1, 1)
		setBone(rig.IdxHipL, 0, 0, -60, 1, 1)
		setBone(rig.IdxKneeL, 0, 0, 66+swing*14, 1, 1)
		setBone(rig.IdxFootL, 0, 0, 12+swing*6, 1, 1)
		setBone(rig.IdxHipR, 0, 0, -56, 1, 1)
		setBone(rig.IdxKneeR, 0, 0, 62-swing*14, 1, 1)
		setBone(rig.IdxFootR, 0, 0, 10-swing*6, 1, 1)

	case BehaviorRestLie, BehaviorSleep, BehaviorCurledSleep:
		// At home pouf: rest/curl onto the cushion. When dragged away (!AtHomePouf):
		// gently doze standing/leaning in place with closed eyes & floating Zzz (no invisible mid-air seat!).
		sleep := p.Behavior != BehaviorRestLie
		lean := float32(6)
		pose.EyelidClose = 0.72
		if sleep {
			lean = 12
			pose.EyelidClose = 1
			pose.CurledSleepAlpha = 1
		}
		if p.AtHomePouf {
			setBone(rig.IdxTorso, 0, lean, lean, 1, 0.94+breath*0.015)
			tiltHead(lean + breath)
		} else {
			setBone(rig.IdxRoot, 0, hover*1.8, 0, 1, 1)
			setBone(rig.IdxTorso, 0, lean*0.35, lean*0.55, 1, 0.98+breath*0.014)
			tiltHead(lean*0.75 + breath*1.2)
		}

	case BehaviorWakeStretch:
		// Sleepy wake-up stretch (~1.55s): stretches arms overhead, arches gently, blinks open!
		u := clampf(t/1.55, 0, 1)
		stretch := float32(math.Sin(float64(u) * math.Pi))
		setBone(rig.IdxRoot, 0, lerpf(62, -4, smoothstep(u)), 0, 1, 1)
		setBone(rig.IdxTorso, 0, -stretch*5, -stretch*10, 1, 1+stretch*0.04)
		tiltHead(-stretch * 10)
		setBone(rig.IdxShoulderL, 0, 0, -stretch*125, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -stretch*22, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, stretch*125, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, stretch*22, 1, 1)
		setBone(rig.IdxHipL, 0, 0, lerpf(-54, hipLComp, smoothstep(u)), 1, 1)
		setBone(rig.IdxKneeL, 0, 0, lerpf(72, kneeLComp, smoothstep(u)), 1, 1)
		setBone(rig.IdxHipR, 0, 0, lerpf(54, hipRComp, smoothstep(u)), 1, 1)
		setBone(rig.IdxKneeR, 0, 0, lerpf(-72, kneeRComp, smoothstep(u)), 1, 1)
		pose.EyelidClose = clampf(1.0-u*2.0, 0, 1)
		pose.EyeHappy = clampf((u-0.45)*1.2, 0, 0.65)

	case BehaviorWalkFly:
		// Graceful autonomous flight glide between home and panel/edge anchor.
		setBone(rig.IdxRoot, 0, float32(math.Sin(ph*4.2))*6.0, 0, 1, 1)
		setBone(rig.IdxPelvis, 0, 0, 16, 1, 1)
		setBone(rig.IdxTorso, 0, 0, 18, 1, 1)
		tiltHead(-14)
		setBone(rig.IdxShoulderL, 0, 0, 52, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -14, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, 46, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, -16, 1, 1)
		setBone(rig.IdxHipL, 0, 0, 28, 1, 1)
		setBone(rig.IdxKneeL, 0, 0, 38, 1, 1)
		setBone(rig.IdxHipR, 0, 0, 16, 1, 1)
		setBone(rig.IdxKneeR, 0, 0, 48, 1, 1)

	case BehaviorWalkBrake:
		u := float32(math.Sin(float64(clampf(t/0.48, 0, 1)) * math.Pi))
		setBone(rig.IdxRoot, -u*8, u*4, 0, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -u*12, 1, 1)
		tiltHead(u * 8)
		setBone(rig.IdxShoulderL, 0, 0, -u*38, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, -u*34, 1, 1)

	case BehaviorWalkHangPullUp:
		// Hands locked via 2-bone IK to panel top edge (clearly visible gripping ledge!),
		// hang & sway gently (0..2.0s), then smooth pull-up (2.0..3.1s).
		sway := float32(math.Sin(ph * 2.1))
		if p.ReducedMotion {
			sway = 0
		}
		if t < 2.00 {
			setBone(rig.IdxRoot, sway*5, 30, 0, 1, 1)
			setBone(rig.IdxPelvis, 0, 0, sway*5, 1, 1)
			setBone(rig.IdxTorso, 0, 0, sway*4, 1, 1)
			tiltHead(-6 - sway*3)
			setBone(rig.IdxHipL, 0, 0, 6+sway*10, 1, 1)
			setBone(rig.IdxKneeL, 0, 0, 14+sway*10, 1, 1)
			setBone(rig.IdxHipR, 0, 0, -6+sway*10, 1, 1)
			setBone(rig.IdxKneeR, 0, 0, 18+sway*10, 1, 1)
			pose.HandLVariant = "grip"
			pose.HandRVariant = "grip"
			pose.HandsInFront = true
			ik.HandL = IKTarget{Active: true, TargetX: 144, TargetY: 140, Weight: 1.0, BendDir: -1}
			ik.HandR = IKTarget{Active: true, TargetX: 368, TargetY: 140, Weight: 1.0, BendDir: 1}
		} else {
			u := smoothstep(clampf((t-2.00)/1.05, 0, 1))
			setBone(rig.IdxRoot, 0, lerpf(30, -8, u), 0, 1, 1)
			setBone(rig.IdxTorso, 0, 0, lerpf(5, -3, u), 1, 1)
			pose.HandLVariant = "grip"
			pose.HandRVariant = "grip"
			pose.HandsInFront = u < 0.7
			w := 1.0 - smoothstep(clampf((u-0.65)/0.35, 0, 1))
			ik.HandL = IKTarget{Active: w > 0.02, TargetX: 144, TargetY: 140, Weight: w, BendDir: -1}
			ik.HandR = IKTarget{Active: w > 0.02, TargetX: 368, TargetY: 140, Weight: w, BendDir: 1}
		}

	case BehaviorWalkPeekTop:
		// Smooth animated upside-down peek DOWN flush from the real TOP window/panel edge (Y_top=8)!
		const topEdgeY = float32(8)
		rise := smoothstep(clampf(t/0.65, 0, 1))
		setBone(rig.IdxRoot, 0, lerpf(-520, -424, rise), 180, 1, 1)
		tiltHead(float32(math.Sin(ph*1.4)) * 4.5)
		pose.HandLVariant = "grip"
		pose.HandRVariant = "grip"
		pose.HandsInFront = true
		ik.HandL = IKTarget{Active: true, TargetX: 324, TargetY: topEdgeY + 14, Weight: rise, BendDir: 1}
		ik.HandR = IKTarget{Active: true, TargetX: 188, TargetY: topEdgeY + 14, Weight: rise, BendDir: -1}
		pose.ClipTopY = topEdgeY

	case BehaviorWalkPeekSide:
		// Smooth animated curious sideways peek flush out from behind the real vertical edge (X_right=506 / mirrored X_left=6)!
		const sideEdgeX = float32(506)
		rise := smoothstep(clampf(t/0.65, 0, 1))
		setBone(rig.IdxRoot, lerpf(304, 208, rise), 14, 0, 1, 1)
		setBone(rig.IdxPelvis, 0, 0, -15*rise, 1, 1)
		setBone(rig.IdxTorso, 0, 0, -17*rise, 1, 1)
		tiltHead(-10*rise + float32(math.Sin(ph*1.5))*3.5)
		pose.HandLVariant = "grip"
		pose.HandRVariant = "grip"
		pose.HandsInFront = true
		ik.HandL = IKTarget{Active: true, TargetX: sideEdgeX - 16, TargetY: 204, Weight: rise, BendDir: -1}
		ik.HandR = IKTarget{Active: true, TargetX: sideEdgeX - 14, TargetY: 268, Weight: rise, BendDir: 1}
		pose.ClipRightX = sideEdgeX

	case BehaviorWalkPeekBottom:
		// Smooth animated upward peek flush out of the real BOTTOM window/panel edge (Y_bot=510)!
		const edgeY = float32(510)
		rise := smoothstep(clampf(t/0.68, 0, 1))
		setBone(rig.IdxRoot, 0, lerpf(424, 304, rise), 0, 1, 1)
		tiltHead(-4 + float32(math.Sin(ph*1.5))*4.5)
		pose.HandLVariant = "grip"
		pose.HandRVariant = "grip"
		pose.HandsInFront = true
		ik.HandL = IKTarget{Active: true, TargetX: 192, TargetY: edgeY - 12, Weight: rise, BendDir: -1}
		ik.HandR = IKTarget{Active: true, TargetX: 320, TargetY: edgeY - 12, Weight: rise, BendDir: 1}
		pose.ClipBottomY = edgeY

	case BehaviorDrag:
		// Suspended by hood! Pendulum inertia swings torso, pelvis & dangling legs smoothly.
		bodyDeg := p.DragBodySwing * radToDeg
		legDeg := p.DragLegSwing * radToDeg
		setBone(rig.IdxRoot, 0, -6, 0, 1, 1)
		setBone(rig.IdxPelvis, 0, 6, bodyDeg*0.65, 1, 1)
		setBone(rig.IdxTorso, 0, 4, bodyDeg*0.85, 1, 1)
		tiltHead(-bodyDeg * 0.35)
		setBone(rig.IdxShoulderL, 0, 0, -24+bodyDeg*0.5, 1, 1)
		setBone(rig.IdxElbowL, 0, 0, -30, 1, 1)
		setBone(rig.IdxShoulderR, 0, 0, 24+bodyDeg*0.5, 1, 1)
		setBone(rig.IdxElbowR, 0, 0, 30, 1, 1)
		setBone(rig.IdxHipL, 0, 0, 6+legDeg, 1, 1)
		setBone(rig.IdxKneeL, 0, 0, 18+legDeg*0.65, 1, 1)
		setBone(rig.IdxHipR, 0, 0, -6+legDeg, 1, 1)
		setBone(rig.IdxKneeR, 0, 0, 20+legDeg*0.65, 1, 1)
		pose.EyeWide = 0.40

	case BehaviorLand:
		// Soft cushioned landing after drag release (~0.65s).
		u := clampf(t/0.65, 0, 1)
		squash := float32(math.Sin(float64(u) * math.Pi))
		setBone(rig.IdxRoot, 0, squash*14, 0, 1, 1)
		setBone(rig.IdxTorso, 0, squash*4, squash*6, 1+squash*0.03, 1-squash*0.04)
		tiltHead(-squash * 4)
		setBone(rig.IdxHipL, 0, 0, -squash*20, 1, 1)
		setBone(rig.IdxKneeL, 0, 0, squash*40, 1, 1)
		setBone(rig.IdxHipR, 0, 0, -squash*18, 1, 1)
		setBone(rig.IdxKneeR, 0, 0, squash*36, 1, 1)
	}

	// Share the seat anchor and leg pose across sitting, reactions and rising.
	// The unmirrored rig faces right, but the cushion always stays at x=42%.
	seated := float32(0)
	switch p.Behavior {
	case BehaviorPoufSit:
		seated = 1
		// Bring both forearms inward naturally over the lap.
		if rig.HasUnifiedBody {
			setBone(rig.IdxShoulderL, -2, 0, -8, 1, 1)
			setBone(rig.IdxElbowL, 0, 0, -48, 1, 1)
			setBone(rig.IdxShoulderR, 2, 0, 8, 1, 1)
			setBone(rig.IdxElbowR, 0, 0, 48, 1, 1)
		} else {
			setBone(rig.IdxShoulderL, -5, -4, -4, 1, 1)
			setBone(rig.IdxElbowL, 0, 0, -58, 1, 1)
			setBone(rig.IdxShoulderR, 5, -4, 4, 1, 1)
			setBone(rig.IdxElbowR, 0, 0, 58, 1, 1)
		}
	case BehaviorRestLie, BehaviorSleep, BehaviorCurledSleep:
		if p.AtHomePouf {
			seated = 1
			if rig.HasUnifiedBody {
				setBone(rig.IdxShoulderL, -2, 0, -8, 1, 1)
				setBone(rig.IdxElbowL, 0, 0, -48, 1, 1)
				setBone(rig.IdxShoulderR, 2, 0, 8, 1, 1)
				setBone(rig.IdxElbowR, 0, 0, 48, 1, 1)
			} else {
				setBone(rig.IdxShoulderL, -5, -4, -4, 1, 1)
				setBone(rig.IdxElbowL, 0, 0, -58, 1, 1)
				setBone(rig.IdxShoulderR, 5, -4, 4, 1, 1)
				setBone(rig.IdxElbowR, 0, 0, 58, 1, 1)
			}
		}
	case BehaviorWarmMug:
		seated = 1
	case BehaviorPoke, BehaviorHeadpat, BehaviorHideHood, BehaviorYawn, BehaviorWakeStretch, BehaviorProfileTurn:
		if p.SeatedOnPouf {
			seated = 1
		}
	case BehaviorPoufRise:
		seated = 1 - smoothstep(clampf(t/0.78, 0, 1))
	}
	pose.SeatWeight = seated
	if seated > 0 {
		x := float32(-39)
		if p.MirrorX {
			x = 39
		}
		sway := float32(math.Sin(ph*1.35)) * 3
		if p.ReducedMotion {
			sway = 0
		}
		setBone(rig.IdxRoot, x*seated, lerpf(hover*hoverAmp, 34, seated), 0, 1, 1)
		if ik.HandL.Active {
			ik.HandL.TargetX += x * seated
			ik.HandL.TargetY += 34 * seated
		}
		if ik.HandR.Active {
			ik.HandR.TargetX += x * seated
			ik.HandR.TargetY += 34 * seated
		}
		setBone(rig.IdxPelvis, 0, 0, -2*seated, 1, 1)
		setBone(rig.IdxHipL, -2*seated, -4*seated, 15*seated, 1, 1-0.36*seated)
		setBone(rig.IdxKneeL, 0, -4*seated, (-12+sway)*seated, 1, 1)
		setBone(rig.IdxFootL, 0, -2*seated, -3*seated, 1, 1+0.25*seated)
		setBone(rig.IdxHipR, 2*seated, -4*seated, -15*seated, 1, 1-0.36*seated)
		setBone(rig.IdxKneeR, 0, -4*seated, (12-sway)*seated, 1, 1)
		setBone(rig.IdxFootR, 0, -2*seated, 3*seated, 1, 1+0.25*seated)
	}

	// Secondary hair strands & cloak hem short-inertia springs (additive layer).
	if !p.ReducedMotion {
		addBone(rig.IdxHairL, 0, 0, p.HairLSwing*radToDeg)
		addBone(rig.IdxHairR, 0, 0, p.HairRSwing*radToDeg)
		addBone(rig.IdxBangs, 0, 0, p.BangsSwing*radToDeg)
		addBone(rig.IdxCloakHem, 0, 0, p.CloakHemSwing*radToDeg)
		addBone(rig.IdxCloakBack, 0, 0, p.CloakBackSwing*radToDeg)
	}

	// Globe prop visibility & orbital rotation smoothly driven even during blend-out.
	pose.GlobeAlpha = p.GlobeAlpha
	pose.GlobeOrbit = p.GlobeOrbit

	ClampJointLimits(rig, pose)
	return ik
}
