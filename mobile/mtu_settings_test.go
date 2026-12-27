package mobile

import (
	"encoding/json"
	"testing"

	"github.com/dracula-q/protoM-client/internal/settings"
)

func TestMobileSettingsMTUPatchValidationAndSnapshot(t *testing.T) {
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	var got settings.Settings
	if err := json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if got.MTU != settings.DefaultMTU {
		t.Fatalf("default MTU = %d, want %d", got.MTU, settings.DefaultMTU)
	}

	for _, patch := range []string{`{"mtu":1280}`, `{"mtu":576}`, `{"mtu":65535}`} {
		if err := ctrl.UpdateSettingsJSON(patch); err != nil {
			t.Fatalf("UpdateSettingsJSON(%s): %v", patch, err)
		}
	}
	if err := ctrl.UpdateSettingsJSON(`{"mtu":1400}`); err != nil {
		t.Fatalf("UpdateSettingsJSON(1400): %v", err)
	}
	if err := json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if got.MTU != 1400 {
		t.Fatalf("MTU = %d, want 1400", got.MTU)
	}
	for _, patch := range []string{`{"mtu":0}`, `{"mtu":575}`, `{"mtu":65536}`, `{"mtu":-1}`} {
		if err := ctrl.UpdateSettingsJSON(patch); err == nil {
			t.Fatalf("expected invalid MTU patch to fail: %s", patch)
		}
	}
	if err := json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	if got.MTU != 1400 {
		t.Fatalf("invalid patches mutated MTU to %d", got.MTU)
	}

	// StartVPN honors the caller's MTU end-to-end and reports it in the snapshot.
	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "mtu")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed")
	}
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1400, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	defer func() { _ = ctrl.Stop() }()
	var snap mobileSnapshot
	if err := json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if snap.MTU != 1400 {
		t.Fatalf("snapshot MTU = %d, want 1400", snap.MTU)
	}
}

func TestStartVPNAcceptsOnlySafeMTUBounds(t *testing.T) {
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "mtu-bounds")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed")
	}

	for _, tc := range []struct {
		mtu  int32
		want bool
	}{
		{mtu: 575, want: false},
		{mtu: 576, want: true},
		{mtu: 65535, want: true},
		{mtu: 65536, want: false},
	} {
		rfd, wfd := makePipeFD(t)
		err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), tc.mtu, "198.18.0.1/30", "198.18.0.2", "block")
		if tc.want {
			if err != nil {
				_ = closeFD(wfd)
				t.Fatalf("StartVPN(mtu=%d) rejected: %v", tc.mtu, err)
			}
			var snap mobileSnapshot
			if err := json.Unmarshal([]byte(ctrl.SnapshotJSON()), &snap); err != nil {
				t.Fatalf("unmarshal snapshot: %v", err)
			}
			if snap.MTU != tc.mtu {
				t.Fatalf("snapshot MTU = %d, want %d", snap.MTU, tc.mtu)
			}
			if err := ctrl.Stop(); err != nil {
				t.Fatalf("Stop(mtu=%d): %v", tc.mtu, err)
			}
			_ = closeFD(wfd)
		} else {
			_ = closeFD(wfd)
			if err == nil {
				t.Fatalf("StartVPN(mtu=%d) accepted out-of-range MTU", tc.mtu)
			}
			if !isFDClosed(rfd) {
				t.Fatalf("tunFD leaked after rejecting MTU %d", tc.mtu)
			}
		}
	}
}
