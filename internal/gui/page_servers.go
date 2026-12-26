package gui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"sort"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

type serversTab int

const (
	serversTabLibrary serversTab = iota
	serversTabAdd
	serversTabSources
	serversTabCount
)

type serverSortKind uint8

const (
	serverSortName serverSortKind = iota
	serverSortLatency
	serverSortSource
)

type serversPageState struct {
	tab      serversTab
	tabBtns  [serversTabCount]widget.Clickable
	searchEd widget.Editor
	sortBy   serverSortKind
	sortBtn  widget.Clickable
	list     widget.List

	probeAllBtn  widget.Clickable
	rowClicks    map[string]*serverRowClicks
	selectedID   string // server currently inspected/edited
	menuOpenID   string
	editNameEd   widget.Editor
	editSaveBtn  widget.Clickable
	editCancel   widget.Clickable
	deletingID   string
	delUnlinkBtn widget.Clickable
	delCancelBtn widget.Clickable

	// Import / Add tab (B2): genuine multiline editor + native OS file picker.
	importEd           widget.Editor
	importLastText     string
	importCreateProf   bool // single-link: create profile for this server (default true)
	importCreateBtn    widget.Clickable
	importMultiMode    int // 0=combined profile, 1=per-server profiles, 2=library only
	importMultiBtns    [3]widget.Clickable
	importFileBtn      widget.Clickable
	importPasteBtn     widget.Clickable
	importCheckBtn     widget.Clickable
	importAddBtn       widget.Clickable
	importClearBtn     widget.Clickable
	importFileBusy     bool
	importFileErr      string
	importPreview      profiles.ImportPreview
	importHasPreview   bool
	importForcePartial bool
	importPartialBtn   widget.Clickable
	importFromClip     bool
	clipboardCleared   bool // recorded when clipboard hygiene clears a pasted import

	// U2: immediate focus, non-blocking debounced duplicate scan, and async save state.
	focusImportEd        bool
	importEditRev        uint64
	importDupCancel      context.CancelFunc
	importDupChecking    bool
	importDebounceDelay  time.Duration
	importSaving         bool
	importSaveRev        uint64
	importSaveCancel     context.CancelFunc
	importPendingClipClr bool

	// Sources sub-tab shortcut.
	openSubsBtn widget.Clickable
}

type serverRowClicks struct {
	rowBtn   widget.Clickable
	moreBtn  widget.Clickable
	probeBtn widget.Clickable
	editBtn  widget.Clickable
	dupBtn   widget.Clickable
	delBtn   widget.Clickable
}

func (u *UI) initServersPageState() {
	s := &u.serversPage
	s.list.Axis = layout.Vertical
	s.searchEd.SingleLine = true
	s.searchEd.MaxLen = 120
	s.editNameEd.SingleLine = true
	s.editNameEd.MaxLen = 80
	// Genuine multi-line editor for Import (defect B2)!
	s.importEd.SingleLine = false
	s.importEd.Submit = false
	s.importEd.WrapPolicy = text.WrapGraphemes
	s.importCreateProf = true
	s.rowClicks = make(map[string]*serverRowClicks)
}

func (u *UI) clearImportSecrets() {
	u.clearImportBuffer()
	u.serversPage.importEditRev++
	u.serversPage.importSaveRev++
	if u.serversPage.importDupCancel != nil {
		u.serversPage.importDupCancel()
		u.serversPage.importDupCancel = nil
	}
	if u.serversPage.importSaveCancel != nil {
		u.serversPage.importSaveCancel()
		u.serversPage.importSaveCancel = nil
	}
	u.serversPage.importDupChecking = false
	u.serversPage.importSaving = false
	if u.serversPage.importEd.Len() > 0 {
		u.serversPage.importEd.SetText("")
	}
	u.serversPage.importLastText = ""
	u.serversPage.importPreview = profiles.ImportPreview{}
	u.serversPage.importHasPreview = false
	u.serversPage.importFileErr = ""
	u.serversPage.importForcePartial = false
	u.serversPage.importFromClip = false
}

// layoutServersPage renders D3 Servers (Library / Add / Sources) matching
// design-handoff/layout/servers.png & import.png.
func (u *UI) layoutServersPage(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	padH := gtx.Dp(ContentInset)
	if bp == bpCompact {
		padH = gtx.Dp(16)
	}
	innerW := max(200, w-2*padH)
	y := gtx.Dp(48)

	// U3: process tab selection BEFORE rendering header, subtitle, search bar,
	// tabs, and body so every element reflects the new tab on frame #1.
	if next, changed := pollPMTabs(gtx, int(u.serversPage.tab), u.serversPage.tabBtns[:]); changed {
		prev := u.serversPage.tab
		u.serversPage.tab = serversTab(next)
		if prev == serversTabAdd && u.serversPage.tab != serversTabAdd {
			u.clearImportSecrets()
		} else if prev != serversTabAdd && u.serversPage.tab == serversTabAdd {
			u.serversPage.focusImportEd = true
		}
	}

	// Header row: Page title + subtitle + Search input (on Library tab).
	title := u.t("nav.servers")
	tOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePageTitle, u.pal.Text, text.Start, 1, title)
	tOff.Pop()

	sub := u.t("servers.subtitle")
	if u.serversPage.tab == serversTabAdd {
		sub = u.t("import.subtitle")
	} else if u.serversPage.tab == serversTabSources {
		sub = u.t("subs.subtitle")
	}
	sOff := op.Offset(image.Pt(padH, y+gtx.Dp(44))).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(22))}
	layoutStyledText(sg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, sub)
	sOff.Pop()

	// Top-right search field on wide Library view, or full-width row below tabs on narrow (U5).
	searchInline := u.serversPage.tab == serversTabLibrary && innerW >= gtx.Dp(620)
	if searchInline {
		sw := min(gtx.Dp(310), innerW/3)
		sh := gtx.Dp(40)
		sx := padH + innerW - sw
		drawBorderedRRect(gtx.Ops, image.Rect(sx, y+gtx.Dp(4), sx+sw, y+gtx.Dp(4)+sh), gtx.Dp(InputRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.Deep)
		eo := op.Offset(image.Pt(sx+gtx.Dp(14), y+gtx.Dp(14))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, sw-gtx.Dp(28)), sh-gtx.Dp(18)))
		ed := theme.StyledEditor(u.mtheme, u.pal, &u.serversPage.searchEd, u.t("servers.searchHint"))
		ed.Font = theme.SansRegular
		ed.TextSize = 14
		ed.Color = u.pal.Text
		ed.HintColor = u.pal.Axis
		ed.Layout(eg)
		eo.Pop()
	}

	y += gtx.Dp(80)

	// Sub-tabs: Library | Add | Sources.
	tabLabels := []string{u.t("servers.tabLibrary"), u.t("servers.tabAdd"), u.t("servers.tabSources")}
	tabOff := op.Offset(image.Pt(padH, y)).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(96))}
	clicked, dims := drawPMTabs(tg, u.shaper, u.pal, tabLabels, int(u.serversPage.tab), u.serversPage.tabBtns[:])
	if clicked >= 0 {
		prev := u.serversPage.tab
		u.serversPage.tab = serversTab(clicked)
		if prev == serversTabAdd && u.serversPage.tab != serversTabAdd {
			u.clearImportSecrets()
		}
	}
	y += dims.Size.Y
	tabOff.Pop()
	y += gtx.Dp(12)

	if u.serversPage.tab == serversTabLibrary && !searchInline {
		sh := gtx.Dp(38)
		drawBorderedRRect(gtx.Ops, image.Rect(padH, y, padH+innerW, y+sh), gtx.Dp(InputRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.Deep)
		eo := op.Offset(image.Pt(padH+gtx.Dp(14), y+gtx.Dp(10))).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Exact(image.Pt(max(40, innerW-gtx.Dp(28)), sh-gtx.Dp(18)))
		ed := theme.StyledEditor(u.mtheme, u.pal, &u.serversPage.searchEd, u.t("servers.searchHint"))
		ed.Font = theme.SansRegular
		ed.TextSize = 14
		ed.Color = u.pal.Text
		ed.HintColor = u.pal.Axis
		ed.Layout(eg)
		eo.Pop()
		y += sh + gtx.Dp(10)
	}

	// Drain deferred clipboard hygiene requested by completed async import.
	if u.serversPage.importPendingClipClr {
		u.serversPage.importPendingClipClr = false
		if gtx.Ops != nil {
			gtx.Execute(clipboardWrite(""))
		}
	}
	bodyRect := image.Rect(padH, y, padH+innerW, max(y+gtx.Dp(120), h-gtx.Dp(ContentInset)))
	boff := op.Offset(bodyRect.Min).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(bodyRect.Size())
	switch u.serversPage.tab {
	case serversTabAdd:
		u.layoutImportTab(bg, snap, bp)
	case serversTabSources:
		u.layoutServerSourcesTab(bg)
	default:
		u.layoutServersLibraryTab(bg, snap, bp)
	}
	boff.Pop()
}

