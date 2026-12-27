package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func (u *UI) layoutSheetOverlay(gtx layout.Context, snap core.Snapshot) (animating bool) {
	target := u.activeSheet
	if target == SheetNone && u.closingSheet == SheetNone {
		return false
	}

	w := gtx.Constraints.Max.X
	totalH := gtx.Constraints.Max.Y
	sheetTop := gtx.Dp(theme.SheetDesktopTop)
	if sheetTop >= totalH {
		return false
	}
	sheetH := totalH - sheetTop

	var progress float32 = 1.0
	sheetID := target
	if target != SheetNone {
		if !u.sheetAnimFrom.IsZero() {
			elapsed := gtx.Now.Sub(u.sheetAnimFrom)
			if elapsed < theme.DurationSheetEnter {
				animating = true
				progress = theme.EaseStandard(float32(elapsed) / float32(theme.DurationSheetEnter))
			} else {
				u.sheetAnimFrom = time.Time{}
				progress = 1.0
			}
		}
	} else {
		sheetID = u.closingSheet
		elapsed := gtx.Now.Sub(u.sheetAnimFrom)
		if elapsed < theme.DurationSheetExit {
			animating = true
			progress = 1.0 - theme.EaseExit(float32(elapsed)/float32(theme.DurationSheetExit))
		} else {
			u.closingSheet = SheetNone
			u.sheetAnimFrom = time.Time{}
			return false
		}
	}

	if u.sheetCloseBtn.Clicked(gtx) {
		u.CloseSheet(gtx.Now)
	}
	if u.sheetScrimBtn.Clicked(gtx) {
		u.CloseSheet(gtx.Now)
	}

	// Flat 72% scrim covering y = 52..bottom (never blur, §1.4 & §5.4).
	scrimRect := image.Rect(0, sheetTop, w, totalH)
	scrimCol := theme.WithAlpha(theme.OverlayScrim, progress)
	fillRect(gtx.Ops, scrimRect, scrimCol)

	ySlide := int(float32(sheetH) * (1.0 - progress))
	sheetY := sheetTop + ySlide
	if ySlide > 0 {
		scOff := op.Offset(image.Pt(0, sheetTop)).Push(gtx.Ops)
		scg := gtx
		scg.Constraints = layout.Exact(image.Pt(w, ySlide))
		u.sheetScrimBtn.Layout(scg, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(w, ySlide)}
		})
		scOff.Pop()
	}

	clipStack := clip.Rect(scrimRect).Push(gtx.Ops)
	sOff := op.Offset(image.Pt(0, sheetY)).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Exact(image.Pt(w, sheetH))

	hairline := max(1, gtx.Dp(theme.BorderHairline))
	drawSheetSurface(sg.Ops, image.Rect(0, 0, w, sheetH), sg.Dp(theme.SheetTopRadius), hairline)

	// Absorb all pointer events over the sheet surface so hover/clicks never leak
	// through to underlying main-column controls.
	surfArea := clip.Rect(image.Rect(0, 0, w, sheetH)).Push(sg.Ops)
	event.Op(sg.Ops, &u.sheetSurfaceTag)
	surfArea.Pop()
	for {
		if _, ok := sg.Event(pointer.Filter{
			Target: &u.sheetSurfaceTag,
			Kinds:  pointer.Press | pointer.Release | pointer.Move | pointer.Enter | pointer.Leave | pointer.Scroll,
		}); !ok {
			break
		}
	}

	switch sheetID {
	case SheetProfiles:
		u.layoutProfilesSheet(sg, snap)
	case SheetDiagnostics:
		if u.layoutDiagnosticsSheet(sg, snap) {
			animating = true
		}
	case SheetSettings:
		u.layoutSettingsSheet(sg, snap)
	}

	sOff.Pop()
	clipStack.Pop()
	return animating
}

func (u *UI) layoutSheetHeader(gtx layout.Context, title, countBadge string) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Dp(theme.SheetHeaderHeight)
	gutter := gtx.Dp(theme.GutterDesktop)
	hairline := max(1, gtx.Dp(theme.DividerHeight))

	tm := measureStyledText(gtx, u.shaper, theme.StyleHeading, 1, title)
	tOff := op.Offset(image.Pt(gutter, (h-tm.Size.Y)/2)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Exact(tm.Size.Add(image.Pt(4, 2)))
	layoutStyledText(tg, u.shaper, theme.StyleHeading, theme.TextPrimary, text.Start, 1, title)
	tOff.Pop()

	if countBadge != "" {
		cm := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, countBadge)
		cOff := op.Offset(image.Pt(gutter+tm.Size.X+gtx.Dp(theme.Space8), (h-cm.Size.Y)/2+1)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(cm.Size.Add(image.Pt(4, 2)))
		layoutStyledText(cg, u.shaper, theme.StyleMonoSmall, theme.TextTertiary, text.Start, 1, countBadge)
		cOff.Pop()
	}

	closeLbl := u.t("common.close")
	closeM := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, closeLbl)
	closeW := closeM.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
	ghostH := gtx.Dp(theme.ButtonGhostHeight)
	clOff := op.Offset(image.Pt(w-gutter-closeW, (h-ghostH)/2)).Push(gtx.Ops)
	clg := gtx
	clg.Constraints = layout.Exact(image.Pt(closeW, ghostH))
	drawGhostButton(clg, u.shaper, &u.sheetCloseBtn, closeLbl, true, false)
	clOff.Pop()

	fillRect(gtx.Ops, image.Rect(0, h-hairline, w, h), theme.LineSubtle)
	return layout.Dimensions{Size: image.Pt(w, h)}
}

// =============================================================================
// 5.5 Profiles Sheet
// =============================================================================

func (u *UI) layoutProfilesSheet(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	totalH := gtx.Constraints.Max.Y
	hdrDims := u.layoutSheetHeader(gtx, u.t("nav.profiles"), fmt.Sprintf("%d", len(u.profiles)))

	// Handle docked import panel interactions & measure its height first so the
	// profile list above scrolls cleanly in the remaining space (§5.5).
	u.processImportPanelClicks(gtx, snap)
	panelRec := op.Record(gtx.Ops)
	pg := gtx
	pg.Constraints = layout.Constraints{Max: image.Pt(w, max(200, totalH-hdrDims.Size.Y-72))}
	panelDims := u.layoutImportPanel(pg)
	panelCall := panelRec.Stop()

	listTop := hdrDims.Size.Y
	listH := max(0, totalH-listTop-panelDims.Size.Y)

	// Render scrollable profile rows.
	lOff := op.Offset(image.Pt(0, listTop)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(w, listH))
	u.layoutProfilesList(lg, snap)
	lOff.Pop()

	// Render docked bottom Import panel.
	pOff := op.Offset(image.Pt(0, totalH-panelDims.Size.Y)).Push(gtx.Ops)
	panelCall.Add(gtx.Ops)
	pOff.Pop()
}

func (u *UI) layoutProfilesList(gtx layout.Context, snap core.Snapshot) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	gutter := gtx.Dp(theme.GutterDesktop)

	if len(u.profiles) == 0 {
		off := op.Offset(image.Pt(gutter, gtx.Dp(theme.Space24))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(w-2*gutter, h)}
		layoutStyledText(eg, u.shaper, theme.StyleCaption, theme.TextSecondary, text.Start, 1, u.t("profiles.empty"))
		off.Pop()
		return
	}

	u.profilesList.Layout(gtx, len(u.profiles), func(gtx layout.Context, i int) layout.Dimensions {
		if i >= len(u.profiles) {
			return layout.Dimensions{}
		}
		p := u.profiles[i]
		rw := &u.profileRowClicks[i]
		return u.layoutOneProfileRow(gtx, p, rw, i < len(u.profiles)-1, snap)
	})
}

