package platform

import (
	"fmt"
	"math"
	"strings"
	"sync"
)

// TrayStatus represents the visual icon and status state shown in the OS tray.
type TrayStatus string

const (
	TrayStatusDisconnected TrayStatus = "disconnected"
	TrayStatusConnecting   TrayStatus = "connecting"
	TrayStatusConnected    TrayStatus = "connected"
	TrayStatusKillSwitch   TrayStatus = "killswitch"
)

// Tray routing mode identifiers (matching settings.SelectedMode).
const (
	TrayModeLocal       = "local"
	TrayModeSystemProxy = "system-proxy"
	TrayModeTun         = "tun"
)

// Stable menu item IDs shared by Linux DBusMenu and Windows Win32 popup menus.
const (
	trayMenuRoot          int32 = 0
	trayMenuStatus        int32 = 1
	trayMenuSep1          int32 = 2
	trayMenuShow          int32 = 3
	trayMenuToggleConnect int32 = 4
	trayMenuModeSubmenu   int32 = 5
	trayMenuModeLocal     int32 = 51
	trayMenuModeSystem    int32 = 52
	trayMenuModeTun       int32 = 53
	trayMenuSep2          int32 = 6
	trayMenuQuit          int32 = 7
)

// TrayLabels holds localized strings for all system tray menu items and status
// lines. Empty fields automatically fall back to DefaultTrayLabels().
type TrayLabels struct {
	ShowHide     string
	Connect      string
	Disconnect   string
	ModeMenu     string
	ModeLocal    string
	ModeSystem   string
	ModeTun      string
	StatusPrefix string
	StatusOff    string
	StatusWait   string
	StatusOn     string
	StatusKill   string
	Quit         string
}

// DefaultTrayLabels returns default English labels for the system tray menu.
func DefaultTrayLabels() TrayLabels {
	return TrayLabels{
		ShowHide:     "Show / Hide",
		Connect:      "Connect",
		Disconnect:   "Disconnect",
		ModeMenu:     "Mode",
		ModeLocal:    "Local Proxy",
		ModeSystem:   "System Proxy",
		ModeTun:      "TUN (Full VPN)",
		StatusPrefix: "Status",
		StatusOff:    "Disconnected",
		StatusWait:   "Connecting...",
		StatusOn:     "Connected",
		StatusKill:   "Kill Switch Active",
		Quit:         "Quit",
	}
}

func (l TrayLabels) withDefaults() TrayLabels {
	d := DefaultTrayLabels()
	if l.ShowHide == "" {
		l.ShowHide = d.ShowHide
	}
	if l.Connect == "" {
		l.Connect = d.Connect
	}
	if l.Disconnect == "" {
		l.Disconnect = d.Disconnect
	}
	if l.ModeMenu == "" {
		l.ModeMenu = d.ModeMenu
	}
	if l.ModeLocal == "" {
		l.ModeLocal = d.ModeLocal
	}
	if l.ModeSystem == "" {
		l.ModeSystem = d.ModeSystem
	}
	if l.ModeTun == "" {
		l.ModeTun = d.ModeTun
	}
	if l.StatusPrefix == "" {
		l.StatusPrefix = d.StatusPrefix
	}
	if l.StatusOff == "" {
		l.StatusOff = d.StatusOff
	}
	if l.StatusWait == "" {
		l.StatusWait = d.StatusWait
	}
	if l.StatusOn == "" {
		l.StatusOn = d.StatusOn
	}
	if l.StatusKill == "" {
		l.StatusKill = d.StatusKill
	}
	if l.Quit == "" {
		l.Quit = d.Quit
	}
	return l
}

// TrayState describes the dynamic state displayed by the system tray icon,
// tooltip, and menu.
type TrayState struct {
	Status      TrayStatus
	StatusText  string // optional explicit status line override
	ProfileName string // optional active profile name
	Mode        string // "local", "system-proxy", or "tun"
	Connected   bool
	Connecting  bool
	KillSwitch  bool
	Labels      TrayLabels
}

