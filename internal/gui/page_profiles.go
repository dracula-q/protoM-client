package gui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

type profilesPageState struct {
	selectedID      string
	loadedID        string
	loadedVer       uint64
	creatingNew     bool
	list            widget.List
	editorList      widget.List
	newBtn          widget.Clickable
	rowClicks       map[string]*widget.Clickable
	dupBtn          widget.Clickable
	delBtn          widget.Clickable
	confirmDel      bool
	confirmDelBtn   widget.Clickable
	confirmCancel   widget.Clickable
	nameEd          widget.Editor
	balanceMode     string // "single", "site", "random"
	balanceBtn      widget.Clickable
	activeCount     int // 0 = "All" (F02)
	activeAllBtn    widget.Clickable
	activeIncBtn    widget.Clickable
	activeDecBtn    widget.Clickable
	serverIDs       []string
	addServerOpen   bool
	addServerBtn    widget.Clickable
	addSrvClicks    map[string]*widget.Clickable
	srvRemClicks    map[string]*widget.Clickable
	dragGripTag     struct{}
	dragListRect    image.Rectangle
	dragRowH        int
	dragSrvID       string
	dragOrigOrder   []string
	dragGrabOffY    float32
	dragCardY       float32
	dragRowAnimY    map[string]float32
	dragAnimLast    time.Time
	dragSettling    bool
	dragSettleID    string
	dragSettleFromY float32
	dragSettleToY   float32
	dragSettleAt    time.Time
	failover        bool
	failoverBtn     widget.Clickable
	ruleSetIDs      []string                      // preserves ALL attached rule sets and their order (F02)
	ruleSetLinks    []profiles.ProfileRuleSetLink // preserves per-link Action/ServerID/ServerName configured on Routes
	ruleSetMenuOpen bool
	ruleSetClicks   map[string]*widget.Clickable
	ruleSetBtn      widget.Clickable
	openRoutesBtn   widget.Clickable
	saveBtn         widget.Clickable
	cancelBtn       widget.Clickable
	dirty           bool
	draftErr        string
	reconnPrompt    bool
	reconnYesBtn    widget.Clickable
	reconnLaterBtn  widget.Clickable
}

func (u *UI) initProfilesPageState() {
	p := &u.profilesPage
	p.list.Axis = layout.Vertical
	p.editorList.Axis = layout.Vertical
	p.nameEd.SingleLine = true
	p.nameEd.MaxLen = 80
	p.rowClicks = make(map[string]*widget.Clickable)
	p.addSrvClicks = make(map[string]*widget.Clickable)
	p.srvRemClicks = make(map[string]*widget.Clickable)
	p.ruleSetClicks = make(map[string]*widget.Clickable)
}

func (u *UI) cancelProfileServerDrag() bool {
	p := &u.profilesPage
	if p.dragSrvID == "" && !p.dragSettling {
		return false
	}
	if p.dragSrvID != "" && len(p.dragOrigOrder) == len(p.serverIDs) {
		p.serverIDs = append([]string(nil), p.dragOrigOrder...)
	}
	p.dragSrvID = ""
	p.dragOrigOrder = nil
	p.dragSettling = false
	p.dragSettleID = ""
	clear(p.dragRowAnimY)
	return true
}

func (u *UI) handleProfileServerDrag(gtx layout.Context, serversStartY, rowH int) {
	p := &u.profilesPage
	if len(p.serverIDs) < 2 || rowH <= 0 {
		return
	}
	serversEndY := serversStartY + len(p.serverIDs)*rowH
	top := func(i int) int { return serversStartY + i*rowH }
	reduced := u.ReducedMotion || u.prefs.Shoroh.ReducedMotion
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &p.dragGripTag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
		})
		if !ok {
			break
		}
		pe, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		py := pe.Position.Y
		switch pe.Kind {
		case pointer.Press:
			i := (int(py) - serversStartY) / rowH
			if !pe.Buttons.Contain(pointer.ButtonPrimary) || i < 0 || i >= len(p.serverIDs) {
				continue
			}
			p.dragSrvID = p.serverIDs[i]
			p.dragOrigOrder = append([]string(nil), p.serverIDs...)
			p.dragCardY = float32(top(i))
			p.dragGrabOffY = clampFloat32(py-p.dragCardY, 4, float32(rowH-4))
			p.dragSettling = false
			gtx.Execute(pointer.GrabCmd{Tag: &p.dragGripTag, ID: pe.PointerID})
		case pointer.Drag, pointer.Release:
			if p.dragSrvID == "" {
				continue
			}
			from := slices.Index(p.serverIDs, p.dragSrvID)
			if from < 0 {
				u.cancelProfileServerDrag()
				continue
			}
			minY := float32(serversStartY - rowH/3)
			maxY := float32(max(serversStartY, serversEndY-rowH) + rowH/3)
			p.dragCardY = clampFloat32(py-p.dragGrabOffY, minY, maxY)
			to := from
			thresh := float32(rowH) * 0.52
			for to > 0 && p.dragCardY < float32(top(to))-thresh {
				to--
			}
			for to+1 < len(p.serverIDs) && p.dragCardY > float32(top(to))+thresh {
				to++
			}
			if from != to {
				if !reduced {
					if p.dragRowAnimY == nil {
						p.dragRowAnimY = make(map[string]float32)
					}
					step := 1
					if to < from {
						step = -1
					}
					for i := from; i != to; i += step {
						p.dragRowAnimY[p.serverIDs[i+step]] += float32(step * rowH)
					}
				}
				moved := p.serverIDs[from]
				if from < to {
					copy(p.serverIDs[from:to], p.serverIDs[from+1:to+1])
				} else {
					copy(p.serverIDs[to+1:from+1], p.serverIDs[to:from])
				}
				p.serverIDs[to] = moved
				p.dirty = true
			}
			if pe.Kind == pointer.Release {
				p.dragSettling = !reduced
				p.dragSettleID = p.dragSrvID
				p.dragSettleFromY = p.dragCardY
				p.dragSettleToY = float32(top(to))
				p.dragSettleAt = gtx.Now
				p.dragSrvID = ""
				p.dragOrigOrder = nil
			}
		case pointer.Cancel:
			if p.dragOrigOrder == nil {
				continue
			}
			u.cancelProfileServerDrag()
		}
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (u *UI) syncProfileEditorSelection() {
	p := &u.profilesPage
	if p.creatingNew {
		return
	}
	if p.selectedID != "" {
		found := false
		for _, prof := range u.profiles {
			if prof.ID == p.selectedID {
				found = true
				break
			}
		}
		if !found {
			p.selectedID = ""
			p.loadedID = ""
		}
	}
	if p.selectedID == "" {
		p.selectedID = u.activeProfileID
	}
	if p.selectedID == "" && len(u.profiles) > 0 {
		p.selectedID = u.profiles[0].ID
	}
	if p.selectedID == "" {
		p.loadedID = ""
		return
	}
	if p.loadedID != p.selectedID {
		u.loadProfileIntoDraft(p.selectedID)
		return
	}
	if !p.dirty {
		for _, prof := range u.profiles {
			if prof.ID == p.selectedID && prof.SecretVer != p.loadedVer {
				keepRuleMenu := p.ruleSetMenuOpen
				keepAddSrv := p.addServerOpen
				u.loadProfileIntoDraft(p.selectedID)
				p.ruleSetMenuOpen = keepRuleMenu
				p.addServerOpen = keepAddSrv
				break
			}
		}
	}
}