func (u *UI) layoutOneProfileRow(
	gtx layout.Context,
	p ProfileSummary,
	rw *profileRowWidgets,
	drawSeparator bool,
	snap core.Snapshot,
) layout.Dimensions {
	w := gtx.Constraints.Max.X
	rowH := gtx.Dp(theme.ProfileRowHeight)
	gutter := gtx.Dp(theme.GutterDesktop)
	hairline := max(1, gtx.Dp(theme.DividerHeight))
	isActive := p.ID == u.activeProfileID
	sessionOnThis := isSessionLocked(snap.State) && snap.ProfileID == p.ID

	// Handle row actions.
	if rw.overflowBtn.Clicked(gtx) {
		u.confirmDeleteID = ""
		u.renamingID = ""
		if u.overflowOpenID == p.ID {
			u.overflowOpenID = ""
		} else {
			u.overflowOpenID = p.ID
		}
	}
	if rw.activeActBtn.Clicked(gtx) {
		u.selectActiveProfile(p.ID, snap)
		u.overflowOpenID = ""
	}
	if rw.renameActBtn.Clicked(gtx) {
		u.overflowOpenID = ""
		u.confirmDeleteID = ""
		u.renamingID = p.ID
		u.renameEditor.SetText(p.Name)
		u.renameEditor.SetCaret(len([]rune(p.Name)), len([]rune(p.Name)))
	}
	if rw.deleteActBtn.Clicked(gtx) {
		u.overflowOpenID = ""
		u.renamingID = ""
		u.confirmDeleteID = p.ID
		u.confirmUntil = gtx.Now.Add(theme.DurationInlineConfirm)
	}

	// Mode A: Inline delete confirmation (§4.3 — no modal dialogs).
	if u.confirmDeleteID == p.ID {
		if u.confirmCancelBtn.Clicked(gtx) {
			u.confirmDeleteID = ""
		}
		if !sessionOnThis && u.confirmDelBtn.Clicked(gtx) {
			u.confirmDeleteID = ""
			if err := u.backend.DeleteProfile(p.ID); err != nil {
				u.showToast(gtx.Now, u.t("toast.deleteFailed"))
			} else {
				u.RefreshProfiles()
				u.showToast(gtx.Now, u.tf("toast.deleted", u.loc.Quote(p.Name)))
			}
			return layout.Dimensions{Size: image.Pt(w, rowH)}
		}

		ghostH := gtx.Dp(theme.ButtonGhostHeight)
		btnY := (rowH - ghostH) / 2
		curRight := w - gutter

		delLbl, cancelLbl := u.t("common.delete"), u.t("common.cancel")
		if !sessionOnThis {
			dm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, delLbl)
			dw := dm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
			curRight -= dw
			dOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
			dg := gtx
			dg.Constraints = layout.Exact(image.Pt(dw, ghostH))
			drawDestructiveButton(dg, u.shaper, &u.confirmDelBtn, delLbl, true, theme.SurfaceS1)
			dOff.Pop()
			curRight -= gtx.Dp(theme.Space8)
		}

		cm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, cancelLbl)
		cw := cm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
		curRight -= cw
		cOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, ghostH))
		drawGhostButton(cg, u.shaper, &u.confirmCancelBtn, cancelLbl, true, false)
		cOff.Pop()

		prompt := u.tf("profiles.deleteAsk", u.loc.Quote(p.Name))
		promptStyle := theme.StyleBody
		promptCol := theme.TextPrimary
		if sessionOnThis {
			prompt = u.t("profiles.disconnectToDelete")
			promptStyle = theme.StyleCaption
			promptCol = theme.TextSecondary
		}
		pm := measureStyledText(gtx, u.shaper, promptStyle, 1, prompt)
		pOff := op.Offset(image.Pt(gutter, (rowH-pm.Size.Y)/2)).Push(gtx.Ops)
		pg := gtx
		pg.Constraints = layout.Constraints{Max: image.Pt(max(60, curRight-gutter-gtx.Dp(8)), rowH)}
		layoutStyledText(pg, u.shaper, promptStyle, promptCol, text.Start, 1, prompt)
		pOff.Pop()

		if drawSeparator {
			fillRect(gtx.Ops, image.Rect(gutter, rowH-hairline, w, rowH), theme.LineSubtle)
		}
		return layout.Dimensions{Size: image.Pt(w, rowH)}
	}

	// Mode B: Inline rename input (40dp input §5.5).
	if u.renamingID == p.ID {
		submitted := false
		for {
			ev, ok := u.renameEditor.Update(gtx)
			if !ok {
				break
			}
			if _, isSub := ev.(widget.SubmitEvent); isSub {
				submitted = true
			}
		}
		if u.renameCancelBtn.Clicked(gtx) {
			u.renamingID = ""
		}
		if submitted || u.renameSaveBtn.Clicked(gtx) {
			newName := strings.TrimSpace(u.renameEditor.Text())
			u.renamingID = ""
			if newName != "" && newName != p.Name {
				if _, err := u.backend.RenameProfile(p.ID, newName); err != nil {
					u.showToast(gtx.Now, u.t("toast.renameFailed"))
				} else {
					u.RefreshProfiles()
					u.showToast(gtx.Now, u.t("toast.renamed"))
				}
			}
			return layout.Dimensions{Size: image.Pt(w, rowH)}
		}

		ghostH := gtx.Dp(theme.ButtonGhostHeight)
		cancelLbl, saveLbl := u.t("common.cancel"), u.t("common.save")
		cm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, cancelLbl)
		cw := cm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
		sm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, saveLbl)
		sw := sm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)

		cX := w - gutter - cw
		sX := cX - gtx.Dp(theme.Space4) - sw
		inH := gtx.Dp(theme.InputHeight)
		inW := max(80, sX-gutter-gtx.Dp(theme.Space8))
		inY := (rowH - inH) / 2

		inBox := image.Rect(gutter, inY, gutter+inW, inY+inH)
		drawBorderedRRect(gtx.Ops, inBox, gtx.Dp(theme.RadiusMD), hairline, theme.AccentBase, theme.BgBase)
		ePad := gtx.Dp(theme.InputPadH)
		eOff := op.Offset(image.Pt(gutter+ePad, inY+gtx.Dp(10))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, inW-2*ePad), inH-gtx.Dp(16)))
		ed := material.Editor(u.mtheme, &u.renameEditor, u.t("profiles.namePlaceholder"))
		ed.Font = theme.SansRegular
		ed.TextSize = 14
		ed.Color = theme.TextPrimary
		ed.HintColor = theme.TextTertiary
		ed.Layout(eg)
		eOff.Pop()

		sOff := op.Offset(image.Pt(sX, (rowH-ghostH)/2)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(sw, ghostH))
		drawGhostButton(sg, u.shaper, &u.renameSaveBtn, saveLbl, true, false)
		sOff.Pop()

		cOff := op.Offset(image.Pt(cX, (rowH-ghostH)/2)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, ghostH))
		drawGhostButton(cg, u.shaper, &u.renameCancelBtn, cancelLbl, true, false)
		cOff.Pop()

		if drawSeparator {
			fillRect(gtx.Ops, image.Rect(gutter, rowH-hairline, w, rowH), theme.LineSubtle)
		}
		return layout.Dimensions{Size: image.Pt(w, rowH)}
	}

	// Mode C: Standard 56dp profile row with 6dp dot + title + meta + overflow `···` (§4.4).
	if rw.selectBtn.Clicked(gtx) {
		u.selectActiveProfile(p.ID, snap)
		u.overflowOpenID = ""
	}

	overflowOpen := u.overflowOpenID == p.ID
	renameLbl, setActiveLbl, deleteLbl := u.t("profiles.rename"), u.t("profiles.setActive"), u.t("common.delete")
	overSz := gtx.Dp(theme.OverflowBtnSize)
	rightReserved := overSz
	if overflowOpen {
		// Measure inline action strip: Rename | Set active | Delete
		rm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, renameLbl)
		dm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, deleteLbl)
		pad := 2 * gtx.Dp(theme.ButtonGhostPadH)
		rightReserved = (rm.Size.X + pad) + (dm.Size.X + pad) + overSz + 3*gtx.Dp(theme.Space4)
		if !isActive {
			am := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, setActiveLbl)
			rightReserved += (am.Size.X + pad) + gtx.Dp(theme.Space4)
		}
	}

	hitW := max(80, w-gutter-rightReserved-gtx.Dp(theme.Space8))
	selGtx := gtx
	selGtx.Constraints = layout.Exact(image.Pt(hitW, rowH))
	rowBg := theme.SurfaceS1
	rw.selectBtn.Layout(selGtx, func(gtx layout.Context) layout.Dimensions {
		if rw.selectBtn.Pressed() {
			rowBg = theme.SurfaceS3
			fillRect(gtx.Ops, image.Rect(0, 0, w, rowH), rowBg)
		} else if rw.selectBtn.Hovered() {
			rowBg = theme.SurfaceS2
			fillRect(gtx.Ops, image.Rect(0, 0, w, rowH), rowBg)
		}

		dotPx := gtx.Dp(theme.ProfileRowDot)
		dotKind := DotInactive
		if isActive {
			dotKind = DotOK
		}
		dOff := op.Offset(image.Pt(gutter, (rowH-dotPx)/2)).Push(gtx.Ops)
		drawStatusDot(gtx, theme.ProfileRowDot, dotKind, rowBg)
		dOff.Pop()

		txtX := gutter + dotPx + gtx.Dp(theme.Space12)
		txtMaxW := max(40, hitW-txtX)

		tOff := op.Offset(image.Pt(txtX, gtx.Dp(9))).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(txtMaxW, gtx.Dp(22))}
		layoutStyledText(tg, u.shaper, theme.StyleBody, theme.TextPrimary, text.Start, 1, p.Name)
		tOff.Pop()

		bm := p.BalanceMode
		if bm == "" {
			bm = "site"
		}
		metaStr := u.loc.N("servers", p.ServerCount) + " · " + bm
		if p.SubscriptionID != "" {
			metaStr += " · " + u.t("profiles.subscription")
		}
		mOff := op.Offset(image.Pt(txtX, gtx.Dp(31))).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(txtMaxW, gtx.Dp(18))}
		layoutStyledText(mg, u.shaper, theme.StyleMonoSmall, theme.TextTertiary, text.Start, 1, metaStr)
		mOff.Pop()

		cg := gtx
		cg.Constraints.Min = image.Pt(hitW, rowH)
		setPointerCursor(cg)
		return layout.Dimensions{Size: image.Pt(hitW, rowH)}
	})

	// Overflow `···` button + inline expanded actions on the right.
	curRight := w - gutter - overSz
	btnY := (rowH - overSz) / 2
	ovOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
	ovg := gtx
	ovg.Constraints = layout.Exact(image.Pt(overSz, overSz))
	drawOverflowIconButton(ovg, &rw.overflowBtn, true, overflowOpen)
	ovOff.Pop()

	if overflowOpen {
		pad2 := 2 * gtx.Dp(theme.ButtonGhostPadH)
		dm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, deleteLbl)
		dw := dm.Size.X + pad2
		curRight -= gtx.Dp(theme.Space4) + dw
		dOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
		dg := gtx
		dg.Constraints = layout.Exact(image.Pt(dw, overSz))
		drawDestructiveButton(dg, u.shaper, &rw.deleteActBtn, deleteLbl, true, theme.SurfaceS1)
		dOff.Pop()

		if !isActive {
			am := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, setActiveLbl)
			aw := am.Size.X + pad2
			curRight -= gtx.Dp(theme.Space4) + aw
			aOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
			ag := gtx
			ag.Constraints = layout.Exact(image.Pt(aw, overSz))
			drawGhostButton(ag, u.shaper, &rw.activeActBtn, setActiveLbl, true, false)
			aOff.Pop()
		}

		rm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, renameLbl)
		rwW := rm.Size.X + pad2
		curRight -= gtx.Dp(theme.Space4) + rwW
		rOff := op.Offset(image.Pt(curRight, btnY)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(rwW, overSz))
		drawGhostButton(rg, u.shaper, &rw.renameActBtn, renameLbl, true, false)
		rOff.Pop()
	}

	if drawSeparator {
		fillRect(gtx.Ops, image.Rect(gutter, rowH-hairline, w, rowH), theme.LineSubtle)
	}
	return layout.Dimensions{Size: image.Pt(w, rowH)}
}