// Normalize fills derived fields and default labels on TrayState.
func (s TrayState) Normalize() TrayState {
	out := s
	out.Labels = out.Labels.withDefaults()
	if out.Mode == "" {
		out.Mode = TrayModeLocal
	}
	switch out.Status {
	case TrayStatusDisconnected, TrayStatusConnecting, TrayStatusConnected, TrayStatusKillSwitch:
		if out.Status == TrayStatusConnected {
			out.Connected = true
		}
		if out.Status == TrayStatusConnecting {
			out.Connecting = true
		}
		if out.Status == TrayStatusKillSwitch {
			out.KillSwitch = true
		}
	default:
		switch {
		case out.KillSwitch && !out.Connected:
			out.Status = TrayStatusKillSwitch
		case out.Connected:
			out.Status = TrayStatusConnected
		case out.Connecting:
			out.Status = TrayStatusConnecting
		default:
			out.Status = TrayStatusDisconnected
		}
	}
	return out
}

// StatusLine returns the formatted status line shown in the tray menu and tooltip.
func (s TrayState) StatusLine() string {
	n := s.Normalize()
	if strings.TrimSpace(n.StatusText) != "" {
		return strings.TrimSpace(n.StatusText)
	}
	var word string
	switch n.Status {
	case TrayStatusConnected:
		word = n.Labels.StatusOn
	case TrayStatusConnecting:
		word = n.Labels.StatusWait
	case TrayStatusKillSwitch:
		word = n.Labels.StatusKill
	default:
		word = n.Labels.StatusOff
	}
	if prof := strings.TrimSpace(n.ProfileName); prof != "" {
		return fmt.Sprintf("%s: %s (%s)", n.Labels.StatusPrefix, word, prof)
	}
	return fmt.Sprintf("%s: %s", n.Labels.StatusPrefix, word)
}

// TrayConfig configures a cross-platform zero-CGO system tray icon and menu.
type TrayConfig struct {
	AppID           string
	Title           string
	InitialState    TrayState
	OnShow          func()
	OnToggleConnect func()
	OnSelectMode    func(mode string)
	OnQuit          func()
}

func (c TrayConfig) normalize() TrayConfig {
	out := c
	if strings.TrimSpace(out.AppID) == "" {
		out.AppID = "protom"
	}
	if strings.TrimSpace(out.Title) == "" {
		out.Title = "protoM"
	}
	out.InitialState = out.InitialState.Normalize()
	return out
}

// TrayMenuNode is a portable representation of a system tray menu item or submenu.
type TrayMenuNode struct {
	ID         int32
	Label      string
	Enabled    bool
	Separator  bool
	ToggleType string // "" or "radio"
	Checked    bool
	Children   []TrayMenuNode
}

// BuildTrayMenu constructs the canonical system tray menu tree for state.
func BuildTrayMenu(state TrayState) TrayMenuNode {
	n := state.Normalize()
	toggleLabel := n.Labels.Connect
	if n.Connected || n.Connecting {
		toggleLabel = n.Labels.Disconnect
	}
	return TrayMenuNode{
		ID:      trayMenuRoot,
		Enabled: true,
		Children: []TrayMenuNode{
			{
				ID:      trayMenuStatus,
				Label:   n.StatusLine(),
				Enabled: false,
			},
			{
				ID:        trayMenuSep1,
				Separator: true,
				Enabled:   true,
			},
			{
				ID:      trayMenuShow,
				Label:   n.Labels.ShowHide,
				Enabled: true,
			},
			{
				ID:      trayMenuToggleConnect,
				Label:   toggleLabel,
				Enabled: true,
			},
			{
				ID:      trayMenuModeSubmenu,
				Label:   n.Labels.ModeMenu,
				Enabled: true,
				Children: []TrayMenuNode{
					{
						ID:         trayMenuModeLocal,
						Label:      n.Labels.ModeLocal,
						Enabled:    true,
						ToggleType: "radio",
						Checked:    n.Mode == TrayModeLocal,
					},
					{
						ID:         trayMenuModeSystem,
						Label:      n.Labels.ModeSystem,
						Enabled:    true,
						ToggleType: "radio",
						Checked:    n.Mode == TrayModeSystemProxy,
					},
					{
						ID:         trayMenuModeTun,
						Label:      n.Labels.ModeTun,
						Enabled:    true,
						ToggleType: "radio",
						Checked:    n.Mode == TrayModeTun,
					},
				},
			},
			{
				ID:        trayMenuSep2,
				Separator: true,
				Enabled:   true,
			},
			{
				ID:      trayMenuQuit,
				Label:   n.Labels.Quit,
				Enabled: true,
			},
		},
	}
}

