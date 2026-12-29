package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// processSplitTunnelActions drains split-tunnel controls (shared globally by
// all profiles) and persists changes immediately, surfacing validation errors.
func (u *UI) processSplitTunnelActions(gtx layout.Context) {
	r := &u.routesPage
	st := u.prefs.SplitTunnel
	modes := [3]string{"disabled", "exclude", "include"}
	for i := 0; i < 3; i++ {
		if r.bypassModeBtns[i].Clicked(gtx) {
			next := st.Clone()
			next.Mode = modes[i]
			if u.saveBypassSplitTunnel(gtx.Now, next) {
				st = u.prefs.SplitTunnel
			}
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	addDom := r.bypassDomAdd.Clicked(gtx)
	for {
		ev, ok := r.bypassDomEd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			addDom = true
		}
	}
	if addDom {
		if raw := strings.TrimSpace(r.bypassDomEd.Text()); raw != "" {
			if d, ok := normalizeDomainEntry(raw); !ok {
				r.bypassErr = u.t("set.invalidDomain")
			} else if splitDomainExists(st.Domains, d) {
				r.bypassErr = u.t("set.duplicate")
			} else {
				next := st.Clone()
				next.Domains = append(next.Domains, d)
				if u.saveBypassSplitTunnel(gtx.Now, next) {
					r.bypassDomEd.SetText("")
					st = u.prefs.SplitTunnel
				}
			}
		}
	}
	addCIDR := r.bypassCIDRAdd.Clicked(gtx)
	for {
		ev, ok := r.bypassCIDREd.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			addCIDR = true
		}
	}
	if addCIDR {
		if raw := strings.TrimSpace(r.bypassCIDREd.Text()); raw != "" {
			if c, ok := normalizeCIDREntry(raw); !ok {
				r.bypassErr = u.t("set.invalidCIDR")
			} else if splitCIDRExists(st.CIDRs, c) {
				r.bypassErr = u.t("set.duplicate")
			} else {
				next := st.Clone()
				next.CIDRs = append(next.CIDRs, c)
				if u.saveBypassSplitTunnel(gtx.Now, next) {
					r.bypassCIDREd.SetText("")
					st = u.prefs.SplitTunnel
				}
			}
		}
	}
}

func (u *UI) drawPanelCardMacro(gtx layout.Context, x, y, width int, draw func(layout.Context) layout.Dimensions) int {
	rec := op.Record(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, 1<<20)}
	dims := draw(cg)
	call := rec.Stop()
	h := max(1, dims.Size.Y)
	drawPanelCard(gtx, u.pal, image.Rect(x, y, x+width, y+h))
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
	return h
}

func (u *UI) drawRowCardMacro(gtx layout.Context, x, y, width, radius, hairline int, border, fill color.NRGBA, draw func(layout.Context) layout.Dimensions) int {
	rec := op.Record(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, 1<<20)}
	dims := draw(cg)
	call := rec.Stop()
	h := max(1, dims.Size.Y)
	drawBorderedRRect(gtx.Ops, image.Rect(x, y, x+width, y+h), radius, hairline, border, fill)
	off := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	off.Pop()
	return h
}

func recordBlock(gtx layout.Context, width int, draw func(layout.Context) layout.Dimensions) (op.CallOp, layout.Dimensions) {
	rec := op.Record(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Constraints{Min: image.Pt(width, 0), Max: image.Pt(width, 1<<20)}
	dims := draw(cg)
	return rec.Stop(), dims
}

func (u *UI) layoutSplitInputBlock(
	gtx layout.Context,
	width int,
	label string,
	ed *widget.Editor,
	hint string,
	addBtn *widget.Clickable,
	items []string,
	delBtns *[]widget.Clickable,
	onDelete func(int),
) layout.Dimensions {
	hairline := max(1, gtx.Dp(1))
	y := 0
	lo := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, label)
	lo.Pop()
	y += gtx.Dp(20)

	addLbl := u.t("common.add")
	aw := max(gtx.Dp(70), measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, addLbl).Size.X+gtx.Dp(24))
	if aw > width/2 {
		aw = max(gtx.Dp(56), width/2)
	}
	inH := gtx.Dp(36)
	edW := max(60, width-aw-gtx.Dp(8))
	drawBorderedRRect(gtx.Ops, image.Rect(0, y, edW, y+inH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(gtx.Dp(10), y+gtx.Dp(8))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(24, edW-gtx.Dp(20)), inH-gtx.Dp(12)))
	med := theme.StyledEditor(u.mtheme, u.pal, ed, hint)
	med.Font = theme.MonoRegular
	med.TextSize = 12
	med.Color = u.pal.Text
	med.HintColor = u.pal.Axis
	med.Layout(eg)
	eo.Pop()

	ao := op.Offset(image.Pt(edW+gtx.Dp(8), y)).Push(gtx.Ops)
	ag := gtx
	ag.Constraints = layout.Exact(image.Pt(aw, inH))
	drawSecondaryGradButton(ag, u.shaper, u.pal, addBtn, "", addLbl, true, false)
	ao.Pop()
	y += inH + gtx.Dp(8)

	if len(items) == 0 {
		return layout.Dimensions{Size: image.Pt(width, y)}
	}
	for len(*delBtns) < len(items) {
		*delBtns = append(*delBtns, widget.Clickable{})
	}
	chipH := gtx.Dp(26)
	rowStep := gtx.Dp(32)
	cx, cy := 0, y
	for i, it := range items {
		if (*delBtns)[i].Clicked(gtx) {
			onDelete(i)
			break
		}
		chipLbl := it + "  ×"
		cw := max(
			measureSecondaryButtonWidth(gtx, u.shaper, "", chipLbl),
			measureStyledText(gtx, u.shaper, pmStyleMonoSmall, 1, chipLbl).Size.X+gtx.Dp(22),
		)
		if cw > width {
			cw = width
		}
		if cx > 0 && cx+cw > width {
			cx = 0
			cy += rowStep
		}
		co := op.Offset(image.Pt(cx, cy)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Exact(image.Pt(cw, chipH))
		drawSecondaryGradButton(cg, u.shaper, u.pal, &(*delBtns)[i], "", chipLbl, true, false)
		co.Pop()
		cx += cw + gtx.Dp(6)
	}
	return layout.Dimensions{Size: image.Pt(width, cy+rowStep)}
}