func (u *UI) selectActiveProfile(id string, snap core.Snapshot) {
	if u.activeProfileID == id {
		return
	}
	u.activeProfileID = id
	u.routesPage.profileID = id
	if u.shoroh != nil {
		u.shoroh.OnProfileSelected(time.Now())
	}
	u.ensureDiagServerWidgets()
	if isSessionLocked(snap.State) && snap.ProfileID != "" && snap.ProfileID != id {
		u.reconnectNeeded = true
	} else {
		u.reconnectNeeded = false
	}
	u.persistSelection()
}

func (u *UI) processImportPanelClicks(gtx layout.Context, snap core.Snapshot) {
	if u.pasteFieldBtn.Clicked(gtx) {
		u.pasteFieldFocused = true
	}
	if u.pasteClearBtn.Clicked(gtx) {
		u.clearImportBuffer()
	}
	if u.pasteClipBtn.Clicked(gtx) {
		u.pasteFieldFocused = true
		gtx.Execute(clipboard.ReadCmd{Tag: &u.clipboardTag})
	}
	if u.openFileBtn.Clicked(gtx) {
		u.filePathOpen = !u.filePathOpen
		if !u.filePathOpen {
			u.filePathEditor.SetText("")
		}
	}
	if u.filePathCancelBtn.Clicked(gtx) {
		u.filePathOpen = false
		u.filePathEditor.SetText("")
	}

	loadFileNow := u.filePathLoadBtn.Clicked(gtx)
	if u.filePathOpen {
		for {
			ev, ok := u.filePathEditor.Update(gtx)
			if !ok {
				break
			}
			if _, sub := ev.(widget.SubmitEvent); sub {
				loadFileNow = true
			}
		}
	}
	if loadFileNow {
		p := strings.TrimSpace(u.filePathEditor.Text())
		u.filePathEditor.SetText("")
		raw, err := readFileBoundedForImport(p)
		if err != nil {
			u.clearImportBuffer()
			u.importValidation = core.ValidationResult{
				Valid:   false,
				Code:    "file_error",
				Field:   "file",
				Message: profiles.RedactError(err),
			}
		} else {
			u.filePathOpen = false
			u.LoadImportBuffer(raw, false)
			clear(raw)
		}
	}

	if u.externalAckBtn.Clicked(gtx) {
		u.importAckExternal = !u.importAckExternal
	}
	if u.memOnlyCancelBtn.Clicked(gtx) {
		u.importPromptMemOnly = false
	}
	if u.memOnlyConfirmBtn.Clicked(gtx) {
		u.commitImport(gtx, snap, true)
	}
	if u.importSubmitBtn.Clicked(gtx) && u.canSubmitImport() {
		u.commitImport(gtx, snap, false)
	}
}

func (u *UI) canSubmitImport() bool {
	if len(u.importRaw) == 0 || !u.importValidation.Valid {
		return false
	}
	if u.importNeedsExternalAck && !u.importAckExternal {
		return false
	}
	return true
}

func (u *UI) commitImport(gtx layout.Context, snap core.Snapshot, forceMemory bool) {
	if !u.canSubmitImport() {
		return
	}
	wasClip := u.importFromClip
	prof, err := u.backend.ImportProfile("", u.importRaw, u.importAckExternal, forceMemory)
	if errors.Is(err, ErrStorageUnavailablePrompt) {
		// Pause import and display explicit memory-only consent prompt (§6.4).
		u.importPromptMemOnly = true
		return
	}
	if err != nil {
		u.importValidation = core.ValidationResult{
			Valid:   false,
			Code:    "import_failed",
			Field:   "storage",
			Message: profiles.RedactError(err),
		}
		return
	}

	// Immediately zero & drop the secret byte buffer (§5.5, §6.1).
	u.clearImportBuffer()
	u.RefreshProfiles()
	u.selectActiveProfile(prof.ID, snap)

	if wasClip {
		gtx.Execute(clipboard.WriteCmd{
			Type: "application/text",
			Data: io.NopCloser(strings.NewReader("")),
		})
		u.showToast(gtx.Now, u.tf("toast.importedClip", u.loc.Quote(prof.Name)))
	} else {
		u.showToast(gtx.Now, u.tf("toast.imported", u.loc.Quote(prof.Name)))
	}
}