func (u *UI) loadProfileIntoDraft(id string) {
	p := &u.profilesPage
	p.selectedID = id
	p.loadedID = id
	p.loadedVer = 0
	p.creatingNew = false
	p.confirmDel = false
	p.addServerOpen = false
	p.ruleSetMenuOpen = false
	p.draftErr = ""
	p.dirty = false
	for _, prof := range u.profiles {
		if prof.ID == id {
			p.loadedVer = prof.SecretVer
			p.nameEd.SetText(prof.Name)
			p.balanceMode = prof.BalanceMode
			if p.balanceMode == "" {
				p.balanceMode = "single"
			}
			// F02: preserve 0 ("All") verbatim instead of clobbering it to 1.
			p.activeCount = prof.BalanceActive
			if p.activeCount < 0 {
				p.activeCount = 0
			}
			p.failover = prof.Failover
			p.serverIDs = append([]string(nil), prof.ServerIDs...)
			if len(p.serverIDs) == 0 {
				// Map server names to IDs if available; note backendListServers() may
				// trigger EnsureLibrary() migration and bump SecretVer on a legacy profile.
				all := u.backendListServers()
				u.RefreshProfiles()
				for _, fresh := range u.profiles {
					if fresh.ID == id {
						if fresh.SecretVer > p.loadedVer {
							p.loadedVer = fresh.SecretVer
						}
						if len(fresh.ServerIDs) > 0 {
							p.serverIDs = append([]string(nil), fresh.ServerIDs...)
						}
						break
					}
				}
				if len(p.serverIDs) == 0 {
					for _, sn := range prof.ServerNames {
						for _, s := range all {
							if s.Name == sn {
								p.serverIDs = append(p.serverIDs, s.ID)
								break
							}
						}
					}
				}
			}
			// F02/R1: populate checked ruleSetIDs from enabled RuleSetLinks first,
			// then merge any legacy RuleSetIDs not already listed (deduplicated, preserving order).
			// Preserve full RuleSetLinks so per-link Action/ServerID/ServerName survive saves.
			p.ruleSetLinks = cloneProfileRuleSetLinksGUI(prof.RuleSetLinks)
			seenRS := make(map[string]bool, len(prof.RuleSetLinks)+len(prof.RuleSetIDs))
			disabledRS := make(map[string]bool)
			p.ruleSetIDs = nil
			for _, link := range prof.RuleSetLinks {
				rsID := strings.TrimSpace(link.RuleSetID)
				if rsID == "" {
					continue
				}
				key := strings.ToLower(rsID)
				if !link.Enabled {
					disabledRS[key] = true
					continue
				}
				if !seenRS[key] {
					seenRS[key] = true
					p.ruleSetIDs = append(p.ruleSetIDs, rsID)
				}
			}
			for _, rawID := range prof.RuleSetIDs {
				rsID := strings.TrimSpace(rawID)
				if rsID == "" {
					continue
				}
				key := strings.ToLower(rsID)
				if seenRS[key] || disabledRS[key] {
					continue
				}
				seenRS[key] = true
				p.ruleSetIDs = append(p.ruleSetIDs, rsID)
			}
			return
		}
	}
}

// layoutProfilesPage renders D4 Profiles split list + editor matching
// design-handoff/layout/profiles.png.
func (u *UI) layoutProfilesPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(200, w-2*padH)
	y := gtx.Dp(48)

	u.syncProfileEditorSelection()

	if u.profilesPage.newBtn.Clicked(gtx) {
		u.profilesPage.creatingNew = true
		u.profilesPage.selectedID = ""
		u.profilesPage.loadedID = ""
		u.profilesPage.loadedVer = 0
		u.profilesPage.nameEd.SetText("")
		u.profilesPage.balanceMode = "single"
		u.profilesPage.activeCount = 0
		u.profilesPage.failover = true
		u.profilesPage.serverIDs = nil
		if srvs := u.backendListServers(); len(srvs) > 0 {
			u.profilesPage.serverIDs = []string{srvs[0].ID}
		}
		u.profilesPage.ruleSetIDs = nil
		u.profilesPage.ruleSetLinks = nil
		u.profilesPage.ruleSetMenuOpen = false
		u.profilesPage.dirty = true
		u.profilesPage.draftErr = ""
	}

	// Header: Title + subtitle + "+ New profile" cream button (wraps cleanly below on narrow widths, U5).
	titleStr := u.t("nav.profiles")
	titleM := measureStyledText(gtx, u.shaper, pmStylePageTitle, 1, titleStr)
	newLbl := u.t("profiles.newProfile")
	nw := min(innerW, max(gtx.Dp(168), measurePrimaryButtonWidth(gtx, u.shaper, "add", newLbl)))
	headerBtnInline := titleM.Size.X+gtx.Dp(16)+nw <= innerW

	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePageTitle, u.pal.Text, text.Start, 1, titleStr)
	to.Pop()

	subMaxW := innerW
	if headerBtnInline {
		subMaxW = max(120, innerW-nw-gtx.Dp(16))
	}
	so := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(subMaxW, gtx.Dp(22))}
	layoutStyledText(sg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.subtitle"))
	so.Pop()

	if headerBtnInline {
		no := op.Offset(image.Pt(padH+innerW-nw, y+gtx.Dp(4))).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Exact(image.Pt(nw, gtx.Dp(42)))
		drawCreamPrimaryButton(ng, u.shaper, u.pal, &u.profilesPage.newBtn, "add", newLbl, true, u.pal.Bg)
		no.Pop()
		y += gtx.Dp(82)
	} else {
		y += gtx.Dp(74)
		no := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Exact(image.Pt(nw, gtx.Dp(38)))
		drawCreamPrimaryButton(ng, u.shaper, u.pal, &u.profilesPage.newBtn, "add", newLbl, true, u.pal.Bg)
		no.Pop()
		y += gtx.Dp(50)
	}

	// Split pane: Left list (~28%) + Right editor (~72%) on wide, stacked on compact.
	availH := max(gtx.Dp(260), h-y-gtx.Dp(ContentInset))
	stacked := bp == bpCompact || innerW < gtx.Dp(760)
	var listR, editR image.Rectangle
	if stacked {
		lh := min(gtx.Dp(180), availH/3)
		listR = image.Rect(padH, y, padH+innerW, y+lh)
		editR = image.Rect(padH, y+lh+gtx.Dp(PanelGap), padH+innerW, y+availH)
	} else {
		lw := min(gtx.Dp(290), int(float32(innerW)*0.27))
		listR = image.Rect(padH, y, padH+lw, y+availH)
		editR = image.Rect(padH+lw+gtx.Dp(PanelGap), y, padH+innerW, y+availH)
	}

	u.layoutProfilesListPane(gtx, snap, listR)
	u.layoutProfileEditorPane(gtx, snap, editR)
}

