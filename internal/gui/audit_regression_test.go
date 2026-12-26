package gui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func TestLiveBackendConcurrentStartSessionRejectsSecondWithoutWipingState(t *testing.T) {
	b, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:             true,
		DisableAutoUpdateCheck: true,
		ResolveHost: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
		},
		OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			return nil, errors.New("stub tun fail")
		},
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer b.Close()

	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = byte(i + 1)
	}
	for i := range psk {
		psk[i] = byte(i + 0x20)
	}
	for i := range sec {
		sec[i] = byte(i + 0x40)
	}
	link := (config.Link{
		Name:          "TestNode",
		Server:        "vpn.example:443",
		Epoch:         "2026-12",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}).String()

	prof, err := b.ImportProfile("TestNode", []byte(link), false, true)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}

	// Simulate an active StartSession in flight using a blocking resolver.
	entered := make(chan struct{})
	release := make(chan struct{})
	b.mu.Lock()
	b.opts.ResolveHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
	}
	b.mu.Unlock()

	b.throughput.Record(time.Now().UTC(), 1024, 2048)
	beforeSamples := len(b.TrafficHistory())
	if beforeSamples == 0 {
		t.Fatal("expected seeded throughput sample")
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = b.StartSession(context.Background(), prof.ID, core.ModeTUN)
	}()

	<-entered

	// Second concurrent StartSession must immediately fail with core.ErrBusy
	// and MUST NOT wipe throughput history.
	if _, err := b.StartSession(context.Background(), prof.ID, core.ModeTUN); !errors.Is(err, core.ErrBusy) {
		t.Fatalf("expected core.ErrBusy on concurrent StartSession, got: %v", err)
	}
	if got := len(b.TrafficHistory()); got != beforeSamples {
		t.Fatalf("concurrent rejected StartSession wiped throughput samples: got %d, want %d", got, beforeSamples)
	}

	close(release)
	wg.Wait()
}

func TestUISelectActiveProfilePersistsAndSheetAbsorbsClicks(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = []ProfileSummary{
		{ID: "p1", Name: "Alpha", ServerCount: 1, ServerNames: []string{"Alpha"}},
		{ID: "p2", Name: "Beta", ServerCount: 1, ServerNames: []string{"Beta"}},
	}

	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	// Selecting p2 via selectActiveProfile must persist SelectedProfileID into settings.
	ui.selectActiveProfile("p2", mb.Snapshot())
	if got := mb.GetSettings().SelectedProfileID; got != "p2" {
		t.Fatalf("SelectedProfileID after selectActiveProfile = %q, want %q", got, "p2")
	}

	// Open Profiles sheet and click directly over the center of the Connect button
	// underneath the sheet surface; the click must NOT start a session!
	ui.OpenSheet(SheetProfiles, time.Now())

	var router input.Router
	ops := new(op.Ops)
	size := image.Pt(440, 760)
	metric := unit.Metric{PxPerDp: 1, PxPerSp: 1}
	now := time.Now()

	renderFrame := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         ops,
			Source:      router.Source(),
			Metric:      metric,
			Constraints: layout.Exact(size),
			Now:         now,
		}
		ui.Layout(gtx)
		router.Frame(ops)
	}

	renderFrame()

	// Dispatch pointer press + release at (220, 290), where Connect sits on the main screen.
	pos := f32.Pt(220, 290)
	router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
	)
	now = now.Add(20 * time.Millisecond)
	renderFrame()
	now = now.Add(20 * time.Millisecond)
	renderFrame()

	if st := mb.Snapshot().State; st != core.StateIdle {
		t.Fatalf("click through open bottom sheet unexpectedly triggered session state %s", st)
	}

	// Exercise Russian updates release card layout with long strings to verify clean wrapping.
	mb.latest = &updater.ReleaseInfo{
		UpdateAvailable: true,
		CurrentVersion:  "v1.0.0",
		Version:         "v2.0.0",
		ReleaseNotes:    "Исправлены баги и улучшена стабильность.",
		AssetURL:        "https://example.invalid/protom-desktop-linux-amd64.tar.gz",
		AssetName:       "protom-desktop-linux-amd64.tar.gz",
	}
	ui.langSetting = LangSettingRU
	ui.loc = NewLocalizer(LangRU)
	ui.set.tab = settingsTabUpdates
	ui.OpenSheet(SheetSettings, now)
	now = now.Add(20 * time.Millisecond)
	renderFrame()

	// Sanity-check that Russian localized labels are valid UTF-8.
	if !utf8.ValidString(ui.t("set.install")) || !utf8.ValidString(ui.t("set.skip")) {
		t.Fatal("invalid UTF-8 in Russian update strings")
	}
}