func (u *UI) layoutImportPanel(gtx layout.Context) layout.Dimensions {
	w := gtx.Constraints.Max.X
	pad := gtx.Dp(theme.Space24)
	innerW := w - 2*pad
	hairline := max(1, gtx.Dp(theme.DividerHeight))

	// Top divider of docked Import panel.
	fillRect(gtx.Ops, image.Rect(0, 0, w, hairline), theme.LineSubtle)
	y := hairline + pad

	// 1. `IMPORT` overline
	ovOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
	ovg := gtx
	ovg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(18))}
	ovDims := layoutStyledText(ovg, u.shaper, theme.StyleOverline, theme.TextTertiary, text.Start, 1, u.t("import.overline"))
	ovOff.Pop()
	y += ovDims.Size.Y + gtx.Dp(theme.Space8)

	// Optional file path row when `[Open file…]` is toggled.
	if u.filePathOpen {
		inH := gtx.Dp(theme.InputHeight)
		cancelLbl, loadLbl := u.t("common.cancel"), u.t("import.load")
		cm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, cancelLbl)
		cw := cm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
		lm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, loadLbl)
		lw := lm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)

		inW := max(80, innerW-lw-cw-2*gtx.Dp(theme.Space4))
		inBox := image.Rect(pad, y, pad+inW, y+inH)
		drawBorderedRRect(gtx.Ops, inBox, gtx.Dp(theme.RadiusMD), hairline, theme.LineDefault, theme.BgBase)

		ePad := gtx.Dp(theme.InputPadH)
		eOff := op.Offset(image.Pt(pad+ePad, y+gtx.Dp(10))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, inW-2*ePad), inH-gtx.Dp(16)))
		ed := material.Editor(u.mtheme, &u.filePathEditor, u.t("import.pathPlaceholder"))
		ed.Font = theme.MonoRegular
		ed.TextSize = 12
		ed.Color = theme.TextPrimary
		ed.HintColor = theme.TextTertiary
		ed.Layout(eg)
		eOff.Pop()

		ghostH := gtx.Dp(theme.ButtonGhostHeight)
		lOff := op.Offset(image.Pt(pad+inW+gtx.Dp(theme.Space4), y+(inH-ghostH)/2)).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(image.Pt(lw, ghostH))
		drawGhostButton(lg, u.shaper, &u.filePathLoadBtn, loadLbl, true, false)
		lOff.Pop()

		cOff := op.Offset(image.Pt(pad+innerW-cw, y+(inH-ghostH)/2)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, ghostH))
		drawGhostButton(cg, u.shaper, &u.filePathCancelBtn, cancelLbl, true, false)
		cOff.Pop()

		y += inH + gtx.Dp(theme.Space8)
	}

	// 2. Write-only Paste well (88dp, bg.base, NEVER echoes raw link/JSON §5.5).
	pfH := gtx.Dp(theme.PasteFieldMinH)
	pfPad := gtx.Dp(theme.PasteFieldPad)
	hasRaw := len(u.importRaw) > 0
	hasErr := !u.importValidation.Valid && (hasRaw || u.importValidation.Message != "")

	borderCol := theme.LineDefault
	if hasErr {
		borderCol = theme.StatusDanger
	} else if u.pasteFieldFocused {
		borderCol = theme.AccentBase
	}

	pfOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
	pfg := gtx
	pfg.Constraints = layout.Exact(image.Pt(innerW, pfH))
	u.pasteFieldBtn.Layout(pfg, func(gtx layout.Context) layout.Dimensions {
		drawBorderedRRect(gtx.Ops, image.Rect(0, 0, innerW, pfH), gtx.Dp(theme.RadiusMD), hairline, borderCol, theme.BgBase)
		if !hasRaw {
			ph := u.t("import.placeholder")
			tOff := op.Offset(image.Pt(pfPad, pfPad)).Push(gtx.Ops)
			tg := gtx
			tg.Constraints = layout.Constraints{Max: image.Pt(innerW-2*pfPad, pfH-2*pfPad)}
			layoutStyledText(tg, u.shaper, theme.StyleBody, theme.TextTertiary, text.Start, 3, ph)
			tOff.Pop()
		} else {
			dotKind := DotOK
			if !u.importValidation.Valid {
				dotKind = DotDanger
			}
			dotPx := gtx.Dp(theme.StatusDotRow)
			dOff := op.Offset(image.Pt(pfPad, pfPad+gtx.Dp(5))).Push(gtx.Ops)
			drawStatusDot(gtx, theme.StatusDotRow, dotKind, theme.BgBase)
			dOff.Pop()

			sOff := op.Offset(image.Pt(pfPad+dotPx+gtx.Dp(theme.Space8), pfPad)).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Constraints{Max: image.Pt(innerW-2*pfPad-dotPx-gtx.Dp(theme.Space8), gtx.Dp(24))}
			layoutStyledText(sg, u.shaper, theme.StyleMonoBody, theme.TextPrimary, text.Start, 1, u.importSummaryLabel)
			sOff.Pop()
		}
		cg := gtx
		cg.Constraints.Min = image.Pt(innerW, pfH)
		setPointerCursor(cg)
		return layout.Dimensions{Size: image.Pt(innerW, pfH)}
	})
	if hasRaw {
		clearLbl := u.t("import.clear")
		cm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, clearLbl)
		cw := cm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
		ch := gtx.Dp(theme.ButtonGhostHeight)
		clOff := op.Offset(image.Pt(innerW-gtx.Dp(6)-cw, pfH-gtx.Dp(6)-ch)).Push(gtx.Ops)
		clg := gtx
		clg.Constraints = layout.Exact(image.Pt(cw, ch))
		drawGhostButton(clg, u.shaper, &u.pasteClearBtn, clearLbl, true, false)
		clOff.Pop()
	}
	pfOff.Pop()
	y += pfH + gtx.Dp(theme.Space12)

	// 3. Inline offline validation line (20dp, §5.5).
	valH := gtx.Dp(20)
	if hasRaw || u.importValidation.Message != "" {
		vOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
		vg := gtx
		vg.Constraints = layout.Exact(image.Pt(innerW, valH))
		u.layoutImportValidationLine(vg)
		vOff.Pop()
	}
	y += valH + gtx.Dp(theme.Space12)

	// 4. Required non-loopback acknowledgement checkbox (§5.5).
	if hasRaw && u.importNeedsExternalAck {
		cbOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
		cbg := gtx
		cbg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(64))}
		ackLabel := u.tf("import.allowExternal", u.importExternalAddr)
		cbDims := drawCheckboxRow(cbg, u.shaper, &u.externalAckBtn, u.importAckExternal, ackLabel, theme.SurfaceS1)
		cbOff.Pop()
		y += cbDims.Size.Y

		if !u.importExternalHasAuth {
			wOff := op.Offset(image.Pt(pad+gtx.Dp(24), y+gtx.Dp(2))).Push(gtx.Ops)
			wg := gtx
			wg.Constraints = layout.Constraints{Max: image.Pt(innerW-gtx.Dp(24), gtx.Dp(36))}
			wDims := layoutStyledText(wg, u.shaper, theme.StyleCaption, theme.StatusWarning, text.Start, 2,
				u.t("import.noAuthWarn"))
			wOff.Pop()
			y += wDims.Size.Y + gtx.Dp(theme.Space8)
		} else {
			y += gtx.Dp(theme.Space8)
		}
	}

	// 5. Explicit memory-only storage consent prompt (§6.4).
	if u.importPromptMemOnly {
		mOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(40))}
		mDims := layoutStyledText(mg, u.shaper, theme.StyleCaption, theme.StatusWarning, text.Start, 2,
			u.t("import.memPrompt"))
		mOff.Pop()
		y += mDims.Size.Y + gtx.Dp(theme.Space8)

		btnH := gtx.Dp(theme.ButtonOutlineHeight)
		kOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
		kg := gtx
		kg.Constraints = layout.Constraints{Max: image.Pt(innerW, btnH)}
		kDims := drawOutlineButtonOnSurface(kg, u.shaper, &u.memOnlyConfirmBtn, u.t("import.keepMemory"), true, theme.SurfaceS1)
		kOff.Pop()

		cOff := op.Offset(image.Pt(pad+kDims.Size.X+gtx.Dp(theme.Space8), y+(btnH-gtx.Dp(theme.ButtonGhostHeight))/2)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(theme.ButtonGhostHeight))}
		drawGhostButton(cg, u.shaper, &u.memOnlyCancelBtn, u.t("common.cancel"), true, false)
		cOff.Pop()
		y += btnH + gtx.Dp(theme.Space12)
	}

	// 6. Action buttons row (40dp): [Paste] [Open file…] .............. [Import]
	btnRowH := gtx.Dp(theme.ButtonSmallHeight)
	bOff := op.Offset(image.Pt(pad, y)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Constraints{Max: image.Pt(innerW, btnRowH)}
	pasteDims := drawOutlineButtonOnSurface(bg, u.shaper, &u.pasteClipBtn, u.t("import.paste"), true, theme.SurfaceS1)

	ghostH := gtx.Dp(theme.ButtonGhostHeight)
	ofOff := op.Offset(image.Pt(pasteDims.Size.X+gtx.Dp(theme.Space8), (btnRowH-ghostH)/2)).Push(gtx.Ops)
	ofg := gtx
	ofg.Constraints = layout.Constraints{Max: image.Pt(innerW, ghostH)}
	drawGhostButton(ofg, u.shaper, &u.openFileBtn, u.t("import.openFile"), true, u.filePathOpen)
	ofOff.Pop()

	importLbl := u.t("import.import")
	imM := measureStyledText(gtx, u.shaper, theme.StyleLabel, 1, importLbl)
	imW := imM.Size.X + 2*gtx.Dp(theme.ButtonSmallPadH)
	imOff := op.Offset(image.Pt(innerW-imW, 0)).Push(gtx.Ops)
	img := gtx
	img.Constraints = layout.Exact(image.Pt(imW, btnRowH))
	drawSmallPrimaryButton(img, u.shaper, &u.importSubmitBtn, importLbl, u.canSubmitImport())
	imOff.Pop()
	bOff.Pop()

	y += btnRowH + pad
	return layout.Dimensions{Size: image.Pt(w, y)}
}

func (u *UI) layoutImportValidationLine(gtx layout.Context) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	dotPx := gtx.Dp(theme.StatusDotRow)

	dotKind := DotDanger
	msgCol := theme.StatusDanger
	var msg string

	if u.importValidation.Valid {
		dotKind = DotOK
		msgCol = theme.TextSecondary
		s := u.importValidation.Summary
		bm := s.BalanceMode
		if bm == "" {
			bm = "site"
		}
		ep := s.SOCKS5
		if ep == "" {
			ep = u.t("import.tunOnly")
		} else if strings.HasPrefix(ep, "127.0.0.1:") {
			ep = "SOCKS5 " + strings.TrimPrefix(ep, "127.0.0.1")
		} else {
			ep = "SOCKS5 " + ep
		}
		msg = u.tf("import.valid", u.loc.N("servers", s.ServerCount), bm, ep)
	} else {
		prob := u.loc.humanizeValidationCode(u.importValidation.Code, u.importValidation.Message)
		if u.importValidation.Field != "" {
			msg = fmt.Sprintf("%s · %s", prob, profiles.SanitizeText(u.importValidation.Field))
		} else {
			msg = prob
		}
	}

	dOff := op.Offset(image.Pt(0, (h-dotPx)/2)).Push(gtx.Ops)
	drawStatusDot(gtx, theme.StatusDotRow, dotKind, theme.SurfaceS1)
	dOff.Pop()

	tX := dotPx + gtx.Dp(theme.Space8)
	tm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, msg)
	tOff := op.Offset(image.Pt(tX, (h-tm.Size.Y)/2)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(max(40, w-tX), h+4)}
	layoutStyledText(tg, u.shaper, theme.StyleCaption, msgCol, text.Start, 1, msg)
	tOff.Pop()
}

func humanizeValidationCode(code, fallbackMsg string) string {
	return NewLocalizer(LangEN).humanizeValidationCode(code, fallbackMsg)
}

func (l Localizer) humanizeValidationCode(code, fallbackMsg string) string {
	switch code {
	case string(profiles.CodeUnknownField):
		return l.T("val.unknownField")
	case string(profiles.CodeDuplicateKey):
		return l.T("val.duplicateKey")
	case string(profiles.CodeInvalidLink):
		return l.T("val.invalidLink")
	case string(profiles.CodeInvalidJSON):
		return l.T("val.invalidJSON")
	case string(profiles.CodeListenConflict):
		return l.T("val.listenConflict")
	case string(profiles.CodeInvalidAuth):
		return l.T("val.invalidAuth")
	case string(profiles.CodeInvalidBalance):
		return l.T("val.invalidBalance")
	case string(profiles.CodeInvalidRotation):
		return l.T("val.invalidRotation")
	case string(profiles.CodeEmpty):
		return l.T("val.empty")
	case "file_error":
		return l.T("val.fileError")
	case "import_failed":
		return l.T("val.importFailed")
	default:
		clean := profiles.SanitizeText(fallbackMsg)
		if clean == "" {
			return l.T("val.invalid")
		}
		return truncateRunes(clean, 42)
	}
}

// =============================================================================
// 5.6 Diagnostics Sheet
// =============================================================================

type diagRowDisplay struct {
	index   int
	name    string
	probing bool
	dot     DotKind
	latText string
	latCol  color.NRGBA
}

