package gui

import (
	"context"
	"image"
	"image/color"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
)

// =============================================================================
// Settings sheet: General · Network · Subscriptions · Updates
// =============================================================================

type settingsTab int

const (
	settingsTabGeneral settingsTab = iota
	settingsTabNetwork
	settingsTabSubs
	settingsTabUpdates
	settingsTabCount
)

// subscriptionIntervals backs the auto-update segmented control
// (index 0 = off).
var subscriptionIntervals = [4]int{0, 6, 12, 24}

type subRowWidgets struct {
	autoBtn   widget.Clickable
	updateBtn widget.Clickable
	deleteBtn widget.Clickable
}

// settingsAsync holds results of background settings work. Guarded by
// UI.asyncMu; applied on the frame goroutine by drainSettingsAsync.
type settingsAsync struct {
	subAdding       bool
	subUpdating     map[string]bool
	subsUpdatingAll bool
	clearSubForm    bool
	refreshProfiles bool
	reloadPrefs     bool

	checking       bool
	checkedAt      time.Time
	checkErr       bool
	checkOK        bool
	checkedRelease *updater.ReleaseInfo

	downloading    bool
	dlDone         int64
	dlTotal        int64
	restartPending bool

	killBusy bool
}

type settingsState struct {
	tab     settingsTab
	tabBtns [settingsTabCount]widget.Clickable
	list    widget.List

	// General
	langBtns       [3]widget.Clickable
	autostartBtn   widget.Clickable
	autoconnectBtn widget.Clickable
	trayBtn        widget.Clickable

	// Network & security
	killBtn          widget.Clickable
	killDisengageBtn widget.Clickable
	splitBtns        [3]widget.Clickable
	domainEd         widget.Editor
	cidrEd           widget.Editor
	domainAddBtn     widget.Clickable
	cidrAddBtn       widget.Clickable
	domainErr        string
	cidrErr          string
	domainDel        []widget.Clickable
	cidrDel          []widget.Clickable

	// Subscriptions
	subURLEd         widget.Editor
	subNameEd        widget.Editor
	subIntervalBtns  [4]widget.Clickable
	subInterval      int
	subAddBtn        widget.Clickable
	subURLErr        string
	subUpdateAllBtn  widget.Clickable
	subRows          map[string]*subRowWidgets
	confirmSubID     string
	confirmUntil     time.Time
	confirmDelBtn    widget.Clickable
	confirmCancelBtn widget.Clickable

	// Updates
	autoCheckBtn widget.Clickable
	checkBtn     widget.Clickable
	installBtn   widget.Clickable
	skipBtn      widget.Clickable

	async settingsAsync
}

func (u *UI) initSettingsWidgets() {
	s := &u.set
	s.list.Axis = layout.Vertical
	for _, ed := range []*widget.Editor{&s.domainEd, &s.cidrEd, &s.subURLEd, &s.subNameEd} {
		ed.SingleLine = true
		ed.Submit = true
	}
	s.domainEd.MaxLen = 253
	s.cidrEd.MaxLen = 64
	s.subURLEd.MaxLen = 2048
	s.subNameEd.MaxLen = 80
	s.subInterval = 3
	s.subRows = make(map[string]*subRowWidgets)
	s.async.subUpdating = make(map[string]bool)

	// TUN MTU editor (Network & protection).
	u.dset.mtuEd.SingleLine = true
	u.dset.mtuEd.Submit = true
	u.dset.mtuEd.MaxLen = 10
	u.dset.mtuEd.SetText(strconv.Itoa(u.prefs.EffectiveDesktopTunMTU()))
}

// reloadPrefs refreshes the cached persisted settings from the backend.
func (u *UI) reloadPrefs() {
	u.prefs = u.backend.GetSettings()
	u.TunMTU = u.prefs.EffectiveDesktopTunMTU()
	if u.prefs.Language != u.langSetting {
		u.applyLanguageSetting(u.prefs.Language, false)
	}
}

// persistSelection stores the active profile and selected mode so the next
// launch restores them.
func (u *UI) persistSelection() {
	id, mode := u.activeProfileID, string(u.selectedMode)
	if u.prefs.SelectedProfileID == id && u.prefs.SelectedMode == mode {
		return
	}
	u.prefs.SelectedProfileID = id
	u.prefs.SelectedMode = mode
	if updated, err := u.backend.UpdateSettings(func(s *settings.Settings) error {
		s.SelectedProfileID = id
		s.SelectedMode = mode
		return nil
	}); err == nil {
		u.prefs = updated
	}
}

// applyLanguageSetting switches the whole UI (and, via onLangChanged, the
// tray menu) to the given setting without restarting.
func (u *UI) applyLanguageSetting(setting string, persist bool) {
	if setting == "" {
		setting = LangSettingAuto
	}
	if persist {
		updated, err := u.backend.UpdateSettings(func(s *settings.Settings) error {
			s.Language = setting
			return nil
		})
		if err != nil {
			u.showToast(time.Time{}, u.t("toast.settingsFailed"))
			return
		}
		u.prefs = updated
	}
	u.langSetting = setting
	prev := u.loc.Lang
	u.loc = NewLocalizer(ResolveLanguage(setting))
	if len(u.importRaw) > 0 {
		u.evaluateImportBuffer() // relabel the write-only summary
	}
	if u.loc.Lang != prev {
		if fn := u.onLangChanged; fn != nil {
			lang := u.loc.Lang
			go fn(lang)
		}
	}
}

func (u *UI) updatePrefs(fn func(*settings.Settings)) bool {
	updated, err := u.backend.UpdateSettings(func(s *settings.Settings) error {
		fn(s)
		return nil
	})
	if err != nil {
		u.showToast(time.Time{}, u.t("toast.settingsFailed"))
		return false
	}
	u.prefs = updated
	u.TunMTU = updated.EffectiveDesktopTunMTU()
	return true
}

// availableUpdate returns the newest known release that is newer than the
// running build and was not skipped by the user, or nil.
func (u *UI) availableUpdate() *updater.ReleaseInfo {
	rel := u.knownRelease()
	if rel == nil || !rel.UpdateAvailable {
		return nil
	}
	if sameReleaseVersion(u.prefs.SkippedVersion, rel.Version) {
		return nil
	}
	return rel
}

// updateBannerRelease returns the release shown by the persistent Overview
// update banner. It respects explicit disabling of automatic update checks;
// manual checks remain usable in Settings even while disabled.
func (u *UI) updateBannerRelease() *updater.ReleaseInfo {
	if !u.prefs.AutoUpdateCheck {
		return nil
	}
	rel := u.availableUpdate()
	if rel == nil {
		return nil
	}
	if u.updateNotice.dismissedVersions[updateNoticeVersionKey(rel.Version)] {
		return nil
	}
	return rel
}

// sameReleaseVersion compares release tags using the updater's semantic
// version equivalence (optional leading "v"/"V", missing patch, +build metadata).
func sameReleaseVersion(a, b string) bool {
	return updater.IsVersionSkipped(a, b)
}

// knownRelease returns the newest available release from the manual check
// result and the backend's cached background check. Both are non-blocking.
// A stale manual result must not shadow a newer release found in the background.
func (u *UI) knownRelease() *updater.ReleaseInfo {
	u.asyncMu.Lock()
	manual := u.set.async.checkedRelease
	u.asyncMu.Unlock()
	bg := u.backend.LatestUpdate()
	manualAvailable := manual != nil && manual.UpdateAvailable
	bgAvailable := bg != nil && bg.UpdateAvailable
	switch {
	case manualAvailable && bgAvailable:
		if updater.CompareVersions(manual.Version, bg.Version) < 0 {
			return bg
		}
		return manual
	case manualAvailable:
		return manual
	case bgAvailable:
		return bg
	default:
		return manual
	}
}

