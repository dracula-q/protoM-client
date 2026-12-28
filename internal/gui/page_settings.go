package gui

import (
	"fmt"
	"image"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

type desktopSettingsTab int

const (
	dSetGeneral desktopSettingsTab = iota
	dSetNetwork
	dSetShoroh
	dSetUpdates
	dSetAbout
	dSetCount
)

type desktopSettingsState struct {
	tab              desktopSettingsTab
	tabBtns          [dSetCount]widget.Clickable
	compactSideBtn   widget.Clickable
	resetDockBtn     widget.Clickable
	restorePanelsBtn widget.Clickable

	// Appearance -> Theme sliding segmented control (T01).
	themeBtns      [2]widget.Clickable // 0 = Dark, 1 = Light
	themeAnimFrom  float32
	themeAnimTo    float32
	themeAnimStart time.Time
	themeAnimInit  bool
	themeErr       string

	// TUN MTU control (Network & protection).
	mtuEd       widget.Editor
	mtuApplyBtn widget.Clickable
	mtuErrKey   string

	// Shoroh controls (matching design-handoff/layout/settings.png).
	shorohEnableBtn  widget.Clickable
	shorohRoamBtn    widget.Clickable
	shorohCursorBtn  widget.Clickable
	shorohReducedBtn widget.Clickable
	shorohFreqBtn    widget.Clickable
	shorohResetBtn   widget.Clickable

	// About actions (defect B3: version/OS/arch live here + redacted diagnostic export).
	aboutExportBtn widget.Clickable
	scrollList     widget.List
}

// layoutSettingsPage renders D4 Settings matching design-handoff/layout/settings.png:
// General (+ Appearance -> Theme & Layout), Network & Protection, Shoroh, Updates, About (B3).
func (u *UI) layoutSettingsPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) (animating bool) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(200, w-2*padH)
	y := gtx.Dp(48)

	// U3: process tab selection BEFORE rendering header, tabs, and content.
	if next, changed := pollPMTabs(gtx, int(u.dset.tab), u.dset.tabBtns[:]); changed {
		u.dset.tab = desktopSettingsTab(next)
	}

	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePageTitle, u.pal.Text, text.Start, 1, u.t("nav.settings"))
	to.Pop()

	so := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("settings.subtitle"))
	so.Pop()
	y += gtx.Dp(80)

	// Sub-tabs matching settings.png: General | Network & protection | Shoroh | Updates | About.
	tabLabels := []string{
		u.t("set.tabGeneral"),
		u.t("set.tabNetworkFull"),
		u.t("set.tabShoroh"),
		u.t("set.tabUpdates"),
		u.t("set.tabAbout"),
	}
	tabOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(96))}
	clicked, dims := drawPMTabs(tg, u.shaper, u.pal, tabLabels, int(u.dset.tab), u.dset.tabBtns[:])
	if clicked >= 0 {
		u.dset.tab = desktopSettingsTab(clicked)
	}
	y += dims.Size.Y
	tabOff.Pop()
	y += gtx.Dp(16)

	cardRect := image.Rect(padH, y, padH+innerW, max(y+gtx.Dp(120), h-gtx.Dp(ContentInset)))
	u.dset.scrollList.Axis = layout.Vertical
	co := op.Offset(cardRect.Min).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(cardRect.Size())
	u.dset.scrollList.Layout(cg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		var contentH int
		switch u.dset.tab {
		case dSetNetwork:
			contentH = u.layoutSettingsNetworkCard(gtx, snap)
		case dSetShoroh:
			var a bool
			contentH, a = u.layoutSettingsShorohCard(gtx, snap, bp, cardRect.Min)
			if a {
				animating = true
			}
		case dSetUpdates:
			contentH = u.layoutSettingsUpdatesCard(gtx)
		case dSetAbout:
			contentH = u.layoutSettingsAboutCard(gtx)
		default:
			var a bool
			contentH, a = u.layoutSettingsGeneralCard(gtx)
			if a {
				animating = true
			}
		}
		return layout.Dimensions{Size: image.Pt(cardRect.Dx(), contentH)}
	})
	co.Pop()
	return animating
}