func (u *UI) layoutServersLibraryTab(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	hairline := max(1, gtx.Dp(1))

	if u.serversPage.sortBtn.Clicked(gtx) {
		u.serversPage.sortBy = (u.serversPage.sortBy + 1) % 3
	}
	if u.serversPage.probeAllBtn.Clicked(gtx) {
		u.triggerMascotScreenWipe(gtx.Now)
		u.probeAllServers()
	}

	servers := u.backendListServers()
	query := strings.ToLower(strings.TrimSpace(u.serversPage.searchEd.Text()))
	var filtered []profiles.ServerMeta
	for _, srv := range servers {
		if query != "" {
			hay := strings.ToLower(srv.Name + " " + srv.Address)
			if !strings.Contains(hay, query) {
				continue
			}
		}
		filtered = append(filtered, srv)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		switch u.serversPage.sortBy {
		case serverSortLatency:
			ai, aj := filtered[i].LastLatencyMs, filtered[j].LastLatencyMs
			if ai <= 0 {
				ai = 1 << 30
			}
			if aj <= 0 {
				aj = 1 << 30
			}
			return ai < aj
		case serverSortSource:
			return filtered[i].SubscriptionID < filtered[j].SubscriptionID
		default:
			return strings.ToLower(filtered[i].Name) < strings.ToLower(filtered[j].Name)
		}
	})

	// Build profile membership and live active stream count maps.
	profNamesBySrv := make(map[string][]string)
	for _, p := range u.profiles {
		for _, sid := range p.ServerIDs {
			profNamesBySrv[sid] = append(profNamesBySrv[sid], p.Name)
		}
		// Fallback for mock/legacy summaries without ServerIDs.
		if len(p.ServerIDs) == 0 {
			for _, sn := range p.ServerNames {
				profNamesBySrv["name:"+sn] = append(profNamesBySrv["name:"+sn], p.Name)
			}
		}
	}
	streamsByName := make(map[string]int)
	for _, s := range snap.Servers {
		streamsByName[s.Name] = s.ActiveStreams
	}

	// Reserve space below table for note + "Probe reachability" button + optional edit/delete card.
	footerH := gtx.Dp(96)
	if u.serversPage.selectedID != "" || u.serversPage.deletingID != "" {
		footerH += gtx.Dp(136)
	}
	tableH := max(gtx.Dp(160), min(h-footerH, gtx.Dp(54)+max(1, len(filtered))*gtx.Dp(56)+gtx.Dp(16)))
	tableRect := image.Rect(0, 0, w, tableH)
	drawPanelCard(gtx, u.pal, tableRect)

	padH := gtx.Dp(PanelInset)
	innerW := max(120, w-2*padH)
	hdrH := gtx.Dp(46)

	// Compute column X positions from measured widths so "Сервер недоступен" /
	// "Server unreachable" in Latency NEVER collides with Streams ("0") at any width.
	cSrc, cProf, cLat, cStr := u.serverLibraryColumns(gtx, innerW)
	compactCols := bp == bpCompact || innerW < gtx.Dp(620)

	hOff := op.Offset(image.Pt(padH, gtx.Dp(14))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("srv.colName"))
	if !compactCols {
		o := op.Offset(image.Pt(cSrc, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("srv.colSource"))
		o.Pop()
		o = op.Offset(image.Pt(cProf, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("srv.colProfiles"))
		o.Pop()
		o = op.Offset(image.Pt(cLat, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("srv.colLatency"))
		o.Pop()
		o = op.Offset(image.Pt(cStr, 0)).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("srv.colStreams"))
		o.Pop()
	}
	hOff.Pop()
	fillRect(gtx.Ops, image.Rect(padH, hdrH, w-padH, hdrH+hairline), u.pal.Line)

	if len(filtered) == 0 {
		msg := u.t("servers.empty")
		if query != "" {
			msg = u.t("servers.noMatches")
		}
		eo := op.Offset(image.Pt(padH, hdrH+gtx.Dp(24))).Push(gtx.Ops)
		layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, msg)
		eo.Pop()
	} else {
		listOff := op.Offset(image.Pt(padH, hdrH+hairline)).Push(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Exact(image.Pt(innerW, max(40, tableH-hdrH-gtx.Dp(12))))
		u.serversPage.list.Layout(lg, len(filtered), func(gtx layout.Context, i int) layout.Dimensions {
			srv := filtered[i]
			rc := u.serverRowClickFor(srv.ID)
			rowH := gtx.Dp(56)

			if rc.moreBtn.Clicked(gtx) {
				if u.serversPage.menuOpenID == srv.ID {
					u.serversPage.menuOpenID = ""
				} else {
					u.serversPage.menuOpenID = srv.ID
				}
			}
			if rc.rowBtn.Clicked(gtx) {
				u.serversPage.selectedID = srv.ID
				u.serversPage.deletingID = ""
				u.serversPage.editNameEd.SetText(srv.Name)
			}
			if rc.probeBtn.Clicked(gtx) {
				u.serversPage.menuOpenID = ""
				u.probeSingleServerByID(srv.ID)
			}
			if rc.dupBtn.Clicked(gtx) {
				u.serversPage.menuOpenID = ""
				u.duplicateServerByID(srv.ID, srv.Name, gtx.Now)
			}
			if rc.delBtn.Clicked(gtx) {
				u.serversPage.menuOpenID = ""
				u.serversPage.deletingID = srv.ID
				u.serversPage.selectedID = ""
			}

			srcLbl := u.t("srv.sourceManual")
			if srv.SubscriptionID != "" {
				srcLbl = u.subscriptionNameByID(srv.SubscriptionID)
			}
			profs := profNamesBySrv[srv.ID]
			if len(profs) == 0 {
				profs = profNamesBySrv["name:"+srv.Name]
			}
			profLbl := "—"
			if len(profs) > 0 {
				profLbl = strings.Join(profs, ", ")
			}
			latLbl := "—"
			if srv.LastProbeOK != nil {
				if *srv.LastProbeOK {
					latLbl = u.loc.Latency(srv.LastLatencyMs, true, false)
				} else {
					latLbl = u.t("diag.unreachable")
				}
			}
			strLbl := fmt.Sprintf("%d", streamsByName[srv.Name])

			toolSz := gtx.Dp(ToolSize)
			hitW := max(80, innerW-toolSz-gtx.Dp(8))
			rg := gtx
			rg.Constraints = layout.Exact(image.Pt(hitW, rowH))
			rc.rowBtn.Layout(rg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if rc.rowBtn.Hovered() || u.serversPage.selectedID == srv.ID {
					fillRRect(gtx.Ops, image.Rect(0, gtx.Dp(4), innerW, rowH-gtx.Dp(4)), gtx.Dp(ToolRadius), u.pal.Raised)
				}
				ty := (rowH - gtx.Dp(20)) / 2
				no := op.Offset(image.Pt(0, ty)).Push(gtx.Ops)
				ng := gtx
				ng.Constraints = layout.Constraints{Max: image.Pt(max(60, cSrc-gtx.Dp(10)), rowH)}
				layoutStyledText(ng, u.shaper, pmStyleTableBold, u.pal.Text, text.Start, 1, srv.Name)
				no.Pop()

				if !compactCols {
					o := op.Offset(image.Pt(cSrc, ty)).Push(gtx.Ops)
					g2 := gtx
					g2.Constraints = layout.Constraints{Max: image.Pt(max(40, cProf-cSrc-gtx.Dp(10)), rowH)}
					layoutStyledText(g2, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, srcLbl)
					o.Pop()

					o = op.Offset(image.Pt(cProf, ty)).Push(gtx.Ops)
					g3 := gtx
					g3.Constraints = layout.Constraints{Max: image.Pt(max(40, cLat-cProf-gtx.Dp(10)), rowH)}
					layoutStyledText(g3, u.shaper, pmStyleTable, u.pal.Muted, text.Start, 1, profLbl)
					o.Pop()

					latCol := u.pal.Text
					if srv.LastProbeOK != nil && !*srv.LastProbeOK {
						latCol = u.pal.Error
					}
					o = op.Offset(image.Pt(cLat, ty)).Push(gtx.Ops)
					g4 := gtx
					g4.Constraints = layout.Constraints{Max: image.Pt(max(40, cStr-cLat-gtx.Dp(12)), rowH)}
					layoutStyledText(g4, u.shaper, pmStyleMono, latCol, text.Start, 1, latLbl)
					o.Pop()

					o = op.Offset(image.Pt(cStr, ty)).Push(gtx.Ops)
					g5 := gtx
					g5.Constraints = layout.Constraints{Max: image.Pt(max(24, hitW-cStr-gtx.Dp(8)), rowH)}
					layoutStyledText(g5, u.shaper, pmStyleMono, u.pal.Text, text.Start, 1, strLbl)
					o.Pop()
				}
				return layout.Dimensions{Size: image.Pt(hitW, rowH)}
			})

			// Inline overflow actions or `...` button.
			if u.serversPage.menuOpenID == srv.ID {
				ax := innerW
				btnH := gtx.Dp(30)
				by := (rowH - btnH) / 2
				acts := []struct {
					btn    *widget.Clickable
					lbl    string
					danger bool
				}{
					{&rc.delBtn, u.t("common.delete"), true},
					{&rc.dupBtn, u.t("common.duplicate"), false},
					{&rc.probeBtn, u.t("diag.probe"), false},
				}
				for _, a := range acts {
					bw := measureSecondaryButtonWidth(gtx, u.shaper, "", a.lbl)
					ax -= bw + gtx.Dp(4)
					ao := op.Offset(image.Pt(ax, by)).Push(gtx.Ops)
					ag := gtx
					ag.Constraints = layout.Exact(image.Pt(bw, btnH))
					drawSecondaryGradButton(ag, u.shaper, u.pal, a.btn, "", a.lbl, true, a.danger)
					ao.Pop()
				}
			} else {
				mo := op.Offset(image.Pt(innerW-toolSz, (rowH-toolSz)/2)).Push(gtx.Ops)
				drawToolIconButton(gtx, u.pal, &rc.moreBtn, "more", u.t("common.more"), false)
				mo.Pop()
			}

			if i < len(filtered)-1 {
				fillRect(gtx.Ops, image.Rect(0, rowH-hairline, innerW, rowH), u.pal.Line)
			}
			return layout.Dimensions{Size: image.Pt(innerW, rowH)}
		})
		listOff.Pop()
	}

	// Below table: Latency explanation caption + "Probe reachability" button + Sort button (matching servers.png).
	y := tableH + gtx.Dp(16)
	no := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	ng := gtx
	ng.Constraints = layout.Constraints{Max: image.Pt(w, gtx.Dp(22))}
	layoutStyledText(ng, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("servers.latencyNote"))
	no.Pop()
	y += gtx.Dp(30)

	probeLbl := u.t("servers.probeAll")
	pw := measureSecondaryButtonWidth(gtx, u.shaper, "diagnostics", probeLbl)
	po := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	pg := gtx
	pg.Constraints = layout.Exact(image.Pt(min(w, pw), gtx.Dp(40)))
	drawSecondaryGradButton(pg, u.shaper, u.pal, &u.serversPage.probeAllBtn, "diagnostics", probeLbl, len(filtered) > 0, false)
	po.Pop()

	sortLbl := u.t("servers.sortPrefix") + ": " + u.serverSortLabel()
	sw := min(w, measureSecondaryButtonWidth(gtx, u.shaper, "", sortLbl))
	if pw+gtx.Dp(10)+sw <= w {
		so := op.Offset(image.Pt(pw+gtx.Dp(10), y)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(sw, gtx.Dp(40)))
		drawSecondaryGradButton(sg, u.shaper, u.pal, &u.serversPage.sortBtn, "", sortLbl, true, false)
		so.Pop()
		y += gtx.Dp(54)
	} else {
		y += gtx.Dp(48)
		so := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Exact(image.Pt(sw, gtx.Dp(38)))
		drawSecondaryGradButton(sg, u.shaper, u.pal, &u.serversPage.sortBtn, "", sortLbl, true, false)
		so.Pop()
		y += gtx.Dp(48)
	}

	// Selected server detail/edit card OR delete-with-impact card.
	if u.serversPage.deletingID != "" && y+gtx.Dp(110) <= h {
		u.layoutServerDeleteCard(gtx, y, w, h-y)
	} else if u.serversPage.selectedID != "" && y+gtx.Dp(110) <= h {
		u.layoutServerDetailCard(gtx, y, w, h-y)
	}
}

