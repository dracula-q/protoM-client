// Package mascot implements the shared 2D skeletal animation, secondary cloth physics,
// 2-bone analytical IK, continuous eye-gaze tracking, and Gio mesh renderer for the protoM mascot.
package mascot

// Pose names legacy key-pose identifiers mapped from the active skeletal BehaviorID
// for backwards-compatible inspection and telemetry.
type Pose string

const (
	PoseIdle    Pose = "idle"
	PoseBlink   Pose = "blink"
	PoseLook    Pose = "look"
	PoseYawn    Pose = "yawn"
	PoseSleep   Pose = "sleep"
	PoseRest    Pose = "rest"
	PoseWake    Pose = "wake"
	PoseConnect Pose = "connect"
	PoseDash    Pose = "dash"
	PoseRush    Pose = "rush"
	PoseBrake   Pose = "brake"
	PoseProud   Pose = "proud"
	PoseAlert   Pose = "alert"
	PoseOffline Pose = "offline"
	PoseAnnoyed Pose = "annoyed"
	PoseSquint  Pose = "squint"
	PoseLean    Pose = "lean"
	PoseUp      Pose = "up"
	PoseDown    Pose = "down"
	PoseDrag    Pose = "drag"
	PoseDrop    Pose = "drop"
	PoseFloat   Pose = "float"
	PoseDive    Pose = "dive"
	PoseEmerge  Pose = "emerge"
	PoseHide    Pose = "hide"
	PosePeek    Pose = "peek"
	PoseRelax   Pose = "relax"
	PoseRise    Pose = "rise"
	PoseSpin    Pose = "spin"
	PoseWrap    Pose = "wrap"
)

func behaviorToLegacyPose(b BehaviorID) Pose {
	switch b {
	case BehaviorIntro:
		return PoseEmerge
	case BehaviorNoProfile:
		return PoseRelax
	case BehaviorProfileTurn:
		return PoseLook
	case BehaviorGlobe:
		return PoseFloat
	case BehaviorConnecting:
		return PoseDash
	case BehaviorBrake:
		return PoseBrake
	case BehaviorHappy:
		return PoseProud
	case BehaviorAlert:
		return PoseAlert
	case BehaviorError:
		return PoseOffline
	case BehaviorCursorCurious:
		return PoseLean
	case BehaviorClickReact, BehaviorPoke:
		return PoseRise
	case BehaviorMultiClickSquint, BehaviorHideHood:
		return PoseSquint
	case BehaviorYawn:
		return PoseYawn
	case BehaviorSitDangle, BehaviorPoufSit, BehaviorWarmMug:
		return PoseRest
	case BehaviorPoufRise:
		return PoseRise
	case BehaviorRestLie:
		return PoseWrap
	case BehaviorSleep, BehaviorCurledSleep:
		return PoseSleep
	case BehaviorWakeStretch:
		return PoseWake
	case BehaviorHeadpat:
		return PoseProud
	case BehaviorScreenKnock:
		return PoseAlert
	case BehaviorScreenWipe:
		return PoseSpin
	case BehaviorServerSearch:
		return PoseLook
	case BehaviorWalkFly:
		return PoseDive
	case BehaviorWalkBrake:
		return PoseBrake
	case BehaviorWalkPerchSit:
		return PoseRest
	case BehaviorWalkHangPullUp:
		return PoseRise
	case BehaviorWalkPeekTop, BehaviorWalkPeekSide, BehaviorWalkPeekBottom:
		return PosePeek
	case BehaviorDrag:
		return PoseDrag
	case BehaviorLand:
		return PoseDrop
	default:
		return PoseIdle
	}
}
