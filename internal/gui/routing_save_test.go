package gui

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
)

type routingSaveFixtureHook struct{}

type routingSaveFixtureTunSession struct{}

func (routingSaveFixtureTunSession) Close() error { return nil }

func (routingSaveFixtureHook) Start(context.Context, core.TunStartRequest) (core.TunSession, error) {
	// Match the desktop wrapper's reconnect-only contract. No OS TUN device,
	// privileged helper, proxy settings or host routes are involved.
	return &guiManagedTunSession{TunSession: routingSaveFixtureTunSession{}}, nil
}

func TestRoutingSaveAppliesToRunningProfileAndKeepsTunPending(t *testing.T) {
	var user testkit.User
	user.ID[0], user.PSK[0] = 2, 3
	var secret [32]byte
	secret[0] = 4
	srv, err := testkit.NewServer(testkit.ServerConfig{
		Users: []testkit.User{user}, DialectSecret: secret, Epoch: "local-routing-save",
		Listen: "127.0.0.1:0", AllowPrivate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go srv.Serve()
	link := config.Link{
		Name: "fixture", Server: srv.Addr().String(), UserID: user.ID, PSK: user.PSK,
		DialectSecret: secret, Epoch: "local-routing-save",
	}
	raw := []byte(fmt.Sprintf(`{"links":[%q],"socks5":"127.0.0.1:0","http":"127.0.0.1:0"}`, link.String()))
	lb, err := NewLiveBackend(LiveBackendOptions{StateDir: t.TempDir(), MemoryOnly: true, DisableAutoUpdateCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lb.Close() })
	a, err := lb.ImportProfile("Active fixture", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := lb.ImportProfile("Inactive fixture", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}

	start := func(mode core.Mode) {
		t.Helper()
		loaded, err := lb.store.Load(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		split := settingsToCoreSplitTunnel(lb.GetSettings().SplitTunnel)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err = lb.engine.Start(ctx, core.StartRequest{
			Mode: mode, ProfileID: a.ID, ProfileName: a.Name, Config: loaded.Config,
			SkipLocalListeners: mode == core.ModeTUN,
			TunHook:            routingSaveFixtureHook{}, SplitTunnel: split, Routing: lb.buildCoreRoutingConfig(loaded.Meta, split),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	stop := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := lb.engine.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	u, err := NewUI(lb, nil)
	if err != nil {
		t.Fatal(err)
	}
	u.RefreshProfiles()
	selectProfile := func(id string) {
		u.routesPage.profileID = id
		u.loadRoutesDraftForProfile(id)
		u.loadAppsDraftForProfile(id)
	}
	saveApps := func(app string) {
		t.Helper()
		u.routesPage.appsMode = profiles.AppSplitInclude
		u.routesPage.appsSelected = []string{app}
		u.saveAppsDraft(testNow)
		if u.routesPage.appsErr != "" {
			t.Fatal(u.routesPage.appsErr)
		}
	}
	expectActiveAction := func(app, host string, want core.RouteAction) {
		t.Helper()
		d, ok := lb.EvaluateActiveRoute(core.RouteTarget{App: app, Host: host})
		if !ok || d.Action != want {
			t.Fatalf("active app %q, host %q = %+v (active=%t); want %q", app, host, d, ok, want)
		}
	}

	start(core.ModeLocal)
	selectProfile(a.ID)
	first := lb.Snapshot().PolicyRevision
	expectActiveAction("other-app", "neutral.example", core.RouteActionProxy)
	saveApps("chosen-app")
	expectActiveAction("chosen-app", "neutral.example", core.RouteActionProxy)
	expectActiveAction("other-app", "neutral.example", core.RouteActionDirect)
	if snap := lb.Snapshot(); snap.PolicyRevision <= first || u.routesPage.effectiveRoutingStatus(snap) != core.RoutingStatusActive {
		t.Fatalf("local app-save was not applied: %+v", snap)
	}

	selectProfile(b.ID)
	beforeInactive := lb.Snapshot().PolicyRevision
	saveApps("only-inactive")
	if snap := lb.Snapshot(); snap.ProfileID != a.ID || snap.PolicyRevision != beforeInactive {
		t.Fatalf("inactive profile save altered running profile: %+v", snap)
	}
	expectActiveAction("chosen-app", "global.example", core.RouteActionProxy)
	if !u.saveBypassSplitTunnel(testNow, settings.SplitTunnelSettings{Mode: settings.SplitTunnelExclude, Domains: []string{"global.example"}}) {
		t.Fatal("global list save failed")
	}
	expectActiveAction("chosen-app", "global.example", core.RouteActionDirect)
	selectProfile(a.ID)
	if snap := lb.Snapshot(); snap.PolicyRevision <= beforeInactive || u.routesPage.effectiveRoutingStatus(snap) != core.RoutingStatusActive {
		t.Fatalf("global list save while editing another profile did not reload A: %+v", snap)
	}
	stop()

	start(core.ModeTUN)
	selectProfile(a.ID)
	tunSnap := lb.Snapshot()
	saveApps("new-app")
	if snap := lb.Snapshot(); snap.PolicyRevision != tunSnap.PolicyRevision || u.routesPage.effectiveRoutingStatus(snap) != core.RoutingStatusPendingApply {
		t.Fatalf("TUN save must report pending reconnect with unchanged live policy: %+v", snap)
	}
	expectActiveAction("chosen-app", "neutral.example", core.RouteActionProxy)
	selectProfile(b.ID)
	saveApps("updated-inactive")
	u.routesPage.tab = routesTabLists
	if got := u.routesPage.effectiveRoutingStatus(lb.Snapshot()); got != core.RoutingStatusPendingApply {
		t.Fatalf("global lists hid pending state of the active TUN profile: %q", got)
	}
	u.routesPage.tab = routesTabApps
	if got := u.routesPage.effectiveRoutingStatus(lb.Snapshot()); got == core.RoutingStatusPendingApply {
		t.Fatal("inactive Apps editor showed active TUN profile's pending state")
	}
	selectProfile(a.ID)
	if got := u.routesPage.effectiveRoutingStatus(lb.Snapshot()); got != core.RoutingStatusPendingApply {
		t.Fatalf("inactive editing erased pending TUN apply status: %q", got)
	}
	stop()
	start(core.ModeTUN)
	expectActiveAction("new-app", "neutral.example", core.RouteActionProxy)
	expectActiveAction("chosen-app", "neutral.example", core.RouteActionDirect)
	if snap := lb.Snapshot(); snap.SessionID == tunSnap.SessionID || u.routesPage.effectiveRoutingStatus(snap) != core.RoutingStatusActive {
		t.Fatalf("new TUN session retained stale prior status: %+v", snap)
	}
	stop()
}

func TestSplitRouteCheckAppPathsAndHosts(t *testing.T) {
	for _, tc := range []struct {
		input, app, host string
	}{
		{`firefox example.org:443`, "firefox", "example.org"},
		{`firefox`, "firefox", ""},
		{`C:\Program Files\Sample\client.exe https://example.org/a.exe`, `C:\Program Files\Sample\client.exe`, "example.org"},
		{`C:\Program Files\Sample\client.EXE`, `C:\Program Files\Sample\client.EXE`, ""},
		{`"C:\Program Files\Sample\client.exe" [::1]:443`, `C:\Program Files\Sample\client.exe`, "::1"},
		{`"/opt/My App/client" example.org/a`, "/opt/My App/client", "example.org"},
	} {
		a, h, ok := splitRouteCheckApp(tc.input)
		if !ok || a != tc.app || h != tc.host {
			t.Errorf("%q => (%q, %q, %t), want (%q, %q)", tc.input, a, h, ok, tc.app, tc.host)
		}
	}
	for _, raw := range []string{"", `"unterminated`, `"app"suffix`, `C:\malformed folder`} {
		if _, _, ok := splitRouteCheckApp(raw); ok {
			t.Errorf("accepted malformed app target %q", raw)
		}
	}
}

func TestDesktopAppsAmbiguousBasenamesKeepDistinctSelections(t *testing.T) {
	a := platform.DesktopAppInfo{
		ID: `C:\Programs\First\client.exe`, Path: `C:\Programs\First\client.exe`, Executable: "client.exe",
	}
	b := platform.DesktopAppInfo{
		ID: `C:\Programs\Second\client.exe`, Path: `C:\Programs\Second\client.exe`, Executable: "client.exe",
	}
	u := &UI{}
	u.routesPage.appsMode = profiles.AppSplitInclude
	u.toggleDesktopAppSelected(a)
	if got := u.routesPage.appsSelected; len(got) != 1 || got[0] != a.ID {
		t.Fatalf("ambiguous app must save its unique path ID: %v", got)
	}
	if !u.isDesktopAppSelected(a) || u.isDesktopAppSelected(b) {
		t.Fatal("selecting one executable selected another with the same basename")
	}
	if !appMatchesEntry("c:/programs/first/CLIENT.EXE", a) || appMatchesEntry("c:/programs/first/CLIENT.EXE", b) {
		t.Fatal("Windows path selection should normalize separators and case, not basename")
	}
	u.toggleDesktopAppSelected(b)
	u.toggleDesktopAppSelected(a)
	if u.isDesktopAppSelected(a) || !u.isDesktopAppSelected(b) {
		t.Fatal("toggling one exact path changed another app's selection")
	}
	// Old user-supplied basename rules remain broad and are not rewritten.
	u.routesPage.appsSelected = []string{"client.exe"}
	if !u.isDesktopAppSelected(a) || !u.isDesktopAppSelected(b) || u.routesPage.appsSelected[0] != "client.exe" {
		t.Fatal("legacy basename selection must remain unchanged")
	}
	if appPinMatchesSelection("client.exe", a) || appPinMatchesSelection(b.ID, a) || !appPinMatchesSelection(a.ID, a) {
		t.Fatal("editing one path-specific server pin must not mutate a broad or different pin")
	}
	linux := platform.DesktopAppInfo{ID: "/opt/one/client", Path: "/opt/one/client", Executable: "client"}
	if appSelectionKey(linux) != linux.ID || !appMatchesEntry("one/client", linux) || appMatchesEntry("/opt/two/client", linux) {
		t.Fatal("Linux full-path selection lost identity")
	}
}