func (u *UI) layoutServerDetailCard(gtx layout.Context, y, w, maxH int) {
	srv, ok := u.findServerMeta(u.serversPage.selectedID)
	if !ok {
		u.serversPage.selectedID = ""
		return
	}
	if u.serversPage.editCancel.Clicked(gtx) {
		u.serversPage.selectedID = ""
		return
	}
	if u.serversPage.editSaveBtn.Clicked(gtx) {
		newName := strings.TrimSpace(u.serversPage.editNameEd.Text())
		if newName != "" {
			if err := u.backendUpdateServerName(srv.ID, newName); err != nil {
				u.showToast(gtx.Now, profiles.RedactError(err))
			} else {
				u.RefreshProfiles()
				u.syncRoutesVersionAfterInAppSave("")
				u.showToast(gtx.Now, u.t("toast.saved"))
				u.serversPage.selectedID = ""
			}
		}
		return
	}

	ch := min(maxH, gtx.Dp(126))
	cardR := image.Rect(0, y, w, y+ch)
	drawPanelCard(gtx, u.pal, cardR)
	padH := gtx.Dp(PanelInset)
	impact := u.backendInspectServerImpact(srv.ID)

	off := op.Offset(image.Pt(padH, y+gtx.Dp(14))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Text, text.Start, 1, srv.Name+"  ·  "+profiles.SanitizeText(srv.Address))
	off.Pop()

	warn := u.t("servers.editNoImpact")
	if len(impact.Profiles) > 0 {
		names := make([]string, 0, len(impact.Profiles))
		for _, pr := range impact.Profiles {
			names = append(names, pr.ProfileName)
		}
		warn = u.tf("servers.editImpact", strings.Join(names, ", "))
	}
	wo := op.Offset(image.Pt(padH, y+gtx.Dp(40))).Push(gtx.Ops)
	wg := gtx
	wg.Constraints = layout.Constraints{Max: image.Pt(max(80, w-2*padH), gtx.Dp(20))}
	layoutStyledText(wg, u.shaper, pmStyleCaption, u.pal.Warn, text.Start, 1, warn)
	wo.Pop()

	inY := y + gtx.Dp(68)
	inH := gtx.Dp(40)
	saveLbl, cancelLbl := u.t("common.save"), u.t("common.cancel")
	sw := measureStyledText(gtx, u.shaper, pmStyleButton, 1, saveLbl).Size.X + gtx.Dp(32)
	cw := measureStyledText(gtx, u.shaper, pmStyleButtonSec, 1, cancelLbl).Size.X + gtx.Dp(28)
	edW := max(100, w-2*padH-sw-cw-gtx.Dp(16))

	drawBorderedRRect(gtx.Ops, image.Rect(padH, inY, padH+edW, inY+inH), gtx.Dp(InputRadius), max(1, gtx.Dp(1)), u.pal.Strong, u.pal.Deep)
	eo := op.Offset(image.Pt(padH+gtx.Dp(12), inY+gtx.Dp(10))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, edW-gtx.Dp(24)), inH-gtx.Dp(16)))
	ed := theme.StyledEditor(u.mtheme, u.pal, &u.serversPage.editNameEd, u.t("servers.namePlaceholder"))
	ed.Font = theme.SansRegular
	ed.TextSize = 14
	ed.Color = u.pal.Text
	ed.HintColor = u.pal.Axis
	ed.Layout(eg)
	eo.Pop()

	co := op.Offset(image.Pt(padH+edW+gtx.Dp(8), inY)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(cw, inH))
	drawSecondaryGradButton(cg, u.shaper, u.pal, &u.serversPage.editCancel, "", cancelLbl, true, false)
	co.Pop()

	so := op.Offset(image.Pt(padH+edW+cw+gtx.Dp(16), inY)).Push(gtx.Ops)
	sg := gtx
	sg.Constraints = layout.Exact(image.Pt(sw, inH))
	drawCreamPrimaryButton(sg, u.shaper, u.pal, &u.serversPage.editSaveBtn, "", saveLbl, true, u.pal.Panel)
	so.Pop()
}

