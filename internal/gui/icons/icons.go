package icons

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// ID identifies one of the 42 protoM design-system vector icons (24x24 viewBox).
type ID string

const (
	Add           ID = "add"
	Apps          ID = "apps"
	Back          ID = "back"
	Chart         ID = "chart"
	Check         ID = "check"
	Close         ID = "close"
	Connections   ID = "connections"
	Copy          ID = "copy"
	Delete        ID = "delete"
	Diagnostics   ID = "diagnostics"
	Down          ID = "down"
	Edit          ID = "edit"
	Expand        ID = "expand"
	Filter        ID = "filter"
	Folder        ID = "folder"
	Grip          ID = "grip"
	Import        ID = "import"
	Info          ID = "info"
	Link          ID = "link"
	Lock          ID = "lock"
	Logs          ID = "logs"
	Maximize      ID = "maximize"
	Menu          ID = "menu"
	Minimize      ID = "minimize"
	More          ID = "more"
	Overview      ID = "overview"
	Pin           ID = "pin"
	Power         ID = "power"
	Profiles      ID = "profiles"
	Refresh       ID = "refresh"
	Restore       ID = "restore"
	Right         ID = "right"
	Routes        ID = "routes"
	Rx            ID = "rx"
	Search        ID = "search"
	Servers       ID = "servers"
	Settings      ID = "settings"
	Split         ID = "split"
	Star          ID = "star"
	Subscriptions ID = "subscriptions"
	Tx            ID = "tx"
	Warning       ID = "warning"
)

type iconSpec struct {
	id         ID
	d          string
	strokeDp   float32
	precompile compiledPath
}

var allIDs = []ID{
	Add, Apps, Back, Chart, Check, Close, Connections, Copy, Delete, Diagnostics,
	Down, Edit, Expand, Filter, Folder, Grip, Import, Info, Link, Lock, Logs,
	Maximize, Menu, Minimize, More, Overview, Pin, Power, Profiles, Refresh,
	Restore, Right, Routes, Rx, Search, Servers, Settings, Split, Star,
	Subscriptions, Tx, Warning,
}

