package gui

import (
	"encoding/json"
	"image"
	"math"
	"slices"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/internal/gui/theme"
)

// PanelID is the permanent identifier for each Overview monitoring panel (D2).
type PanelID string

const (
	dockWorkspace    PanelID = "workspace" // Runtime drop target for a split across the whole workspace.
	PanelCharts      PanelID = "charts"
	PanelStats       PanelID = "stats"
	PanelConnections PanelID = "connections"
	PanelLogs        PanelID = "logs"
)

var allPanelIDs = []PanelID{PanelCharts, PanelStats, PanelConnections, PanelLogs}

// DockDropZone identifies where a dragged panel will land relative to a target leaf.
type DockDropZone uint8

const (
	DropNone DockDropZone = iota
	DropCenter
	DropLeft
	DropRight
	DropTop
	DropBottom
)

// DockNode is a binary split or tabbed leaf in the Overview monitoring workspace.
type DockNode struct {
	ID string `json:"id,omitempty"`

	// Split node fields (when Split == true).
	Split        bool      `json:"split,omitempty"`
	Vertical     bool      `json:"vertical,omitempty"` // true = top/bottom, false = left/right
	Ratio        float32   `json:"ratio,omitempty"`    // 0.15 .. 0.85
	DefaultRatio float32   `json:"default_ratio,omitempty"`
	First        *DockNode `json:"first,omitempty"`
	Second       *DockNode `json:"second,omitempty"`

	// Leaf node fields (when Split == false).
	Panels    []PanelID `json:"panels,omitempty"`
	ActiveTab int       `json:"active_tab,omitempty"`
}

// DockLayout holds the full persisted workspace layout plus runtime drag/maximize state.
type DockLayout struct {
	Root   *DockNode `json:"root"`
	Hidden []PanelID `json:"hidden,omitempty"`

	// Runtime transient state (not serialized to disk).
	Maximized PanelID `json:"-"`

	// Narrow/compact fallback active tab (does not mutate Root).
	CompactActive PanelID `json:"-"`

	// Drag-and-drop state (with smooth lift, animated drop-zone rect, and drop settle flash).
	Dragging         bool         `json:"-"`
	DragPanel        PanelID      `json:"-"`
	DragPos          f32.Point    `json:"-"`
	DragStartedAt    time.Time    `json:"-"`
	HoverTarget      PanelID      `json:"-"`
	HoverZone        DockDropZone `json:"-"`
	animPreviewValid bool         `json:"-"`
	animPreviewMin   f32.Point    `json:"-"`
	animPreviewMax   f32.Point    `json:"-"`
	animPreviewLast  time.Time    `json:"-"`
	DropFlashPanel   PanelID      `json:"-"`
	DropFlashAt      time.Time    `json:"-"`

	// Runtime per-node widget/pointer state keyed by node ID.
	splitState map[string]*dockSplitterState `json:"-"`
	leafRects  map[PanelID]image.Rectangle   `json:"-"`
	gripTags   map[PanelID]*dockGripState    `json:"-"`
	tabClicks  map[PanelID]*widget.Clickable `json:"-"`
	menuOpen   PanelID                       `json:"-"`
	ctxOpen    bool                          `json:"-"`
	ctxPos     image.Point                   `json:"-"`
}

type dockSplitterState struct {
	tag        struct{}
	dragging   bool
	lastClick  time.Time
	dragOrigin f32.Point
	startRatio float32
	hovered    bool
}

type dockGripState struct {
	origin  image.Point
	tag     struct{}
	pressed bool
}