// layoutCombinedDomainsCard renders the global domains/CIDR lists at the top
// of the combined page. Collapsed by default on narrow widths and fully scroll-
// able; saving remains immediate and errors stay visible.
func (u *UI) layoutCombinedDomainsCard(gtx layout.Context, y, width int, compact bool) int {
	r := &u.routesPage
	padX := gtx.Dp(PanelInset)
	if compact {
		padX = gtx.Dp(12)
	}
	innerW := max(120, width-2*padX)
	hairline := max(1, gtx.Dp(1))
	st := u.prefs.SplitTunnel
	modes := [3]string{"disabled", "exclude", "include"}
	modeLabels := [3]string{u.t("split.disabled"), u.t("split.exclude"), u.t("split.include")}
	selMode := 0
	if st.Mode == modes[1] {
		selMode = 1
	} else if st.Mode == modes[2] {
		selMode = 2
	}

	return u.drawPanelCardMacro(gtx, 0, y, width, func(cg layout.Context) layout.Dimensions {
		yy := gtx.Dp(12)
		toggleLbl := u.t("routes.domainsEdit")
		if r.domainsOpen || !compact {
			toggleLbl = u.t("routes.domainsDone")
		}
		tw := 0
		if compact {
			tw = max(gtx.Dp(76), measureSecondaryButtonWidth(gtx, u.shaper, "", toggleLbl))
			bo := op.Offset(image.Pt(padX+innerW-tw, yy-gtx.Dp(2))).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(tw, gtx.Dp(28)))
			drawSecondaryGradButton(bg, u.shaper, u.pal, &r.domainsToggleBtn, "", toggleLbl, true, false)
			bo.Pop()
		}
		to := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(max(80, innerW-tw-gtx.Dp(8)), gtx.Dp(26))}
		layoutStyledText(tg, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("routes.domainsTitle"))
		to.Pop()
		yy += gtx.Dp(30)

		if compact && !r.domainsOpen {
			sumTxt := fmt.Sprintf("%s · %s", modeLabels[selMode], u.tf("routes.domainsSummary", len(st.Domains), len(st.CIDRs)))
			so := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			sg := gtx
			sg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			sd := layoutStyledText(sg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 0, sumTxt)
			so.Pop()
			yy += sd.Size.Y + gtx.Dp(10)
			if r.bypassErr != "" {
				eo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
				eg := gtx
				eg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
				ed := layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 0, r.bypassErr)
				eo.Pop()
				yy += ed.Size.Y + gtx.Dp(8)
			}
			return layout.Dimensions{Size: image.Pt(width, yy)}
		}

		// Mode pills (wrap on narrow widths).
		mx := padX
		pillH := gtx.Dp(34)
		for i, lbl := range modeLabels {
			mw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, lbl).Size.X + gtx.Dp(22)
			if mw > innerW {
				mw = innerW
			}
			if mx > padX && mx+mw > padX+innerW {
				mx = padX
				yy += pillH + gtx.Dp(6)
			}
			isSel := i == selMode
			mo := op.Offset(image.Pt(mx, yy)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Exact(image.Pt(mw, pillH))
			btn := &r.bypassModeBtns[i]
			btn.Layout(mg, func(gtx layout.Context) layout.Dimensions {
				box := image.Rect(0, 0, mw, pillH)
				if isSel {
					drawGradBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, box, gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
				}
				col := u.pal.Muted
				if isSel {
					col = u.pal.Accent
				}
				lo := op.Offset(image.Pt(gtx.Dp(11), gtx.Dp(8))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleButtonSec, col, text.Start, 1, lbl)
				lo.Pop()
				return layout.Dimensions{Size: image.Pt(mw, pillH)}
			})
			mo.Pop()
			mx += mw + gtx.Dp(8)
		}
		yy += pillH + gtx.Dp(8)

		desc := u.t("split.descDisabled")
		if st.Mode == modes[1] {
			desc = u.t("split.descExclude")
		} else if st.Mode == modes[2] {
			desc = u.t("split.descInclude")
		}
		do := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		dg := gtx
		dg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
		dd := layoutStyledText(dg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 0, desc)
		do.Pop()
		yy += dd.Size.Y + gtx.Dp(8)

		// Compact summary line alongside inputs on wide layouts.
		if !compact {
			sm := u.tf("routes.domainsSummary", len(st.Domains), len(st.CIDRs))
			sw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, sm).Size.X
			so := op.Offset(image.Pt(padX+innerW-sw, gtx.Dp(18))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, sm)
			so.Pop()
		}

		onDelDom := func(idx int) {
			cur := u.prefs.SplitTunnel.Clone()
			if idx < 0 || idx >= len(cur.Domains) {
				return
			}
			cur.Domains = slices.Delete(cur.Domains, idx, idx+1)
			u.saveBypassSplitTunnel(gtx.Now, cur)
		}
		onDelCIDR := func(idx int) {
			cur := u.prefs.SplitTunnel.Clone()
			if idx < 0 || idx >= len(cur.CIDRs) {
				return
			}
			cur.CIDRs = slices.Delete(cur.CIDRs, idx, idx+1)
			u.saveBypassSplitTunnel(gtx.Now, cur)
		}

		if compact {
			ao := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			ag := gtx
			ag.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			ad := u.layoutSplitInputBlock(ag, innerW, u.t("split.domains"), &r.bypassDomEd, "example.com / .ru / .рф", &r.bypassDomAdd, st.Domains, &r.bypassDomDel, onDelDom)
			ao.Pop()
			yy += ad.Size.Y + gtx.Dp(10)
			ao = op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			ag = gtx
			ag.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			ad = u.layoutSplitInputBlock(ag, innerW, u.t("split.cidrs"), &r.bypassCIDREd, "10.0.0.0/8", &r.bypassCIDRAdd, st.CIDRs, &r.bypassCIDRDel, onDelCIDR)
			ao.Pop()
			yy += ad.Size.Y
		} else {
			gap := gtx.Dp(18)
			colW := max(120, (innerW-gap)/2)
			callL, dimsL := recordBlock(gtx, colW, func(g layout.Context) layout.Dimensions {
				return u.layoutSplitInputBlock(g, colW, u.t("split.domains"), &r.bypassDomEd, "example.com / .ru / .рф", &r.bypassDomAdd, st.Domains, &r.bypassDomDel, onDelDom)
			})
			callR, dimsR := recordBlock(gtx, colW, func(g layout.Context) layout.Dimensions {
				return u.layoutSplitInputBlock(g, colW, u.t("split.cidrs"), &r.bypassCIDREd, "10.0.0.0/8", &r.bypassCIDRAdd, st.CIDRs, &r.bypassCIDRDel, onDelCIDR)
			})
			ol := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			callL.Add(gtx.Ops)
			ol.Pop()
			or := op.Offset(image.Pt(padX+colW+gap, yy)).Push(gtx.Ops)
			callR.Add(gtx.Ops)
			or.Pop()
			yy += max(dimsL.Size.Y, dimsR.Size.Y)
		}
		if r.bypassErr != "" {
			yy += gtx.Dp(8)
			eo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			ed := layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 0, r.bypassErr)
			eo.Pop()
			yy += ed.Size.Y
		}
		yy += gtx.Dp(12)
		return layout.Dimensions{Size: image.Pt(width, yy)}
	})
}