var rawIconDefs = []struct {
	id       ID
	strokeDp float32
	d        string
}{
	{Add, 1.75, "M5 12H19M12 5V19"},
	{Apps, 1.75, "M3 3H10V10H3ZM14 3H21V10H14ZM3 14H10V21H3ZM14 14H21V21H14Z"},
	{Back, 1.75, "M19 12H5M12 5L5 12L12 19"},
	{Chart, 1.75, "M3 3V21H21M6 15L10 9L14 14L21 5"},
	{Check, 1.75, "M4 12L10 18L21 6"},
	{Close, 1.75, "M5 5L19 19M19 5L5 19"},
	{Connections, 1.75, "M3 7H20L16 3M21 17H4L8 21"},
	{Copy, 1.75, "M8 8H20V21H8ZM4 16V4H15"},
	{Delete, 1.75, "M4 6H20M9 6V3H15V6M6 6L7 21H17L18 6M10 10V17M14 10V17"},
	{Diagnostics, 1.75, "M2 12H6L10 3L14 21L18 12H22"},
	{Down, 1.75, "M5 9L12 16L19 9"},
	{Edit, 1.75, "M4 16L17 3L21 7L8 20L3 21ZM14 6L18 10"},
	{Expand, 1.75, "M4 9V4H9M15 4H20V9M20 15V20H15M9 20H4V15"},
	{Filter, 1.75, "M3 4H21L14 12V19L10 21V12Z"},
	{Folder, 1.75, "M2 7V5Q2 4 3 4H9L12 7H21Q22 7 22 8V10H6L3 20H2ZM3 20H20L22 10"},
	{Grip, 3.4, "M9 5h.1M15 5h.1M9 12h.1M15 12h.1M9 19h.1M15 19h.1"},
	{Import, 1.75, "M12 3V15M7 10L12 15L17 10M3 14V20H21V14"},
	{Info, 1.75, "M2 12a10 10 0 1 0 20 0a10 10 0 1 0-20 0M12 11V17M12 7v.2"},
	{Link, 1.75, "M10 7L12 5A5 5 0 0 1 19 12L16 15M14 17L12 19A5 5 0 0 1 5 12L8 9M8 16L16 8"},
	{Lock, 1.75, "M5 10H19V21H5ZM8 10V7A4 4 0 0 1 16 7V10M12 14V17"},
	{Logs, 1.75, "M5 3H19V21H5ZM9 8H15M9 12H15M9 16H13"},
	{Maximize, 1.75, "M4 4H20V20H4Z"},
	{Menu, 1.75, "M3 6H21M3 12H21M3 18H21"},
	{Minimize, 1.75, "M4 16H20"},
	{More, 3.4, "M5 12h.2M12 12h.2M19 12h.2"},
	{Overview, 1.75, "M3 10L12 3L21 10V20Q21 21 20 21H15V14H9V21H4Q3 21 3 20Z"},
	{Pin, 1.75, "M10 3H19L17 10L21 14H13L5 22L10 14H5L9 10Z"},
	{Power, 1.75, "M12 2V11M6.5 5.5A9 9 0 1 0 17.5 5.5"},
	{Profiles, 1.75, "M2 7L12 2L22 7L12 12ZM2 12L12 17L22 12M2 17L12 22L22 17"},
	{Refresh, 1.75, "M20 9A8 8 0 1 0 19 17M20 4V9H15"},
	{Restore, 1.75, "M4 8H16V20H4ZM8 8V4H20V16H16"},
	{Right, 1.75, "M9 5L16 12L9 19"},
	{Routes, 1.75, "M6 7V17M6 15Q6 12 11 12H14Q18 12 18 7M3.5 4.5a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M3.5 19.5a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M15.5 4.5a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0"},
	{Rx, 1.75, "M12 3V21M5 14L12 21L19 14"},
	{Search, 1.75, "M3 10.5a7.5 7.5 0 1 0 15 0a7.5 7.5 0 1 0-15 0M16 16L21 21"},
	{Servers, 1.75, "M6 3H18A3 3 0 0 1 21 6V7A3 3 0 0 1 18 10H6A3 3 0 0 1 3 7V6A3 3 0 0 1 6 3ZM6 14H18A3 3 0 0 1 21 17V18A3 3 0 0 1 18 21H6A3 3 0 0 1 3 18V17A3 3 0 0 1 6 14ZM7 6.5h.3M7 17.5h.3M15 6.5H17M15 17.5H17"},
	{Settings, 1.75, "M9 5L10 2H14L15 5L17 6L20 5L22 9L20 11V13L22 15L20 19L17 18L15 19L14 22H10L9 19L7 18L4 19L2 15L4 13V11L2 9L4 5L7 6ZM8.5 12a3.5 3.5 0 1 0 7 0a3.5 3.5 0 1 0-7 0"},
	{Split, 1.75, "M3 4H21V20H3ZM3 12H21M13 4V12"},
	{Star, 1.75, "M12 2L15 9L22 10L17 15L18 22L12 18L6 22L7 15L2 10L9 9Z"},
	{Subscriptions, 1.75, "M4 3A17 17 0 0 1 21 20M4 9A11 11 0 0 1 15 20M4 15A5 5 0 0 1 9 20M4 20h.25"},
	{Tx, 1.75, "M12 21V3M5 10L12 3L19 10"},
	{Warning, 1.75, "M12 3L22 21H2ZM12 10V14M12 17v.2"},
}

var registry map[ID]iconSpec

func init() {
	registry = make(map[ID]iconSpec, len(rawIconDefs))
	for _, def := range rawIconDefs {
		registry[def.id] = iconSpec{
			id:         def.id,
			d:          def.d,
			strokeDp:   def.strokeDp,
			precompile: mustCompileSVGPath(def.d),
		}
	}
}

// All returns a fresh copy of all 42 registered icon IDs in alphabetical order.
func All() []ID {
	out := make([]ID, len(allIDs))
	copy(out, allIDs)
	return out
}