func dispatchTrayMenuAction(cfg TrayConfig, id int32) {
	switch id {
	case trayMenuShow:
		if cfg.OnShow != nil {
			go cfg.OnShow()
		}
	case trayMenuToggleConnect:
		if cfg.OnToggleConnect != nil {
			go cfg.OnToggleConnect()
		}
	case trayMenuModeLocal:
		if cfg.OnSelectMode != nil {
			go cfg.OnSelectMode(TrayModeLocal)
		}
	case trayMenuModeSystem:
		if cfg.OnSelectMode != nil {
			go cfg.OnSelectMode(TrayModeSystemProxy)
		}
	case trayMenuModeTun:
		if cfg.OnSelectMode != nil {
			go cfg.OnSelectMode(TrayModeTun)
		}
	case trayMenuQuit:
		if cfg.OnQuit != nil {
			go cfg.OnQuit()
		}
	}
}

type platformTrayBackend interface {
	update(state TrayState)
	close() error
}

// Tray manages a zero-CGO OS system tray icon and context menu.
type Tray struct {
	cfg     TrayConfig
	backend platformTrayBackend

	mu        sync.RWMutex
	state     TrayState
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

// NewTray initializes and registers the native OS system tray icon (D-Bus
// StatusNotifierItem + DBusMenu on Linux; Win32 Shell_NotifyIconW on Windows).
func NewTray(cfg TrayConfig) (*Tray, error) {
	norm := cfg.normalize()
	backend, err := newPlatformTray(norm)
	if err != nil {
		return nil, err
	}
	return &Tray{
		cfg:     norm,
		backend: backend,
		state:   norm.InitialState,
	}, nil
}

// Update updates the tray icon, tooltip, and menu items to reflect state.
func (t *Tray) Update(state TrayState) {
	norm := state.Normalize()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.state = norm
	b := t.backend
	t.mu.Unlock()

	if b != nil {
		b.update(norm)
	}
}

// State returns the latest normalized TrayState applied to this tray.
func (t *Tray) State() TrayState {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state
}

// Close removes the tray icon and releases OS resources. Safe to call multiple times.
func (t *Tray) Close() error {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.closed = true
		b := t.backend
		t.mu.Unlock()
		if b != nil {
			t.closeErr = b.close()
		}
	})
	return t.closeErr
}

// RenderTrayIconARGB32 renders a crisp square shield icon in big-endian ARGB32
// byte order ([A, R, G, B] per pixel), matching org.kde.StatusNotifierItem
// IconPixmap format.
func RenderTrayIconARGB32(status TrayStatus, size int) (width, height int, argb []byte) {
	if size <= 0 {
		size = 24
	}
	argb = make([]byte, size*size*4)
	for y := 0; y < size; y++ {
		ny := (float64(y) + 0.5) / float64(size)
		for x := 0; x < size; x++ {
			nx := (float64(x) + 0.5) / float64(size)
			a, r, g, b := sampleTrayIconPixel(status, nx, ny)
			off := (y*size + x) * 4
			argb[off+0] = a
			argb[off+1] = r
			argb[off+2] = g
			argb[off+3] = b
		}
	}
	return size, size, argb
}