func (u *UI) layoutSettingsGeneralCard(gtx layout.Context) (int, bool) {
	animating := false
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	langVals := [3]string{LangSettingAuto, LangSettingEN, LangSettingRU}
	for i := 0; i < 3; i++ {
		if u.set.langBtns[i].Clicked(gtx) {
			u.applyLanguageSetting(langVals[i], true)
		}
	}
	if u.dset.themeBtns[0].Clicked(gtx) {
		_ = u.applyThemeLocked(theme.ThemeDark, true, gtx.Now)
	}
	if u.dset.themeBtns[1].Clicked(gtx) {
		_ = u.applyThemeLocked(theme.ThemeLight, true, gtx.Now)
	}
	if u.set.autostartBtn.Clicked(gtx) {
		next := !u.prefs.Autostart
		if err := u.backend.SetAutostart(next); err != nil {
			u.showToast(gtx.Now, profiles.RedactError(err))
		} else {
			u.reloadPrefs()
		}
	}
	if u.set.autoconnectBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.AutoConnect = !s.AutoConnect })
	}
	if u.set.trayBtn.Clicked(gtx) && u.trayAvailable {
		u.updatePrefs(func(s *settings.Settings) { s.MinimizeToTray = !s.MinimizeToTray })
	}
	if u.dset.compactSideBtn.Clicked(gtx) {
		u.nav.compactPref = !u.nav.compactPref
		u.persistWorkspacePrefs()
	}
	if u.dset.restorePanelsBtn.Clicked(gtx) {
		u.dock.ShowAllPanels()
		u.persistWorkspacePrefs()
		u.showToast(gtx.Now, u.t("dock.panelsRestored"))
	}
	if u.dset.resetDockBtn.Clicked(gtx) {
		u.dock.Reset()
		u.persistWorkspacePrefs()
		u.showToast(gtx.Now, u.t("dock.layoutReset"))
	}

	// Pre-compute wrapping for General card height so card frame wraps content cleanly (U5).
	rLbl := u.t("dock.restoreHidden")
	dLbl := u.t("dock.restoreDefault")
	rw := min(innerW, measureSecondaryButtonWidth(gtx, u.shaper, "", rLbl))
	dw := min(innerW, measureSecondaryButtonWidth(gtx, u.shaper, "", dLbl))
	dockBtnsWrap := rw+gtx.Dp(10)+dw > innerW

	themeLabels := [2]string{u.t("set.themeDark"), u.t("set.themeLight")}
	segW := min(innerW, max(gtx.Dp(192), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, themeLabels[0]).Size.X+measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, themeLabels[1]).Size.X+gtx.Dp(60)))
	themeLblW := measureStyledText(gtx, u.shaper, pmStyleTable, 1, u.t("set.theme")).Size.X
	themeWrap := themeLblW+gtx.Dp(16)+segW > innerW

	langLabels := [3]string{u.t("lang.auto"), "English", "Русский"}
	langPillsW := 0
	for i := 0; i < 3; i++ {
		langPillsW += measureStyledText(gtx, u.shaper, pmStyleSmall, 1, langLabels[i]).Size.X + gtx.Dp(24)
		if i > 0 {
			langPillsW += gtx.Dp(6)
		}
	}
	langLblW := measureStyledText(gtx, u.shaper, pmStyleTable, 1, u.t("set.language")).Size.X
	langWrap := langLblW+gtx.Dp(16)+langPillsW > innerW

	cardH := gtx.Dp(476)
	if themeWrap {
		cardH += gtx.Dp(28)
	}
	if u.dset.themeErr != "" {
		cardH += gtx.Dp(24)
	}
	if langWrap {
		cardH += gtx.Dp(30)
	}
	if dockBtnsWrap {
		cardH += gtx.Dp(46)
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	y := gtx.Dp(20)
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("set.tabGeneral"))
	to.Pop()
	y += gtx.Dp(38)

	// Appearance -> Theme section (T01: Dark / Light sliding segmented control, <=200ms).
	ao := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("set.appearance"))
	ao.Pop()
	y += gtx.Dp(22)

	thLblO := op.Offset(image.Pt(padH, y+gtx.Dp(8))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("set.theme"))
	thLblO.Pop()

	activeThemeIdx := 0
	if u.themeID == theme.ThemeLight {
		activeThemeIdx = 1
	}
	targetPos := float32(activeThemeIdx)
	if !u.dset.themeAnimInit {
		u.dset.themeAnimFrom = targetPos
		u.dset.themeAnimTo = targetPos
		u.dset.themeAnimInit = true
	}
	animPos := targetPos
	if !u.dset.themeAnimStart.IsZero() && !u.ReducedMotion {
		const dur = theme.DurationSlider // 200ms
		elapsed := gtx.Now.Sub(u.dset.themeAnimStart)
		if elapsed < dur {
			t := theme.EaseStandard(float32(elapsed) / float32(dur))
			animPos = u.dset.themeAnimFrom + (u.dset.themeAnimTo-u.dset.themeAnimFrom)*t
			animating = true
		} else {
			u.dset.themeAnimStart = time.Time{}
			u.dset.themeAnimFrom = u.dset.themeAnimTo
			animPos = u.dset.themeAnimTo
		}
	}

	segX := w - padH - segW
	if themeWrap {
		y += gtx.Dp(28)
		segX = padH
	}
	tho := op.Offset(image.Pt(segX, y)).Push(gtx.Ops)
	thg := gtx
	thg.Constraints = layout.Constraints{Max: image.Pt(segW, gtx.Dp(38))}
	drawPMThemeSegmented(thg, u.shaper, u.pal, themeLabels, activeThemeIdx, animPos, &u.dset.themeBtns)
	tho.Pop()
	y += gtx.Dp(46)

	if u.dset.themeErr != "" {
		eo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(22))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 1, u.dset.themeErr)
		eo.Pop()
		y += gtx.Dp(24)
	}

	fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
	y += gtx.Dp(14)

	// Language selector pills (wrap cleanly below label on narrow widths).
	lo := op.Offset(image.Pt(padH, y+gtx.Dp(6))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("set.language"))
	lo.Pop()

	pillY := y
	if langWrap {
		pillY = y + gtx.Dp(30)
		lx := padH
		for i := 0; i < 3; i++ {
			lw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, langLabels[i]).Size.X + gtx.Dp(24)
			isAct := u.langSetting == langVals[i] || (u.langSetting == "" && i == 0)
			bo := op.Offset(image.Pt(lx, pillY)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(lw, gtx.Dp(34)))
			u.set.langBtns[i].Layout(bg, func(gtx layout.Context) layout.Dimensions {
				if isAct {
					drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, lw, gtx.Dp(34)), gtx.Dp(ToolRadius), hairline, u.pal.Edge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, image.Rect(0, 0, lw, gtx.Dp(34)), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
				}
				col := u.pal.Muted
				if isAct {
					col = u.pal.Accent
				}
				l2 := op.Offset(image.Pt(gtx.Dp(12), gtx.Dp(8))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, col, text.Start, 1, langLabels[i])
				l2.Pop()
				return layout.Dimensions{Size: image.Pt(lw, gtx.Dp(34))}
			})
			bo.Pop()
			lx += lw + gtx.Dp(6)
		}
		y = pillY + gtx.Dp(46)
	} else {
		lx := padH + innerW
		for i := 2; i >= 0; i-- {
			lw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, langLabels[i]).Size.X + gtx.Dp(24)
			lx -= lw
			isAct := u.langSetting == langVals[i] || (u.langSetting == "" && i == 0)
			bo := op.Offset(image.Pt(lx, y)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(lw, gtx.Dp(34)))
			u.set.langBtns[i].Layout(bg, func(gtx layout.Context) layout.Dimensions {
				if isAct {
					drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, lw, gtx.Dp(34)), gtx.Dp(ToolRadius), hairline, u.pal.Edge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, image.Rect(0, 0, lw, gtx.Dp(34)), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
				}
				col := u.pal.Muted
				if isAct {
					col = u.pal.Accent
				}
				l2 := op.Offset(image.Pt(gtx.Dp(12), gtx.Dp(8))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, col, text.Start, 1, langLabels[i])
				l2.Pop()
				return layout.Dimensions{Size: image.Pt(lw, gtx.Dp(34))}
			})
			bo.Pop()
			lx -= gtx.Dp(6)
		}
		y += gtx.Dp(46)
	}

	rows := []struct {
		lbl     string
		on      bool
		enabled bool
		btn     *widget.Clickable
	}{
		{u.t("set.autostart"), u.prefs.Autostart, true, &u.set.autostartBtn},
		{u.t("set.autoconnect"), u.prefs.AutoConnect, true, &u.set.autoconnectBtn},
		{u.t("set.minimizeToTray"), u.prefs.MinimizeToTray && u.trayAvailable, u.trayAvailable, &u.set.trayBtn},
		{u.t("set.compactSidebar"), u.nav.compactPref, true, &u.dset.compactSideBtn},
	}
	for _, rw := range rows {
		fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
		y += gtx.Dp(12)
		o := op.Offset(image.Pt(padH, y+gtx.Dp(2))).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-gtx.Dp(60)), gtx.Dp(24))}
		col := u.pal.Text
		if !rw.enabled {
			col = u.pal.Disabled
		}
		layoutStyledText(g, u.shaper, pmStyleTable, col, text.Start, 1, rw.lbl)
		o.Pop()
		so := op.Offset(image.Pt(w-padH-gtx.Dp(42), y)).Push(gtx.Ops)
		drawPMSwitch(gtx, u.pal, rw.btn, rw.on, rw.enabled, rw.lbl)
		so.Pop()
		y += gtx.Dp(38)
	}

	// Appearance & Layout dock actions (wrap cleanly onto 2 rows when narrow so both stay reachable).
	fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
	y += gtx.Dp(16)

	o1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	g1 := gtx
	g1.Constraints = layout.Exact(image.Pt(rw, gtx.Dp(38)))
	drawSecondaryGradButton(g1, u.shaper, u.pal, &u.dset.restorePanelsBtn, "", rLbl, len(u.dock.Hidden) > 0, false)
	o1.Pop()

	if !dockBtnsWrap {
		o2 := op.Offset(image.Pt(padH+rw+gtx.Dp(10), y)).Push(gtx.Ops)
		g2 := gtx
		g2.Constraints = layout.Exact(image.Pt(dw, gtx.Dp(38)))
		drawSecondaryGradButton(g2, u.shaper, u.pal, &u.dset.resetDockBtn, "", dLbl, true, false)
		o2.Pop()
	} else {
		y += gtx.Dp(46)
		o2 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		g2 := gtx
		g2.Constraints = layout.Exact(image.Pt(dw, gtx.Dp(38)))
		drawSecondaryGradButton(g2, u.shaper, u.pal, &u.dset.resetDockBtn, "", dLbl, true, false)
		o2.Pop()
	}
	return max(cardH, y+gtx.Dp(54)), animating
}