func (u *UI) layoutServerDeleteCard(gtx layout.Context, y, w, maxH int) {
	srv, ok := u.findServerMeta(u.serversPage.deletingID)
	if !ok {
		u.serversPage.deletingID = ""
		return
	}
	impact := u.backendInspectServerImpact(srv.ID)
	blocksActiveLast := false
	for _, pr := range impact.Profiles {
		if pr.IsOnlyServer && (pr.ProfileID == u.activeProfileID || pr.IsActive) {
			blocksActiveLast = true
			break
		}
	}

	if u.serversPage.delCancelBtn.Clicked(gtx) {
		u.serversPage.deletingID = ""
		return
	}
	if u.serversPage.delUnlinkBtn.Clicked(gtx) && !blocksActiveLast {
		err := u.backendDeleteServer(srv.ID, profiles.DeleteServerOptions{
			ActiveProfileID:    u.activeProfileID,
			UnlinkFromProfiles: true,
		})
		if err != nil {
			u.showToast(gtx.Now, profiles.RedactError(err))
		} else {
			u.serversPage.deletingID = ""
			u.RefreshProfiles()
			u.syncRoutesVersionAfterInAppSave("")
			u.showToast(gtx.Now, u.tf("toast.deleted", u.loc.Quote(srv.Name)))
		}
		return
	}

	ch := min(maxH, gtx.Dp(122))
	drawBorderedRRect(gtx.Ops, image.Rect(0, y, w, y+ch), gtx.Dp(PanelRadius), max(1, gtx.Dp(1)), u.pal.DangerLine, u.pal.DangerBg)
	padH := gtx.Dp(PanelInset)

	title := u.tf("servers.deleteConfirmTitle", u.loc.Quote(srv.Name))
	to := op.Offset(image.Pt(padH, y+gtx.Dp(14))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Error, text.Start, 1, title)
	to.Pop()

	desc := u.t("servers.deleteSafeDesc")
	if blocksActiveLast {
		desc = u.t("servers.deleteBlockedActiveLast")
	} else if len(impact.Profiles) > 0 {
		names := make([]string, 0, len(impact.Profiles))
		for _, pr := range impact.Profiles {
			names = append(names, pr.ProfileName)
		}
		desc = u.tf("servers.deleteUnlinkDesc", strings.Join(names, ", "))
	}
	do := op.Offset(image.Pt(padH, y+gtx.Dp(40))).Push(gtx.Ops)
	dg := gtx
	dg.Constraints = layout.Constraints{Max: image.Pt(max(80, w-2*padH), gtx.Dp(22))}
	layoutStyledText(dg, u.shaper, pmStyleCaption, u.pal.Text, text.Start, 2, desc)
	do.Pop()

	by := y + gtx.Dp(72)
	bh := gtx.Dp(36)
	cancelLbl := u.t("common.cancel")
	delLbl := u.t("common.delete")
	cw := measureSecondaryButtonWidth(gtx, u.shaper, "", cancelLbl)
	dw := measureSecondaryButtonWidth(gtx, u.shaper, "delete", delLbl)

	co := op.Offset(image.Pt(padH, by)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(cw, bh))
	drawSecondaryGradButton(cg, u.shaper, u.pal, &u.serversPage.delCancelBtn, "", cancelLbl, true, false)
	co.Pop()

	if !blocksActiveLast {
		xo := op.Offset(image.Pt(padH+cw+gtx.Dp(10), by)).Push(gtx.Ops)
		xg := gtx
		xg.Constraints = layout.Exact(image.Pt(dw, bh))
		drawSecondaryGradButton(xg, u.shaper, u.pal, &u.serversPage.delUnlinkBtn, "delete", delLbl, true, true)
		xo.Pop()
	}
}

func (u *UI) serverRowClickFor(id string) *serverRowClicks {
	rc, ok := u.serversPage.rowClicks[id]
	if !ok {
		rc = &serverRowClicks{}
		u.serversPage.rowClicks[id] = rc
	}
	return rc
}

func (u *UI) serverSortLabel() string {
	switch u.serversPage.sortBy {
	case serverSortLatency:
		return u.t("servers.sortLatency")
	case serverSortSource:
		return u.t("servers.sortSource")
	default:
		return u.t("servers.sortName")
	}
}

// =============================================================================
// B2: Dedicated Import / Add Tab (Multiline Editor + Native OS File Picker)
// =============================================================================

