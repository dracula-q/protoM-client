package settings

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// Stable monitoring workspace panel IDs (D2).
const (
	PanelCharts      = "charts"
	PanelStats       = "stats"
	PanelConnections = "connections"
	PanelLogs        = "logs"
)

// AllPanelIDs lists the four canonical monitoring panels in default order.
var AllPanelIDs = []string{
	PanelCharts,
	PanelStats,
	PanelConnections,
	PanelLogs,
}

// Dock tree node kinds and split axes.
const (
	DockNodeSplit = "split"
	DockNodeTabs  = "tabs"

	DockSplitHorizontal = "horizontal" // left | right
	DockSplitVertical   = "vertical"   // top / bottom

	DefaultWindowWidth  = 1440
	DefaultWindowHeight = 900
	MinWindowWidth      = 360
	MinWindowHeight     = 420
	MaxWindowDimension  = 16384

	// Default split proportions from 02-design.md:
	// Top row: Charts 740 / Statistics 400 at height 326.
	// Bottom row: Connections 570 / Logs 570 at height 304.
	DefaultRootSplitRatio   = 326.0 / 630.0
	DefaultTopSplitRatio    = 740.0 / 1140.0
	DefaultBottomSplitRatio = 0.5
	MinDockSplitRatio       = 0.15
	MaxDockSplitRatio       = 0.85

	DefaultChartPeriodSec = 60
	ChartMetricTraffic    = "traffic"
	ChartMetricStreams    = "streams"

	DefaultSidebarWidthDp = 240
	MinSidebarWidthDp     = 168
	MaxSidebarWidthDp     = 320
)

// Shoroh autonomous idle action frequencies.
const (
	ShorohFreqNever     = "never"
	ShorohFreqRarely    = "rarely"
	ShorohFreqSometimes = "sometimes"
	ShorohFreqOften     = "often"
)

// ErrInvalidShorohFreq is returned when Shoroh.AutonomousFreq is unrecognized.
var ErrInvalidShorohFreq = errors.New("settings: invalid shoroh autonomous frequency")

// ErrInvalidChartMetric is returned when Workspace.ChartMetric is unrecognized.
var ErrInvalidChartMetric = errors.New("settings: invalid workspace chart metric")

// DockNode is a binary split node or tab-group leaf in the monitoring dock workspace.
type DockNode struct {
	Kind         string    `json:"kind"`
	Axis         string    `json:"axis,omitempty"`
	Ratio        float64   `json:"ratio,omitempty"`
	DefaultRatio float64   `json:"default_ratio,omitempty"`
	First        *DockNode `json:"first,omitempty"`
	Second       *DockNode `json:"second,omitempty"`
	Tabs         []string  `json:"tabs,omitempty"`
	ActiveTab    string    `json:"active_tab,omitempty"`
}

// Clone returns a deep copy of n.
func (n *DockNode) Clone() *DockNode {
	if n == nil {
		return nil
	}
	return &DockNode{
		Kind:         n.Kind,
		Axis:         n.Axis,
		Ratio:        n.Ratio,
		DefaultRatio: n.DefaultRatio,
		First:        n.First.Clone(),
		Second:       n.Second.Clone(),
		Tabs:         slices.Clone(n.Tabs),
		ActiveTab:    n.ActiveTab,
	}
}

// DockLayout persists the user's split/tab panel hierarchy, hidden panels, and maximized panel.
type DockLayout struct {
	Root               *DockNode `json:"root,omitempty"`
	HiddenPanels       []string  `json:"hidden_panels,omitempty"`
	MaximizedPanel     string    `json:"maximized_panel,omitempty"`
	CompactActivePanel string    `json:"compact_active_panel,omitempty"`
}

// DefaultDockLayout returns the canonical 4-panel desktop workspace layout from 02-design.md.
func DefaultDockLayout() DockLayout {
	return DockLayout{
		CompactActivePanel: PanelCharts,
		Root: &DockNode{
			Kind:         DockNodeSplit,
			Axis:         DockSplitVertical,
			Ratio:        DefaultRootSplitRatio,
			DefaultRatio: DefaultRootSplitRatio,
			First: &DockNode{
				Kind:         DockNodeSplit,
				Axis:         DockSplitHorizontal,
				Ratio:        DefaultTopSplitRatio,
				DefaultRatio: DefaultTopSplitRatio,
				First: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelCharts},
					ActiveTab: PanelCharts,
				},
				Second: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelStats},
					ActiveTab: PanelStats,
				},
			},
			Second: &DockNode{
				Kind:         DockNodeSplit,
				Axis:         DockSplitHorizontal,
				Ratio:        DefaultBottomSplitRatio,
				DefaultRatio: DefaultBottomSplitRatio,
				First: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelConnections},
					ActiveTab: PanelConnections,
				},
				Second: &DockNode{
					Kind:      DockNodeTabs,
					Tabs:      []string{PanelLogs},
					ActiveTab: PanelLogs,
				},
			},
		},
	}
}