func (u *UI) buildDiagServerRows(snap core.Snapshot) (profileID string, rows []diagRowDisplay) {
	prof, hasProf := u.activeProfile()
	if !hasProf && len(snap.Servers) == 0 {
		return "", nil
	}
	profileID = prof.ID
	if profileID == "" {
		profileID = snap.ProfileID
	}

	count := prof.ServerCount
	if len(snap.Servers) > count {
		count = len(snap.Servers)
	}
	u.ensureDiagServerWidgets()

	rows = make([]diagRowDisplay, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("server-%d", i+1)
		if i < len(prof.ServerNames) && prof.ServerNames[i] != "" {
			name = prof.ServerNames[i]
		}
		var snapSrv *core.ServerSnapshot
		if snap.ProfileID == profileID && i < len(snap.Servers) {
			snapSrv = &snap.Servers[i]
			if snapSrv.Name != "" {
				name = profiles.SanitizeText(snapSrv.Name)
			}
		}

		obs, hasObs := u.getProbeObs(profileID, i)
		row := diagRowDisplay{
			index:   i,
			name:    name,
			probing: obs.probing,
			dot:     DotUnknown,
			latText: "—",
			latCol:  theme.TextTertiary,
		}
		switch {
		case obs.probing:
			row.latText = "···"
			row.latCol = theme.TextTertiary
		case (snapSrv != nil && snapSrv.Cooling) || (hasObs && obs.cooling):
			row.dot = DotWarning
			row.latText = u.t("srv.cooling")
			row.latCol = theme.StatusWarning
		case hasObs && obs.known:
			if obs.reachable {
				row.dot = DotOK
				row.latText = u.loc.Latency(obs.latencyMs, true, false)
				row.latCol = theme.TextPrimary
			} else {
				row.dot = DotDanger
				row.latText = u.loc.Latency(0, false, obs.timedOut)
				row.latCol = theme.StatusDanger
			}
		case snapSrv != nil && snapSrv.State == core.ServerOK:
			row.dot = DotOK
			row.latText = u.loc.Latency(snapSrv.LatencyMs, snapSrv.LatencyMs > 0, false)
			row.latCol = theme.TextPrimary
		case snapSrv != nil && snapSrv.State == core.ServerFailed:
			row.dot = DotDanger
			row.latText = u.t("srv.failed")
			row.latCol = theme.StatusDanger
		}
		rows[i] = row
	}
	return profileID, rows
}

func (u *UI) triggerProbeServer(profileID string, serverIndex int) {
	if profileID == "" {
		return
	}
	prev, _ := u.getProbeObs(profileID, serverIndex)
	if prev.probing {
		return
	}
	prev.probing = true
	u.setProbeObs(profileID, serverIndex, prev)

	go func() {
		pctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		res, err := u.backend.ProbeServer(pctx, profileID, serverIndex)
		timedOut := errors.Is(err, context.DeadlineExceeded)
		u.setProbeObs(profileID, serverIndex, serverProbeObs{
			probing:   false,
			known:     true,
			reachable: err == nil && res.Reachable,
			timedOut:  timedOut,
			latencyMs: res.LatencyMs,
		})
		u.invalidate()
	}()
}

func (u *UI) triggerOrCancelDiagnose(profileID string, serverIndex int) {
	u.asyncMu.Lock()
	if u.diagRunning {
		cancel := u.diagCancel
		u.asyncMu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	if profileID == "" {
		u.asyncMu.Unlock()
		return
	}
	loc := u.loc
	dctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	start := time.Now()
	run := newDiagRunTracker(start)
	u.diagRunning = true
	u.diagCancel = cancel
	u.diagStep = 1
	u.diagTotal = 4
	u.diagStepName = "handshake"
	u.diagLines = nil
	u.diagRawCopy = ""
	u.diagStages = run.liveStages(start)
	u.diagOutcome = diagOutcomeRunning
	u.diagStartedAt = start
	u.diagFinishedAt = time.Time{}
	u.diagElapsedMs = 0
	u.asyncMu.Unlock()

	go func() {
		defer cancel()
		onStep := func(step, total int, label string) {
			now := time.Now()
			u.asyncMu.Lock()
			run.applyStep(step, total, label, now)
			u.diagStep = step
			u.diagTotal = total
			u.diagStepName = label
			u.diagStages = run.liveStages(now)
			u.asyncMu.Unlock()
			u.invalidate()
		}
		onLine := func(line string) {
			now := time.Now()
			u.asyncMu.Lock()
			run.applyLine(line, now)
			u.diagStages = run.liveStages(now)
			u.asyncMu.Unlock()
			u.invalidate()
		}
		var res core.DiagnoseResult
		var err error
		if sb, ok := u.backend.(interface {
			DiagnoseServerStream(context.Context, string, int, func(int, int, string), func(string)) (core.DiagnoseResult, error)
		}); ok {
			res, err = sb.DiagnoseServerStream(dctx, profileID, serverIndex, onStep, onLine)
		} else {
			res, err = u.backend.DiagnoseServer(dctx, profileID, serverIndex, onStep)
		}
		cancelled := errors.Is(err, context.Canceled)
		lines, raw := loc.formatDiagnoseLines(res, cancelled)
		end := time.Now()
		outcome, elapsed, stages := run.finish(res, err, cancelled, loc, end)
		u.asyncMu.Lock()
		u.diagRunning = false
		u.diagCancel = nil
		if cancelled {
			u.diagStepName = "cancelled"
		} else {
			u.diagStep = u.diagTotal
			u.diagStepName = "done"
		}
		u.diagLines = lines
		u.diagRawCopy = raw
		u.diagStages = stages
		u.diagOutcome = outcome
		u.diagFinishedAt = end
		u.diagElapsedMs = elapsed
		u.asyncMu.Unlock()
		u.invalidate()
	}()
}

// formatDiagnoseLines builds the clean aligned monospace report specified in §5.6
// with zero addresses, hostnames, keys, or raw links.
func formatDiagnoseLines(res core.DiagnoseResult, cancelled bool) ([]diagLine, string) {
	return NewLocalizer(LangEN).formatDiagnoseLines(res, cancelled)
}

func (l Localizer) formatDiagnoseLines(res core.DiagnoseResult, cancelled bool) ([]diagLine, string) {
	srvName := profiles.SanitizeText(res.ServerName)
	if srvName == "" {
		srvName = fmt.Sprintf("server-%d", res.ServerIndex+1)
	}
	var lines []diagLine
	// Column width follows the longest localized key so values stay aligned
	// in the mono report (fmt pads by runes, so Cyrillic aligns too).
	keyW := 10
	for _, k := range []string{"rep.server", "rep.handshake", "rep.transfer", "rep.udp", "rep.result"} {
		keyW = max(keyW, len([]rune(l.T(k))))
	}
	add := func(col color.NRGBA, k, v string) {
		lines = append(lines, diagLine{
			text:  fmt.Sprintf("%-*s %s", keyW, l.T(k), v),
			color: col,
		})
	}
	ok := l.T("rep.ok")
	okPad := func(w int) string { return fmt.Sprintf("%-*s", w, ok) }
	mbUnit := l.Unit("MB")

	add(theme.TextPrimary, "rep.server", fmt.Sprintf("%s (#%d)", srvName, res.ServerIndex+1))

	if cancelled {
		add(theme.TextSecondary, "rep.result", l.T("rep.cancelled"))
	} else if !res.Connected {
		add(theme.StatusDanger, "rep.handshake", l.T("rep.fail"))
		add(theme.StatusDanger, "rep.result", l.T("rep.failed"))
	} else {
		add(theme.TextPrimary, "rep.handshake", okPad(15)+l.Latency(res.HandshakeMs, true, false))
		if res.Cut {
			add(theme.StatusDanger, "rep.transfer", l.T("rep.cut"))
		} else if res.Throughput > 0 {
			mbps := res.Throughput * (1048576.0 / 1000000.0)
			add(theme.TextPrimary, "rep.transfer", fmt.Sprintf("%s1.0 %-6s%.1f %s/%s", okPad(5), mbUnit, mbps, mbUnit, l.T("unit.s")))
		} else {
			add(theme.TextPrimary, "rep.transfer", ok)
		}
		if res.UDPSent > 0 {
			if res.UDPAnswered > 0 {
				ratio := fmt.Sprintf("%d/%d", res.UDPAnswered, res.UDPSent)
				add(theme.TextPrimary, "rep.udp", fmt.Sprintf("%s%-9s %s",
					okPad(5), ratio, l.Latency(res.UDPRTT.Milliseconds(), res.UDPRTT > 0, false)))
			} else {
				add(theme.TextSecondary, "rep.udp", l.F("rep.answered", 0, res.UDPSent))
			}
		}
		if res.Cut {
			add(theme.StatusDanger, "rep.result", l.T("rep.failed"))
		} else {
			add(theme.TextPrimary, "rep.result", l.T("rep.pass"))
		}
	}

	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.text)
	}
	return lines, b.String()
}