func (u *UI) drainSettingsAsync(now time.Time) {
	u.asyncMu.Lock()
	a := &u.set.async
	refresh, reload, clearForm := a.refreshProfiles, a.reloadPrefs, a.clearSubForm
	restart := a.restartPending
	a.refreshProfiles, a.reloadPrefs, a.clearSubForm, a.restartPending = false, false, false, false
	u.asyncMu.Unlock()

	if refresh {
		u.RefreshProfiles()
	}
	if reload {
		u.reloadPrefs()
	}
	if clearForm {
		u.set.subURLEd.SetText("")
		u.set.subNameEd.SetText("")
		u.set.subURLErr = ""
	}
	if restart && u.onRestart != nil {
		go u.onRestart()
	}
	if u.set.confirmSubID != "" && !u.set.confirmUntil.IsZero() && !now.Before(u.set.confirmUntil) {
		u.set.confirmSubID = ""
	}
}

// ---- background actions ------------------------------------------------------

func (u *UI) disengageKillSwitchAsync() {
	u.asyncMu.Lock()
	if u.set.async.killBusy {
		u.asyncMu.Unlock()
		return
	}
	u.set.async.killBusy = true
	u.asyncMu.Unlock()
	okMsg, failMsg := u.t("toast.killOff"), u.t("toast.killOffFailed")
	go func() {
		err := u.backend.DisengageKillSwitch()
		u.asyncMu.Lock()
		u.set.async.killBusy = false
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(failMsg)
		} else {
			u.queueToastAsync(okMsg)
		}
	}()
}

func (u *UI) addSubscriptionAsync(name, rawURL string, autoUpdate bool, interval int) {
	u.asyncMu.Lock()
	if u.set.async.subAdding {
		u.asyncMu.Unlock()
		return
	}
	u.set.async.subAdding = true
	u.asyncMu.Unlock()
	loc := u.loc
	go func() {
		_, res, err := u.backend.AddSubscription(name, rawURL, autoUpdate, interval)
		u.asyncMu.Lock()
		u.set.async.subAdding = false
		u.set.async.refreshProfiles = true
		u.set.async.reloadPrefs = true
		if err == nil {
			u.set.async.clearSubForm = true
		}
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(loc.T("toast.subAddFailed"))
		} else {
			u.queueToastAsync(loc.F("toast.subAdded", loc.N("profiles", res.Total)))
		}
	}()
}

func (u *UI) updateSubscriptionAsync(id string) {
	u.asyncMu.Lock()
	if u.set.async.subUpdating[id] || u.set.async.subsUpdatingAll {
		u.asyncMu.Unlock()
		return
	}
	u.set.async.subUpdating[id] = true
	u.asyncMu.Unlock()
	loc := u.loc
	go func() {
		res, err := u.backend.UpdateSubscription(id)
		u.asyncMu.Lock()
		delete(u.set.async.subUpdating, id)
		u.set.async.refreshProfiles = true
		u.set.async.reloadPrefs = true
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(loc.T("toast.subUpdateFailed"))
		} else {
			u.queueToastAsync(loc.F("toast.subUpdated", res.Added, res.Updated, res.Removed))
		}
	}()
}

func (u *UI) updateAllSubscriptionsAsync() {
	u.asyncMu.Lock()
	if u.set.async.subsUpdatingAll {
		u.asyncMu.Unlock()
		return
	}
	u.set.async.subsUpdatingAll = true
	u.asyncMu.Unlock()
	loc := u.loc
	go func() {
		err := u.backend.UpdateAllSubscriptions()
		u.asyncMu.Lock()
		u.set.async.subsUpdatingAll = false
		u.set.async.refreshProfiles = true
		u.set.async.reloadPrefs = true
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(loc.T("toast.subUpdateFailed"))
		} else {
			u.queueToastAsync(loc.T("toast.subsUpdated"))
		}
	}()
}

func (u *UI) checkForUpdateAsync() {
	u.asyncMu.Lock()
	if u.set.async.checking || u.set.async.downloading {
		u.asyncMu.Unlock()
		return
	}
	u.set.async.checking = true
	u.set.async.checkErr = false
	u.set.async.checkOK = false
	u.asyncMu.Unlock()
	loc := u.loc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rel, err := u.backend.CheckForUpdate(ctx)
		u.asyncMu.Lock()
		u.set.async.checking = false
		u.set.async.checkedAt = time.Now()
		u.set.async.checkErr = err != nil
		u.set.async.checkOK = err == nil
		if err == nil {
			u.set.async.checkedRelease = rel
		}
		u.set.async.reloadPrefs = true
		u.asyncMu.Unlock()
		switch {
		case err != nil:
			u.queueToastAsync(loc.T("toast.checkFailed"))
		case rel == nil || !rel.UpdateAvailable:
			u.queueToastAsync(loc.T("toast.upToDate"))
		default:
			u.invalidate()
		}
	}()
}

// updateUpToDateStatus reports whether the Updates UI may present the
// "up to date" result and returns its localized status line. A completed
// successful check (checkOK) is required: an in-flight request, a failed
// attempt, or a persisted LastUpdateCheck timestamp from an earlier attempt is
// never sufficient on its own.
func (u *UI) updateUpToDateStatus(now time.Time, checking, checkErr, checkOK bool, checkedAt time.Time) (string, bool) {
	if checking || checkErr || !checkOK {
		return "", false
	}
	msg := u.t("set.upToDate")
	if !checkedAt.IsZero() {
		msg += " · " + u.tf("set.checked", u.loc.Ago(now, checkedAt))
	}
	return msg, true
}

// downloadAndApplyUpdateAsync starts the existing verified download/apply flow
// in the background unless another update download is already in flight. The
// callback runs on the worker goroutine after the shared downloading flag has
// been cleared; callers that return to the frame goroutine must hand results
// back through asyncMu/invalidate. It returns true when the worker was started.
func (u *UI) downloadAndApplyUpdateAsync(rel *updater.ReleaseInfo, done func(error)) bool {
	if rel == nil {
		return false
	}
	u.asyncMu.Lock()
	if u.set.async.downloading {
		u.asyncMu.Unlock()
		return false
	}
	u.set.async.downloading = true
	u.set.async.dlDone, u.set.async.dlTotal = 0, rel.AssetSize
	u.asyncMu.Unlock()
	info := *rel
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_, err := u.backend.DownloadAndApplyUpdate(ctx, &info, func(done, total int64) {
			u.asyncMu.Lock()
			u.set.async.dlDone, u.set.async.dlTotal = done, total
			u.asyncMu.Unlock()
			u.invalidate()
		})
		u.asyncMu.Lock()
		u.set.async.downloading = false
		u.asyncMu.Unlock()
		if done != nil {
			done(err)
		}
		u.invalidate()
	}()
	return true
}

func (u *UI) updateDownloading() bool {
	u.asyncMu.Lock()
	defer u.asyncMu.Unlock()
	return u.set.async.downloading
}

func (u *UI) updateDownloadProgress() (done, total int64) {
	u.asyncMu.Lock()
	defer u.asyncMu.Unlock()
	return u.set.async.dlDone, u.set.async.dlTotal
}