func (u *UI) saveMTUSetting(now time.Time) bool {
	raw := strings.TrimSpace(u.dset.mtuEd.Text())
	mtu, err := strconv.Atoi(raw)
	if err != nil {
		u.dset.mtuErrKey = "set.mtuErr"
		return false
	}
	if _, err := settings.ValidateMTU(mtu); err != nil {
		u.dset.mtuErrKey = "set.mtuErr"
		return false
	}
	updated, err := u.backend.UpdateSettings(func(s *settings.Settings) error {
		s.DesktopTunMTU = mtu
		return nil
	})
	if err != nil {
		u.dset.mtuErrKey = "set.mtuErrSave"
		u.showToast(now, u.t("toast.settingsFailed"))
		return false
	}
	u.prefs = updated
	u.TunMTU = updated.EffectiveDesktopTunMTU()
	u.dset.mtuErrKey = ""
	u.dset.mtuEd.SetText(strconv.Itoa(u.TunMTU))
	u.showToast(now, u.t("toast.mtuSaved"))
	return true
}

func (u *UI) layoutSettingsNetworkCard(gtx layout.Context, snap core.Snapshot) int {
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	if u.set.killBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.KillSwitch = !s.KillSwitch })
	}
	if u.set.killDisengageBtn.Clicked(gtx) {
		go func() {
			if err := u.backend.DisengageKillSwitch(); err != nil {
				u.queueToastAsync(profiles.RedactError(err))
			} else {
				u.queueToastAsync(u.t("toast.killDisengaged"))
			}
			u.invalidate()
		}()
	}
	if editorSubmitted(gtx, &u.dset.mtuEd) || u.dset.mtuApplyBtn.Clicked(gtx) {
		u.saveMTUSetting(gtx.Now)
	}

	// Real TUN, DNS, IPv6 & Storage status rows.
	tunAvail := u.backend.CheckMode(core.ModeTUN)
	tunState := u.t("set.tunAvailable")
	if !tunAvail.Available {
		tunState = u.t("set.tunUnavailable")
		if tunAvail.Reason != "" {
			tunState += " (" + tunAvail.Reason + ")"
		}
	}
	ipv6State := u.t("set.ipv6Blocked")
	if !u.IPv6Blocked {
		ipv6State = u.t("set.ipv6Tunneled")
	}
	storageState := u.t("health.secure")
	if u.backend.InMemoryOnly() {
		storageState = u.t("health.memory")
	} else if u.backend.SecureStorageUnavailable() {
		storageState = u.t("health.noSecure")
	}

	infoRows := [][2]string{
		{u.t("set.tunStatus"), fmt.Sprintf("%s · %s (MTU %d)", tunState, u.TunName, u.TunMTU)},
		{u.t("set.dnsIpv6"), ipv6State},
		{u.t("set.storage"), storageState},
	}
	infoStacked := make([]bool, len(infoRows))
	infoBlockH := 0
	for i, r := range infoRows {
		lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, r[0])
		vm := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, r[1])
		if lm.Size.X+gtx.Dp(16)+vm.Size.X <= innerW {
			infoBlockH += gtx.Dp(50)
		} else {
			infoStacked[i] = true
			infoBlockH += gtx.Dp(68)
		}
	}

	// TUN MTU field layout metrics (computed before painting the panel card).
	mtuHint := u.t("set.mtuHint")
	mtuHintH := measureWrappedTextHeight(gtx, u.shaper, pmStyleCaption, innerW, mtuHint)
	mtuErrTxt := ""
	mtuErrH := 0
	if u.dset.mtuErrKey != "" {
		mtuErrTxt = u.t(u.dset.mtuErrKey)
		mtuErrH = measureWrappedTextHeight(gtx, u.shaper, pmStyleCaption, innerW, mtuErrTxt)
	}
	mtuBtnLbl := u.t("set.mtuApply")
	mtuBtnW := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, mtuBtnLbl).Size.X + gtx.Dp(28)
	mtuBtnW = max(gtx.Dp(88), mtuBtnW)
	if mtuBtnW > innerW {
		mtuBtnW = innerW
	}
	mtuInW := min(gtx.Dp(140), innerW)
	mtuSideBySide := mtuInW+gtx.Dp(10)+mtuBtnW <= innerW
	mtuInH := gtx.Dp(40)
	mtuRowH := mtuInH
	if !mtuSideBySide {
		mtuRowH = mtuInH + gtx.Dp(8) + mtuInH
	}
	mtuBlockH := gtx.Dp(14+26) + mtuRowH + gtx.Dp(8) + mtuHintH
	if mtuErrTxt != "" {
		mtuBlockH += gtx.Dp(4) + mtuErrH
	}
	mtuBlockH += gtx.Dp(10)

	// Compute exact card height so content never overflows the panel background.
	preH := gtx.Dp(22 + 46 + 16 + 26 + 44)
	if snap.KillSwitchActive {
		preH += gtx.Dp(48)
	}
	cardH := preH + mtuBlockH + infoBlockH + gtx.Dp(12)
	if cardH < gtx.Dp(350) {
		cardH = gtx.Dp(350)
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	y := gtx.Dp(22)
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("set.tabNetworkFull"))
	to.Pop()
	y += gtx.Dp(46)

	// Kill Switch toggle row.
	fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
	y += gtx.Dp(16)
	ko := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("set.killSwitch"))
	ko.Pop()
	so := op.Offset(image.Pt(w-padH-gtx.Dp(42), y)).Push(gtx.Ops)
	drawPMSwitch(gtx, u.pal, &u.set.killBtn, u.prefs.KillSwitch, true, u.t("set.killSwitch"))
	so.Pop()
	y += gtx.Dp(26)
	kd := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	kdg := gtx
	kdg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-gtx.Dp(56)), gtx.Dp(36))}
	layoutStyledText(kdg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, u.t("set.killSwitchHint"))
	kd.Pop()
	y += gtx.Dp(44)

	if snap.KillSwitchActive {
		lbl := u.t("set.disengageKill")
		bw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl).Size.X + gtx.Dp(32)
		bo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(bw, gtx.Dp(36)))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.set.killDisengageBtn, "", lbl, true, true)
		bo.Pop()
		y += gtx.Dp(48)
	}

	// TUN MTU (persisted setting; applied on the next TUN connection, never on the live session).
	fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
	y += gtx.Dp(14)
	mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("set.mtu"))
	mo.Pop()
	y += gtx.Dp(26)

	inH := mtuInH
	inErr := u.dset.mtuErrKey != ""
	inBorder := u.pal.Strong
	if inErr {
		inBorder = u.pal.Error
	} else if gtx.Focused(&u.dset.mtuEd) {
		inBorder = u.pal.Focus
	}
	drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+mtuInW, y+inH), gtx.Dp(InputRadius), hairline, inBorder, u.pal.Deep)
	inClip := clip.Rect(image.Rect(padH, y, padH+mtuInW, y+inH)).Push(gtx.Ops)
	semantic.LabelOp(u.t("set.mtu")).Add(gtx.Ops)
	io := op.Offset(image.Pt(padH+gtx.Dp(12), y+gtx.Dp(9))).Push(gtx.Ops)
	ig := gtx
	ig.Constraints = layout.Exact(image.Pt(max(40, mtuInW-gtx.Dp(24)), inH-gtx.Dp(14)))
	ied := theme.StyledEditor(u.mtheme, u.pal, &u.dset.mtuEd, "1500")
	ied.Font = theme.MonoRegular
	ied.TextSize = 14
	ied.Color = u.pal.Text
	ied.HintColor = u.pal.Axis
	ied.Layout(ig)
	io.Pop()
	inClip.Pop()
	if mtuSideBySide {
		bo := op.Offset(image.Pt(padH+mtuInW+gtx.Dp(10), y)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(mtuBtnW, inH))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.dset.mtuApplyBtn, "", mtuBtnLbl, true, false)
		bo.Pop()
	} else {
		bo := op.Offset(image.Pt(padH, y+inH+gtx.Dp(8))).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(mtuBtnW, inH))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.dset.mtuApplyBtn, "", mtuBtnLbl, true, false)
		bo.Pop()
	}
	y += mtuRowH + gtx.Dp(8)
	ho := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Constraints{Max: image.Pt(innerW, mtuHintH)}
	layoutStyledText(hg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 0, mtuHint)
	ho.Pop()
	y += mtuHintH
	if mtuErrTxt != "" {
		y += gtx.Dp(4)
		eo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, mtuErrH)}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 0, mtuErrTxt)
		eo.Pop()
		y += mtuErrH
	}
	y += gtx.Dp(10)

	for i, r := range infoRows {
		fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
		y += gtx.Dp(14)
		lm := measureStyledText(gtx, u.shaper, pmStyleTable, 1, r[0])
		vm := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, r[1])
		if !infoStacked[i] {
			o1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, r[0])
			o1.Pop()
			o2 := op.Offset(image.Pt(w-padH-vm.Size.X, y+gtx.Dp(2))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleMonoSmall, u.pal.Text, text.Start, 1, r[1])
			o2.Pop()
			y += gtx.Dp(36)
		} else {
			o1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, r[0])
			o1.Pop()
			y += gtx.Dp(22)
			o2 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			g2 := gtx
			g2.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
			layoutStyledText(g2, u.shaper, pmStyleMonoSmall, u.pal.Text, text.Start, 2, r[1])
			o2.Pop()
			y += gtx.Dp(32)
		}
		_ = lm
	}
	return max(cardH, y+gtx.Dp(12))
}