// Clone returns a deep copy of d.
func (d DockLayout) Clone() DockLayout {
	return DockLayout{
		Root:               d.Root.Clone(),
		HiddenPanels:       slices.Clone(d.HiddenPanels),
		MaximizedPanel:     d.MaximizedPanel,
		CompactActivePanel: d.CompactActivePanel,
	}
}

// ResetToDefault restores the standard 4-panel layout and unhides all panels.
func (d *DockLayout) ResetToDefault() {
	if d == nil {
		return
	}
	*d = DefaultDockLayout()
}

// RestoreHiddenPanels unhides all hidden panels (even if all 4 were hidden) and
// re-inserts any missing panels into the dock tree without losing existing splits.
func (d *DockLayout) RestoreHiddenPanels() {
	if d == nil {
		return
	}
	d.HiddenPanels = nil
	d.NormalizeAndRepair()
}

// SetPanelHidden hides or unhides a known panel ID and repairs the dock tree.
func (d *DockLayout) SetPanelHidden(panelID string, hidden bool) {
	if d == nil {
		return
	}
	pid := strings.ToLower(strings.TrimSpace(panelID))
	if !isKnownPanelID(pid) {
		return
	}
	if hidden {
		if !slices.Contains(d.HiddenPanels, pid) {
			d.HiddenPanels = append(d.HiddenPanels, pid)
		}
		if d.MaximizedPanel == pid {
			d.MaximizedPanel = ""
		}
	} else {
		d.HiddenPanels = slices.DeleteFunc(slices.Clone(d.HiddenPanels), func(x string) bool { return x == pid })
	}
	d.NormalizeAndRepair()
}

// NormalizeAndRepair guarantees that:
//   - all split ratios are finite and clamped to [MinDockSplitRatio, MaxDockSplitRatio],
//   - empty/degenerate splits or tab groups collapse cleanly,
//   - no panel is ever duplicated,
//   - every known panel ID in AllPanelIDs is present either in Root or in HiddenPanels
//     (recovering automatically from corrupted settings or partial layouts).
func (d *DockLayout) NormalizeAndRepair() {
	if d == nil {
		return
	}

	hiddenSet := make(map[string]bool, len(d.HiddenPanels))
	var cleanHidden []string
	for _, raw := range d.HiddenPanels {
		pid := strings.ToLower(strings.TrimSpace(raw))
		if isKnownPanelID(pid) && !hiddenSet[pid] {
			hiddenSet[pid] = true
			cleanHidden = append(cleanHidden, pid)
		}
	}
	d.HiddenPanels = cleanHidden

	maxP := strings.ToLower(strings.TrimSpace(d.MaximizedPanel))
	if !isKnownPanelID(maxP) || hiddenSet[maxP] {
		d.MaximizedPanel = ""
	} else {
		d.MaximizedPanel = maxP
	}

	compactActive := strings.ToLower(strings.TrimSpace(d.CompactActivePanel))
	if !isKnownPanelID(compactActive) {
		d.CompactActivePanel = ""
	} else {
		d.CompactActivePanel = compactActive
	}

	seenInTree := make(map[string]bool, len(AllPanelIDs))
	d.Root = repairDockNode(d.Root, hiddenSet, seenInTree, 0)

	if d.Root == nil && len(cleanHidden) == 0 {
		*d = DefaultDockLayout()
		return
	}

	var missing []string
	for _, pid := range AllPanelIDs {
		if !hiddenSet[pid] && !seenInTree[pid] {
			missing = append(missing, pid)
		}
	}
	for _, pid := range missing {
		leaf := &DockNode{
			Kind:      DockNodeTabs,
			Tabs:      []string{pid},
			ActiveTab: pid,
		}
		if d.Root == nil {
			d.Root = leaf
			continue
		}
		axis := DockSplitHorizontal
		if d.Root.Kind == DockNodeSplit && d.Root.Axis == DockSplitHorizontal {
			axis = DockSplitVertical
		}
		d.Root = &DockNode{
			Kind:         DockNodeSplit,
			Axis:         axis,
			Ratio:        0.5,
			DefaultRatio: 0.5,
			First:        d.Root,
			Second:       leaf,
		}
	}
}

