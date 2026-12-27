package gui

import (
	"context"
	"fmt"
	"image"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

type diagPageState struct {
	serverBtn      widget.Clickable
	probeBtn       widget.Clickable
	diagnoseBtn    widget.Clickable
	cancelBtn      widget.Clickable
	exportBtn      widget.Clickable
	copyBtn        widget.Clickable
	openLogsBtn    widget.Clickable
	lastProbeSrv   string
	lastProbeOK    bool
	lastProbeKnown bool
	lastProbeMs    int64
	lastProbeErr   string
	reportList     widget.List
	pageScroll     widget.List
}

func (u *UI) initDiagPageState() {
	u.diagPage.reportList.Axis = layout.Vertical
	u.diagPage.pageScroll.Axis = layout.Vertical
}

// layoutDiagnosticsPage renders D4 Diagnostics matching
// design-handoff/layout/diagnostics.png: server selector, Probe reachability,
// Full diagnostics with yellow traffic warning, progress + Cancel, latest check
// report, Export redacted bundle, and "Open Logs on Overview" link.
func (u *UI) layoutDiagnosticsPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) (animating bool) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(200, w-2*padH)
	d := &u.diagPage
	y := gtx.Dp(48)

	prof, hasProf := u.activeProfile()
	srvNames := u.currentProfileServerNames(snap)
	if u.diagSelectedSrv >= len(srvNames) {
		u.diagSelectedSrv = 0
	}
	selectedSrvName := "—"
	if len(srvNames) > 0 {
		selectedSrvName = srvNames[u.diagSelectedSrv]
	}

	// Copy async diagnose state.
	u.asyncMu.Lock()
	running := u.diagRunning
	step, total, stepName := u.diagStep, u.diagTotal, u.diagStepName
	stages := append([]diagStageEntry(nil), u.diagStages...)
	outcome := u.diagOutcome
	startedAt := u.diagStartedAt
	elapsedMs := u.diagElapsedMs
	rawCopy := u.diagRawCopy
	u.asyncMu.Unlock()

	// Process button clicks.
	if d.serverBtn.Clicked(gtx) && len(srvNames) > 0 {
		u.toggleDropdown("diag-server", gtx.Now)
	}
	if d.probeBtn.Clicked(gtx) && hasProf && len(srvNames) > 0 && !running {
		u.triggerMascotScreenWipe(gtx.Now)
		pid := prof.ID
		idx := u.diagSelectedSrv
		sName := selectedSrvName
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			res, err := u.backend.ProbeServer(ctx, pid, idx)
			cancel()
			u.frameMu.Lock()
			u.diagPage.lastProbeSrv = sName
			u.diagPage.lastProbeKnown = true
			if err != nil {
				u.diagPage.lastProbeOK = false
				u.diagPage.lastProbeErr = profiles.RedactError(err)
			} else {
				u.diagPage.lastProbeOK = res.Reachable
				u.diagPage.lastProbeMs = res.LatencyMs
				u.diagPage.lastProbeErr = profiles.SanitizeText(res.Error)
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if d.diagnoseBtn.Clicked(gtx) && hasProf && len(srvNames) > 0 && !running {
		u.triggerMascotScreenWipe(gtx.Now)
		u.triggerOrCancelDiagnose(prof.ID, u.diagSelectedSrv)
	}
	if d.cancelBtn.Clicked(gtx) && running {
		u.triggerOrCancelDiagnose(prof.ID, u.diagSelectedSrv)
	}
	if d.exportBtn.Clicked(gtx) {
		u.exportBundleAsync()
	}
	if d.copyBtn.Clicked(gtx) && rawCopy != "" {
		gtx.Execute(clipboardWrite(rawCopy))
		u.showToast(gtx.Now, u.t("toast.copied"))
	}
	if d.openLogsBtn.Clicked(gtx) {
		u.dock.FocusPanel(PanelLogs)
		u.overview.logsToolbarOpen = true
		u.navigateLocked(PageOverview)
		return false
	}

	// Header: Title + subtitle ("Home / Single-server on-demand check").
	to := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePageTitle, u.pal.Text, text.Start, 1, u.t("nav.diagnostics"))
	to.Pop()

	sub := u.t("diag.subtitleNoProfile")
	if hasProf {
		sub = prof.Name + " / " + u.t("diag.subtitleProfile")
	}
	so := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(22))}
	layoutStyledText(sg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, sub)
	so.Pop()
	y += gtx.Dp(82)

	// Server selector label + Controls row (matching diagnostics.png).
	lo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("diag.serverLabel"))
	lo.Pop()
	y += gtx.Dp(24)

	ctrlH := gtx.Dp(ButtonH)
	selW := min(gtx.Dp(270), innerW)
	probeLbl := u.t("servers.probeAll")
	fullLbl := u.t("diag.fullCheck")
	if running {
		fullLbl = u.t("common.cancel")
	}
	probeW := measureSecondaryButtonWidth(gtx, u.shaper, "diagnostics", probeLbl)
	fullIcon := ""
	fullW := max(gtx.Dp(182), measurePrimaryButtonWidth(gtx, u.shaper, fullIcon, fullLbl))
	if running {
		fullW = max(gtx.Dp(140), measureSecondaryButtonWidth(gtx, u.shaper, "close", fullLbl))
	}

	stacked := innerW < selW+probeW+fullW+gtx.Dp(28)
	var srvDropAnchor image.Rectangle
	if stacked {
		srvDropAnchor = image.Rect(padH, y, padH+innerW, y+ctrlH)
		s1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		g1 := gtx
		g1.Constraints = layout.Exact(image.Pt(innerW, ctrlH))
		drawSelectDropdown(g1, u.shaper, u.pal, &d.serverBtn, selectedSrvName, len(srvNames) > 0)
		s1.Pop()
		y += ctrlH + gtx.Dp(10)

		if probeW+gtx.Dp(10)+fullW <= innerW {
			bw := (innerW - gtx.Dp(10)) / 2
			s2 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			g2 := gtx
			g2.Constraints = layout.Exact(image.Pt(bw, ctrlH))
			drawSecondaryGradButton(g2, u.shaper, u.pal, &d.probeBtn, "diagnostics", probeLbl, hasProf && len(srvNames) > 0 && !running, false)
			s2.Pop()

			s3 := op.Offset(image.Pt(padH+bw+gtx.Dp(10), y)).Push(gtx.Ops)
			g3 := gtx
			g3.Constraints = layout.Exact(image.Pt(innerW-bw-gtx.Dp(10), ctrlH))
			if running {
				drawSecondaryGradButton(g3, u.shaper, u.pal, &d.cancelBtn, "close", fullLbl, true, true)
			} else {
				drawCreamPrimaryButton(g3, u.shaper, u.pal, &d.diagnoseBtn, "", fullLbl, hasProf && len(srvNames) > 0, u.pal.Bg)
			}
			s3.Pop()
			y += ctrlH + gtx.Dp(14)
		} else {
			// Narrow width (e.g. 440px RU): full-width rows so neither label ever clips (U5).
			s2 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			g2 := gtx
			g2.Constraints = layout.Exact(image.Pt(innerW, ctrlH))
			drawSecondaryGradButton(g2, u.shaper, u.pal, &d.probeBtn, "diagnostics", probeLbl, hasProf && len(srvNames) > 0 && !running, false)
			s2.Pop()
			y += ctrlH + gtx.Dp(8)

			s3 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
			g3 := gtx
			g3.Constraints = layout.Exact(image.Pt(innerW, ctrlH))
			if running {
				drawSecondaryGradButton(g3, u.shaper, u.pal, &d.cancelBtn, "close", fullLbl, true, true)
			} else {
				drawCreamPrimaryButton(g3, u.shaper, u.pal, &d.diagnoseBtn, "", fullLbl, hasProf && len(srvNames) > 0, u.pal.Bg)
			}
			s3.Pop()
			y += ctrlH + gtx.Dp(12)
		}
	} else {
		srvDropAnchor = image.Rect(padH, y, padH+selW, y+ctrlH)
		s1 := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
		g1 := gtx
		g1.Constraints = layout.Exact(image.Pt(selW, ctrlH))
		drawSelectDropdown(g1, u.shaper, u.pal, &d.serverBtn, selectedSrvName, len(srvNames) > 0)
		s1.Pop()

		s2 := op.Offset(image.Pt(padH+selW+gtx.Dp(14), y)).Push(gtx.Ops)
		g2 := gtx
		g2.Constraints = layout.Exact(image.Pt(probeW, ctrlH))
		drawSecondaryGradButton(g2, u.shaper, u.pal, &d.probeBtn, "diagnostics", probeLbl, hasProf && len(srvNames) > 0 && !running, false)
		s2.Pop()

		s3 := op.Offset(image.Pt(padH+selW+probeW+gtx.Dp(28), y)).Push(gtx.Ops)
		g3 := gtx
		g3.Constraints = layout.Exact(image.Pt(fullW, ctrlH))
		if running {
			drawSecondaryGradButton(g3, u.shaper, u.pal, &d.cancelBtn, "close", fullLbl, true, true)
		} else {
			drawCreamPrimaryButton(g3, u.shaper, u.pal, &d.diagnoseBtn, "", fullLbl, hasProf && len(srvNames) > 0, u.pal.Bg)
		}
		s3.Pop()
		y += ctrlH + gtx.Dp(14)
	}
	if u.openDropdownID == "diag-server" && len(srvNames) > 0 {
		items := make([]pmDropdownItem, 0, len(srvNames))
		for i, name := range srvNames {
			idx := i
			items = append(items, pmDropdownItem{
				Label:    name,
				Selected: idx == u.diagSelectedSrv,
				OnSelect: func() {
					u.diagSelectedSrv = idx
				},
			})
		}
		u.registerDropdownOverlay("diag-server", srvDropAnchor, false, srvDropAnchor.Dx(), items)
	}

	// Yellow traffic warning matching diagnostics.png ("Полная проверка передаёт тестовые данные и расходует трафик.").
	wo := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	wg := gtx
	wg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(36))}
	layoutStyledText(wg, u.shaper, pmStyleCaption, u.pal.Warn, text.Start, 2, u.t("diag.trafficWarning"))
	wo.Pop()
	y += gtx.Dp(34)

	// Main "Latest check" card matching diagnostics.png.
	cardH := max(gtx.Dp(220), min(gtx.Dp(380), h-y-gtx.Dp(ContentInset)))
	cardR := image.Rect(padH, y, padH+innerW, y+cardH)
	drawPanelCard(gtx, u.pal, cardR)
	cPad := gtx.Dp(PanelInset)
	cw := max(120, innerW-2*cPad)
	cy := y + gtx.Dp(22)

	cto := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("diag.latestCheck"))
	cto.Pop()
	cy += gtx.Dp(38)

	if running || len(stages) > 0 {
		// Overall factual state + elapsed time.
		now := gtx.Now
		if now.IsZero() {
			now = time.Now()
		}
		if running {
			animating = true
		}
		curKey := "connect"
		for _, st := range stages {
			if st.Status == diagStageRunning {
				curKey = st.Key
				break
			}
		}
		showMs := elapsedMs
		if running {
			showMs = now.Sub(startedAt).Milliseconds()
			if showMs < 0 {
				showMs = 0
			}
		}
		durTxt := formatDiagElapsed(u.loc, showMs)
		var overallTxt string
		overallCol := u.pal.Info
		switch {
		case running:
			overallTxt = u.tf("diag.overallRunning", diagStageLabel(u.loc, curKey), durTxt)
			overallCol = u.pal.Accent
		case outcome == diagOutcomeCancelled:
			overallTxt = u.tf("diag.overallCancelled", durTxt)
			overallCol = u.pal.Warn
		case outcome == diagOutcomeFailed:
			overallTxt = u.tf("diag.overallFailed", durTxt)
			overallCol = u.pal.Error
		default:
			overallTxt = u.tf("diag.overallOk", durTxt)
			overallCol = u.pal.Info
		}
		ovH := max(gtx.Dp(18), measureWrappedTextHeight(gtx, u.shaper, pmStyleSection, cw, overallTxt))
		ov := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		ovg := gtx
		ovg.Constraints = layout.Constraints{Max: image.Pt(cw, ovH)}
		layoutStyledText(ovg, u.shaper, pmStyleSection, overallCol, text.Start, 0, overallTxt)
		ov.Pop()
		cy += ovH + gtx.Dp(6)

		if running {
			// Subtle progress track based on the active stage.
			fillRRect(gtx.Ops, image.Rect(padH+cPad, cy, padH+cPad+cw, cy+gtx.Dp(4)), gtx.Dp(2), u.pal.Line)
			stepIdx := 1
			switch curKey {
			case "transfer":
				stepIdx = 2
			case "udp":
				stepIdx = 3
			case "result":
				stepIdx = 4
			}
			if step > stepIdx {
				stepIdx = step
			}
			if total < 1 {
				total = 4
			}
			fillW := cw * min(max(1, stepIdx), total) / total
			fillRRect(gtx.Ops, image.Rect(padH+cPad, cy, padH+cPad+fillW, cy+gtx.Dp(4)), gtx.Dp(2), u.pal.Accent)
			cy += gtx.Dp(14)
		}

		// Reserve enough space for the wrapped action row below the journal.
		footerReserve := gtx.Dp(62)
		expW0 := min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "import", u.t("diag.exportReport")))
		logsW0 := min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "", u.t("diag.openOverviewLogs")))
		needFooterW := expW0 + logsW0 + gtx.Dp(10)
		if rawCopy != "" {
			needFooterW += min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "copy", u.t("common.copy"))) + gtx.Dp(10)
		}
		if needFooterW > cw {
			footerReserve = gtx.Dp(108)
		}
		listH := max(gtx.Dp(48), cardR.Max.Y-cy-footerReserve)
		lo := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(image.Pt(cw, listH))
		d.reportList.Layout(lg, 1, func(gtx layout.Context, _ int) layout.Dimensions {
			gtx.Constraints = layout.Constraints{Min: image.Pt(cw, 0), Max: image.Pt(cw, 1<<20)}
			yy := 0
			for i, st := range stages {
				statusCol := u.pal.Muted
				switch st.Status {
				case diagStageOK:
					statusCol = u.pal.Info
				case diagStageRunning:
					statusCol = u.pal.Accent
				case diagStageFailed:
					statusCol = u.pal.Error
				case diagStageCancelled:
					statusCol = u.pal.Warn
				}
				name := diagStageLabel(u.loc, st.Key)
				stLbl := formatDiagStageStatus(u.loc, st.Status)
				durLbl := "—"
				if st.Status != diagStagePending {
					durLbl = formatDiagElapsed(u.loc, st.DurationMs)
				}
				nameW := measureStyledText(gtx, u.shaper, pmStyleTableBold, 1, name).Size.X
				stW := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, stLbl).Size.X
				durW := measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, durLbl).Size.X
				detailH := 0
				if st.Detail != "" {
					detailH = measureWrappedTextHeight(gtx, u.shaper, pmStyleSmall, max(60, cw-gtx.Dp(24)), st.Detail)
				}
				rowH := gtx.Dp(14) + gtx.Dp(20) + detailH
				if detailH > 0 {
					rowH += gtx.Dp(4)
				}
				rowH = max(rowH, gtx.Dp(42))
				box := image.Rect(0, yy, cw, yy+rowH)
				drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), max(1, gtx.Dp(1)), u.pal.Line, u.pal.Deep)
				// Left state accent bar.
				barX := 0
				fillRRect(gtx.Ops, image.Rect(barX, yy+gtx.Dp(6), barX+gtx.Dp(3), yy+rowH-gtx.Dp(6)), gtx.Dp(2), statusCol)
				// Right-aligned duration then status.
				rx := cw - gtx.Dp(12)
				do := op.Offset(image.Pt(rx-durW, yy+gtx.Dp(8))).Push(gtx.Ops)
				dg := gtx
				dg.Constraints = layout.Constraints{Max: image.Pt(cw, gtx.Dp(18))}
				layoutStyledText(dg, u.shaper, pmStyleMonoSmall, u.pal.Muted, text.Start, 1, durLbl)
				do.Pop()
				rx -= durW + gtx.Dp(10)
				so := op.Offset(image.Pt(rx-stW, yy+gtx.Dp(8))).Push(gtx.Ops)
				sg := gtx
				sg.Constraints = layout.Constraints{Max: image.Pt(cw, gtx.Dp(18))}
				layoutStyledText(sg, u.shaper, pmStyleSmall, statusCol, text.Start, 1, stLbl)
				so.Pop()
				// Stage name on the left, clipped only if the row is extremely narrow.
				nameAvail := max(40, rx-stW-gtx.Dp(14)-nameW)
				if nameAvail < 40 {
					nameAvail = max(40, rx-stW-gtx.Dp(14))
				}
				no := op.Offset(image.Pt(gtx.Dp(12), yy+gtx.Dp(7))).Push(gtx.Ops)
				ng := gtx
				ng.Constraints = layout.Constraints{Max: image.Pt(max(40, min(nameW+gtx.Dp(8), max(40, rx-stW-gtx.Dp(16)))), gtx.Dp(20))}
				layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, name)
				no.Pop()
				if detailH > 0 {
					detailCol := u.pal.Muted
					switch st.Status {
					case diagStageFailed:
						detailCol = u.pal.Error
					case diagStageCancelled:
						detailCol = u.pal.Warn
					case diagStageOK:
						detailCol = u.pal.Text
					}
					to := op.Offset(image.Pt(gtx.Dp(12), yy+gtx.Dp(30))).Push(gtx.Ops)
					tg := gtx
					tg.Constraints = layout.Constraints{Max: image.Pt(max(60, cw-gtx.Dp(24)), detailH)}
					layoutStyledText(tg, u.shaper, pmStyleSmall, detailCol, text.Start, 0, st.Detail)
					to.Pop()
				}
				yy += rowH + gtx.Dp(6)
				_ = i
			}
			return layout.Dimensions{Size: image.Pt(cw, max(gtx.Dp(1), yy))}
		})
		lo.Pop()
		_ = stepName
	} else if d.lastProbeKnown {
		no := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, d.lastProbeSrv)
		no.Pop()
		cy += gtx.Dp(28)

		resLine := fmt.Sprintf("%s · %s", u.t("diag.reachable"), u.loc.Latency(d.lastProbeMs, true, false))
		resCol := u.pal.Text
		if !d.lastProbeOK {
			resLine = u.t("diag.unreachable")
			if d.lastProbeErr != "" {
				resLine += " · " + d.lastProbeErr
			}
			resCol = u.pal.Error
		}
		ro := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Constraints{Max: image.Pt(cw, gtx.Dp(26))}
		layoutStyledText(rg, u.shaper, pmStyleMono, resCol, text.Start, 1, resLine)
		ro.Pop()
		cy += gtx.Dp(30)

		ho := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		hg := gtx
		hg.Constraints = layout.Constraints{Max: image.Pt(cw, gtx.Dp(24))}
		layoutStyledText(hg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("diag.probeOnlyNote"))
		ho.Pop()
	} else {
		eo := op.Offset(image.Pt(padH+cPad, cy)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(cw, gtx.Dp(48))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, u.t("diag.emptyReport"))
		eo.Pop()
	}

	// Bottom row inside card: "Export report" + optional "Copy" + "Open Logs on Overview" link.
	// Wrap onto 2 rows cleanly when narrow so no action ever disappears (U5).
	bh := gtx.Dp(38)
	expLbl := u.t("diag.exportReport")
	if u.isExporting() {
		expLbl = u.t("log.exporting")
	}
	expW := min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "import", expLbl))
	cpLbl := u.t("common.copy")
	cpW := min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "copy", cpLbl))
	logsLbl := u.t("diag.openOverviewLogs")
	logsW := min(cw, measureSecondaryButtonWidth(gtx, u.shaper, "", logsLbl))

	totalBottomW := expW + gtx.Dp(10) + logsW
	if rawCopy != "" {
		totalBottomW += cpW + gtx.Dp(10)
	}
	wrapBottom := totalBottomW > cw
	by := cardR.Max.Y - gtx.Dp(54)
	if wrapBottom {
		by = cardR.Max.Y - gtx.Dp(98)
	}

	exo := op.Offset(image.Pt(padH+cPad, by)).Push(gtx.Ops)
	exg := gtx
	exg.Constraints = layout.Exact(image.Pt(expW, bh))
	drawSecondaryGradButton(exg, u.shaper, u.pal, &d.exportBtn, "import", expLbl, !u.isExporting(), false)
	exo.Pop()

	bx := padH + cPad + expW + gtx.Dp(10)
	curRowY := by
	if rawCopy != "" {
		if bx+cpW > cardR.Max.X-cPad {
			curRowY += bh + gtx.Dp(8)
			bx = padH + cPad
		}
		co := op.Offset(image.Pt(bx, curRowY)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cpW, bh))
		drawSecondaryGradButton(cg, u.shaper, u.pal, &d.copyBtn, "copy", cpLbl, true, false)
		co.Pop()
		bx += cpW + gtx.Dp(10)
	}

	if bx+logsW > cardR.Max.X-cPad {
		curRowY += bh + gtx.Dp(8)
		bx = padH + cPad
	}
	lgo := op.Offset(image.Pt(bx, curRowY)).Push(gtx.Ops)
	lgg := gtx
	lgg.Constraints = layout.Exact(image.Pt(logsW, bh))
	drawSecondaryGradButton(lgg, u.shaper, u.pal, &d.openLogsBtn, "", logsLbl, true, false)
	lgo.Pop()

	return animating
}