// layoutRoutesListsTab is the single combined "Domains & sets" page shared by
// desktop (all widths): split-tunnel domains/CIDRs, profile-scoped ready-set
// checkboxes, legacy attached layers, catalog refresh, and on-demand set editor.
func (u *UI) layoutRoutesListsTab(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint, bodyOrigin image.Point) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	r := &u.routesPage
	compact := bp == bpCompact || w < gtx.Dp(720)

	u.processSplitTunnelActions(gtx)
	if r.domainsToggleBtn.Clicked(gtx) {
		r.domainsOpen = !r.domainsOpen
	}
	if r.listsProfileBtn.Clicked(gtx) && len(u.profiles) > 1 {
		u.toggleDropdown("routes-lists-profile", gtx.Now)
	}

	sets := u.backendListRuleSets()

	// Keep only the persisted global enable flag in sync. Source/download
	// metadata in selectedSetBase may have been updated by an applied remote
	// preview and must survive until the user saves or cancels the draft.
	if !r.creatingSet && r.selectedSetID != "" {
		for _, rs := range sets {
			if rs.ID == r.selectedSetID {
				r.selectedSetBase.Enabled = rs.Enabled
				break
			}
		}
	}

	if r.setMirrorBtn.Clicked(gtx) {
		nextMirror := nextRuleSetMirror(u.prefs.RuleSetMirror)
		u.updatePrefs(func(s *settings.Settings) {
			s.RuleSetMirror = nextMirror
		})
	}

	if r.setPasteBtn.Clicked(gtx) {
		gtx.Execute(clipboard.ReadCmd{Tag: &u.clipboardTag})
	}
	if r.setFileBtn.Clicked(gtx) && !r.setFileBusy {
		r.setFileBusy = true
		r.setErr = ""
		title := u.t("sets.importFile")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			data, _, err := u.backendOpenRuleSetFile(ctx, title)
			cancel()
			targetID := r.selectedSetID
			u.frameMu.Lock()
			u.routesPage.setFileBusy = false
			if err != nil {
				if !errors.Is(err, platform.ErrDialogCancelled) {
					u.routesPage.setErr = profiles.RedactError(err)
				}
			} else if len(data) > 0 {
				if targetID == "" || u.routesPage.selectedSetID == targetID || u.routesPage.creatingSet {
					if report, perr := profiles.ParseRuleSetPayload(data); perr == nil && report.Entries.EntryCount() > 0 {
						tmp := profiles.RuleSet{
							Domains:  report.Entries.Domains,
							Suffixes: report.Entries.Suffixes,
							Keywords: report.Entries.Keywords,
							CIDRs:    report.Entries.CIDRs,
						}
						u.routesPage.setLinesEd.SetText(tmp.FormatLines())
						u.routesPage.selectedSetBase.Source = profiles.RuleSetSourceFile
					} else if perr != nil {
						u.routesPage.setErr = profiles.RedactError(perr)
					} else {
						u.routesPage.setLinesEd.SetText(string(data))
						u.routesPage.selectedSetBase.Source = profiles.RuleSetSourceFile
					}
				}
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setDedupBtn.Clicked(gtx) {
		cleaned, _ := profiles.DeduplicateRuleSetLines(r.setLinesEd.Text())
		r.setLinesEd.SetText(cleaned)
	}
	hasRemote := strings.TrimSpace(r.setRemoteURLEd.Text()) != "" || len(r.selectedSetBase.EffectiveRemoteURLs()) > 0
	if r.setRemoteCheckBtn.Clicked(gtx) && !r.setRemoteBusy && hasRemote {
		rawURL := strings.TrimSpace(r.setRemoteURLEd.Text())
		curText := r.setLinesEd.Text()
		base := r.selectedSetBase.Clone()
		targetID := r.selectedSetID
		creating := r.creatingSet
		mirror := settings.NormalizeRuleSetMirror(u.prefs.RuleSetMirror)
		r.setRemoteBusy = true
		r.setRemoteErr = ""
		r.setRemotePreview = nil
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			prev, err := fetchRemoteRuleSetPreview(ctx, base, rawURL, curText, mirror)
			cancel()
			u.frameMu.Lock()
			u.routesPage.setRemoteBusy = false
			if err != nil {
				u.routesPage.setRemoteErr = u.tf("sets.remoteFallback", profiles.RedactError(err))
			} else if u.routesPage.selectedSetID == targetID && u.routesPage.creatingSet == creating {
				u.routesPage.setRemotePreview = prev
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setRemoteApplyBtn.Clicked(gtx) && r.setRemotePreview != nil {
		r.setLinesEd.SetText(r.setRemotePreview.linesText)
		if !r.setRemotePreview.fetchedAt.IsZero() {
			r.selectedSetBase.LastFetchedAt = r.setRemotePreview.fetchedAt
		} else {
			r.selectedSetBase.LastFetchedAt = time.Now().UTC()
		}
		if r.setRemotePreview.sourceVersion != "" {
			r.selectedSetBase.SourceVersion = r.setRemotePreview.sourceVersion
		}
		if r.setRemotePreview.sourceLicense != "" {
			r.selectedSetBase.SourceLicense = r.setRemotePreview.sourceLicense
		}
		if r.setRemotePreview.coverageNote != "" {
			r.selectedSetBase.CoverageNote = r.setRemotePreview.coverageNote
		}
		r.setRemotePreview = nil
		r.setRemoteErr = ""
	}
	if r.setRemoteCancelBtn.Clicked(gtx) {
		r.setRemotePreview = nil
		r.setRemoteErr = ""
	}
	if r.setCancelBtn.Clicked(gtx) {
		wasCreating := r.creatingSet
		r.creatingSet = false
		r.setPendingConfirm = false
		r.setRemotePreview = nil
		r.setRemoteErr = ""
		r.setErr = ""
		if wasCreating {
			r.setDetailsOpen = false
		}
		for _, rs := range sets {
			if rs.ID == r.selectedSetID {
				u.loadRuleSetIntoEditor(rs)
				if wasCreating {
					r.setDetailsOpen = false
				}
				break
			}
		}
	}

	commitRuleSetSave := func() {
		name := strings.TrimSpace(r.setNameEd.Text())
		if name == "" {
			r.setErr = u.t("profiles.errNameRequired")
			return
		}
		entries, errs := profiles.ParseRuleSetLines(r.setLinesEd.Text())
		if len(errs) > 0 {
			r.setErr = fmt.Sprintf("%s %d: %s", u.t("import.line"), errs[0].Line, profiles.SanitizeText(errs[0].Message))
			return
		}
		// Start from the complete draft base so metadata not exposed in the
		// editor (SourceParts, Tags, Country, GloballyDisabled, LocalEdited,
		// MigrationHint, LastBytes, LastError, etc.) is never dropped on save.
		base := r.selectedSetBase.Clone()
		rs := base
		if r.creatingSet {
			rs.ID = ""
			rs.Name = ""
			rs.Description = ""
			rs.CoverageNote = ""
			rs.Source = profiles.RuleSetSourceManual
			rs.TemplateKey = ""
			rs.BuiltIn = false
			rs.GloballyDisabled = false
			rs.LocalEdited = false
			rs.Enabled = true
			rs.DefaultAction = profiles.RouteActionDirect
			rs.Country = ""
			rs.Tags = nil
			rs.MigrationHint = ""
			rs.RemoteURL = ""
			rs.RemoteURLs = nil
			rs.SourceParts = nil
			rs.SourceVersion = ""
			rs.SourceLicense = ""
			rs.LastFetchedAt = time.Time{}
			rs.LastBytes = 0
			rs.LastError = ""
		}
		if rs.Source == "" {
			rs.Source = profiles.RuleSetSourceManual
		}
		if rs.DefaultAction == "" {
			rs.DefaultAction = profiles.RouteActionDirect
		}
		rs.ID = r.selectedSetID
		rs.Name = name
		remoteURL := strings.TrimSpace(r.setRemoteURLEd.Text())
		// Keep the stored URL(s) when the field is cleared, matching the
		// historical behavior; when the user enters a new URL, drop obsolete
		// multi-part overrides that belonged to the previous source.
		if remoteURL == "" {
			remoteURL = strings.TrimSpace(base.RemoteURL)
		} else if remoteURL != strings.TrimSpace(base.RemoteURL) {
			rs.RemoteURLs = nil
			rs.SourceParts = nil
		}
		rs.RemoteURL = remoteURL
		rs.Domains = entries.Domains
		rs.Suffixes = entries.Suffixes
		rs.Keywords = entries.Keywords
		rs.CIDRs = entries.CIDRs
		if saved, err := u.backendUpsertRuleSet(rs); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			r.setErr = ""
			r.creatingSet = false
			r.setPendingConfirm = false
			r.selectedSetID = saved.ID
			r.selectedSetBase = saved.Clone()
			r.setDetailsOpen = true
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}

	if r.setSaveBtn.Clicked(gtx) {
		if len(r.setImpactProfiles) > 0 && !r.creatingSet && !r.setPendingConfirm {
			r.setPendingConfirm = true
		} else {
			commitRuleSetSave()
		}
	}
	if r.setConfirmSaveBtn.Clicked(gtx) {
		commitRuleSetSave()
	}

	if r.setDupBtn.Clicked(gtx) && !r.creatingSet && r.selectedSetID != "" {
		if dup, err := u.backendDuplicateRuleSetForEdit(r.selectedSetID, r.selectedSetBase.Name+" (copy)"); err != nil {
			r.setErr = profiles.RedactError(err)
			u.showToast(gtx.Now, r.setErr)
		} else {
			r.setErr = ""
			u.loadRuleSetIntoEditor(dup)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.duplicated"))
		}
	}
	if r.setSyncIndexBtn.Clicked(gtx) && !r.setSyncIndexBusy {
		r.setSyncIndexBusy = true
		r.setSyncIndexNote = ""
		r.setSyncIndexErr = false
		mirror := settings.NormalizeRuleSetMirror(u.prefs.RuleSetMirror)
		loc := u.loc
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			res, err := u.backendSyncThroneProfileIndex(ctx, "russia", profiles.ThroneIndexSyncOptions{Mirror: mirror})
			cancel()
			u.frameMu.Lock()
			u.routesPage.setSyncIndexBusy = false
			if err != nil {
				u.routesPage.setSyncIndexErr = true
				u.routesPage.setSyncIndexNote = loc.F("sets.catalogErr", profiles.RedactError(err))
			} else {
				u.routesPage.setSyncIndexErr = false
				u.routesPage.setSyncIndexNote = loc.F("sets.catalogOk", len(res.Profiles))
			}
			u.frameMu.Unlock()
			u.invalidate()
		}()
	}
	if r.setMigrateAZBtn.Clicked(gtx) {
		if migrated, err := u.backendMigrateLegacyAntiZapret("antizapret"); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			u.loadRuleSetIntoEditor(migrated)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}
	if r.setMigrateRFBtn.Clicked(gtx) {
		if migrated, err := u.backendMigrateLegacyAntiZapret("refilter"); err != nil {
			r.setErr = profiles.RedactError(err)
		} else {
			u.loadRuleSetIntoEditor(migrated)
			sets = u.backendListRuleSets()
			u.showToast(gtx.Now, u.t("toast.saved"))
		}
	}

	// Drain ready-set checkbox clicks before rendering so state changes on frame #1.
	if p, ok := u.activeRoutesProfile(); ok {
		for _, rs := range sets {
			cb := ensureClickMap(r.setCheckClicks, rs.ID)
			if cb.Clicked(gtx) {
				st := readyRuleStateForProfile(p, rs.ID)
				_ = u.setReadyRuleEnabledForProfile(gtx.Now, p.ID, rs.ID, !st.checked)
				if cur, ok2 := u.activeRoutesProfile(); ok2 {
					p = cur
				}
			}
		}
		for _, layer := range p.RoutingLayers {
			tBtn := ensureClickMap(r.layerToggleBtns, layer.ID)
			rmBtn := ensureClickMap(r.layerRemoveBtns, layer.ID)
			if tBtn.Clicked(gtx) {
				if _, err := u.backendSetRoutingLayerEnabled(p.ID, layer.ID, !layer.Enabled); err != nil {
					r.setErr = profiles.RedactError(err)
					u.showToast(gtx.Now, r.setErr)
				} else {
					r.setErr = ""
					u.reloadRoutingAfterRuleSetChange(gtx.Now, p.ID)
				}
			}
			if rmBtn.Clicked(gtx) {
				if _, err := u.backendRemoveRoutingLayer(p.ID, layer.ID); err != nil {
					r.setErr = profiles.RedactError(err)
					u.showToast(gtx.Now, r.setErr)
				} else {
					r.setErr = ""
					u.reloadRoutingAfterRuleSetChange(gtx.Now, p.ID)
				}
			}
		}
	}

	// Row expansion ("Изменить") toggles on-demand details.
	for _, rs := range sets {
		eb := ensureClickMap(r.setEditClicks, rs.ID)
		if eb.Clicked(gtx) {
			if r.selectedSetID == rs.ID && r.setDetailsOpen && !r.creatingSet {
				r.setDetailsOpen = false
			} else {
				r.creatingSet = false
				u.loadRuleSetIntoEditor(rs)
			}
		}
	}

	prof, hasProf := u.activeRoutesProfile()

	// Filter sets by catalog search.
	catalogQuery := strings.TrimSpace(r.catalogSearchEd.Text())
	filteredSets := sets
	if catalogQuery != "" {
		matches := profiles.SearchRoutingCatalog(catalogQuery, sets)
		matchedIDs := make(map[string]bool, len(matches))
		for _, m := range matches {
			matchedIDs[strings.ToLower(m.ID)] = true
			if m.InstalledRuleSetID != "" {
				matchedIDs[strings.ToLower(m.InstalledRuleSetID)] = true
			}
		}
		var outSets []profiles.RuleSet
		for _, rs := range sets {
			if matchedIDs[strings.ToLower(rs.ID)] || strings.Contains(strings.ToLower(rs.Name+" "+rs.Description), strings.ToLower(catalogQuery)) {
				outSets = append(outSets, rs)
			}
		}
		filteredSets = outSets
	}

	drawContent := func(cg layout.Context) layout.Dimensions {
		cw := cg.Constraints.Max.X
		yy := 0
		gap := cg.Dp(10)
		scrollOff := r.listsList.Position.Offset
		if r.creatingSet {
			ch := u.layoutSetCreateCard(cg, 0, yy, cw, compact)
			yy += ch + gap
		}
		dh := u.layoutCombinedDomainsCard(cg, yy, cw, compact)
		yy += dh + gap
		hh := u.layoutCombinedSetsHeader(cg, yy, cw, compact, prof, hasProf, bodyOrigin, scrollOff, len(sets), len(filteredSets))
		yy += hh + gap
		if hasProf && len(prof.RoutingLayers) > 0 {
			lh := u.layoutCombinedLayersCard(cg, yy, cw, compact, prof)
			yy += lh + gap
		}
		if len(filteredSets) == 0 {
			nh := cg.Dp(36)
			box := image.Rect(0, yy, cw, yy+nh)
			drawBorderedRRect(cg.Ops, box, cg.Dp(8), max(1, cg.Dp(1)), u.pal.Line, u.pal.Panel)
			no := op.Offset(image.Pt(cg.Dp(12), yy+cg.Dp(10))).Push(cg.Ops)
			layoutStyledText(cg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, u.t("sets.noMatches"))
			no.Pop()
			yy += nh + gap
		}
		for _, rs := range filteredSets {
			expanded := !r.creatingSet && r.setDetailsOpen && r.selectedSetID == rs.ID
			rh := u.layoutSetRowCard(cg, 0, yy, cw, rs, prof, hasProf, compact, expanded)
			yy += rh + gap
		}
		yy += cg.Dp(4)
		return layout.Dimensions{Size: image.Pt(cw, yy)}
	}

	clipRect := clip.Rect(image.Rect(0, 0, w, h)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(w, h))
	r.listsList.Layout(lg, 1, func(cg layout.Context, _ int) layout.Dimensions {
		cg.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, 1<<20)}
		return drawContent(cg)
	})
	clipRect.Pop()
}