// installUpdateAsync preserves the existing manual Settings -> Updates
// "Install & restart" flow (explicitly labelled as installing and restarting).
func (u *UI) installUpdateAsync(rel *updater.ReleaseInfo) {
	if rel == nil {
		return
	}
	loc := u.loc
	_ = u.downloadAndApplyUpdateAsync(rel, func(err error) {
		u.asyncMu.Lock()
		if err == nil {
			u.set.async.restartPending = true
		}
		u.asyncMu.Unlock()
		if err != nil {
			u.queueToastAsync(loc.T("toast.updateFailed"))
		} else {
			u.queueToastAsync(loc.T("toast.updateInstalled"))
		}
	})
}

// ---- validation helpers --------------------------------------------------------

// normalizeDomainEntry validates a split-tunnel domain ("example.com",
// "*.example.com", ".example.com") and returns its canonical lowercase form.
func normalizeDomainEntry(raw string) (string, bool) {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimSuffix(d, ".")
	if d == "" || len(d) > 253 || strings.ContainsAny(d, " /:@\t") {
		return "", false
	}
	body := strings.TrimPrefix(strings.TrimPrefix(d, "*."), ".")
	if body == "" {
		return "", false
	}
	for _, label := range strings.Split(body, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r > 127) {
				return "", false
			}
		}
	}
	return d, true
}

// normalizeCIDREntry accepts "10.0.0.0/8", "2001:db8::/32" or a bare IP
// (converted to a host prefix) and returns the masked canonical prefix.
func normalizeCIDREntry(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String(), true
	}
	return "", false
}

func (u *UI) saveSplitTunnel(st settings.SplitTunnelSettings) bool {
	if err := u.backend.SetSplitTunnel(st); err != nil {
		u.showToast(time.Time{}, u.t("toast.splitFailed"))
		return false
	}
	u.prefs = u.backend.GetSettings()
	return true
}

func splitModeIndex(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case settings.SplitTunnelExclude, "bypass":
		return 1
	case settings.SplitTunnelInclude, "only":
		return 2
	default:
		return 0
	}
}

var splitModes = [3]string{settings.SplitTunnelDisabled, settings.SplitTunnelExclude, settings.SplitTunnelInclude}

// ---- layout -------------------------------------------------------------------

func (u *UI) layoutSettingsSheet(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	totalH := gtx.Constraints.Max.Y
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	hdr := u.layoutSheetHeader(gtx, u.t("set.title"), "")

	for i := range u.set.tabBtns {
		if u.set.tabBtns[i].Clicked(gtx) {
			u.set.tab = settingsTab(i)
			u.set.confirmSubID = ""
			u.set.list.Position = layout.Position{}
		}
	}

	y := hdr.Size.Y + gtx.Dp(theme.Space16)
	tOff := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Exact(image.Pt(innerW, gtx.Dp(theme.SegmentedHeight)))
	drawSegmentedTabs(tg, u.shaper, u.set.tabBtns[:], []string{
		u.t("set.tab.general"), u.t("set.tab.network"), u.t("set.tab.subs"), u.t("set.tab.updates"),
	}, int(u.set.tab), true)
	tOff.Pop()
	y += gtx.Dp(theme.SegmentedHeight) + gtx.Dp(theme.Space8)

	// Pre-process actions before drawing (Gio clickables report last frame's
	// clicks; handling them first keeps state and visuals consistent).
	switch u.set.tab {
	case settingsTabGeneral:
		u.processGeneralActions(gtx)
	case settingsTabNetwork:
		u.processNetworkActions(gtx, snap)
	case settingsTabSubs:
		u.processSubscriptionActions(gtx)
	case settingsTabUpdates:
		u.processUpdateActions(gtx)
	}

	bodyH := max(0, totalH-y)
	bOff := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(w, bodyH))
	u.set.list.Layout(bg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		gtx.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, 1<<20)}
		var h int
		switch u.set.tab {
		case settingsTabGeneral:
			h = u.layoutSettingsGeneral(gtx)
		case settingsTabNetwork:
			h = u.layoutSettingsNetwork(gtx, snap)
		case settingsTabSubs:
			h = u.layoutSettingsSubscriptions(gtx)
		case settingsTabUpdates:
			h = u.layoutSettingsUpdates(gtx)
		}
		return layout.Dimensions{Size: image.Pt(w, h+gtx.Dp(theme.Space24))}
	})
	bOff.Pop()
}

// textAt draws styled text at (x, y) within maxW and returns its dimensions.
func (u *UI) textAt(gtx layout.Context, x, y, maxW int, st theme.TextStyle, col color.NRGBA, maxLines int, s string) layout.Dimensions {
	o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	g := gtx
	g.Constraints = layout.Constraints{Max: image.Pt(max(1, maxW), gtx.Dp(600))}
	d := layoutStyledText(g, u.shaper, st, col, text.Start, maxLines, s)
	o.Pop()
	return d
}

// at lays out fn at (x, y) under exact or bounded constraints.
func at(gtx layout.Context, x, y int, cons layout.Constraints, fn func(gtx layout.Context) layout.Dimensions) layout.Dimensions {
	o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	g := gtx
	g.Constraints = cons
	d := fn(g)
	o.Pop()
	return d
}

// sectionOverline draws an overline at the standard 24dp top / 8dp bottom
// rhythm (§5.4) with an optional mono count, returning the new y.
func (u *UI) sectionOverline(gtx layout.Context, y int, label, count string) int {
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := gtx.Constraints.Max.X - 2*gutter
	y += gtx.Dp(theme.Space24)
	d := u.textAt(gtx, gutter, y, innerW, theme.StyleOverline, theme.TextTertiary, 1, label)
	if count != "" {
		cm := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, count)
		u.textAt(gtx, gutter+d.Size.X+gtx.Dp(theme.Space8), y+(d.Size.Y-cm.Size.Y)/2, innerW, theme.StyleMonoSmall, theme.TextTertiary, 1, count)
	}
	return y + d.Size.Y + gtx.Dp(theme.Space8)
}

func (u *UI) rowSeparator(gtx layout.Context, y int) {
	gutter := gtx.Dp(theme.GutterDesktop)
	hairline := max(1, gtx.Dp(theme.DividerHeight))
	fillRect(gtx.Ops, image.Rect(gutter, y-hairline, gtx.Constraints.Max.X, y), theme.LineSubtle)
}

// layoutInput draws a 40dp input well (bg.base, 1dp line.default, cream when
// focused, brick on error) holding a single-line editor.
func (u *UI) layoutInput(gtx layout.Context, x, y, w int, ed *widget.Editor, hint string, mono, errBorder bool) int {
	h := gtx.Dp(theme.InputHeight)
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	border := theme.LineDefault
	switch {
	case errBorder:
		border = theme.StatusDanger
	case gtx.Focused(ed):
		border = theme.AccentBase
	}
	drawBorderedRRect(gtx.Ops, image.Rect(x, y, x+w, y+h), gtx.Dp(theme.RadiusMD), hairline, border, theme.BgBase)
	pad := gtx.Dp(theme.InputPadH)
	o := op.Offset(image.Pt(x+pad, y+gtx.Dp(10))).Push(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(max(20, w-2*pad), h-gtx.Dp(16)))
	e := material.Editor(u.mtheme, ed, hint)
	if mono {
		e.Font = theme.MonoRegular
		e.TextSize = 13
	} else {
		e.Font = theme.SansRegular
		e.TextSize = 14
	}
	e.Color = theme.TextPrimary
	e.HintColor = theme.TextTertiary
	e.SelectionColor = theme.WithAlpha(theme.AccentBase, 0.25)
	e.Layout(g)
	o.Pop()
	return h
}