func (u *UI) layoutProfilesListPane(gtx layout.Context, snap core.Snapshot, r image.Rectangle) {
	drawPanelCard(gtx, u.pal, r)
	pad := gtx.Dp(12)
	innerW := max(80, r.Dx()-2*pad)

	if len(u.profiles) == 0 {
		o := op.Offset(image.Pt(r.Min.X+pad, r.Min.Y+gtx.Dp(20))).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(48))}
		layoutStyledText(g, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, u.t("profiles.empty"))
		o.Pop()
		return
	}

	off := op.Offset(image.Pt(r.Min.X+pad, r.Min.Y+pad)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(innerW, max(40, r.Dy()-2*pad)))
	u.profilesPage.list.Layout(lg, len(u.profiles), func(gtx layout.Context, i int) layout.Dimensions {
		prof := u.profiles[i]
		btn, ok := u.profilesPage.rowClicks[prof.ID]
		if !ok {
			btn = &widget.Clickable{}
			u.profilesPage.rowClicks[prof.ID] = btn
		}
		if btn.Clicked(gtx) {
			u.loadProfileIntoDraft(prof.ID)
		}
		isSel := !u.profilesPage.creatingNew && u.profilesPage.selectedID == prof.ID
		isRunning := isSessionLocked(snap.State) && snap.ProfileID == prof.ID
		isActive := prof.ID == u.activeProfileID
		rowH := gtx.Dp(66)

		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(innerW, rowH))
		btn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			box := image.Rect(0, gtx.Dp(2), innerW, rowH-gtx.Dp(2))
			if isSel {
				drawGradBorderedRRect(gtx.Ops, box, gtx.Dp(InputRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.ActiveTop, u.pal.ActiveBottom)
			} else if btn.Hovered() {
				fillRRect(gtx.Ops, box, gtx.Dp(InputRadius), u.pal.Hover)
			}
			no := op.Offset(image.Pt(gtx.Dp(14), gtx.Dp(12))).Push(gtx.Ops)
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(max(40, innerW-gtx.Dp(28)), gtx.Dp(22))}
			layoutStyledText(ng, u.shaper, pmStyleSection, u.pal.Text, text.Start, 1, prof.Name)
			no.Pop()

			meta := u.loc.N("servers", prof.ServerCount)
			if isRunning {
				meta += " · " + u.t("ov.runningBadge")
			} else if isActive {
				meta += " · " + u.t("ov.activeBadge")
			}
			mo := op.Offset(image.Pt(gtx.Dp(14), gtx.Dp(38))).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Constraints{Max: image.Pt(max(40, innerW-gtx.Dp(28)), gtx.Dp(18))}
			layoutStyledText(mg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, meta)
			mo.Pop()
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		})
		return layout.Dimensions{Size: image.Pt(innerW, rowH)}
	})
	off.Pop()
}

