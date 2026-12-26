package gui

import (
	"fmt"
	"image"
	"strings"

	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
)

type subsPageState struct {
	list           widget.List
	rowClicks      map[string]*widget.Clickable
	selectedID     string
	addingNew      bool
	addToggleBtn   widget.Clickable
	updateAllBtn   widget.Clickable
	refreshOneBtn  widget.Clickable
	saveBtn        widget.Clickable
	cancelBtn      widget.Clickable
	delBtn         widget.Clickable
	delKeepBtn     widget.Clickable
	delPurgeBtn    widget.Clickable
	delCancelBtn   widget.Clickable
	confirmingDel  bool
	nameEd         widget.Editor
	urlEd          widget.Editor
	intervalIdx    int // index into subscriptionIntervals {0, 6, 12, 24}
	intervalBtn    widget.Clickable
	formErr        string
	lastDiffSubID  string
	lastDiffResult subscriptions.SyncResult
	hasLastDiff    bool
}

func (u *UI) initSubsPageState() {
	s := &u.subsPage
	s.list.Axis = layout.Vertical
	s.rowClicks = make(map[string]*widget.Clickable)
	s.nameEd.SingleLine = true
	s.nameEd.MaxLen = 80
	s.urlEd.SingleLine = true
	s.urlEd.MaxLen = 2048
	s.intervalIdx = 2 // 12h default
}

func redactSubURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "—"
	}
	if _, err := subscriptions.ValidateURL(raw); err != nil {
		return "••••••"
	}
	redacted := strings.TrimSpace(subscriptions.RedactURL(raw))
	if redacted == "" || redacted == "[REDACTED]" {
		return "••••••"
	}
	return strings.Replace(redacted, "/[REDACTED]", "/••••••", 1)
}