func editorSubmitted(gtx layout.Context, ed *widget.Editor) bool {
	submitted := false
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			break
		}
		if _, isSub := ev.(widget.SubmitEvent); isSub {
			submitted = true
		}
	}
	return submitted
}

func (u *UI) ghostW(gtx layout.Context, label string) int {
	return measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, label).Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
}

func (u *UI) buttonW(gtx layout.Context, label string) int {
	return measureStyledText(gtx, u.shaper, theme.StyleLabel, 1, label).Size.X + 2*gtx.Dp(theme.ButtonOutlinePadH)
}

// ---- General ------------------------------------------------------------------

func (u *UI) processGeneralActions(gtx layout.Context) {
	s := &u.set
	langs := [3]string{LangSettingAuto, LangSettingEN, LangSettingRU}
	for i := range s.langBtns {
		if s.langBtns[i].Clicked(gtx) && langs[i] != u.langSetting {
			u.applyLanguageSetting(langs[i], true)
		}
	}
	if s.autostartBtn.Clicked(gtx) {
		want := !u.prefs.Autostart
		if err := u.backend.SetAutostart(want); err != nil {
			u.showToast(gtx.Now, u.t("toast.autostartFailed"))
		}
		u.prefs = u.backend.GetSettings()
	}
	if s.autoconnectBtn.Clicked(gtx) {
		want := !u.prefs.AutoConnect
		u.updatePrefs(func(st *settings.Settings) { st.AutoConnect = want })
	}
	if s.trayBtn.Clicked(gtx) && u.trayAvailable {
		want := !u.prefs.MinimizeToTray
		u.updatePrefs(func(st *settings.Settings) { st.MinimizeToTray = want })
	}
}

func langIndex(setting string) int {
	switch strings.ToLower(strings.TrimSpace(setting)) {
	case LangSettingEN:
		return 1
	case LangSettingRU:
		return 2
	default:
		return 0
	}
}

func (u *UI) layoutSettingsGeneral(gtx layout.Context) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	s := &u.set
	y := 0

	y = u.sectionOverline(gtx, y, u.t("set.language"), "")
	at(gtx, gutter, y, layout.Exact(image.Pt(innerW, gtx.Dp(theme.SegmentedHeight))), func(gtx layout.Context) layout.Dimensions {
		// Language names are endonyms: never translated.
		return drawSegmentedTabs(gtx, u.shaper, s.langBtns[:], []string{u.t("set.lang.auto"), "English", "Русский"}, langIndex(u.langSetting), true)
	})
	y += gtx.Dp(theme.SegmentedHeight) + gtx.Dp(theme.Space8)
	sys := "English"
	if DetectSystemLanguage() == LangRU {
		sys = "Русский"
	}
	d := u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextTertiary, 2, u.tf("set.lang.autoHint", sys))
	y += d.Size.Y

	y = u.sectionOverline(gtx, y, u.t("set.startup"), "")
	y += at(gtx, 0, y, layout.Constraints{Max: image.Pt(w, 1<<20)}, func(gtx layout.Context) layout.Dimensions {
		return drawSwitchRow(gtx, u.shaper, &s.autostartBtn, u.t("set.autostart"), u.t("set.autostartHint"), u.prefs.Autostart, true, theme.SurfaceS1)
	}).Size.Y
	u.rowSeparator(gtx, y)
	y += at(gtx, 0, y, layout.Constraints{Max: image.Pt(w, 1<<20)}, func(gtx layout.Context) layout.Dimensions {
		return drawSwitchRow(gtx, u.shaper, &s.autoconnectBtn, u.t("set.autoconnect"), u.t("set.autoconnectHint"), u.prefs.AutoConnect, true, theme.SurfaceS1)
	}).Size.Y

	y = u.sectionOverline(gtx, y, u.t("set.window"), "")
	hint := u.t("set.trayHint")
	if !u.trayAvailable {
		hint = u.t("set.trayMissing")
	}
	y += at(gtx, 0, y, layout.Constraints{Max: image.Pt(w, 1<<20)}, func(gtx layout.Context) layout.Dimensions {
		return drawSwitchRow(gtx, u.shaper, &s.trayBtn, u.t("set.tray"), hint, u.prefs.MinimizeToTray && u.trayAvailable, u.trayAvailable, theme.SurfaceS1)
	}).Size.Y
	return y
}

// ---- Network & security --------------------------------------------------------

func (u *UI) processNetworkActions(gtx layout.Context, snap core.Snapshot) {
	s := &u.set
	if s.killBtn.Clicked(gtx) {
		want := !u.prefs.KillSwitch
		u.updatePrefs(func(st *settings.Settings) { st.KillSwitch = want })
	}
	if s.killDisengageBtn.Clicked(gtx) && snap.KillSwitchActive {
		u.disengageKillSwitchAsync()
	}
	cur := u.prefs.SplitTunnel.Clone()
	for i := range s.splitBtns {
		if s.splitBtns[i].Clicked(gtx) && splitModeIndex(cur.Mode) != i {
			next := cur.Clone()
			next.Mode = splitModes[i]
			u.saveSplitTunnel(next)
			cur = u.prefs.SplitTunnel.Clone()
		}
	}

	// Domains.
	if editorSubmitted(gtx, &s.domainEd) || s.domainAddBtn.Clicked(gtx) {
		if raw := strings.TrimSpace(s.domainEd.Text()); raw != "" {
			if d, ok := normalizeDomainEntry(raw); !ok {
				s.domainErr = u.t("set.invalidDomain")
			} else if splitDomainExists(cur.Domains, d) {
				s.domainErr = u.t("set.duplicate")
			} else {
				next := cur.Clone()
				next.Domains = append(next.Domains, d)
				if u.saveSplitTunnel(next) {
					s.domainEd.SetText("")
				}
				s.domainErr = ""
				cur = u.prefs.SplitTunnel.Clone()
			}
		}
	}
	for len(s.domainDel) < len(cur.Domains) {
		s.domainDel = append(s.domainDel, widget.Clickable{})
	}
	for i := 0; i < len(cur.Domains) && i < len(s.domainDel); i++ {
		if s.domainDel[i].Clicked(gtx) {
			next := cur.Clone()
			next.Domains = slices.Delete(next.Domains, i, i+1)
			u.saveSplitTunnel(next)
			cur = u.prefs.SplitTunnel.Clone()
			break
		}
	}

	// CIDRs.
	if editorSubmitted(gtx, &s.cidrEd) || s.cidrAddBtn.Clicked(gtx) {
		if raw := strings.TrimSpace(s.cidrEd.Text()); raw != "" {
			if c, ok := normalizeCIDREntry(raw); !ok {
				s.cidrErr = u.t("set.invalidCIDR")
			} else if splitCIDRExists(cur.CIDRs, c) {
				s.cidrErr = u.t("set.duplicate")
			} else {
				next := cur.Clone()
				next.CIDRs = append(next.CIDRs, c)
				if u.saveSplitTunnel(next) {
					s.cidrEd.SetText("")
				}
				s.cidrErr = ""
				cur = u.prefs.SplitTunnel.Clone()
			}
		}
	}
	for len(s.cidrDel) < len(cur.CIDRs) {
		s.cidrDel = append(s.cidrDel, widget.Clickable{})
	}
	for i := 0; i < len(cur.CIDRs) && i < len(s.cidrDel); i++ {
		if s.cidrDel[i].Clicked(gtx) {
			next := cur.Clone()
			next.CIDRs = slices.Delete(next.CIDRs, i, i+1)
			u.saveSplitTunnel(next)
			break
		}
	}
}