func (u *UI) layoutCombinedSetsHeader(gtx layout.Context, y, width int, compact bool, prof ProfileSummary, hasProf bool, bodyOrigin image.Point, scrollOff, totalSets, shownSets int) int {
	r := &u.routesPage
	padX := gtx.Dp(PanelInset)
	if compact {
		padX = gtx.Dp(12)
	}
	innerW := max(120, width-2*padX)
	hairline := max(1, gtx.Dp(1))

	return u.drawPanelCardMacro(gtx, 0, y, width, func(cg layout.Context) layout.Dimensions {
		yy := gtx.Dp(12)
		title := u.t("profiles.readyRules")
		to := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		tg := gtx
		tg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(26))}
		layoutStyledText(tg, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, title)
		to.Pop()
		yy += gtx.Dp(28)

		// Profile context: dropdown when multiple profiles exist, otherwise plain caption.
		if len(u.profiles) > 1 {
			plbl := u.t("routes.profileLabel")
			plw := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, plbl).Size.X
			lo := op.Offset(image.Pt(padX, yy+gtx.Dp(7))).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, plbl)
			lo.Pop()
			ddW := min(gtx.Dp(280), max(gtx.Dp(120), innerW-plw-gtx.Dp(10)))
			ddX := padX + plw + gtx.Dp(8)
			bo := op.Offset(image.Pt(ddX, yy)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(ddW, gtx.Dp(34)))
			drawSelectDropdown(bg, u.shaper, u.pal, &r.listsProfileBtn, prof.Name, true)
			bo.Pop()
			anchorLocal := image.Rect(ddX, y+yy, ddX+ddW, y+yy+gtx.Dp(34))
			anchorLocal.Min.Y -= scrollOff
			anchorLocal.Max.Y -= scrollOff
			if u.openDropdownID == "routes-lists-profile" {
				items := make([]pmDropdownItem, 0, len(u.profiles))
				for _, p := range u.profiles {
					pr := p
					items = append(items, pmDropdownItem{
						Label:    pr.Name,
						Selected: pr.ID == r.profileID,
						OnSelect: func() {
							r.profileID = pr.ID
							u.syncRoutesSelection()
							u.loadRoutesDraftForProfile(pr.ID)
							u.loadAppsDraftForProfile(pr.ID)
						},
					})
				}
				u.registerDropdownOverlay("routes-lists-profile", anchorLocal.Add(bodyOrigin), false, ddW, items)
			}
			yy += gtx.Dp(40)
		} else if hasProf {
			txt := u.tf("routes.profileLabelValue", prof.Name)
			po := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			pd := layoutStyledText(pg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 0, txt)
			po.Pop()
			yy += pd.Size.Y + gtx.Dp(6)
		}

		explain := u.t("routes.readyRulesExplain")
		eo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
		ed := layoutStyledText(eg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 0, explain)
		eo.Pop()
		yy += ed.Size.Y + gtx.Dp(10)

		// Search + catalog refresh button ("Обновить" exactly; context is separate).
		syncLbl := u.t("routes.syncThroneIdx")
		if r.setSyncIndexBusy {
			syncLbl = u.t("routes.syncingIdx")
		}
		syncW := max(gtx.Dp(92), measureSecondaryButtonWidth(gtx, u.shaper, "refresh", syncLbl))
		if syncW > innerW {
			syncW = innerW
		}
		searchH := gtx.Dp(34)
		stack := syncW+gtx.Dp(120) > innerW
		if stack {
			drawBorderedRRect(gtx.Ops, image.Rect(padX, yy, padX+innerW, yy+searchH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
			cso := op.Offset(image.Pt(padX+gtx.Dp(10), yy+gtx.Dp(7))).Push(gtx.Ops)
			csg := gtx
			csg.Constraints = layout.Exact(image.Pt(max(40, innerW-gtx.Dp(20)), searchH-gtx.Dp(12)))
			csed := theme.StyledEditor(u.mtheme, u.pal, &r.catalogSearchEd, u.t("routes.catalogSearch"))
			csed.Font = theme.SansRegular
			csed.TextSize = 13
			csed.Color = u.pal.Text
			csed.HintColor = u.pal.Axis
			csed.Layout(csg)
			cso.Pop()
			yy += searchH + gtx.Dp(6)
			syo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			syg := gtx
			syg.Constraints = layout.Exact(image.Pt(syncW, searchH))
			drawSecondaryGradButton(syg, u.shaper, u.pal, &r.setSyncIndexBtn, "refresh", syncLbl, !r.setSyncIndexBusy, false)
			syo.Pop()
			yy += searchH
		} else {
			searchW := max(80, innerW-syncW-gtx.Dp(8))
			drawBorderedRRect(gtx.Ops, image.Rect(padX, yy, padX+searchW, yy+searchH), gtx.Dp(ToolRadius), hairline, u.pal.Strong, u.pal.Deep)
			cso := op.Offset(image.Pt(padX+gtx.Dp(10), yy+gtx.Dp(7))).Push(gtx.Ops)
			csg := gtx
			csg.Constraints = layout.Exact(image.Pt(max(40, searchW-gtx.Dp(20)), searchH-gtx.Dp(12)))
			csed := theme.StyledEditor(u.mtheme, u.pal, &r.catalogSearchEd, u.t("routes.catalogSearch"))
			csed.Font = theme.SansRegular
			csed.TextSize = 13
			csed.Color = u.pal.Text
			csed.HintColor = u.pal.Axis
			csed.Layout(csg)
			cso.Pop()
			syo := op.Offset(image.Pt(padX+searchW+gtx.Dp(8), yy)).Push(gtx.Ops)
			syg := gtx
			syg.Constraints = layout.Exact(image.Pt(syncW, searchH))
			drawSecondaryGradButton(syg, u.shaper, u.pal, &r.setSyncIndexBtn, "refresh", syncLbl, !r.setSyncIndexBusy, false)
			syo.Pop()
			yy += searchH
		}
		yy += gtx.Dp(6)

		catNote := r.setSyncIndexNote
		catCol := u.pal.Info
		if catNote != "" {
			if r.setSyncIndexErr {
				catCol = u.pal.Error
			}
		} else {
			catNote = u.t("routes.catalogCaption")
			catCol = u.pal.Muted
		}
		co := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		cog := gtx
		cog.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
		cd := layoutStyledText(cog, u.shaper, pmStyleSmall, catCol, text.Start, 0, catNote)
		co.Pop()
		yy += cd.Size.Y + gtx.Dp(8)

		if r.setSyncIndexBusy {
			lo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Info, text.Start, 1, u.t("sets.catalogUpdating"))
			lo.Pop()
			yy += gtx.Dp(18)
		}
		yy += gtx.Dp(4)
		return layout.Dimensions{Size: image.Pt(width, yy)}
	})
}

