package gui

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
)

type mtuFailingBackend struct {
	*mockBackend
	fail bool
}

func (m *mtuFailingBackend) UpdateSettings(fn func(*settings.Settings) error) (settings.Settings, error) {
	if m.fail {
		return m.GetSettings(), errors.New("simulated settings write failure")
	}
	return m.mockBackend.UpdateSettings(fn)
}

func TestMTUSettingsUIValidationPersistenceAndLocalization(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.OpenSheet(SheetSettings, testNow)
	ui.dset.tab = dSetNetwork

	if ui.TunMTU != settings.DefaultDesktopTunMTU {
		t.Fatalf("initial TunMTU = %d, want desktop default %d", ui.TunMTU, settings.DefaultDesktopTunMTU)
	}
	if settings.DefaultDesktopTunMTU != platform.DefaultTunMTU {
		t.Fatalf("desktop MTU default %d != platform TUN MTU default %d", settings.DefaultDesktopTunMTU, platform.DefaultTunMTU)
	}
	if got := ui.dset.mtuEd.Text(); got != "1400" {
		t.Fatalf("initial MTU editor = %q, want 1400", got)
	}

	for _, lang := range []string{LangSettingEN, LangSettingRU} {
		ui.SetLanguageSetting(lang)
		for _, sz := range [][2]int{{1440, 900}, {1024, 720}, {440, 680}} {
			_ = layoutFrame(ui, sz[0], sz[1], 1.0)
		}
		for _, key := range []string{"set.mtu", "set.mtuApply", "set.mtuHint", "set.mtuErr", "set.mtuErrSave", "toast.mtuSaved"} {
			if v := ui.t(key); v == "" || !utf8.ValidString(v) {
				t.Fatalf("localized %s missing or invalid for %s", key, lang)
			}
		}
	}
	ui.SetLanguageSetting(LangSettingEN)

	// Active connection must remain untouched when saving MTU.
	mb.mu.Lock()
	mb.snap.State = core.StateRunning
	mb.snap.Mode = core.ModeTUN
	mb.mu.Unlock()

	for _, raw := range []string{"", "abc", "575", "65536", "-1", "1.5"} {
		ui.dset.mtuEd.SetText(raw)
		if ui.saveMTUSetting(testNow) {
			t.Fatalf("saveMTUSetting(%q) unexpectedly succeeded", raw)
		}
		if ui.dset.mtuErrKey != "set.mtuErr" {
			t.Fatalf("saveMTUSetting(%q) error key = %q", raw, ui.dset.mtuErrKey)
		}
		if mb.GetSettings().DesktopTunMTU != 0 || mb.GetSettings().MTU != settings.DefaultMTU {
			t.Fatalf("invalid %q changed persisted MTU: desktop=%d shared=%d", raw, mb.GetSettings().DesktopTunMTU, mb.GetSettings().MTU)
		}
		_ = layoutFrame(ui, 440, 680, 1.0)
	}

	ui.dset.mtuEd.SetText("1280")
	if !ui.saveMTUSetting(testNow) {
		t.Fatalf("saveMTUSetting(1280) failed: %q", ui.dset.mtuErrKey)
	}
	if got := mb.GetSettings().DesktopTunMTU; got != 1280 {
		t.Fatalf("persisted desktop MTU = %d, want 1280", got)
	}
	if got := mb.GetSettings().MTU; got != settings.DefaultMTU {
		t.Fatalf("desktop MTU save changed shared/Android MTU to %d, want %d", got, settings.DefaultMTU)
	}
	if ui.TunMTU != 1280 || ui.dset.mtuEd.Text() != "1280" || ui.dset.mtuErrKey != "" {
		t.Fatalf("unexpected state after save: TunMTU=%d editor=%q err=%q", ui.TunMTU, ui.dset.mtuEd.Text(), ui.dset.mtuErrKey)
	}
	if snap := mb.Snapshot(); snap.State != core.StateRunning || snap.Mode != core.ModeTUN {
		t.Fatalf("saving MTU changed active session: %+v", snap)
	}

	for _, v := range []int{settings.MinMTU, settings.DefaultMTU, settings.MaxMTU} {
		ui.dset.mtuEd.SetText(itoa(v))
		if !ui.saveMTUSetting(testNow) || mb.GetSettings().DesktopTunMTU != v || ui.TunMTU != v {
			t.Fatalf("boundary MTU %d rejected or not persisted", v)
		}
	}

	failing := &mtuFailingBackend{mockBackend: mb, fail: true}
	uiFail, err := NewUI(failing, nil)
	if err != nil {
		t.Fatalf("NewUI failing: %v", err)
	}
	uiFail.dset.mtuEd.SetText("1400")
	if uiFail.saveMTUSetting(testNow) {
		t.Fatal("expected save failure")
	}
	if uiFail.dset.mtuErrKey != "set.mtuErrSave" || failing.GetSettings().DesktopTunMTU != settings.MaxMTU {
		t.Fatalf("failed save state: errKey=%q persisted=%d", uiFail.dset.mtuErrKey, failing.GetSettings().DesktopTunMTU)
	}
}