func (u *UI) layoutSettingsNetwork(gtx layout.Context, snap core.Snapshot) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	s := &u.set
	y := 0

	// Kill Switch.
	y = u.sectionOverline(gtx, y, u.t("set.kill"), "")
	y += at(gtx, 0, y, layout.Constraints{Max: image.Pt(w, 1<<20)}, func(gtx layout.Context) layout.Dimensions {
		return drawSwitchRow(gtx, u.shaper, &s.killBtn, u.t("set.killRow"), u.t("set.killHint"), u.prefs.KillSwitch, true, theme.SurfaceS1)
	}).Size.Y
	if snap.KillSwitchActive {
		rowH := gtx.Dp(48)
		u.rowSeparator(gtx, y)
		dotPx := gtx.Dp(theme.StatusDotRow)
		o := op.Offset(image.Pt(gutter, y+(rowH-dotPx)/2)).Push(gtx.Ops)
		drawStatusDot(gtx, theme.StatusDotRow, DotDanger, theme.SurfaceS1)
		o.Pop()
		lbl := u.t("banner.disengage")
		bw := u.ghostW(gtx, lbl)
		u.asyncMu.Lock()
		busy := u.set.async.killBusy
		u.asyncMu.Unlock()
		at(gtx, w-gutter-bw, y+(rowH-gtx.Dp(theme.ButtonDestructH))/2, layout.Exact(image.Pt(bw, gtx.Dp(theme.ButtonDestructH))), func(gtx layout.Context) layout.Dimensions {
			return drawDestructiveButton(gtx, u.shaper, &s.killDisengageBtn, lbl, !busy, theme.SurfaceS1)
		})
		tx := gutter + dotPx + gtx.Dp(theme.Space8)
		cm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, u.t("set.killActive"))
		u.textAt(gtx, tx, y+(rowH-cm.Size.Y)/2, w-gutter-bw-tx-gtx.Dp(theme.Space8), theme.StyleCaption, theme.StatusDanger, 1, u.t("set.killActive"))
		y += rowH
	}

	// Split tunneling.
	st := u.prefs.SplitTunnel
	mi := splitModeIndex(st.Mode)
	y = u.sectionOverline(gtx, y, u.t("set.split"), "")
	at(gtx, gutter, y, layout.Exact(image.Pt(innerW, gtx.Dp(theme.SegmentedHeight))), func(gtx layout.Context) layout.Dimensions {
		return drawSegmentedTabs(gtx, u.shaper, s.splitBtns[:], []string{u.t("set.split.off"), u.t("set.split.exclude"), u.t("set.split.include")}, mi, true)
	})
	y += gtx.Dp(theme.SegmentedHeight) + gtx.Dp(theme.Space8)
	hints := [3]string{u.t("set.split.offHint"), u.t("set.split.exHint"), u.t("set.split.inHint")}
	y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextSecondary, 2, hints[mi]).Size.Y

	y = u.layoutListEditor(gtx, y, u.t("set.domains"), u.t("set.domainsEmpty"), u.t("set.domainPh"),
		st.Domains, &s.domainEd, &s.domainAddBtn, s.domainDel, s.domainErr)
	y = u.layoutListEditor(gtx, y, u.t("set.cidrs"), u.t("set.cidrsEmpty"), u.t("set.cidrPh"),
		st.CIDRs, &s.cidrEd, &s.cidrAddBtn, s.cidrDel, s.cidrErr)

	y += gtx.Dp(theme.Space16)
	y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextTertiary, 2, u.t("set.applyNext")).Size.Y
	return y
}

// layoutListEditor renders an overline + input/Add row + validation caption +
// 36dp mono rows with a close key per entry.
func (u *UI) layoutListEditor(
	gtx layout.Context,
	y int,
	title, emptyText, hint string,
	items []string,
	ed *widget.Editor,
	addBtn *widget.Clickable,
	delBtns []widget.Clickable,
	errText string,
) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	count := ""
	if len(items) > 0 {
		count = itoa(len(items))
	}
	y = u.sectionOverline(gtx, y, title, count)

	addLbl := u.t("common.add")
	bw := u.buttonW(gtx, addLbl)
	inW := max(80, innerW-bw-gtx.Dp(theme.Space8))
	inH := u.layoutInput(gtx, gutter, y, inW, ed, hint, true, errText != "")
	at(gtx, gutter+inW+gtx.Dp(theme.Space8), y, layout.Exact(image.Pt(bw, gtx.Dp(theme.ButtonOutlineHeight))), func(gtx layout.Context) layout.Dimensions {
		return drawOutlineButtonOnSurface(gtx, u.shaper, addBtn, addLbl, true, theme.SurfaceS1)
	})
	y += inH
	if errText != "" {
		y += gtx.Dp(theme.Space4)
		y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.StatusDanger, 1, errText).Size.Y
	}
	y += gtx.Dp(theme.Space8)

	if len(items) == 0 {
		y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextTertiary, 1, emptyText).Size.Y
		return y
	}
	rowH := gtx.Dp(theme.TelemetryRowHeight)
	closeSz := gtx.Dp(theme.OverflowBtnSize)
	for i, it := range items {
		vm := measureStyledText(gtx, u.shaper, theme.StyleMonoBody, 1, it)
		u.textAt(gtx, gutter, y+(rowH-vm.Size.Y)/2, innerW-closeSz-gtx.Dp(theme.Space8), theme.StyleMonoBody, theme.TextPrimary, 1, it)
		if i < len(delBtns) {
			at(gtx, w-gutter-closeSz+gtx.Dp(theme.Space8), y+(rowH-closeSz)/2, layout.Exact(image.Pt(closeSz, closeSz)), func(gtx layout.Context) layout.Dimensions {
				return drawCloseIconButton(gtx, &delBtns[i], true)
			})
		}
		y += rowH
		if i < len(items)-1 {
			u.rowSeparator(gtx, y)
		}
	}
	return y
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// ---- Subscriptions --------------------------------------------------------------

func (u *UI) subRow(id string) *subRowWidgets {
	rw, ok := u.set.subRows[id]
	if !ok {
		rw = &subRowWidgets{}
		u.set.subRows[id] = rw
	}
	return rw
}