func (u *UI) layoutImportTab(gtx layout.Context, snap core.Snapshot, bp windowBreakpoint) {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	hairline := max(1, gtx.Dp(1))

	// U2: place working text cursor immediately on first frame when opening Add tab.
	if u.serversPage.focusImportEd {
		u.serversPage.focusImportEd = false
		if gtx.Ops != nil {
			gtx.Execute(key.FocusCmd{Tag: &u.serversPage.importEd})
		}
	}

	// Process editor edits: keep raw buffer synchronized with the genuine multiline editor.
	// Syntax validation runs immediately in memory; duplicate scan against the library is
	// debounced (~150ms) and executed asynchronously off the UI thread (U2).
	if !u.serversPage.importSaving {
		curText := u.serversPage.importEd.Text()
		if curText != u.serversPage.importLastText {
			prevLen := len(u.serversPage.importLastText)
			u.serversPage.importLastText = curText
			if gtx.Focused(&u.serversPage.importEd) && len(curText)-prevLen >= 8 {
				u.serversPage.importFromClip = true
			}
			u.evaluateImportEditorText([]byte(curText), u.serversPage.importFromClip)
		}
	}

	saving := u.serversPage.importSaving
	if u.serversPage.importCreateBtn.Clicked(gtx) && !saving {
		u.serversPage.importCreateProf = !u.serversPage.importCreateProf
		gtx.Execute(op.InvalidateCmd{})
	}
	for i := 0; i < 3; i++ {
		if u.serversPage.importMultiBtns[i].Clicked(gtx) && !saving {
			u.serversPage.importMultiMode = i
		}
	}
	if u.serversPage.importPasteBtn.Clicked(gtx) && !saving {
		gtx.Execute(clipboard.ReadCmd{Tag: &u.clipboardTag})
	}
	if u.serversPage.importFileBtn.Clicked(gtx) && !u.serversPage.importFileBusy && !saving {
		u.triggerNativeImportFileDialog()
	}
	if u.serversPage.importCheckBtn.Clicked(gtx) && !saving {
		u.evaluateImportEditorTextWithDelay([]byte(u.serversPage.importEd.Text()), u.serversPage.importFromClip, 0)
	}
	if u.serversPage.importClearBtn.Clicked(gtx) && !saving {
		u.clearImportSecrets()
	}
	if u.externalAckBtn.Clicked(gtx) && !saving {
		u.importAckExternal = !u.importAckExternal
		u.evaluateImportEditorTextWithDelay([]byte(u.serversPage.importEd.Text()), u.serversPage.importFromClip, 0)
		gtx.Execute(op.InvalidateCmd{})
	}
	if u.serversPage.importPartialBtn.Clicked(gtx) && !saving {
		u.serversPage.importForcePartial = !u.serversPage.importForcePartial
		gtx.Execute(op.InvalidateCmd{})
	}
	if u.memOnlyConfirmBtn.Clicked(gtx) && !saving {
		u.submitImportBundle(gtx, true)
	}
	if u.memOnlyCancelBtn.Clicked(gtx) && !saving {
		u.importPromptMemOnly = false
	}
	if u.serversPage.importAddBtn.Clicked(gtx) && !saving {
		u.submitImportBundle(gtx, false)
	}

	// Layout: Side-by-side cards (Left ~60%: Link or JSON editor; Right ~40%: Preview) on wide,
	// stacked vertically on compact (< 960dp), matching design-handoff/layout/import.png!
	stacked := bp == bpCompact || w < gtx.Dp(760)
	bottomBarH := gtx.Dp(54)
	availH := max(gtx.Dp(260), h-bottomBarH)

	var leftR, rightR image.Rectangle
	if stacked {
		lh := availH * 58 / 100
		leftR = image.Rect(0, 0, w, lh)
		rightR = image.Rect(0, lh+gtx.Dp(PanelGap), w, availH)
	} else {
		lw := int(float32(w-gtx.Dp(PanelGap)) * 0.61)
		leftR = image.Rect(0, 0, lw, availH)
		rightR = image.Rect(lw+gtx.Dp(PanelGap), 0, w, availH)
	}

	// --- Left Card: Link or JSON multiline editor + From file + Paste + options ---
	drawPanelCard(gtx, u.pal, leftR)
	padH := gtx.Dp(PanelInset)
	lw := max(120, leftR.Dx()-2*padH)

	// Card title + "From file" & "Paste" buttons: inline on wide, wrapped cleanly below title on narrow (U5).
	cardTitle := u.t("import.cardTitle")
	titleM := measureStyledText(gtx, u.shaper, pmStylePanelTitle, 1, cardTitle)
	to := op.Offset(image.Pt(leftR.Min.X+padH, leftR.Min.Y+gtx.Dp(20))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, cardTitle)
	to.Pop()

	fileLbl := u.t("import.fromFile")
	if u.serversPage.importFileBusy {
		fileLbl = u.t("import.openingFile")
	}
	pasteLbl := u.t("import.paste")
	fw := min(lw, measureSecondaryButtonWidth(gtx, u.shaper, "folder", fileLbl))
	pw := min(lw, measureSecondaryButtonWidth(gtx, u.shaper, "copy", pasteLbl))
	btnH := gtx.Dp(36)
	btnY := leftR.Min.Y + gtx.Dp(14)
	edTop := leftR.Min.Y + gtx.Dp(66)

	if titleM.Size.X+gtx.Dp(16)+pw+gtx.Dp(8)+fw <= lw {
		fx := leftR.Max.X - padH - fw
		fo := op.Offset(image.Pt(fx, btnY)).Push(gtx.Ops)
		fg := gtx
		fg.Constraints = layout.Exact(image.Pt(fw, btnH))
		drawSecondaryGradButton(fg, u.shaper, u.pal, &u.serversPage.importFileBtn, "folder", fileLbl, !u.serversPage.importFileBusy && !saving, false)
		fo.Pop()

		po := op.Offset(image.Pt(fx-gtx.Dp(8)-pw, btnY)).Push(gtx.Ops)
		pg := gtx
		pg.Constraints = layout.Exact(image.Pt(pw, btnH))
		drawSecondaryGradButton(pg, u.shaper, u.pal, &u.serversPage.importPasteBtn, "copy", pasteLbl, !saving, false)
		po.Pop()
	} else {
		rowY := leftR.Min.Y + gtx.Dp(52)
		fo := op.Offset(image.Pt(leftR.Min.X+padH, rowY)).Push(gtx.Ops)
		fg := gtx
		fg.Constraints = layout.Exact(image.Pt(fw, btnH))
		drawSecondaryGradButton(fg, u.shaper, u.pal, &u.serversPage.importFileBtn, "folder", fileLbl, !u.serversPage.importFileBusy && !saving, false)
		fo.Pop()

		if fw+gtx.Dp(8)+pw <= lw {
			po := op.Offset(image.Pt(leftR.Min.X+padH+fw+gtx.Dp(8), rowY)).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Exact(image.Pt(pw, btnH))
			drawSecondaryGradButton(pg, u.shaper, u.pal, &u.serversPage.importPasteBtn, "copy", pasteLbl, !saving, false)
			po.Pop()
			edTop = rowY + btnH + gtx.Dp(12)
		} else {
			po := op.Offset(image.Pt(leftR.Min.X+padH, rowY+btnH+gtx.Dp(8))).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Exact(image.Pt(pw, btnH))
			drawSecondaryGradButton(pg, u.shaper, u.pal, &u.serversPage.importPasteBtn, "copy", pasteLbl, !saving, false)
			po.Pop()
			edTop = rowY + 2*btnH + gtx.Dp(20)
		}
	}

	// Genuine multi-line keyboard/IME/selection/undo/scroll editor box!
	edH := max(gtx.Dp(96), min(gtx.Dp(220), leftR.Max.Y-edTop-gtx.Dp(128)))
	edRect := image.Rect(leftR.Min.X+padH, edTop, leftR.Max.X-padH, edTop+edH)
	edBorder := u.pal.Strong
	if gtx.Focused(&u.serversPage.importEd) {
		edBorder = u.pal.Focus
	} else if u.serversPage.importHasPreview && len(u.serversPage.importPreview.Errors) > 0 {
		edBorder = u.pal.Error
	}
	drawBorderedRRect(gtx.Ops, edRect, gtx.Dp(InputRadius), hairline, edBorder, u.pal.Deep)

	eo := op.Offset(image.Pt(edRect.Min.X+gtx.Dp(14), edRect.Min.Y+gtx.Dp(12))).Push(gtx.Ops)
	eg := gtx
	eg.Constraints = layout.Exact(image.Pt(max(40, edRect.Dx()-gtx.Dp(28)), max(40, edRect.Dy()-gtx.Dp(24))))
	ed := theme.StyledEditor(u.mtheme, u.pal, &u.serversPage.importEd, "protom://…")
	ed.Font = theme.MonoRegular
	ed.TextSize = 14
	ed.Color = u.pal.Text
	ed.HintColor = u.pal.Axis
	ed.Layout(eg)
	eo.Pop()

	curY := edRect.Max.Y + gtx.Dp(12)
	ho := op.Offset(image.Pt(leftR.Min.X+padH, curY)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Constraints{Max: image.Pt(lw, gtx.Dp(20))}
	layoutStyledText(hg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("import.editorHint"))
	ho.Pop()
	curY += gtx.Dp(28)

	// Import mode options: single-link checkbox vs multi-link selector.
	isMulti := u.serversPage.importHasPreview && len(u.serversPage.importPreview.Servers) > 1 && u.serversPage.importPreview.Format != "json"
	if isMulti {
		mLabels := [3]string{u.t("import.multiCombined"), u.t("import.multiPerServer"), u.t("import.multiLibOnly")}
		mx := leftR.Min.X + padH
		for i, ml := range mLabels {
			mw := measureStyledText(gtx, u.shaper, pmStyleSmall, 1, ml).Size.X + gtx.Dp(20)
			if mx+mw > leftR.Max.X-padH && i > 0 {
				break
			}
			mo := op.Offset(image.Pt(mx, curY)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Exact(image.Pt(mw, gtx.Dp(30)))
			isSel := u.serversPage.importMultiMode == i
			u.serversPage.importMultiBtns[i].Layout(mg, func(gtx layout.Context) layout.Dimensions {
				pointer.CursorPointer.Add(gtx.Ops)
				if isSel {
					drawGradBorderedRRect(gtx.Ops, image.Rect(0, 0, mw, gtx.Dp(30)), gtx.Dp(8), hairline, u.pal.AccentEdge, u.pal.ActiveTop, u.pal.ActiveBottom)
				} else {
					drawBorderedRRect(gtx.Ops, image.Rect(0, 0, mw, gtx.Dp(30)), gtx.Dp(8), hairline, u.pal.Strong, u.pal.Deep)
				}
				c := u.pal.Muted
				if isSel {
					c = u.pal.Accent
				}
				lo := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(7))).Push(gtx.Ops)
				layoutStyledText(gtx, u.shaper, pmStyleSmall, c, text.Start, 1, ml)
				lo.Pop()
				return layout.Dimensions{Size: image.Pt(mw, gtx.Dp(30))}
			})
			mo.Pop()
			mx += mw + gtx.Dp(6)
		}
	} else {
		co := op.Offset(image.Pt(leftR.Min.X+padH, curY)).Push(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Constraints{Max: image.Pt(lw, gtx.Dp(30))}
		drawPMCheckbox(cg, u.shaper, u.pal, &u.serversPage.importCreateBtn, u.serversPage.importCreateProf, u.t("import.createProfileOpt"))
		co.Pop()
	}
	curY += gtx.Dp(40)

	// "Validate / Check" button matching import.png.
	checkLbl := u.t("import.check")
	cw := measureSecondaryButtonWidth(gtx, u.shaper, "check", checkLbl)
	if curY+gtx.Dp(38) <= leftR.Max.Y-gtx.Dp(12) {
		bo := op.Offset(image.Pt(leftR.Min.X+padH, curY)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = layout.Exact(image.Pt(cw, gtx.Dp(38)))
		drawSecondaryGradButton(bg, u.shaper, u.pal, &u.serversPage.importCheckBtn, "check", checkLbl, true, false)
		bo.Pop()
	}

	// --- Right Card: Preview (parsed server names, duplicates, line-numbered errors without secrets!) ---
	drawPanelCard(gtx, u.pal, rightR)
	rw := max(100, rightR.Dx()-2*padH)
	pto := op.Offset(image.Pt(rightR.Min.X+padH, rightR.Min.Y+gtx.Dp(20))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStylePanelTitle, u.pal.Text, text.Start, 1, u.t("import.previewTitle"))
	pto.Pop()

	py := rightR.Min.Y + gtx.Dp(62)
	if u.serversPage.importFileErr != "" {
		eo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
		eg := gtx
		eg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(44))}
		layoutStyledText(eg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 2, u.serversPage.importFileErr)
		eo.Pop()
		py += gtx.Dp(46)
	}

	if !u.serversPage.importHasPreview {
		for _, ln := range []string{u.t("import.previewPlaceholder1"), u.t("import.previewPlaceholder2")} {
			lo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(44))}
			layoutStyledText(lg, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 2, ln)
			lo.Pop()
			py += gtx.Dp(42)
		}
	} else {
		pv := u.serversPage.importPreview
		// Summary badge: server count, duplicate count, format (+ async duplicate scan hint).
		sum := u.tf("import.previewSummary", len(pv.Servers), pv.DuplicateCount)
		if u.serversPage.importDupChecking {
			sum += " · " + u.t("import.checkingDuplicates")
		}
		so := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
		sg := gtx
		sg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(24))}
		layoutStyledText(sg, u.shaper, pmStyleTableBold, u.pal.Accent, text.Start, 1, sum)
		so.Pop()
		py += gtx.Dp(28)

		for _, it := range pv.Servers {
			if py+gtx.Dp(24) > rightR.Max.Y-gtx.Dp(96) {
				break
			}
			line := fmt.Sprintf("• %s (%s)", profiles.SanitizeText(it.Name), profiles.SanitizeText(it.Address))
			if it.DuplicateOfServerID != "" || it.DuplicateInInput {
				line += " · " + u.t("import.duplicate")
			}
			lo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(22))}
			layoutStyledText(lg, u.shaper, pmStyleTable, u.pal.Text, text.Start, 1, line)
			lo.Pop()
			py += gtx.Dp(24)
		}

		// Line-numbered sanitized errors (never leaking raw keys/links).
		for _, le := range pv.Errors {
			if py+gtx.Dp(26) > rightR.Max.Y-gtx.Dp(70) {
				break
			}
			errTxt := fmt.Sprintf("%s %d: %s", u.t("import.line"), le.Line, profiles.SanitizeText(le.Message))
			lo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			lg := gtx
			lg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(36))}
			layoutStyledText(lg, u.shaper, pmStyleCaption, u.pal.Error, text.Start, 2, errTxt)
			lo.Pop()
			py += gtx.Dp(28)
		}

		// Partial import explicit acknowledgement checkbox when some lines failed and some succeeded.
		if len(pv.Errors) > 0 && len(pv.Servers) > 0 && py+gtx.Dp(30) < rightR.Max.Y-gtx.Dp(30) {
			po := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			pg := gtx
			pg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(28))}
			drawPMCheckbox(pg, u.shaper, u.pal, &u.serversPage.importPartialBtn, u.serversPage.importForcePartial, u.t("import.allowPartial"))
			po.Pop()
			py += gtx.Dp(32)
		}

		// External-listen ack checkbox (preserved security invariant).
		if u.importNeedsExternalAck && py+gtx.Dp(30) < rightR.Max.Y-gtx.Dp(12) {
			eo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			eg := gtx
			eg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(28))}
			drawPMCheckbox(eg, u.shaper, u.pal, &u.externalAckBtn, u.importAckExternal, u.tf("import.ackExternal", u.importExternalAddr))
			eo.Pop()
			py += gtx.Dp(32)
		}

		// Memory-only storage consent prompt (preserved security invariant).
		if u.importPromptMemOnly && py+gtx.Dp(58) < rightR.Max.Y {
			mo := op.Offset(image.Pt(rightR.Min.X+padH, py)).Push(gtx.Ops)
			mg := gtx
			mg.Constraints = layout.Constraints{Max: image.Pt(rw, gtx.Dp(22))}
			layoutStyledText(mg, u.shaper, pmStyleCaption, u.pal.Warn, text.Start, 1, u.t("import.memOnlyPrompt"))
			mo.Pop()
			by := py + gtx.Dp(26)
			bw := gtx.Dp(132)
			bo := op.Offset(image.Pt(rightR.Min.X+padH, by)).Push(gtx.Ops)
			bg := gtx
			bg.Constraints = layout.Exact(image.Pt(bw, gtx.Dp(30)))
			drawCreamPrimaryButton(bg, u.shaper, u.pal, &u.memOnlyConfirmBtn, "", u.t("import.keepInMemory"), true, u.pal.Panel)
			bo.Pop()
		}
	}

	// Bottom-right "+ Add" primary button (matching import.png); shows immediate busy feedback while saving (U2).
	canAdd := u.canSubmitImportPage()
	addLbl := u.t("common.add")
	addIcon := "add"
	if u.serversPage.importSaving {
		addLbl = u.t("import.saving")
		addIcon = ""
	}
	aw := max(gtx.Dp(136), measurePrimaryButtonWidth(gtx, u.shaper, addIcon, addLbl))
	ao := op.Offset(image.Pt(w-aw, availH+gtx.Dp(12))).Push(gtx.Ops)
	ag := gtx
	ag.Constraints = layout.Exact(image.Pt(aw, gtx.Dp(42)))
	drawCreamPrimaryButton(ag, u.shaper, u.pal, &u.serversPage.importAddBtn, addIcon, addLbl, canAdd, u.pal.Bg)
	ao.Pop()
	_ = snap
}