func TestInteractiveGUILiveEndToEndFlow(t *testing.T) {
	// 1. Start a real HTTP target and a real protoM server on loopback.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("gui-live-tunnel-ok"))
	}))
	defer target.Close()

	var secret [32]byte
	var user testkit.User
	_, _ = rand.Read(secret[:])
	_, _ = rand.Read(user.ID[:])
	_, _ = rand.Read(user.PSK[:])

	srv, err := testkit.NewServer(testkit.ServerConfig{
		DialectSecret: secret,
		Epoch:         "2026-12",
		Users:         []testkit.User{user},
		Listen:        "127.0.0.1:0",
		AllowPrivate:  true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Close()

	link := (config.Link{
		Name:          "LiveNode",
		Server:        srv.Addr().String(),
		Epoch:         "2026-12",
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: secret,
	}).String()

	// Pick free local ports for HTTP proxy in the imported client JSON.
	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpAddr := httpLn.Addr().String()
	_ = httpLn.Close()
	socksLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	socksAddr := socksLn.Addr().String()
	_ = socksLn.Close()

	rawCfg := fmt.Sprintf(`{"socks5":%q,"http":%q,"links":[%q]}`, socksAddr, httpAddr, link)

	// 2. Wire real LiveBackend + real Gio UI.
	b, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:             true,
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer b.Close()

	ui, err := NewUI(b, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	var router input.Router
	ops := new(op.Ops)
	size := image.Pt(440, 760)
	metric := unit.Metric{PxPerDp: 1, PxPerSp: 1}
	now := time.Now()
	stepFrame := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         ops,
			Source:      router.Source(),
			Metric:      metric,
			Constraints: layout.Exact(size),
			Now:         now,
		}
		ui.Layout(gtx)
		router.Frame(ops)
		now = now.Add(20 * time.Millisecond)
	}
	click := func(x, y float32) {
		pos := f32.Pt(x, y)
		router.Queue(
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary},
		)
		stepFrame()
		stepFrame()
	}

	// 3. Render idle empty UI, import profile through write-only buffer, verify validation.
	stepFrame()
	ui.OpenSheet(SheetProfiles, now)
	stepFrame()
	ui.LoadImportBuffer([]byte(rawCfg), false)
	stepFrame()
	if !ui.importValidation.Valid {
		t.Fatalf("expected valid import validation, got: %+v", ui.importValidation)
	}
	prof, err := b.ImportProfile("LiveNode", []byte(rawCfg), false, true)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}
	ui.RefreshProfiles()
	ui.selectActiveProfile(prof.ID, b.Snapshot())
	ui.CloseSheet(now)
	stepFrame()

	// 4. Trigger Connect in Local mode and wait for Running state.
	ui.SelectMode(core.ModeLocal)
	stepFrame()
	ui.triggerConnectAction(now)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stepFrame()
		if b.Snapshot().State == core.StateRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := b.Snapshot().State; st != core.StateRunning {
		t.Fatalf("expected GUI session Running, got %s (err=%s)", st, b.Snapshot().LastError)
	}

	// 5. Pass real HTTP traffic through the GUI's live HTTP proxy listener.
	proxyURL, _ := url.Parse("http://" + httpAddr)
	hc := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}
	resp, err := hc.Get(target.URL)
	if err != nil {
		t.Fatalf("GET through live GUI HTTP proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "gui-live-tunnel-ok" {
		t.Fatalf("unexpected proxied body: %q", string(body))
	}
	stepFrame()

	// 6. Exercise Diagnostics (Probe + Logs + Export bundle) and Settings tabs (EN + RU).
	probeRes, err := b.ProbeServer(context.Background(), prof.ID, 0)
	if err != nil || !probeRes.Reachable {
		t.Fatalf("ProbeServer through GUI backend failed: res=%+v err=%v", probeRes, err)
	}

	ui.OpenSheet(SheetDiagnostics, now)
	ui.diagTab = diagTabDiagnostics
	stepFrame()
	ui.diagTab = diagTabLogs
	stepFrame()
	if _, content, err := b.ExportDiagnosticBundle("live-e2e"); err != nil || !strings.Contains(content, "schema_version") {
		t.Fatalf("ExportDiagnosticBundle failed: err=%v", err)
	}
	// Click inside sheet surface; must not disconnect the live session underneath.
	click(220, 290)
	if b.Snapshot().State != core.StateRunning {
		t.Fatalf("click on Diagnostics sheet unexpectedly changed session state to %s", b.Snapshot().State)
	}

	ui.OpenSheet(SheetSettings, now)
	for _, tab := range []settingsTab{settingsTabGeneral, settingsTabNetwork, settingsTabSubs, settingsTabUpdates} {
		ui.set.tab = tab
		stepFrame()
	}
	ui.langSetting = LangSettingRU
	ui.loc = NewLocalizer(LangRU)
	for _, tab := range []settingsTab{settingsTabGeneral, settingsTabNetwork, settingsTabSubs, settingsTabUpdates} {
		ui.set.tab = tab
		stepFrame()
	}
	ui.CloseSheet(now)
	stepFrame()

	// 7. Disconnect via UI action and verify clean return to Idle.
	ui.triggerConnectAction(now)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stepFrame()
		if b.Snapshot().State == core.StateIdle {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := b.Snapshot().State; st != core.StateIdle {
		t.Fatalf("expected GUI session Idle after disconnect, got %s", st)
	}
}