func isKnownPanelID(id string) bool {
	return slices.Contains(AllPanelIDs, id)
}

func clampRatio(r, fallback float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		r = fallback
	}
	if r < MinDockSplitRatio {
		return MinDockSplitRatio
	}
	if r > MaxDockSplitRatio {
		return MaxDockSplitRatio
	}
	return r
}

func repairDockNode(n *DockNode, hidden map[string]bool, seen map[string]bool, depth int) *DockNode {
	if n == nil || depth > 16 {
		return nil
	}
	kind := strings.ToLower(strings.TrimSpace(n.Kind))
	if kind == "" {
		if n.First != nil || n.Second != nil {
			kind = DockNodeSplit
		} else {
			kind = DockNodeTabs
		}
	}

	if kind == DockNodeTabs {
		var tabs []string
		for _, raw := range n.Tabs {
			pid := strings.ToLower(strings.TrimSpace(raw))
			if isKnownPanelID(pid) && !hidden[pid] && !seen[pid] {
				seen[pid] = true
				tabs = append(tabs, pid)
			}
		}
		if len(tabs) == 0 {
			return nil
		}
		active := strings.ToLower(strings.TrimSpace(n.ActiveTab))
		if !slices.Contains(tabs, active) {
			active = tabs[0]
		}
		return &DockNode{
			Kind:      DockNodeTabs,
			Tabs:      tabs,
			ActiveTab: active,
		}
	}

	first := repairDockNode(n.First, hidden, seen, depth+1)
	second := repairDockNode(n.Second, hidden, seen, depth+1)
	if first == nil && second == nil {
		return nil
	}
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}

	axis := strings.ToLower(strings.TrimSpace(n.Axis))
	if axis != DockSplitHorizontal && axis != DockSplitVertical {
		axis = DockSplitHorizontal
	}
	defRatio := clampRatio(n.DefaultRatio, 0.5)
	ratio := clampRatio(n.Ratio, defRatio)

	return &DockNode{
		Kind:         DockNodeSplit,
		Axis:         axis,
		Ratio:        ratio,
		DefaultRatio: defRatio,
		First:        first,
		Second:       second,
	}
}

// WindowGeometry persists desktop window dimensions, optional position, and maximized state.
type WindowGeometry struct {
	Width     int  `json:"width,omitempty"`
	Height    int  `json:"height,omitempty"`
	X         int  `json:"x,omitempty"`
	Y         int  `json:"y,omitempty"`
	HasPos    bool `json:"has_pos,omitempty"`
	Maximized bool `json:"maximized,omitempty"`
}

// Normalize clamps window dimensions and coordinates to safe bounds so off-screen
// or corrupted geometry after monitor/DPI changes never creates an unusable window.
func (w *WindowGeometry) Normalize() {
	if w == nil {
		return
	}
	if w.Width <= 0 {
		w.Width = DefaultWindowWidth
	} else if w.Width < MinWindowWidth {
		w.Width = MinWindowWidth
	} else if w.Width > MaxWindowDimension {
		w.Width = MaxWindowDimension
	}

	if w.Height <= 0 {
		w.Height = DefaultWindowHeight
	} else if w.Height < MinWindowHeight {
		w.Height = MinWindowHeight
	} else if w.Height > MaxWindowDimension {
		w.Height = MaxWindowDimension
	}

	if !w.HasPos {
		w.X = 0
		w.Y = 0
	} else {
		if w.X < -MaxWindowDimension || w.X > MaxWindowDimension ||
			w.Y < -MaxWindowDimension || w.Y > MaxWindowDimension {
			w.HasPos = false
			w.X = 0
			w.Y = 0
		}
	}
}

// WorkspaceSettings stores desktop navigation, window geometry, dock tree, and chart view preferences.
type WorkspaceSettings struct {
	CompactSidebar bool           `json:"compact_sidebar"`
	SidebarWidthDp int            `json:"sidebar_width_dp,omitempty"`
	Window         WindowGeometry `json:"window"`
	Dock           DockLayout     `json:"dock"`
	ChartPeriodSec int            `json:"chart_period_sec,omitempty"`
	ChartMetric    string         `json:"chart_metric,omitempty"`
	LastExportDir  string         `json:"last_export_dir,omitempty"`
}