func (u *UI) layoutDiagnosticsSheet(gtx layout.Context, snap core.Snapshot) (animating bool) {
	w := gtx.Constraints.Max.X
	totalH := gtx.Constraints.Max.Y
	hdrDims := u.layoutSheetHeader(gtx, u.t("nav.diagnostics"), "")

	// Diagnostics | Logs: 36dp segmented track under the header.
	for i := range u.diagTabBtns {
		if u.diagTabBtns[i].Clicked(gtx) {
			u.diagTab = i
		}
	}
	if u.diagExportBtn.Clicked(gtx) || u.logExportBtn.Clicked(gtx) {
		u.exportBundleAsync()
	}
	{
		gutter := gtx.Dp(theme.GutterDesktop)
		tY := hdrDims.Size.Y + gtx.Dp(theme.Space16)
		at(gtx, gutter, tY, layout.Exact(image.Pt(w-2*gutter, gtx.Dp(theme.SegmentedHeight))), func(gtx layout.Context) layout.Dimensions {
			return drawSegmentedTabs(gtx, u.shaper, u.diagTabBtns[:], []string{u.t("diag.tab.diag"), u.t("diag.tab.logs")}, u.diagTab, true)
		})
	}
	tabsBottom := hdrDims.Size.Y + gtx.Dp(theme.Space16) + gtx.Dp(theme.SegmentedHeight) + gtx.Dp(theme.Space8)
	if u.diagTab == diagTabLogs {
		u.layoutLogsTab(gtx, tabsBottom)
		return false
	}

	profileID, srvRows := u.buildDiagServerRows(snap)

	u.asyncMu.Lock()
	running := u.diagRunning
	step := u.diagStep
	total := u.diagTotal
	stepName := u.diagStepName
	reportLines := make([]diagLine, len(u.diagLines))
	copy(reportLines, u.diagLines)
	rawCopy := u.diagRawCopy
	u.asyncMu.Unlock()

	if u.diagRunCancelBtn.Clicked(gtx) {
		u.triggerOrCancelDiagnose(profileID, u.diagSelectedSrv)
	}
	if u.diagCopyBtn.Clicked(gtx) && rawCopy != "" {
		gtx.Execute(clipboard.WriteCmd{
			Type: "application/text",
			Data: io.NopCloser(strings.NewReader(rawCopy)),
		})
		u.showToast(gtx.Now, u.t("toast.reportCopied"))
	}

	bodyTop := tabsBottom
	bodyH := max(0, totalH-bodyTop)
	bOff := op.Offset(image.Pt(0, bodyTop)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(w, bodyH))

	u.diagScrollList.Layout(bg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
		gutter := gtx.Dp(theme.GutterDesktop)
		innerW := w - 2*gutter
		hairline := max(1, gtx.Dp(theme.DividerHeight))
		y := gtx.Dp(theme.Space16)

		// 1. SERVERS section
		sOv := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(18))}
		ovDims := layoutStyledText(sg, u.shaper, theme.StyleOverline, theme.TextTertiary, text.Start, 1, u.t("diag.servers"))
		sOv.Pop()
		y += ovDims.Size.Y + gtx.Dp(theme.Space8)

		if len(srvRows) == 0 {
			eOff := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(24))}
			ed := layoutStyledText(eg, u.shaper, theme.StyleCaption, theme.TextSecondary, text.Start, 1, u.t("diag.noProfile"))
			eOff.Pop()
			y += ed.Size.Y
		} else {
			sRowH := gtx.Dp(theme.ServerRowHeight)
			for i, r := range srvRows {
				dw := &u.diagServerClicks[i]
				if dw.selectBtn.Clicked(gtx) {
					u.diagSelectedSrv = i
				}
				if dw.probeBtn.Clicked(gtx) && !r.probing {
					u.diagSelectedSrv = i
					u.triggerProbeServer(profileID, i)
				}

				rOff := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
				rg := gtx
				rg.Constraints = layout.Exact(image.Pt(w, sRowH))
				u.layoutOneDiagServerRow(rg, r, dw, i == u.diagSelectedSrv, i < len(srvRows)-1)
				rOff.Pop()
				y += sRowH
			}
		}

		// 2. FULL DIAGNOSE section (§5.6)
		y += gtx.Dp(theme.Space24)
		fOv := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
		fg := gtx
		fg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(18))}
		fDims := layoutStyledText(fg, u.shaper, theme.StyleOverline, theme.TextTertiary, text.Start, 1, u.t("diag.full"))
		fOv.Pop()
		y += fDims.Size.Y + gtx.Dp(theme.Space8)

		capOff := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
		cDims := layoutStyledText(cg, u.shaper, theme.StyleCaption, theme.TextSecondary, text.Start, 2,
			u.t("diag.caption"))
		capOff.Pop()
		y += cDims.Size.Y + gtx.Dp(theme.Space12)

		btnLbl := u.t("diag.run")
		if running {
			btnLbl = u.t("common.cancel")
		}
		btnH := gtx.Dp(theme.ButtonOutlineHeight)
		actOff := op.Offset(image.Pt(gutter, y)).Push(gtx.Ops)
		ag := gtx
		ag.Constraints = layout.Constraints{Max: image.Pt(innerW, btnH)}
		drawOutlineButtonOnSurface(ag, u.shaper, &u.diagRunCancelBtn, btnLbl, len(srvRows) > 0 || running, theme.SurfaceS1)

		if total > 0 && (running || len(reportLines) > 0) {
			stepStr := fmt.Sprintf("%d/%d %s", step, total, u.loc.StepLabel(stepName))
			sm := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, stepStr)
			stOff := op.Offset(image.Pt(innerW-sm.Size.X, (btnH-sm.Size.Y)/2)).Push(gtx.Ops)
			stg := gtx
			stg.Constraints = layout.Exact(sm.Size.Add(image.Pt(4, 2)))
			layoutStyledText(stg, u.shaper, theme.StyleMonoSmall, theme.TextTertiary, text.Start, 1, stepStr)
			stOff.Pop()
		}
		actOff.Pop()
		y += btnH + gtx.Dp(theme.Space8)

		// 2dp determinate progress bar
		progH := max(2, gtx.Dp(theme.ProgressHeight))
		progR := gtx.Dp(theme.RadiusXS)
		trackRect := image.Rect(gutter, y, gutter+innerW, y+progH)
		fillRRect(gtx.Ops, trackRect, progR, theme.LineDefault)
		if total > 0 && step > 0 {
			fillW := (innerW * min(step, total)) / total
			if fillW > 0 {
				fillRRect(gtx.Ops, image.Rect(gutter, y, gutter+fillW, y+progH), progR, theme.AccentBase)
			}
		}
		y += progH + gtx.Dp(theme.Space12)

		// Report well (bg.base, 1dp line.default, radius 8, padding 16H/12V, max 280dp)
		padH := gtx.Dp(theme.ReportWellPadH)
		padV := gtx.Dp(theme.ReportWellPadV)
		lineH := gtx.Sp(theme.StyleMonoReport.LineHeight)
		displayLines := reportLines
		if len(displayLines) == 0 {
			placeholder := u.t("diag.placeholder")
			if running {
				placeholder = u.t("diag.running")
			}
			displayLines = []diagLine{{text: placeholder, color: theme.TextTertiary}}
		}
		contentH := len(displayLines)*max(18, lineH) + 2*padV
		wellH := min(gtx.Dp(theme.ReportWellMaxH), max(gtx.Dp(64), contentH))

		wellBox := image.Rect(gutter, y, gutter+innerW, y+wellH)
		drawBorderedRRect(gtx.Ops, wellBox, gtx.Dp(theme.RadiusMD), hairline, theme.LineDefault, theme.BgBase)

		wOff := op.Offset(image.Pt(gutter+padH, y+padV)).Push(gtx.Ops)
		wg := gtx
		wg.Constraints = layout.Exact(image.Pt(innerW-2*padH, wellH-2*padV))
		u.diagReportList.Layout(wg, len(displayLines), func(gtx layout.Context, i int) layout.Dimensions {
			dl := displayLines[i]
			return layoutStyledText(gtx, u.shaper, theme.StyleMonoReport, dl.color, text.Start, 2, dl.text)
		})
		wOff.Pop()
		y += wellH + gtx.Dp(theme.Space8)

		// Sanitized guarantee caption + Copy ghost button (§5.6)
		ghostH := gtx.Dp(theme.ButtonGhostHeight)
		copyLbl := u.t("common.copy")
		cm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, copyLbl)
		cw := cm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)

		fCap := u.t("diag.sanitized")
		fcm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, fCap)
		fcOff := op.Offset(image.Pt(gutter, y+(ghostH-fcm.Size.Y)/2)).Push(gtx.Ops)
		fcg := gtx
		fcg.Constraints = layout.Constraints{Max: image.Pt(innerW-cw-gtx.Dp(8), ghostH)}
		layoutStyledText(fcg, u.shaper, theme.StyleCaption, theme.TextTertiary, text.Start, 1, fCap)
		fcOff.Pop()

		cpOff := op.Offset(image.Pt(w-gutter-cw, y)).Push(gtx.Ops)
		cpg := gtx
		cpg.Constraints = layout.Exact(image.Pt(cw, ghostH))
		drawGhostButton(cpg, u.shaper, &u.diagCopyBtn, copyLbl, rawCopy != "", false)
		cpOff.Pop()
		y += ghostH

		// 3. DIAGNOSTIC BUNDLE: report + session state + redacted logs, 1 click.
		y += gtx.Dp(theme.Space24)
		bDims := u.textAt(gtx, gutter, y, innerW, theme.StyleOverline, theme.TextTertiary, 1, u.t("diag.bundle"))
		y += bDims.Size.Y + gtx.Dp(theme.Space8)
		bcDims := u.textAt(gtx, gutter, y, innerW, theme.StyleCaption, theme.TextSecondary, 2, u.t("diag.bundleCaption"))
		y += bcDims.Size.Y + gtx.Dp(theme.Space12)
		at(gtx, gutter, y, layout.Constraints{Max: image.Pt(innerW, btnH)}, func(gtx layout.Context) layout.Dimensions {
			return drawOutlineButtonOnSurface(gtx, u.shaper, &u.diagExportBtn, u.exportLabel(), !u.isExporting(), theme.SurfaceS1)
		})
		y += btnH + gtx.Dp(theme.Space24)
		return layout.Dimensions{Size: image.Pt(w, y)}
	})

	bOff.Pop()
	return false
}

