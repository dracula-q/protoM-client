package mascot

import (
	"image"
	"image/color"
	"math"
	"strings"
	"sync"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// VPNState describes the high-level tunnel lifecycle driving mascot behavior.
type VPNState uint8

const (
	StateIdle VPNState = iota
	StateConnecting
	StateConnected
	StateDisconnecting
	StateFailed
)

func (s VPNState) String() string {
	switch s {
	case StateIdle:
		return "idle"
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	case StateDisconnecting:
		return "disconnecting"
	case StateFailed:
		return "failed"
	default:
		return "idle"
	}
}

// ParseVPNState maps core/UI state strings and error flags to VPNState.
func ParseVPNState(stateStr string, hasError bool) VPNState {
	s := strings.ToLower(strings.TrimSpace(stateStr))
	switch s {
	case "starting", "connecting", "reconnecting", "handshaking":
		return StateConnecting
	case "running", "connected", "active", "online":
		return StateConnected
	case "stopping", "disconnecting":
		return StateDisconnecting
	case "error", "failed", "fault", "offline":
		return StateFailed
	}
	if hasError {
		return StateFailed
	}
	return StateIdle
}

// Autonomous action frequency presets (matching settings.ShorohSettings.AutonomousFreq).
const (
	FreqNever     = "never"
	FreqRarely    = "rarely"
	FreqSometimes = "sometimes"
	FreqOften     = "often"
)

// RectDp represents an axis-aligned rectangle in device-independent pixels (dp).
type RectDp struct {
	MinX float32
	MinY float32
	MaxX float32
	MaxY float32
}

// RectDpFromPx converts a pixel rectangle into dp using pxPerDp (defaulting to 1 if <= 0).
func RectDpFromPx(r image.Rectangle, pxPerDp float32) RectDp {
	if pxPerDp <= 0 {
		pxPerDp = 1.0
	}
	inv := 1.0 / pxPerDp
	return RectDp{
		MinX: float32(r.Min.X) * inv,
		MinY: float32(r.Min.Y) * inv,
		MaxX: float32(r.Max.X) * inv,
		MaxY: float32(r.Max.Y) * inv,
	}
}

// ToPx converts r from dp into integer pixels using pxPerDp.
func (r RectDp) ToPx(pxPerDp float32) image.Rectangle {
	if pxPerDp <= 0 {
		pxPerDp = 1.0
	}
	return image.Rect(
		int(math.Round(float64(r.MinX*pxPerDp))),
		int(math.Round(float64(r.MinY*pxPerDp))),
		int(math.Round(float64(r.MaxX*pxPerDp))),
		int(math.Round(float64(r.MaxY*pxPerDp))),
	)
}

func (r RectDp) Width() float32  { return r.MaxX - r.MinX }
func (r RectDp) Height() float32 { return r.MaxY - r.MinY }
func (r RectDp) Empty() bool     { return r.MaxX <= r.MinX || r.MaxY <= r.MinY }

func (r RectDp) Contains(x, y float32) bool {
	return !r.Empty() && x >= r.MinX && x <= r.MaxX && y >= r.MinY && y <= r.MaxY
}

func (r RectDp) Intersects(o RectDp) bool {
	return !r.Empty() && !o.Empty() &&
		r.MinX < o.MaxX && r.MaxX > o.MinX &&
		r.MinY < o.MaxY && r.MaxY > o.MinY
}

func (r RectDp) ClampBox(x, y, w, h float32) (float32, float32) {
	if r.Empty() {
		return x, y
	}
	maxX := r.MaxX - w
	if maxX < r.MinX {
		x = r.MinX + (r.Width()-w)*0.5
	} else {
		x = clampf(x, r.MinX, maxX)
	}
	maxY := r.MaxY - h
	if maxY < r.MinY {
		y = r.MinY + (r.Height()-h)*0.5
	} else {
		y = clampf(y, r.MinY, maxY)
	}
	return x, y
}

// Config controls mascot visibility, accessibility motion policy, interactivity,
// roaming, autonomous frequency, orientation, and idle sleep timeouts.
type Config struct {
	Enabled           bool
	ReducedMotion     bool
	Interactive       bool // CursorReaction ("Реагировать на курсор")
	RoamOutsideHeader bool // ("Вылетать за пределы шапки")
	AutonomousFreq    string
	FaceLeft          bool
	DefaultSizeDp     float32
	IdleYawnTimeout   time.Duration
	IdleSleepTimeout  time.Duration
}

// DefaultConfig returns the standard desktop Overview configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:           true,
		ReducedMotion:     false,
		Interactive:       true,
		RoamOutsideHeader: true,
		AutonomousFreq:    FreqSometimes,
		FaceLeft:          true,
		DefaultSizeDp:     float32(theme.OverviewShorohSize),
		IdleYawnTimeout:   25 * time.Second,
		IdleSleepTimeout:  55 * time.Second,
	}
}

// DrawOptions configures themed and bounds-aware mascot rendering.
type DrawOptions struct {
	Size       unit.Dp
	Now        time.Time
	LightTheme bool
	Bounds     image.Rectangle // Optional explicit pixel bounds in caller's coordinate space
}

// Snapshot captures the mascot's resolved visual and spatial state at a timestamp.
type Snapshot struct {
	Enabled       bool
	Behavior      BehaviorID
	Pose          Pose
	PrevPose      Pose
	Blend         float32 // 1.0 = fully settled into current clip blend
	OffsetXDp     float32
	OffsetYDp     float32
	PosXDp        float32
	PosYDp        float32
	HasOverlayPos bool
	Roaming       bool
	SeatedOnPouf  bool
	FaceLeft      bool
	TiltRadians   float32
	ScarfSway     float32
	EyeGazeX      float32 // [-1..1] continuous eye gaze
	EyeGazeY      float32
	HeadGazeX     float32
	HeadGazeY     float32
	TorsoGazeX    float32
	TorsoGazeY    float32
	EyelidClose   float32
	GlobeAlpha    float32
	SparkleAlpha  float32
	MugAlpha      float32
	LoupeAlpha    float32
	Animating     bool
}

// FrameMetrics provides live diagnostic/QA metrics for frame-rate, physics, IK, and gaze validation.
type FrameMetrics struct {
	FromAtlas     bool
	BoneCount     int
	PartCount     int
	PhysicsSteps  uint64
	Behavior      BehaviorID
	EyeGazeX      float32
	EyeGazeY      float32
	HeadGazeX     float32
	HeadGazeY     float32
	TorsoGazeX    float32
	TorsoGazeY    float32
	IKHandLWeight float32
	IKHandRWeight float32
	GlobeAlpha    float32
	Animating     bool
}

type walkStage uint8

const (
	walkNone walkStage = iota
	walkDepart
	walkBrake
	walkAction
	walkPause
	walkReturn
)

type walkActionKind uint8

const (
	walkActPerchSit walkActionKind = iota
	walkActHangPullUp
	walkActPeekTop
	walkActPeekSide
	walkActPeekBottom
	walkActCount
)

type autoActionKind uint8

const (
	autoActPoufSit autoActionKind = autoActionKind(walkActCount) + iota
	autoActWarmMug
	autoActStretchYawn
	autoActCuriousGlance
)

const (
	// Target ~60fps display refresh cadence while actively animating (independent of 1Hz telemetry).
	activeFrameStep   = 16 * time.Millisecond
	defaultBlendSec   = float32(0.24) // silky ~240ms smooth bone transitions
	walkDepartSec     = float32(1.55)
	walkBrakeSec      = float32(0.48)
	walkActionSec     = float32(3.40)
	walkPauseSec      = float32(0.75)
	walkReturnSec     = float32(1.45)
	clickSquintWindow = 1800 * time.Millisecond
)

// ShorohController is the thread-safe, stateful 2D skeletal animation, secondary cloth physics,
// analytical IK, continuous eye-gaze, pouf interaction, and workspace roaming controller.
type ShorohController struct {
	mu sync.Mutex

	rig          *CompiledRig
	cfg          Config
	state        VPNState
	hasProfile   bool
	inBackground bool
	powerSave    bool

	initialized     bool
	introPlayed     bool
	startTime       time.Time
	lastStepTime    time.Time
	lastActiveAt    time.Time
	lastUserInputAt time.Time
	stateSince      time.Time

	// Behavior & smooth bone-transform blending (never resetting physics velocity or phase!).
	currBehavior    BehaviorID
	prevBehavior    BehaviorID
	behaviorElapsed float32
	timedDuration   float32
	timedNext       BehaviorID
	hasTimedNext    bool
	blendElapsed    float32
	blendDuration   float32
	blendFromPose   SkeletonPose
	targetPose      SkeletonPose
	currPose        SkeletonPose
	worldMats       []Mat2D

	// Continuous gaze, layered follow lag, and smooth blinking (A3).
	gaze GazeState

	// Fixed-timestep 1/120s secondary physics (scarves, hair, cloak, drag swing, pouf squish).
	physics PhysicsWorld

	// Interactive window-wide pointer, headpat stroke detector, & drag physics state.
	hovered        bool
	dragging       bool
	mascDragging   bool
	dragGrabDXDp   float32
	dragGrabDYDp   float32
	dragPrevX      float32
	dragPrevY      float32
	dragPrevCustom bool
	dragVelX       float32 // dp/sec
	dragVelY       float32
	dragLastPosX   float32
	dragLastPosY   float32
	dragReleaseVel Vec2
	dragGlideRem   float32
	cancelGlide    bool
	cancelFromX    float32
	cancelFromY    float32
	cancelToX      float32
	cancelToY      float32
	cancelElapsed  float32

	hasWindowPtr bool
	windowPtrDp  f32.Point

	// Headpat stroke detector (stroking back-and-forth across the hood).
	patLastX      float32
	patHasLast    bool
	patLastDir    int
	patReversals  int
	patTravelDp   float32
	patLastMoveAt time.Time
	headpatUntil  time.Time

	customPosX    float32
	customPosY    float32
	hasCustomPos  bool
	clickCount    int
	clickReaction int
	pokeVariant   int
	lastClickAt   time.Time
	trafficWind   float32 // [0..1] smoothed local throughput modulation

	// Feature mode toggles: server-select globe, server-search loupe, privacy hood-hide, seated on pouf.
	serverSelectActive bool
	serverSearchActive bool
	privacyMode        bool
	seatedOnPouf       bool
	manualSeat         bool // Stay on the cushion during gestures until the user gets up.
	globeAlpha         float32
	globeOrbit         float32

	// Workspace bounds, panel ledge anchors, and avoid rects (in dp).
	safeBounds    RectDp
	homeBounds    RectDp
	poufOffsetDp  float32
	hasWorkspace  bool
	panelAnchors  []RectDp
	avoidRects    []RectDp
	resolvedPosX  float32
	resolvedPosY  float32
	resolvedFaceL bool
	prevWorldPosX float32
	prevWorldPosY float32
	hasPrevWorld  bool
	bodyVelDp     Vec2
	bodyAccelDp   Vec2

	// Autonomous walk & action scheduler (non-repeating actions + live moving/vanishing panel tracking!).
	walkStage      walkStage
	walkAction     walkActionKind
	lastWalkAction walkActionKind
	hasLastWalk    bool
	lastAutoAction autoActionKind
	hasLastAuto    bool
	walkElapsed    float32
	walkOriginX    float32
	walkOriginY    float32
	walkTargetX    float32
	walkTargetY    float32
	walkCurrX      float32
	walkCurrY      float32
	walkFaceLeft   bool
	walkPanelIdx   int
	walkPanelRect  RectDp
	walkPanelFracX float32
	walkPanelFracY float32
	walkPanelLeft  bool
	walkHasPanel   bool
	ikAnchorWeight float32
	lastIKHandLW       float32
	lastIKHandRW       float32
	nextWalkAt         time.Time
	sleepReturnActive  bool
	sleepReturnElapsed float32
	sleepReturnFromX   float32
	sleepReturnFromY   float32
	sleepReturnToX     float32
	sleepReturnToY     float32

	// Debug override behavior (plays at 1x speed for QA/video capture).
	debugHoldBehavior bool

	// Dedicated isolated Settings preview controller (never distorted by Overview workspace coords!).
	previewCtrl *ShorohController

	// Cached render state for exact live alpha hit-testing & DrawRig.
	renderState RenderState

	rngState uint64
}

// NewShorohController creates a controller backed by the shared compiled rig and DefaultConfig().
func NewShorohController() *ShorohController {
	return NewShorohControllerWithConfig(DefaultConfig())
}

// NewShorohControllerWithConfig creates a controller with custom preferences.
func NewShorohControllerWithConfig(cfg Config) *ShorohController {
	return NewControllerWithRig(DefaultRig(), cfg)
}

// NewControllerWithRig creates a controller using a specific CompiledRig (useful for tests).
func NewControllerWithRig(rig *CompiledRig, cfg Config) *ShorohController {
	if rig == nil {
		rig = DefaultRig()
	}
	cfg = sanitizeConfig(cfg)
	nBones := len(rig.Spec.Bones)
	c := &ShorohController{
		rig:           rig,
		cfg:           cfg,
		state:         StateIdle,
		hasProfile:    true,
		currBehavior:  BehaviorIdle,
		prevBehavior:  BehaviorIdle,
		blendDuration: defaultBlendSec,
		blendElapsed:  defaultBlendSec,
		blendFromPose: NewSkeletonPose(nBones),
		targetPose:    NewSkeletonPose(nBones),
		currPose:      NewSkeletonPose(nBones),
		worldMats:     make([]Mat2D, nBones),
		gaze:          NewGazeState(0x4D4153434F545F31),
		physics:       NewPhysicsWorld(rig),
		resolvedFaceL: cfg.FaceLeft,
		walkPanelIdx:  -1,
		rngState:      0x53484F524F485F32,
	}
	c.evaluateInitialPoseLocked()
	return c
}

func (c *ShorohController) evaluateInitialPoseLocked() {
	mirror := ShouldMirrorX(c.rig, c.resolvedFaceL)
	EvaluateClip(c.rig, ClipEvalParams{
		Behavior:      BehaviorIdle,
		ReducedMotion: c.cfg.ReducedMotion,
	}, &c.currPose)
	c.blendFromPose.CopyFrom(&c.currPose)
	c.targetPose.CopyFrom(&c.currPose)
	c.worldMats = SolveFK(c.rig, &c.currPose, mirror, c.worldMats)
	colL, colR := c.collarAnchorsLocked()
	facingSign := float32(1)
	if mirror {
		facingSign = -1
	}
	c.physics.ScarfL.ResetAt(colL, facingSign)
	c.physics.ScarfR.ResetAt(colR, facingSign)
	c.syncRenderStateLocked(false)
}

func sanitizeConfig(cfg Config) Config {
	if cfg.DefaultSizeDp <= 0 {
		cfg.DefaultSizeDp = float32(theme.OverviewShorohSize)
	}
	if cfg.IdleYawnTimeout <= 0 {
		cfg.IdleYawnTimeout = 25 * time.Second
	}
	if cfg.IdleSleepTimeout <= cfg.IdleYawnTimeout {
		cfg.IdleSleepTimeout = cfg.IdleYawnTimeout + 30*time.Second
	}
	cfg.AutonomousFreq = normalizeFreq(cfg.AutonomousFreq)
	return cfg
}

func normalizeFreq(freq string) string {
	switch strings.ToLower(strings.TrimSpace(freq)) {
	case FreqNever:
		return FreqNever
	case FreqRarely:
		return FreqRarely
	case FreqOften:
		return FreqOften
	default:
		return FreqSometimes
	}
}

