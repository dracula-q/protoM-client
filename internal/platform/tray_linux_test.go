//go:build linux && !android

package platform

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestLinuxTray_DBusMenuAndSNIServer(t *testing.T) {
	showCh := make(chan struct{}, 1)
	toggleCh := make(chan struct{}, 1)
	modeCh := make(chan string, 1)

	cfg := TrayConfig{
		AppID:           "protom",
		Title:           "protoM",
		InitialState:    TrayState{Mode: TrayModeLocal},
		OnShow:          func() { showCh <- struct{}{} },
		OnToggleConnect: func() { toggleCh <- struct{}{} },
		OnSelectMode:    func(m string) { modeCh <- m },
	}.normalize()

	// Verify SNI property spec builds cleanly with both 24x24 and 32x32 pixmaps.
	spec := buildSNIPropSpec(cfg, cfg.InitialState)
	sniProps := spec[sniInterface]
	if sniProps["Id"].Value != "protom" || sniProps["Menu"].Value != dbusMenuObjectPath {
		t.Fatalf("unexpected SNI props: %+v", sniProps)
	}
	pixmaps, ok := sniProps["IconPixmap"].Value.([]sniPixmap)
	if !ok || len(pixmaps) != 2 || pixmaps[0].Width != 24 || pixmaps[1].Width != 32 {
		t.Fatalf("unexpected SNI IconPixmap: %+v", sniProps["IconPixmap"].Value)
	}

	// Verify DBusMenu layout, revision increments, property queries, and click dispatch.
	menu := newDBusMenuServer(cfg, cfg.InitialState)
	rev1, layout1, derr := menu.GetLayout(0, -1, nil)
	if derr != nil {
		t.Fatalf("GetLayout: %v", derr)
	}
	if rev1 != 1 || layout1.ID != 0 || len(layout1.Children) != 7 {
		t.Fatalf("unexpected initial layout: rev=%d id=%d children=%d", rev1, layout1.ID, len(layout1.Children))
	}

	rev2 := menu.updateState(TrayState{Connected: true, Mode: TrayModeTun}.Normalize())
	if rev2 != 2 {
		t.Fatalf("expected revision 2 after updateState, got %d", rev2)
	}

	// GetGroupProperties for Mode TUN radio button should show toggle-state == 1.
	groupProps, derr := menu.GetGroupProperties([]int32{trayMenuModeTun, trayMenuModeLocal}, []string{"toggle-state", "toggle-type"})
	if derr != nil || len(groupProps) != 2 {
		t.Fatalf("GetGroupProperties: props=%+v err=%v", groupProps, derr)
	}
	if groupProps[0].Props["toggle-state"].Value() != int32(1) {
		t.Fatalf("expected TUN toggle-state=1, got %v", groupProps[0].Props["toggle-state"].Value())
	}
	if groupProps[1].Props["toggle-state"].Value() != int32(0) {
		t.Fatalf("expected Local toggle-state=0, got %v", groupProps[1].Props["toggle-state"].Value())
	}

	// GetProperty for toggle connect label should now be "Disconnect".
	lbl, derr := menu.GetProperty(trayMenuToggleConnect, "label")
	if derr != nil || lbl.Value() != "Disconnect" {
		t.Fatalf("GetProperty(toggle, label) = (%v, %v), want Disconnect", lbl.Value(), derr)
	}

	// Event("clicked") dispatches callbacks asynchronously.
	if derr := menu.Event(trayMenuModeSystem, "clicked", dbus.MakeVariant(""), 0); derr != nil {
		t.Fatalf("menu.Event: %v", derr)
	}
	select {
	case m := <-modeCh:
		if m != TrayModeSystemProxy {
			t.Fatalf("mode callback got %q, want %q", m, TrayModeSystemProxy)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DBusMenu Event callback")
	}

	// SNI Activate / SecondaryActivate dispatch OnShow / OnToggleConnect.
	sni := &sniItemServer{cfg: cfg}
	_ = sni.Activate(0, 0)
	_ = sni.SecondaryActivate(0, 0)
	select {
	case <-showCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SNI Activate -> OnShow")
	}
	select {
	case <-toggleCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SNI SecondaryActivate -> OnToggleConnect")
	}
}