// DefaultWorkspaceSettings returns the default desktop workspace configuration.
func DefaultWorkspaceSettings() WorkspaceSettings {
	return WorkspaceSettings{
		CompactSidebar: false,
		SidebarWidthDp: DefaultSidebarWidthDp,
		Window: WindowGeometry{
			Width:  DefaultWindowWidth,
			Height: DefaultWindowHeight,
		},
		Dock:           DefaultDockLayout(),
		ChartPeriodSec: DefaultChartPeriodSec,
		ChartMetric:    ChartMetricTraffic,
	}
}

// Clone returns a deep copy of w.
func (w WorkspaceSettings) Clone() WorkspaceSettings {
	cp := w
	cp.Dock = w.Dock.Clone()
	return cp
}

// NormalizeAndValidate repairs window geometry, dock layout, and chart preferences.
func (w *WorkspaceSettings) NormalizeAndValidate() error {
	if w == nil {
		return nil
	}
	w.Window.Normalize()
	w.Dock.NormalizeAndRepair()
	if w.SidebarWidthDp <= 0 {
		w.SidebarWidthDp = DefaultSidebarWidthDp
	} else if w.SidebarWidthDp < MinSidebarWidthDp {
		w.SidebarWidthDp = MinSidebarWidthDp
	} else if w.SidebarWidthDp > MaxSidebarWidthDp {
		w.SidebarWidthDp = MaxSidebarWidthDp
	}
	if w.ChartPeriodSec <= 0 {
		w.ChartPeriodSec = DefaultChartPeriodSec
	} else if w.ChartPeriodSec > 86400 {
		w.ChartPeriodSec = 86400
	}
	metric := strings.ToLower(strings.TrimSpace(w.ChartMetric))
	if metric == "" {
		metric = ChartMetricTraffic
	}
	switch metric {
	case ChartMetricTraffic, ChartMetricStreams:
		w.ChartMetric = metric
	default:
		return fmt.Errorf("%w: %q", ErrInvalidChartMetric, w.ChartMetric)
	}
	return nil
}

// ShorohSettings persists mascot visibility, motion, interactivity, and custom placement
// matching design-handoff/layout/settings.svg.
type ShorohSettings struct {
	Enabled           bool    `json:"enabled"`
	RoamOutsideHeader bool    `json:"roam_outside_header"`
	CursorReaction    bool    `json:"cursor_reaction"`
	ReducedMotion     bool    `json:"reduced_motion"`
	AutonomousFreq    string  `json:"autonomous_freq"`
	PosX              float32 `json:"pos_x,omitempty"`
	PosY              float32 `json:"pos_y,omitempty"`
	HasCustomPos      bool    `json:"has_custom_pos,omitempty"`
}

// DefaultShorohSettings returns the default Shoroh mascot preferences.
func DefaultShorohSettings() ShorohSettings {
	return ShorohSettings{
		Enabled:           true,
		RoamOutsideHeader: true,
		CursorReaction:    true,
		ReducedMotion:     false,
		AutonomousFreq:    ShorohFreqSometimes,
	}
}

// ResetPosition clears any dragged mascot coordinates ("Вернуть на место").
func (sh *ShorohSettings) ResetPosition() {
	if sh == nil {
		return
	}
	sh.PosX = 0
	sh.PosY = 0
	sh.HasCustomPos = false
}

// NormalizeAndValidate validates autonomous frequency and sanitizes coordinates.
func (sh *ShorohSettings) NormalizeAndValidate() error {
	if sh == nil {
		return nil
	}
	freq := strings.ToLower(strings.TrimSpace(sh.AutonomousFreq))
	if freq == "" {
		freq = ShorohFreqSometimes
	}
	switch freq {
	case ShorohFreqNever, ShorohFreqRarely, ShorohFreqSometimes, ShorohFreqOften:
		sh.AutonomousFreq = freq
	default:
		return fmt.Errorf("%w: %q", ErrInvalidShorohFreq, sh.AutonomousFreq)
	}

	if !sh.HasCustomPos ||
		math.IsNaN(float64(sh.PosX)) || math.IsInf(float64(sh.PosX), 0) ||
		math.IsNaN(float64(sh.PosY)) || math.IsInf(float64(sh.PosY), 0) {
		sh.ResetPosition()
	}
	return nil
}