func (u *UI) layoutCombinedLayersCard(gtx layout.Context, y, width int, compact bool, prof ProfileSummary) int {
	r := &u.routesPage
	padX := gtx.Dp(PanelInset)
	if compact {
		padX = gtx.Dp(12)
	}
	innerW := max(120, width-2*padX)
	lang := u.langCode()
	return u.drawPanelCardMacro(gtx, 0, y, width, func(cg layout.Context) layout.Dimensions {
		yy := gtx.Dp(12)
		lo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("routes.layersTitle"))
		lo.Pop()
		yy += gtx.Dp(28)
		if len(prof.RoutingLayers) == 0 {
			return layout.Dimensions{Size: image.Pt(width, yy)}
		}
		for i, layer := range prof.RoutingLayers {
			name := layer.Name
			if pr, ok := profiles.GetRoutingPreset(layer.PresetID); ok {
				name = pr.LocalizedName(lang)
			}
			if name == "" {
				name = layer.ID
			}
			rmW := gtx.Dp(28)
			swW := gtx.Dp(42)
			nameW := max(60, innerW-rmW-swW-gtx.Dp(16))
			no := op.Offset(image.Pt(padX, yy+gtx.Dp(4))).Push(gtx.Ops)
			ng := gtx
			ng.Constraints = layout.Constraints{Max: image.Pt(nameW, gtx.Dp(22))}
			layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, name)
			no.Pop()
			metaTxt := u.t("routes.layerMatchesOnly")
			if layer.NormalizedCatchAllMode() == profiles.LayerCatchAllOverride && layer.DefaultRouteAction != "" {
				metaTxt = u.tf("routes.layerCatchOverride", u.ruleSetActionLabel(layer.DefaultRouteAction))
			}
			mo := op.Offset(image.Pt(padX, yy+gtx.Dp(24))).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Constraints{Max: image.Pt(nameW, gtx.Dp(18))}
			layoutStyledText(mg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 1, metaTxt)
			mo.Pop()
			swX := padX + innerW - rmW - swW - gtx.Dp(6)
			so := op.Offset(image.Pt(swX, yy+gtx.Dp(8))).Push(gtx.Ops)
			drawPMSwitch(gtx, u.pal, ensureClickMap(r.layerToggleBtns, layer.ID), layer.Enabled, true, name)
			so.Pop()
			ro := op.Offset(image.Pt(padX+innerW-rmW, yy+gtx.Dp(6))).Push(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(rmW, gtx.Dp(26)))
			drawSecondaryGradButton(rg, u.shaper, u.pal, ensureClickMap(r.layerRemoveBtns, layer.ID), "", "×", true, true)
			ro.Pop()
			yy += gtx.Dp(46)
			if i < len(prof.RoutingLayers)-1 {
				fillRect(gtx.Ops, image.Rect(padX, yy-gtx.Dp(4), padX+innerW, yy-gtx.Dp(4)+max(1, gtx.Dp(1))), u.pal.Line)
			}
		}
		yy += gtx.Dp(6)
		return layout.Dimensions{Size: image.Pt(width, yy)}
	})
}