// layoutSettingsShorohCard matches design-handoff/layout/settings.png & light/layout/settings.png:
// 4 switches + Autonomous actions real dropdown on left, live Mascot + "Return to spot" on right.
func (u *UI) layoutSettingsShorohCard(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint, cardOrigin image.Point) (int, bool) {
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	sh := u.prefs.Shoroh
	if u.dset.shorohEnableBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.Shoroh.Enabled = !s.Shoroh.Enabled })
		sh = u.prefs.Shoroh
	}
	if u.dset.shorohRoamBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.Shoroh.RoamOutsideHeader = !s.Shoroh.RoamOutsideHeader })
		sh = u.prefs.Shoroh
	}
	if u.dset.shorohCursorBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.Shoroh.CursorReaction = !s.Shoroh.CursorReaction })
		sh = u.prefs.Shoroh
	}
	if u.dset.shorohReducedBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.Shoroh.ReducedMotion = !s.Shoroh.ReducedMotion })
		u.ReducedMotion = u.prefs.Shoroh.ReducedMotion
		sh = u.prefs.Shoroh
	}
	if u.dset.shorohFreqBtn.Clicked(gtx) {
		u.toggleDropdown("mascot-freq", gtx.Now)
	}
	if u.dset.shorohResetBtn.Clicked(gtx) {
		u.resetShorohPosition(gtx.Now)
	}

	showPreview := bp != bpCompact && innerW >= gtx.Dp(620)
	cardH := gtx.Dp(460)
	if !showPreview {
		cardH = gtx.Dp(496)
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	y := gtx.Dp(22)
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("set.tabShoroh"))
	to.Pop()
	y += gtx.Dp(44)

	leftW := innerW
	if showPreview {
		leftW = int(float32(innerW) * 0.60)
	}

	rows := []struct {
		lbl string
		on  bool
		btn *widget.Clickable
	}{
		{u.t("shoroh.showMascot"), sh.Enabled, &u.dset.shorohEnableBtn},
		{u.t("shoroh.roamOutside"), sh.RoamOutsideHeader, &u.dset.shorohRoamBtn},
		{u.t("shoroh.reactCursor"), sh.CursorReaction, &u.dset.shorohCursorBtn},
		{u.t("shoroh.reduceMotion"), sh.ReducedMotion, &u.dset.shorohReducedBtn},
	}
	for _, rw := range rows {
		fillRect(gtx.Ops, image.Rect(padH, y, padH+leftW, y+hairline), u.pal.Line)
		y += gtx.Dp(16)
		o := op.Offset(image.Pt(padH, y+gtx.Dp(2))).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(80, leftW-gtx.Dp(56)), gtx.Dp(24))}
		layoutStyledText(g, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, rw.lbl)
		o.Pop()
		so := op.Offset(image.Pt(padH+leftW-gtx.Dp(42), y)).Push(gtx.Ops)
		drawPMSwitch(gtx, u.pal, rw.btn, rw.on, true, rw.lbl)
		so.Pop()
		y += gtx.Dp(42)
	}

	// Autonomous actions dropdown (matching settings.png).
	y += gtx.Dp(8)
	fl := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("shoroh.autonomousLabel"))
	fl.Pop()
	y += gtx.Dp(24)

	freqOpts := []string{"never", "rarely", "sometimes", "often"}
	minDDW := gtx.Dp(200)
	for _, f := range freqOpts {
		if fw := measureSelectDropdownWidth(gtx, u.shaper, u.shorohFreqLabel(f)); fw > minDDW {
			minDDW = fw
		}
	}
	ddW := min(max(gtx.Dp(260), minDDW), leftW)
	ddH := gtx.Dp(ButtonH)
	do := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	dg := gtx
	dg.Constraints = layout.Exact(image.Pt(ddW, ddH))
	drawSelectDropdown(dg, u.shaper, u.pal, &u.dset.shorohFreqBtn, u.shorohFreqLabel(sh.AutonomousFreq), true)
	do.Pop()

	// Register real floating dropdown menu for Autonomous actions.
	if u.openDropdownID == "mascot-freq" {
		anchorY := cardOrigin.Y + y - u.dset.scrollList.Position.Offset
		anchor := image.Rect(cardOrigin.X+padH, anchorY, cardOrigin.X+padH+ddW, anchorY+ddH)
		items := make([]pmDropdownItem, 0, len(freqOpts))
		for _, opt := range freqOpts {
			val := opt
			items = append(items, pmDropdownItem{
				Label:    u.shorohFreqLabel(val),
				Selected: sh.AutonomousFreq == val,
				OnSelect: func() {
					u.updatePrefs(func(s *settings.Settings) { s.Shoroh.AutonomousFreq = val })
				},
			})
		}
		u.registerDropdownOverlay("mascot-freq", anchor, false, ddW, items)
	}

	animating := false
	if showPreview {
		rx := padH + leftW + gtx.Dp(24)
		rw := max(140, w-padH-rx)
		sz := min(rw, gtx.Dp(196))
		cx := rx + (rw-sz)/2
		previewR := image.Rect(cx, gtx.Dp(48), cx+sz, gtx.Dp(48)+sz)
		if u.drawShorohWidget(gtx, snap, previewR) {
			animating = true
		}
		rstLbl := u.t("shoroh.returnSpot")
		bw := max(gtx.Dp(164), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, rstLbl).Size.X+gtx.Dp(32))
		bx := rx + (rw-bw)/2
		bo := op.Offset(image.Pt(bx, gtx.Dp(284))).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(bw, gtx.Dp(40)))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.dset.shorohResetBtn, "", rstLbl, true, false)
		bo.Pop()
	} else {
		// Compact fallback: still show Reset position button cleanly below dropdown.
		y += gtx.Dp(ButtonH) + gtx.Dp(14)
		rstLbl := u.t("shoroh.returnSpot")
		bw := min(innerW, max(gtx.Dp(164), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, rstLbl).Size.X+gtx.Dp(32)))
		bo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(bw, gtx.Dp(38)))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.dset.shorohResetBtn, "", rstLbl, true, false)
		bo.Pop()
	}
	return cardH, animating
}