func (u *UI) processSubscriptionActions(gtx layout.Context) {
	s := &u.set
	for i := range s.subIntervalBtns {
		if s.subIntervalBtns[i].Clicked(gtx) {
			s.subInterval = i
		}
	}
	if editorSubmitted(gtx, &s.subNameEd) || editorSubmitted(gtx, &s.subURLEd) || s.subAddBtn.Clicked(gtx) {
		raw := strings.TrimSpace(s.subURLEd.Text())
		if raw != "" {
			if _, err := subscriptions.ValidateURL(raw); err != nil {
				s.subURLErr = u.t("set.subURLInvalid")
			} else {
				s.subURLErr = ""
				iv := subscriptionIntervals[s.subInterval]
				hours := iv
				if hours == 0 {
					hours = subscriptions.DefaultIntervalHours
				}
				u.addSubscriptionAsync(strings.TrimSpace(s.subNameEd.Text()), raw, iv > 0, hours)
			}
		}
	}
	if s.subUpdateAllBtn.Clicked(gtx) {
		u.updateAllSubscriptionsAsync()
	}
	for _, sub := range u.prefs.Subscriptions {
		rw := u.subRow(sub.ID)
		if rw.autoBtn.Clicked(gtx) {
			id, want := sub.ID, !sub.AutoUpdate
			u.updatePrefs(func(st *settings.Settings) {
				for i := range st.Subscriptions {
					if st.Subscriptions[i].ID == id {
						st.Subscriptions[i].AutoUpdate = want
						if st.Subscriptions[i].IntervalHours <= 0 {
							st.Subscriptions[i].IntervalHours = subscriptions.DefaultIntervalHours
						}
					}
				}
			})
		}
		if rw.updateBtn.Clicked(gtx) {
			u.updateSubscriptionAsync(sub.ID)
		}
		if rw.deleteBtn.Clicked(gtx) {
			s.confirmSubID = sub.ID
			s.confirmUntil = gtx.Now.Add(theme.DurationInlineConfirm)
		}
	}
	if s.confirmSubID != "" {
		if s.confirmCancelBtn.Clicked(gtx) {
			s.confirmSubID = ""
		}
		if s.confirmDelBtn.Clicked(gtx) {
			id := s.confirmSubID
			s.confirmSubID = ""
			if err := u.backend.RemoveSubscription(id, true); err != nil {
				u.showToast(gtx.Now, u.t("toast.subDeleteFailed"))
			} else {
				delete(s.subRows, id)
				u.RefreshProfiles()
				u.showToast(gtx.Now, u.t("toast.subDeleted"))
			}
			u.prefs = u.backend.GetSettings()
		}
	}
}

func (u *UI) layoutSettingsSubscriptions(gtx layout.Context) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	s := &u.set
	y := 0

	u.asyncMu.Lock()
	adding := s.async.subAdding
	updatingAll := s.async.subsUpdatingAll
	updating := make(map[string]bool, len(s.async.subUpdating))
	for k, v := range s.async.subUpdating {
		updating[k] = v
	}
	u.asyncMu.Unlock()

	// Add subscription form.
	y = u.sectionOverline(gtx, y, u.t("set.addSub"), "")
	y += u.layoutInput(gtx, gutter, y, innerW, &s.subURLEd, u.t("set.subURLPh"), true, s.subURLErr != "")
	if s.subURLErr != "" {
		y += gtx.Dp(theme.Space4)
		y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.StatusDanger, 1, s.subURLErr).Size.Y
	}
	y += gtx.Dp(theme.Space8)
	y += u.layoutInput(gtx, gutter, y, innerW, &s.subNameEd, u.t("set.subNamePh"), false, false)
	y += gtx.Dp(theme.Space12)

	// Auto-update interval + Add.
	rowH := gtx.Dp(theme.ButtonSmallHeight)
	addLbl := u.t("common.add")
	if adding {
		addLbl = u.t("set.adding")
	}
	addW := measureStyledText(gtx, u.shaper, theme.StyleLabel, 1, addLbl).Size.X + 2*gtx.Dp(theme.ButtonSmallPadH)
	lbl := u.t("set.autoUpdate")
	lm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, lbl)
	u.textAt(gtx, gutter, y+(rowH-lm.Size.Y)/2, innerW, theme.StyleCaption, theme.TextSecondary, 1, lbl)
	segX := gutter + lm.Size.X + gtx.Dp(theme.Space12)
	segW := max(120, innerW-(segX-gutter))
	h := u.loc.T("unit.h")
	at(gtx, segX, y+(rowH-gtx.Dp(theme.SegmentedHeight))/2, layout.Exact(image.Pt(segW, gtx.Dp(theme.SegmentedHeight))), func(gtx layout.Context) layout.Dimensions {
		return drawSegmentedTabs(gtx, u.shaper, s.subIntervalBtns[:], []string{
			u.t("common.off"), "6 " + h, "12 " + h, "24 " + h,
		}, s.subInterval, true)
	})
	y += rowH + gtx.Dp(theme.Space12)
	canAdd := !adding && strings.TrimSpace(s.subURLEd.Text()) != ""
	at(gtx, w-gutter-addW, y, layout.Exact(image.Pt(addW, rowH)), func(gtx layout.Context) layout.Dimensions {
		return drawSmallPrimaryButton(gtx, u.shaper, &s.subAddBtn, addLbl, canAdd)
	})
	y += rowH

	// Subscription list.
	subs := u.prefs.Subscriptions
	count := ""
	if len(subs) > 0 {
		count = itoa(len(subs))
	}
	listTop := y
	y = u.sectionOverline(gtx, y, u.t("set.subs"), count)
	if len(subs) > 0 {
		ual := u.t("set.updateAll")
		if updatingAll {
			ual = u.t("set.updating")
		}
		uw := u.ghostW(gtx, ual)
		gh := gtx.Dp(theme.ButtonGhostHeight)
		oy := listTop + gtx.Dp(theme.Space24) - (gh-gtx.Dp(14))/2
		at(gtx, w-gutter-uw, oy, layout.Exact(image.Pt(uw, gh)), func(gtx layout.Context) layout.Dimensions {
			return drawGhostButton(gtx, u.shaper, &s.subUpdateAllBtn, ual, !updatingAll, false)
		})
	}
	if len(subs) == 0 {
		y += u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextTertiary, 1, u.t("set.subsEmpty")).Size.Y
		return y
	}
	for i, sub := range subs {
		y += u.layoutSubscriptionRow(gtx, y, sub, updating[sub.ID] || updatingAll)
		if i < len(subs)-1 {
			u.rowSeparator(gtx, y)
		}
	}
	return y
}

func (u *UI) subscriptionProfileCount(id string) int {
	n := 0
	for _, p := range u.profiles {
		if p.SubscriptionID == id {
			n++
		}
	}
	return n
}