func (u *UI) setRowSourceLabel(rs profiles.RuleSet) string {
	if rs.BuiltIn || rs.Source == profiles.RuleSetSourceBuiltin {
		return u.t("sets.sourceCatalog")
	}
	if rs.Source == profiles.RuleSetSourceFile {
		return u.t("sets.sourceFile")
	}
	if len(rs.EffectiveRemoteURLs()) > 0 {
		return u.t("sets.sourceRemote")
	}
	return u.t("srv.sourceManual")
}

func (u *UI) layoutSetRowCard(gtx layout.Context, x, y, width int, rs profiles.RuleSet, prof ProfileSummary, hasProf, compact, expanded bool) int {
	r := &u.routesPage
	padX := gtx.Dp(PanelInset)
	if compact {
		padX = gtx.Dp(12)
	}
	innerW := max(120, width-2*padX)
	hairline := max(1, gtx.Dp(1))
	st := readyRuleStateForProfile(prof, rs.ID)
	borderCol := u.pal.Line
	if expanded {
		borderCol = u.pal.AccentEdge
	}

	return u.drawRowCardMacro(gtx, x, y, width, gtx.Dp(InputRadius), hairline, borderCol, u.pal.Panel, func(cg layout.Context) layout.Dimensions {
		yy := gtx.Dp(10)
		editLbl := u.t("sets.edit")
		if expanded {
			editLbl = u.t("sets.collapse")
		}
		ew := max(gtx.Dp(82), measureSecondaryButtonWidth(gtx, u.shaper, "", editLbl))
		if ew > innerW/2 {
			ew = innerW / 2
		}
		cbW := max(gtx.Dp(60), innerW-ew-gtx.Dp(8))
		fullCbW := measurePMCheckboxWidth(gtx, u.shaper, rs.Name)
		if fullCbW < cbW {
			cbW = fullCbW
		}
		cb := ensureClickMap(r.setCheckClicks, rs.ID)
		co := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		cbg := gtx
		cbg.Constraints = layout.Constraints{Max: image.Pt(cbW, gtx.Dp(28))}
		drawPMCheckbox(cbg, u.shaper, u.pal, cb, hasProf && st.checked, rs.Name)
		co.Pop()

		eb := ensureClickMap(r.setEditClicks, rs.ID)
		eo := op.Offset(image.Pt(width-padX-ew, yy-gtx.Dp(1))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(ew, gtx.Dp(28)))
		drawSecondaryGradButton(eg, u.shaper, u.pal, eb, "", editLbl, true, false)
		eo.Pop()
		yy += gtx.Dp(30)

		act := rs.DefaultAction
		if st.link != nil && strings.TrimSpace(st.link.Action) != "" {
			act = st.link.Action
		}
		actionLbl := u.tf("sets.matchesAction", u.ruleSetActionLabel(act))
		entryCnt := len(rs.Domains) + len(rs.Suffixes) + len(rs.Keywords) + len(rs.CIDRs)
		metaParts := []string{actionLbl, u.setRowSourceLabel(rs), u.tf("sets.entryCount", entryCnt)}
		if st.viaLayer && st.checked {
			metaParts = append(metaParts, u.t("sets.viaLayer"))
		} else if !st.checked && (st.viaLink || st.viaLayer || st.viaLegacy) {
			metaParts = append(metaParts, u.t("sets.statusAttachedOff"))
		}
		metaTxt := strings.Join(metaParts, " · ")
		mo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		mg := gtx
		mg.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
		md := layoutStyledText(mg, u.shaper, pmStyleSmall, u.pal.Muted, text.Start, 0, metaTxt)
		mo.Pop()
		yy += md.Size.Y + gtx.Dp(4)

		if rs.LastError != "" {
			errTxt := profiles.RedactError(errors.New(rs.LastError))
			eo2 := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			eg2 := gtx
			eg2.Constraints = layout.Constraints{Max: image.Pt(innerW, 1<<20)}
			layoutStyledText(eg2, u.shaper, pmStyleSmall, u.pal.Error, text.Start, 2, errTxt)
			eo2.Pop()
			yy += gtx.Dp(20)
		}
		if r.setRemoteBusy && r.selectedSetID == rs.ID && len(rs.EffectiveRemoteURLs()) > 0 {
			lo := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
			layoutStyledText(gtx, u.shaper, pmStyleSmall, u.pal.Info, text.Start, 1, u.t("sets.updatingDB"))
			lo.Pop()
			yy += gtx.Dp(18)
		}
		if !expanded {
			yy += gtx.Dp(8)
			return layout.Dimensions{Size: image.Pt(width, yy)}
		}
		yy += gtx.Dp(4)
		fillRect(gtx.Ops, image.Rect(padX, yy, width-padX, yy+hairline), u.pal.Line)
		yy += gtx.Dp(10)
		do := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		dg := gtx
		dg.Constraints = layout.Constraints{Min: image.Pt(innerW, 0), Max: image.Pt(innerW, 1<<20)}
		dd := u.layoutRuleSetEditorDetails(dg, rs, prof, hasProf, compact, false)
		do.Pop()
		yy += dd.Size.Y + gtx.Dp(10)
		return layout.Dimensions{Size: image.Pt(width, yy)}
	})
}

