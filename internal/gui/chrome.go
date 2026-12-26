package gui

import (
	"image"
	"time"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
)

// chromeState owns the custom frameless window chrome state (defect B1):
// top 38dp drag strip + 3 top-right window buttons (46x38dp each), coordinated
// with Gio's app.ConfigEvent so duplicate decorations are never rendered when
// the WM/compositor forces server-side decorations.
type chromeState struct {
	windowMode      app.WindowMode
	systemDecorated bool
	windowFocused   bool
	pendingActions  system.Action

	minBtn   widget.Clickable
	maxBtn   widget.Clickable
	closeBtn widget.Clickable

	dragTag       struct{}
	lastDragClick time.Time
}

// SetWindowConfig updates the UI's knowledge of native window decoration mode,
// maximize/fullscreen state, and focus from Gio's app.ConfigEvent.
func (u *UI) SetWindowConfig(cfg app.Config) {
	u.frameMu.Lock()
	u.chrome.windowMode = cfg.Mode
	u.chrome.systemDecorated = cfg.Decorated
	u.chrome.windowFocused = cfg.Focused
	u.frameMu.Unlock()
}

// DrainWindowActions returns and clears any queued native window actions
// (minimize, maximize, unmaximize, close) triggered by custom chrome buttons
// or double-clicking the top drag strip.
func (u *UI) DrainWindowActions() system.Action {
	u.frameMu.Lock()
	acts := u.chrome.pendingActions
	u.chrome.pendingActions = 0
	u.frameMu.Unlock()
	return acts
}

// CustomChromeVisible reports whether the custom frameless chrome buttons and
// drag strip are currently active (false when OS/WM enforces server-side
// decorations or in fullscreen mode).
func (u *UI) CustomChromeVisible() bool {
	u.frameMu.Lock()
	defer u.frameMu.Unlock()
	return !u.chrome.systemDecorated && u.chrome.windowMode != app.Fullscreen
}

func (u *UI) queueWindowAction(act system.Action) {
	u.chrome.pendingActions |= act
}

func (u *UI) toggleMaximizeAction() {
	if u.chrome.windowMode == app.Maximized {
		u.queueWindowAction(system.ActionUnmaximize)
	} else {
		u.queueWindowAction(system.ActionMaximize)
	}
}

// layoutWindowChrome renders the custom dark frameless top drag strip (38dp)
// and the top-right window control buttons (46x38dp each: minimize,
// maximize/restore, close). excludeLeftPx skips any interactive top-left button
// (such as the compact drawer button on narrow screens) so window dragging
// never hijacks interactive controls.
func (u *UI) layoutWindowChrome(gtx layout.Context, excludeLeftPx int) {
	if u.chrome.systemDecorated || u.chrome.windowMode == app.Fullscreen {
		return
	}

	winW := gtx.Constraints.Max.X
	dragH := gtx.Dp(ChromeDragH)
	btnW := gtx.Dp(ChromeBtnW)
	btnH := gtx.Dp(ChromeBtnH)
	buttonsTotalW := 3 * btnW
	buttonsX := max(0, winW-buttonsTotalW)

	// 1. Top 38dp drag strip (strictly outside interactive left controls and right buttons).
	dragLeft := max(0, excludeLeftPx)
	dragRight := buttonsX
	if dragRight > dragLeft {
		dragRect := image.Rect(dragLeft, 0, dragRight, dragH)
		st := clip.Rect(dragRect).Push(gtx.Ops)
		system.ActionInputOp(system.ActionMove).Add(gtx.Ops)
		event.Op(gtx.Ops, &u.chrome.dragTag)
		st.Pop()

		// Double-click on the empty drag strip toggles maximize/restore.
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &u.chrome.dragTag,
				Kinds:  pointer.Press,
			})
			if !ok {
				break
			}
			pe, ok := ev.(pointer.Event)
			if !ok || !pe.Buttons.Contain(pointer.ButtonPrimary) {
				continue
			}
			now := gtx.Now
			if !u.chrome.lastDragClick.IsZero() && now.Sub(u.chrome.lastDragClick) <= 400*time.Millisecond {
				u.chrome.lastDragClick = time.Time{}
				u.toggleMaximizeAction()
			} else {
				u.chrome.lastDragClick = now
			}
		}
	}

	// 2. Top-right 3 window buttons (46x38dp each): minimize, maximize/restore, close.
	if u.chrome.minBtn.Clicked(gtx) {
		u.queueWindowAction(system.ActionMinimize)
	}
	if u.chrome.maxBtn.Clicked(gtx) {
		u.toggleMaximizeAction()
	}
	if u.chrome.closeBtn.Clicked(gtx) {
		u.queueWindowAction(system.ActionClose)
	}

	maxIcon := "maximize"
	maxLabel := u.t("win.maximize")
	if u.chrome.windowMode == app.Maximized {
		maxIcon = "restore"
		maxLabel = u.t("win.restore")
	}

	type chromeBtnSpec struct {
		btn    *widget.Clickable
		icon   string
		label  string
		danger bool
	}
	specs := [3]chromeBtnSpec{
		{btn: &u.chrome.minBtn, icon: "minimize", label: u.t("win.minimize")},
		{btn: &u.chrome.maxBtn, icon: maxIcon, label: maxLabel},
		{btn: &u.chrome.closeBtn, icon: "close", label: u.t("win.close"), danger: true},
	}

	for i, sp := range specs {
		bx := buttonsX + i*btnW
		off := op.Offset(image.Pt(bx, 0)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(btnW, btnH))
		sp.btn.Layout(bg, func(gtx layout.Context) layout.Dimensions {
			semantic.Button.Add(gtx.Ops)
			semantic.LabelOp(sp.label).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)

			box := image.Rect(0, 0, btnW, btnH)
			iconCol := u.pal.Text
			if sp.btn.Pressed() {
				if sp.danger {
					fillRect(gtx.Ops, box, u.pal.DangerHover)
					iconCol = u.pal.Error
				} else {
					fillRect(gtx.Ops, box, u.pal.Selected)
				}
			} else if sp.btn.Hovered() {
				if sp.danger {
					fillRect(gtx.Ops, box, u.pal.DangerBg)
					iconCol = u.pal.Error
				} else {
					fillRect(gtx.Ops, box, u.pal.Hover)
				}
			}
			iconDp := unit.Dp(16)
			iconPx := gtx.Dp(iconDp)
			ioff := op.Offset(image.Pt((btnW-iconPx)/2, (btnH-iconPx)/2)).Push(gtx.Ops)
			drawPMIcon(gtx, sp.icon, iconDp, iconCol)
			ioff.Pop()
			return layout.Dimensions{Size: image.Pt(btnW, btnH)}
		})
		off.Pop()
	}
}