func (u *UI) shorohFreqLabel(freq string) string {
	switch freq {
	case "never":
		return u.t("shoroh.freqNever")
	case "rarely":
		return u.t("shoroh.freqRarely")
	case "often":
		return u.t("shoroh.freqOften")
	default:
		return u.t("shoroh.freqSometimes")
	}
}

func (u *UI) layoutSettingsUpdatesCard(gtx layout.Context) int {
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hairline := max(1, gtx.Dp(1))

	if u.set.autoCheckBtn.Clicked(gtx) {
		u.updatePrefs(func(s *settings.Settings) { s.AutoUpdateCheck = !s.AutoUpdateCheck })
	}
	if u.set.checkBtn.Clicked(gtx) {
		u.checkForUpdateAsync()
	}

	u.asyncMu.Lock()
	checking := u.set.async.checking
	downloading := u.set.async.downloading
	checkErr := u.set.async.checkErr
	checkOK := u.set.async.checkOK
	checkedAt := u.set.async.checkedAt
	dlDone, dlTotal := u.set.async.dlDone, u.set.async.dlTotal
	u.asyncMu.Unlock()

	rel := u.knownRelease()
	hasRel := rel != nil && rel.UpdateAvailable
	hasAsset := hasRel && strings.TrimSpace(rel.AssetURL) != ""
	skipped := false
	if hasRel {
		skipped = sameReleaseVersion(u.prefs.SkippedVersion, rel.Version)
	}

	if hasRel && hasAsset && !downloading && u.set.installBtn.Clicked(gtx) {
		u.installUpdateAsync(rel)
		u.asyncMu.Lock()
		downloading = u.set.async.downloading
		u.asyncMu.Unlock()
	}
	if hasRel && hasAsset && !skipped && !downloading && u.set.skipBtn.Clicked(gtx) {
		v := rel.Version
		if u.updatePrefs(func(st *settings.Settings) { st.SkippedVersion = v }) {
			skipped = true
		}
	}

	installLbl := u.t("set.install")
	if downloading {
		installLbl = u.t("set.downloading")
	}
	installW := 0
	skipW := 0
	skipNoteW := 0
	actionsWrap := false
	skipNoteBelow := false
	if hasAsset {
		installW = measurePrimaryButtonWidth(gtx, u.shaper, "", u.t("set.install"))
		if dl := measurePrimaryButtonWidth(gtx, u.shaper, "", u.t("set.downloading")); dl > installW {
			installW = dl
		}
		installW = min(innerW, installW)
		if skipped {
			skipNoteW = measureStyledText(gtx, u.shaper, pmStyleCaption, 1, u.t("set.skipped")).Size.X
			skipNoteBelow = installW+gtx.Dp(theme.Space12)+skipNoteW > innerW
		} else {
			skipW = min(innerW, measureSecondaryButtonWidth(gtx, u.shaper, "", u.t("set.skip")))
			actionsWrap = installW+gtx.Dp(theme.Space8)+skipW > innerW
		}
	}

	cardH := gtx.Dp(320)
	if actionsWrap {
		cardH += gtx.Dp(48)
	}
	if skipNoteBelow {
		cardH += gtx.Dp(24)
	}
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	y := gtx.Dp(22)
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("set.tabUpdates"))
	to.Pop()
	y += gtx.Dp(46)

	fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
	y += gtx.Dp(16)
	ao := op.Offset(image.Pt(padH, y+gtx.Dp(2))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("set.autoUpdates"))
	ao.Pop()
	so := op.Offset(image.Pt(w-padH-gtx.Dp(42), y)).Push(gtx.Ops)
	drawPMSwitch(gtx, u.pal, &u.set.autoCheckBtn, u.prefs.AutoUpdateCheck, true, u.t("set.autoUpdates"))
	so.Pop()
	y += gtx.Dp(50)

	verLine := u.tf("set.currentVersion", displayVersion(AppVersion()))
	vo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleMono, u.pal.Muted, text.Start, 1, verLine)
	vo.Pop()
	y += gtx.Dp(36)

	chkLbl := u.t("set.checkNow")
	if checking {
		chkLbl = u.t("set.checking")
	}
	cw := min(innerW, max(measureSecondaryButtonWidth(gtx, u.shaper, "refresh", u.t("set.checkNow")),
		measureSecondaryButtonWidth(gtx, u.shaper, "refresh", u.t("set.checking"))))
	bo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(cw, gtx.Dp(38)))
	drawSecondaryGradButton(bg, u.shaper, u.pal, &u.set.checkBtn, "refresh", chkLbl, !checking && !downloading, false)
	bo.Pop()
	y += gtx.Dp(54)

	switch {
	case checking:
		mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("set.checking"))
		mo.Pop()
	case checkErr:
		mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 1, u.t("toast.checkFailed"))
		mo.Pop()
	case hasRel:
		cur := strings.TrimSpace(rel.CurrentVersion)
		if cur == "" {
			cur = AppVersion()
		}
		msg := fmt.Sprintf("%s %s → %s", u.t("set.updateAvailable"), displayVersion(cur), displayVersion(rel.Version))
		mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(26))}
		layoutStyledText(mg, u.shaper, pmStyleTableBold, u.pal.Accent, text.Start, 1, msg)
		mo.Pop()
	default:
		if lbl, ok := u.updateUpToDateStatus(gtx.Now, checking, checkErr, checkOK, checkedAt); ok {
			mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, lbl)
			mo.Pop()
		}
	}

	actionsY := gtx.Dp(252)
	if hasRel && downloading {
		progY := gtx.Dp(247)
		progH := max(2, gtx.Dp(theme.ProgressHeight))
		progW := max(1, w-2*padH)
		var frac float32
		if dlTotal > 0 {
			frac = float32(float64(dlDone) / float64(dlTotal))
			if frac > 1 {
				frac = 1
			}
		}
		fillRRect(gtx.Ops, image.Rect(padH, progY, padH+progW, progY+progH), gtx.Dp(theme.RadiusXS), u.pal.Line)
		if frac > 0 {
			fillRRect(gtx.Ops, image.Rect(padH, progY, padH+int(float32(progW)*frac), progY+progH), gtx.Dp(theme.RadiusXS), u.pal.Accent)
		}
		actionsY = gtx.Dp(258)
	}

	if hasRel {
		switch {
		case hasAsset:
			actionH := gtx.Dp(38)
			installEnabled := !downloading && strings.TrimSpace(rel.AssetURL) != ""
			installX, installY := padH, actionsY
			drawInstall := func() {
				io := op.Offset(image.Pt(installX, installY)).Push(gtx.Ops)
				ig := gtx
				ig.Constraints = layout.Exact(image.Pt(installW, actionH))
				drawCreamPrimaryButton(ig, u.shaper, u.pal, &u.set.installBtn, "", installLbl, installEnabled, u.pal.Panel)
				io.Pop()
			}
			if actionsWrap || skipped {
				drawInstall()
				if skipped {
					noteX, noteY, noteW := padH+installW+gtx.Dp(theme.Space12), installY+(actionH-gtx.Dp(18))/2, max(1, innerW-installW-gtx.Dp(theme.Space12))
					if skipNoteBelow {
						noteX, noteY, noteW = padH, installY+actionH+gtx.Dp(6), innerW
					}
					no := op.Offset(image.Pt(noteX, noteY)).Push(gtx.Ops)
					ng := gtx
					ng.Constraints = layout.Constraints{Max: image.Pt(noteW, gtx.Dp(20))}
					layoutStyledText(ng, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("set.skipped"))
					no.Pop()
				}
			} else {
				drawInstall()
				if skipW > 0 {
					so := op.Offset(image.Pt(padH+installW+gtx.Dp(theme.Space8), actionsY)).Push(gtx.Ops)
					sg := gtx
					sg.Constraints = layout.Exact(image.Pt(skipW, actionH))
					drawSecondaryGradButton(sg, u.shaper, u.pal, &u.set.skipBtn, "", u.t("set.skip"), !downloading, false)
					so.Pop()
				}
			}
			if actionsWrap && !skipped && skipW > 0 {
				so := op.Offset(image.Pt(padH, actionsY+gtx.Dp(38)+gtx.Dp(theme.Space8))).Push(gtx.Ops)
				sg := gtx
				sg.Constraints = layout.Exact(image.Pt(skipW, gtx.Dp(38)))
				drawSecondaryGradButton(sg, u.shaper, u.pal, &u.set.skipBtn, "", u.t("set.skip"), !downloading, false)
				so.Pop()
			}
		default:
			mo := op.Offset(image.Pt(padH, actionsY)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(24))}
			layoutStyledText(mg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("notice.noAsset"))
			mo.Pop()
		}
	}
	return cardH
}