func (u *UI) layoutProfileEditorPane(gtx layout.Context, snap core.Snapshot, r image.Rectangle) {
	drawPanelCard(gtx, u.pal, r)
	p := &u.profilesPage
	padH := gtx.Dp(PanelInset)
	innerW := max(120, r.Dx()-2*padH)
	hairline := max(1, gtx.Dp(1))

	if !p.creatingNew && p.selectedID == "" {
		o := op.Offset(image.Pt(r.Min.X+padH, r.Min.Y+gtx.Dp(24))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, u.t("profiles.selectOrCreate"))
		o.Pop()
		return
	}

	// Process editor actions.
	if p.dupBtn.Clicked(gtx) && !p.creatingNew && p.selectedID != "" {
		if err := u.backendDuplicateProfile(p.selectedID); err != nil {
			u.showToast(gtx.Now, profiles.RedactError(err))
		} else {
			u.RefreshProfiles()
			u.showToast(gtx.Now, u.t("toast.duplicated"))
		}
	}
	if p.delBtn.Clicked(gtx) && !p.creatingNew && p.selectedID != "" {
		p.confirmDel = true
	}
	if p.confirmCancel.Clicked(gtx) {
		p.confirmDel = false
	}
	if p.confirmDelBtn.Clicked(gtx) && p.selectedID != "" {
		if isSessionLocked(snap.State) && snap.ProfileID == p.selectedID {
			p.draftErr = u.t("profiles.disconnectToDelete")
			p.confirmDel = false
		} else if err := u.backend.DeleteProfile(p.selectedID); err != nil {
			p.draftErr = profiles.RedactError(err)
			p.confirmDel = false
		} else {
			p.confirmDel = false
			p.selectedID = ""
			p.loadedID = ""
			u.RefreshProfiles()
			u.syncProfileEditorSelection()
			u.showToast(gtx.Now, u.t("toast.deletedSimple"))
			return
		}
	}
	if p.balanceBtn.Clicked(gtx) {
		u.toggleDropdown("profile-balance", gtx.Now)
	}
	if p.activeAllBtn.Clicked(gtx) {
		p.activeCount = 0
		p.dirty = true
	}
	if p.activeDecBtn.Clicked(gtx) && p.activeCount > 0 {
		p.activeCount--
		p.dirty = true
	}
	if p.activeIncBtn.Clicked(gtx) && p.activeCount < max(1, len(p.serverIDs)) {
		p.activeCount++
		p.dirty = true
	}
	if p.failoverBtn.Clicked(gtx) {
		p.failover = !p.failover
		p.dirty = true
	}
	if p.addServerBtn.Clicked(gtx) {
		p.addServerOpen = !p.addServerOpen
	}
	if p.ruleSetBtn.Clicked(gtx) {
		p.ruleSetMenuOpen = !p.ruleSetMenuOpen
	}
	if p.openRoutesBtn.Clicked(gtx) && !p.creatingNew && p.selectedID != "" {
		u.routesPage.profileID = p.selectedID
		u.navigateLocked(PageRoutes)
		return
	}
	if p.cancelBtn.Clicked(gtx) {
		p.dirty = false
		p.creatingNew = false
		p.draftErr = ""
		if p.selectedID != "" {
			u.loadProfileIntoDraft(p.selectedID)
		} else {
			u.syncProfileEditorSelection()
		}
	}
	if p.saveBtn.Clicked(gtx) {
		u.saveProfileDraft(gtx.Now, snap)
	}
	if p.reconnLaterBtn.Clicked(gtx) {
		p.reconnPrompt = false
	}
	if p.reconnYesBtn.Clicked(gtx) {
		p.reconnPrompt = false
		u.reconnectToProfile(p.selectedID, gtx.Now)
	}

	// Top header (pinned) + scrollable editor body + pinned bottom Cancel/Save bar (U5).
	headerY := r.Min.Y + gtx.Dp(20)
	title := u.t("profiles.paramsTitle")
	if p.creatingNew {
		title = u.t("profiles.newProfile")
	}
	to := op.Offset(image.Pt(r.Min.X+padH, headerY)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, title)
	to.Pop()

	// Top-right Duplicate + Delete icon tools matching profiles.png.
	if !p.creatingNew && p.selectedID != "" {
		toolSz := gtx.Dp(ToolSize)
		do := op.Offset(image.Pt(r.Max.X-padH-toolSz, headerY-gtx.Dp(4))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &p.delBtn, "delete", u.t("common.delete"), p.confirmDel)
		do.Pop()
		co := op.Offset(image.Pt(r.Max.X-padH-2*toolSz-gtx.Dp(8), headerY-gtx.Dp(4))).Push(gtx.Ops)
		drawToolIconButton(gtx, u.pal, &p.dupBtn, "copy", u.t("common.duplicate"), false)
		co.Pop()
	}

	footerH := gtx.Dp(66)
	if p.reconnPrompt {
		footerH += gtx.Dp(50)
	}
	bodyTop := headerY + gtx.Dp(38)
	bodyBot := max(bodyTop+gtx.Dp(80), r.Max.Y-footerH)
	bodyRect := image.Rect(r.Min.X, bodyTop, r.Max.X, bodyBot)
	boOff := op.Offset(bodyRect.Min).Push(gtx.Ops)
	bgx := gtx
	bgx.Constraints = layout.Exact(bodyRect.Size())
	p.editorList.Layout(bgx, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		y := 0
		inH := gtx.Dp(ButtonH)
		// Inline delete confirm strip.
		if p.confirmDel {
			bh := gtx.Dp(34)
			drawBorderedRRect(gtx.Ops, image.Rect(padH, y, r.Dx()-padH, y+gtx.Dp(44)), gtx.Dp(ToolRadius), hairline, u.pal.DangerLine, u.pal.DangerBg)
			mo := op.Offset(image.Pt(padH+gtx.Dp(12), y+gtx.Dp(12))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 1, u.t("profiles.confirmDeleteInline"))
			mo.Pop()
			dw := gtx.Dp(90)
			cw := gtx.Dp(90)
			xo := op.Offset(image.Pt(r.Dx()-padH-dw-gtx.Dp(6), y+gtx.Dp(5))).Push(gtx.Ops)
			xg := gtx
			xg.Constraints = layout.Exact(image.Pt(dw, bh))
			drawSecondaryGradButton(xg, u.shaper, u.pal, &p.confirmDelBtn, "", u.t("common.delete"), true, true)
			xo.Pop()
			co := op.Offset(image.Pt(r.Dx()-padH-dw-cw-gtx.Dp(12), y+gtx.Dp(5))).Push(gtx.Ops)
			cg := gtx
			cg.Constraints = layout.Exact(image.Pt(cw, bh))
			drawSecondaryGradButton(cg, u.shaper, u.pal, &p.confirmCancel, "", u.t("common.cancel"), true, false)
			co.Pop()
			y += gtx.Dp(54)
		}

		// Name & Balance Mode row (side-by-side when wide, stacked cleanly on narrow widths).
		stackFields := innerW < gtx.Dp(380)
		if stackFields {
			lo1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.fieldName"))
			lo1.Pop()
			y += gtx.Dp(22)
			nameBox := image.Rect(padH, y, padH+innerW, y+inH)
			drawBorderedRRect(gtx.Ops, nameBox, gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
			eo := op.Offset(image.Pt(nameBox.Min.X+gtx.Dp(14), nameBox.Min.Y+gtx.Dp(12))).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Exact(image.Pt(max(40, innerW-gtx.Dp(28)), inH-gtx.Dp(20)))
			ed := theme.StyledEditor(u.mtheme, u.pal, &p.nameEd, u.t("profiles.namePlaceholder"))
			ed.Font = theme.SansRegular
			ed.TextSize = 14
			ed.Color = u.pal.Text
			ed.HintColor = u.pal.Axis
			ed.Layout(eg)
			eo.Pop()
			y += inH + gtx.Dp(10)

			lo2 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.fieldBalance"))
			lo2.Pop()
			y += gtx.Dp(22)
			balAnchorY := bodyRect.Min.Y + y - p.editorList.Position.Offset
			balAnchor := image.Rect(bodyRect.Min.X+padH, balAnchorY, bodyRect.Min.X+padH+innerW, balAnchorY+inH)
			bo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(innerW, inH))
			drawSelectDropdown(bg, u.shaper, u.pal, &p.balanceBtn, u.balanceModeLabel(p.balanceMode), true)
			bo.Pop()
			if u.openDropdownID == "profile-balance" {
				u.registerProfileBalanceDropdown(balAnchor)
			}
			y += inH + gtx.Dp(14)
		} else {
			halfW := (innerW - gtx.Dp(16)) / 2
			lo1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.fieldName"))
			lo1.Pop()
			lo2 := op.Offset(image.Pt(padH+halfW+gtx.Dp(16), y)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.fieldBalance"))
			lo2.Pop()
			y += gtx.Dp(24)

			nameBox := image.Rect(padH, y, padH+halfW, y+inH)
			drawBorderedRRect(gtx.Ops, nameBox, gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
			eo := op.Offset(image.Pt(nameBox.Min.X+gtx.Dp(14), nameBox.Min.Y+gtx.Dp(12))).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Exact(image.Pt(max(40, halfW-gtx.Dp(28)), inH-gtx.Dp(20)))
			ed := theme.StyledEditor(u.mtheme, u.pal, &p.nameEd, u.t("profiles.namePlaceholder"))
			ed.Font = theme.SansRegular
			ed.TextSize = 14
			ed.Color = u.pal.Text
			ed.HintColor = u.pal.Axis
			ed.Layout(eg)
			eo.Pop()

			balAnchorY := bodyRect.Min.Y + y - p.editorList.Position.Offset
			balAnchor := image.Rect(bodyRect.Min.X+padH+halfW+gtx.Dp(16), balAnchorY, bodyRect.Min.X+padH+halfW+gtx.Dp(16)+halfW, balAnchorY+inH)
			bo := op.Offset(image.Pt(padH+halfW+gtx.Dp(16), y)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(halfW, inH))
			drawSelectDropdown(bg, u.shaper, u.pal, &p.balanceBtn, u.balanceModeLabel(p.balanceMode), true)
			bo.Pop()
			if u.openDropdownID == "profile-balance" {
				u.registerProfileBalanceDropdown(balAnchor)
			}
			y += inH + gtx.Dp(14)
		}

		// Active servers count row ("All" for 0, or 1..N) — visible whenever multi-server balancing applies (F02).
		if p.balanceMode != "single" || p.activeCount > 0 {
			actLbl := u.t("profiles.activeServers")
			ao := op.Offset(image.Pt(padH, y+gtx.Dp(6))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, actLbl)
			ao.Pop()

			valLbl := u.t("profiles.activeAll")
			if p.activeCount > 0 {
				valLbl = fmt.Sprintf("%d", p.activeCount)
			}
			ctrlH := gtx.Dp(30)
			allW := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, u.t("profiles.activeAll")).Size.X + gtx.Dp(18)
			stepW := gtx.Dp(30)
			valW := max(gtx.Dp(54), measureStyledText(gtx, u.shaper, pmStyleMono, 1, valLbl).Size.X+gtx.Dp(16))
			rx := r.Dx() - padH

			rx -= stepW
			io := op.Offset(image.Pt(rx, y)).Push(gtx.Ops)
			ig := gtx
			ig.Constraints = layout.Exact(image.Pt(stepW, ctrlH))
			drawSecondaryGradButton(ig, u.shaper, u.pal, &p.activeIncBtn, "", "+", p.activeCount < max(1, len(p.serverIDs)), false)
			io.Pop()

			rx -= valW + gtx.Dp(4)
			vo := op.Offset(image.Pt(rx, y+gtx.Dp(5))).Push(gtx.Ops)
			vg := gtx
			vg.Constraints = layout.Exact(image.Pt(valW, ctrlH))
			layoutStyledText(vg, u.shaper, pmStyleMono, u.pal.Text, text.Middle, 1, valLbl)
			vo.Pop()

			rx -= stepW + gtx.Dp(4)
			do := op.Offset(image.Pt(rx, y)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(image.Pt(stepW, ctrlH))
			drawSecondaryGradButton(dg, u.shaper, u.pal, &p.activeDecBtn, "", "−", p.activeCount > 0, false)
			do.Pop()

			rx -= allW + gtx.Dp(8)
			allo := op.Offset(image.Pt(rx, y)).Push(gtx.Ops)
			allg := gtx
			allg.Constraints = layout.Exact(image.Pt(allW, ctrlH))
			drawSecondaryGradButton(allg, u.shaper, u.pal, &p.activeAllBtn, "", u.t("profiles.activeAll"), p.activeCount != 0, false)
			allo.Pop()
			y += ctrlH + gtx.Dp(12)
		} else {
			y += gtx.Dp(8)
		}

		// Profile Servers header + "+ Add" button.
		sho := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Text, text.Start, 1, u.t("profiles.serversHeading"))
		sho.Pop()

		addLbl := "+ " + u.t("common.add")
		aw := max(gtx.Dp(72), measureSecondaryButtonWidth(gtx, u.shaper, "", addLbl))
		ao := op.Offset(image.Pt(r.Dx()-padH-aw, y-gtx.Dp(4))).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Exact(image.Pt(aw, gtx.Dp(30)))
		drawSecondaryGradButton(ag, u.shaper, u.pal, &p.addServerBtn, "", addLbl, true, false)
		ao.Pop()
		y += gtx.Dp(32)

		// Optional picker to add server from library.
		allServers := u.backendListServers()
		if p.addServerOpen {
			var candidates []profiles.ServerMeta
			for _, s := range allServers {
				if !slices.Contains(p.serverIDs, s.ID) {
					candidates = append(candidates, s)
				}
			}
			if len(candidates) == 0 {
				mo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.allServersAdded"))
				mo.Pop()
				y += gtx.Dp(26)
			} else {
				cx := padH
				for _, s := range candidates {
					cb, ok := p.addSrvClicks[s.ID]
					if !ok {
						cb = &widget.Clickable{}
						p.addSrvClicks[s.ID] = cb
					}
					if cb.Clicked(gtx) {
						p.serverIDs = append(p.serverIDs, s.ID)
						p.dirty = true
						p.addServerOpen = false
					}
					cw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, "+ "+s.Name).Size.X + gtx.Dp(18)
					if cx+cw > r.Dx()-padH && cx > padH {
						cx = padH
						y += gtx.Dp(34)
					}
					co := op.Offset(image.Pt(cx, y)).Push(gtx.Ops)
					cg := gtx
					cg.Constraints = layout.Exact(image.Pt(min(cw, innerW), gtx.Dp(28)))
					drawSecondaryGradButton(cg, u.shaper, u.pal, cb, "", "+ "+s.Name, true, false)
					co.Pop()
					cx += min(cw, innerW) + gtx.Dp(6)
				}
				y += gtx.Dp(36)
			}
		}

		// Ordered server rows with smooth visual 6-dot drag-and-drop (no ugly swap button!).
		srvByID := make(map[string]profiles.ServerMeta, len(allServers))
		for _, s := range allServers {
			srvByID[s.ID] = s
		}
		// Advance smooth 150ms neighbor slide animations.
		if len(p.dragRowAnimY) > 0 && !gtx.Now.IsZero() {
			dt := float64(0)
			if !p.dragAnimLast.IsZero() {
				dt = gtx.Now.Sub(p.dragAnimLast).Seconds()
				if dt < 0 {
					dt = 0
				} else if dt > 0.05 {
					dt = 0.05
				}
			}
			p.dragAnimLast = gtx.Now
			decay := float32(math.Exp(-dt / 0.045))
			anyAnim := false
			for id, off := range p.dragRowAnimY {
				if u.ReducedMotion || u.prefs.Shoroh.ReducedMotion {
					delete(p.dragRowAnimY, id)
					continue
				}
				next := off * decay
				if math.Abs(float64(next)) < 0.5 {
					delete(p.dragRowAnimY, id)
				} else {
					p.dragRowAnimY[id] = next
					anyAnim = true
				}
			}
			if anyAnim {
				gtx.Execute(op.InvalidateCmd{})
			}
		} else {
			p.dragAnimLast = gtx.Now
		}

		rowH := gtx.Dp(44)
		serversStartY := y
		serversEndY := serversStartY + len(p.serverIDs)*rowH
		localGripRect := image.Rect(padH-gtx.Dp(4), serversStartY, padH+gtx.Dp(26), serversEndY)
		p.dragRowH = rowH
		p.dragListRect = localGripRect.Add(bodyRect.Min)

		u.handleProfileServerDrag(gtx, serversStartY, rowH)

		const settleDur = 140 * time.Millisecond
		settleEl := gtx.Now.Sub(p.dragSettleAt)
		if p.dragSettling && (settleEl >= settleDur || settleEl < 0 || p.dragSettleAt.IsZero()) {
			p.dragSettling = false
			p.dragSettleID = ""
		}

		remIdx := -1
		liftedSID := p.dragSrvID
		if p.dragSettling {
			liftedSID = p.dragSettleID
		}
		draggedIdx := -1
		draggedSID := ""

		drawServerRowContent := func(gtx layout.Context, rowY, idx int, sid string, activeGrip bool) {
			name := sid
			addr := ""
			if s, ok := srvByID[sid]; ok {
				name = s.Name
				addr = strings.TrimSpace(s.Address)
			}
			gripCol := u.pal.Muted
			if activeGrip {
				gripCol = u.pal.Accent
			}
			goff := op.Offset(image.Pt(padH, rowY+gtx.Dp(13))).Push(gtx.Ops)
			drawPMIcon(gtx, "grip", unit.Dp(16), gripCol)
			goff.Pop()

			metaTxt := addr
			if p.balanceMode == "single" && idx == 0 {
				if metaTxt != "" {
					metaTxt = u.t("profiles.roleMain") + " · " + metaTxt
				} else {
					metaTxt = u.t("profiles.roleMain")
				}
			}
			nameMaxW := max(80, innerW-gtx.Dp(70))
			if metaTxt != "" && innerW >= gtx.Dp(340) {
				nameMaxW = max(80, innerW/2-gtx.Dp(36))
			}

			no := op.Offset(image.Pt(padH+gtx.Dp(26), rowY+gtx.Dp(11))).Push(gtx.Ops)
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(nameMaxW, rowH)}
			layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, name)
			no.Pop()

			if metaTxt != "" && innerW >= gtx.Dp(340) {
				mx := padH + innerW/2 - gtx.Dp(8)
				mw := max(40, r.Dx()-padH-gtx.Dp(40)-mx)
				ro := op.Offset(image.Pt(mx, rowY+gtx.Dp(12))).Push(gtx.Ops)
				rg := gtx
				rg.Constraints = layout.Constraints{Max: image.Pt(mw, rowH)}
				layoutStyledText(rg, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, metaTxt)
				ro.Pop()
			}

			remBtn := ensureClickMap(p.srvRemClicks, sid)
			xo := op.Offset(image.Pt(r.Dx()-padH-gtx.Dp(32), rowY+gtx.Dp(6))).Push(gtx.Ops)
			drawToolIconButton(gtx, u.pal, remBtn, "close", u.t("common.remove"), false)
			xo.Pop()
		}

		// Paint the soft drop slot behind all sliding neighbor rows.
		if liftedSID != "" {
			if di := slices.Index(p.serverIDs, liftedSID); di >= 0 {
				draggedIdx = di
				draggedSID = liftedSID
				slotY := serversStartY + di*rowH
				slotBox := image.Rect(padH, slotY+gtx.Dp(3), r.Dx()-padH, slotY+rowH-gtx.Dp(3))
				fillRRect(gtx.Ops, slotBox, gtx.Dp(ToolRadius), theme.WithAlpha(u.pal.Accent, 0.08))
				drawRRectStroke(gtx.Ops, slotBox.Inset(1), gtx.Dp(ToolRadius), float32(max(1, gtx.Dp(1))), theme.WithAlpha(u.pal.Accent, 0.45))
			}
		}

		for idx, sid := range p.serverIDs {
			remBtn := ensureClickMap(p.srvRemClicks, sid)
			if remBtn.Clicked(gtx) && len(p.serverIDs) > 1 {
				remIdx = idx
			}
			if idx != draggedIdx {
				slideOff := int(math.Round(float64(p.dragRowAnimY[sid])))
				if slideOff != 0 {
					so := op.Offset(image.Pt(0, slideOff)).Push(gtx.Ops)
					drawServerRowContent(gtx, y, idx, sid, false)
					fillRect(gtx.Ops, image.Rect(padH, y+rowH-hairline, r.Dx()-padH, y+rowH), u.pal.Line)
					so.Pop()
				} else {
					drawServerRowContent(gtx, y, idx, sid, false)
					fillRect(gtx.Ops, image.Rect(padH, y+rowH-hairline, r.Dx()-padH, y+rowH), u.pal.Line)
				}
			}
			y += rowH
		}

		// One stationary grip column keeps the drag gesture alive across multi-row swaps.
		if len(p.serverIDs) > 1 && !localGripRect.Empty() {
			gArea := clip.Rect(localGripRect).Push(gtx.Ops)
			if p.dragSrvID != "" {
				pointer.CursorGrabbing.Add(gtx.Ops)
			} else {
				pointer.CursorGrab.Add(gtx.Ops)
			}
			event.Op(gtx.Ops, &p.dragGripTag)
			gArea.Pop()
		}

		// Render floating lifted server card on top of server rows while dragging or settling.
		if draggedSID != "" && draggedIdx >= 0 && draggedIdx < len(p.serverIDs) {
			floatY := p.dragCardY
			liftAlpha := float32(1)
			if p.dragSettling {
				t := easeOutCubic(float32(settleEl) / float32(settleDur))
				floatY = p.dragSettleFromY + (p.dragSettleToY-p.dragSettleFromY)*t
				liftAlpha = 1 - 0.35*t
				gtx.Execute(op.InvalidateCmd{})
			}
			fy := int(math.Round(float64(floatY)))
			cardBox := image.Rect(padH-gtx.Dp(6), fy, r.Dx()-padH+gtx.Dp(6), fy+rowH)
			shadowCol := color.NRGBA{R: 0, G: 0, B: 0, A: uint8(math.Round(96 * float64(liftAlpha)))}
			if u.pal.IsLight {
				shadowCol = color.NRGBA{R: 28, G: 22, B: 16, A: uint8(math.Round(44 * float64(liftAlpha)))}
			}
			fillRRect(gtx.Ops, image.Rect(cardBox.Min.X-1, cardBox.Min.Y+gtx.Dp(4), cardBox.Max.X+1, cardBox.Max.Y+gtx.Dp(6)), gtx.Dp(InputRadius)+1, shadowCol)
			drawBorderedRRect(gtx.Ops, cardBox, gtx.Dp(InputRadius), max(hairline, gtx.Dp(1)), u.pal.AccentEdge, u.pal.Raised)
			drawServerRowContent(gtx, fy, draggedIdx, draggedSID, true)
		}

		// Apply deferred server removal safely after iteration.
		if remIdx >= 0 && remIdx < len(p.serverIDs) && len(p.serverIDs) > 1 {
			p.serverIDs = append(p.serverIDs[:remIdx], p.serverIDs[remIdx+1:]...)
			p.dirty = true
			gtx.Execute(op.InvalidateCmd{})
		}
		y += gtx.Dp(16)

		// Routing rules selector (multi-select preserving ALL attached sets & order) + link to Routes editor.
		allRuleSets := u.backendListRuleSets()
		// Drain rule-set checkbox clicks BEFORE computing rsLabel & rendering so
		// BOTH the summary label and every checkbox update on Frame #1 with a stationary mouse!
		if p.ruleSetMenuOpen && len(allRuleSets) > 0 {
			for _, rs := range allRuleSets {
				cb := ensureClickMap(p.ruleSetClicks, rs.ID)
				if cb.Clicked(gtx) {
					if idx := slices.Index(p.ruleSetIDs, rs.ID); idx >= 0 {
						p.ruleSetIDs = append(p.ruleSetIDs[:idx], p.ruleSetIDs[idx+1:]...)
					} else {
						p.ruleSetIDs = append(p.ruleSetIDs, rs.ID)
					}
					p.dirty = true
					gtx.Execute(op.InvalidateCmd{})
				}
			}
		}

		rl := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("profiles.routingRules"))
		rl.Pop()
		y += gtx.Dp(24)

		rsLabel := u.t("profiles.personalRules")
		if len(p.ruleSetIDs) == 1 {
			rsLabel = p.ruleSetIDs[0]
			for _, rs := range allRuleSets {
				if rs.ID == p.ruleSetIDs[0] {
					rsLabel = rs.Name
					break
				}
			}
		} else if len(p.ruleSetIDs) > 1 {
			rsLabel = u.tf("profiles.ruleSetsCount", len(p.ruleSetIDs))
		}
		openRLbl := u.t("profiles.openRoutes")
		orW := max(gtx.Dp(96), measureSecondaryButtonWidth(gtx, u.shaper, "", openRLbl))
		if innerW < orW+gtx.Dp(150) {
			rso := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			rsg := gtx
			rsg.Constraints = layout.Exact(image.Pt(innerW, inH))
			drawSelectDropdown(rsg, u.shaper, u.pal, &p.ruleSetBtn, rsLabel, true)
			rso.Pop()
			y += inH + gtx.Dp(8)

			oro := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			org := gtx
			org.Constraints = layout.Exact(image.Pt(min(orW, innerW), inH))
			drawSecondaryGradButton(org, u.shaper, u.pal, &p.openRoutesBtn, "", openRLbl, !p.creatingNew && p.selectedID != "", false)
			oro.Pop()
			y += inH + gtx.Dp(10)
		} else {
			selW := max(120, innerW-orW-gtx.Dp(10))
			rso := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			rsg := gtx
			rsg.Constraints = layout.Exact(image.Pt(selW, inH))
			drawSelectDropdown(rsg, u.shaper, u.pal, &p.ruleSetBtn, rsLabel, true)
			rso.Pop()

			oro := op.Offset(image.Pt(padH+selW+gtx.Dp(10), y)).Push(gtx.Ops)
			org := gtx
			org.Constraints = layout.Exact(image.Pt(orW, inH))
			drawSecondaryGradButton(org, u.shaper, u.pal, &p.openRoutesBtn, "", openRLbl, !p.creatingNew && p.selectedID != "", false)
			oro.Pop()
			y += inH + gtx.Dp(10)
		}

		// Inline multi-select checklist when Rule Sets dropdown is open (unclipped shared measurement!).
		if p.ruleSetMenuOpen && len(allRuleSets) > 0 {
			cx := padH
			for _, rs := range allRuleSets {
				cb := ensureClickMap(p.ruleSetClicks, rs.ID)
				checked := slices.Contains(p.ruleSetIDs, rs.ID)
				cw := measurePMCheckboxWidth(gtx, u.shaper, rs.Name)
				if cx+cw > r.Dx()-padH && cx > padH {
					cx = padH
					y += gtx.Dp(32)
				}
				co := op.Offset(image.Pt(cx, y)).Push(gtx.Ops)
				cg := gtx
				cg.Constraints = layout.Constraints{Max: image.Pt(min(cw, innerW), gtx.Dp(28))}
				drawPMCheckbox(cg, u.shaper, u.pal, cb, checked, rs.Name)
				co.Pop()
				cx += min(cw, innerW) + gtx.Dp(14)
			}
			y += gtx.Dp(36)
		} else {
			y += gtx.Dp(8)
		}

		// Failover switch (matching profiles.png).
		fo := op.Offset(image.Pt(padH, y+gtx.Dp(2))).Push(gtx.Ops)
		fg := gtx
		fg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-gtx.Dp(56)), gtx.Dp(24))}
		layoutStyledText(fg, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, u.t("profiles.failover"))
		fo.Pop()
		so := op.Offset(image.Pt(r.Dx()-padH-gtx.Dp(42), y)).Push(gtx.Ops)
		drawPMSwitch(gtx, u.pal, &p.failoverBtn, p.failover, true, u.t("profiles.failover"))
		so.Pop()
		y += gtx.Dp(34)

		if p.draftErr != "" {
			eo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
			layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 2, p.draftErr)
			eo.Pop()
			y += gtx.Dp(26)
		} else {
			no := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
			layoutStyledText(ng, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, u.t("profiles.reconnectNote"))
			no.Pop()
			y += gtx.Dp(26)
		}
		return layout.Dimensions{Size: image.Pt(r.Dx(), y+gtx.Dp(8))}
	})
	boOff.Pop()

	// Subtle divider above pinned bottom actions so scrolling content never blends into buttons.
	fillRect(gtx.Ops, image.Rect(r.Min.X+padH, bodyBot, r.Max.X-padH, bodyBot+hairline), u.pal.Line)

	// Reconnect prompt after editing the active running profile.
	if p.reconnPrompt {
		ry := r.Max.Y - gtx.Dp(104)
		drawBorderedRRect(gtx.Ops, image.Rect(r.Min.X+padH, ry, r.Max.X-padH, ry+gtx.Dp(42)), gtx.Dp(ToolRadius), hairline, u.pal.AccentEdge, u.pal.Raised)
		po := op.Offset(image.Pt(r.Min.X+padH+gtx.Dp(12), ry+gtx.Dp(11))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Accent, text.Start, 1, u.t("profiles.savedReconnectAsk"))
		po.Pop()
		rw := max(gtx.Dp(110), measurePrimaryButtonWidth(gtx, u.shaper, "", u.t("ov.reconnectNow")))
		ro := op.Offset(image.Pt(r.Max.X-padH-rw-gtx.Dp(6), ry+gtx.Dp(5))).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(rw, gtx.Dp(32)))
		drawCreamPrimaryButton(rg, u.shaper, u.pal, &p.reconnYesBtn, "", u.t("ov.reconnectNow"), true, u.pal.Raised)
		ro.Pop()
	}

	// Bottom-right Cancel / Save buttons matching profiles.png.
	by := r.Max.Y - gtx.Dp(54)
	bh := gtx.Dp(40)
	saveLbl := u.t("common.save")
	cancelLbl := u.t("common.cancel")
	sw := max(gtx.Dp(110), measurePrimaryButtonWidth(gtx, u.shaper, "", saveLbl))
	cw := max(gtx.Dp(96), measureSecondaryButtonWidth(gtx, u.shaper, "", cancelLbl))

	svo := op.Offset(image.Pt(r.Max.X-padH-sw, by)).Push(gtx.Ops)
	svg := gtx
	svg.Constraints = layout.Exact(image.Pt(sw, bh))
	drawCreamPrimaryButton(svg, u.shaper, u.pal, &p.saveBtn, "", saveLbl, true, u.pal.Panel)
	svo.Pop()

	cno := op.Offset(image.Pt(r.Max.X-padH-sw-cw-gtx.Dp(10), by)).Push(gtx.Ops)
	cng := gtx
	cng.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cng, u.shaper, u.pal, &p.cancelBtn, "", cancelLbl, true, false)
	cno.Pop()
}

