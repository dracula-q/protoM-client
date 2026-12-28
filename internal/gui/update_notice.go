package gui

import (
	"fmt"
	"image"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/updater"
)

// Non-modal top update notice timings/sizing. The notice slides down + fades in,
// stays visible for ~8 seconds (including a short exit) and then hides by itself.
const (
	updateNoticeDisplayDuration = 8 * time.Second
	updateNoticeEnterDuration   = 260 * time.Millisecond
	updateNoticeExitDuration    = 200 * time.Millisecond
	updateNoticeSlideDp         = 10
	updateNoticeMaxWidthDp      = 620
	updateNoticeActionHeightDp  = 36
	updateNoticeRadiusDp        = 14
)

type updateNoticePhase uint8

const (
	updateNoticeHidden updateNoticePhase = iota
	updateNoticeEntering
	updateNoticeVisible
	updateNoticeLeaving
)

// updateNoticeState holds the non-modal top update banner. Frame-owned fields
// are only touched while UI.frameMu is held during Layout; async download result
// fields (pending*) are guarded by UI.asyncMu.
type updateNoticeState struct {
	// Session deduplication: a given version is offered at most once per run.
	shownVersions     map[string]bool
	dismissedVersions map[string]bool

	// Frame-owned display state.
	phase        updateNoticePhase
	release      updater.ReleaseInfo
	versionKey   string
	versionLabel string
	phaseStart   time.Time
	hideAt       time.Time
	installing   bool
	installed    bool

	// Frame-owned widgets and recorded geometry (geometry is also used by tests).
	installBtn  widget.Clickable
	restartBtn  widget.Clickable
	dismissBtn  widget.Clickable
	surfaceTag  struct{}
	cardRect    image.Rectangle
	installRect image.Rectangle
	restartRect image.Rectangle
	dismissRect image.Rectangle

	// Async download completion hand-off from the worker goroutine (guarded by UI.asyncMu).
	pendingResult bool
	pendingOK     bool
	pendingKey    string
}

func (u *UI) updateReducedMotion() bool {
	return u.ReducedMotion || u.prefs.Shoroh.ReducedMotion
}

// updateNoticeVersionKey returns a stable comparison key ("v1.2.0" == "1.2.0").
func updateNoticeVersionKey(v string) string {
	clean := sanitizeUpdateNoticeVersionToken(v)
	clean = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(clean), "v"))
	if clean == "" {
		clean = "release"
	}
	return clean
}

