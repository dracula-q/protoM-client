package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/io/system"
	"gioui.org/op"

	"github.com/dracula-q/protoM-client/internal/gui"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// trayStartTimeout bounds how long a "-minimized" launch waits for a tray
// host before falling back to showing the window.
const trayStartTimeout = 3 * time.Second

// windowHost owns the (re)creatable Gio window, the optional system tray and
// the process lifetime. The UI state lives in gui.UI and survives the window
// being hidden to the tray and re-opened.
type windowHost struct {
	ctx     context.Context
	backend gui.Backend
	ui      *gui.UI

	mu       sync.Mutex
	win      *app.Window
	winView  platformWindowHandle
	tray     *platform.Tray
	quitting bool

	trayRefresh chan struct{}
	quitCh      chan int
	quitOnce    sync.Once
	restartArgs []string
	exePath     string
}

func newWindowHost(ctx context.Context, backend gui.Backend) *windowHost {
	exe, _ := os.Executable()
	return &windowHost{
		ctx:         ctx,
		backend:     backend,
		trayRefresh: make(chan struct{}, 1),
		quitCh:      make(chan int, 1),
		exePath:     exe,
	}
}

// invalidate repaints the visible window (if any) and schedules a tray
// refresh. It never blocks and is safe from any goroutine, including from
// inside a Gio frame.
func (h *windowHost) invalidate() {
	h.mu.Lock()
	w := h.win
	h.mu.Unlock()
	if w != nil {
		w.Invalidate()
	}
	select {
	case h.trayRefresh <- struct{}{}:
	default:
	}
}

// run wires the UI, tray, event pumps and auto-connect, then blocks until
// the user quits or ctx is cancelled. It returns the process exit code.
func (h *windowHost) run(startMinimized bool) int {
	ui, err := gui.NewUI(h.backend, h.invalidate)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", profiles.RedactError(err))
		_ = h.backend.Close()
		return 1
	}
	h.ui = ui
	ui.SetOnLanguageChanged(func(gui.Lang) { h.invalidate() })
	ui.SetOnThemeChanged(h.applyThemeToWindow)
	ui.SetOnRestart(h.restart)

	// Session lifecycle events repaint the window and the tray icon.
	evCh, unsub := h.backend.Subscribe()
	defer unsub()
	go func() {
		for {
			select {
			case <-h.ctx.Done():
				return
			case _, ok := <-evCh:
				if !ok {
					return
				}
				h.invalidate()
			}
		}
	}()

	// System tray: created asynchronously so a missing or slow tray host can
	// never delay or fail startup.
	trayReady := make(chan bool, 1)
	go h.startTray(trayReady)
	go h.trayLoop()

	// Restore + auto-connect (non-blocking: StartSession runs in background).
	ui.AutoConnectOnLaunch()

	showNow := true
	if startMinimized {
		select {
		case ok := <-trayReady:
			showNow = !ok
		case <-time.After(trayStartTimeout):
		}
	}
	if showNow {
		h.show()
	}

	select {
	case code := <-h.quitCh:
		return code
	case <-h.ctx.Done():
		h.quit(0)
		return <-h.quitCh
	}
}

func (h *windowHost) startTray(ready chan<- bool) {
	t, err := platform.NewTray(platform.TrayConfig{
		AppID:        appID,
		Title:        theme.WindowTitle,
		InitialState: h.ui.TrayState(),
		OnShow:       h.show,
		OnToggleConnect: func() {
			// Without a profile, Connect opens the Profiles sheet: show it.
			if h.ui.ActiveProfileID() == "" {
				h.show()
			}
			h.ui.ToggleConnect()
		},
		OnSelectMode: h.ui.SelectModeByName,
		OnQuit:       func() { h.quit(0) },
	})
	if err != nil || t == nil {
		// Degrade gracefully: no tray means closing the window quits.
		if err != nil {
			fmt.Fprintf(os.Stderr, "protom: system tray unavailable: %s\n", profiles.RedactError(err))
		}
		ready <- false
		return
	}
	h.mu.Lock()
	if h.quitting {
		h.mu.Unlock()
		_ = t.Close()
		ready <- false
		return
	}
	h.tray = t
	h.mu.Unlock()
	h.ui.SetTrayAvailable(true)
	h.invalidate()
	ready <- true
}

// trayLoop pushes localized tray state whenever the UI or session changes.
func (h *windowHost) trayLoop() {
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-h.trayRefresh:
		}
		h.mu.Lock()
		t := h.tray
		h.mu.Unlock()
		if t == nil {
			continue
		}
		t.Update(h.ui.TrayState())
	}
}