// Has reports whether id is one of the 42 registered vector icons.
func Has(id ID) bool {
	_, ok := registry[id]
	return ok
}

// StrokeWidthDp returns the 24x24 viewBox stroke width for id (1.75dp, or 3.4dp for Grip/More).
func StrokeWidthDp(id ID) float32 {
	if sp, ok := registry[id]; ok {
		return sp.strokeDp
	}
	return theme.IconStrokeWidthDp
}

// PathData returns the raw 24x24 SVG path data string for id.
func PathData(id ID) string {
	if sp, ok := registry[id]; ok {
		return sp.d
	}
	return ""
}

// Draw renders the 24x24 vector icon scaled to size (in dp) with round caps and joins,
// tinted by col. If size <= 0, theme.IconSize (20dp) is used.
func Draw(gtx layout.Context, id ID, size unit.Dp, col color.NRGBA) layout.Dimensions {
	if size <= 0 {
		size = theme.IconSize
	}
	px := max(1, gtx.Dp(size))
	sp, ok := registry[id]
	if !ok || col.A == 0 {
		return layout.Dimensions{Size: image.Pt(px, px)}
	}

	scale := float32(px) / theme.IconViewBoxDp
	strokeW := max(1.0, sp.strokeDp*scale)

	var p clip.Path
	p.Begin(gtx.Ops)
	sp.precompile.emit(&p, scale, scale)
	spec := p.End()
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: spec, Width: strokeW}.Op())

	return layout.Dimensions{Size: image.Pt(px, px)}
}

// Layout returns a layout.Widget closure drawing id at size tinted by col.
func Layout(id ID, size unit.Dp, col color.NRGBA) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return Draw(gtx, id, size, col)
	}
}

// Named per-icon helpers for all 42 icons.

func DrawAdd(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Add, size, col)
}

func DrawApps(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Apps, size, col)
}

func DrawBack(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Back, size, col)
}

func DrawChart(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Chart, size, col)
}

func DrawCheck(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Check, size, col)
}

func DrawClose(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Close, size, col)
}

func DrawConnections(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Connections, size, col)
}

func DrawCopy(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Copy, size, col)
}

func DrawDelete(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Delete, size, col)
}

func DrawDiagnostics(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Diagnostics, size, col)
}

func DrawDown(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Down, size, col)
}

func DrawEdit(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Edit, size, col)
}

func DrawExpand(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Expand, size, col)
}

func DrawFilter(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Filter, size, col)
}

func DrawFolder(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Folder, size, col)
}

func DrawGrip(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Grip, size, col)
}

func DrawImport(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Import, size, col)
}

func DrawInfo(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Info, size, col)
}

func DrawLink(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Link, size, col)
}

func DrawLock(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Lock, size, col)
}

func DrawLogs(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Logs, size, col)
}

func DrawMaximize(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Maximize, size, col)
}

func DrawMenu(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Menu, size, col)
}

func DrawMinimize(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Minimize, size, col)
}

func DrawMore(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, More, size, col)
}

func DrawOverview(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Overview, size, col)
}

func DrawPin(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Pin, size, col)
}

func DrawPower(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Power, size, col)
}

func DrawProfiles(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Profiles, size, col)
}

func DrawRefresh(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Refresh, size, col)
}

func DrawRestore(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Restore, size, col)
}

func DrawRight(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Right, size, col)
}

func DrawRoutes(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Routes, size, col)
}

func DrawRx(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Rx, size, col)
}

func DrawSearch(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Search, size, col)
}

func DrawServers(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Servers, size, col)
}

func DrawSettings(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Settings, size, col)
}

func DrawSplit(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Split, size, col)
}

func DrawStar(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Star, size, col)
}

func DrawSubscriptions(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Subscriptions, size, col)
}

func DrawTx(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Tx, size, col)
}

func DrawWarning(gtx layout.Context, size unit.Dp, col color.NRGBA) layout.Dimensions {
	return Draw(gtx, Warning, size, col)
}