func (u *UI) layoutSubscriptionRow(gtx layout.Context, y0 int, sub settings.SubscriptionMeta, busy bool) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	rw := u.subRow(sub.ID)
	y := y0 + gtx.Dp(theme.Space12)

	name := profiles.SanitizeText(strings.TrimSpace(sub.Name))
	if name == "" {
		name = subscriptions.RedactURL(sub.URL)
	}
	y += u.textAt(gtx, gutter, y, innerW, theme.StyleBody, theme.TextPrimary, 1, name).Size.Y

	meta := u.t("set.subNever")
	if !sub.LastUpdated.IsZero() {
		meta = u.tf("set.subUpdated", u.loc.Ago(gtx.Now, sub.LastUpdated))
	}
	meta += " · " + u.loc.N("profiles", u.subscriptionProfileCount(sub.ID))
	y += gtx.Dp(theme.Space2)
	y += u.textAt(gtx, gutter, y, innerW, theme.StyleMonoSmall, theme.TextTertiary, 1, meta).Size.Y

	if e := strings.TrimSpace(sub.LastError); e != "" {
		y += gtx.Dp(theme.Space4)
		dotPx := gtx.Dp(theme.StatusDotRow)
		em := u.tf("set.subError", truncateRunes(profiles.SanitizeText(e), 60))
		cm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, em)
		o := op.Offset(image.Pt(gutter, y+(cm.Size.Y-dotPx)/2)).Push(gtx.Ops)
		drawStatusDot(gtx, theme.StatusDotRow, DotDanger, theme.SurfaceS1)
		o.Pop()
		tx := gutter + dotPx + gtx.Dp(theme.Space8)
		y += u.textAt(gtx, tx, y, innerW-(tx-gutter), theme.StyleCaption, theme.StatusDanger, 1, em).Size.Y
	}

	if sub.Total > 0 || sub.Upload > 0 || sub.Download > 0 || sub.Expire > 0 {
		used := sub.Upload + sub.Download
		y += gtx.Dp(theme.Space8)
		if sub.Total > 0 {
			drawProgressBar(gtx, image.Rect(gutter, y, gutter+innerW, y+max(2, gtx.Dp(theme.ProgressHeight))), float32(float64(used)/float64(sub.Total)))
			y += max(2, gtx.Dp(theme.ProgressHeight)) + gtx.Dp(theme.Space4)
		}
		left := u.tf("set.subTraffic", u.loc.Bytes(sub.Upload), u.loc.Bytes(sub.Download))
		right := u.t("set.subUnlimited")
		if sub.Total > 0 {
			right = u.tf("set.subOf", u.loc.Bytes(used), u.loc.Bytes(sub.Total))
		}
		if sub.Expire > 0 {
			exp := time.Unix(sub.Expire, 0)
			if exp.Before(gtx.Now) {
				right += " · " + u.t("set.subExpired")
			} else {
				right += " · " + u.tf("set.subExpires", exp.Local().Format("2006-01-02"))
			}
		}
		rm := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, right)
		u.textAt(gtx, gutter, y, max(40, innerW-rm.Size.X-gtx.Dp(theme.Space8)), theme.StyleMonoSmall, theme.TextSecondary, 1, left)
		expired := sub.Expire > 0 && time.Unix(sub.Expire, 0).Before(gtx.Now)
		rc := theme.TextSecondary
		if expired {
			rc = theme.StatusWarning
		}
		u.textAt(gtx, gutter+innerW-rm.Size.X, y, rm.Size.X+4, theme.StyleMonoSmall, rc, 1, right)
		y += rm.Size.Y
	}

	// Actions row (or inline delete confirmation, §4.3).
	y += gtx.Dp(theme.Space8)
	rowH := gtx.Dp(theme.ButtonGhostHeight)
	if u.set.confirmSubID == sub.ID {
		cancelLbl, delLbl := u.t("common.cancel"), u.t("common.delete")
		dw, cw := u.ghostW(gtx, delLbl), u.ghostW(gtx, cancelLbl)
		x := w - gutter - dw
		at(gtx, x, y, layout.Exact(image.Pt(dw, rowH)), func(gtx layout.Context) layout.Dimensions {
			return drawDestructiveButton(gtx, u.shaper, &u.set.confirmDelBtn, delLbl, true, theme.SurfaceS1)
		})
		x -= gtx.Dp(theme.Space8) + cw
		at(gtx, x, y, layout.Exact(image.Pt(cw, rowH)), func(gtx layout.Context) layout.Dimensions {
			return drawGhostButton(gtx, u.shaper, &u.set.confirmCancelBtn, cancelLbl, true, false)
		})
		prompt := u.tf("set.subDeleteAsk", u.loc.Quote(name))
		pm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, prompt)
		u.textAt(gtx, gutter, y+(rowH-pm.Size.Y)/2, x-gutter-gtx.Dp(theme.Space8), theme.StyleCaption, theme.TextPrimary, 1, prompt)
	} else {
		// Compact auto-update switch: key switch + caption, one hit target.
		autoLbl := u.t("set.autoUpdate")
		am := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, autoLbl)
		swW, swH := gtx.Dp(keySwitchW), gtx.Dp(keySwitchH)
		aw := swW + gtx.Dp(theme.Space8) + am.Size.X
		at(gtx, gutter, y, layout.Exact(image.Pt(aw, rowH)), func(gtx layout.Context) layout.Dimensions {
			return rw.autoBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				o := op.Offset(image.Pt(0, (rowH-swH)/2)).Push(gtx.Ops)
				drawKeySwitch(gtx, sub.AutoUpdate, true, rw.autoBtn.Hovered(), theme.SurfaceS1)
				o.Pop()
				u.textAt(gtx, swW+gtx.Dp(theme.Space8), (rowH-am.Size.Y)/2, am.Size.X+4, theme.StyleCaption, theme.TextSecondary, 1, autoLbl)
				cg := gtx
				cg.Constraints.Min = image.Pt(aw, rowH)
				setPointerCursor(cg)
				return layout.Dimensions{Size: image.Pt(aw, rowH)}
			})
		})
		delLbl := u.t("common.delete")
		dw := u.ghostW(gtx, delLbl)
		x := w - gutter - dw
		at(gtx, x, y, layout.Exact(image.Pt(dw, rowH)), func(gtx layout.Context) layout.Dimensions {
			return drawDestructiveButton(gtx, u.shaper, &rw.deleteBtn, delLbl, !busy, theme.SurfaceS1)
		})
		updLbl := u.t("set.updateNow")
		if busy {
			updLbl = u.t("set.updating")
		}
		uw := u.ghostW(gtx, updLbl)
		x -= gtx.Dp(theme.Space4) + uw
		at(gtx, x, y, layout.Exact(image.Pt(uw, rowH)), func(gtx layout.Context) layout.Dimensions {
			return drawGhostButton(gtx, u.shaper, &rw.updateBtn, updLbl, !busy, false)
		})
	}
	y += rowH + gtx.Dp(theme.Space12)
	return y - y0
}

// ---- Updates --------------------------------------------------------------------

func (u *UI) processUpdateActions(gtx layout.Context) {
	s := &u.set
	if s.autoCheckBtn.Clicked(gtx) {
		want := !u.prefs.AutoUpdateCheck
		u.updatePrefs(func(st *settings.Settings) { st.AutoUpdateCheck = want })
	}
	if s.checkBtn.Clicked(gtx) {
		u.checkForUpdateAsync()
	}
	if s.installBtn.Clicked(gtx) {
		u.installUpdateAsync(u.knownRelease())
	}
	if s.skipBtn.Clicked(gtx) {
		if rel := u.knownRelease(); rel != nil {
			v := rel.Version
			u.updatePrefs(func(st *settings.Settings) { st.SkippedVersion = v })
		}
	}
}