func TestLiveBackendTunUsesSavedMTU(t *testing.T) {
	for _, tc := range []struct {
		name         string
		legacyShared int // 0 means leave default
		savedDesktop int // 0 means keep unset (desktop default)
		want         int
	}{
		{name: "default", want: settings.DefaultDesktopTunMTU},
		{name: "legacy-shared-1500-keeps-desktop-1400", legacyShared: settings.DefaultMTU, want: settings.DefaultDesktopTunMTU},
		{name: "custom", savedDesktop: 1280, want: 1280},
		{name: "explicit-1500", savedDesktop: 1500, want: 1500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var uid [8]byte
			var psk, sec [32]byte
			l1 := config.Link{
				Name:          "mtu-edge",
				Server:        "mtu-edge.example.test:443",
				Epoch:         time.Now().UTC().Format("2006-01"),
				UserID:        uid,
				PSK:           psk,
				DialectSecret: sec,
			}
			raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)
			var gotCfg platform.TunConfig
			lb, err := NewLiveBackend(LiveBackendOptions{
				MemoryOnly:             true,
				DisableAutoUpdateCheck: true,
				TunName:                "pm-mtu0",
				TunCIDR:                "198.18.249.1/30",
				TunDNS:                 "198.18.249.2",
				ResolveHost: func(_ context.Context, host string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
				},
				OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
					gotCfg = cfg
					return newBypassTrackingTun(cfg.Name, cfg.MTU), nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer lb.Close()
			ps, err := lb.ImportProfile("MtuProfile", raw, false, true)
			if err != nil {
				t.Fatal(err)
			}
			if tc.legacyShared != 0 || tc.savedDesktop != 0 {
				if _, err := lb.UpdateSettings(func(s *settings.Settings) error {
					if tc.legacyShared != 0 {
						s.MTU = tc.legacyShared
					}
					if tc.savedDesktop != 0 {
						s.DesktopTunMTU = tc.savedDesktop
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
				t.Fatalf("StartSession TUN: %v", err)
			}
			if gotCfg.MTU != tc.want {
				t.Fatalf("TunConfig.MTU = %d, want %d", gotCfg.MTU, tc.want)
			}
			if err := lb.StopSession(context.Background()); err != nil {
				t.Fatalf("StopSession: %v", err)
			}
		})
	}
	// Guard against accidental loss of the editor/localization keys.
	for _, key := range []string{"set.mtu", "set.mtuHint"} {
		if strings.TrimSpace(catalogEN[key]) == "" || strings.TrimSpace(catalogRU[key]) == "" {
			t.Fatalf("missing catalog entry %q", key)
		}
	}
}