// =============================================================================
// Logs tab: level strip + filter, redacted monospace log list, bundle export
// =============================================================================

const (
	diagTabDiagnostics = iota
	diagTabLogs
	diagTabCount
)

// logLevelFilters maps the level strip (All / Info / Warn / Error) to the
// Backend.Logs level argument.
var logLevelFilters = [...]string{"", string(logbuf.LevelInfo), string(logbuf.LevelWarn), string(logbuf.LevelError)}

func clipboardWrite(s string) clipboard.WriteCmd {
	return clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(s))}
}

func (u *UI) isExporting() bool {
	u.asyncMu.Lock()
	defer u.asyncMu.Unlock()
	return u.exportBusy
}

func (u *UI) exportLabel() string {
	if u.isExporting() {
		return u.t("log.exporting")
	}
	return u.t("log.export")
}

// exportBundleAsync asks the backend for a redacted diagnostic bundle (the
// current diagnose report + session snapshot + redacted logs). On desktop with
// DiagnosticExportBackend (LiveBackend), persistent mode opens the native OS
// Save-As dialog (U4), writes atomically with 0600 permissions, remembers the
// last successful directory, never writes a temp copy to stateDir/exports,
// treats Cancel as a silent no-op, offers "Open folder" only after success,
// and offers "Retry" on permission/disk-full errors. Memory-only mode never
// touches disk and copies the redacted bundle to the clipboard instead.
func (u *UI) exportBundleAsync() {
	u.asyncMu.Lock()
	if u.exportBusy {
		u.asyncMu.Unlock()
		return
	}
	u.exportBusy = true
	diagText := u.diagRawCopy
	u.asyncMu.Unlock()

	loc := u.loc
	parentWin := u.parentWindow
	parentHWND := u.parentHWND
	lastDir := strings.TrimSpace(u.prefs.Workspace.LastExportDir)

	go func() {
		var (
			path        string
			content     string
			err         error
			interactive bool
		)
		if db, ok := u.backend.(DiagnosticExportBackend); ok {
			interactive = true
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			opts := platform.SaveFileDialogOptions{
				Title:        loc.T("diag.saveDialogTitle"),
				DefaultName:  fmt.Sprintf("protom-diag-%s.json", time.Now().Local().Format("20060102-150405")),
				InitialDir:   lastDir,
				DefaultExt:   "json",
				Filters:      platform.DefaultDiagnosticSaveFilters(),
				ParentWindow: parentWin,
				ParentHWND:   parentHWND,
			}
			path, content, err = db.ExportDiagnosticBundleInteractive(ctx, diagText, opts)
			cancel()
		} else {
			path, content, err = u.backend.ExportDiagnosticBundle(diagText)
		}

		// User cancellation is NOT an error and creates nothing (U4).
		if errors.Is(err, platform.ErrDialogCancelled) {
			u.asyncMu.Lock()
			u.exportBusy = false
			u.asyncMu.Unlock()
			u.invalidate()
			return
		}

		var toastMsg string
		var actLabel string
		var actFn func()

		switch {
		case err != nil:
			switch {
			case errors.Is(err, platform.ErrExportPermission):
				toastMsg = loc.T("toast.exportPermErr")
			case errors.Is(err, platform.ErrExportNoSpace):
				toastMsg = loc.T("toast.exportNoSpaceErr")
			case errors.Is(err, platform.ErrFileDialogUnavailable):
				toastMsg = loc.T("toast.exportDialogUnavailable")
			default:
				toastMsg = loc.T("toast.bundleFailed")
			}
			if interactive {
				actLabel = loc.T("toast.retry")
				actFn = func() {
					u.frameMu.Lock()
					u.exportBundleAsync()
					u.frameMu.Unlock()
					u.invalidate()
				}
			}
		case path != "":
			if interactive {
				// Keep saved directory cached in memory for immediate reuse on next export.
				savedDir := filepath.Dir(path)
				u.frameMu.Lock()
				u.prefs.Workspace.LastExportDir = savedDir
				u.frameMu.Unlock()
				toastMsg = loc.F("toast.bundleSaved", filepath.Base(path))
				actLabel = loc.T("toast.openFolder")
				actFn = func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = platform.RevealDirectory(ctx, savedDir)
				}
			} else {
				toastMsg = loc.F("toast.bundleSaved", shortenPath(path, 44))
			}
		case content != "":
			toastMsg = loc.T("toast.bundleCopied")
		default:
			toastMsg = loc.T("toast.bundleFailed")
		}

		// Atomically publish clipboard payload, toast message, action, and completion
		// flag under a single lock after the file write has finished (F07/U4).
		u.asyncMu.Lock()
		if err == nil && path == "" && content != "" {
			u.pendingClipboard = content
		}
		u.pendingToast = profiles.SanitizeText(toastMsg)
		u.pendingToastAct.label = actLabel
		u.pendingToastAct.fn = actFn
		u.exportBusy = false
		u.asyncMu.Unlock()
		u.invalidate()
	}()
}

// shortenPath keeps a saved-file path readable in a one-line toast: the home
// directory becomes "~" and long paths keep only their last two elements.
func shortenPath(p string, maxRunes int) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		p = "~" + strings.TrimPrefix(p, home)
	}
	if len([]rune(p)) <= maxRunes {
		return p
	}
	dir, file := filepath.Split(p)
	parent := filepath.Base(filepath.Clean(dir))
	return "…" + string(filepath.Separator) + filepath.Join(parent, file)
}

// formatLogsForCopy renders entries as redacted text in local time, the same
// columns the viewer shows.
func formatLogsForCopy(entries []logbuf.Entry) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s %-5s %s: %s", logTimestamp(e.Time), logLevelTag(e.Level),
			logbuf.Sanitize(e.Component), logbuf.Sanitize(e.Message))
	}
	return b.String()
}

func logTimestamp(t time.Time) string {
	if t.IsZero() {
		return "--:--:--"
	}
	return t.Local().Format("15:04:05")
}

// logLevelTag returns the fixed technical level code (kept in English in both
// languages, like the report columns and the exported bundle).
func logLevelTag(l logbuf.Level) string {
	return strings.ToUpper(string(logbuf.NormalizeLevel(l)))
}

// logLevelColor: bone for info, ochre for warn, brick for error (short text
// only, per the status color rules).
func logLevelColor(l logbuf.Level) color.NRGBA {
	switch logbuf.NormalizeLevel(l) {
	case logbuf.LevelWarn:
		return theme.StatusWarning
	case logbuf.LevelError:
		return theme.StatusDanger
	default:
		return theme.TextSecondary
	}
}

func (u *UI) logFilter() (level, query string) {
	idx := u.logLevel
	if idx < 0 || idx >= len(logLevelFilters) {
		idx = 0
	}
	return logLevelFilters[idx], strings.TrimSpace(u.logQueryEd.Text())
}