func (u *UI) layoutSetCreateCard(gtx layout.Context, x, y, width int, compact bool) int {
	padX := gtx.Dp(PanelInset)
	if compact {
		padX = gtx.Dp(12)
	}
	innerW := max(120, width-2*padX)
	hairline := max(1, gtx.Dp(1))
	return u.drawRowCardMacro(gtx, x, y, width, gtx.Dp(InputRadius), hairline, u.pal.AccentEdge, u.pal.Panel, func(cg layout.Context) layout.Dimensions {
		yy := gtx.Dp(12)
		to := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("routes.createSet"))
		to.Pop()
		yy += gtx.Dp(30)
		do := op.Offset(image.Pt(padX, yy)).Push(gtx.Ops)
		dg := gtx
		dg.Constraints = layout.Constraints{Min: image.Pt(innerW, 0), Max: image.Pt(innerW, 1<<20)}
		dd := u.layoutRuleSetEditorDetails(dg, profiles.RuleSet{}, profileSummaryForContext(u), false, compact, true)
		do.Pop()
		yy += dd.Size.Y + gtx.Dp(12)
		return layout.Dimensions{Size: image.Pt(width, yy)}
	})
}

func profileSummaryForContext(u *UI) ProfileSummary {
	if p, ok := u.activeRoutesProfile(); ok {
		return p
	}
	return ProfileSummary{}
}

type uiFlowButton struct {
	click   *widget.Clickable
	icon    string
	label   string
	primary bool
	enabled bool
	danger  bool
	width   int
}

func (u *UI) layoutButtonFlow(gtx layout.Context, width, y int, btns []uiFlowButton, right bool) int {
	btnH := gtx.Dp(32)
	gapX := gtx.Dp(8)
	rowGap := gtx.Dp(6)
	type measured struct {
		b uiFlowButton
		w int
	}
	ms := make([]measured, 0, len(btns))
	total := 0
	for _, b := range btns {
		bw := b.width
		if bw <= 0 {
			if b.primary {
				bw = measurePrimaryButtonWidth(gtx, u.shaper, b.icon, b.label)
			} else {
				bw = measureSecondaryButtonWidth(gtx, u.shaper, b.icon, b.label)
			}
		}
		if bw > width {
			bw = width
		}
		if bw < gtx.Dp(64) {
			bw = gtx.Dp(64)
		}
		total += bw + gapX
		ms = append(ms, measured{b: b, w: bw})
	}
	if len(ms) == 0 {
		return y
	}
	startX := 0
	if right && total-gapX <= width {
		startX = width - (total - gapX)
	}
	x, cy := startX, y
	for i, m := range ms {
		bw := m.w
		if x > startX && x+bw > width {
			x = 0
			cy += btnH + rowGap
		} else if x > 0 && x+bw > width {
			x = 0
			cy += btnH + rowGap
		}
		bo := op.Offset(image.Pt(x, cy)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(bw, btnH))
		if m.b.primary {
			drawCreamPrimaryButton(bg, u.shaper, u.pal, m.b.click, m.b.icon, m.b.label, m.b.enabled, u.pal.Panel)
		} else {
			drawSecondaryGradButton(bg, u.shaper, u.pal, m.b.click, m.b.icon, m.b.label, m.b.enabled, m.b.danger)
		}
		bo.Pop()
		x += bw + gapX
		_ = i
	}
	return cy + btnH
}