func (u *UI) canSubmitImportPage() bool {
	if u.serversPage.importSaving {
		return false
	}
	if !u.serversPage.importHasPreview || len(u.serversPage.importPreview.Servers) == 0 {
		return false
	}
	if len(u.serversPage.importPreview.Errors) > 0 && !u.serversPage.importForcePartial {
		return false
	}
	if u.importNeedsExternalAck && !u.importAckExternal {
		return false
	}
	return true
}

const defaultImportDupDebounce = 150 * time.Millisecond

func (u *UI) evaluateImportEditorText(raw []byte, fromClip bool) {
	delay := u.serversPage.importDebounceDelay
	if delay == 0 {
		delay = defaultImportDupDebounce
	} else if delay < 0 {
		delay = 0
	}
	u.evaluateImportEditorTextWithDelay(raw, fromClip, delay)
}

// evaluateImportEditorTextWithDelay splits fast pure-CPU syntax validation
// (immediate on the UI frame) from library duplicate scanning (debounced,
// cancellable, off-UI-thread, with revision checks and secret zeroing) (U2).
func (u *UI) evaluateImportEditorTextWithDelay(raw []byte, fromClip bool, debounce time.Duration) {
	u.serversPage.importEditRev++
	rev := u.serversPage.importEditRev
	if u.serversPage.importDupCancel != nil {
		u.serversPage.importDupCancel()
		u.serversPage.importDupCancel = nil
	}
	u.serversPage.importDupChecking = false

	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		u.clearImportBuffer()
		u.serversPage.importPreview = profiles.ImportPreview{}
		u.serversPage.importHasPreview = false
		u.serversPage.importFromClip = false
		return
	}

	// Stage 1 (synchronous, pure memory, 0 disk / 0 secret-store calls):
	// instant syntax + in-input duplicate preview and external-listen check.
	u.LoadImportBuffer(trimmed, fromClip)
	allowExt := u.importAckExternal
	u.serversPage.importPreview = profiles.PreviewImportSyntax(trimmed, profiles.BundleImportOptions{
		AllowExternalListen: allowExt,
	})
	u.serversPage.importHasPreview = true

	// Stage 2 (asynchronous, debounced, cancellable): check duplicates against
	// existing server library without ever blocking the render thread.
	rawCopy := make([]byte, len(trimmed))
	copy(rawCopy, trimmed)
	ctx, cancel := context.WithCancel(context.Background())
	u.serversPage.importDupCancel = cancel
	u.serversPage.importDupChecking = true

	go func() {
		defer clear(rawCopy)
		defer cancel()

		if debounce > 0 {
			timer := time.NewTimer(debounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		pv, err := u.backendPreviewImportContext(ctx, rawCopy, allowExt)

		u.frameMu.Lock()
		// Discard stale or cancelled results, or if user navigated away.
		if ctx.Err() != nil || u.serversPage.importEditRev != rev || u.nav.active != PageServers || u.serversPage.tab != serversTabAdd {
			if u.serversPage.importEditRev == rev {
				u.serversPage.importDupChecking = false
			}
			u.frameMu.Unlock()
			return
		}
		u.serversPage.importDupChecking = false
		if err == nil {
			u.serversPage.importPreview = pv
			u.serversPage.importHasPreview = true
		}
		u.frameMu.Unlock()
		u.invalidate()
	}()
}

func (u *UI) triggerNativeImportFileDialog() {
	u.serversPage.importFileBusy = true
	u.serversPage.importFileErr = ""
	title := u.t("import.dialogTitle")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		data, _, err := u.backendOpenProfileFile(ctx, title)
		u.frameMu.Lock()
		u.serversPage.importFileBusy = false
		if err != nil {
			if !errors.Is(err, platform.ErrDialogCancelled) {
				u.serversPage.importFileErr = profiles.RedactError(err)
			}
			// On cancel: preserve existing draft silently without error (D3)!
		} else if len(data) > 0 {
			// Ignore late file pick if user navigated away from Add tab.
			if u.nav.active != PageServers || u.serversPage.tab != serversTabAdd {
				clear(data)
				u.frameMu.Unlock()
				return
			}
			txt := string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
			clear(data)
			u.serversPage.importEd.SetText(txt)
			u.serversPage.importLastText = txt
			u.serversPage.importFromClip = false
			u.evaluateImportEditorTextWithDelay([]byte(txt), false, 0)
		}
		u.frameMu.Unlock()
		u.invalidate()
	}()
}