// DefaultDockLayout constructs the exact 4-panel default workspace from desktop.png:
// Top pair: Charts (740) / Statistics (400) at height 326 (~51.7%)
// Bottom pair: Connections (570) / Logs (570) at height 304 (~48.3%)
func DefaultDockLayout() *DockLayout {
	dl := &DockLayout{
		Root: &DockNode{
			ID:           "root-v",
			Split:        true,
			Vertical:     true,
			Ratio:        0.517,
			DefaultRatio: 0.517,
			First: &DockNode{
				ID:           "top-h",
				Split:        true,
				Vertical:     false,
				Ratio:        0.649,
				DefaultRatio: 0.649,
				First: &DockNode{
					ID:     "leaf-charts",
					Panels: []PanelID{PanelCharts},
				},
				Second: &DockNode{
					ID:     "leaf-stats",
					Panels: []PanelID{PanelStats},
				},
			},
			Second: &DockNode{
				ID:           "bot-h",
				Split:        true,
				Vertical:     false,
				Ratio:        0.50,
				DefaultRatio: 0.50,
				First: &DockNode{
					ID:     "leaf-conns",
					Panels: []PanelID{PanelConnections},
				},
				Second: &DockNode{
					ID:     "leaf-logs",
					Panels: []PanelID{PanelLogs},
				},
			},
		},
		CompactActive: PanelCharts,
	}
	dl.ensureMaps()
	return dl
}

func (d *DockLayout) ensureMaps() {
	if d.splitState == nil {
		d.splitState = make(map[string]*dockSplitterState)
	}
	if d.leafRects == nil {
		d.leafRects = make(map[PanelID]image.Rectangle)
	}
	if d.gripTags == nil {
		d.gripTags = make(map[PanelID]*dockGripState)
	}
	if d.tabClicks == nil {
		d.tabClicks = make(map[PanelID]*widget.Clickable)
	}
	for _, pid := range allPanelIDs {
		if _, ok := d.gripTags[pid]; !ok {
			d.gripTags[pid] = &dockGripState{}
		}
		if _, ok := d.tabClicks[pid]; !ok {
			d.tabClicks[pid] = &widget.Clickable{}
		}
	}
	if d.CompactActive == "" {
		d.CompactActive = PanelCharts
	}
}

// MarshalJSONString serializes the dock layout tree cleanly for settings persistence.
func (d *DockLayout) MarshalJSONString() string {
	if d == nil {
		return ""
	}
	b, err := json.Marshal(d)
	if err != nil {
		return ""
	}
	return string(b)
}

// ParseDockLayout restores a persisted JSON dock layout and validates/repairs
// it so corrupted data or missing panels can never break the workspace.
func ParseDockLayout(raw string) *DockLayout {
	if raw == "" {
		return DefaultDockLayout()
	}
	var dl DockLayout
	if err := json.Unmarshal([]byte(raw), &dl); err != nil {
		return DefaultDockLayout()
	}
	dl.ValidateAndRepair()
	return &dl
}

// Reset restores the standard 4-panel layout and unhides all panels.
func (d *DockLayout) Reset() {
	def := DefaultDockLayout()
	d.Root = def.Root
	d.Hidden = nil
	d.Maximized = ""
	d.CancelDrag()
	d.menuOpen = ""
	d.ctxOpen = false
	d.ensureMaps()
}