func (c *ShorohController) nextRandFloat() float32 {
	x := c.rngState
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	c.rngState = x
	return float32((x*2685821657736338717)>>40) / float32(1<<24)
}

func (c *ShorohController) motionSuppressedLocked() bool {
	return c.cfg.ReducedMotion || c.powerSave
}

func (c *ShorohController) ensureClockLocked(now time.Time) time.Time {
	if now.IsZero() {
		if !c.lastStepTime.IsZero() {
			now = c.lastStepTime
		} else {
			now = time.Unix(1_700_000_000, 0)
		}
	}
	if !c.initialized {
		c.initialized = true
		c.startTime = now
		c.lastStepTime = now
		c.lastActiveAt = now
		c.lastUserInputAt = now
		c.stateSince = now
		c.scheduleNextWalkLocked(now)
	}
	return now
}

// scheduleNextWalkLocked schedules the next autonomous action at human-friendly intervals:
//   - Often ("Часто"):     10..18s
//   - Sometimes ("Иногда"): 30..45s
//   - Rarely ("Редко"):    75..100s
//   - Never ("Никогда"):   disabled
func (c *ShorohController) scheduleNextWalkLocked(now time.Time) {
	if now.IsZero() {
		return
	}
	var minSec, maxSec float32
	switch normalizeFreq(c.cfg.AutonomousFreq) {
	case FreqNever:
		c.nextWalkAt = time.Time{}
		return
	case FreqOften:
		minSec, maxSec = 10.0, 18.0
	case FreqRarely:
		minSec, maxSec = 75.0, 100.0
	default: // FreqSometimes
		minSec, maxSec = 30.0, 45.0
	}
	delaySec := minSec + c.nextRandFloat()*(maxSec-minSec)
	c.nextWalkAt = now.Add(time.Duration(delaySec*1000) * time.Millisecond)
}

func (c *ShorohController) setBehaviorLocked(next BehaviorID, blendSec float32) {
	if next == c.currBehavior {
		return
	}
	c.prevBehavior = c.currBehavior
	c.currBehavior = next
	c.behaviorElapsed = 0
	if next.IsSeatedOnPouf() {
		c.seatedOnPouf = c.isInHeaderLocked()
	} else if c.manualSeat {
		c.seatedOnPouf = true
	} else if next != BehaviorHeadpat && next != BehaviorPoke && next != BehaviorHideHood && next != BehaviorYawn && next != BehaviorProfileTurn {
		c.seatedOnPouf = false
	}
	if c.motionSuppressedLocked() || blendSec <= 0.001 {
		c.blendFromPose.CopyFrom(&c.currPose)
		c.blendDuration = 0.001
		c.blendElapsed = 0.001
		return
	}
	c.blendFromPose.CopyFrom(&c.currPose)
	c.blendDuration = clampf(blendSec, 0.16, 0.36)
	c.blendElapsed = 0
}

func (c *ShorohController) startTransientLocked(b BehaviorID, durSec float32, blendSec float32, next BehaviorID, hasNext bool) {
	c.debugHoldBehavior = false
	c.behaviorElapsed = 0
	c.timedDuration = durSec
	c.timedNext = next
	c.hasTimedNext = hasNext
	c.setBehaviorLocked(b, blendSec)
}

func (c *ShorohController) clearTransientLocked() {
	c.timedDuration = 0
	c.hasTimedNext = false
}

func (c *ShorohController) abortWalkLocked() {
	c.walkStage = walkNone
	c.walkHasPanel = false
	c.walkPanelIdx = -1
	c.sleepReturnActive = false
}

func (c *ShorohController) staticBehaviorLocked() BehaviorID {
	if c.privacyMode {
		return BehaviorHideHood
	}
	if c.serverSearchActive {
		return BehaviorServerSearch
	}
	if c.serverSelectActive {
		return BehaviorGlobe
	}
	if c.manualSeat {
		return BehaviorPoufSit
	}
	switch c.state {
	case StateConnecting:
		return BehaviorConnecting
	case StateConnected:
		return BehaviorIdle
	case StateDisconnecting:
		return BehaviorBrake
	case StateFailed:
		return BehaviorError
	default:
		if !c.hasProfile {
			return BehaviorNoProfile
		}
		return BehaviorIdle
	}
}

// --- Public Configuration & Lifecycle APIs ---

func (c *ShorohController) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *ShorohController) SetConfig(cfg Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg = sanitizeConfig(cfg)
	wasSuppressed := c.motionSuppressedLocked()
	prevFreq := c.cfg.AutonomousFreq
	c.cfg = cfg
	if !cfg.RoamOutsideHeader {
		c.abortWalkLocked()
		c.hasCustomPos = false
		c.customPosX = 0
		c.customPosY = 0
	}
	if c.motionSuppressedLocked() {
		c.clearTransientLocked()
		c.abortWalkLocked()
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
	} else if c.initialized && (wasSuppressed || prevFreq != cfg.AutonomousFreq) {
		c.lastActiveAt = c.lastStepTime
		c.scheduleNextWalkLocked(c.lastStepTime)
	}
}

func (c *ShorohController) SetEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasEnabled := c.cfg.Enabled
	c.cfg.Enabled = enabled
	if !enabled {
		c.abortWalkLocked()
		c.dragging = false
		c.mascDragging = false
		c.hovered = false
		return
	}
	if !wasEnabled && c.initialized && !c.motionSuppressedLocked() {
		c.lastActiveAt = c.lastStepTime
		c.introPlayed = true
		c.startTransientLocked(BehaviorIntro, 2.20, 0.22, BehaviorIdle, false)
	}
}

func (c *ShorohController) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Enabled
}

func (c *ShorohController) SetBackground(inBackground bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inBackground == inBackground {
		return
	}
	c.inBackground = inBackground
	if inBackground {
		c.hovered = false
		c.hasWindowPtr = false
		c.patHasLast = false
		c.gaze.ReleaseUserTarget()
	} else if c.initialized {
		c.lastStepTime = time.Time{}
	}
}

func (c *ShorohController) InBackground() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inBackground
}

func (c *ShorohController) SetPowerSave(powerSave bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.powerSave == powerSave {
		return
	}
	wasSuppressed := c.motionSuppressedLocked()
	c.powerSave = powerSave
	if c.motionSuppressedLocked() {
		c.clearTransientLocked()
		c.abortWalkLocked()
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
	} else if wasSuppressed && c.initialized {
		c.lastActiveAt = c.lastStepTime
		c.scheduleNextWalkLocked(c.lastStepTime)
	}
}

func (c *ShorohController) PowerSave() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.powerSave
}

func (c *ShorohController) SetReducedMotion(reduced bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.ReducedMotion == reduced {
		return
	}
	wasSuppressed := c.motionSuppressedLocked()
	c.cfg.ReducedMotion = reduced
	if c.motionSuppressedLocked() {
		c.clearTransientLocked()
		c.abortWalkLocked()
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
	} else if wasSuppressed && c.initialized {
		c.lastActiveAt = c.lastStepTime
		c.scheduleNextWalkLocked(c.lastStepTime)
	}
}

func (c *ShorohController) ReducedMotion() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.ReducedMotion
}

func (c *ShorohController) SetInteractive(interactive bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.Interactive = interactive
	if !interactive {
		c.hovered = false
		c.dragging = false
		c.mascDragging = false
		c.hasWindowPtr = false
		c.patHasLast = false
		c.gaze.ReleaseUserTarget()
	}
}

func (c *ShorohController) Interactive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Interactive
}

func (c *ShorohController) SetFaceLeft(faceLeft bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.FaceLeft = faceLeft
	if c.walkStage == walkNone {
		c.resolvedFaceL = faceLeft
	}
}

func (c *ShorohController) FaceLeft() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.walkStage != walkNone {
		return c.walkFaceLeft
	}
	return c.cfg.FaceLeft
}

func (c *ShorohController) SetRoamOutsideHeader(roam bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.RoamOutsideHeader = roam
	if !roam {
		c.abortWalkLocked()
		c.mascDragging = false
		c.dragging = false
		c.hasCustomPos = false
		c.customPosX = 0
		c.customPosY = 0
	} else if c.initialized {
		c.scheduleNextWalkLocked(c.lastStepTime)
	}
}

func (c *ShorohController) RoamOutsideHeader() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.RoamOutsideHeader
}

func (c *ShorohController) SetAutonomousFreq(freq string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	norm := normalizeFreq(freq)
	if c.cfg.AutonomousFreq == norm {
		return
	}
	c.cfg.AutonomousFreq = norm
	if norm == FreqNever {
		c.abortWalkLocked()
		c.nextWalkAt = time.Time{}
	} else if c.initialized {
		c.lastActiveAt = c.lastStepTime
		c.lastUserInputAt = c.lastStepTime
		c.scheduleNextWalkLocked(c.lastStepTime)
	}
}

func (c *ShorohController) AutonomousFreq() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return normalizeFreq(c.cfg.AutonomousFreq)
}

func (c *ShorohController) ApplySettings(
	enabled, roamOutsideHeader, cursorReaction, reducedMotion bool,
	autonomousFreq string,
	posX, posY float32,
	hasCustomPos bool,
) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasSuppressed := c.motionSuppressedLocked()
	wasEnabled := c.cfg.Enabled
	prevFreq := c.cfg.AutonomousFreq
	normFreq := normalizeFreq(autonomousFreq)

	c.cfg.Enabled = enabled
	c.cfg.RoamOutsideHeader = roamOutsideHeader
	c.cfg.Interactive = cursorReaction
	c.cfg.ReducedMotion = reducedMotion
	c.cfg.AutonomousFreq = normFreq
	if !cursorReaction {
		c.hovered = false
		c.dragging = false
		c.mascDragging = false
		c.hasWindowPtr = false
		c.patHasLast = false
		c.gaze.ReleaseUserTarget()
	}
	if !roamOutsideHeader || normFreq == FreqNever {
		c.abortWalkLocked()
	}
	if roamOutsideHeader && hasCustomPos {
		if !c.mascDragging {
			if c.hasWorkspace {
				sz := c.defaultSizeDpLocked()
				posX, posY = c.safeBounds.ClampBox(posX, posY, sz, sz)
			}
			c.customPosX = posX
			c.customPosY = posY
			c.hasCustomPos = true
		}
	} else if !c.mascDragging {
		c.customPosX = 0
		c.customPosY = 0
		c.hasCustomPos = false
	}
	if c.motionSuppressedLocked() {
		c.clearTransientLocked()
		c.abortWalkLocked()
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
	} else if c.initialized {
		if normFreq == FreqNever {
			c.nextWalkAt = time.Time{}
		} else if prevFreq != normFreq || wasSuppressed || c.nextWalkAt.IsZero() {
			// Always reschedule immediately when switching frequency (e.g. Never/Sometimes -> Often)!
			c.scheduleNextWalkLocked(c.lastStepTime)
		}
		if wasSuppressed || prevFreq != normFreq {
			c.lastActiveAt = c.lastStepTime
			c.lastUserInputAt = c.lastStepTime
		}
		if !wasSuppressed && !wasEnabled && enabled {
			c.lastActiveAt = c.lastStepTime
			c.lastUserInputAt = c.lastStepTime
			c.introPlayed = true
			c.startTransientLocked(BehaviorIntro, 2.20, 0.22, BehaviorIdle, false)
		}
	}
}

// --- Workspace, Panel Edge Anchors, Avoid Zones, and Home Pouf ---

func (c *ShorohController) SetWorkspaceBounds(safe, home RectDp) {
	c.setWorkspaceBounds(safe, home, 0)
}

func (c *ShorohController) setWorkspaceBounds(safe, home RectDp, poufOffsetDp float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.poufOffsetDp = poufOffsetDp
	if safe.Empty() && home.Empty() {
		c.hasWorkspace = false
		c.safeBounds = RectDp{}
		c.homeBounds = RectDp{}
		c.abortWalkLocked()
		return
	}
	if safe.Empty() {
		safe = home
	}
	if home.Empty() {
		sz := c.defaultSizeDpLocked()
		hx := maxf(safe.MinX, safe.MaxX-sz-12)
		hy := safe.MinY + 12
		home = RectDp{MinX: hx, MinY: hy, MaxX: hx + sz, MaxY: hy + sz}
	}
	c.safeBounds = safe
	c.homeBounds = home
	c.hasWorkspace = true
	if !c.homeBounds.Empty() && c.homeBounds.Width() > 0 {
		c.cfg.DefaultSizeDp = minf(c.homeBounds.Width(), c.homeBounds.Height())
	}
	if c.hasCustomPos {
		sz := c.defaultSizeDpLocked()
		c.customPosX, c.customPosY = c.safeBounds.ClampBox(c.customPosX, c.customPosY, sz, sz)
	}
}

func (c *ShorohController) SetWorkspaceBoundsPx(safePx, homePx image.Rectangle, pxPerDp float32) {
	c.SetWorkspaceBounds(RectDpFromPx(safePx, pxPerDp), RectDpFromPx(homePx, pxPerDp))
}

// SetHeaderBoundsPx leaves space beside the standing mascot for the cushion.
func (c *ShorohController) SetHeaderBoundsPx(safePx, standingPx, poufPx image.Rectangle, pxPerDp float32) {
	standing := RectDpFromPx(standingPx, pxPerDp)
	c.setWorkspaceBounds(RectDpFromPx(safePx, pxPerDp), standing, RectDpFromPx(poufPx, pxPerDp).MinX-standing.MinX)
}

func (c *ShorohController) SetPanelAnchors(panels []RectDp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.panelAnchors = c.panelAnchors[:0]
	for _, p := range panels {
		if !p.Empty() {
			c.panelAnchors = append(c.panelAnchors, p)
		}
	}
}

func (c *ShorohController) SetPanelAnchorsPx(panelsPx []image.Rectangle, pxPerDp float32) {
	out := make([]RectDp, 0, len(panelsPx))
	for _, r := range panelsPx {
		if !r.Empty() {
			out = append(out, RectDpFromPx(r, pxPerDp))
		}
	}
	c.SetPanelAnchors(out)
}

func (c *ShorohController) SetAvoidRects(avoid []RectDp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.avoidRects = c.avoidRects[:0]
	for _, a := range avoid {
		if !a.Empty() {
			c.avoidRects = append(c.avoidRects, a)
		}
	}
}

func (c *ShorohController) SetAvoidRectsPx(avoidPx []image.Rectangle, pxPerDp float32) {
	out := make([]RectDp, 0, len(avoidPx))
	for _, r := range avoidPx {
		if !r.Empty() {
			out = append(out, RectDpFromPx(r, pxPerDp))
		}
	}
	c.SetAvoidRects(out)
}

func (c *ShorohController) defaultSizeDpLocked() float32 {
	if !c.homeBounds.Empty() {
		return minf(c.homeBounds.Width(), c.homeBounds.Height())
	}
	if c.cfg.DefaultSizeDp > 0 {
		return c.cfg.DefaultSizeDp
	}
	return float32(theme.OverviewShorohSize)
}

func (c *ShorohController) hasSafeRoomLocked(sizeDp float32) bool {
	if !c.hasWorkspace || c.safeBounds.Empty() {
		return false
	}
	if c.safeBounds.Width() < sizeDp || c.safeBounds.Height() < sizeDp {
		return false
	}
	if c.safeBounds.Width() < sizeDp+36 && c.safeBounds.Height() < sizeDp+36 {
		return false
	}
	return true
}

func (c *ShorohController) overlapsAvoidLocked(box RectDp) bool {
	for _, av := range c.avoidRects {
		if box.Intersects(av) {
			return true
		}
	}
	return false
}

