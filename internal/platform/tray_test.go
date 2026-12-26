package platform

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRenderTrayIcon_AllStatesDistinctAndValid(t *testing.T) {
	statuses := []TrayStatus{
		TrayStatusDisconnected,
		TrayStatusConnecting,
		TrayStatusConnected,
		TrayStatusKillSwitch,
	}
	rendered := make(map[TrayStatus][]byte, len(statuses))
	for _, st := range statuses {
		w, h, argb := RenderTrayIconARGB32(st, 24)
		if w != 24 || h != 24 || len(argb) != 24*24*4 {
			t.Fatalf("status=%s: got %dx%d len=%d, want 24x24 len=%d", st, w, h, len(argb), 24*24*4)
		}
		opaque := 0
		for i := 0; i < len(argb); i += 4 {
			if argb[i] > 0 {
				opaque++
			}
		}
		if opaque < 30 {
			t.Fatalf("status=%s: expected visible pixels, got only %d non-transparent pixels", st, opaque)
		}
		rendered[st] = argb

		bw, bh, bgra := RenderTrayIconBGRA(st, 24)
		if bw != 24 || bh != 24 || len(bgra) != len(argb) {
			t.Fatalf("status=%s BGRA mismatch: %dx%d len=%d", st, bw, bh, len(bgra))
		}
		// Verify channel byte order swap between ARGB32 and BGRA32.
		for i := 0; i < len(argb); i += 4 {
			if bgra[i+0] != argb[i+3] || bgra[i+1] != argb[i+2] || bgra[i+2] != argb[i+1] || bgra[i+3] != argb[i+0] {
				t.Fatalf("status=%s pixel %d BGRA/ARGB channel mismatch", st, i/4)
			}
		}
	}

	// All 4 statuses must produce visually distinct bitmaps.
	for i := 0; i < len(statuses); i++ {
		for j := i + 1; j < len(statuses); j++ {
			if bytes.Equal(rendered[statuses[i]], rendered[statuses[j]]) {
				t.Fatalf("statuses %s and %s produced identical icon bitmaps", statuses[i], statuses[j])
			}
		}
	}
}

func TestBuildTrayMenu_StatesModesAndLocalization(t *testing.T) {
	// Connected TUN state with Russian labels + active profile name.
	ru := TrayLabels{
		ShowHide:     "Показать / Скрыть",
		Connect:      "Подключить",
		Disconnect:   "Отключить",
		ModeMenu:     "Режим",
		ModeLocal:    "Локальный прокси",
		ModeSystem:   "Системный прокси",
		ModeTun:      "TUN (весь трафик)",
		StatusPrefix: "Статус",
		StatusOn:     "Подключено",
		Quit:         "Выход",
	}
	root := BuildTrayMenu(TrayState{
		Connected:   true,
		ProfileName: "Helsinki-1",
		Mode:        TrayModeTun,
		Labels:      ru,
	})
	if root.ID != trayMenuRoot || len(root.Children) != 7 {
		t.Fatalf("unexpected root menu structure: id=%d children=%d", root.ID, len(root.Children))
	}
	statusNode := root.Children[0]
	if statusNode.Enabled || !strings.Contains(statusNode.Label, "Подключено") || !strings.Contains(statusNode.Label, "Helsinki-1") {
		t.Fatalf("unexpected status node: %+v", statusNode)
	}
	toggleNode := root.Children[3]
	if toggleNode.Label != "Отключить" {
		t.Fatalf("connected toggle label = %q, want %q", toggleNode.Label, "Отключить")
	}
	modeNode := root.Children[4]
	if len(modeNode.Children) != 3 {
		t.Fatalf("expected 3 mode radio items, got %d", len(modeNode.Children))
	}
	if modeNode.Children[0].Checked || modeNode.Children[1].Checked || !modeNode.Children[2].Checked {
		t.Fatalf("expected only TUN mode checked, got %+v", modeNode.Children)
	}

	// KillSwitch state when disconnected.
	ksRoot := BuildTrayMenu(TrayState{
		KillSwitch: true,
		Mode:       TrayModeSystemProxy,
	})
	if !strings.Contains(ksRoot.Children[0].Label, "Kill Switch Active") {
		t.Fatalf("expected Kill Switch status line, got %q", ksRoot.Children[0].Label)
	}
	if ksRoot.Children[3].Label != "Connect" {
		t.Fatalf("disconnected toggle label = %q, want Connect", ksRoot.Children[3].Label)
	}
	if !ksRoot.Children[4].Children[1].Checked {
		t.Fatalf("expected System Proxy mode checked")
	}
}

type fakeTrayBackend struct {
	mu      sync.Mutex
	updates []TrayState
	closed  int
}

func (f *fakeTrayBackend) update(st TrayState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, st)
}

func (f *fakeTrayBackend) close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func TestTray_UpdateStateCloseAndDispatch(t *testing.T) {
	fb := &fakeTrayBackend{}
	var (
		showCh   = make(chan struct{}, 1)
		toggleCh = make(chan struct{}, 1)
		modeCh   = make(chan string, 3)
		quitCh   = make(chan struct{}, 1)
	)
	cfg := TrayConfig{
		AppID:           "protom",
		Title:           "protoM",
		InitialState:    TrayState{Mode: TrayModeLocal},
		OnShow:          func() { showCh <- struct{}{} },
		OnToggleConnect: func() { toggleCh <- struct{}{} },
		OnSelectMode:    func(m string) { modeCh <- m },
		OnQuit:          func() { quitCh <- struct{}{} },
	}.normalize()

	tray := &Tray{
		cfg:     cfg,
		backend: fb,
		state:   cfg.InitialState,
	}

	tray.Update(TrayState{Status: TrayStatusConnecting, Mode: TrayModeTun})
	tray.Update(TrayState{Status: TrayStatusConnected, Mode: TrayModeTun, ProfileName: "DE-1"})
	if got := tray.State(); got.Status != TrayStatusConnected || !got.Connected || got.Mode != TrayModeTun {
		t.Fatalf("unexpected tray.State(): %+v", got)
	}

	dispatchTrayMenuAction(cfg, trayMenuShow)
	dispatchTrayMenuAction(cfg, trayMenuToggleConnect)
	dispatchTrayMenuAction(cfg, trayMenuModeLocal)
	dispatchTrayMenuAction(cfg, trayMenuModeSystem)
	dispatchTrayMenuAction(cfg, trayMenuModeTun)
	dispatchTrayMenuAction(cfg, trayMenuQuit)

	wait := func(ch <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s callback", name)
		}
	}
	wait(showCh, "OnShow")
	wait(toggleCh, "OnToggleConnect")
	wait(quitCh, "OnQuit")
	modesSeen := map[string]bool{}
	for i := 0; i < 3; i++ {
		select {
		case m := <-modeCh:
			modesSeen[m] = true
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for OnSelectMode callback")
		}
	}
	if !modesSeen[TrayModeLocal] || !modesSeen[TrayModeSystemProxy] || !modesSeen[TrayModeTun] {
		t.Fatalf("missing expected modes: %+v", modesSeen)
	}

	if err := tray.Close(); err != nil {
		t.Fatalf("tray.Close: %v", err)
	}
	if err := tray.Close(); err != nil {
		t.Fatalf("second tray.Close: %v", err)
	}
	// Updates after Close must be ignored.
	tray.Update(TrayState{Status: TrayStatusDisconnected})

	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.closed != 1 || len(fb.updates) != 2 {
		t.Fatalf("backend calls: closed=%d updates=%d, want closed=1 updates=2", fb.closed, len(fb.updates))
	}
}