func (u *UI) layoutRuleSetEditorDetails(gtx layout.Context, rs profiles.RuleSet, prof ProfileSummary, hasProf, compact, creating bool) layout.Dimensions {
	r := &u.routesPage
	w := gtx.Constraints.Max.X
	hairline := max(1, gtx.Dp(1))
	y := 0

	drawWrapped := func(txt string, st theme.TextStyle, col color.NRGBA, maxLines int, gap int) {
		if strings.TrimSpace(txt) == "" {
			return
		}
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(w, 1<<20)}
		d := layoutStyledText(g, u.shaper, st, col, text.Start, maxLines, txt)
		o.Pop()
		y += d.Size.Y + gap
	}
	drawLabel := func(txt string) {
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, txt)
		o.Pop()
		y += gtx.Dp(20)
	}
	drawInput := func(x, yy, bw, bh int, ed *widget.Editor, hint string, mono bool, semi bool, multiline bool) {
		drawBorderedRRect(gtx.Ops, image.Rect(x, yy, x+bw, yy+bh), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
		eo := op.Offset(image.Pt(x+gtx.Dp(10), yy+gtx.Dp(7))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(30, bw-gtx.Dp(20)), max(16, bh-gtx.Dp(14))))
		med := theme.StyledEditor(u.mtheme, u.pal, ed, hint)
		if mono {
			med.Font = theme.MonoRegular
			med.TextSize = 12
		} else if semi {
			med.Font = theme.SansSemiBold
			med.TextSize = 14
		} else {
			med.Font = theme.SansRegular
			med.TextSize = 13
		}
		med.Color = u.pal.Text
		med.HintColor = u.pal.Axis
		med.Layout(eg)
		eo.Pop()
		_ = multiline
	}

	if !creating {
		// Full readable coverage/offline hint (wrapped, never clipped).
		remoteURLs := r.selectedSetBase.EffectiveRemoteURLs()
		hintTxt := u.t("sets.editorHint")
		hintCol := u.pal.Muted
		if cov := strings.TrimSpace(r.selectedSetBase.CoverageSummary(u.langCode())); cov != "" {
			dbBadge := u.t("sets.offlineStarter")
			hintCol = u.pal.Warn
			if !r.selectedSetBase.LastFetchedAt.IsZero() {
				dbBadge = u.t("sets.downloadedDB")
				hintCol = u.pal.Info
			} else if len(remoteURLs) == 0 {
				dbBadge = ""
				hintCol = u.pal.Muted
			}
			if len(remoteURLs) > 0 {
				hintTxt = fmt.Sprintf("%s · %s — %s", dbBadge, u.tf("sets.remoteSourcesCnt", len(remoteURLs)), cov)
			} else if dbBadge != "" {
				hintTxt = fmt.Sprintf("%s — %s", dbBadge, cov)
			} else {
				hintTxt = cov
			}
		} else if len(remoteURLs) > 0 {
			dbBadge := u.t("sets.offlineStarter")
			if !r.selectedSetBase.LastFetchedAt.IsZero() {
				dbBadge = u.t("sets.downloadedDB")
			}
			hintTxt = fmt.Sprintf("%s · %s", dbBadge, u.tf("sets.remoteSourcesCnt", len(remoteURLs)))
			hintCol = u.pal.Info
		}
		drawWrapped(hintTxt, pmStyleSmall, hintCol, 0, gtx.Dp(10))
	}

	// Name.
	drawLabel(u.t("profiles.fieldName"))
	drawInput(0, y, w, gtx.Dp(34), &r.setNameEd, u.t("routes.createSet"), false, true, false)
	y += gtx.Dp(40)

	if creating {
		drawLabel(u.t("sets.remoteURLLabel"))
		drawInput(0, y, w, gtx.Dp(34), &r.setRemoteURLEd, u.t("sets.remoteURLLabel"), true, false, false)
		y += gtx.Dp(42)
	} else {
		// Remote URL + Mirror + Update data (list-distinct from catalog refresh).
		mirrorLbl := u.t("sets.mirrorLabel") + ": " + u.ruleSetMirrorLabel(u.prefs.RuleSetMirror)
		mw := measureSecondaryButtonWidth(gtx, u.shaper, "", mirrorLbl)
		chkLbl := u.t("sets.updateDB")
		if r.setRemoteBusy {
			chkLbl = u.t("sets.updatingDB")
		}
		cw := measureSecondaryButtonWidth(gtx, u.shaper, "refresh", chkLbl)
		rowH := gtx.Dp(34)
		hasRemote := strings.TrimSpace(r.setRemoteURLEd.Text()) != "" || len(r.selectedSetBase.EffectiveRemoteURLs()) > 0
		if !compact && w > mw+cw+gtx.Dp(140) {
			urlW := max(gtx.Dp(100), w-mw-cw-gtx.Dp(16))
			drawInput(0, y, urlW, rowH, &r.setRemoteURLEd, u.t("sets.remoteURLLabel"), true, false, false)
			mo := op.Offset(image.Pt(urlW+gtx.Dp(8), y)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Exact(image.Pt(mw, rowH))
			drawSecondaryGradButton(mg, u.shaper, u.pal, &r.setMirrorBtn, "", mirrorLbl, true, false)
			mo.Pop()
			co := op.Offset(image.Pt(w-cw, y)).Push(gtx.Ops)
			cog := gtx
			cog.Constraints = layout.Exact(image.Pt(cw, rowH))
			drawSecondaryGradButton(cog, u.shaper, u.pal, &r.setRemoteCheckBtn, "refresh", chkLbl, !r.setRemoteBusy && hasRemote, false)
			co.Pop()
			y += rowH + gtx.Dp(8)
		} else {
			drawInput(0, y, w, rowH, &r.setRemoteURLEd, u.t("sets.remoteURLLabel"), true, false, false)
			y += rowH + gtx.Dp(6)
			mw2 := min(w, mw)
			if cw > w-mw2-gtx.Dp(8) {
				cw = max(gtx.Dp(90), w-mw2-gtx.Dp(8))
			}
			if mw2+cw+gtx.Dp(8) > w {
				mw2 = max(gtx.Dp(90), (w-gtx.Dp(8))/2)
				cw = max(gtx.Dp(90), w-mw2-gtx.Dp(8))
			}
			mo := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Exact(image.Pt(mw2, rowH))
			drawSecondaryGradButton(mg, u.shaper, u.pal, &r.setMirrorBtn, "", mirrorLbl, true, false)
			mo.Pop()
			co := op.Offset(image.Pt(mw2+gtx.Dp(8), y)).Push(gtx.Ops)
			cog := gtx
			cog.Constraints = layout.Exact(image.Pt(cw, rowH))
			drawSecondaryGradButton(cog, u.shaper, u.pal, &r.setRemoteCheckBtn, "refresh", chkLbl, !r.setRemoteBusy && hasRemote, false)
			co.Pop()
			y += rowH + gtx.Dp(6)
		}
		drawWrapped(u.t("sets.dataHint"), pmStyleSmall, u.pal.Muted, 0, gtx.Dp(8))
	}

	// Entries editor.
	drawLabel(u.t("sets.linesLabel"))
	editorH := gtx.Dp(150)
	if compact {
		editorH = gtx.Dp(110)
	}
	drawBorderedRRect(gtx.Ops, image.Rect(0, y, w, y+editorH), gtx.Dp(InputRadius), hairline, u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(gtx.Dp(10), y+gtx.Dp(8))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, w-gtx.Dp(20)), max(36, editorH-gtx.Dp(16))))
	ed := theme.StyledEditor(u.mtheme, u.pal, &r.setLinesEd, ".ru\n.рф\nexact:api.example.org\nkeyword:video\n10.0.0.0/8")
	ed.Font = theme.MonoRegular
	ed.TextSize = 13
	ed.Color = u.pal.Text
	ed.HintColor = u.pal.Axis
	ed.Layout(eg)
	eo.Pop()
	y += editorH + gtx.Dp(8)

	// Validation summary.
	report := profiles.InspectRuleSetLines(r.setLinesEd.Text())
	parsed, errs := report.Entries, report.Errors
	dups := len(report.Duplicates)
	cnt := parsed.EntryCount()
	stLine := u.tf("sets.validCount", cnt)
	stCol := u.pal.Muted
	if len(errs) > 0 {
		var parts []string
		for k, e := range errs {
			if k >= 2 {
				parts = append(parts, fmt.Sprintf("+%d", len(errs)-k))
				break
			}
			parts = append(parts, fmt.Sprintf("%s %d: %s", u.t("import.line"), e.Line, profiles.SanitizeText(e.Message)))
		}
		stLine = strings.Join(parts, "; ")
		stCol = u.pal.Error
	} else if dups > 0 {
		stLine += " · " + u.tf("sets.duplicatesFound", dups)
		stCol = u.pal.Warn
	}
	drawWrapped(stLine, pmStyleCaption, stCol, 2, gtx.Dp(8))

	// Entry action buttons flow.
	btns := []uiFlowButton{
		{click: &r.setFileBtn, icon: "folder", label: u.t("sets.importFile"), enabled: !r.setFileBusy},
		{click: &r.setPasteBtn, icon: "copy", label: u.t("import.paste"), enabled: true},
	}
	if dups > 0 {
		btns = append(btns, uiFlowButton{click: &r.setDedupBtn, label: u.t("sets.fixDuplicates"), enabled: true})
	}
	y = u.layoutButtonFlow(gtx, w, y, btns, false) + gtx.Dp(10)

	if !creating && r.selectedSetBase.MigrationHint == "legacy_antizapret_refilter" {
		drawWrapped(u.t("routes.migrateAZHint"), pmStyleCaption, u.pal.Warn, 0, gtx.Dp(6))
		y = u.layoutButtonFlow(gtx, w, y, []uiFlowButton{
			{click: &r.setMigrateAZBtn, label: u.t("routes.migrateUseAZ"), enabled: true},
			{click: &r.setMigrateRFBtn, label: u.t("routes.migrateUseRF"), enabled: true},
		}, false) + gtx.Dp(10)
	}

	if !creating {
		if r.setRemotePreview != nil {
			diffTxt := u.tf("sets.remoteDiff", r.setRemotePreview.added, r.setRemotePreview.removed)
			drawWrapped(diffTxt, pmStyleSmall, u.pal.Info, 0, gtx.Dp(6))
			y = u.layoutButtonFlow(gtx, w, y, []uiFlowButton{
				{click: &r.setRemoteApplyBtn, label: u.t("sets.applyRemote"), primary: true, enabled: true},
				{click: &r.setRemoteCancelBtn, label: u.t("common.cancel"), enabled: true},
			}, false) + gtx.Dp(10)
		}
		if r.setRemoteErr != "" {
			drawWrapped(r.setRemoteErr, pmStyleSmall, u.pal.Error, 0, gtx.Dp(8))
		}
		if r.setImpactWarn != "" {
			drawWrapped(r.setImpactWarn, pmStyleSmall, u.pal.Warn, 0, gtx.Dp(8))
		}
		if r.setPendingConfirm && len(r.setImpactProfiles) > 0 {
			drawWrapped(u.t("routes.confirmSharedHint"), pmStyleSmall, u.pal.Warn, 0, gtx.Dp(8))
		}
	}
	if r.setErr != "" {
		drawWrapped(r.setErr, pmStyleSmall, u.pal.Error, 0, gtx.Dp(8))
	}

	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	saveBtn := &r.setSaveBtn
	if r.setPendingConfirm && !creating && len(r.setImpactProfiles) > 0 {
		saveLbl = u.t("sets.confirmSave")
		saveBtn = &r.setConfirmSaveBtn
	}
	var bottom []uiFlowButton
	if !creating {
		bottom = append(bottom, uiFlowButton{click: &r.setDupBtn, icon: "copy", label: u.t("routes.duplicateSet"), enabled: true})
	}
	bottom = append(bottom,
		uiFlowButton{click: &r.setCancelBtn, label: cancelLbl, enabled: true},
		uiFlowButton{click: saveBtn, label: saveLbl, primary: true, enabled: true},
	)
	y = u.layoutButtonFlow(gtx, w, y, bottom, true)
	return layout.Dimensions{Size: image.Pt(w, y)}
}