func (u *UI) submitImportBundle(gtx layout.Context, forceMemory bool) {
	if u.serversPage.importSaving {
		return
	}
	wasFromClip := u.serversPage.importFromClip || u.importFromClip
	raw := []byte(strings.TrimSpace(u.serversPage.importEd.Text()))
	if len(raw) == 0 {
		raw = append([]byte(nil), u.importRaw...)
	}
	if len(raw) == 0 {
		return
	}
	mode := profiles.ImportModeSingleProfile
	if u.serversPage.importPreview.Format == "json" {
		mode = profiles.ImportModeJSONProfile
	} else if len(u.serversPage.importPreview.Servers) > 1 {
		switch u.serversPage.importMultiMode {
		case 1:
			mode = profiles.ImportModeProfilePerServer
		case 2:
			mode = profiles.ImportModeLibraryOnly
		default:
			mode = profiles.ImportModeCombinedProfile
		}
	} else if !u.serversPage.importCreateProf {
		mode = profiles.ImportModeLibraryOnly
	}

	opts := profiles.BundleImportOptions{
		Mode:                mode,
		AllowExternalListen: u.importAckExternal,
		AllowPartial:        u.serversPage.importForcePartial,
	}

	// U2: enter busy state immediately (<100ms p95 regardless of store speed),
	// cancel any pending duplicate scan, prevent double-submit, and write async.
	if u.serversPage.importDupCancel != nil {
		u.serversPage.importDupCancel()
		u.serversPage.importDupCancel = nil
	}
	u.serversPage.importDupChecking = false
	u.serversPage.importSaving = true
	u.serversPage.importFileErr = ""
	u.importPromptMemOnly = false
	u.serversPage.importSaveRev++
	saveRev := u.serversPage.importSaveRev
	ctx, cancel := context.WithCancel(context.Background())
	u.serversPage.importSaveCancel = cancel
	u.nav.invalidatePending = true
	if gtx.Ops != nil {
		gtx.Execute(op.InvalidateCmd{})
	}

	go func() {
		defer clear(raw)
		defer cancel()

		res, err := u.backendImportBundleContext(ctx, raw, opts, forceMemory)

		u.frameMu.Lock()
		// If user closed/left the Add tab or cleared draft while save was in flight,
		// discard late UI updates so secrets are never restored, draft is never
		// overwritten, and active profile is never switched unexpectedly (U2).
		if u.serversPage.importSaveRev != saveRev || u.nav.active != PageServers || u.serversPage.tab != serversTabAdd {
			if err == nil {
				u.RefreshProfiles()
			}
			u.frameMu.Unlock()
			u.invalidate()
			return
		}
		u.serversPage.importSaving = false
		u.serversPage.importSaveCancel = nil
		if err != nil {
			if errors.Is(err, ErrStorageUnavailablePrompt) {
				u.importPromptMemOnly = true
			} else {
				u.serversPage.importFileErr = profiles.RedactError(err)
			}
			u.frameMu.Unlock()
			u.invalidate()
			return
		}
		if wasFromClip {
			u.serversPage.clipboardCleared = true
			u.serversPage.importPendingClipClr = true
		}
		u.clearImportSecrets()
		u.RefreshProfiles()
		if res.PrimaryProfileID != "" && !isSessionLocked(u.backend.Snapshot().State) {
			u.selectActiveProfile(res.PrimaryProfileID, u.backend.Snapshot())
		} else if len(res.CreatedProfiles) > 0 && !isSessionLocked(u.backend.Snapshot().State) {
			u.selectActiveProfile(res.CreatedProfiles[0].ID, u.backend.Snapshot())
		}
		u.serversPage.tab = serversTabLibrary
		u.showToast(time.Now(), u.tf("toast.importedServers", len(res.AddedServers)+len(res.ReusedServers)))
		u.frameMu.Unlock()
		u.invalidate()
	}()
}