func (u *UI) layoutLogsTab(gtx layout.Context, top int) {
	w := gtx.Constraints.Max.X
	totalH := gtx.Constraints.Max.Y
	gutter := gtx.Dp(theme.GutterDesktop)
	innerW := w - 2*gutter
	hairline := max(1, gtx.Dp(theme.BorderHairline))

	// Actions first (Gio reports last frame's clicks).
	for i := range u.logLevelBtns {
		if u.logLevelBtns[i].Clicked(gtx) {
			u.logLevel = i
		}
	}
	_ = editorSubmitted(gtx, &u.logQueryEd)
	level, query := u.logFilter()
	filtered := level != "" || query != ""
	entries := u.backend.Logs(level, query)
	if u.logCopyBtn.Clicked(gtx) && len(entries) > 0 {
		gtx.Execute(clipboardWrite(formatLogsForCopy(entries)))
		u.showToast(gtx.Now, u.t("toast.logsCopied"))
	}
	if u.logClearBtn.Clicked(gtx) {
		u.backend.ClearLogs()
		entries = nil
		u.showToast(gtx.Now, u.t("toast.logsCleared"))
	}

	// Row 1: compact level strip (natural width) + mono entry count.
	y := top
	segH := gtx.Dp(theme.SegmentedHeight)
	labels := []string{u.t("log.all"), u.t("log.info"), u.t("log.warn"), u.t("log.error")}
	count := u.loc.N("entries", len(entries))
	cm := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, count)
	stripW := 2 * gtx.Dp(theme.SegmentedPad)
	for _, l := range labels {
		stripW += measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, l).Size.X + gtx.Dp(theme.Space16)
	}
	stripW = min(max(stripW, innerW*55/100), innerW-cm.Size.X-gtx.Dp(theme.Space12))
	at(gtx, gutter, y, layout.Exact(image.Pt(stripW, segH)), func(gtx layout.Context) layout.Dimensions {
		return drawSegmentedTabs(gtx, u.shaper, u.logLevelBtns[:], labels, u.logLevel, true)
	})
	u.textAt(gtx, gutter+innerW-cm.Size.X, y+(segH-cm.Size.Y)/2, cm.Size.X+2, theme.StyleMonoSmall, theme.TextTertiary, 1, count)
	y += segH + gtx.Dp(theme.Space8)

	// Row 2: filter input.
	y += u.layoutInput(gtx, gutter, y, innerW, &u.logQueryEd, u.t("log.filter"), true, false)
	y += gtx.Dp(theme.Space12)

	// Footer pinned to the sheet bottom: Export bundle (outline) left,
	// Copy / Clear ghosts right.
	btnH := gtx.Dp(theme.ButtonOutlineHeight)
	ghostH := gtx.Dp(theme.ButtonGhostHeight)
	footerY := totalH - gtx.Dp(theme.Space16) - btnH
	at(gtx, gutter, footerY, layout.Constraints{Max: image.Pt(innerW, btnH)}, func(gtx layout.Context) layout.Dimensions {
		return drawOutlineButtonOnSurface(gtx, u.shaper, &u.logExportBtn, u.exportLabel(), !u.isExporting(), theme.SurfaceS1)
	})
	clearLbl, copyLbl := u.t("common.clear"), u.t("common.copy")
	clearW, copyW := u.ghostW(gtx, clearLbl), u.ghostW(gtx, copyLbl)
	gy := footerY + (btnH-ghostH)/2
	at(gtx, w-gutter-clearW, gy, layout.Exact(image.Pt(clearW, ghostH)), func(gtx layout.Context) layout.Dimensions {
		return drawGhostButton(gtx, u.shaper, &u.logClearBtn, clearLbl, len(entries) > 0 || filtered, false)
	})
	at(gtx, w-gutter-clearW-gtx.Dp(theme.Space4)-copyW, gy, layout.Exact(image.Pt(copyW, ghostH)), func(gtx layout.Context) layout.Dimensions {
		return drawGhostButton(gtx, u.shaper, &u.logCopyBtn, copyLbl, len(entries) > 0, false)
	})

	// Log well between the filter row and the footer.
	wellBottom := footerY - gtx.Dp(theme.Space12)
	wellH := wellBottom - y
	if wellH < gtx.Dp(48) {
		return
	}
	wellBox := image.Rect(gutter, y, gutter+innerW, wellBottom)
	drawBorderedRRect(gtx.Ops, wellBox, gtx.Dp(theme.RadiusMD), hairline, theme.LineDefault, theme.BgBase)
	padH := gtx.Dp(theme.Space12)
	padV := gtx.Dp(theme.Space4)
	if len(entries) == 0 {
		msg := u.t("log.empty")
		if filtered {
			msg = u.t("log.noMatch")
		}
		mm := measureStyledText(gtx, u.shaper, theme.StyleCaption, 1, msg)
		u.textAt(gtx, gutter+(innerW-mm.Size.X)/2, y+(wellH-mm.Size.Y)/2, innerW-2*padH, theme.StyleCaption, theme.TextTertiary, 1, msg)
		return
	}
	listW := innerW - 2*padH
	listH := wellH - 2*padV
	// Tail the newest entries only when they overflow the well; a short list
	// stays top-aligned instead of sinking to the bottom of an empty well.
	if overflow := u.logList.Position.Length > listH; overflow && !u.logList.ScrollToEnd {
		u.logList.ScrollToEnd = true
		u.logList.Position.BeforeEnd = false
	} else if !overflow {
		u.logList.ScrollToEnd = false
	}
	clipBox := clip.Rect(image.Rect(gutter+hairline, y+hairline, gutter+innerW-hairline, wellBottom-hairline)).Push(gtx.Ops)
	at(gtx, gutter+padH, y+padV, layout.Exact(image.Pt(listW, listH)), func(gtx layout.Context) layout.Dimensions {
		return u.logList.Layout(gtx, len(entries), func(gtx layout.Context, i int) layout.Dimensions {
			return u.layoutLogRow(gtx, listW, entries[i], i == len(entries)-1)
		})
	})
	clipBox.Pop()
}

// layoutLogRow draws one entry as two quiet lines: `15:04:05  WARN  engine`
// (mono small: tertiary time, semantic level tag, secondary component) over
// the redacted message (mono report, up to 4 lines), with a 1dp separator.
func (u *UI) layoutLogRow(gtx layout.Context, w int, e logbuf.Entry, last bool) layout.Dimensions {
	padV := gtx.Dp(6)
	gap := gtx.Dp(theme.Space8)
	y := padV
	x := 0
	td := u.textAt(gtx, x, y, w, theme.StyleMonoSmall, theme.TextTertiary, 1, logTimestamp(e.Time))
	x += td.Size.X + gap
	ld := u.textAt(gtx, x, y, max(1, w-x), theme.StyleMonoSmall, logLevelColor(e.Level), 1, fmt.Sprintf("%-5s", logLevelTag(e.Level)))
	x += ld.Size.X + gap
	if comp := logbuf.Sanitize(e.Component); comp != "" && x < w {
		u.textAt(gtx, x, y, w-x, theme.StyleMonoSmall, theme.TextSecondary, 1, comp)
	}
	y += max(td.Size.Y, gtx.Sp(theme.StyleMonoSmall.LineHeight)) + gtx.Dp(theme.Space2)
	md := u.textAt(gtx, 0, y, w, theme.StyleMonoReport, theme.TextPrimary, 4, logbuf.Sanitize(e.Message))
	y += md.Size.Y + padV
	if !last {
		hairline := max(1, gtx.Dp(theme.DividerHeight))
		fillRect(gtx.Ops, image.Rect(0, y-hairline, w, y), theme.LineSubtle)
	}
	return layout.Dimensions{Size: image.Pt(w, y)}
}

func (u *UI) layoutOneDiagServerRow(
	gtx layout.Context,
	r diagRowDisplay,
	dw *diagServerWidgets,
	selected bool,
	drawSeparator bool,
) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	gutter := gtx.Dp(theme.GutterDesktop)
	hairline := max(1, gtx.Dp(theme.DividerHeight))
	ghostH := gtx.Dp(theme.ButtonGhostHeight)

	probeLbl := u.t("diag.probe")
	pm := measureStyledText(gtx, u.shaper, theme.StyleLabelSmall, 1, probeLbl)
	probeW := pm.Size.X + 2*gtx.Dp(theme.ButtonGhostPadH)
	hitW := max(80, w-gutter-probeW-gtx.Dp(theme.Space8))

	sg := gtx
	sg.Constraints = layout.Exact(image.Pt(hitW, h))
	rowBg := theme.SurfaceS1
	dw.selectBtn.Layout(sg, func(gtx layout.Context) layout.Dimensions {
		if dw.selectBtn.Pressed() {
			rowBg = theme.SurfaceS3
			fillRect(gtx.Ops, image.Rect(0, 0, w, h), rowBg)
		} else if dw.selectBtn.Hovered() {
			rowBg = theme.SurfaceS2
			fillRect(gtx.Ops, image.Rect(0, 0, w, h), rowBg)
		}

		// Selected target shows a 2x24dp cream bar on the row's left edge (§4.4, §5.6).
		if selected {
			barW := max(2, gtx.Dp(theme.ActiveBarWidth))
			barH := gtx.Dp(theme.ServerActiveBarH)
			barY := (h - barH) / 2
			fillRect(gtx.Ops, image.Rect(0, barY, barW, barY+barH), theme.AccentBase)
		}

		dotPx := gtx.Dp(theme.ServerRowDot)
		dOff := op.Offset(image.Pt(gutter, (h-dotPx)/2)).Push(gtx.Ops)
		drawStatusDot(gtx, theme.ServerRowDot, r.dot, rowBg)
		dOff.Pop()

		// Right-aligned latency just left of Probe button.
		latM := measureStyledText(gtx, u.shaper, theme.StyleMonoBody, 1, r.latText)
		latX := w - gutter - probeW - gtx.Dp(theme.Space12) - latM.Size.X
		lOff := op.Offset(image.Pt(latX, (h-latM.Size.Y)/2)).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(latM.Size.Add(image.Pt(4, 2)))
		layoutStyledText(lg, u.shaper, theme.StyleMonoBody, r.latCol, text.Start, 1, r.latText)
		lOff.Pop()

		// Server name (`body`) + `#1` index (`monoSmall`) — never host/port/key!
		idxStr := fmt.Sprintf("#%d", r.index+1)
		im := measureStyledText(gtx, u.shaper, theme.StyleMonoSmall, 1, idxStr)
		nameX := gutter + dotPx + gtx.Dp(theme.Space12)
		maxNameW := max(40, latX-nameX-im.Size.X-gtx.Dp(theme.Space16))

		nm := measureStyledText(gtx, u.shaper, theme.StyleBody, 1, r.name)
		nY := (h - nm.Size.Y) / 2
		nOff := op.Offset(image.Pt(nameX, nY)).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Constraints{Max: image.Pt(maxNameW, h)}
		nDims := layoutStyledText(ng, u.shaper, theme.StyleBody, theme.TextPrimary, text.Start, 1, r.name)
		nOff.Pop()

		iOff := op.Offset(image.Pt(nameX+nDims.Size.X+gtx.Dp(theme.Space8), (h-im.Size.Y)/2+1)).Push(gtx.Ops)
		ig := gtx
		ig.Constraints = layout.Exact(im.Size.Add(image.Pt(4, 2)))
		layoutStyledText(ig, u.shaper, theme.StyleMonoSmall, theme.TextTertiary, text.Start, 1, idxStr)
		iOff.Pop()

		cg := gtx
		cg.Constraints.Min = image.Pt(hitW, h)
		setPointerCursor(cg)
		return layout.Dimensions{Size: image.Pt(hitW, h)}
	})

	pOff := op.Offset(image.Pt(w-gutter-probeW, (h-ghostH)/2)).Push(gtx.Ops)
	pg := gtx
	pg.Constraints = layout.Exact(image.Pt(probeW, ghostH))
	drawGhostButton(pg, u.shaper, &dw.probeBtn, probeLbl, !r.probing, false)
	pOff.Pop()

	if drawSeparator {
		fillRect(gtx.Ops, image.Rect(gutter, h-hairline, w, h), theme.LineSubtle)
	}
}