// clampAndAvoidLocked is used ONLY for autonomous roaming destination picking so she doesn't
// spontaneously park over interactive controls. User drag clamps ONLY to safeBounds!
func (c *ShorohController) clampAndAvoidLocked(x, y, sizeDp float32) (float32, float32, bool) {
	if !c.hasWorkspace || c.safeBounds.Empty() {
		return x, y, true
	}
	if c.safeBounds.Width() < sizeDp || c.safeBounds.Height() < sizeDp {
		hx, hy := c.safeBounds.ClampBox(c.homeBounds.MinX, c.homeBounds.MinY, sizeDp, sizeDp)
		return hx, hy, false
	}
	cx, cy := c.safeBounds.ClampBox(x, y, sizeDp, sizeDp)
	cand := RectDp{MinX: cx, MinY: cy, MaxX: cx + sizeDp, MaxY: cy + sizeDp}
	if !c.overlapsAvoidLocked(cand) {
		return cx, cy, true
	}

	for _, av := range c.avoidRects {
		if !cand.Intersects(av) {
			continue
		}
		nudges := [][2]float32{
			{av.MaxX + 4, cy},
			{av.MinX - sizeDp - 4, cy},
			{cx, av.MinY - sizeDp - 4},
			{cx, av.MaxY + 4},
		}
		bestDist := float32(math.MaxFloat32)
		bestX, bestY := cx, cy
		found := false
		for _, nd := range nudges {
			nx, ny := c.safeBounds.ClampBox(nd[0], nd[1], sizeDp, sizeDp)
			nb := RectDp{MinX: nx, MinY: ny, MaxX: nx + sizeDp, MaxY: ny + sizeDp}
			if !c.overlapsAvoidLocked(nb) {
				d2 := (nx-cx)*(nx-cx) + (ny-cy)*(ny-cy)
				if d2 < bestDist {
					bestDist = d2
					bestX, bestY = nx, ny
					found = true
				}
			}
		}
		if found {
			return bestX, bestY, true
		}
	}

	hx, hy := c.safeBounds.ClampBox(c.homeBounds.MinX, c.homeBounds.MinY, sizeDp, sizeDp)
	return hx, hy, false
}

func (c *ShorohController) resolvePositionLocked(sizeDp float32) (posX, posY float32, hasOverlay bool) {
	if c.cancelGlide {
		u := smoothstep(clampf(c.cancelElapsed/0.38, 0, 1))
		gx := lerpf(c.cancelFromX, c.cancelToX, u)
		gy := lerpf(c.cancelFromY, c.cancelToY, u)
		if c.hasWorkspace {
			gx, gy = c.safeBounds.ClampBox(gx, gy, sizeDp, sizeDp)
		}
		return gx, gy, true
	}
	if c.sleepReturnActive {
		u := smoothstep(clampf(c.sleepReturnElapsed/walkReturnSec, 0, 1))
		gx := lerpf(c.sleepReturnFromX, c.sleepReturnToX, u)
		gy := lerpf(c.sleepReturnFromY, c.sleepReturnToY, u)
		if c.hasWorkspace {
			gx, gy = c.safeBounds.ClampBox(gx, gy, sizeDp, sizeDp)
		}
		return gx, gy, true
	}
	if !c.hasWorkspace {
		if c.cfg.RoamOutsideHeader && c.hasCustomPos {
			return c.customPosX, c.customPosY, true
		}
		return 0, 0, false
	}
	weight := c.currPose.SeatWeight
	if c.manualSeat || (c.isInHeaderLocked() && c.currPose.CurledSleepAlpha >= 0.5) {
		weight = 1
	} else if c.motionSuppressedLocked() {
		weight = 0
	}
	hx, hy := c.safeBounds.ClampBox(c.homeBounds.MinX+c.poufOffsetDp*weight, c.homeBounds.MinY, sizeDp, sizeDp)
	if c.manualSeat || !c.cfg.RoamOutsideHeader {
		return hx, hy, true
	}
	// User-dragged custom position is free ANYWHERE inside safeBounds (never blocked by avoidRects!).
	if c.hasCustomPos {
		cx, cy := c.safeBounds.ClampBox(c.customPosX, c.customPosY, sizeDp, sizeDp)
		return cx, cy, true
	}
	if c.walkStage != walkNone {
		if !c.hasSafeRoomLocked(sizeDp) {
			return hx, hy, true
		}
		rx, ry := c.safeBounds.ClampBox(c.walkCurrX, c.walkCurrY, sizeDp, sizeDp)
		return rx, ry, true
	}
	return hx, hy, true
}

// PoufBoxPx returns the home-corner pouf clickable rectangle inside homeBoxPx.
func (c *ShorohController) PoufBoxPx(size unit.Dp, pxPerDp float32, homeBoxPx image.Rectangle) image.Rectangle {
	if homeBoxPx.Empty() {
		return image.Rectangle{}
	}
	px := max(1, min(homeBoxPx.Dx(), homeBoxPx.Dy()))
	c.mu.Lock()
	part, transform := poufSprite(c.rig, px, c.physics.PoufSquish.RenderVal)
	c.mu.Unlock()
	if part != nil {
		x, y := transform.Apply(float32(part.Width), float32(part.Height))
		return image.Rect(int(transform.Tx), int(transform.Ty), int(math.Ceil(float64(x))), int(math.Ceil(float64(y)))).Add(homeBoxPx.Min).Intersect(homeBoxPx)
	}
	return image.Rect(px*15/100, px*66/100, px*69/100, px*95/100).Add(homeBoxPx.Min)
}

// HitTestPoufPx reports whether the pointer is over a visible cushion pixel.
func (c *ShorohController) HitTestPoufPx(ptPx image.Point, size unit.Dp, pxPerDp float32, homeBoxPx image.Rectangle) bool {
	if !ptPx.In(homeBoxPx) {
		return false
	}
	c.mu.Lock()
	enabled := c.cfg.Enabled
	part, transform := poufSprite(c.rig, min(homeBoxPx.Dx(), homeBoxPx.Dy()), c.physics.PoufSquish.RenderVal)
	c.mu.Unlock()
	if !enabled {
		return false
	}
	if part != nil {
		pt := ptPx.Sub(homeBoxPx.Min)
		x := (float32(pt.X) + 0.5 - transform.Tx) / transform.A
		y := (float32(pt.Y) + 0.5 - transform.Ty) / transform.D
		return part.AlphaAt(int(x), int(y)) >= HitAlphaThreshold
	}
	r := c.PoufBoxPx(size, pxPerDp, homeBoxPx)
	if r.Empty() || !ptPx.In(r) {
		return false
	}
	// Tight ellipse check matching rendered pouf silhouette.
	cx := float64(r.Min.X+r.Max.X) * 0.5
	cy := float64(r.Min.Y+r.Max.Y) * 0.5
	rx := math.Max(1, float64(r.Dx())*0.5)
	ry := math.Max(1, float64(r.Dy())*0.5)
	dx := (float64(ptPx.X) - cx) / rx
	dy := (float64(ptPx.Y) - cy) / ry
	return dx*dx+dy*dy <= 1.05
}

// DrawPoufPx renders the cozy home-corner pouf inside homeBoxPx (call before drawing mascot overlay!).
// Skips drawing when pose_curled_sleep is rendered 1:1 on the home pouf so exactly ONE pouf is visible.
func (c *ShorohController) DrawPoufPx(ops *op.Ops, homeBoxPx image.Rectangle, lightTheme bool) {
	if ops == nil || homeBoxPx.Empty() {
		return
	}
	c.mu.Lock()
	enabled := c.cfg.Enabled
	rig := c.rig
	squish := c.physics.PoufSquish.RenderVal
	hideStandalone := c.isInHeaderLocked() && c.currPose.CurledSleepAlpha >= 0.5 && hasCurledSleepSprite(c.rig)
	c.mu.Unlock()
	if !enabled || hideStandalone {
		return
	}
	px := max(1, min(homeBoxPx.Dx(), homeBoxPx.Dy()))
	st := op.Offset(homeBoxPx.Min).Push(ops)
	cl := clip.Rect(image.Rect(0, 0, px, px)).Push(ops)
	DrawPouf(ops, rig, px, lightTheme, squish)
	cl.Pop()
	st.Pop()
}

// A nearby custom position is still a different spot from the cushion.
func (c *ShorohController) isInHeaderLocked() bool {
	return !c.mascDragging && c.walkStage == walkNone && !c.sleepReturnActive && (c.manualSeat || !c.hasCustomPos)
}

// OnPoufClick toggles a persistent seat on the single cushion in the header.
func (c *ShorohController) OnPoufClick(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled || c.mascDragging || c.dragging {
		return false
	}
	now = c.ensureClockLocked(now)
	c.lastActiveAt = now
	c.lastUserInputAt = now
	c.debugHoldBehavior = false
	c.clearTransientLocked()
	c.scheduleNextWalkLocked(now)
	if c.manualSeat || (c.isInHeaderLocked() && (c.currBehavior == BehaviorPoufSit || c.currBehavior == BehaviorWarmMug)) {
		c.setManualSeatLocked(false)
		c.seatedOnPouf = false
		if c.motionSuppressedLocked() {
			c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
		} else {
			c.startTransientLocked(BehaviorPoufRise, 0.78, 0.24, BehaviorIdle, false)
		}
		return true
	}

	// Start at the actual position, including a walk or a user-dragged spot.
	c.setManualSeatLocked(true)
	c.seatedOnPouf = true
	c.setBehaviorLocked(BehaviorPoufSit, 0.36)
	return true
}

// Sitting temporarily overrides a saved position. Standing restores it
// without writing a different position to the user's preferences.
func (c *ShorohController) setManualSeatLocked(seat bool) {
	sz := c.defaultSizeDpLocked()
	x, y, _ := c.resolvePositionLocked(sz)
	c.abortWalkLocked()
	c.dragGlideRem = 0
	c.cancelGlide = false
	c.manualSeat = seat
	tx, ty, _ := c.resolvePositionLocked(sz)
	c.glideLocked(x, y, tx, ty)
}

func (c *ShorohController) ResolveBoxDp(sizeDp float32) RectDp {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sizeDp <= 0 {
		sizeDp = c.defaultSizeDpLocked()
	}
	px, py, ok := c.resolvePositionLocked(sizeDp)
	if !ok {
		return RectDp{MinX: 0, MinY: 0, MaxX: sizeDp, MaxY: sizeDp}
	}
	return RectDp{MinX: px, MinY: py, MaxX: px + sizeDp, MaxY: py + sizeDp}
}

