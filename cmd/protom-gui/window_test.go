package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// fakeBackend implements only what windowHost and gui.NewUI touch; any other
// gui.Backend method would panic on the nil embedded interface.
type fakeBackend struct {
	gui.Backend
	mu      sync.Mutex
	prefs   settings.Settings
	stopped int
	closed  int
}

func (f *fakeBackend) GetSettings() settings.Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prefs.Clone()
}
func (f *fakeBackend) SetOnAsyncUpdate(func())            {}
func (f *fakeBackend) ListProfiles() []gui.ProfileSummary { return nil }
func (f *fakeBackend) Snapshot() core.Snapshot            { return core.Snapshot{State: core.StateIdle} }
func (f *fakeBackend) Subscribe() (<-chan core.Event, func()) {
	return make(chan core.Event), func() {}
}
func (f *fakeBackend) StopSession(context.Context) error {
	f.mu.Lock()
	f.stopped++
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) Close() error {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	return nil
}

func newTestHost(t *testing.T, prefs settings.Settings) (*windowHost, *fakeBackend) {
	t.Helper()
	fb := &fakeBackend{prefs: prefs}
	h := newWindowHost(context.Background(), fb)
	ui, err := gui.NewUI(fb, h.invalidate)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	h.ui = ui
	return h, fb
}

func TestWindowCloseWithoutTrayQuitsCleanlyOnce(t *testing.T) {
	h, fb := newTestHost(t, settings.Default())
	h.windowDestroyed(nil, nil)
	select {
	case code := <-h.quitCh:
		if code != 0 {
			t.Fatalf("exit code = %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("closing the window without a tray must quit")
	}
	h.quit(1) // idempotent
	h.windowDestroyed(nil, nil)
	if fb.stopped != 1 || fb.closed != 1 {
		t.Fatalf("session stop/close must run exactly once, got stop=%d close=%d", fb.stopped, fb.closed)
	}
	select {
	case code := <-h.quitCh:
		t.Fatalf("unexpected second quit (code %d)", code)
	default:
	}
}

func TestWindowCloseMinimizesToTrayAndKeepsSession(t *testing.T) {
	prefs := settings.Default()
	prefs.MinimizeToTray = true
	h, fb := newTestHost(t, prefs)
	h.tray = &platform.Tray{} // presence only; never driven in this test
	h.ui.SetTrayAvailable(true)

	h.windowDestroyed(nil, nil)
	select {
	case code := <-h.quitCh:
		t.Fatalf("window close with tray + MinimizeToTray must hide, not quit (code %d)", code)
	case <-time.After(100 * time.Millisecond):
	}
	if fb.stopped != 0 || fb.closed != 0 {
		t.Fatalf("hiding to tray must keep the VPN session running (stop=%d close=%d)", fb.stopped, fb.closed)
	}

	// Preference off: closing quits even with a tray.
	fb.mu.Lock()
	fb.prefs.MinimizeToTray = false
	fb.mu.Unlock()
	h.mu.Lock()
	h.tray = nil // avoid closing the zero-value tray in quit
	h.mu.Unlock()
	h.windowDestroyed(nil, nil)
	select {
	case <-h.quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected quit when MinimizeToTray is disabled")
	}
}

func TestInvalidateNeverBlocksWithoutWindow(t *testing.T) {
	h, _ := newTestHost(t, settings.Default())
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			h.invalidate()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("invalidate blocked")
	}
}

func TestWindowHostAppliesSavedLightThemeBeforeFirstFrame(t *testing.T) {
	prefs := settings.Default()
	prefs.Theme = settings.ThemeLight
	h, _ := newTestHost(t, prefs)
	pal := h.ui.Palette()
	if !pal.IsLight || pal.Bg != theme.LightPalette().Bg {
		t.Fatalf("expected light palette before first frame, got %+v", pal.ID)
	}
	// Switching theme without an open window must never panic or block.
	h.applyThemeToWindow(theme.DarkPalette())
	h.applyThemeToWindow(theme.LightPalette())
}