// layoutSubscriptionsPage renders D4 Subscriptions matching
// design-handoff/layout/subscriptions.png.
func (u *UI) layoutSubscriptionsPage(gtx layout.Context, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(200, w-2*padH)
	hairline := max(1, gtx.Dp(1))
	s := &u.subsPage
	y := gtx.Dp(48)

	subs := u.backend.ListSubscriptions()
	if !s.addingNew && s.selectedID == "" && len(subs) > 0 {
		s.selectedID = subs[0].ID
		s.intervalIdx = intervalHoursToIdx(subs[0].IntervalHours)
	}

	if s.addToggleBtn.Clicked(gtx) {
		s.addingNew = !s.addingNew
		s.confirmingDel = false
		s.formErr = ""
		if s.addingNew {
			s.nameEd.SetText("")
			s.urlEd.SetText("")
			s.intervalIdx = 2
		}
	}
	if s.updateAllBtn.Clicked(gtx) && len(subs) > 0 {
		go func() {
			err := u.backend.UpdateAllSubscriptions()
			u.frameMu.Lock()
			u.RefreshProfiles()
			u.frameMu.Unlock()
			if err != nil {
				u.queueToastAsync(profiles.RedactError(err))
			} else {
				u.queueToastAsync(u.t("toast.subsUpdated"))
			}
			u.invalidate()
		}()
	}

	// Header + "+ Add subscription" cream button (wraps cleanly below on narrow widths, U5).
	titleStr := u.t("nav.subscriptions")
	titleM := measureStyledText(gtx, u.shaper, pmStylePageTitle, 1, titleStr)
	addLbl := u.t("subs.addSubscription")
	aw := min(innerW, max(gtx.Dp(190), measurePrimaryButtonWidth(gtx, u.shaper, "add", addLbl)))
	headerBtnInline := titleM.Size.X+gtx.Dp(16)+aw <= innerW

	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePageTitle, u.pal.Text, text.Start, 1, titleStr)
	to.Pop()

	subMaxW := innerW
	if headerBtnInline {
		subMaxW = max(120, innerW-aw-gtx.Dp(16))
	}
	so := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(subMaxW, gtx.Dp(22))}
	layoutStyledText(sg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.subtitle"))
	so.Pop()

	if headerBtnInline {
		ao := op.Offset(image.Pt(padH+innerW-aw, y+gtx.Dp(4))).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(aw, gtx.Dp(42)))
		drawCreamPrimaryButton(ag, u.shaper, u.pal, &s.addToggleBtn, "add", addLbl, true, u.pal.Bg)
		ao.Pop()
		y += gtx.Dp(84)
	} else {
		y += gtx.Dp(74)
		ao := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(aw, gtx.Dp(38)))
		drawCreamPrimaryButton(ag, u.shaper, u.pal, &s.addToggleBtn, "add", addLbl, true, u.pal.Bg)
		ao.Pop()
		y += gtx.Dp(50)
	}

	// Top card: Subscriptions table.
	tableH := min(gtx.Dp(200), max(gtx.Dp(116), (h-y)*34/100))
	drawPanelCard(gtx, u.pal, image.Rect(padH, y, padH+innerW, y+tableH))
	cPad := gtx.Dp(PanelInset)
	tw := max(120, innerW-2*cPad)
	hdrH := gtx.Dp(42)
	cSrv := int(float32(tw) * 0.30)
	cInt := int(float32(tw) * 0.48)
	cLast := int(float32(tw) * 0.72)

	ho := op.Offset(image.Pt(padH+cPad, y+gtx.Dp(12))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.colName"))
	o := op.Offset(image.Pt(cSrv, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.colServers"))
	o.Pop()
	o = op.Offset(image.Pt(cInt, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.colInterval"))
	o.Pop()
	o = op.Offset(image.Pt(cLast, 0)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.colLastCheck"))
	o.Pop()
	ho.Pop()
	fillRect(gtx.Ops, image.Rect(padH+cPad, y+hdrH, padH+innerW-cPad, y+hdrH+hairline), u.pal.Line)

	if len(subs) == 0 {
		eo := op.Offset(image.Pt(padH+cPad, y+hdrH+gtx.Dp(20))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.empty"))
		eo.Pop()
	} else {
		lo := op.Offset(image.Pt(padH+cPad, y+hdrH+hairline)).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(image.Pt(tw, max(40, tableH-hdrH-gtx.Dp(10))))
		s.list.Layout(lg, len(subs), func(gtx layout.Context, i int) layout.Dimensions {
			sub := subs[i]
			btn := ensureClickMap(s.rowClicks, sub.ID)
			if btn.Clicked(gtx) {
				s.addingNew = false
				s.confirmingDel = false
				s.selectedID = sub.ID
				s.intervalIdx = intervalHoursToIdx(sub.IntervalHours)
				s.formErr = ""
			}
			rowH := gtx.Dp(50)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(tw, rowH))
			btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if !s.addingNew && s.selectedID == sub.ID || btn.Hovered() {
					fillRRect(gtx.Ops, image.Rect(0, gtx.Dp(3), tw, rowH-gtx.Dp(3)), gtx.Dp(ToolRadius), u.pal.Raised)
				}
				ty := gtx.Dp(15)
				name := strings.TrimSpace(sub.Name)
				if name == "" {
					name = redactSubURL(sub.URL)
				}
				o1 := op.Offset(image.Pt(0, ty)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, name)
				o1.Pop()

				cnt := u.countServersForSub(sub.ID)
				o2 := op.Offset(image.Pt(cSrv, ty)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleMono, u.pal.Text, text.Start, 1, fmt.Sprintf("%d", cnt))
				o2.Pop()

				o3 := op.Offset(image.Pt(cInt, ty)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, u.subIntervalLabel(sub.IntervalHours))
				o3.Pop()

				lastLbl := "—"
				if !sub.LastUpdated.IsZero() {
					lastLbl = sub.LastUpdated.Local().Format("02.01 15:04")
				}
				o4 := op.Offset(image.Pt(cLast, ty)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, lastLbl)
				o4.Pop()
				return layout.Dimensions{Size: image.Pt(tw, rowH)}
			})
			if i < len(subs)-1 {
				fillRect(gtx.Ops, image.Rect(0, rowH-hairline, tw, rowH), u.pal.Line)
			}
			return layout.Dimensions{Size: image.Pt(tw, rowH)}
		})
		lo.Pop()
	}

	y += tableH + gtx.Dp(PanelGap)

	// Bottom card: Create new subscription OR Selected subscription detail/refresh/diff/delete card.
	detailH := max(gtx.Dp(210), h-y-gtx.Dp(ContentInset))
	detailR := image.Rect(padH, y, padH+innerW, y+detailH)
	if s.addingNew {
		u.layoutSubscriptionCreateCard(gtx, detailR)
	} else if sel, ok := findSubByID(subs, s.selectedID); ok {
		u.layoutSubscriptionDetailCard(gtx, detailR, sel)
	}
}

func (u *UI) layoutSubscriptionCreateCard(gtx layout.Context, r image.Rectangle) {
	s := &u.subsPage
	drawPanelCard(gtx, u.pal, r)
	padH := gtx.Dp(PanelInset)
	innerW := max(120, r.Dx()-2*padH)
	hairline := max(1, gtx.Dp(1))

	if s.intervalBtn.Clicked(gtx) {
		u.toggleDropdown("sub-interval", gtx.Now)
	}
	if s.cancelBtn.Clicked(gtx) {
		s.addingNew = false
		s.formErr = ""
		return
	}
	if s.saveBtn.Clicked(gtx) {
		rawURL := strings.TrimSpace(s.urlEd.Text())
		name := strings.TrimSpace(s.nameEd.Text())
		if _, err := subscriptions.ValidateURL(rawURL); err != nil {
			s.formErr = profiles.RedactError(err)
		} else {
			hours := subscriptionIntervals[s.intervalIdx]
			s.formErr = ""
			go func() {
				meta, res, err := u.backend.AddSubscription(name, rawURL, hours > 0, hours)
				u.frameMu.Lock()
				if err != nil {
					u.subsPage.formErr = profiles.RedactError(err)
				} else {
					u.subsPage.addingNew = false
					u.subsPage.selectedID = meta.ID
					u.subsPage.lastDiffSubID = meta.ID
					u.subsPage.lastDiffResult = res
					u.subsPage.hasLastDiff = true
					u.subsPage.urlEd.SetText("")
					u.subsPage.nameEd.SetText("")
					u.RefreshProfiles()
				}
				u.frameMu.Unlock()
				u.invalidate()
			}()
		}
	}

	y := r.Min.Y + gtx.Dp(20)
	to := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("subs.addSubscription"))
	to.Pop()
	y += gtx.Dp(40)

	inH := gtx.Dp(ButtonH)
	halfW := (innerW - gtx.Dp(16)) / 2
	// URL input + Interval dropdown.
	lo1 := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.urlLabel"))
	lo1.Pop()
	lo2 := op.Offset(image.Pt(r.Min.X+padH+halfW+gtx.Dp(16), y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.intervalLabel"))
	lo2.Pop()
	y += gtx.Dp(24)

	drawBorderedRRect(gtx.Ops, image.Rect(r.Min.X+padH, y, r.Min.X+padH+halfW, y+inH), gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(r.Min.X+padH+gtx.Dp(14), y+gtx.Dp(12))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, halfW-gtx.Dp(28)), inH-gtx.Dp(20)))
	ed := theme.StyledEditor(u.mtheme, u.pal, &s.urlEd, "https://example.org/sub/...")
	ed.Font = theme.MonoRegular
	ed.TextSize = 13
	ed.Color = u.pal.Text
	ed.HintColor = u.pal.Axis
	ed.Layout(eg)
	eo.Pop()

	intAnchor := image.Rect(r.Min.X+padH+halfW+gtx.Dp(16), y, r.Min.X+padH+halfW+gtx.Dp(16)+halfW, y+inH)
	io2 := op.Offset(intAnchor.Min).Push(gtx.Ops)
	ig2 := gtx
	ig2.Constraints = layout.Exact(image.Pt(halfW, inH))
	drawSelectDropdown(ig2, u.shaper, u.pal, &s.intervalBtn, u.subIntervalLabel(subscriptionIntervals[s.intervalIdx]), true)
	io2.Pop()
	if u.openDropdownID == "sub-interval" {
		u.registerSubIntervalDropdown(intAnchor)
	}
	y += inH + gtx.Dp(14)

	// Optional name input.
	lo3 := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.fieldName"))
	lo3.Pop()
	y += gtx.Dp(22)
	drawBorderedRRect(gtx.Ops, image.Rect(r.Min.X+padH, y, r.Min.X+padH+halfW, y+inH), gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
	no := op.Offset(image.Pt(r.Min.X+padH+gtx.Dp(14), y+gtx.Dp(12))).Push(gtx.Ops)
	ng := gtx
	ng.Constraints = layout.Exact(image.Pt(max(40, halfW-gtx.Dp(28)), inH-gtx.Dp(20)))
	ned := theme.StyledEditor(u.mtheme, u.pal, &s.nameEd, u.t("subs.namePlaceholder"))
	ned.Font = theme.SansRegular
	ned.TextSize = 14
	ned.Color = u.pal.Text
	ned.HintColor = u.pal.Axis
	ned.Layout(ng)
	no.Pop()

	if s.formErr != "" {
		eo2 := op.Offset(image.Pt(r.Min.X+padH+halfW+gtx.Dp(16), y+gtx.Dp(12))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 1, s.formErr)
		eo2.Pop()
	}

	// Bottom-right Cancel / Save.
	by := r.Max.Y - gtx.Dp(54)
	bh := gtx.Dp(40)
	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	sw := max(gtx.Dp(122), measureStyledText(gtx, u.shaper, pmStyleButton, 1, saveLbl).Size.X+gtx.Dp(32))
	cw := max(gtx.Dp(104), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, cancelLbl).Size.X+gtx.Dp(28))

	svo := op.Offset(image.Pt(r.Max.X-padH-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, bh))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, &s.saveBtn, "", saveLbl, true, u.pal.Panel)
	svo.Pop()

	cno := op.Offset(image.Pt(r.Max.X-padH-sw-cw-gtx.Dp(10), by)).Push(gtx.Ops)
	cng := gtx
	cng.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cng, u.shaper, u.pal, &s.cancelBtn, "", cancelLbl, true, false)
	cno.Pop()
}