func (c *ShorohController) ResolveBoxPx(size unit.Dp, pxPerDp float32, fallbackBoxPx image.Rectangle) image.Rectangle {
	if pxPerDp <= 0 {
		pxPerDp = 1.0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sizeDp := float32(size)
	if sizeDp <= 0 {
		if !fallbackBoxPx.Empty() {
			sizeDp = float32(min(fallbackBoxPx.Dx(), fallbackBoxPx.Dy())) / pxPerDp
		} else {
			sizeDp = c.defaultSizeDpLocked()
		}
	}
	posX, posY, ok := c.resolvePositionLocked(sizeDp)
	if !ok {
		if !fallbackBoxPx.Empty() {
			return fallbackBoxPx
		}
		szPx := int(math.Round(float64(sizeDp * pxPerDp)))
		return image.Rect(0, 0, szPx, szPx)
	}
	return RectDp{MinX: posX, MinY: posY, MaxX: posX + sizeDp, MaxY: posY + sizeDp}.ToPx(pxPerDp)
}

func (c *ShorohController) InteractiveBoxPx(size unit.Dp, pxPerDp float32, fallbackBoxPx image.Rectangle) image.Rectangle {
	box := c.ResolveBoxPx(size, pxPerDp, fallbackBoxPx)
	if box.Empty() {
		return image.Rectangle{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled {
		return image.Rectangle{}
	}
	px := max(1, min(box.Dx(), box.Dy()))
	tight := ComputeTightInteractiveBoundsPx(&c.renderState, px)
	if tight.Empty() {
		return image.Rectangle{}
	}
	return tight.Add(box.Min).Intersect(box)
}

func (c *ShorohController) HitTest(ptDp f32.Point, sizeDp float32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled {
		return false
	}
	if sizeDp <= 0 {
		sizeDp = c.defaultSizeDpLocked()
	}
	posX, posY, ok := c.resolvePositionLocked(sizeDp)
	if !ok {
		posX, posY = 0, 0
	}
	if ptDp.X < posX || ptDp.Y < posY || ptDp.X > posX+sizeDp || ptDp.Y > posY+sizeDp || sizeDp <= 0 {
		return false
	}
	const evalRes = 256
	lx := (ptDp.X - posX) / sizeDp * evalRes
	ly := (ptDp.Y - posY) / sizeDp * evalRes
	return HitTestRenderState(&c.renderState, evalRes, lx, ly)
}

func (c *ShorohController) HitTestPx(ptPx image.Point, size unit.Dp, pxPerDp float32, fallbackBoxPx image.Rectangle) bool {
	box := c.ResolveBoxPx(size, pxPerDp, fallbackBoxPx)
	if box.Empty() || !ptPx.In(box) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled {
		return false
	}
	px := max(1, min(box.Dx(), box.Dy()))
	return HitTestRenderState(&c.renderState, px, float32(ptPx.X-box.Min.X), float32(ptPx.Y-box.Min.Y))
}

// --- Position, Free Drag Anywhere, & Cancel-Restore ---

func (c *ShorohController) SetPosition(posXDp, posYDp float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.RoamOutsideHeader {
		return
	}
	c.abortWalkLocked()
	c.manualSeat = false
	c.seatedOnPouf = false
	c.cancelGlide = false
	if c.hasWorkspace {
		sz := c.defaultSizeDpLocked()
		posXDp, posYDp = c.safeBounds.ClampBox(posXDp, posYDp, sz, sz)
	}
	c.customPosX = posXDp
	c.customPosY = posYDp
	c.hasCustomPos = true
}

func (c *ShorohController) Position() (posXDp, posYDp float32, hasCustom bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.RoamOutsideHeader || !c.hasCustomPos {
		return 0, 0, false
	}
	return c.customPosX, c.customPosY, true
}

func (c *ShorohController) ResetPosition(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	sz := c.defaultSizeDpLocked()
	fromX, fromY, _ := c.resolvePositionLocked(sz)
	c.abortWalkLocked()
	c.customPosX, c.customPosY, c.hasCustomPos = 0, 0, false
	c.dragging, c.mascDragging = false, false
	c.dragGlideRem = 0
	c.cancelGlide = false
	c.manualSeat, c.seatedOnPouf = false, false
	c.lastActiveAt = now
	c.lastUserInputAt = now
	c.scheduleNextWalkLocked(now)
	hx, hy, _ := c.resolvePositionLocked(sz)
	c.glideLocked(fromX, fromY, hx, hy)
	if !c.motionSuppressedLocked() {
		c.startTransientLocked(BehaviorHappy, 1.35, 0.24, BehaviorIdle, false)
	}
}

func (c *ShorohController) glideLocked(x, y, tx, ty float32) {
	if c.hasWorkspace && !c.motionSuppressedLocked() && math.Hypot(float64(tx-x), float64(ty-y)) > 4 {
		c.cancelGlide = true
		c.cancelFromX, c.cancelFromY = x, y
		c.cancelToX, c.cancelToY = tx, ty
		c.cancelElapsed = 0
	}
}

// BeginDrag allows grabbing the mascot ANYWHERE inside safeBounds (including lifting her smoothly off the pouf!).
func (c *ShorohController) BeginDrag(pointerDp f32.Point, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled || !c.cfg.Interactive || !c.cfg.RoamOutsideHeader {
		return false
	}
	now = c.ensureClockLocked(now)
	sz := c.defaultSizeDpLocked()
	curX, curY, ok := c.resolvePositionLocked(sz)
	if !ok {
		curX, curY = pointerDp.X-sz*0.5, pointerDp.Y-sz*0.28
	}
	wasSeated := c.seatedOnPouf || c.currBehavior.IsSeatedOnPouf()
	c.dragPrevX = c.customPosX
	c.dragPrevY = c.customPosY
	c.dragPrevCustom = c.hasCustomPos
	c.dragGrabDXDp = pointerDp.X - curX
	c.dragGrabDYDp = pointerDp.Y - curY
	c.dragLastPosX = curX
	c.dragLastPosY = curY
	c.dragVelX = 0
	c.dragVelY = 0
	c.dragGlideRem = 0
	c.cancelGlide = false
	c.abortWalkLocked()
	c.clearTransientLocked()
	c.debugHoldBehavior = false
	c.seatedOnPouf = false
	c.manualSeat = false
	c.mascDragging = true
	c.dragging = true
	c.customPosX = curX
	c.customPosY = curY
	c.hasCustomPos = true
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if !c.motionSuppressedLocked() {
		// Smooth animated lift-off when grabbing her off the pouf (slightly longer blend ~280ms so it never snaps!).
		blend := float32(0.18)
		if wasSeated {
			blend = 0.28
			c.physics.PoufSquish.Velocity -= 2.4 // pouf rebounds softly as she lifts off!
		}
		c.setBehaviorLocked(BehaviorDrag, blend)
	}
	return true
}

// UpdateDrag moves the mascot freely ANYWHERE inside safeBounds (NEVER blocked by avoidRects / hero buttons!).
func (c *ShorohController) UpdateDrag(pointerDp f32.Point, now time.Time) (posXDp, posYDp float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.mascDragging {
		return c.customPosX, c.customPosY
	}
	now = c.ensureClockLocked(now)
	sz := c.defaultSizeDpLocked()
	nx := pointerDp.X - c.dragGrabDXDp
	ny := pointerDp.Y - c.dragGrabDYDp
	if c.hasWorkspace {
		nx, ny = c.safeBounds.ClampBox(nx, ny, sz, sz)
	}
	dt := float32(now.Sub(c.lastStepTime).Seconds())
	if dt < 0.008 {
		dt = 0.016
	}
	vx := clampf((nx-c.dragLastPosX)/dt, -1600, 1600)
	vy := clampf((ny-c.dragLastPosY)/dt, -1600, 1600)
	c.dragVelX = c.dragVelX*0.6 + vx*0.4
	c.dragVelY = c.dragVelY*0.6 + vy*0.4
	c.dragLastPosX = nx
	c.dragLastPosY = ny
	c.customPosX = nx
	c.customPosY = ny
	c.hasCustomPos = true
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if !c.motionSuppressedLocked() {
		c.setBehaviorLocked(BehaviorDrag, 0.16)
	}
	return c.customPosX, c.customPosY
}

func (c *ShorohController) EndDrag(now time.Time) (posXDp, posYDp float32, hasCustom bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	if !c.mascDragging {
		return c.customPosX, c.customPosY, c.hasCustomPos
	}
	c.mascDragging = false
	c.dragging = false
	sz := c.defaultSizeDpLocked()
	if c.hasWorkspace {
		c.customPosX, c.customPosY = c.safeBounds.ClampBox(c.customPosX, c.customPosY, sz, sz)
	}
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if !c.motionSuppressedLocked() {
		c.dragReleaseVel = Vec2{X: clampf(c.dragVelX*0.22, -220, 220), Y: clampf(c.dragVelY*0.22, -220, 220)}
		c.dragGlideRem = 0.28
		c.startTransientLocked(BehaviorLand, 0.65, 0.22, BehaviorIdle, false)
	}
	return c.customPosX, c.customPosY, c.hasCustomPos
}

func (c *ShorohController) CancelDrag(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.mascDragging && !c.dragging {
		return
	}
	now = c.ensureClockLocked(now)
	fromX, fromY := c.customPosX, c.customPosY
	if c.mascDragging {
		c.customPosX = c.dragPrevX
		c.customPosY = c.dragPrevY
		c.hasCustomPos = c.dragPrevCustom
	}
	c.mascDragging = false
	c.dragging = false
	c.dragGlideRem = 0
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if !c.motionSuppressedLocked() && c.hasWorkspace {
		sz := c.defaultSizeDpLocked()
		toX, toY, _ := c.resolvePositionLocked(sz)
		c.glideLocked(fromX, fromY, toX, toY)
		c.startTransientLocked(BehaviorLand, 0.60, 0.22, BehaviorIdle, false)
	}
}

func (c *ShorohController) IsDragging() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dragging || c.mascDragging
}

// --- Application Event & Interactive Mode Triggers ---

func (c *ShorohController) State() VPNState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *ShorohController) Behavior() BehaviorID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currBehavior
}

func (c *ShorohController) CurrentPose() Pose {
	c.mu.Lock()
	defer c.mu.Unlock()
	return behaviorToLegacyPose(c.currBehavior)
}

func (c *ShorohController) SetHasProfile(hasProfile bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ensureClockLocked(now)
	c.hasProfile = hasProfile
}

func (c *ShorohController) OnProfileSelected(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	c.hasProfile = true
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if c.motionSuppressedLocked() || c.mascDragging || c.serverSelectActive || c.privacyMode {
		return
	}
	c.startTransientLocked(BehaviorProfileTurn, 0.90, 0.22, BehaviorIdle, false)
}

func (c *ShorohController) SetServerSelectActive(active bool, anchorDp RectDp, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	if c.serverSelectActive == active {
		return
	}
	c.serverSelectActive = active
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if active {
		c.abortWalkLocked()
		c.clearTransientLocked()
		c.debugHoldBehavior = false
		c.setBehaviorLocked(BehaviorGlobe, 0.24)
	} else if c.currBehavior == BehaviorGlobe {
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0.24)
	}
}

// SetServerSearchActive is retained as a calm no-op for API compatibility (loupe animation removed).
func (c *ShorohController) SetServerSearchActive(active bool, now time.Time) {
	c.mu.Lock()
	_ = c.ensureClockLocked(now)
	c.serverSearchActive = false
	c.mu.Unlock()
}

// SetPrivacyMode toggles hood-pulled-down + scarf-wrapped privacy hiding visualization.
func (c *ShorohController) SetPrivacyMode(enabled bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	if c.privacyMode == enabled {
		return
	}
	c.privacyMode = enabled
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if enabled {
		c.abortWalkLocked()
		c.clearTransientLocked()
		c.debugHoldBehavior = false
		c.setBehaviorLocked(BehaviorHideHood, 0.26)
	} else if c.currBehavior == BehaviorHideHood {
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0.26)
	}
}

// TriggerScreenKnock makes the mascot press palms against invisible glass & knock (updates, drops, errors).
func (c *ShorohController) TriggerScreenKnock(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled || c.motionSuppressedLocked() || c.mascDragging {
		return
	}
	now = c.ensureClockLocked(now)
	c.abortWalkLocked()
	c.lastActiveAt = now
	c.startTransientLocked(BehaviorScreenKnock, 2.60, 0.24, BehaviorIdle, false)
}

// TriggerScreenWipe is retained as a no-op for bridge API compatibility (screen-wipe animation removed).
func (c *ShorohController) TriggerScreenWipe(now time.Time) {
	c.mu.Lock()
	_ = c.ensureClockLocked(now)
	c.mu.Unlock()
}

func (c *ShorohController) OnNetworkEvent(event string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	c.lastActiveAt = now
	if c.motionSuppressedLocked() || c.mascDragging {
		return
	}
	switch strings.ToLower(strings.TrimSpace(event)) {
	case "lag":
		if c.currBehavior != BehaviorAlert {
			c.abortWalkLocked()
			c.startTransientLocked(BehaviorAlert, 1.15, 0.22, BehaviorIdle, false)
		}
	case "drop":
		if c.currBehavior != BehaviorScreenKnock && c.currBehavior != BehaviorAlert {
			c.abortWalkLocked()
			c.startTransientLocked(BehaviorScreenKnock, 2.40, 0.22, BehaviorIdle, false)
		}
	case "error", "failed":
		if c.currBehavior != BehaviorAlert && c.currBehavior != BehaviorError {
			c.abortWalkLocked()
			c.startTransientLocked(BehaviorAlert, 1.10, 0.22, BehaviorError, true)
		}
	case "recover", "recovered", "connected":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorHappy, 1.55, 0.24, BehaviorIdle, false)
	}
}

func (c *ShorohController) SetCoreState(stateStr string, hasError bool, now time.Time) {
	c.SetVPNState(ParseVPNState(stateStr, hasError), now)
}

func (c *ShorohController) SetVPNState(next VPNState, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	if next == c.state {
		return
	}
	prev := c.state
	c.state = next
	c.stateSince = now
	c.lastActiveAt = now
	c.lastUserInputAt = now
	c.clearTransientLocked()
	c.debugHoldBehavior = false

	if c.motionSuppressedLocked() {
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
		return
	}

	switch next {
	case StateConnecting:
		c.abortWalkLocked()
		c.setBehaviorLocked(BehaviorConnecting, 0.22)
	case StateConnected:
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorHappy, 1.55, 0.24, BehaviorIdle, false)
		c.scheduleNextWalkLocked(now)
	case StateDisconnecting:
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorBrake, 0.95, 0.22, BehaviorIdle, false)
	case StateFailed:
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorAlert, 1.10, 0.22, BehaviorError, true)
	case StateIdle:
		if prev == StateConnecting {
			c.startTransientLocked(BehaviorBrake, 0.95, 0.22, BehaviorIdle, false)
		} else if prev == StateFailed {
			c.startTransientLocked(BehaviorHappy, 1.35, 0.24, BehaviorIdle, false)
		} else if c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep || c.currBehavior == BehaviorRestLie {
			c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorIdle, false)
		} else {
			c.setBehaviorLocked(c.staticBehaviorLocked(), 0.24)
		}
	}
}

func (c *ShorohController) NotifyTraffic(rxBytesPerSec, txBytesPerSec int64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ensureClockLocked(now)
	total := rxBytesPerSec + txBytesPerSec
	if total < 0 {
		total = 0
	}
	target := float32(math.Min(1.0, float64(total)/12_500_000.0))
	c.trafficWind = c.trafficWind*0.78 + target*0.22
}

func (c *ShorohController) TriggerEntrance(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled {
		return
	}
	now = c.ensureClockLocked(now)
	if c.introPlayed {
		return
	}
	c.introPlayed = true
	c.lastActiveAt = now
	if c.motionSuppressedLocked() {
		c.setBehaviorLocked(c.staticBehaviorLocked(), 0)
		return
	}
	c.startTransientLocked(BehaviorIntro, 2.20, 0.22, BehaviorIdle, false)
}

func (c *ShorohController) TriggerRoamExcursion(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	return c.startWalkExcursionLocked(now, false, 0)
}

// TriggerDebugState triggers any named mascot state at 1x speed for QA/video verification.
func (c *ShorohController) TriggerDebugState(name string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	c.lastActiveAt = now
	c.clearTransientLocked()
	c.debugHoldBehavior = false

	switch strings.ToLower(strings.TrimSpace(name)) {
	case "intro":
		c.abortWalkLocked()
		c.introPlayed = true
		c.startTransientLocked(BehaviorIntro, 2.20, 0.22, BehaviorIdle, false)
	case "globe", "server_select":
		c.abortWalkLocked()
		c.serverSelectActive = true
		c.setBehaviorLocked(BehaviorGlobe, 0.24)
	case "globe_off":
		c.serverSelectActive = false
		c.setBehaviorLocked(BehaviorIdle, 0.24)
	case "pouf_sit", "plop": // Old debug shortcut now uses the normal seated pose.
		c.abortWalkLocked()
		c.seatedOnPouf = true
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorPoufSit, 0.26)
	case "pouf_rise":
		c.abortWalkLocked()
		c.seatedOnPouf = false
		c.startTransientLocked(BehaviorPoufRise, 0.78, 0.24, BehaviorIdle, false)
	case "mug", "warm_mug":
		c.abortWalkLocked()
		c.seatedOnPouf = true
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorWarmMug, 0.26)
	case "headpat":
		c.abortWalkLocked()
		c.headpatUntil = now.Add(2400 * time.Millisecond)
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorHeadpat, 0.22)
	case "poke":
		c.abortWalkLocked()
		c.pokeVariant++
		c.startTransientLocked(BehaviorPoke, 1.35, 0.22, BehaviorIdle, false)
	case "hide_hood", "privacy":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorHideHood, 0.26)
	case "knock", "screen_knock":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorScreenKnock, 2.60, 0.24, BehaviorIdle, false)
	case "wipe", "screen_wipe":
		// Removed per live UX feedback: calm compatibility no-op (zero floating cloth/arm).
		return true
	case "search", "loupe", "server_search":
		// Removed per live UX feedback: calm compatibility no-op (zero loupe/binoculars).
		return true
	case "search_off":
		c.serverSearchActive = false
		c.setBehaviorLocked(BehaviorIdle, 0.24)
	case "sleep", "curled_sleep":
		c.abortWalkLocked()
		c.serverSelectActive = false
		c.seatedOnPouf = true
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorCurledSleep, 0.28)
	case "yawn":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorYawn, 1.80, 0.24, BehaviorSitDangle, true)
	case "sit", "sit_dangle":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorSitDangle, 0.24)
	case "rest", "rest_lie":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorRestLie, 0.26)
	case "wake":
		c.abortWalkLocked()
		c.seatedOnPouf = false
		c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.26, BehaviorIdle, false)
	case "error":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.startTransientLocked(BehaviorAlert, 1.10, 0.22, BehaviorError, true)
	case "lag":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorAlert, 1.15, 0.22, BehaviorIdle, false)
	case "connecting":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorConnecting, 0.22)
	case "brake":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorBrake, 0.95, 0.22, BehaviorIdle, false)
	case "happy", "connected":
		c.abortWalkLocked()
		c.startTransientLocked(BehaviorHappy, 1.55, 0.24, BehaviorIdle, false)
	case "hang":
		if !c.startWalkExcursionLocked(now, true, walkActHangPullUp) {
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkHangPullUp, 0.24)
		}
	case "peek", "peek_top":
		if !c.startWalkExcursionLocked(now, true, walkActPeekTop) {
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekTop, 0.24)
		}
	case "peek_side":
		if !c.startWalkExcursionLocked(now, true, walkActPeekSide) {
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekSide, 0.24)
		}
	case "peek_bottom":
		if !c.startWalkExcursionLocked(now, true, walkActPeekBottom) {
			c.debugHoldBehavior = true
			c.setBehaviorLocked(BehaviorWalkPeekBottom, 0.24)
		}
	case "walk":
		return c.startWalkExcursionLocked(now, false, 0)
	case "drag":
		c.abortWalkLocked()
		c.debugHoldBehavior = true
		c.setBehaviorLocked(BehaviorDrag, 0.20)
	case "reset", "idle":
		c.abortWalkLocked()
		c.serverSelectActive = false
		c.serverSearchActive = false
		c.privacyMode = false
		c.seatedOnPouf = false
		c.setBehaviorLocked(BehaviorIdle, 0.24)
	default:
		return false
	}
	return true
}