// layoutSettingsAboutCard implements defect B3: version, OS/arch, and runtime
// details live cleanly in Settings -> About (never cluttering Overview!).
func (u *UI) layoutSettingsAboutCard(gtx layout.Context) int {
	w := gtx.Constraints.Max.X
	padH := gtx.Dp(PanelInset)
	hairline := max(1, gtx.Dp(1))

	if u.dset.aboutExportBtn.Clicked(gtx) {
		u.exportBundleAsync()
	}

	cardH := gtx.Dp(340)
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	y := gtx.Dp(22)
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("set.tabAbout"))
	to.Pop()
	y += gtx.Dp(46)

	rows := [][2]string{
		{u.t("about.app"), "protoM Desktop"},
		{u.t("about.version"), displayVersion(AppVersion())},
		{u.t("about.platform"), runtime.GOOS + "/" + runtime.GOARCH},
		{u.t("about.runtime"), runtime.Version()},
	}
	for _, r := range rows {
		fillRect(gtx.Ops, image.Rect(padH, y, w-padH, y+hairline), u.pal.Line)
		y += gtx.Dp(14)
		o1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, r[0])
		o1.Pop()
		vm := measureStyledText(gtx, u.shaper, pmStyleMono, 1, r[1])
		o2 := op.Offset(image.Pt(max(padH+gtx.Dp(140), w-padH-vm.Size.X), y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleMono, u.pal.Text, text.Start, 1, r[1])
		o2.Pop()
		y += gtx.Dp(36)
	}

	y += gtx.Dp(14)
	expLbl := u.t("diag.exportReport")
	if u.isExporting() {
		expLbl = u.t("log.exporting")
	}
	ew := min(max(gtx.Dp(80), w-2*padH), measureSecondaryButtonWidth(gtx, u.shaper, "import", expLbl))
	eo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(ew, gtx.Dp(38)))
	drawSecondaryGradButton(eg, u.shaper, u.pal, &u.dset.aboutExportBtn, "import", expLbl, !u.isExporting(), false)
	eo.Pop()
	return cardH
}