func (u *UI) layoutSubscriptionDetailCard(gtx layout.Context, r image.Rectangle, sub settings.SubscriptionMeta) {
	s := &u.subsPage
	drawPanelCard(gtx, u.pal, r)
	padH := gtx.Dp(PanelInset)
	innerW := max(120, r.Dx()-2*padH)
	hairline := max(1, gtx.Dp(1))

	if s.intervalBtn.Clicked(gtx) {
		u.toggleDropdown("sub-interval", gtx.Now)
	}
	if s.saveBtn.Clicked(gtx) {
		hours := subscriptionIntervals[s.intervalIdx]
		u.updatePrefs(func(st *settings.Settings) {
			for i := range st.Subscriptions {
				if st.Subscriptions[i].ID == sub.ID {
					st.Subscriptions[i].IntervalHours = hours
					st.Subscriptions[i].AutoUpdate = hours > 0
				}
			}
		})
		u.showToast(gtx.Now, u.t("toast.saved"))
	}
	if s.refreshOneBtn.Clicked(gtx) {
		subID := sub.ID
		go func() {
			res, err := u.backend.UpdateSubscription(subID)
			u.frameMu.Lock()
			if err != nil {
				u.subsPage.formErr = profiles.RedactError(err)
			} else {
				u.subsPage.formErr = ""
				u.subsPage.lastDiffSubID = subID
				u.subsPage.lastDiffResult = res
				u.subsPage.hasLastDiff = true
				u.RefreshProfiles()
				u.syncRoutesVersionAfterInAppSave("")
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if s.delBtn.Clicked(gtx) {
		s.confirmingDel = !s.confirmingDel
	}
	if s.delCancelBtn.Clicked(gtx) {
		s.confirmingDel = false
	}
	if s.delKeepBtn.Clicked(gtx) {
		_ = u.backend.RemoveSubscription(sub.ID, false)
		s.confirmingDel = false
		s.selectedID = ""
		u.RefreshProfiles()
		u.syncRoutesVersionAfterInAppSave("")
		u.showToast(gtx.Now, u.t("toast.deletedSimple"))
		return
	}
	if s.delPurgeBtn.Clicked(gtx) {
		_ = u.backend.RemoveSubscription(sub.ID, true)
		s.confirmingDel = false
		s.selectedID = ""
		u.RefreshProfiles()
		u.syncRoutesVersionAfterInAppSave("")
		u.showToast(gtx.Now, u.t("toast.deletedSimple"))
		return
	}

	y := r.Min.Y + gtx.Dp(20)
	name := strings.TrimSpace(sub.Name)
	if name == "" {
		name = redactSubURL(sub.URL)
	}
	to := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, name)
	to.Pop()

	// Delete tool button top-right.
	do := op.Offset(image.Pt(r.Max.X-padH-gtx.Dp(ToolSize), y-gtx.Dp(4))).Push(gtx.Ops)
	drawToolIconButton(gtx, u.pal, &s.delBtn, "delete", u.t("common.delete"), s.confirmingDel)
	do.Pop()
	y += gtx.Dp(42)

	// Redacted URL + Interval row (matching subscriptions.png).
	inH := gtx.Dp(ButtonH)
	leftW := int(float32(innerW-gtx.Dp(16)) * 0.62)
	rightW := innerW - gtx.Dp(16) - leftW

	lo1 := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.urlLabel"))
	lo1.Pop()
	lo2 := op.Offset(image.Pt(r.Min.X+padH+leftW+gtx.Dp(16), y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("subs.intervalLabel"))
	lo2.Pop()
	y += gtx.Dp(24)

	drawBorderedRRect(gtx.Ops, image.Rect(r.Min.X+padH, y, r.Min.X+padH+leftW, y+inH), gtx.Dp(InputRadius), hairline, u.pal.Line, u.pal.Deep)
	uo := op.Offset(image.Pt(r.Min.X+padH+gtx.Dp(14), y+gtx.Dp(12))).Push(gtx.Ops)
	ug := gtx
	ug.Constraints = layout.Constraints{Max: image.Pt(max(40, leftW-gtx.Dp(28)), inH)}
	layoutStyledText(ug, u.shaper, pmStyleMono, u.pal.Text, text.Start, 1, redactSubURL(sub.URL))
	uo.Pop()

	intAnchor := image.Rect(r.Min.X+padH+leftW+gtx.Dp(16), y, r.Min.X+padH+leftW+gtx.Dp(16)+rightW, y+inH)
	io2 := op.Offset(intAnchor.Min).Push(gtx.Ops)
	ig2 := gtx
	ig2.Constraints = layout.Exact(image.Pt(rightW, inH))
	drawSelectDropdown(ig2, u.shaper, u.pal, &s.intervalBtn, u.subIntervalLabel(subscriptionIntervals[s.intervalIdx]), true)
	io2.Pop()
	if u.openDropdownID == "sub-interval" {
		u.registerSubIntervalDropdown(intAnchor)
	}
	y += inH + gtx.Dp(18)

	// Refresh button + Refresh all button.
	refLbl := u.t("subs.refresh")
	rw := min(innerW, measureSecondaryButtonWidth(gtx, u.shaper, "refresh", refLbl))
	ro := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
	rg := gtx
	rg.Constraints = layout.Exact(image.Pt(rw, gtx.Dp(38)))
	drawSecondaryGradButton(rg, u.shaper, u.pal, &s.refreshOneBtn, "refresh", refLbl, true, false)
	ro.Pop()

	allLbl := u.t("subs.refreshAll")
	alw := min(innerW, measureSecondaryButtonWidth(gtx, u.shaper, "", allLbl))
	if rw+gtx.Dp(10)+alw <= innerW {
		ao := op.Offset(image.Pt(r.Min.X+padH+rw+gtx.Dp(10), y)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(alw, gtx.Dp(38)))
		drawSecondaryGradButton(ag, u.shaper, u.pal, &s.updateAllBtn, "", allLbl, true, false)
		ao.Pop()
		y += gtx.Dp(48)
	} else {
		y += gtx.Dp(46)
		ao := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(alw, gtx.Dp(36)))
		drawSecondaryGradButton(ag, u.shaper, u.pal, &s.updateAllBtn, "", allLbl, true, false)
		ao.Pop()
		y += gtx.Dp(44)
	}

	// Sync diff report (added / updated / removed servers — sanitized!).
	if s.hasLastDiff && s.lastDiffSubID == sub.ID {
		d := s.lastDiffResult
		diffTxt := u.tf("subs.diffSummary", d.Added, d.Updated, d.Removed)
		if len(d.AddedNames) > 0 {
			diffTxt += "  +" + strings.Join(d.AddedNames, ", ")
		}
		if len(d.RemovedNames) > 0 {
			diffTxt += "  −" + strings.Join(d.RemovedNames, ", ")
		}
		do2 := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
		dg2 := gtx
		dg2.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
		layoutStyledText(dg2, u.shaper, pmStyleCaption, u.pal.Info, text.Start, 2, diffTxt)
		do2.Pop()
		y += gtx.Dp(32)
	}
	if sub.LastError != "" || s.formErr != "" {
		errTxt := s.formErr
		if errTxt == "" {
			errTxt = profiles.SanitizeText(sub.LastError)
		}
		eo := op.Offset(image.Pt(r.Min.X+padH, y)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 2, errTxt)
		eo.Pop()
	}

	// Delete disposition prompt (keep servers as manual vs remove subscription servers).
	if s.confirmingDel {
		dy := r.Max.Y - gtx.Dp(108)
		drawBorderedRRect(gtx.Ops, image.Rect(r.Min.X+padH, dy, r.Max.X-padH, dy+gtx.Dp(48)), gtx.Dp(ToolRadius), hairline, u.pal.DangerLine, u.pal.DangerBg)
		po := op.Offset(image.Pt(r.Min.X+padH+gtx.Dp(12), dy+gtx.Dp(14))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 1, u.t("subs.deletePrompt"))
		po.Pop()

		keepLbl := u.t("subs.deleteKeep")
		purgeLbl := u.t("subs.deletePurge")
		kw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, keepLbl).Size.X + gtx.Dp(20)
		pw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, purgeLbl).Size.X + gtx.Dp(20)
		px := r.Max.X - padH - pw - gtx.Dp(8)
		kx := px - kw - gtx.Dp(6)
		ko := op.Offset(image.Pt(kx, dy+gtx.Dp(8))).Push(gtx.Ops)
		kg := gtx
		kg.Constraints = layout.Exact(image.Pt(kw, gtx.Dp(32)))
		drawSecondaryGradButton(kg, u.shaper, u.pal, &s.delKeepBtn, "", keepLbl, true, false)
		ko.Pop()
		po2 := op.Offset(image.Pt(px, dy+gtx.Dp(8))).Push(gtx.Ops)
		pg2 := gtx
		pg2.Constraints = layout.Exact(image.Pt(pw, gtx.Dp(32)))
		drawSecondaryGradButton(pg2, u.shaper, u.pal, &s.delPurgeBtn, "", purgeLbl, true, true)
		po2.Pop()
	}

	// Bottom-right Save button.
	by := r.Max.Y - gtx.Dp(54)
	saveLbl := u.t("common.save")
	sw := max(gtx.Dp(122), measureStyledText(gtx, u.shaper, pmStyleButton, 1, saveLbl).Size.X+gtx.Dp(32))
	svo := op.Offset(image.Pt(r.Max.X-padH-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, gtx.Dp(40)))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, &s.saveBtn, "", saveLbl, true, u.pal.Panel)
	svo.Pop()
}