// show opens the window, or raises it when it is already open.
func (h *windowHost) show() {
	h.mu.Lock()
	if h.quitting {
		h.mu.Unlock()
		return
	}
	if w := h.win; w != nil {
		h.mu.Unlock()
		w.Perform(system.ActionRaise)
		w.Invalidate()
		return
	}
	w := new(app.Window)
	h.win = w
	h.mu.Unlock()
	go h.runWindow(w)
}

// applyThemeToWindow syncs Gio window status/navigation colors and platform
// DWM chrome attributes dynamically when the user switches Dark/Light theme.
func (h *windowHost) applyThemeToWindow(pal theme.Palette) {
	h.mu.Lock()
	w := h.win
	vh := h.winView
	h.mu.Unlock()
	if w != nil {
		w.Option(
			app.StatusColor(pal.Bg),
			app.NavigationColor(pal.Bg),
		)
		w.Invalidate()
	}
	applyPlatformWindowTheme(vh, pal)
}

// runWindow pumps frames for one native window until it is destroyed.
func (h *windowHost) runWindow(w *app.Window) {
	// Apply persisted theme palette BEFORE the first frame (zero dark flash in light mode!).
	initPal := h.ui.Palette()
	w.Option(
		app.Title(theme.WindowTitle),
		app.Decorated(false),
		app.Size(gui.DefaultWindowWidth, gui.DefaultWindowHeight),
		app.MinSize(gui.MinWindowWidth, gui.MinWindowHeight),
		app.StatusColor(initPal.Bg),
		app.NavigationColor(initPal.Bg),
	)
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.ConfigEvent:
			h.ui.SetWindowConfig(e.Config)
		case app.ViewEvent:
			vh := capturePlatformWindowHandle(e)
			h.mu.Lock()
			h.winView = vh
			h.mu.Unlock()
			h.ui.SetParentWindowHandle(vh.parentWindow, vh.hwnd)
			applyPlatformWindowTheme(vh, h.ui.Palette())
		case app.DestroyEvent:
			h.mu.Lock()
			if h.win == w {
				h.winView = platformWindowHandle{}
			}
			h.mu.Unlock()
			h.ui.SetParentWindowHandle("", 0)
			h.windowDestroyed(w, e.Err)
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			h.ui.Layout(gtx)
			if acts := h.ui.DrainWindowActions(); acts != 0 {
				w.Perform(acts)
			}
			e.Frame(gtx.Ops)
		}
	}
}

// windowDestroyed decides between hiding to the tray (session keeps
// running) and quitting.
func (h *windowHost) windowDestroyed(w *app.Window, err error) {
	h.mu.Lock()
	if h.win == w {
		h.win = nil
	}
	quitting := h.quitting
	hasTray := h.tray != nil
	h.mu.Unlock()
	if quitting {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", profiles.RedactError(err))
		h.quit(1)
		return
	}
	if hasTray && h.ui.MinimizeToTray() {
		return // hidden to tray; "Open protoM" re-creates the window
	}
	h.quit(0)
}

// quit stops the session, removes the tray, closes the window and reports
// the exit code to run. Safe to call repeatedly from any goroutine.
func (h *windowHost) quit(code int) {
	h.quitOnce.Do(func() {
		h.mu.Lock()
		h.quitting = true
		w, t := h.win, h.tray
		h.tray = nil
		h.mu.Unlock()

		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = h.backend.StopSession(sctx)
		cancel()
		_ = h.backend.Close()
		if t != nil {
			_ = t.Close()
		}
		if w != nil {
			w.Perform(system.ActionClose)
		}
		h.quitCh <- code
	})
}

// restart relaunches the (freshly updated) executable with the same
// arguments after a clean shutdown.
func (h *windowHost) restart() {
	exe := h.exePath
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: restart: %s\n", profiles.RedactError(err))
			return
		}
	}
	h.quitOnce.Do(func() {
		h.mu.Lock()
		h.quitting = true
		w, t := h.win, h.tray
		h.tray = nil
		h.mu.Unlock()

		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = h.backend.StopSession(sctx)
		cancel()
		_ = h.backend.Close()
		if t != nil {
			_ = t.Close()
		}
		cmd := exec.Command(exe, h.restartArgs...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		code := 0
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "error: restart: %s\n", profiles.RedactError(err))
			code = 1
		}
		if w != nil {
			w.Perform(system.ActionClose)
		}
		h.quitCh <- code
	})
}