// RenderTrayIconBGRA renders the tray icon in BGRA32 byte order ([B, G, R, A]),
// top-down, suitable for Windows 32-bit DIB icon bitmaps.
func RenderTrayIconBGRA(status TrayStatus, size int) (width, height int, bgra []byte) {
	w, h, argb := RenderTrayIconARGB32(status, size)
	bgra = make([]byte, len(argb))
	for i := 0; i < len(argb); i += 4 {
		bgra[i+0] = argb[i+3] // B
		bgra[i+1] = argb[i+2] // G
		bgra[i+2] = argb[i+1] // R
		bgra[i+3] = argb[i+0] // A
	}
	return w, h, bgra
}

// shieldMask returns whether normalized point (nx, ny) is inside the shield
// silhouette and its approximate inward distance from the border.
func shieldMask(nx, ny float64) (inside bool, borderDist float64) {
	if ny < 0.09 || ny > 0.92 {
		return false, 0
	}
	// Shield half-width tapers smoothly from top shoulder to bottom point.
	var halfW float64
	if ny < 0.52 {
		halfW = 0.38
	} else {
		t := (ny - 0.52) / (0.92 - 0.52)
		halfW = 0.38 * (1.0 - t*t)
	}
	dx := math.Abs(nx - 0.5)
	if dx > halfW {
		return false, 0
	}
	distTop := ny - 0.09
	distBottom := 0.92 - ny
	distSide := halfW - dx
	d := math.Min(distTop, math.Min(distBottom, distSide))
	return true, d
}

func sampleTrayIconPixel(status TrayStatus, nx, ny float64) (a, r, g, b byte) {
	inside, borderDist := shieldMask(nx, ny)
	if !inside {
		return 0, 0, 0, 0
	}

	const outlineWidth = 0.105
	switch status {
	case TrayStatusConnected:
		// Solid crisp monochrome-friendly emerald shield with white checkmark.
		if isCheckmarkPixel(nx, ny) {
			return 255, 255, 255, 255
		}
		return 255, 34, 197, 94 // #22C55E

	case TrayStatusConnecting:
		// Shield outline + three horizontal activity dots in amber.
		if borderDist < outlineWidth {
			return 255, 245, 158, 11 // #F59E0B
		}
		for _, cx := range []float64{0.34, 0.50, 0.66} {
			if math.Hypot(nx-cx, ny-0.48) < 0.065 {
				return 255, 245, 158, 11
			}
		}
		return 0, 0, 0, 0

	case TrayStatusKillSwitch:
		// Solid crimson shield with bold white exclamation mark.
		if isExclamationPixel(nx, ny) {
			return 255, 255, 255, 255
		}
		return 255, 239, 68, 68 // #EF4444

	default: // TrayStatusDisconnected
		// Clean hollow monochrome outline visible on dark and light panels.
		if borderDist < outlineWidth {
			return 235, 210, 218, 226
		}
		return 0, 0, 0, 0
	}
}

func isCheckmarkPixel(nx, ny float64) bool {
	// Segment 1: (0.31, 0.50) -> (0.45, 0.64)
	// Segment 2: (0.45, 0.64) -> (0.71, 0.34)
	if pointSegmentDist(nx, ny, 0.31, 0.50, 0.45, 0.64) < 0.055 {
		return true
	}
	if pointSegmentDist(nx, ny, 0.45, 0.64, 0.71, 0.34) < 0.055 {
		return true
	}
	return false
}

func isExclamationPixel(nx, ny float64) bool {
	// Vertical bar: x in [0.445, 0.555], y in [0.25, 0.56]
	if math.Abs(nx-0.50) <= 0.058 && ny >= 0.25 && ny <= 0.56 {
		return true
	}
	// Bottom dot: centered at (0.50, 0.69)
	return math.Hypot(nx-0.50, ny-0.69) <= 0.065
}

func pointSegmentDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / l2
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	projX := ax + t*dx
	projY := ay + t*dy
	return math.Hypot(px-projX, py-projY)
}