func (u *UI) registerProfileBalanceDropdown(anchor image.Rectangle) {
	modes := []string{"single", "site", "random"}
	items := make([]pmDropdownItem, 0, len(modes))
	for _, m := range modes {
		val := m
		items = append(items, pmDropdownItem{
			Label:    u.balanceModeLabel(val),
			Selected: u.profilesPage.balanceMode == val,
			OnSelect: func() {
				if u.profilesPage.balanceMode != val {
					u.profilesPage.balanceMode = val
					u.profilesPage.dirty = true
				}
			},
		})
	}
	u.registerDropdownOverlay("profile-balance", anchor, false, anchor.Dx(), items)
}

func (u *UI) saveProfileDraft(now time.Time, snap core.Snapshot) {
	p := &u.profilesPage
	name := strings.TrimSpace(p.nameEd.Text())
	if name == "" {
		p.draftErr = u.t("profiles.errNameRequired")
		return
	}
	if len(p.serverIDs) == 0 {
		p.draftErr = u.t("profiles.errServerRequired")
		return
	}
	failover := p.failover
	// Preserve explicit non-nil slices so clearing all sets works while
	// keeping every attached set, its order (F02), and per-link RuleSetLinks
	// metadata (Action/ServerID/ServerName) without mutating global RuleSet.Enabled (R1).
	ruleSetIDs := make([]string, len(p.ruleSetIDs))
	copy(ruleSetIDs, p.ruleSetIDs)
	existingLinksByID := make(map[string]profiles.ProfileRuleSetLink, len(p.ruleSetLinks))
	for _, l := range p.ruleSetLinks {
		if k := strings.ToLower(strings.TrimSpace(l.RuleSetID)); k != "" {
			existingLinksByID[k] = l
		}
	}
	if !p.creatingNew && p.selectedID != "" {
		for _, prof := range u.profiles {
			if prof.ID == p.selectedID {
				for _, l := range prof.RuleSetLinks {
					if k := strings.ToLower(strings.TrimSpace(l.RuleSetID)); k != "" {
						if _, ok := existingLinksByID[k]; !ok {
							existingLinksByID[k] = l
						}
					}
				}
				break
			}
		}
	}
	ruleSetLinks := make([]profiles.ProfileRuleSetLink, 0, len(ruleSetIDs))
	for _, id := range ruleSetIDs {
		k := strings.ToLower(strings.TrimSpace(id))
		if k == "" {
			continue
		}
		if prev, ok := existingLinksByID[k]; ok {
			cp := prev.Clone()
			cp.RuleSetID = id
			cp.Enabled = true
			ruleSetLinks = append(ruleSetLinks, cp)
		} else {
			ruleSetLinks = append(ruleSetLinks, profiles.ProfileRuleSetLink{
				RuleSetID: id,
				Enabled:   true,
			})
		}
	}
	active := p.activeCount
	if active < 0 {
		active = 0
	}
	spec := profiles.ProfileSpec{
		ExpectedRevision:  p.loadedVer,
		Name:              name,
		ServerIDs:         append([]string(nil), p.serverIDs...),
		BalanceMode:       p.balanceMode,
		BalanceActive:     active, // 0 = "All" (F02)
		BalanceActivePtr:  &active,
		Failover:          &failover,
		RuleSetIDs:        ruleSetIDs,
		ClearRuleSetIDs:   len(ruleSetIDs) == 0,
		RuleSetLinks:      ruleSetLinks,
		ClearRuleSetLinks: len(ruleSetLinks) == 0,
	}

	var savedID string
	var err error
	if p.creatingNew {
		savedID, err = u.backendCreateProfile(spec)
	} else {
		savedID = p.selectedID
		err = u.backendSaveProfileVersioned(p.selectedID, p.loadedVer, spec)
	}
	if err != nil {
		if errors.Is(err, profiles.ErrProfileConflict) {
			p.draftErr = u.t("profiles.errConflict")
		} else {
			p.draftErr = profiles.RedactError(err)
		}
		return
	}
	p.creatingNew = false
	p.selectedID = savedID
	p.loadedID = savedID
	p.dirty = false
	p.draftErr = ""
	p.ruleSetMenuOpen = false
	u.RefreshProfiles()
	for _, prof := range u.profiles {
		if prof.ID == savedID {
			p.loadedVer = prof.SecretVer
			p.ruleSetLinks = cloneProfileRuleSetLinksGUI(prof.RuleSetLinks)
			break
		}
	}
	u.syncRoutesVersionAfterInAppSave(savedID)
	u.showToast(now, u.t("toast.saved"))
	if isSessionLocked(snap.State) && snap.ProfileID == savedID {
		p.reconnPrompt = true
	}
}

func ensureClickMap(m map[string]*widget.Clickable, key string) *widget.Clickable {
	b, ok := m[key]
	if !ok {
		b = &widget.Clickable{}
		m[key] = b
	}
	return b
}

func (u *UI) fmtServerCountBadge(n int) string {
	return fmt.Sprintf("%d", n)
}