func (c *ShorohController) Wake(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now = c.ensureClockLocked(now)
	c.lastActiveAt = now
	c.lastUserInputAt = now
	c.debugHoldBehavior = false
	if c.sleepReturnActive {
		sz := c.defaultSizeDpLocked()
		curX, curY, _ := c.resolvePositionLocked(sz)
		c.sleepReturnActive = false
		c.customPosX, c.customPosY = curX, curY
		c.hasCustomPos = true
	}
	if c.motionSuppressedLocked() {
		return
	}
	switch c.currBehavior {
	case BehaviorSleep, BehaviorCurledSleep, BehaviorRestLie, BehaviorYawn:
		c.seatedOnPouf = false
		c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorIdle, false)
	case BehaviorPoufSit, BehaviorSitDangle, BehaviorWarmMug:
		c.setManualSeatLocked(false)
		c.seatedOnPouf = false
		c.startTransientLocked(BehaviorPoufRise, 0.78, 0.24, BehaviorIdle, false)
	}
}

func (c *ShorohController) OnHover(hovered bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Interactive {
		return
	}
	now = c.ensureClockLocked(now)
	if c.hovered == hovered {
		return
	}
	c.hovered = hovered
	if !hovered {
		c.patHasLast = false
		return
	}
	if c.motionSuppressedLocked() {
		return
	}
	if c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep || c.currBehavior == BehaviorRestLie {
		c.lastActiveAt = now
		c.lastUserInputAt = now
		c.debugHoldBehavior = false
		if c.manualSeat {
			c.seatedOnPouf = true
			c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorPoufSit, true)
		} else {
			c.seatedOnPouf = false
			c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorIdle, false)
		}
	}
}

// OnPointerMove updates local normalized pointer [-1..1] relative to mascot center.
func (c *ShorohController) OnPointerMove(normX, normY float32, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Interactive {
		return
	}
	_ = c.ensureClockLocked(now)
	c.hovered = true
	mirror := ShouldMirrorX(c.rig, c.resolvedFaceL)
	gx := clampf(normX, -1, 1)
	gy := clampf(normY, -1, 1)
	if mirror {
		gx = -gx
	}
	c.gaze.SetUserTarget(gx, gy)
}

// OnWindowPointerMove tracks pointer across the ENTIRE client window (A3) for continuous eye gaze
// and automatic headpat detection (stroking back-and-forth over her hood) — NO arm-waving and
// NEVER starving autonomous action timers or resetting idle sleep!
func (c *ShorohController) OnWindowPointerMove(ptDp f32.Point, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled || !c.cfg.Interactive || c.inBackground {
		return
	}
	now = c.ensureClockLocked(now)
	c.hasWindowPtr = true
	c.windowPtrDp = ptDp
	if c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep {
		return
	}
	c.updateGazeFromWindowPointerLocked(ptDp)
	c.detectHeadpatLocked(ptDp, now)
}

func (c *ShorohController) OnWindowPointerMovePx(ptPx image.Point, pxPerDp float32, now time.Time) {
	if pxPerDp <= 0 {
		pxPerDp = 1.0
	}
	c.OnWindowPointerMove(f32.Pt(float32(ptPx.X)/pxPerDp, float32(ptPx.Y)/pxPerDp), now)
}

func (c *ShorohController) OnWindowPointerLeave(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.ensureClockLocked(now)
	c.hasWindowPtr = false
	c.hovered = false
	c.patHasLast = false
	c.gaze.ReleaseUserTarget()
}

func (c *ShorohController) OnWorkspacePointerMove(ptDp f32.Point, now time.Time) {
	c.OnWindowPointerMove(ptDp, now)
}

func (c *ShorohController) OnWorkspacePointerMovePx(ptPx image.Point, pxPerDp float32, now time.Time) {
	c.OnWindowPointerMovePx(ptPx, pxPerDp, now)
}

// detectHeadpatLocked detects gentle back-and-forth cursor stroking across her hood!
func (c *ShorohController) detectHeadpatLocked(ptDp f32.Point, now time.Time) {
	if c.motionSuppressedLocked() || c.mascDragging || c.walkStage != walkNone || c.privacyMode {
		c.patHasLast = false
		return
	}
	sz := c.defaultSizeDpLocked()
	if sz <= 1 {
		sz = 160
	}
	posX, posY, ok := c.resolvePositionLocked(sz)
	if !ok {
		posX, posY = 0, 0
	}
	lx := (ptDp.X - posX) / sz
	ly := (ptDp.Y - posY) / sz
	// Upper hood region (slightly lower when seated on pouf).
	minY, maxY := float32(0.05), float32(0.42)
	if c.seatedOnPouf || c.currBehavior.IsSeatedOnPouf() {
		minY, maxY = 0.16, 0.56
	}
	if lx < 0.20 || lx > 0.80 || ly < minY || ly > maxY {
		if now.Sub(c.patLastMoveAt) > 600*time.Millisecond {
			c.patHasLast = false
			c.patReversals = 0
			c.patTravelDp = 0
		}
		return
	}
	if !c.patHasLast || now.Sub(c.patLastMoveAt) > 900*time.Millisecond {
		c.patLastX = ptDp.X
		c.patHasLast = true
		c.patLastDir = 0
		c.patReversals = 0
		c.patTravelDp = 0
		c.patLastMoveAt = now
		return
	}
	dx := ptDp.X - c.patLastX
	if absf(dx) < 3.0 {
		return
	}
	dir := 1
	if dx < 0 {
		dir = -1
	}
	c.patTravelDp += absf(dx)
	if c.patLastDir != 0 && dir != c.patLastDir {
		c.patReversals++
	}
	c.patLastDir = dir
	c.patLastX = ptDp.X
	c.patLastMoveAt = now

	if c.patReversals >= 2 && c.patTravelDp >= 22 {
		c.headpatUntil = now.Add(950 * time.Millisecond)
		c.lastActiveAt = now
		c.lastUserInputAt = now
		if c.currBehavior != BehaviorHeadpat {
			c.clearTransientLocked()
			c.setBehaviorLocked(BehaviorHeadpat, 0.22)
		}
	}
}

func (c *ShorohController) updateGazeFromWindowPointerLocked(ptDp f32.Point) {
	sz := c.defaultSizeDpLocked()
	if sz <= 1 {
		sz = 160
	}
	posX, posY, ok := c.resolvePositionLocked(sz)
	if !ok {
		posX, posY = 0, 0
	}

	c2b := ComputeCanvasToBoxTransform(c.rig, int(math.Round(float64(sz))))
	invC2B, okInv := c2b.Invert()
	if !okInv {
		return
	}
	canvasX, canvasY := invC2B.Apply(ptDp.X-posX, ptDp.Y-posY)

	refIdx := c.rig.IdxNeck
	if refIdx < 0 {
		refIdx = c.rig.IdxHead
	}
	var lx, ly float32
	if refIdx >= 0 && refIdx < len(c.worldMats) {
		if invHeadParent, ok := c.worldMats[refIdx].Invert(); ok {
			lx, ly = invHeadParent.Apply(canvasX, canvasY)
			if c.rig.IdxHead >= 0 {
				hb := c.rig.Spec.Bones[c.rig.IdxHead]
				lx -= hb.X + c.rig.Spec.FaceMask.CenterX
				ly -= hb.Y + c.rig.Spec.FaceMask.CenterY
			}
		}
	} else {
		lx = canvasX - c.rig.Spec.CanvasWidth*0.5
		ly = canvasY - c.rig.Spec.CanvasHeight*0.32
	}

	dist := float32(math.Hypot(float64(lx), float64(ly)))
	if dist < 1e-3 {
		c.gaze.SetUserTarget(0, 0)
	} else {
		mag := float32(2.0 / math.Pi * math.Atan(float64(dist)/260.0))
		nx := (lx / dist) * mag
		ny := (ly / dist) * mag
		c.gaze.SetUserTarget(nx, ny)
	}
}

func (c *ShorohController) OnClick(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Enabled {
		return
	}
	now = c.ensureClockLocked(now)
	c.lastActiveAt = now
	c.lastUserInputAt = now
	c.debugHoldBehavior = false
	if c.sleepReturnActive {
		sz := c.defaultSizeDpLocked()
		curX, curY, _ := c.resolvePositionLocked(sz)
		c.sleepReturnActive = false
		c.customPosX, c.customPosY = curX, curY
		c.hasCustomPos = true
	}
	if c.motionSuppressedLocked() {
		return
	}

	// Give an explicit click a complete reaction and return to rest before
	// launching the next autonomous gesture.
	if !c.nextWalkAt.IsZero() && c.nextWalkAt.Before(now.Add(3*time.Second)) {
		c.nextWalkAt = now.Add(3 * time.Second)
	}
	if !c.lastClickAt.IsZero() && now.Sub(c.lastClickAt) <= clickSquintWindow {
		c.clickCount++
	} else {
		c.clickCount = 1
	}
	c.lastClickAt = now

	// Clicking curled/sleeping mascot plays sleepy stretch -> wake -> rise (or stay seated if manualSeat)!
	if c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep || c.currBehavior == BehaviorRestLie {
		if c.manualSeat {
			c.seatedOnPouf = true
			c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorPoufSit, true)
		} else {
			c.seatedOnPouf = false
			c.startTransientLocked(BehaviorWakeStretch, 1.55, 0.28, BehaviorIdle, false)
		}
		return
	}
	// Cycle through visible reactions even for spaced-out single clicks.
	// Rapid triple clicks always hide the face.
	reaction := c.clickReaction
	c.clickReaction = (reaction + 1) % 4
	if c.clickCount >= 3 || c.privacyMode {
		c.clickCount = 0
		reaction = 0
	}
	next, seated := BehaviorPoufSit, c.seatedOnPouf
	switch reaction {
	case 0:
		c.startTransientLocked(BehaviorHideHood, 1.65, 0.2, next, seated)
	case 1:
		c.headpatUntil = now.Add(1350 * time.Millisecond)
		c.startTransientLocked(BehaviorHeadpat, 1.35, 0.22, next, seated)
	default:
		c.pokeVariant = reaction - 2
		c.startTransientLocked(BehaviorPoke, 1.35, 0.22, next, seated)
	}
}

func (c *ShorohController) OnDragState(dragging bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Interactive {
		return
	}
	now = c.ensureClockLocked(now)
	if c.dragging == dragging {
		return
	}
	c.dragging = dragging
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if c.motionSuppressedLocked() {
		return
	}
	if dragging {
		c.abortWalkLocked()
		c.clearTransientLocked()
		c.setBehaviorLocked(BehaviorDrag, 0.20)
	} else if c.currBehavior == BehaviorDrag {
		c.startTransientLocked(BehaviorLand, 0.62, 0.22, BehaviorIdle, false)
	}
}

func (c *ShorohController) OnDrop(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cfg.Interactive {
		return
	}
	now = c.ensureClockLocked(now)
	c.dragging = false
	c.mascDragging = false
	c.lastActiveAt = now
	c.lastUserInputAt = now
	if c.motionSuppressedLocked() {
		return
	}
	c.startTransientLocked(BehaviorLand, 0.65, 0.22, BehaviorIdle, false)
}

// --- Autonomous Action & Walk Planner (Non-Repeating, Never Starved by Pointer Move!) ---

func (c *ShorohController) launchAutonomousActionLocked(now time.Time) bool {
	drowsyAt := c.cfg.IdleYawnTimeout + 10*time.Second
	if sleepGuard := c.cfg.IdleSleepTimeout - 5*time.Second; sleepGuard < drowsyAt {
		drowsyAt = sleepGuard
	}
	if drowsyAt < c.cfg.IdleYawnTimeout {
		drowsyAt = c.cfg.IdleYawnTimeout
	}
	if !c.cfg.Enabled || c.motionSuppressedLocked() || c.inBackground ||
		c.mascDragging || c.dragging || c.serverSelectActive || c.serverSearchActive || c.privacyMode ||
		c.currBehavior == BehaviorRestLie || c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep ||
		normalizeFreq(c.cfg.AutonomousFreq) == FreqNever ||
		(c.state == StateIdle && now.Sub(c.lastUserInputAt) >= drowsyAt) {
		return false
	}

	// Self-motivated natural behaviors ONLY (NEVER unprovoked headpat stars, cover-eyes, or screen-wipe!).
	var candidates []autoActionKind
	canRoam := !c.manualSeat && !c.hasCustomPos && c.cfg.RoamOutsideHeader && c.hasSafeRoomLocked(c.defaultSizeDpLocked())
	if canRoam {
		for action := range walkActCount {
			candidates = append(candidates, autoActionKind(action))
		}
	}
	if c.isInHeaderLocked() {
		if !c.seatedOnPouf {
			candidates = append(candidates, autoActPoufSit)
		}
		if c.currBehavior != BehaviorWarmMug && (c.seatedOnPouf || c.state == StateConnected) {
			candidates = append(candidates, autoActWarmMug)
		}
	}
	// Gentle prop-free in-place gestures when stationary (or fallback if no roaming target exists).
	inPlace := []autoActionKind{autoActStretchYawn, autoActCuriousGlance}
	if !canRoam {
		candidates = append(candidates, inPlace...)
	}

	tryCandidates := func(pool []autoActionKind) bool {
		if len(pool) == 0 {
			return false
		}
		start := int(c.nextRandFloat()*float32(len(pool))) % len(pool)
		for i := range pool {
			pick := pool[(start+i)%len(pool)]
			if c.hasLastAuto && len(pool) > 1 && pick == c.lastAutoAction {
				continue
			}
			switch pick {
			case autoActPoufSit:
				c.startTransientLocked(BehaviorPoufSit, 6.0, 0.36, BehaviorIdle, false)
			case autoActWarmMug:
				c.startTransientLocked(BehaviorWarmMug, 6.0, 0.32, BehaviorPoufSit, c.manualSeat)
			case autoActStretchYawn:
				c.startTransientLocked(BehaviorYawn, 1.8, 0.24, BehaviorPoufSit, c.manualSeat)
			case autoActCuriousGlance:
				c.startTransientLocked(BehaviorProfileTurn, 1.1, 0.22, BehaviorPoufSit, c.manualSeat)
			default:
				if !c.startWalkExcursionLocked(now, true, walkActionKind(pick)) {
					continue
				}
			}
			c.lastAutoAction, c.hasLastAuto = pick, true
			if c.walkStage == walkNone {
				c.lastActiveAt = now
				c.scheduleNextWalkLocked(now)
			}
			return true
		}
		return false
	}

	if tryCandidates(candidates) {
		return true
	}
	if canRoam {
		return tryCandidates(inPlace)
	}
	return false
}