func (u *UI) countServersForSub(subID string) int {
	n := 0
	for _, s := range u.backendListServers() {
		if s.SubscriptionID == subID {
			n++
		}
	}
	if n == 0 {
		for _, p := range u.profiles {
			if p.SubscriptionID == subID {
				n += p.ServerCount
			}
		}
	}
	return n
}

func (u *UI) registerSubIntervalDropdown(anchor image.Rectangle) {
	items := make([]pmDropdownItem, 0, len(subscriptionIntervals))
	for i, hours := range subscriptionIntervals {
		idx := i
		items = append(items, pmDropdownItem{
			Label:    u.subIntervalLabel(hours),
			Selected: u.subsPage.intervalIdx == idx,
			OnSelect: func() {
				u.subsPage.intervalIdx = idx
			},
		})
	}
	u.registerDropdownOverlay("sub-interval", anchor, false, anchor.Dx(), items)
}

func (u *UI) subIntervalLabel(hours int) string {
	if hours <= 0 {
		return u.t("subs.intervalOff")
	}
	return u.tf("subs.intervalHours", hours)
}

func intervalHoursToIdx(hours int) int {
	for i, h := range subscriptionIntervals {
		if h == hours {
			return i
		}
	}
	return 2
}

func findSubByID(subs []settings.SubscriptionMeta, id string) (settings.SubscriptionMeta, bool) {
	for _, s := range subs {
		if s.ID == id {
			return s, true
		}
	}
	return settings.SubscriptionMeta{}, false
}