func (u *UI) layoutSettingsUpdates(gtx layout.Context) int {
	w := gtx.Constraints.Max.X
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	hairline := max(1, gtx.Dp(theme.BorderHairline))
	s := &u.set
	y := 0

	u.asyncMu.Lock()
	a := s.async
	u.asyncMu.Unlock()

	// Version row with a mono badge.
	y = u.sectionOverline(gtx, y, u.t("set.version"), "")
	rowH := gtx.Dp(theme.TelemetryRowHeight)
	cur := displayVersion(AppVersion())
	bm := measureStyledText(gtx, u.shaper, theme.StyleMonoBody, 1, cur)
	badgeW, badgeH := bm.Size.X+2*gtx.Dp(theme.Space8), gtx.Dp(24)
	lm := measureStyledText(gtx, u.shaper, theme.StyleBody, 1, u.t("set.currentVersion"))
	u.textAt(gtx, gutter, y+(rowH-lm.Size.Y)/2, innerW-badgeW-gtx.Dp(theme.Space8), theme.StyleBody, theme.TextPrimary, 1, u.t("set.currentVersion"))
	bx, by := w-gutter-badgeW, y+(rowH-badgeH)/2
	drawBorderedRRect(gtx.Ops, image.Rect(bx, by, bx+badgeW, by+badgeH), gtx.Dp(theme.RadiusSM), hairline, theme.LineDefault, theme.BgBase)
	u.textAt(gtx, bx+gtx.Dp(theme.Space8), by+(badgeH-bm.Size.Y)/2, bm.Size.X+4, theme.StyleMonoBody, theme.TextPrimary, 1, cur)
	y += rowH + gtx.Dp(theme.Space8)
	u.rowSeparator(gtx, y)

	y += at(gtx, 0, y, layout.Constraints{Max: image.Pt(w, 1<<20)}, func(gtx layout.Context) layout.Dimensions {
		return drawSwitchRow(gtx, u.shaper, &s.autoCheckBtn, u.t("set.autoCheck"), u.t("set.autoCheckHint"), u.prefs.AutoUpdateCheck, true, theme.SurfaceS1)
	}).Size.Y
	y += gtx.Dp(theme.Space12)

	// Check button + status.
	checkLbl := u.t("set.check")
	if a.checking {
		checkLbl = u.t("set.checking")
	}
	btnH := gtx.Dp(theme.ButtonOutlineHeight)
	cbw := u.buttonW(gtx, checkLbl)
	at(gtx, gutter, y, layout.Exact(image.Pt(cbw, btnH)), func(gtx layout.Context) layout.Dimensions {
		return drawOutlineButtonOnSurface(gtx, u.shaper, &s.checkBtn, checkLbl, !a.checking && !a.downloading, theme.SurfaceS1)
	})
	rel := u.knownRelease()
	status, statusCol := "", theme.TextTertiary
	switch {
	case a.checking:
	case a.checkErr:
		status, statusCol = u.t("toast.checkFailed"), theme.StatusDanger
	case rel != nil && rel.UpdateAvailable:
		status, statusCol = u.tf("footer.update", displayVersion(rel.Version)), theme.TextPrimary
	default:
		if msg, ok := u.updateUpToDateStatus(gtx.Now, a.checking, a.checkErr, a.checkOK, a.checkedAt); ok {
			status, statusCol = msg, theme.TextTertiary
		}
	}
	if status != "" {
		sx := gutter + cbw + gtx.Dp(theme.Space12)
		sm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, status)
		u.textAt(gtx, sx, y+(btnH-sm.Size.Y)/2, w-gutter-sx, theme.StyleCaption, statusCol, 1, status)
	}
	y += btnH

	if rel == nil || !rel.UpdateAvailable {
		return y
	}

	// Release card.
	y = u.sectionOverline(gtx, y, u.t("set.newRelease"), "")
	padH, padV := gtx.Dp(theme.ReportWellPadH), gtx.Dp(theme.ReportWellPadV)
	cardW := innerW
	cw := cardW - 2*padH

	rec := op.Record(gtx.Ops)
	cy := padV
	title := "protoM " + displayVersion(rel.Version)
	cy += u.textAt(gtx, padH, cy, cw, theme.StyleHeading, theme.TextPrimary, 1, title).Size.Y
	if !rel.PublishedAt.IsZero() {
		cy += gtx.Dp(theme.Space2)
		cy += u.textAt(gtx, padH, cy, cw, theme.StyleMonoSmall, theme.TextTertiary, 1, u.tf("set.published", rel.PublishedAt.Local().Format("2006-01-02"))).Size.Y
	}
	cy += gtx.Dp(theme.Space12)
	notes := sanitizeReleaseNotes(rel.ReleaseNotes)
	if notes == "" {
		notes = u.t("set.noNotes")
	}
	cy += u.textAt(gtx, padH, cy, cw, theme.StyleCaption, theme.TextSecondary, 12, notes).Size.Y
	cy += gtx.Dp(theme.Space12)

	if a.downloading {
		ph := max(2, gtx.Dp(theme.ProgressHeight))
		var frac float32
		if a.dlTotal > 0 {
			frac = float32(float64(a.dlDone) / float64(a.dlTotal))
		}
		drawProgressBar(gtx, image.Rect(padH, cy, padH+cw, cy+ph), frac)
		cy += ph + gtx.Dp(theme.Space4)
		prog := u.loc.Bytes(a.dlDone)
		if a.dlTotal > 0 {
			prog += " / " + u.loc.Bytes(a.dlTotal)
		}
		cy += u.textAt(gtx, padH, cy, cw, theme.StyleMonoSmall, theme.TextTertiary, 1, prog).Size.Y
		cy += gtx.Dp(theme.Space12)
	}

	instLbl := u.t("set.install")
	if a.downloading {
		instLbl = u.t("set.downloading")
	}
	bh := gtx.Dp(theme.ButtonSmallHeight)
	iw := min(cw, measureStyledText(gtx, u.shaper, theme.StyleLabel, 1, instLbl).Size.X+2*gtx.Dp(theme.ButtonSmallPadH))
	at(gtx, padH, cy, layout.Exact(image.Pt(iw, bh)), func(gtx layout.Context) layout.Dimensions {
		return drawSmallPrimaryButton(gtx, u.shaper, &s.installBtn, instLbl, !a.downloading && rel.AssetURL != "")
	})
	skipped := sameReleaseVersion(u.prefs.SkippedVersion, rel.Version)
	if skipped {
		sl := u.t("set.skipped")
		sm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, sl)
		gap := gtx.Dp(theme.Space12)
		if iw+gap+sm.Size.X <= cw {
			u.textAt(gtx, padH+iw+gap, cy+(bh-sm.Size.Y)/2, cw-iw-gap, theme.StyleCaption, theme.TextTertiary, 1, sl)
			cy += bh + padV
		} else {
			cy += bh + gtx.Dp(theme.Space8)
			cy += u.textAt(gtx, padH, cy, cw, theme.StyleCaption, theme.TextTertiary, 1, sl).Size.Y + padV
		}
	} else {
		sl := u.t("set.skip")
		sw := min(cw, u.ghostW(gtx, sl))
		gh := gtx.Dp(theme.ButtonGhostHeight)
		gap := gtx.Dp(theme.Space8)
		if iw+gap+sw <= cw {
			at(gtx, padH+iw+gap, cy+(bh-gh)/2, layout.Exact(image.Pt(sw, gh)), func(gtx layout.Context) layout.Dimensions {
				return drawGhostButton(gtx, u.shaper, &s.skipBtn, sl, !a.downloading, false)
			})
			cy += bh + padV
		} else {
			cy += bh + gtx.Dp(theme.Space8)
			at(gtx, padH, cy, layout.Exact(image.Pt(sw, gh)), func(gtx layout.Context) layout.Dimensions {
				return drawGhostButton(gtx, u.shaper, &s.skipBtn, sl, !a.downloading, false)
			})
			cy += gh + padV
		}
	}
	call := rec.Stop()

	drawBorderedRRect(gtx.Ops, image.Rect(gutter, y, gutter+cardW, y+cy), gtx.Dp(theme.RadiusMD), hairline, theme.LineDefault, theme.BgBase)
	o := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	y += cy
	return y
}

// sanitizeReleaseNotes strips markdown noise and control characters from
// release notes and bounds their length (they are plain text in the card).
func sanitizeReleaseNotes(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#>")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "- ") {
			line = "· " + strings.TrimSpace(line[2:])
		}
		line = strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\t' {
				return -1
			}
			return r
		}, line)
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "`", "")
		if line == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, line)
	}
	res := strings.TrimSpace(strings.Join(out, "\n"))
	return truncateRunes(res, 1200)
}