func (c *ShorohController) startWalkExcursionLocked(now time.Time, forceKind bool, forced walkActionKind) bool {
	if !c.cfg.Enabled || !c.cfg.RoamOutsideHeader || c.motionSuppressedLocked() || c.inBackground {
		return false
	}
	if c.manualSeat || c.hasCustomPos || c.dragging || c.mascDragging || c.serverSelectActive || c.serverSearchActive || c.privacyMode ||
		normalizeFreq(c.cfg.AutonomousFreq) == FreqNever {
		return false
	}
	sz := c.defaultSizeDpLocked()
	if !c.hasSafeRoomLocked(sz) {
		return false
	}
	hx, hy := c.safeBounds.ClampBox(c.homeBounds.MinX, c.homeBounds.MinY, sz, sz)

	var act walkActionKind
	if forceKind {
		act = forced
	} else {
		candidate := walkActionKind(int(c.nextRandFloat()*float32(walkActCount)) % int(walkActCount))
		if c.hasLastWalk && candidate == c.lastWalkAction {
			candidate = (candidate + 1) % walkActCount
		}
		act = candidate
	}
	c.lastWalkAction = act
	c.hasLastWalk = true

	tx, ty := float32(0), float32(0)
	panelIdx := -1
	var panelRect RectDp
	panelFracX, panelFracY := float32(0.55), float32(0.25)
	panelLeft := false
	found := false

	// 1. Try real panel edges across ALL panels and multiple horizontal/vertical positions so hero avoidRects
	// never starve walks or edge peeks!
	tryPanelCandidate := func(candX, candY float32) (float32, float32, bool) {
		cx, cy := c.safeBounds.ClampBox(candX, candY, sz, sz)
		box := RectDp{MinX: cx, MinY: cy, MaxX: cx + sz, MaxY: cy + sz}
		if c.overlapsAvoidLocked(box) {
			return 0, 0, false
		}
		if math.Hypot(float64(cx-hx), float64(cy-hy)) < 28 {
			return 0, 0, false
		}
		return cx, cy, true
	}

	for i, p := range c.panelAnchors {
		if p.Empty() {
			continue
		}
		switch act {
		case walkActPerchSit:
			for _, fx := range [3]float32{0.78, 0.55, 0.30} {
				if cx, cy, ok := tryPanelCandidate(p.MinX+p.Width()*fx-sz*0.5, p.MinY-sz*0.64); ok {
					tx, ty, panelIdx, panelRect, panelFracX, found = cx, cy, i, p, fx, true
					break
				}
			}
		case walkActHangPullUp:
			for _, fx := range [3]float32{0.78, 0.55, 0.30} {
				if cx, cy, ok := tryPanelCandidate(p.MinX+p.Width()*fx-sz*0.5, p.MinY-sz*0.30); ok {
					tx, ty, panelIdx, panelRect, panelFracX, found = cx, cy, i, p, fx, true
					break
				}
			}
		case walkActPeekTop:
			for _, fx := range [3]float32{0.78, 0.55, 0.30} {
				if cx, cy, ok := tryPanelCandidate(p.MinX+p.Width()*fx-sz*0.5, p.MinY); ok {
					tx, ty, panelIdx, panelRect, panelFracX, found = cx, cy, i, p, fx, true
					break
				}
			}
		case walkActPeekSide:
			for _, leftSide := range [2]bool{false, true} {
				candX := p.MaxX
				if leftSide {
					candX = p.MinX - sz
				}
				for _, fy := range [2]float32{0.25, 0.55} {
					if cx, cy, ok := tryPanelCandidate(candX, p.MinY+p.Height()*fy); ok {
						tx, ty, panelIdx, panelRect, panelFracY, panelLeft, found = cx, cy, i, p, fy, leftSide, true
						break
					}
				}
				if found {
					break
				}
			}
		case walkActPeekBottom:
			for _, fx := range [3]float32{0.50, 0.78, 0.25} {
				if cx, cy, ok := tryPanelCandidate(p.MinX+p.Width()*fx-sz*0.5, p.MaxY-sz); ok {
					tx, ty, panelIdx, panelRect, panelFracX, found = cx, cy, i, p, fx, true
					break
				}
			}
		}
		if found {
			break
		}
	}

	// 2. Clean window-edge fallbacks (also works on empty profiles with 0 dock panels!).
	if !found {
		sb := c.safeBounds
		var fallbacks [][2]float32
		switch act {
		case walkActPeekBottom:
			fallbacks = [][2]float32{
				{sb.MinX + sb.Width()*0.50 - sz*0.5, sb.MaxY - sz},
				{sb.MinX + sb.Width()*0.78 - sz*0.5, sb.MaxY - sz},
				{sb.MinX + sb.Width()*0.22 - sz*0.5, sb.MaxY - sz},
			}
		case walkActPeekSide:
			fallbacks = [][2]float32{
				{sb.MaxX - sz, sb.MinY + sb.Height()*0.58 - sz*0.5},
				{sb.MinX, sb.MinY + sb.Height()*0.58 - sz*0.5},
				{sb.MaxX - sz, sb.MinY + sb.Height()*0.38 - sz*0.5},
				{sb.MinX, sb.MinY + sb.Height()*0.78 - sz*0.5},
			}
		case walkActPeekTop:
			fallbacks = [][2]float32{
				{sb.MinX + sb.Width()*0.72 - sz*0.5, sb.MinY},
				{sb.MinX + sb.Width()*0.52 - sz*0.5, sb.MinY},
				{sb.MinX + sb.Width()*0.28 - sz*0.5, sb.MinY},
				{sb.MinX + sb.Width()*0.78 - sz*0.5, sb.MinY + sb.Height()*0.38},
			}
		default:
			fallbacks = [][2]float32{
				{sb.MinX + sb.Width()*0.68 - sz*0.5, sb.MinY + sb.Height()*0.52 - sz*0.5},
				{sb.MinX + sb.Width()*0.35 - sz*0.5, sb.MinY + sb.Height()*0.58 - sz*0.5},
				{sb.MinX + sb.Width()*0.50 - sz*0.5, sb.MinY + sb.Height()*0.70 - sz*0.5},
				{sb.MinX + sb.Width()*0.82 - sz*0.5, sb.MinY + sb.Height()*0.65 - sz*0.5},
			}
		}
		for _, fb := range fallbacks {
			if cx, cy, ok := c.clampAndAvoidLocked(fb[0], fb[1], sz); ok {
				if math.Hypot(float64(cx-hx), float64(cy-hy)) >= 28 {
					tx, ty = cx, cy
					found = true
					break
				}
			}
		}
	}
	if !found {
		return false
	}

	c.clearTransientLocked()
	c.seatedOnPouf = false
	c.walkStage = walkDepart
	c.walkAction = act
	c.walkElapsed = 0
	c.walkOriginX = hx + c.poufOffsetDp*c.currPose.SeatWeight
	c.walkOriginY = hy
	c.walkTargetX = tx
	c.walkTargetY = ty
	c.walkCurrX = c.walkOriginX
	c.walkCurrY = hy
	c.walkPanelIdx = panelIdx
	c.walkPanelRect = panelRect
	c.walkPanelFracX = panelFracX
	c.walkPanelFracY = panelFracY
	c.walkPanelLeft = panelLeft
	c.walkHasPanel = panelIdx >= 0
	c.ikAnchorWeight = 1.0
	if math.Abs(float64(tx-hx)) > 4 {
		c.walkFaceLeft = tx < hx
	} else {
		c.walkFaceLeft = c.cfg.FaceLeft
	}
	c.setBehaviorLocked(BehaviorWalkFly, 0.24)
	c.lastActiveAt = now
	return true
}

func (c *ShorohController) trackWalkPanelLocked(sz float32, dt float32) (hasLivePanel bool, livePanel RectDp) {
	if !c.walkHasPanel {
		return false, RectDp{}
	}
	// Match the panel in c.panelAnchors closest to c.walkPanelRect by geometry rather than raw slice index
	// so dock reordering or map iteration order can NEVER teleport the mascot across panels!
	prevCX := (c.walkPanelRect.MinX + c.walkPanelRect.MaxX) * 0.5
	prevCY := (c.walkPanelRect.MinY + c.walkPanelRect.MaxY) * 0.5
	prevW := c.walkPanelRect.Width()
	prevH := c.walkPanelRect.Height()
	bestIdx := -1
	bestScore := float32(math.MaxFloat32)
	const maxCenterDriftDp = float32(64.0)
	for i, p := range c.panelAnchors {
		if p.Empty() {
			continue
		}
		cx := (p.MinX + p.MaxX) * 0.5
		cy := (p.MinY + p.MaxY) * 0.5
		centerDist := float32(math.Hypot(float64(cx-prevCX), float64(cy-prevCY)))
		if centerDist > maxCenterDriftDp {
			continue
		}
		sizeDiff := absf(p.Width()-prevW) + absf(p.Height()-prevH)
		if sizeDiff > 96.0 {
			continue
		}
		score := centerDist + sizeDiff*0.25
		if score < bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		p := c.panelAnchors[bestIdx]
		c.walkPanelIdx = bestIdx
		c.walkPanelRect = p
		c.ikAnchorWeight = clampf(c.ikAnchorWeight+dt/0.16, 0, 1)
		return true, p
	}
	c.ikAnchorWeight = clampf(c.ikAnchorWeight-dt/0.22, 0, 1)
	return false, RectDp{}
}

func (c *ShorohController) stepWalkLocked(dt float32, now time.Time) {
	if c.walkStage == walkNone {
		return
	}
	if !c.cfg.RoamOutsideHeader || c.hasCustomPos || c.dragging || c.mascDragging || c.motionSuppressedLocked() {
		c.abortWalkLocked()
		return
	}
	sz := c.defaultSizeDpLocked()
	if !c.hasSafeRoomLocked(sz) {
		c.abortWalkLocked()
		return
	}
	hx, hy := c.safeBounds.ClampBox(c.homeBounds.MinX, c.homeBounds.MinY, sz, sz)
	c.walkElapsed += dt
	c.lastActiveAt = now

	switch c.walkStage {
	case walkDepart:
		u := smoothstep(clampf(c.walkElapsed/walkDepartSec, 0, 1))
		c.walkCurrX = lerpf(c.walkOriginX, c.walkTargetX, u)
		c.walkCurrY = lerpf(c.walkOriginY, c.walkTargetY, u)
		c.setBehaviorLocked(BehaviorWalkFly, 0.24)
		if c.walkElapsed >= walkDepartSec {
			c.walkStage = walkBrake
			c.walkElapsed = 0
			c.walkCurrX = c.walkTargetX
			c.walkCurrY = c.walkTargetY
			c.setBehaviorLocked(BehaviorWalkBrake, 0.20)
		}

	case walkBrake:
		if c.walkElapsed >= walkBrakeSec {
			c.walkStage = walkAction
			c.walkElapsed = 0
			if c.walkAction == walkActPeekSide {
				midX := c.safeBounds.MinX + c.safeBounds.Width()*0.5
				// MirrorX=true clips the left side (wall on left, peeking right);
				// MirrorX=false clips the right side (wall on right, peeking left).
				wallOnLeft := (c.walkHasPanel && !c.walkPanelLeft) || (!c.walkHasPanel && c.walkTargetX+sz*0.5 < midX)
				canonLeft := c.rig.Spec.CanonicalFacing == "left"
				c.walkFaceLeft = wallOnLeft != canonLeft
			} else {
				c.walkFaceLeft = c.cfg.FaceLeft
			}
			c.setBehaviorLocked(behaviorForWalkAction(c.walkAction), 0.24)
		}

	case walkAction:
		if c.walkHasPanel {
			alive, p := c.trackWalkPanelLocked(sz, dt)
			if alive {
				var nx, ny float32
				switch c.walkAction {
				case walkActPerchSit:
					nx = p.MinX + p.Width()*c.walkPanelFracX - sz*0.5
					ny = p.MinY - sz*0.64
				case walkActHangPullUp:
					nx = p.MinX + p.Width()*c.walkPanelFracX - sz*0.5
					ny = p.MinY - sz*0.30
				case walkActPeekTop:
					nx = p.MinX + p.Width()*c.walkPanelFracX - sz*0.5
					ny = p.MinY
				case walkActPeekSide:
					if c.walkPanelLeft {
						nx = p.MinX - sz
					} else {
						nx = p.MaxX
					}
					ny = p.MinY + p.Height()*c.walkPanelFracY
				case walkActPeekBottom:
					nx = p.MinX + p.Width()*c.walkPanelFracX - sz*0.5
					ny = p.MaxY - sz
				}
				cx, cy := c.safeBounds.ClampBox(nx, ny, sz, sz)
				c.walkTargetX, c.walkTargetY = cx, cy
				c.walkCurrX, c.walkCurrY = cx, cy
			} else if c.ikAnchorWeight <= 0.02 {
				c.walkStage = walkReturn
				c.walkElapsed = 0
				c.walkOriginX = c.walkCurrX
				c.walkOriginY = c.walkCurrY
				c.walkFaceLeft = hx < c.walkOriginX
				c.setBehaviorLocked(BehaviorWalkFly, 0.22)
				return
			}
		}
		if c.walkElapsed >= walkActionSec {
			c.walkStage = walkPause
			c.walkElapsed = 0
			c.setBehaviorLocked(BehaviorIdle, 0.24)
		}

	case walkPause:
		if c.walkElapsed >= walkPauseSec {
			c.walkStage = walkReturn
			c.walkElapsed = 0
			c.walkOriginX = c.walkCurrX
			c.walkOriginY = c.walkCurrY
			if math.Abs(float64(hx-c.walkOriginX)) > 4 {
				c.walkFaceLeft = hx < c.walkOriginX
			} else {
				c.walkFaceLeft = c.cfg.FaceLeft
			}
			c.setBehaviorLocked(BehaviorWalkFly, 0.22)
		}

	case walkReturn:
		u := smoothstep(clampf(c.walkElapsed/walkReturnSec, 0, 1))
		c.walkCurrX = lerpf(c.walkOriginX, hx, u)
		c.walkCurrY = lerpf(c.walkOriginY, hy, u)
		if c.walkElapsed >= walkReturnSec {
			c.walkStage = walkNone
			c.walkHasPanel = false
			c.walkPanelIdx = -1
			c.walkCurrX = hx
			c.walkCurrY = hy
			c.walkFaceLeft = c.cfg.FaceLeft
			c.scheduleNextWalkLocked(now)
			c.startTransientLocked(BehaviorWalkBrake, 0.45, 0.20, BehaviorIdle, false)
		}
	}
}

func behaviorForWalkAction(k walkActionKind) BehaviorID {
	switch k {
	case walkActPerchSit:
		return BehaviorWalkPerchSit
	case walkActHangPullUp:
		return BehaviorWalkHangPullUp
	case walkActPeekTop:
		return BehaviorWalkPeekTop
	case walkActPeekSide:
		return BehaviorWalkPeekSide
	case walkActPeekBottom:
		return BehaviorWalkPeekBottom
	default:
		return BehaviorWalkPerchSit
	}
}

// --- Core Monotonic Fixed-Timestep Simulation Step ---