// ValidateAndRepair ensures every known PanelID appears at most once across
// Root and Hidden, clamps split ratios, prunes empty branches, and guarantees
// no panel is ever lost.
func (d *DockLayout) ValidateAndRepair() {
	d.ensureMaps()
	seen := make(map[PanelID]bool)
	idCounter := 0
	var clean func(n *DockNode) *DockNode
	clean = func(n *DockNode) *DockNode {
		if n == nil {
			return nil
		}
		if n.ID == "" {
			idCounter++
			n.ID = string(rune('a'+idCounter%26)) + "-node"
		}
		if n.Split {
			n.First = clean(n.First)
			n.Second = clean(n.Second)
			if n.First == nil {
				return n.Second
			}
			if n.Second == nil {
				return n.First
			}
			if n.DefaultRatio < 0.15 || n.DefaultRatio > 0.85 {
				n.DefaultRatio = 0.5
			}
			n.Ratio = clampFloat32(n.Ratio, 0.15, 0.85)
			return n
		}
		var kept []PanelID
		for _, p := range n.Panels {
			if isKnownPanel(p) && !seen[p] {
				seen[p] = true
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			return nil
		}
		n.Panels = kept
		if n.ActiveTab < 0 || n.ActiveTab >= len(n.Panels) {
			n.ActiveTab = 0
		}
		return n
	}

	d.Root = clean(d.Root)

	var cleanHidden []PanelID
	for _, p := range d.Hidden {
		if isKnownPanel(p) && !seen[p] {
			seen[p] = true
			cleanHidden = append(cleanHidden, p)
		}
	}
	d.Hidden = cleanHidden

	// Any missing panel gets appended back so no panel is ever lost after corruption.
	for _, p := range allPanelIDs {
		if !seen[p] {
			d.restorePanelIntoTree(p)
			seen[p] = true
		}
	}
	if d.Maximized != "" && d.IsHidden(d.Maximized) {
		d.Maximized = ""
	}
}

func isKnownPanel(p PanelID) bool {
	return slices.Contains(allPanelIDs, p)
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// IsHidden reports whether panel p is currently hidden.
func (d *DockLayout) IsHidden(p PanelID) bool {
	return slices.Contains(d.Hidden, p)
}

// VisiblePanels returns all panels currently present in the dock tree.
func (d *DockLayout) VisiblePanels() []PanelID {
	var out []PanelID
	var walk func(n *DockNode)
	walk = func(n *DockNode) {
		if n == nil {
			return
		}
		if n.Split {
			walk(n.First)
			walk(n.Second)
			return
		}
		out = append(out, n.Panels...)
	}
	walk(d.Root)
	return out
}

// HidePanel removes panel p from the dock tree and adds it to Hidden.
func (d *DockLayout) HidePanel(p PanelID) bool {
	if !isKnownPanel(p) || d.IsHidden(p) {
		return false
	}
	d.Root = removePanelFromNode(d.Root, p)
	d.Hidden = append(d.Hidden, p)
	if d.Maximized == p {
		d.Maximized = ""
	}
	if d.menuOpen == p {
		d.menuOpen = ""
	}
	return true
}

// ShowPanel restores a hidden panel p back into the dock tree.
func (d *DockLayout) ShowPanel(p PanelID) bool {
	idx := slices.Index(d.Hidden, p)
	if idx < 0 {
		return false
	}
	d.Hidden = append(d.Hidden[:idx], d.Hidden[idx+1:]...)
	d.restorePanelIntoTree(p)
	return true
}

// ShowAllPanels restores all hidden panels.
func (d *DockLayout) ShowAllPanels() bool {
	if len(d.Hidden) == 0 {
		return false
	}
	hidden := append([]PanelID(nil), d.Hidden...)
	d.Hidden = nil
	for _, p := range hidden {
		d.restorePanelIntoTree(p)
	}
	return true
}

func (d *DockLayout) restorePanelIntoTree(p PanelID) {
	if d.Root == nil {
		d.Root = &DockNode{ID: "leaf-" + string(p), Panels: []PanelID{p}}
		return
	}
	// Split the root gently on the right/bottom so restored panel is immediately visible.
	d.Root = &DockNode{
		ID:           "split-restore-" + string(p),
		Split:        true,
		Vertical:     false,
		Ratio:        0.60,
		DefaultRatio: 0.60,
		First:        d.Root,
		Second:       &DockNode{ID: "leaf-" + string(p), Panels: []PanelID{p}},
	}
}

// ToggleMaximize toggles maximizing panel p across the entire workspace.
func (d *DockLayout) ToggleMaximize(p PanelID) {
	if d.Maximized == p {
		d.Maximized = ""
	} else if !d.IsHidden(p) {
		d.Maximized = p
	}
	d.menuOpen = ""
}

// FocusPanel ensures panel p is visible, unmaximized if needed, and selected as active tab.
func (d *DockLayout) FocusPanel(p PanelID) {
	if d.IsHidden(p) {
		d.ShowPanel(p)
	}
	if d.Maximized != "" && d.Maximized != p {
		d.Maximized = ""
	}
	d.CompactActive = p
	var walk func(n *DockNode)
	walk = func(n *DockNode) {
		if n == nil {
			return
		}
		if n.Split {
			walk(n.First)
			walk(n.Second)
			return
		}
		if idx := slices.Index(n.Panels, p); idx >= 0 {
			n.ActiveTab = idx
		}
	}
	walk(d.Root)
}

// MovePanel relocates src relative to target according to zone (DropCenter merges into tabs;
// DropLeft/Right/Top/Bottom creates a horizontal or vertical split).
func (d *DockLayout) MovePanel(src, target PanelID, zone DockDropZone) bool {
	if !isKnownPanel(src) || src == target || zone == DropNone || zone > DropBottom {
		return false
	}
	if target == dockWorkspace {
		if zone == DropCenter || len(d.VisiblePanels()) < 2 {
			return false
		}
	} else if !isKnownPanel(target) {
		return false
	}
	if d.IsHidden(src) || d.IsHidden(target) {
		return false
	}
	// If src and target are already in the exact same leaf and zone == DropCenter, nothing to do.
	if zone == DropCenter && d.sameLeaf(src, target) {
		return false
	}

	d.Root = removePanelFromNode(d.Root, src)
	inserted := false
	var insert func(n *DockNode) *DockNode
	insert = func(n *DockNode) *DockNode {
		if n == nil {
			return nil
		}
		if target != dockWorkspace && n.Split {
			n.First = insert(n.First)
			n.Second = insert(n.Second)
			return n
		}
		if target != dockWorkspace && !slices.Contains(n.Panels, target) {
			return n
		}
		inserted = true
		if zone == DropCenter {
			n.Panels = append(n.Panels, src)
			n.ActiveTab = len(n.Panels) - 1
			return n
		}
		newLeaf := &DockNode{ID: "leaf-" + string(src), Panels: []PanelID{src}}
		vertical := zone == DropTop || zone == DropBottom
		first, second := n, newLeaf
		if zone == DropLeft || zone == DropTop {
			first, second = newLeaf, n
		}
		return &DockNode{
			ID:           "split-" + string(src) + "-" + string(target),
			Split:        true,
			Vertical:     vertical,
			Ratio:        0.5,
			DefaultRatio: 0.5,
			First:        first,
			Second:       second,
		}
	}
	d.Root = insert(d.Root)
	if !inserted {
		d.restorePanelIntoTree(src)
	}
	d.Maximized = ""
	d.menuOpen = ""
	return true
}

func (d *DockLayout) sameLeaf(a, b PanelID) bool {
	found := false
	var walk func(n *DockNode)
	walk = func(n *DockNode) {
		if n == nil || found {
			return
		}
		if n.Split {
			walk(n.First)
			walk(n.Second)
			return
		}
		if slices.Contains(n.Panels, a) && slices.Contains(n.Panels, b) {
			found = true
		}
	}
	walk(d.Root)
	return found
}

func removePanelFromNode(n *DockNode, p PanelID) *DockNode {
	if n == nil {
		return nil
	}
	if n.Split {
		n.First = removePanelFromNode(n.First, p)
		n.Second = removePanelFromNode(n.Second, p)
		if n.First == nil {
			return n.Second
		}
		if n.Second == nil {
			return n.First
		}
		return n
	}
	idx := slices.Index(n.Panels, p)
	if idx < 0 {
		return n
	}
	n.Panels = append(n.Panels[:idx], n.Panels[idx+1:]...)
	if len(n.Panels) == 0 {
		return nil
	}
	if n.ActiveTab >= len(n.Panels) {
		n.ActiveTab = len(n.Panels) - 1
	}
	return n
}

// CancelDrag aborts an active panel drag (e.g. on Escape).
func (d *DockLayout) CancelDrag() {
	for _, grip := range d.gripTags {
		grip.pressed = false
	}
	d.Dragging = false
	d.DragPanel = ""
	d.HoverTarget = ""
	d.HoverZone = DropNone
	d.animPreviewValid = false
}

// ShouldUseCompactTabs reports whether available workspace bounds are too small
// to render splits comfortably, temporarily collapsing to tabs without mutating Root.
func (d *DockLayout) ShouldUseCompactTabs(gtx layout.Context, area image.Point) bool {
	if d.Root == nil || !d.Root.Split {
		return false
	}
	minW := gtx.Dp(620)
	minH := gtx.Dp(420)
	return area.X < minW || area.Y < minH
}

// computeDropZone calculates whether pointer pos inside rect targets the center
// (merge into tabs) or one of the 4 edges (split H/V).
func computeDropZone(r image.Rectangle, pos f32.Point) DockDropZone {
	if r.Empty() {
		return DropNone
	}
	fx := (pos.X - float32(r.Min.X)) / float32(r.Dx())
	fy := (pos.Y - float32(r.Min.Y)) / float32(r.Dy())
	if fx < 0 || fx > 1 || fy < 0 || fy > 1 {
		return DropNone
	}
	const edge = 0.27
	if fx >= edge && fx <= 1-edge && fy >= edge && fy <= 1-edge {
		return DropCenter
	}
	dLeft := fx
	dRight := 1 - fx
	dTop := fy
	dBottom := 1 - fy
	best := dLeft
	zone := DropLeft
	if dRight < best {
		best = dRight
		zone = DropRight
	}
	if dTop < best {
		best = dTop
		zone = DropTop
	}
	if dBottom < best {
		zone = DropBottom
	}
	return zone
}

// splitRects is shared by the layout and the preview, including gap and rounding.
func (n *DockNode) splitRects(r image.Rectangle, gap int) (a, divider, b image.Rectangle) {
	a, divider, b = r, r, r
	ratio := float64(clampFloat32(n.Ratio, 0.18, 0.82))
	if n.Vertical {
		a.Max.Y = r.Min.Y + int(math.Round(float64(max(2, r.Dy()-gap))*ratio))
		divider.Min.Y, divider.Max.Y = a.Max.Y, a.Max.Y+gap
		b.Min.Y = divider.Max.Y
	} else {
		a.Max.X = r.Min.X + int(math.Round(float64(max(2, r.Dx()-gap))*ratio))
		divider.Min.X, divider.Max.X = a.Max.X, a.Max.X+gap
		b.Min.X = divider.Max.X
	}
	return
}

// A single-panel source disappears on drop. Its sibling inherits the
// enclosing rectangle, so the current target bounds may be out of date.
func (d *DockLayout) previewRect(ws image.Rectangle, gap int) image.Rectangle {
	var find func(*DockNode, image.Rectangle) image.Rectangle
	find = func(n *DockNode, r image.Rectangle) image.Rectangle {
		if n == nil {
			return image.Rectangle{}
		}
		if !n.Split {
			if slices.Contains(n.Panels, d.HoverTarget) {
				return r
			}
			return image.Rectangle{}
		}
		if !n.First.Split && len(n.First.Panels) == 1 && n.First.Panels[0] == d.DragPanel {
			return find(n.Second, r)
		}
		if !n.Second.Split && len(n.Second.Panels) == 1 && n.Second.Panels[0] == d.DragPanel {
			return find(n.First, r)
		}
		a, _, b := n.splitRects(r, gap)
		if found := find(n.First, a); !found.Empty() {
			return found
		}
		return find(n.Second, b)
	}
	r := ws
	if d.HoverTarget != dockWorkspace {
		r = find(d.Root, ws)
	}
	if r.Empty() || d.HoverZone == DropNone {
		return image.Rectangle{}
	}
	if d.HoverZone == DropCenter {
		return r.Inset(4)
	}
	split := DockNode{Vertical: d.HoverZone == DropTop || d.HoverZone == DropBottom, Ratio: 0.5}
	a, _, b := split.splitRects(r, gap)
	if d.HoverZone == DropLeft || d.HoverZone == DropTop {
		return a
	}
	return b
}

func (d *DockLayout) splitterFor(id string) *dockSplitterState {
	d.ensureMaps()
	st, ok := d.splitState[id]
	if !ok {
		st = &dockSplitterState{}
		d.splitState[id] = st
	}
	return st
}

// layoutSplitter renders and handles pointer dragging & double-click reset for
// one split divider (>= 8dp hit area, 12dp gap, visible pill handle).
func (d *DockLayout) layoutSplitter(
	gtx layout.Context,
	pal theme.Palette,
	node *DockNode,
	splitterRect image.Rectangle,
	parentRect image.Rectangle,
) (changed bool) {
	st := d.splitterFor(node.ID)

	// Hit area is at least 8dp (our gap is 12dp so the whole 12dp gap is comfortable).
	area := clip.Rect(splitterRect).Push(gtx.Ops)
	if node.Vertical {
		pointer.CursorRowResize.Add(gtx.Ops)
	} else {
		pointer.CursorColResize.Add(gtx.Ops)
	}
	event.Op(gtx.Ops, &st.tag)
	area.Pop()

	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &st.tag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave,
		})
		if !ok {
			break
		}
		pe, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch pe.Kind {
		case pointer.Enter:
			st.hovered = true
		case pointer.Leave:
			st.hovered = false
		case pointer.Press:
			if pe.Buttons.Contain(pointer.ButtonPrimary) {
				if !st.lastClick.IsZero() && gtx.Now.Sub(st.lastClick) <= 400*time.Millisecond {
					st.lastClick = time.Time{}
					def := node.DefaultRatio
					if def < 0.15 || def > 0.85 {
						def = 0.5
					}
					if math.Abs(float64(node.Ratio-def)) > 0.001 {
						node.Ratio = def
						changed = true
					}
					st.dragging = false
				} else {
					st.lastClick = gtx.Now
					st.dragging = true
					st.dragOrigin = pe.Position
					st.startRatio = node.Ratio
				}
			}
		case pointer.Drag:
			if st.dragging {
				var delta, span float32
				if node.Vertical {
					delta = pe.Position.Y - st.dragOrigin.Y
					span = float32(max(1, parentRect.Dy()))
				} else {
					delta = pe.Position.X - st.dragOrigin.X
					span = float32(max(1, parentRect.Dx()))
				}
				next := clampFloat32(st.startRatio+delta/span, 0.18, 0.82)
				if math.Abs(float64(next-node.Ratio)) > 0.001 {
					node.Ratio = next
					changed = true
				}
			}
		case pointer.Release, pointer.Cancel:
			st.dragging = false
		}
	}

	// Draw visible subtle pill handle bound to pal.
	handleCol := pal.Edge
	if st.dragging {
		handleCol = pal.Accent
	} else if st.hovered {
		handleCol = pal.Muted
	}
	cx := (splitterRect.Min.X + splitterRect.Max.X) / 2
	cy := (splitterRect.Min.Y + splitterRect.Max.Y) / 2
	if node.Vertical {
		hw := gtx.Dp(36)
		hh := max(3, gtx.Dp(4))
		fillRRect(gtx.Ops, image.Rect(cx-hw/2, cy-hh/2, cx+hw/2, cy+hh/2), hh/2, handleCol)
	} else {
		hw := max(3, gtx.Dp(4))
		hh := gtx.Dp(36)
		fillRRect(gtx.Ops, image.Rect(cx-hw/2, cy-hh/2, cx+hw/2, cy+hh/2), hw/2, handleCol)
	}
	return changed
}