func (u *UI) layoutServerSourcesTab(gtx layout.Context) {
	w := gtx.Constraints.Max.X
	if u.serversPage.openSubsBtn.Clicked(gtx) {
		u.navigateLocked(PageSubscriptions)
	}
	cardH := gtx.Dp(130)
	drawPanelCard(gtx, u.pal, image.Rect(0, 0, w, cardH))
	padH := gtx.Dp(PanelInset)
	subs := u.backend.ListSubscriptions()
	title := u.tf("servers.sourcesCount", len(subs))
	o1 := op.Offset(image.Pt(padH, gtx.Dp(20))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleSection, u.pal.Text, text.Start, 1, title)
	o1.Pop()

	o2 := op.Offset(image.Pt(padH, gtx.Dp(48))).Push(gtx.Ops)
	layoutStyledText(gtx, u.shaper, pmStyleCaption, u.pal.Muted, text.Start, 1, u.t("servers.sourcesHint"))
	o2.Pop()

	lbl := u.t("servers.openSubscriptions")
	bw := min(max(gtx.Dp(80), w-2*padH), measureSecondaryButtonWidth(gtx, u.shaper, "subscriptions", lbl))
	bo := op.Offset(image.Pt(padH, gtx.Dp(78))).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(bw, gtx.Dp(36)))
	drawSecondaryGradButton(bg, u.shaper, u.pal, &u.serversPage.openSubsBtn, "subscriptions", lbl, true, false)
	bo.Pop()
}

func (u *UI) findServerMeta(id string) (profiles.ServerMeta, bool) {
	for _, s := range u.backendListServers() {
		if s.ID == id {
			return s, true
		}
	}
	return profiles.ServerMeta{}, false
}

func (u *UI) subscriptionNameByID(id string) string {
	for _, s := range u.backend.ListSubscriptions() {
		if s.ID == id {
			if strings.TrimSpace(s.Name) != "" {
				return u.tf("srv.sourceSub", u.loc.Quote(s.Name))
			}
			break
		}
	}
	return u.t("srv.sourceSubGeneric")
}

func (u *UI) probeAllServers() {
	srvs := u.backendListServers()
	if len(srvs) == 0 {
		return
	}
	go func() {
		for _, srv := range srvs {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			_ = u.backendProbeServerByID(ctx, srv.ID)
			cancel()
			u.invalidate()
		}
	}()
}

func (u *UI) probeSingleServerByID(id string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		_ = u.backendProbeServerByID(ctx, id)
		cancel()
		u.invalidate()
	}()
}

func (u *UI) duplicateServerByID(id, name string, now time.Time) {
	if err := u.backendDuplicateServer(id, name+" (copy)"); err != nil {
		u.showToast(now, profiles.RedactError(err))
		return
	}
	u.RefreshProfiles()
	u.syncRoutesVersionAfterInAppSave("")
	u.showToast(now, u.t("toast.duplicated"))
}

// serverLibraryColumns computes horizontal X positions for Source, Profiles,
// Latency, and Streams columns from actual measured label widths so long
// localized status strings like "Сервер недоступен" never overlap the Streams count.
func (u *UI) serverLibraryColumns(gtx layout.Context, innerW int) (cSrc, cProf, cLat, cStr int) {
	toolSz := gtx.Dp(ToolSize)
	strHdrW := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, u.t("srv.colStreams")).Size.X + gtx.Dp(16)
	strColW := max(gtx.Dp(72), strHdrW)
	cStr = max(gtx.Dp(260), innerW-toolSz-gtx.Dp(12)-strColW)

	unreachW := measureStyledText(gtx, u.shaper, pmStyleMono, 1, u.t("diag.unreachable")).Size.X + gtx.Dp(18)
	latHdrW := measureStyledText(gtx, u.shaper, pmStyleCaption, 1, u.t("srv.colLatency")).Size.X + gtx.Dp(16)
	latColW := max(gtx.Dp(136), max(unreachW, latHdrW))
	maxLatW := max(gtx.Dp(120), (cStr*38)/100)
	if latColW > maxLatW {
		latColW = maxLatW
	}
	cLat = max(gtx.Dp(160), cStr-latColW)

	leftW := max(gtx.Dp(120), cLat-gtx.Dp(10))
	cSrc = int(float32(leftW) * 0.36)
	cProf = int(float32(leftW) * 0.66)
	return cSrc, cProf, cLat, cStr
}