func (c *ShorohController) Step(now time.Time) Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.cfg.Enabled {
		return Snapshot{Enabled: false, Animating: false}
	}

	now = c.ensureClockLocked(now)
	rawDt := float32(now.Sub(c.lastStepTime).Seconds())
	if rawDt < 0 {
		rawDt = 0
	}
	clampedDt := minf(rawDt, MaxFrameDt)
	c.lastStepTime = now

	sz := c.defaultSizeDpLocked()

	if c.motionSuppressedLocked() {
		b := c.staticBehaviorLocked()
		c.currBehavior = b
		c.prevBehavior = b
		c.blendElapsed = c.blendDuration
		if c.serverSelectActive {
			c.globeAlpha = 1
		} else {
			c.globeAlpha = 0
		}
		posX, posY, hasOv := c.resolvePositionLocked(sz)
		c.resolvedPosX, c.resolvedPosY, c.resolvedFaceL = posX, posY, c.cfg.FaceLeft
		c.evaluateStaticPoseLocked()
		return c.buildSnapshotLocked(posX, posY, hasOv, false)
	}

	if c.inBackground {
		posX, posY, hasOv := c.resolvePositionLocked(sz)
		return c.buildSnapshotLocked(posX, posY, hasOv, false)
	}

	c.physics.Accumulator += clampedDt
	substeps := 0
	for c.physics.Accumulator >= FixedPhysicsDt && substeps < MaxSubsteps {
		c.stepFixedLocked(FixedPhysicsDt, now, sz)
		c.physics.Accumulator -= FixedPhysicsDt
		substeps++
	}
	if substeps == MaxSubsteps && c.physics.Accumulator > FixedPhysicsDt {
		c.physics.Accumulator = FixedPhysicsDt
	}
	alpha := clampf(c.physics.Accumulator/FixedPhysicsDt, 0, 1)
	c.physics.Interpolate(alpha)

	posX, posY, hasOv := c.resolvePositionLocked(sz)
	faceLeft := c.cfg.FaceLeft
	if c.walkStage != walkNone || c.sleepReturnActive {
		faceLeft = c.walkFaceLeft
	}
	c.resolvedPosX = posX
	c.resolvedPosY = posY
	c.resolvedFaceL = faceLeft

	c.syncRenderStateLocked(false)

	settledSleep := (c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep) &&
		c.behaviorElapsed >= 2.6 &&
		c.blendElapsed >= c.blendDuration &&
		!c.hovered && !c.mascDragging && !c.dragging && !c.cancelGlide && !c.sleepReturnActive && c.globeAlpha <= 0.01
	animating := !settledSleep

	return c.buildSnapshotLocked(posX, posY, hasOv, animating)
}

func (c *ShorohController) stepFixedLocked(dt float32, now time.Time, sz float32) {
	if c.dragGlideRem > 0 && !c.mascDragging && c.hasCustomPos {
		c.dragGlideRem -= dt
		nx := c.customPosX + c.dragReleaseVel.X*dt
		ny := c.customPosY + c.dragReleaseVel.Y*dt
		c.dragReleaseVel.X *= 0.90
		c.dragReleaseVel.Y *= 0.90
		if c.hasWorkspace {
			nx, ny = c.safeBounds.ClampBox(nx, ny, sz, sz)
		}
		c.customPosX, c.customPosY = nx, ny
	}
	if c.cancelGlide {
		c.cancelElapsed += dt
		if c.cancelElapsed >= 0.38 {
			c.cancelGlide = false
		}
	}

	if c.serverSelectActive || c.currBehavior == BehaviorGlobe {
		c.globeAlpha = clampf(c.globeAlpha+dt/0.26, 0, 1)
		c.globeOrbit += dt * 1.45
	} else if c.globeAlpha > 0 {
		c.globeAlpha = clampf(c.globeAlpha-dt/0.24, 0, 1)
		c.globeOrbit += dt * 1.00
	}

	c.behaviorElapsed += dt
	if c.blendElapsed < c.blendDuration {
		c.blendElapsed = minf(c.blendDuration, c.blendElapsed+dt)
	}

	// Headpat gracefully settles back to previous posture (pouf sit or idle) when stroking stops.
	if c.currBehavior == BehaviorHeadpat && c.timedDuration == 0 && !c.debugHoldBehavior && !c.headpatUntil.IsZero() && !now.Before(c.headpatUntil) {
		if c.seatedOnPouf {
			c.setBehaviorLocked(BehaviorPoufSit, 0.28)
		} else {
			c.resolveAmbientBehaviorLocked(now)
		}
	} else if c.timedDuration > 0 && c.behaviorElapsed >= c.timedDuration {
		next := c.timedNext
		hasNext := c.hasTimedNext
		c.clearTransientLocked()
		if hasNext {
			c.setBehaviorLocked(next, 0.24)
		} else {
			c.resolveAmbientBehaviorLocked(now)
		}
	} else if c.timedDuration == 0 && !c.mascDragging && !c.dragging && !c.debugHoldBehavior && c.currBehavior != BehaviorHeadpat {
		if c.sleepReturnActive {
			c.sleepReturnElapsed += dt
			c.setBehaviorLocked(BehaviorWalkFly, 0.22)
			if c.sleepReturnElapsed >= walkReturnSec {
				c.sleepReturnActive = false
				c.hasCustomPos = false
				c.customPosX = 0
				c.customPosY = 0
				c.seatedOnPouf = true
				c.walkFaceLeft = c.cfg.FaceLeft
				c.resolveAmbientBehaviorLocked(now)
			}
		} else {
			// When dragged away from home and bedtime approaches, smoothly fly back to the home pouf to sleep!
			sleepReturnAt := c.cfg.IdleSleepTimeout - 3*time.Second
			if minAt := c.cfg.IdleYawnTimeout + 2*time.Second; sleepReturnAt < minAt {
				sleepReturnAt = minAt
			}
			if c.walkStage == walkNone && c.state == StateIdle && c.hasCustomPos && !c.manualSeat && c.hasWorkspace &&
				!c.privacyMode && !c.serverSelectActive &&
				now.Sub(c.lastUserInputAt) >= sleepReturnAt {
				fromX, fromY, _ := c.resolvePositionLocked(sz)
				toX, toY := c.safeBounds.ClampBox(c.homeBounds.MinX+c.poufOffsetDp, c.homeBounds.MinY, sz, sz)
				if math.Hypot(float64(toX-fromX), float64(toY-fromY)) >= 8 {
					c.clearTransientLocked()
					c.abortWalkLocked()
					c.sleepReturnActive = true
					c.sleepReturnElapsed = 0
					c.sleepReturnFromX = fromX
					c.sleepReturnFromY = fromY
					c.sleepReturnToX = toX
					c.sleepReturnToY = toY
					c.walkFaceLeft = toX < fromX
					c.setBehaviorLocked(BehaviorWalkFly, 0.24)
				} else {
					c.hasCustomPos = false
					c.customPosX = 0
					c.customPosY = 0
					c.seatedOnPouf = true
					c.resolveAmbientBehaviorLocked(now)
				}
			}
			if !c.sleepReturnActive {
				// Launch autonomous actions reliably on schedule (NEVER starved by pointer movement across the window!).
				if c.walkStage == walkNone &&
					!c.nextWalkAt.IsZero() &&
					!now.Before(c.nextWalkAt) &&
					(c.state == StateConnected || c.state == StateIdle) &&
					c.currBehavior != BehaviorCurledSleep && c.currBehavior != BehaviorSleep {
					if !c.launchAutonomousActionLocked(now) {
						c.scheduleNextWalkLocked(now)
					}
				}
				if c.walkStage != walkNone {
					c.stepWalkLocked(dt, now)
				} else if c.timedDuration == 0 {
					c.resolveAmbientBehaviorLocked(now)
				}
			}
		}
	}

	posX, posY, _ := c.resolvePositionLocked(sz)
	if !c.hasPrevWorld {
		c.prevWorldPosX, c.prevWorldPosY = posX, posY
		c.hasPrevWorld = true
	}
	vx := clampf((posX-c.prevWorldPosX)/dt, -1800, 1800)
	vy := clampf((posY-c.prevWorldPosY)/dt, -1800, 1800)
	ax := clampf((vx-c.bodyVelDp.X)/dt, -6500, 6500)
	ay := clampf((vy-c.bodyVelDp.Y)/dt, -6500, 6500)
	c.bodyVelDp = Vec2{X: c.bodyVelDp.X*0.7 + vx*0.3, Y: c.bodyVelDp.Y*0.7 + vy*0.3}
	c.bodyAccelDp = Vec2{X: c.bodyAccelDp.X*0.75 + ax*0.25, Y: c.bodyAccelDp.Y*0.75 + ay*0.25}
	c.prevWorldPosX, c.prevWorldPosY = posX, posY

	if c.hasWindowPtr && c.currBehavior != BehaviorSleep && c.currBehavior != BehaviorCurledSleep {
		c.updateGazeFromWindowPointerLocked(c.windowPtrDp)
	}

	allowAutoGaze := normalizeFreq(c.cfg.AutonomousFreq) != FreqNever
	sleeping := c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep || c.currBehavior == BehaviorRestLie
	c.gaze.StepFixed(dt, allowAutoGaze, sleeping)

	faceLeft := c.cfg.FaceLeft
	if c.walkStage != walkNone || c.sleepReturnActive {
		faceLeft = c.walkFaceLeft
	}
	mirror := ShouldMirrorX(c.rig, faceLeft)

	ikReq := EvaluateClip(c.rig, ClipEvalParams{
		Behavior:       c.currBehavior,
		MirrorX:        mirror,
		Elapsed:        c.behaviorElapsed,
		Phase:          c.physics.Phase,
		TrafficWind:    c.trafficWind,
		ReducedMotion:  false,
		PokeVariant:    c.pokeVariant,
		HeadpatActive:  c.currBehavior == BehaviorHeadpat,
		SeatedOnPouf:   c.seatedOnPouf,
		AtHomePouf:     c.isInHeaderLocked(),
		DragBodySwing:  c.physics.DragBody.Value,
		DragLegSwing:   c.physics.DragLegs.Value,
		HairLSwing:     c.physics.HairL.Value,
		HairRSwing:     c.physics.HairR.Value,
		BangsSwing:     c.physics.Bangs.Value,
		CloakHemSwing:  c.physics.CloakHem.Value,
		CloakBackSwing: c.physics.CloakBack.Value,
		GlobeAlpha:     c.globeAlpha,
		GlobeOrbit:     c.globeOrbit,
	}, &c.targetPose)

	blendT := float32(1.0)
	if c.blendDuration > 0.001 && c.blendElapsed < c.blendDuration {
		blendT = smoothstep(c.blendElapsed / c.blendDuration)
	}
	BlendPose(&c.currPose, &c.blendFromPose, &c.targetPose, blendT)

	gazeStrength := float32(1.0)
	if c.currBehavior == BehaviorSleep || c.currBehavior == BehaviorCurledSleep {
		gazeStrength = 0
	} else if c.currBehavior == BehaviorRestLie {
		gazeStrength = 0.25
	}
	c.gaze.ApplyToPose(c.rig, &c.currPose, gazeStrength)
	// Extra cozy gentle torso follow when seated on pouf!
	if (c.currBehavior == BehaviorPoufSit || c.currBehavior == BehaviorWarmMug) && c.rig.IdxTorso >= 0 {
		c.currPose.Bones[c.rig.IdxTorso].RotRad += clampf(c.gaze.TorsoX*0.045, -0.08, 0.08)
	}
	ClampJointLimits(c.rig, &c.currPose)

	c.worldMats = SolveFK(c.rig, &c.currPose, mirror, c.worldMats)

	c.applyLivePanelIKOverridesLocked(&ikReq, sz, posY)
	if ikReq.HandL.Active {
		SolveTwoBoneIK(c.rig, &c.currPose, mirror, c.rig.IdxShoulderL, c.rig.IdxElbowL, c.rig.IdxHandL, c.orientIKTargetLocked(ikReq.HandL, mirror), c.worldMats)
	}
	if ikReq.HandR.Active {
		SolveTwoBoneIK(c.rig, &c.currPose, mirror, c.rig.IdxShoulderR, c.rig.IdxElbowR, c.rig.IdxHandR, c.orientIKTargetLocked(ikReq.HandR, mirror), c.worldMats)
	}
	c.lastIKHandLW = ikReq.HandL.Weight
	c.lastIKHandRW = ikReq.HandR.Weight

	colL, colR := c.collarAnchorsLocked()
	headCenter, headRad := c.headExclusionLocked()
	facingSign := float32(1)
	if mirror {
		facingSign = -1
	}

	windX := float32(0)
	windY := float32(0)
	if c.currBehavior == BehaviorConnecting || c.currBehavior == BehaviorWalkFly {
		windX = -facingSign * (240.0 + 90.0*c.trafficWind)
		windY = -35.0
	} else {
		windX = -facingSign * (24.0 + 135.0*c.trafficWind)
	}

	dpToCanvas := c.rig.Spec.CanvasWidth / maxf(48, sz)
	bodyAccelCanvas := Vec2{
		X: clampf(c.bodyAccelDp.X*dpToCanvas*0.28, -950, 950),
		Y: clampf(c.bodyAccelDp.Y*dpToCanvas*0.24, -750, 750),
	}

	poufSquishTarget := float32(0)
	if c.seatedOnPouf && c.isInHeaderLocked() {
		poufSquishTarget = 0.05
	}

	c.physics.StepFixed(dt, PhysicsStepInput{
		CollarL:          colL,
		CollarR:          colR,
		HeadCenter:       headCenter,
		HeadRadius:       headRad,
		Wind:             Vec2{X: windX, Y: windY},
		BodyAccel:        bodyAccelCanvas,
		FacingSign:       facingSign,
		Dragging:         c.mascDragging || c.dragging || c.currBehavior == BehaviorDrag,
		WrapScarfInward:  c.currPose.WrapScarfInward,
		PoufSquishTarget: poufSquishTarget,
	})
}

func (c *ShorohController) applyLivePanelIKOverridesLocked(ik *ClipIKRequests, sz, posY float32) {
	if c.currBehavior == BehaviorGlobe && c.rig.IdxGlobe >= 0 && c.rig.IdxGlobe < len(c.worldMats) {
		gx, gy := c.worldMats[c.rig.IdxGlobe].Apply(0, 0)
		if ShouldMirrorX(c.rig, c.resolvedFaceL) {
			gx = c.rig.Spec.CanvasWidth - gx
		}
		if ik.HandL.Active {
			ik.HandL.TargetX = gx - 24
			ik.HandL.TargetY = gy + 42
		}
		if ik.HandR.Active {
			ik.HandR.TargetX = gx - 50
			ik.HandR.TargetY = gy - 8
		}
	}
	if c.walkHasPanel && c.currBehavior == BehaviorWalkHangPullUp {
		c2b := ComputeCanvasToBoxTransform(c.rig, int(math.Round(float64(maxf(48, sz)))))
		if inv, ok := c2b.Invert(); ok {
			_, ledgeCanvasY := inv.Apply(sz*0.5, c.walkPanelRect.MinY-posY)
			ledgeCanvasY = clampf(ledgeCanvasY, 70, 460)
			if ik.HandL.Active {
				ik.HandL.TargetY = ledgeCanvasY
				ik.HandL.Weight *= c.ikAnchorWeight
			}
			if ik.HandR.Active {
				ik.HandR.TargetY = ledgeCanvasY
				ik.HandR.Weight *= c.ikAnchorWeight
			}
		}
	}
}

func (c *ShorohController) orientIKTargetLocked(t IKTarget, mirror bool) IKTarget {
	if mirror {
		t.TargetX = c.rig.Spec.CanvasWidth - t.TargetX
		t.BendDir = -t.BendDir
	}
	return t
}