// sanitizeUpdateNoticeVersionToken keeps only version-like characters so a
// malformed manifest can never inject URLs, tokens, or control/newline text
// into the notice.
func sanitizeUpdateNoticeVersionToken(v string) string {
	// Version tags never contain whitespace or URL/query separators. Cut at the
	// first such character so trailing notes/URLs/tokens cannot enter the notice.
	v = strings.TrimSpace(v)
	if i := strings.IndexAny(v, " \t\r\n/\\?#&=@:\x00"); i >= 0 {
		v = v[:i]
	}
	var b strings.Builder
	for _, r := range v {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '+' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// updateNoticeVersionLabel returns the bounded, display-ready version label.
func updateNoticeVersionLabel(v string) string {
	clean := sanitizeUpdateNoticeVersionToken(v)
	if clean == "" {
		return "—"
	}
	out := displayVersion(clean)
	const maxRunes = 28
	if utf8.RuneCountInString(out) > maxRunes {
		runes := []rune(out)
		out = string(runes[:maxRunes-1]) + "…"
	}
	return out
}

func (u *UI) hideUpdateNotice() {
	n := &u.updateNotice
	n.phase = updateNoticeHidden
	n.release = updater.ReleaseInfo{}
	n.versionKey = ""
	n.versionLabel = ""
	n.phaseStart = time.Time{}
	n.hideAt = time.Time{}
	n.installing = false
	n.installed = false
	n.cardRect = image.Rectangle{}
	n.installRect = image.Rectangle{}
	n.restartRect = image.Rectangle{}
	n.dismissRect = image.Rectangle{}
}

func (u *UI) showUpdateNotice(rel updater.ReleaseInfo, key string, now time.Time, reduced bool) {
	n := &u.updateNotice
	if n.shownVersions == nil {
		n.shownVersions = make(map[string]bool)
	}
	n.shownVersions[key] = true
	n.release = rel
	n.versionKey = key
	n.versionLabel = updateNoticeVersionLabel(rel.Version)
	n.installed = false
	n.installing = false
	n.phaseStart = now
	n.hideAt = now.Add(updateNoticeDisplayDuration)
	if reduced {
		n.phase = updateNoticeVisible
	} else {
		n.phase = updateNoticeEntering
	}
}

// syncUpdateNotice advances timers, enforces auto_update_check/skipped/release
// state, and triggers the notice once for each newly available version when the
// window can actually present it (canTrigger is false for zero-size/minimized frames).
func (u *UI) syncUpdateNotice(now time.Time, canTrigger bool) (animating bool) {
	n := &u.updateNotice
	reduced := u.updateReducedMotion()

	// An active notice must still correspond to an allowed available update.
	if n.phase != updateNoticeHidden {
		rel := u.availableUpdate()
		allowed := u.prefs.AutoUpdateCheck && rel != nil && rel.UpdateAvailable &&
			updateNoticeVersionKey(rel.Version) == n.versionKey
		if !allowed {
			u.hideUpdateNotice()
		}
	}

	if n.phase != updateNoticeHidden {
		if reduced {
			switch n.phase {
			case updateNoticeEntering:
				n.phase = updateNoticeVisible
			case updateNoticeLeaving:
				u.hideUpdateNotice()
			}
		} else {
			switch n.phase {
			case updateNoticeEntering:
				if now.Sub(n.phaseStart) >= updateNoticeEnterDuration {
					n.phase = updateNoticeVisible
				}
			case updateNoticeLeaving:
				if now.Sub(n.phaseStart) >= updateNoticeExitDuration {
					u.hideUpdateNotice()
				}
			}
		}
		if n.phase == updateNoticeVisible && !n.installing && !u.updateDownloading() &&
			!n.hideAt.IsZero() && !now.Before(n.hideAt) {
			if reduced {
				u.hideUpdateNotice()
			} else {
				n.phase = updateNoticeLeaving
				n.phaseStart = now
				n.hideAt = time.Time{}
			}
		}
	}

	// Trigger only for a new, not-yet-shown version while automatic checks are on
	// and the window has a real viewport. Marking it shown while minimized or
	// zero-sized would consume the one-shot notice before the user could see it.
	if canTrigger && n.phase == updateNoticeHidden && u.prefs.AutoUpdateCheck {
		if rel := u.availableUpdate(); rel != nil && rel.UpdateAvailable {
			key := updateNoticeVersionKey(rel.Version)
			if !n.shownVersions[key] {
				u.showUpdateNotice(*rel, key, now, reduced)
			}
		}
	}

	return !reduced && (n.phase == updateNoticeEntering || n.phase == updateNoticeLeaving)
}

// updateNoticeWakeTime returns the wall-clock auto-hide deadline when the
// notice is static/visible, or zero when no timer should be scheduled.
func (u *UI) updateNoticeWakeTime() time.Time {
	n := &u.updateNotice
	if n.phase == updateNoticeVisible && !n.installing && !u.updateDownloading() && !n.hideAt.IsZero() {
		return n.hideAt
	}
	return time.Time{}
}

func (u *UI) drainUpdateNoticeAsync(now time.Time) {
	u.asyncMu.Lock()
	pending := u.updateNotice.pendingResult
	ok := u.updateNotice.pendingOK
	key := u.updateNotice.pendingKey
	if pending {
		u.updateNotice.pendingResult = false
		u.updateNotice.pendingOK = false
		u.updateNotice.pendingKey = ""
	}
	u.asyncMu.Unlock()
	if !pending {
		return
	}
	n := &u.updateNotice
	active := n.phase != updateNoticeHidden && n.versionKey == key
	if active {
		n.installing = false
		n.installed = ok
		n.hideAt = now.Add(updateNoticeDisplayDuration)
		if ok && n.phase == updateNoticeLeaving {
			// Installation finished while fading out: keep the result actionable.
			n.phase = updateNoticeVisible
			n.phaseStart = now
		}
		return
	}
	if ok {
		// The user dismissed the notice while the verified install was running.
		u.showToast(now, u.t("toast.updateInstalledApply"))
	}
}

func (u *UI) startUpdateNoticeInstall(now time.Time) {
	n := &u.updateNotice
	rel := n.release
	key := n.versionKey
	if !rel.Installable() || n.installed || n.installing || u.updateDownloading() {
		return
	}
	loc := u.loc
	started := u.downloadAndApplyUpdateAsync(&rel, func(err error) {
		u.asyncMu.Lock()
		u.updateNotice.pendingResult = true
		u.updateNotice.pendingOK = err == nil
		u.updateNotice.pendingKey = key
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(loc.T("toast.updateFailed"))
		}
		u.invalidate()
	})
	if started {
		n.installing = true
		n.installed = false
		if n.phase == updateNoticeLeaving {
			n.phase = updateNoticeVisible
			n.phaseStart = now
		}
		n.hideAt = now.Add(updateNoticeDisplayDuration)
	}
}

func (u *UI) handleUpdateNoticeClicks(gtx layout.Context) {
	n := &u.updateNotice
	if n.phase != updateNoticeVisible {
		return
	}
	if n.dismissBtn.Clicked(gtx) {
		if n.dismissedVersions == nil {
			n.dismissedVersions = make(map[string]bool)
		}
		n.dismissedVersions[n.versionKey] = true
		u.hideUpdateNotice()
		return
	}
	if n.installed {
		if u.onRestart != nil && n.restartBtn.Clicked(gtx) {
			fn := u.onRestart
			u.hideUpdateNotice()
			go fn()
		}
		return
	}
	if !n.release.Installable() || n.installing || u.updateDownloading() {
		return
	}
	if n.installBtn.Clicked(gtx) {
		u.startUpdateNoticeInstall(gtx.Now)
	}
}

// updateNoticeTextView returns localized title/body/action text for the
// current notice state. It never includes URLs, errors, or tokens.
func (u *UI) updateNoticeTextView() (title, body, action string, showAction, restart, actionEnabled bool) {
	n := &u.updateNotice
	ver := n.versionLabel
	if ver == "" {
		ver = "—"
	}
	if n.installed {
		title = u.t("notice.installedTitle")
		body = u.tf("notice.installedBody", ver)
		if u.onRestart != nil {
			return title, body, u.t("notice.restart"), true, true, true
		}
		return title, body, "", false, false, false
	}
	title = u.t("notice.updateTitle")
	body = u.tf("notice.updateBody", ver)
	if !n.release.Installable() {
		return title, u.t("notice.noAsset"), "", false, false, false
	}
	if n.installing {
		done, total := u.updateDownloadProgress()
		label := u.t("notice.downloading")
		if total > 0 {
			pct := int(float64(done) / float64(total) * 100)
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			label = fmt.Sprintf("%s %d%%", label, pct)
		}
		return title, body, label, true, false, false
	}
	enabled := !u.updateDownloading()
	return title, body, u.t("notice.install"), true, false, enabled
}

// layoutUpdateNotice draws the non-modal top notice and processes its controls.
// It returns true while an enter/exit animation needs the next frame; when the
// notice is simply visible, updateNoticeWakeTime supplies the auto-hide wake.
func (u *UI) layoutUpdateNotice(gtx layout.Context) (animating bool) {
	now := gtx.Now
	n := &u.updateNotice
	winW := gtx.Constraints.Max.X
	winH := gtx.Constraints.Max.Y
	canTrigger := winW > 0 && winH > 0 && u.chrome.windowMode != app.Minimized

	u.drainUpdateNoticeAsync(now)
	if canTrigger {
		u.handleUpdateNoticeClicks(gtx)
	}
	animating = u.syncUpdateNotice(now, canTrigger)
	if n.phase == updateNoticeHidden {
		return false
	}

	reduced := u.updateReducedMotion()
	progress := float32(1)
	slide := float32(0)
	switch n.phase {
	case updateNoticeEntering:
		if reduced {
			progress = 1
		} else {
			elapsed := now.Sub(n.phaseStart)
			if elapsed < 0 {
				elapsed = 0
			}
			t := float32(elapsed) / float32(updateNoticeEnterDuration)
			if t > 1 {
				t = 1
			}
			progress = theme.EaseEnter(t)
			slide = 1 - progress
		}
	case updateNoticeLeaving:
		if reduced {
			progress = 0
		} else {
			elapsed := now.Sub(n.phaseStart)
			if elapsed < 0 {
				elapsed = 0
			}
			t := float32(elapsed) / float32(updateNoticeExitDuration)
			if t > 1 {
				t = 1
			}
			progress = 1 - theme.EaseExit(t)
			slide = 1 - progress
		}
	case updateNoticeVisible:
		progress = 1
	}

	if winW <= 0 || winH <= 0 {
		return animating
	}

	title, body, actionLabel, showAction, restartAction, actionEnabled := u.updateNoticeTextView()

	titleStyle := pmStyleTableBold
	bodyStyle := pmStyleSmall
	titleM := measureStyledText(gtx, u.shaper, titleStyle, 1, title)
	bodyM := measureStyledText(gtx, u.shaper, bodyStyle, 1, body)
	textBlockH := titleM.Size.Y + gtx.Dp(2) + bodyM.Size.Y
	textContentW := max(titleM.Size.X, bodyM.Size.X)

	padH := gtx.Dp(theme.Space16)
	padV := gtx.Dp(theme.Space12)
	dotPx := max(4, gtx.Dp(theme.StatusDotRow))
	dotGap := gtx.Dp(theme.Space8)
	gap := gtx.Dp(theme.Space12)
	closeGap := gtx.Dp(theme.Space8)
	closePx := gtx.Dp(theme.ToolSize)
	actionH := gtx.Dp(unit.Dp(updateNoticeActionHeightDp))
	if showAction && restartAction {
		actionH = gtx.Dp(ButtonH) - gtx.Dp(8)
	}

	// Reserve the widest label while downloading so the button width does not
	// jitter as the percentage changes.
	measureAction := actionLabel
	if n.installing {
		measureAction = u.t("notice.downloading") + " 100%"
	}
	actionW := 0
	if showAction {
		actionW = measurePrimaryButtonWidth(gtx, u.shaper, "", measureAction)
		inWrapMax := max(1, winW-2*gtx.Dp(theme.Space12)-2*padH)
		actionW = min(actionW, inWrapMax)
	}

	edgeMargin := gtx.Dp(theme.Space12)
	maxCardW := min(max(1, winW-2*edgeMargin), gtx.Dp(updateNoticeMaxWidthDp))
	naturalW := 2*padH + dotPx + dotGap + textContentW + closeGap + closePx
	if showAction {
		naturalW += gap + actionW
	}
	wrap := naturalW > maxCardW

	var cardW, cardH int
	var cardX, cardY int
	var textX, textY, textW int
	var dotX, dotY int
	var closeX, closeY int
	var actionX, actionY int

	baseTop := gtx.Dp(ChromeDragH) + gtx.Dp(unit.Dp(10))
	slidePx := int(float32(gtx.Dp(unit.Dp(updateNoticeSlideDp))) * slide)
	if wrap {
		cardW = maxCardW
		row1H := max(textBlockH, closePx)
		cardH = padV + row1H + padV
		if showAction {
			cardH += gtx.Dp(theme.Space8) + actionH
		}
		cardX = max(0, (winW-cardW)/2)
		cardY = baseTop - slidePx
		dotX = padH
		dotY = padV + (row1H-dotPx)/2
		textX = padH + dotPx + dotGap
		textY = padV + (row1H-textBlockH)/2
		closeX = cardW - padH - closePx
		closeY = padV + (row1H-closePx)/2
		textW = max(1, closeX-gap-textX)
		if showAction {
			row2W := max(1, cardW-2*padH)
			if actionW < gtx.Dp(PrimaryBtnW) {
				actionW = min(row2W, gtx.Dp(PrimaryBtnW))
			}
			actionX = cardW - padH - actionW
			actionY = padV + row1H + gtx.Dp(theme.Space8)
		}
	} else {
		cardW = min(maxCardW, max(naturalW, gtx.Dp(360)))
		rowH := max(textBlockH, closePx, actionH)
		cardH = rowH + 2*padV
		cardX = max(0, (winW-cardW)/2)
		cardY = baseTop - slidePx
		dotX = padH
		dotY = padV + (rowH-dotPx)/2
		textX = padH + dotPx + dotGap
		textY = padV + (rowH-textBlockH)/2
		closeX = cardW - padH - closePx
		closeY = padV + (rowH-closePx)/2
		actionRight := closeX - closeGap
		if showAction {
			actionX = actionRight - actionW
			actionY = padV + (rowH-actionH)/2
			textW = max(1, actionX-gap-textX)
		} else {
			textW = max(1, actionRight-gap-textX)
		}
	}

	cardRect := image.Rect(cardX, cardY, cardX+cardW, cardY+cardH)
	n.cardRect = cardRect
	n.dismissRect = image.Rect(cardX+closeX, cardY+closeY, cardX+closeX+closePx, cardY+closeY+closePx)
	if showAction {
		btnRect := image.Rect(cardX+actionX, cardY+actionY, cardX+actionX+actionW, cardY+actionY+actionH)
		if restartAction {
			n.restartRect = btnRect
			n.installRect = image.Rectangle{}
		} else {
			n.installRect = btnRect
			n.restartRect = image.Rectangle{}
		}
	} else {
		n.installRect = image.Rectangle{}
		n.restartRect = image.Rectangle{}
	}

	alpha := progress
	if alpha < 0 {
		alpha = 0
	} else if alpha > 1 {
		alpha = 1
	}
	var opacityStack paint.OpacityStack
	hasOpacity := alpha < 0.999
	if hasOpacity {
		opacityStack = paint.PushOpacity(gtx.Ops, alpha)
	}

	cOff := op.Offset(image.Pt(cardX, cardY)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(cardW, cardH))

	hairline := max(1, gtx.Dp(theme.BorderHairline))
	cardRadius := gtx.Dp(unit.Dp(updateNoticeRadiusDp))
	cardBox := image.Rect(0, 0, cardW, cardH)
	drawBorderedRRect(cg.Ops, cardBox, cardRadius, hairline, u.pal.Line, u.pal.Panel)

	// Absorb pointer input only inside the card surface so nothing leaks to the
	// page underneath while never installing a full-window scrim/backdrop.
	surfArea := clip.Rect(cardBox).Push(cg.Ops)
	event.Op(cg.Ops, &n.surfaceTag)
	surfArea.Pop()
	for {
		if _, ok := cg.Event(pointer.Filter{
			Target: &n.surfaceTag,
			Kinds:  pointer.Press | pointer.Release | pointer.Move | pointer.Enter | pointer.Leave | pointer.Scroll,
		}); !ok {
			break
		}
	}

	// Small cream status dot.
	dotOff := op.Offset(image.Pt(dotX, dotY)).Push(cg.Ops)
	paint.FillShape(cg.Ops, u.pal.Accent, clip.Ellipse(image.Rect(0, 0, dotPx, dotPx)).Op(cg.Ops))
	dotOff.Pop()

	// Title + body (single-line with ellipsis; never wraps the banner tall).
	tOff := op.Offset(image.Pt(textX, textY)).Push(cg.Ops)
	tg := cg
	tg.Constraints = layout.Constraints{Max: image.Pt(textW, titleM.Size.Y+2)}
	layoutStyledText(tg, u.shaper, titleStyle, u.pal.Text, text.Start, 1, title)
	bOff := op.Offset(image.Pt(0, titleM.Size.Y+gtx.Dp(2))).Push(cg.Ops)
	bg := cg
	bg.Constraints = layout.Constraints{Max: image.Pt(textW, bodyM.Size.Y+2)}
	layoutStyledText(bg, u.shaper, bodyStyle, u.pal.Muted, text.Start, 1, body)
	bOff.Pop()
	tOff.Pop()

	// Primary action (Install / Downloading… / Restart).
	if showAction {
		aOff := op.Offset(image.Pt(actionX, actionY)).Push(cg.Ops)
		ag := cg
		ag.Constraints = layout.Exact(image.Pt(actionW, actionH))
		if restartAction {
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &n.restartBtn, "", actionLabel, true, u.pal.Panel)
		} else {
			drawCreamPrimaryButton(ag, u.shaper, u.pal, &n.installBtn, "", actionLabel, actionEnabled, u.pal.Panel)
		}
		aOff.Pop()
	}

	// Optional dismiss button (never mandatory; notice auto-hides).
	cOffBtn := op.Offset(image.Pt(closeX, closeY)).Push(cg.Ops)
	clg := cg
	clg.Constraints = layout.Exact(image.Pt(closePx, closePx))
	drawToolIconButton(clg, u.pal, &n.dismissBtn, "close", u.t("notice.dismiss"), false)
	cOffBtn.Pop()

	cOff.Pop()
	if hasOpacity {
		opacityStack.Pop()
	}
	return animating
}