func (c *ShorohController) resolveAmbientBehaviorLocked(now time.Time) {
	if c.privacyMode {
		c.setBehaviorLocked(BehaviorHideHood, 0.26)
		return
	}
	if c.serverSearchActive {
		c.setBehaviorLocked(BehaviorServerSearch, 0.24)
		return
	}
	if c.serverSelectActive {
		c.setBehaviorLocked(BehaviorGlobe, 0.24)
		return
	}
	idleDur := now.Sub(c.lastUserInputAt)
	if c.manualSeat {
		switch {
		case c.state == StateIdle && idleDur >= c.cfg.IdleSleepTimeout:
			c.setBehaviorLocked(BehaviorCurledSleep, 0.30)
		case c.state == StateIdle && idleDur >= c.cfg.IdleYawnTimeout+10*time.Second:
			c.setBehaviorLocked(BehaviorRestLie, 0.28)
		case c.state == StateIdle && idleDur >= c.cfg.IdleYawnTimeout && idleDur < c.cfg.IdleYawnTimeout+2000*time.Millisecond:
			c.setBehaviorLocked(BehaviorYawn, 0.24)
		default:
			c.setBehaviorLocked(BehaviorPoufSit, 0.36)
		}
		return
	}
	switch c.state {
	case StateConnecting:
		c.setBehaviorLocked(BehaviorConnecting, 0.22)
	case StateDisconnecting:
		c.setBehaviorLocked(BehaviorBrake, 0.22)
	case StateFailed:
		c.setBehaviorLocked(BehaviorError, 0.24)
	case StateConnected:
		// When stably connected in background for >= 18s in home header, enjoy a warm steaming mug on the pouf!
		if c.seatedOnPouf {
			if now.Sub(c.stateSince) >= 18*time.Second && c.isInHeaderLocked() {
				c.setBehaviorLocked(BehaviorWarmMug, 0.28)
			} else {
				c.setBehaviorLocked(BehaviorPoufSit, 0.26)
			}
			return
		}
		if now.Sub(c.stateSince) >= 24*time.Second && now.Sub(c.lastActiveAt) >= 18*time.Second && c.isInHeaderLocked() {
			c.seatedOnPouf = true
			c.setBehaviorLocked(BehaviorWarmMug, 0.30)
			return
		}
		c.setBehaviorLocked(BehaviorIdle, 0.24)
	default: // StateIdle
		switch {
		case idleDur >= c.cfg.IdleSleepTimeout:
			c.setBehaviorLocked(BehaviorCurledSleep, 0.30)
		case idleDur >= c.cfg.IdleYawnTimeout+10*time.Second:
			c.setBehaviorLocked(BehaviorRestLie, 0.28)
		case idleDur >= c.cfg.IdleYawnTimeout+2000*time.Millisecond:
			if c.isInHeaderLocked() {
				c.setBehaviorLocked(BehaviorPoufSit, 0.28)
			} else {
				c.setBehaviorLocked(BehaviorSitDangle, 0.26)
			}
		case idleDur >= c.cfg.IdleYawnTimeout:
			c.setBehaviorLocked(BehaviorYawn, 0.24)
		default:
			if !c.hasProfile {
				c.setBehaviorLocked(BehaviorNoProfile, 0.24)
			} else if c.seatedOnPouf && c.isInHeaderLocked() {
				c.setBehaviorLocked(BehaviorPoufSit, 0.26)
			} else {
				c.setBehaviorLocked(BehaviorIdle, 0.24)
			}
		}
	}
}

func (c *ShorohController) evaluateStaticPoseLocked() {
	mirror := ShouldMirrorX(c.rig, c.resolvedFaceL)
	EvaluateClip(c.rig, ClipEvalParams{
		Behavior:      c.currBehavior,
		MirrorX:       mirror,
		SeatedOnPouf:  c.seatedOnPouf,
		AtHomePouf:    c.isInHeaderLocked(),
		Elapsed:       0.5,
		Phase:         0,
		ReducedMotion: true,
		GlobeAlpha:    c.globeAlpha,
		GlobeOrbit:    0.4,
	}, &c.currPose)
	c.worldMats = SolveFK(c.rig, &c.currPose, mirror, c.worldMats)
	colL, colR := c.collarAnchorsLocked()
	facingSign := float32(1)
	if mirror {
		facingSign = -1
	}
	c.physics.ScarfL.ResetAt(colL, facingSign)
	c.physics.ScarfR.ResetAt(colR, facingSign)
	c.syncRenderStateLocked(false)
}

func (c *ShorohController) collarAnchorsLocked() (Vec2, Vec2) {
	var left, right Vec2
	hasL, hasR := false, false
	if len(c.rig.ScarfLIdx) > 0 && c.rig.ScarfLIdx[0] < len(c.worldMats) {
		x, y := c.worldMats[c.rig.ScarfLIdx[0]].Apply(0, 0)
		left = Vec2{X: x, Y: y}
		hasL = true
	}
	if len(c.rig.ScarfRIdx) > 0 && c.rig.ScarfRIdx[0] < len(c.worldMats) {
		x, y := c.worldMats[c.rig.ScarfRIdx[0]].Apply(0, 0)
		right = Vec2{X: x, Y: y}
		hasR = true
	}
	if hasL && hasR {
		return left, right
	}
	if c.rig.IdxCollar >= 0 && c.rig.IdxCollar < len(c.worldMats) {
		m := c.worldMats[c.rig.IdxCollar]
		lx, ly := m.Apply(-28, 8)
		rx, ry := m.Apply(28, 8)
		return Vec2{X: lx, Y: ly}, Vec2{X: rx, Y: ry}
	}
	cx := c.rig.Spec.CanvasWidth * 0.5
	return Vec2{X: cx - 28, Y: 205}, Vec2{X: cx + 28, Y: 205}
}

func (c *ShorohController) headExclusionLocked() (Vec2, float32) {
	if c.rig.IdxHead >= 0 && c.rig.IdxHead < len(c.worldMats) {
		fm := c.rig.Spec.FaceMask
		hx, hy := c.worldMats[c.rig.IdxHead].Apply(fm.CenterX, fm.CenterY)
		rad := maxf(fm.Width, fm.Height) * 0.56
		return Vec2{X: hx, Y: hy}, rad
	}
	return Vec2{X: c.rig.Spec.CanvasWidth * 0.5, Y: 140}, 58
}

func (c *ShorohController) syncRenderStateLocked(lightTheme bool) {
	c.renderState.Rig = c.rig
	c.renderState.Pose.CopyFrom(&c.currPose)
	if len(c.renderState.World) != len(c.worldMats) {
		c.renderState.World = make([]Mat2D, len(c.worldMats))
	}
	copy(c.renderState.World, c.worldMats)
	if len(c.renderState.ScarfL) != len(c.physics.ScarfL.RenderPos) {
		c.renderState.ScarfL = make([]Vec2, len(c.physics.ScarfL.RenderPos))
	}
	copy(c.renderState.ScarfL, c.physics.ScarfL.RenderPos)
	if len(c.renderState.ScarfR) != len(c.physics.ScarfR.RenderPos) {
		c.renderState.ScarfR = make([]Vec2, len(c.physics.ScarfR.RenderPos))
	}
	copy(c.renderState.ScarfR, c.physics.ScarfR.RenderPos)
	c.renderState.Phase = c.physics.Phase
	c.renderState.PoufSquish = c.physics.PoufSquish.RenderVal
	c.renderState.FaceLeft = c.resolvedFaceL
	c.renderState.MirrorX = ShouldMirrorX(c.rig, c.resolvedFaceL)
	c.renderState.AtHomePouf = c.isInHeaderLocked()
	c.renderState.LightTheme = lightTheme
	c.renderState.GlobeAlpha = c.globeAlpha
	c.renderState.EyeLidDarkCol = color.NRGBA{R: 0x16, G: 0x13, B: 0x12, A: 0xFF}
}

func (c *ShorohController) buildSnapshotLocked(posX, posY float32, hasOv, animating bool) Snapshot {
	blend := float32(1.0)
	if c.blendDuration > 0.001 && c.blendElapsed < c.blendDuration {
		blend = smoothstep(c.blendElapsed / c.blendDuration)
	}
	var rootY float32
	if c.rig.IdxRoot >= 0 && c.rig.IdxRoot < len(c.currPose.Bones) {
		rootY = c.currPose.Bones[c.rig.IdxRoot].DY
	}
	return Snapshot{
		Enabled:       true,
		Behavior:      c.currBehavior,
		Pose:          behaviorToLegacyPose(c.currBehavior),
		PrevPose:      behaviorToLegacyPose(c.prevBehavior),
		Blend:         blend,
		OffsetYDp:     rootY * 0.25,
		PosXDp:        posX,
		PosYDp:        posY,
		HasOverlayPos: hasOv,
		Roaming:       c.walkStage != walkNone,
		SeatedOnPouf:  c.isInHeaderLocked() && (c.seatedOnPouf || c.currBehavior.IsSeatedOnPouf()),
		FaceLeft:      c.resolvedFaceL,
		TiltRadians:   c.physics.DragBody.RenderVal,
		ScarfSway:     clampf(c.physics.CloakHem.RenderVal*2.0, -1, 1),
		EyeGazeX:      c.gaze.EyeX,
		EyeGazeY:      c.gaze.EyeY,
		HeadGazeX:     c.gaze.HeadX,
		HeadGazeY:     c.gaze.HeadY,
		TorsoGazeX:    c.gaze.TorsoX,
		TorsoGazeY:    c.gaze.TorsoY,
		EyelidClose:   c.currPose.EyelidClose,
		GlobeAlpha:    c.globeAlpha,
		SparkleAlpha:  c.currPose.SparkleAlpha,
		MugAlpha:      c.currPose.MugAlpha,
		LoupeAlpha:    c.currPose.LoupeAlpha,
		Animating:     animating,
	}
}

func (c *ShorohController) RenderStateCopy() RenderState {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := RenderState{
		Rig:           c.renderState.Rig,
		Phase:         c.renderState.Phase,
		PoufSquish:    c.renderState.PoufSquish,
		FaceLeft:      c.renderState.FaceLeft,
		LightTheme:    c.renderState.LightTheme,
		MirrorX:       c.renderState.MirrorX,
		AtHomePouf:    c.renderState.AtHomePouf,
		GlobeAlpha:    c.renderState.GlobeAlpha,
		EyeLidDarkCol: c.renderState.EyeLidDarkCol,
		World:         append([]Mat2D(nil), c.renderState.World...),
		ScarfL:        append([]Vec2(nil), c.renderState.ScarfL...),
		ScarfR:        append([]Vec2(nil), c.renderState.ScarfR...),
	}
	cp.Pose.CopyFrom(&c.renderState.Pose)
	return cp
}

func (c *ShorohController) Metrics() FrameMetrics {
	c.mu.Lock()
	defer c.mu.Unlock()
	return FrameMetrics{
		FromAtlas:     c.rig.FromAtlas,
		BoneCount:     len(c.rig.Spec.Bones),
		PartCount:     len(c.rig.Parts),
		PhysicsSteps:  c.physics.TotalSteps,
		Behavior:      c.currBehavior,
		EyeGazeX:      c.gaze.EyeX,
		EyeGazeY:      c.gaze.EyeY,
		HeadGazeX:     c.gaze.HeadX,
		HeadGazeY:     c.gaze.HeadY,
		TorsoGazeX:    c.gaze.TorsoX,
		TorsoGazeY:    c.gaze.TorsoY,
		IKHandLWeight: c.lastIKHandLW,
		IKHandRWeight: c.lastIKHandRW,
		GlobeAlpha:    c.globeAlpha,
		Animating:     c.cfg.Enabled && !c.inBackground && !c.motionSuppressedLocked(),
	}
}

// --- Gio Rendering Entry Points ---

func (c *ShorohController) Draw(gtx layout.Context, size unit.Dp, now time.Time) (layout.Dimensions, bool) {
	return c.DrawWithTheme(gtx, size, now, false)
}

func (c *ShorohController) DrawWithTheme(gtx layout.Context, size unit.Dp, now time.Time, lightTheme bool) (layout.Dimensions, bool) {
	return c.DrawWithOptions(gtx, DrawOptions{
		Size:       size,
		Now:        now,
		LightTheme: lightTheme,
	})
}

func (c *ShorohController) DrawWithOptions(gtx layout.Context, opts DrawOptions) (layout.Dimensions, bool) {
	now := opts.Now
	if now.IsZero() {
		now = gtx.Now
	}
	size := opts.Size
	if size <= 0 {
		size = theme.OverviewShorohSize
	}

	snap := c.Step(now)
	if !snap.Enabled {
		return layout.Dimensions{}, false
	}

	px := max(1, gtx.Dp(size))
	origin := image.Point{}
	if !opts.Bounds.Empty() {
		origin = opts.Bounds.Min
		px = max(1, min(opts.Bounds.Dx(), opts.Bounds.Dy()))
	}
	if origin != (image.Point{}) {
		defer op.Offset(origin).Push(gtx.Ops).Pop()
	}

	box := image.Rectangle{Max: image.Pt(px, px)}
	defer clip.Rect(box).Push(gtx.Ops).Pop()

	c.mu.Lock()
	c.renderState.LightTheme = opts.LightTheme
	rs := RenderState{
		Rig:           c.renderState.Rig,
		Phase:         c.renderState.Phase,
		PoufSquish:    c.renderState.PoufSquish,
		FaceLeft:      c.renderState.FaceLeft,
		LightTheme:    opts.LightTheme,
		MirrorX:       c.renderState.MirrorX,
		AtHomePouf:    c.renderState.AtHomePouf,
		GlobeAlpha:    c.renderState.GlobeAlpha,
		EyeLidDarkCol: c.renderState.EyeLidDarkCol,
		World:         append([]Mat2D(nil), c.renderState.World...),
		ScarfL:        append([]Vec2(nil), c.renderState.ScarfL...),
		ScarfR:        append([]Vec2(nil), c.renderState.ScarfR...),
	}
	rs.Pose.CopyFrom(&c.renderState.Pose)
	c.mu.Unlock()

	DrawRig(gtx.Ops, &rs, px)

	if snap.Animating {
		gtx.Execute(op.InvalidateCmd{At: now.Add(activeFrameStep)})
	}

	return layout.Dimensions{Size: image.Pt(px, px)}, snap.Animating
}

// DrawPreview renders a clean, upright, distortion-free Settings preview mascot using an
// isolated preview state (never corrupted by Overview workspace coordinates, roaming, or sleep!).
// localPtrDp (optional) is in [0..sizeDp] local to the preview box.
func (c *ShorohController) DrawPreview(gtx layout.Context, size unit.Dp, now time.Time, lightTheme bool, localPtrDp *f32.Point) (layout.Dimensions, bool) {
	if now.IsZero() {
		now = gtx.Now
	}
	if size <= 0 {
		size = 148
	}
	c.mu.Lock()
	enabled := c.cfg.Enabled
	reduced := c.motionSuppressedLocked()
	interactive := c.cfg.Interactive
	freq := c.cfg.AutonomousFreq
	bg := c.inBackground
	rig := c.rig
	if c.previewCtrl == nil {
		pCfg := DefaultConfig()
		pCfg.RoamOutsideHeader = false
		pCfg.AutonomousFreq = freq
		pCfg.FaceLeft = true
		pCfg.DefaultSizeDp = float32(size)
		c.previewCtrl = NewControllerWithRig(rig, pCfg)
	}
	pc := c.previewCtrl
	c.mu.Unlock()

	if !enabled {
		return layout.Dimensions{}, false
	}

	szDp := float32(size)
	pc.SetEnabled(true)
	pc.SetAutonomousFreq(freq)
	pc.SetHasProfile(false, now)
	pc.SetReducedMotion(reduced)
	pc.SetInteractive(interactive)
	pc.SetBackground(bg)
	pc.SetWorkspaceBounds(RectDp{MinX: 0, MinY: 0, MaxX: szDp, MaxY: szDp}, RectDp{MinX: 0, MinY: 0, MaxX: szDp, MaxY: szDp})
	if localPtrDp != nil && interactive {
		pc.OnWindowPointerMove(*localPtrDp, now)
	} else {
		pc.OnWindowPointerLeave(now)
	}

	px := max(1, gtx.Dp(size))
	pc.DrawPoufPx(gtx.Ops, image.Rect(0, 0, px, px), lightTheme)
	return pc.DrawWithTheme(gtx, size, now, lightTheme)
}

func clampf(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minf(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
