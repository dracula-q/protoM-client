package gui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/fonts"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
	config "github.com/dracula-q/protoM/apis/profile"
)

type mockBackend struct {
	mu                sync.Mutex
	profiles          []ProfileSummary
	snap              core.Snapshot
	inMemoryOnly      bool
	secureUnavailable bool
	restorePending    bool
	modeAvail         map[core.Mode]ModeAvailability
	subCh             chan core.Event

	prefs        settings.Settings
	latest       *updater.ReleaseInfo
	onAsync      func()
	autostartErr error
	splitCalls   int
	removedSubs  []string

	// Telemetry: sparkline samples, log ring and diagnostic bundle export.
	traffic      []logbuf.TrafficSample
	logs         *logbuf.Ring
	exportDir    string // "" = memory-only (content returned, nothing written)
	exportErr    error
	exportCalls  int
	exportedDiag string

	// Mock rule sets and desktop apps for deterministic UI tests & screenshots.
	ruleSets        []profiles.RuleSet
	desktopApps     []platform.DesktopAppInfo
	mockUnreachable bool
}

func newMockBackend() *mockBackend {
	return &mockBackend{
		snap: core.Snapshot{
			State:       core.StateIdle,
			ServerState: core.ServerUnknown,
		},
		modeAvail: map[core.Mode]ModeAvailability{
			core.ModeLocal:       {Available: true},
			core.ModeSystemProxy: {Available: true},
			core.ModeTUN:         {Available: true},
		},
		subCh: make(chan core.Event, 8),
		logs:  logbuf.NewRing(logbuf.DefaultCapacity),
		prefs: func() settings.Settings {
			s := settings.Default()
			s.Language = LangSettingEN
			return s
		}(),
	}
}

func (m *mockBackend) InvalidateModeCache() {}

func (m *mockBackend) SetOnAsyncUpdate(fn func()) {
	m.mu.Lock()
	m.onAsync = fn
	m.mu.Unlock()
}

func (m *mockBackend) GetSettings() settings.Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.prefs.Clone()
}

func (m *mockBackend) UpdateSettings(fn func(*settings.Settings) error) (settings.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.prefs.Clone()
	if err := fn(&next); err != nil {
		return m.prefs.Clone(), err
	}
	m.prefs = next
	return next.Clone(), nil
}

func (m *mockBackend) SetAutostart(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.autostartErr != nil {
		return m.autostartErr
	}
	m.prefs.Autostart = enabled
	return nil
}

func (m *mockBackend) SetSplitTunnel(cfg settings.SplitTunnelSettings) error {
	if err := core.ValidateSplitTunnel(core.SplitTunnelConfig{
		Mode:    core.SplitTunnelMode(cfg.Mode),
		Domains: cfg.Domains,
		CIDRs:   cfg.CIDRs,
		Apps:    cfg.Apps,
	}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.splitCalls++
	m.prefs.SplitTunnel = cfg.Clone()
	return nil
}

func (m *mockBackend) DisengageKillSwitch() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.KillSwitchActive = false
	return nil
}

func (m *mockBackend) ListSubscriptions() []settings.SubscriptionMeta {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]settings.SubscriptionMeta(nil), m.prefs.Subscriptions...)
}

func (m *mockBackend) AddSubscription(name, rawURL string, autoUpdate bool, intervalHours int) (settings.SubscriptionMeta, subscriptions.SyncResult, error) {
	if _, err := subscriptions.ValidateURL(rawURL); err != nil {
		return settings.SubscriptionMeta{}, subscriptions.SyncResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sub := settings.SubscriptionMeta{
		ID:            fmt.Sprintf("sub-%d", len(m.prefs.Subscriptions)+1),
		Name:          name,
		URL:           rawURL,
		AutoUpdate:    autoUpdate,
		IntervalHours: intervalHours,
		LastUpdated:   time.Now(),
	}
	m.prefs.Subscriptions = append(m.prefs.Subscriptions, sub)
	return sub, subscriptions.SyncResult{Added: 2, Total: 2}, nil
}

func (m *mockBackend) UpdateSubscription(id string) (subscriptions.SyncResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.prefs.Subscriptions {
		if m.prefs.Subscriptions[i].ID == id {
			m.prefs.Subscriptions[i].LastUpdated = time.Now()
			return subscriptions.SyncResult{Updated: 1, Total: 1}, nil
		}
	}
	return subscriptions.SyncResult{}, subscriptions.ErrSubscriptionNotFound
}

func (m *mockBackend) UpdateAllSubscriptions() error { return nil }

func (m *mockBackend) RemoveSubscription(id string, deleteProfiles bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.prefs.Subscriptions {
		if m.prefs.Subscriptions[i].ID == id {
			m.prefs.Subscriptions = append(m.prefs.Subscriptions[:i], m.prefs.Subscriptions[i+1:]...)
			m.removedSubs = append(m.removedSubs, id)
			return nil
		}
	}
	return subscriptions.ErrSubscriptionNotFound
}

func (m *mockBackend) LatestUpdate() *updater.ReleaseInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.latest == nil {
		return nil
	}
	cp := *m.latest
	return &cp
}

func (m *mockBackend) CheckForUpdate(_ context.Context) (*updater.ReleaseInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.latest == nil {
		return &updater.ReleaseInfo{UpdateAvailable: false, CurrentVersion: "1.0.0", Version: "1.0.0"}, nil
	}
	cp := *m.latest
	return &cp, nil
}

func (m *mockBackend) DownloadAndApplyUpdate(_ context.Context, info *updater.ReleaseInfo, onProgress func(downloaded, total int64)) (string, error) {
	if info == nil {
		return "", errors.New("no release")
	}
	if onProgress != nil {
		onProgress(info.AssetSize/2, info.AssetSize)
		onProgress(info.AssetSize, info.AssetSize)
	}
	return "/tmp/protom-staged", nil
}

func (m *mockBackend) ListProfiles() []ProfileSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProfileSummary, len(m.profiles))
	copy(out, m.profiles)
	return out
}

func (m *mockBackend) ValidateRaw(raw []byte, allowExternal bool) core.ValidationResult {
	return core.Validate(raw, core.ValidateOptions{AllowExternalListen: allowExternal})
}

func (m *mockBackend) ImportProfile(name string, raw []byte, allowExternal bool, forceMemory bool) (ProfileSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secureUnavailable && !forceMemory && !m.inMemoryOnly {
		return ProfileSummary{}, ErrStorageUnavailablePrompt
	}
	if forceMemory {
		m.inMemoryOnly = true
	}
	imp, err := profiles.ImportRaw(raw, profiles.ImportOptions{
		Name:                name,
		AllowExternalListen: allowExternal,
	})
	if err != nil {
		return ProfileSummary{}, err
	}
	defer clear(imp.Canonical)
	bm := imp.Config.Balance.Mode
	if bm == "" {
		bm = "site"
	}
	ps := ProfileSummary{
		ID:          "prof-imported",
		Name:        imp.Name,
		ServerCount: len(imp.Servers),
		ServerNames: imp.ServerNames,
		BalanceMode: bm,
		SOCKS5:      imp.Config.SOCKS5,
		HTTP:        imp.Config.HTTP,
		HasAuth:     imp.HasAuth,
		UpdatedAt:   time.Now().UTC(),
	}
	m.profiles = append(m.profiles, ps)
	return ps, nil
}

func (m *mockBackend) RenameProfile(id, newName string) (ProfileSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].Name = profiles.SanitizeText(newName)
			return m.profiles[i], nil
		}
	}
	return ProfileSummary{}, profiles.ErrProfileNotFound
}

func (m *mockBackend) DeleteProfile(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles = append(m.profiles[:i], m.profiles[i+1:]...)
			return nil
		}
	}
	return profiles.ErrProfileNotFound
}

func (m *mockBackend) InMemoryOnly() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inMemoryOnly
}

func (m *mockBackend) SecureStorageUnavailable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.secureUnavailable
}

func (m *mockBackend) RetrySecureStorage() error { return nil }

func (m *mockBackend) RestorePending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restorePending
}

func (m *mockBackend) RetryRestore() error {
	m.mu.Lock()
	m.restorePending = false
	m.mu.Unlock()
	return nil
}

func (m *mockBackend) CheckMode(mode core.Mode) ModeAvailability {
	m.mu.Lock()
	defer m.mu.Unlock()
	if av, ok := m.modeAvail[mode]; ok {
		return av
	}
	return ModeAvailability{Available: true}
}

func (m *mockBackend) StartSession(_ context.Context, profileID string, mode core.Mode) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.SessionID++
	m.snap.State = core.StateRunning
	m.snap.Mode = mode
	m.snap.ProfileID = profileID
	return m.snap.SessionID, nil
}

func (m *mockBackend) StopSession(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.State = core.StateIdle
	return nil
}

func (m *mockBackend) Snapshot() core.Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap
}

func (m *mockBackend) Subscribe() (<-chan core.Event, func()) {
	return m.subCh, func() {}
}

func (m *mockBackend) ProbeServer(_ context.Context, _ string, serverIndex int) (core.ProbeResult, error) {
	return core.ProbeResult{
		ServerIndex: serverIndex,
		ServerName:  "nl-ams-1",
		Reachable:   true,
		LatencyMs:   84,
	}, nil
}

func (m *mockBackend) DiagnoseServer(_ context.Context, _ string, serverIndex int, onStep func(int, int, string)) (core.DiagnoseResult, error) {
	if onStep != nil {
		onStep(4, 4, "complete")
	}
	return core.DiagnoseResult{
		ServerIndex: serverIndex,
		ServerName:  "nl-ams-1",
		Connected:   true,
		HandshakeMs: 84,
		Throughput:  8.96,
		UDPDirect:   true,
		UDPAnswered: 4,
		UDPSent:     4,
		UDPRTT:      18 * time.Millisecond,
	}, nil
}

func (m *mockBackend) Close() error { return nil }

func (m *mockBackend) TrafficHistory() []logbuf.TrafficSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]logbuf.TrafficSample(nil), m.traffic...)
}

func (m *mockBackend) Logs(level, query string) []logbuf.Entry {
	return m.logs.List(level, query)
}

func (m *mockBackend) ClearLogs() { m.logs.Clear() }

func (m *mockBackend) ExportDiagnosticBundle(diagText string) (string, string, error) {
	m.mu.Lock()
	m.exportCalls++
	m.exportedDiag = diagText
	snap, dir, failErr := m.snap, m.exportDir, m.exportErr
	m.mu.Unlock()
	if failErr != nil {
		return "", "", failErr
	}
	data, err := logbuf.BuildBundle(logbuf.BundleMeta{}, snap, m.logs.List("", ""), diagText)
	if err != nil {
		return "", "", err
	}
	if dir == "" {
		return "", string(data), nil
	}
	path, err := logbuf.WriteBundleFile(dir, data)
	return path, string(data), err
}

// sampleTraffic builds a deterministic 60 s throughput history: a calm
// download plateau with a burst, and a much smaller upload.
func sampleTraffic(n int) []logbuf.TrafficSample {
	out := make([]logbuf.TrafficSample, n)
	for i := range out {
		f := float64(i)
		rx := 520_000.0 + 180_000.0*math.Sin(f/5.0) + 60_000.0*math.Sin(f/1.7)
		if i > n-18 && i < n-8 {
			rx += 1_650_000.0 * math.Sin(math.Pi*float64(i-(n-18))/10.0)
		}
		tx := 48_000.0 + 14_000.0*math.Sin(f/3.0+1)
		out[i] = logbuf.TrafficSample{Time: testNow.Add(time.Duration(i-n) * time.Second), TxBps: tx, RxBps: rx}
	}
	return out
}

// seedSampleLogs fills the ring with representative, already-redacted
// entries (and one carrying a secret to prove the viewer never echoes it).
func seedSampleLogs(r *logbuf.Ring) {
	r.Add(logbuf.LevelInfo, "engine", "session 42 starting in proxy mode")
	r.Add(logbuf.LevelInfo, "pool", "nl-ams-1 handshake ok in 84 ms")
	r.Add(logbuf.LevelWarn, "balance", "de-fra-2 cooling for 30 s after 3 failures")
	r.Add(logbuf.LevelInfo, "proxy", "system proxy applied (127.0.0.1:8080)")
	r.Add(logbuf.LevelError, "subs", "update failed: fetch https://sub.example.net/sub/secret-token-123?token=abc: http status 503")
	r.Add(logbuf.LevelInfo, "sleep", "resume detected, pool reset and bypass routes refreshed")
	r.Add(logbuf.LevelWarn, "dns", "IPv6 blocked on TUN to avoid leaks")
}

func buildSampleProfiles() []ProfileSummary {
	return []ProfileSummary{
		{
			ID:          "p-home",
			Name:        "Home · Amsterdam",
			ServerCount: 3,
			ServerNames: []string{"nl-ams-1", "de-fra-2", "fi-hel-1"},
			BalanceMode: "site",
			SOCKS5:      "127.0.0.1:1080",
			HTTP:        "127.0.0.1:8080",
			HasAuth:     true,
		},
		{
			ID:          "p-work",
			Name:        "Work",
			ServerCount: 1,
			ServerNames: []string{"ch-zrh-1"},
			BalanceMode: "single",
			SOCKS5:      "127.0.0.1:1080",
			HasAuth:     false,
		},
		{
			ID:          "p-travel",
			Name:        "Travel",
			ServerCount: 5,
			ServerNames: []string{"jp-tyo-1", "sg-sin-1", "us-lax-1", "uk-lon-1", "se-sto-1"},
			BalanceMode: "random",
			SOCKS5:      "127.0.0.1:1080",
			HasAuth:     true,
		},
	}
}

func buildSampleLinksRaw() []byte {
	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = byte(0x10 + i)
	}
	for i := range psk {
		psk[i] = byte(0x30 + i)
		sec[i] = byte(0x70 + i)
	}
	epoch := time.Now().UTC().Format("2006-01")
	l1 := config.Link{Name: "nl-ams-1", Server: "198.51.100.10:443", Epoch: epoch, UserID: uid, PSK: psk, DialectSecret: sec}
	l2 := config.Link{Name: "de-fra-2", Server: "198.51.100.11:443", Epoch: epoch, UserID: uid, PSK: psk, DialectSecret: sec}
	l3 := config.Link{Name: "fi-hel-1", Server: "198.51.100.12:443", Epoch: epoch, UserID: uid, PSK: psk, DialectSecret: sec}
	return []byte(l1.String() + "\n" + l2.String() + "\n" + l3.String() + "\n")
}

func buildIdleScene() (*UI, error) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := NewUI(mb, nil)
	if err != nil {
		return nil, err
	}
	ui.SetReducedMotion(true)
	return ui, nil
}

func buildConnectedScene() (*UI, error) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	mb.snap = core.Snapshot{
		SessionID:   42,
		State:       core.StateRunning,
		Mode:        core.ModeSystemProxy,
		ProfileID:   "p-home",
		ProfileName: "Home · Amsterdam",
		SOCKS5Addr:  "127.0.0.1:1080",
		HTTPAddr:    "127.0.0.1:8080",
		ServerState: core.ServerDegraded,
		UptimeSec:   1*3600 + 24*60 + 7, // 01:24:07
		Counters: core.Counters{
			PayloadTxBytes:   12_400_000,
			PayloadRxBytes:   88_100_000,
			TransportTxBytes: 13_100_000,
			TransportRxBytes: 91_000_000,
			PoolConns:        4,
			ActiveStreams:    12,
			CutoffLimit:      8,
		},
		Servers: []core.ServerSnapshot{
			{Index: 0, Name: "nl-ams-1", State: core.ServerOK, LatencyMs: 84, PoolConns: 2, ActiveStreams: 8, CutoffLimit: 8},
			{Index: 1, Name: "de-fra-2", State: core.ServerOK, LatencyMs: 96, PoolConns: 2, ActiveStreams: 4, CutoffLimit: 8},
			{Index: 2, Name: "fi-hel-1", State: core.ServerUnknown, CutoffLimit: 8},
		},
	}
	mb.traffic = sampleTraffic(60)
	seedSampleLogs(mb.logs)
	ui, err := NewUI(mb, nil)
	if err != nil {
		return nil, err
	}
	ui.SetReducedMotion(true)
	ui.selectedMode = core.ModeSystemProxy
	return ui, nil
}

func buildProfilesSheetScene() (*UI, error) {
	ui, err := buildIdleScene()
	if err != nil {
		return nil, err
	}
	ui.OpenSheet(SheetProfiles, time.Now())
	ui.LoadImportBuffer(buildSampleLinksRaw(), false)
	return ui, nil
}

func buildDiagnosticsSheetScene() (*UI, error) {
	ui, err := buildConnectedScene()
	if err != nil {
		return nil, err
	}
	ui.OpenSheet(SheetDiagnostics, time.Now())
	ui.SeedProbeResult("p-home", 0, true, false, 84)
	ui.SeedProbeResult("p-home", 1, false, true, 0)
	ui.SeedDiagnoseReport(4, 4, "complete", core.DiagnoseResult{
		ServerIndex: 0,
		ServerName:  "nl-ams-1",
		Connected:   true,
		HandshakeMs: 84,
		Throughput:  8.96, // ~9.4 MB/s
		UDPDirect:   true,
		UDPAnswered: 4,
		UDPSent:     4,
		UDPRTT:      18 * time.Millisecond,
	})
	return ui, nil
}

func layoutFrame(ui *UI, widthPx, heightPx int, pxPerDp float32) *op.Ops {
	var ops op.Ops
	var router input.Router
	gtx := layout.Context{
		Ops:    &ops,
		Now:    time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC),
		Source: router.Source(),
		Metric: unit.Metric{
			PxPerDp: pxPerDp,
			PxPerSp: pxPerDp,
		},
		Constraints: layout.Exact(image.Pt(widthPx, heightPx)),
	}
	dims := ui.Layout(gtx)
	if dims.Size != image.Pt(widthPx, heightPx) {
		panic("unexpected root frame dimensions")
	}
	return &ops
}

func TestEmbeddedFontsAndDesignTokensMatchSpec(t *testing.T) {
	col, err := fonts.Collection()
	if err != nil {
		t.Fatalf("fonts.Collection failed: %v", err)
	}
	if len(col) < 5 {
		t.Fatalf("expected at least 5 embedded font faces + fallbacks, got %d", len(col))
	}

	// Verify design-tokens.json parses and matches our Go token constants.
	rawTokens, err := os.ReadFile(filepath.Join("..", "..", "docs", "design-tokens.json"))
	if err != nil {
		t.Fatalf("read design-tokens.json: %v", err)
	}
	var parsed struct {
		Size struct {
			Window struct {
				DesktopWidth  int    `json:"desktopWidth"`
				DesktopHeight int    `json:"desktopHeight"`
				Title         string `json:"title"`
			} `json:"window"`
			TopBar struct {
				Height int `json:"height"`
			} `json:"topBar"`
			Hero struct {
				Height int `json:"height"`
			} `json:"hero"`
			Telemetry struct {
				Height int `json:"height"`
			} `json:"telemetry"`
			Footer struct {
				Height int `json:"height"`
			} `json:"footer"`
			ConnectKey struct {
				Height int `json:"height"`
				Radius int `json:"radius"`
			} `json:"connectKey"`
		} `json:"size"`
	}
	if err := json.Unmarshal(rawTokens, &parsed); err != nil {
		t.Fatalf("parse design-tokens.json: %v", err)
	}
	if theme.WindowWidth != DefaultWindowWidth ||
		theme.WindowHeight != DefaultWindowHeight ||
		theme.WindowTitle != "protoM" {
		t.Fatalf("window tokens mismatch: got %vx%v %q", theme.WindowWidth, theme.WindowHeight, theme.WindowTitle)
	}
	if theme.Sidebar != SidebarFullW ||
		theme.CompactSidebar != SidebarCompactW ||
		theme.Button != ButtonH ||
		theme.ButtonRadius != ButtonRadius ||
		theme.CardRadius != PanelRadius ||
		theme.ModeTrackWidth != ModeTrackW {
		t.Fatalf("redesigned desktop tokens mismatch against tokens.json")
	}

	// Verify SI 1000 byte, latency, and uptime formatters (§2.3).
	if v, u := theme.FormatBytes(0); v != "0" || u != "B" {
		t.Fatalf("FormatBytes(0) = %s %s", v, u)
	}
	if v, u := theme.FormatBytes(12_400_000); v != "12.4" || u != "MB" {
		t.Fatalf("FormatBytes(12.4MB) = %s %s", v, u)
	}
	if got := theme.FormatLatency(84, true, false); got != "84 ms" {
		t.Fatalf("FormatLatency(84) = %q", got)
	}
	if got := theme.FormatLatency(1240, true, false); got != "1.24 s" {
		t.Fatalf("FormatLatency(1240) = %q", got)
	}
	if got := theme.FormatLatency(0, false, false); got != "—" {
		t.Fatalf("FormatLatency(unknown) = %q", got)
	}
	if got := theme.FormatUptime(5047); got != "01:24:07" {
		t.Fatalf("FormatUptime(5047) = %q", got)
	}
	if got := theme.FormatUptime(90061); got != "1d 01:01:01" {
		t.Fatalf("FormatUptime(90061) = %q", got)
	}
}

func TestAllScreensLayoutAndCounterRetention(t *testing.T) {
	builders := []struct {
		name  string
		build func() (*UI, error)
	}{
		{"Idle", buildIdleScene},
		{"Connected", buildConnectedScene},
		{"ProfilesSheet", buildProfilesSheetScene},
		{"DiagnosticsSheet", buildDiagnosticsSheetScene},
	}
	for _, sc := range localizedScenes() {
		builders = append(builders, struct {
			name  string
			build func() (*UI, error)
		}{sc.name, sc.build})
	}

	for _, tc := range builders {
		t.Run(tc.name, func(t *testing.T) {
			ui, err := tc.build()
			if err != nil {
				t.Fatalf("build %s: %v", tc.name, err)
			}
			// Render at default 440x680 (1x), 880x1360 (2x HiDPI), resized
			// 640x760, and the 400x600 minimum window.
			_ = layoutFrame(ui, 440, 680, 1.0)
			_ = layoutFrame(ui, 880, 1360, 2.0)
			_ = layoutFrame(ui, 640, 760, 1.0)
			_ = layoutFrame(ui, 400, 600, 1.0)
		})
	}

	// Verify monotonic session counter retention after Stop (§5.1).
	ui, err := buildConnectedScene()
	if err != nil {
		t.Fatal(err)
	}
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.retainedCnt.PayloadTxBytes != 12_400_000 || ui.retainedCnt.PayloadRxBytes != 88_100_000 {
		t.Fatalf("retained counters not captured: %+v", ui.retainedCnt)
	}
	_ = ui.backend.StopSession(context.Background())
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.retainedCnt.PayloadTxBytes != 12_400_000 || ui.retainedCnt.PayloadRxBytes != 88_100_000 {
		t.Fatalf("retained counters must remain visible after Stop until next Start, got %+v", ui.retainedCnt)
	}
}

func TestWriteOnlyImportRedactionAndMemoryZeroing(t *testing.T) {
	canaryID := "0011223344556677"
	canaryPSK := "8899aabbccddeeff8899aabbccddeeff8899aabbccddeeff8899aabbccddeeff"
	canarySec := "fedcba0987654321fedcba0987654321fedcba0987654321fedcba0987654321"
	canaryPass := "CANARY_GUI_PASS_3399"

	uidB, _ := hex.DecodeString(canaryID)
	pskB, _ := hex.DecodeString(canaryPSK)
	secB, _ := hex.DecodeString(canarySec)
	var uid [8]byte
	var psk, sec [32]byte
	copy(uid[:], uidB)
	copy(psk[:], pskB)
	copy(sec[:], secB)

	link := config.Link{
		Name:          "canary-node",
		Server:        "203.0.113.99:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	rawLink := link.String()
	rawJSON := `{"socks5":"0.0.0.0:1080","socks5_auth":{"username":"admin","password":"` + canaryPass + `"},"links":["` + rawLink + `"]}`

	mb := newMockBackend()
	mb.secureUnavailable = true // must trigger explicit memory-only consent prompt (§6.4)
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.OpenSheet(SheetProfiles, time.Now())
	ui.LoadImportBuffer([]byte(rawJSON), true)

	// Summary & validation strings must NEVER contain any canary secret or raw link.
	for _, s := range []string{ui.importSummaryLabel, ui.importValidation.Message, ui.importValidation.Field} {
		lower := strings.ToLower(s)
		for _, c := range []string{canaryID, canaryPSK, canarySec, canaryPass, rawLink} {
			if strings.Contains(lower, strings.ToLower(c)) {
				t.Fatalf("UI import summary/validation leaked canary %q: %s", c, s)
			}
		}
	}

	// Non-loopback listen 0.0.0.0:1080 must require explicit acknowledgement before Import enables.
	if !ui.importNeedsExternalAck {
		t.Fatalf("expected non-loopback 0.0.0.0:1080 to require explicit acknowledgement")
	}
	if ui.canSubmitImport() {
		t.Fatalf("Import button must remain disabled until external listen checkbox is checked")
	}
	ui.importAckExternal = true
	if !ui.canSubmitImport() {
		t.Fatalf("expected Import button to enable after external listen acknowledgement")
	}

	// Keep reference to internal importRaw backing array to verify zeroing on commit!
	backing := ui.importRaw

	var ops op.Ops
	var router input.Router
	gtx := layout.Context{
		Ops:         &ops,
		Now:         time.Now(),
		Source:      router.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(440, 680)),
	}

	// First commit attempt when secure storage is unavailable must NOT silently fall back:
	// it must pause and activate importPromptMemOnly (§6.4).
	ui.commitImport(gtx, mb.Snapshot(), false)
	if !ui.importPromptMemOnly {
		t.Fatalf("expected importPromptMemOnly=true when secure storage is unavailable")
	}
	if mb.InMemoryOnly() {
		t.Fatalf("backend must not silently switch to memory-only before user clicks Keep in memory only")
	}

	// Second commit with explicit forceMemory=true succeeds and zeroes secret buffer immediately.
	ui.commitImport(gtx, mb.Snapshot(), true)
	if !mb.InMemoryOnly() {
		t.Fatalf("expected InMemoryOnly=true after explicit user consent")
	}
	if len(ui.importRaw) != 0 {
		t.Fatalf("expected importRaw to be cleared after import")
	}
	for i, b := range backing {
		if b != 0 {
			t.Fatalf("secret byte at index %d was not zeroed in memory after import", i)
		}
	}

	// Verify Diagnostics formatted report never includes hostnames, IPs, keys, or links.
	_, rawReport := formatDiagnoseLines(core.DiagnoseResult{
		ServerIndex: 0,
		ServerName:  "canary-node",
		Connected:   true,
		HandshakeMs: 42,
		Throughput:  10.0,
	}, false)
	for _, forbidden := range []string{"203.0.113.99", canaryID, canaryPSK, canarySec, canaryPass, "protom://"} {
		if strings.Contains(strings.ToLower(rawReport), strings.ToLower(forbidden)) {
			t.Fatalf("diagnose report leaked %q:\n%s", forbidden, rawReport)
		}
	}
}

type guiTestPersistentBackend struct {
	mu   sync.Mutex
	keys map[string][]byte
}

func (b *guiTestPersistentBackend) Name() string     { return "gui-test-persistent" }
func (b *guiTestPersistentBackend) Persistent() bool { return true }
func (b *guiTestPersistentBackend) Get(ref string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.keys[ref]
	if !ok {
		return nil, profiles.ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}
func (b *guiTestPersistentBackend) Set(ref string, secret []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.keys == nil {
		b.keys = make(map[string][]byte)
	}
	b.keys[ref] = append([]byte(nil), secret...)
	return nil
}
func (b *guiTestPersistentBackend) Delete(ref string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.keys, ref)
	return nil
}

type guiUnavailableBackend struct{}

func (guiUnavailableBackend) Name() string     { return "unavailable" }
func (guiUnavailableBackend) Persistent() bool { return true }
func (guiUnavailableBackend) Get(string) ([]byte, error) {
	return nil, profiles.ErrSecretStoreUnavailable
}
func (guiUnavailableBackend) Set(string, []byte) error { return profiles.ErrSecretStoreUnavailable }
func (guiUnavailableBackend) Delete(string) error      { return profiles.ErrSecretStoreUnavailable }

func TestLiveBackendProfileLifecycleAndSessionStartStop(t *testing.T) {
	// 1. Verify LiveBackend prompts before memory-only fallback when OS secret store is unavailable.
	lbUnavail, err := NewLiveBackend(LiveBackendOptions{
		StateDir:      t.TempDir(),
		SecretBackend: guiUnavailableBackend{},
	})
	if err != nil {
		t.Fatalf("NewLiveBackend with unavailable secret store: %v", err)
	}
	raw := buildSampleLinksRaw()
	if _, err := lbUnavail.ImportProfile("Test", raw, false, false); !errors.Is(err, ErrStorageUnavailablePrompt) {
		t.Fatalf("expected ErrStorageUnavailablePrompt, got %v", err)
	}

	// 2. Verify persistent LiveBackend import, rename, start, stop, and delete.
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:      t.TempDir(),
		SecretBackend: &guiTestPersistentBackend{},
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "ams",
		Server:        "127.0.0.1:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	ephemeralJSON := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

	ps, err := lb.ImportProfile("InitialName", ephemeralJSON, false, false)
	if err != nil {
		t.Fatalf("ImportProfile: %v", err)
	}
	renamed, err := lb.RenameProfile(ps.ID, "Amsterdam HQ")
	if err != nil || renamed.Name != "Amsterdam HQ" {
		t.Fatalf("RenameProfile: %+v, err=%v", renamed, err)
	}

	sid, err := lb.StartSession(context.Background(), ps.ID, core.ModeLocal)
	if err != nil || sid == 0 {
		t.Fatalf("StartSession: sid=%d err=%v", sid, err)
	}
	if snap := lb.Snapshot(); snap.State != core.StateRunning || snap.SOCKS5Addr == "" {
		t.Fatalf("unexpected running snapshot: %+v", snap)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if err := lb.DeleteProfile(ps.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if got := lb.ListProfiles(); len(got) != 0 {
		t.Fatalf("expected 0 profiles after delete, got %d", len(got))
	}
}

// =============================================================================
// Localization, Settings sheet, tray and restore tests
// =============================================================================

var testNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

type namedScene struct {
	name  string
	file  string
	build func() (*UI, error)
}

func withLang(lang string, build func(mb *mockBackend) (*UI, error)) func() (*UI, error) {
	return func() (*UI, error) {
		mb := newMockBackend()
		mb.profiles = buildSampleProfiles()
		mb.prefs.Language = lang
		return build(mb)
	}
}

func newSceneUI(mb *mockBackend) (*UI, error) {
	ui, err := NewUI(mb, nil)
	if err != nil {
		return nil, err
	}
	ui.SetReducedMotion(true)
	return ui, nil
}

func seedSettingsData(mb *mockBackend) {
	mb.prefs.KillSwitch = true
	mb.prefs.AutoConnect = true
	mb.prefs.MinimizeToTray = true
	mb.prefs.SplitTunnel = settings.SplitTunnelSettings{
		Mode:    settings.SplitTunnelExclude,
		Domains: []string{"example.com", "*.corp.internal", "intranet.local"},
		CIDRs:   []string{"10.0.0.0/8", "192.168.0.0/16"},
	}
	mb.prefs.Subscriptions = []settings.SubscriptionMeta{
		{
			ID: "sub-1", Name: "Provider · Europe", URL: "https://sub.example.net/u/secret-token",
			AutoUpdate: true, IntervalHours: 24, LastUpdated: testNow.Add(-2 * time.Hour),
			Upload: 1_200_000_000, Download: 8_400_000_000, Total: 50_000_000_000,
			Expire: testNow.Add(45 * 24 * time.Hour).Unix(),
		},
		{
			ID: "sub-2", Name: "Backup", URL: "https://backup.example.org/sub",
			AutoUpdate: false, IntervalHours: 12, LastUpdated: testNow.Add(-26 * time.Hour),
			LastError: "fetch: http status 503",
		},
	}
	mb.profiles[0].SubscriptionID = "sub-1"
	mb.profiles[2].SubscriptionID = "sub-1"
}

func settingsScene(lang string, tab settingsTab, mutate func(mb *mockBackend)) func() (*UI, error) {
	return withLang(lang, func(mb *mockBackend) (*UI, error) {
		seedSettingsData(mb)
		if mutate != nil {
			mutate(mb)
		}
		ui, err := newSceneUI(mb)
		if err != nil {
			return nil, err
		}
		ui.SetTrayAvailable(true)
		ui.set.tab = tab
		ui.OpenSheet(SheetSettings, time.Time{})
		return ui, nil
	})
}

func sampleRelease() *updater.ReleaseInfo {
	return &updater.ReleaseInfo{
		UpdateAvailable: true,
		CurrentVersion:  "1.0.0",
		Version:         "1.2.0",
		ReleaseNotes:    "## What's new\n- Kill Switch for TUN mode\n- Split tunneling by domain and CIDR\n- **Subscriptions** with auto-update\n\nFixes `DNS` recovery after sleep.",
		PublishedAt:     testNow.Add(-72 * time.Hour),
		AssetName:       "protom-linux-amd64.tar.gz",
		AssetURL:        "https://example.invalid/protom-linux-amd64.tar.gz",
		AssetSize:       30_100_000,
	}
}

func killSwitchScene(lang string) func() (*UI, error) {
	return withLang(lang, func(mb *mockBackend) (*UI, error) {
		mb.prefs.KillSwitch = true
		mb.snap = core.Snapshot{
			SessionID:        7,
			State:            core.StateFailed,
			Mode:             core.ModeTUN,
			ProfileID:        "p-home",
			LastError:        "tun_failed: device lost",
			KillSwitchActive: true,
		}
		ui, err := newSceneUI(mb)
		if err != nil {
			return nil, err
		}
		ui.selectedMode = core.ModeTUN
		return ui, nil
	})
}

func connectedLangScene(lang string) func() (*UI, error) {
	return func() (*UI, error) {
		ui, err := buildConnectedScene()
		if err != nil {
			return nil, err
		}
		ui.applyLanguageSetting(lang, true)
		mb := ui.backend.(*mockBackend)
		mb.mu.Lock()
		mb.latest = sampleRelease()
		mb.mu.Unlock()
		return ui, nil
	}
}

func localizedScenes() []namedScene {
	var out []namedScene
	for _, lang := range []string{LangSettingEN, LangSettingRU} {
		l := lang
		out = append(out,
			namedScene{"Idle_" + l, "desktop_idle_" + l + ".png", withLang(l, newSceneUI)},
			namedScene{"Connected_" + l, "desktop_connected_" + l + ".png", connectedLangScene(l)},
			namedScene{"KillSwitch_" + l, "desktop_killswitch_" + l + ".png", killSwitchScene(l)},
			namedScene{"SettingsGeneral_" + l, "desktop_settings_general_" + l + ".png", settingsScene(l, settingsTabGeneral, nil)},
			namedScene{"SettingsNetwork_" + l, "desktop_settings_network_" + l + ".png", settingsScene(l, settingsTabNetwork, nil)},
			namedScene{"SettingsSplitKillActive_" + l, "desktop_settings_split_kill_" + l + ".png", settingsScene(l, settingsTabNetwork, func(mb *mockBackend) {
				mb.snap.KillSwitchActive = true
				mb.prefs.SplitTunnel.Mode = settings.SplitTunnelInclude
			})},
			namedScene{"SettingsSubscriptions_" + l, "desktop_settings_subscriptions_" + l + ".png", settingsScene(l, settingsTabSubs, nil)},
			namedScene{"SettingsUpdates_" + l, "desktop_settings_updates_" + l + ".png", settingsScene(l, settingsTabUpdates, func(mb *mockBackend) {
				mb.latest = sampleRelease()
			})},
			namedScene{"ProfilesSheet_" + l, "desktop_profiles_sheet_" + l + ".png", func() (*UI, error) {
				ui, err := buildProfilesSheetScene()
				if err != nil {
					return nil, err
				}
				ui.applyLanguageSetting(l, true)
				return ui, nil
			}},
			namedScene{"DiagnosticsSheet_" + l, "desktop_diagnostics_sheet_" + l + ".png", func() (*UI, error) {
				ui, err := buildDiagnosticsSheetScene()
				if err != nil {
					return nil, err
				}
				ui.applyLanguageSetting(l, true)
				ui.SeedDiagnoseReport(4, 4, "complete", core.DiagnoseResult{
					ServerIndex: 0, ServerName: "nl-ams-1", Connected: true, HandshakeMs: 84,
					Throughput: 8.96, UDPAnswered: 4, UDPSent: 4, UDPRTT: 18 * time.Millisecond,
				})
				return ui, nil
			}},
			namedScene{"DiagnosticsLogs_" + l, "desktop_diagnostics_logs_" + l + ".png", logsTabScene(l, 0, "")},
			namedScene{"DiagnosticsBundle_" + l, "desktop_diagnostics_bundle_" + l + ".png", func() (*UI, error) {
				ui, err := buildDiagnosticsSheetScene()
				if err != nil {
					return nil, err
				}
				ui.applyLanguageSetting(l, true)
				ui.SeedDiagnoseReport(4, 4, "complete", core.DiagnoseResult{
					ServerIndex: 0, ServerName: "nl-ams-1", Connected: true, HandshakeMs: 84,
					Throughput: 8.96, UDPAnswered: 4, UDPSent: 4, UDPRTT: 18 * time.Millisecond,
				})
				ui.diagScrollList.ScrollToEnd = true // show the bundle section
				return ui, nil
			}},
			namedScene{"DiagnosticsLogsWarn_" + l, "desktop_diagnostics_logs_warn_" + l + ".png", logsTabScene(l, 2, "")},
			namedScene{"DiagnosticsLogsNoMatch_" + l, "desktop_diagnostics_logs_nomatch_" + l + ".png", logsTabScene(l, 0, "zzz-no-such-entry")},
			namedScene{"RetainedSparkline_" + l, "desktop_retained_sparkline_" + l + ".png", retainedSparklineScene(l)},
		)
	}
	return out
}

// logsTabScene opens Diagnostics on the Logs tab with a level filter index
// (0 All, 1 Info, 2 Warn, 3 Error) and an optional query.
func logsTabScene(lang string, level int, query string) func() (*UI, error) {
	return func() (*UI, error) {
		ui, err := buildConnectedScene()
		if err != nil {
			return nil, err
		}
		ui.applyLanguageSetting(lang, true)
		ui.diagTab = diagTabLogs
		ui.logLevel = level
		ui.logQueryEd.SetText(query)
		ui.OpenSheet(SheetDiagnostics, time.Time{})
		return ui, nil
	}
}

// retainedSparklineScene shows the dimmed sparkline history kept after a
// session ended (counters and band in tertiary bone, no live readouts).
func retainedSparklineScene(lang string) func() (*UI, error) {
	return func() (*UI, error) {
		ui, err := buildConnectedScene()
		if err != nil {
			return nil, err
		}
		ui.applyLanguageSetting(lang, true)
		_ = layoutFrame(ui, 440, 680, 1.0) // observe the session first
		_ = ui.backend.StopSession(context.Background())
		return ui, nil
	}
}

func TestI18nCatalogParityAndPlurals(t *testing.T) {
	for k := range catalogEN {
		if _, ok := catalogRU[k]; !ok {
			t.Errorf("catalogRU missing key %q", k)
		}
	}
	for k := range catalogRU {
		if _, ok := catalogEN[k]; !ok {
			t.Errorf("catalogEN missing key %q (present only in RU)", k)
		}
	}
	for k, v := range catalogEN {
		if strings.Count(v, "%") != strings.Count(catalogRU[k], "%") {
			t.Errorf("format verb mismatch for %q: EN %q vs RU %q", k, v, catalogRU[k])
		}
	}
	for k := range pluralsEN {
		if _, ok := pluralsRU[k]; !ok {
			t.Errorf("pluralsRU missing %q", k)
		}
	}
	ru := NewLocalizer(LangRU)
	cases := map[int]string{0: "0 серверов", 1: "1 сервер", 2: "2 сервера", 4: "4 сервера", 5: "5 серверов", 11: "11 серверов", 12: "12 серверов", 21: "21 сервер", 22: "22 сервера", 111: "111 серверов"}
	for n, want := range cases {
		if got := ru.N("servers", n); got != want {
			t.Errorf("RU plural %d: got %q want %q", n, got, want)
		}
	}
	en := NewLocalizer(LangEN)
	if got := en.N("servers", 1); got != "1 server" {
		t.Errorf("EN plural 1: %q", got)
	}
	if got := en.N("servers", 3); got != "3 servers" {
		t.Errorf("EN plural 3: %q", got)
	}
	if got := ru.Bytes(12_400_000); got != "12.4 МБ" {
		t.Errorf("RU bytes: %q", got)
	}
	if got := ru.Latency(84, true, false); got != "84 мс" {
		t.Errorf("RU latency: %q", got)
	}
	if got := ru.ModeReason("helper not installed"); got != "помощник не установлен" {
		t.Errorf("RU mode reason: %q", got)
	}
}

// TestI18nEveryUsedKeyExists scans the UI sources for translation calls and
// verifies each referenced key exists, so typos never render raw keys.
func TestI18nEveryUsedKeyExists(t *testing.T) {
	keyRe := regexp.MustCompile(`\b(?:u\.t|u\.tf|loc\.T|loc\.F|l\.T|l\.F)\("([^"]+)"`)
	pluralRe := regexp.MustCompile(`\.N\("([^"]+)"`)
	files := []string{"app.go", "sheets.go", "settings_sheet.go", "primitives.go", "i18n.go"}
	seen := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range keyRe.FindAllStringSubmatch(string(src), -1) {
			seen++
			if _, ok := catalogEN[m[1]]; !ok {
				t.Errorf("%s: translation key %q missing from catalog", f, m[1])
			}
		}
		for _, m := range pluralRe.FindAllStringSubmatch(string(src), -1) {
			if _, ok := pluralsEN[m[1]]; !ok {
				t.Errorf("%s: plural key %q missing", f, m[1])
			}
		}
	}
	if seen < 150 {
		t.Fatalf("expected the UI to use many translation keys, found only %d", seen)
	}
}

func TestDetectLanguageFromLocaleEnvironment(t *testing.T) {
	cases := []struct {
		env      map[string]string
		platform []string
		want     Lang
	}{
		{map[string]string{"LANG": "ru_RU.UTF-8"}, nil, LangRU},
		{map[string]string{"LANG": "en_US.UTF-8"}, nil, LangEN},
		{map[string]string{"LC_ALL": "ru_RU.UTF-8", "LANG": "en_US.UTF-8"}, nil, LangRU},
		{map[string]string{"LC_MESSAGES": "en_GB.UTF-8", "LANG": "ru_RU.UTF-8"}, nil, LangEN},
		{map[string]string{"LANGUAGE": "ru:en", "LANG": "en_US.UTF-8"}, nil, LangRU},
		{map[string]string{"LANGUAGE": "ru", "LANG": "C"}, nil, LangEN}, // LANGUAGE ignored in C locale
		{map[string]string{"LANG": "de_DE.UTF-8"}, nil, LangEN},
		{map[string]string{}, []string{"ru-RU", "en-US"}, LangRU},
		{map[string]string{}, []string{"fr-FR"}, LangEN},
		{map[string]string{}, nil, LangEN},
	}
	for i, c := range cases {
		got := detectLanguage(func(k string) string { return c.env[k] }, func() []string { return c.platform })
		if got != c.want {
			t.Errorf("case %d (%v / %v): got %s want %s", i, c.env, c.platform, got, c.want)
		}
	}
	if ResolveLanguage("ru") != LangRU || ResolveLanguage("en") != LangEN {
		t.Fatalf("explicit language settings must not consult the OS locale")
	}
}

// TestLocalizedLabelsFitWithoutClipping measures every fixed-width control
// label in both languages at the 400dp minimum window width.
func TestLocalizedLabelsFitWithoutClipping(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 600)),
	}
	width := func(st theme.TextStyle, s string) int {
		return measureStyledText(gtx, ui.shaper, st, 1, s).Size.X
	}
	const windowMin = 400
	innerW := windowMin - 2*int(theme.GutterDesktop)
	segPad := int(theme.Space16)
	fitsTrack := func(name string, labels []string, trackW int) {
		need := 0
		for _, l := range labels {
			need += width(theme.StyleLabelSmall, l) + segPad
		}
		if need > trackW-2*int(theme.SegmentedPad) {
			t.Errorf("%s labels %q need %ddp but track is %ddp", name, labels, need, trackW)
		}
	}
	for _, lang := range []Lang{LangEN, LangRU} {
		l := NewLocalizer(lang)
		// Hero mode selector: proportional segments fitting within 365dp sliding track (mode-*.svg).
		modeNeed := 0
		for _, k := range []string{"mode.local", "mode.proxy", "mode.tun"} {
			modeNeed += width(pmStyleButtonSec, l.T(k)) + 20
		}
		if modeNeed > int(ModeTrackW)-2*int(ModeTrackPad) {
			t.Errorf("[%s] mode track labels need %ddp, exceed %ddp inner track", lang, modeNeed, int(ModeTrackW)-2*int(ModeTrackPad))
		}
		fitsTrack(string(lang)+" settings tabs", []string{l.T("set.tab.general"), l.T("set.tab.network"), l.T("set.tab.subs"), l.T("set.tab.updates")}, innerW)
		fitsTrack(string(lang)+" split modes", []string{l.T("set.split.off"), l.T("set.split.exclude"), l.T("set.split.include")}, innerW)
		fitsTrack(string(lang)+" language", []string{l.T("set.lang.auto"), "English", "Русский"}, innerW)
		h := l.T("unit.h")
		fitsTrack(string(lang)+" intervals", []string{l.T("common.off"), "6 " + h, "12 " + h, "24 " + h},
			innerW-width(theme.StyleCaption, l.T("set.autoUpdate"))-int(theme.Space12))

		// Connect key labels.
		for _, k := range []string{"key.import", "key.connect", "key.disconnect", "key.disconnecting", "key.cancel"} {
			if w := width(theme.StyleButtonPrimary, l.T(k)); w > innerW-2*int(theme.ConnectKeyLEDInset)-2*int(theme.IconSize) {
				t.Errorf("[%s] connect key label %q too wide: %ddp", lang, l.T(k), w)
			}
		}

		// Top bar: wordmark + health dot + three ghost buttons (short Diag fallback).
		ghost := func(s string) int { return width(theme.StyleLabelSmall, s) + 2*int(theme.ButtonGhostPadH) }
		left := int(theme.GutterDesktop) + width(theme.StyleWordmark, "protoM") + int(theme.Space8) + int(theme.StatusDotTopBar) + int(theme.Space16)
		right := ghost(l.T("nav.profiles")) + ghost(l.T("nav.diagnosticsShort")) + ghost(l.T("nav.settings")) + 2*int(theme.Space4) + int(theme.GutterDesktop)
		if left+right > windowMin {
			t.Errorf("[%s] top bar overflows at %ddp: needs %ddp", lang, windowMin, left+right)
		}
	}
}

func TestLanguageSwitchUpdatesUIAndTrayLive(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan Lang, 2)
	ui.SetOnLanguageChanged(func(l Lang) { changed <- l })
	if got := ui.TrayState().Labels.Quit; got != "Quit" {
		t.Fatalf("EN tray label = %q", got)
	}
	ui.SetLanguageSetting(LangSettingRU)
	select {
	case l := <-changed:
		if l != LangRU {
			t.Fatalf("callback lang = %s", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("language change callback not fired")
	}
	if mb.GetSettings().Language != LangSettingRU {
		t.Fatalf("language not persisted: %q", mb.GetSettings().Language)
	}
	st := ui.TrayState()
	if st.Labels.Quit != "Выйти" || st.Labels.Connect != "Подключить" {
		t.Fatalf("tray labels not localized: %+v", st.Labels)
	}
	if !strings.HasPrefix(st.StatusLine(), "Статус: Отключено") {
		t.Fatalf("tray status line = %q", st.StatusLine())
	}
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.t("key.connect") != "Подключить" {
		t.Fatalf("UI strings not switched")
	}
}

func TestPersistedProfileAndModeRestoreAndAutoConnect(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.selectActiveProfile("p-travel", mb.Snapshot())
	ui.SelectMode(core.ModeTUN)
	if p := mb.GetSettings(); p.SelectedProfileID != "p-travel" || p.SelectedMode != "tun" {
		t.Fatalf("selection not persisted: %+v", p)
	}

	// A fresh UI (next launch) restores both.
	ui2, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ui2.ActiveProfileID() != "p-travel" || ui2.SelectedMode() != core.ModeTUN {
		t.Fatalf("restore failed: profile=%q mode=%q", ui2.ActiveProfileID(), ui2.SelectedMode())
	}
	if ui2.AutoConnectOnLaunch() {
		t.Fatalf("auto-connect must be off by default")
	}
	_, _ = mb.UpdateSettings(func(s *settings.Settings) error { s.AutoConnect = true; return nil })
	if !ui2.AutoConnectOnLaunch() {
		t.Fatalf("auto-connect did not trigger")
	}
	deadline := time.Now().Add(2 * time.Second)
	for mb.Snapshot().State != core.StateRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	snap := mb.Snapshot()
	if snap.State != core.StateRunning || snap.ProfileID != "p-travel" || snap.Mode != core.ModeTUN {
		t.Fatalf("auto-connect started wrong session: %+v", snap)
	}
	if ui2.AutoConnectOnLaunch() {
		t.Fatalf("auto-connect must not restart a running session")
	}
	// Tray reflects the live session.
	if st := ui2.TrayState(); st.Status != "connected" || st.Mode != "tun" || st.ProfileName != "Travel" {
		t.Fatalf("tray state = %+v", st)
	}
}

func TestTrayControlsAreRaceFreeWithFrames(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.SetReducedMotion(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			_ = ui.TrayState()
			switch i % 4 {
			case 0:
				ui.SelectModeByName("tun")
			case 1:
				ui.ToggleConnect()
			case 2:
				ui.SelectModeByName("local")
			case 3:
				ui.SetLanguageSetting([]string{"en", "ru", "auto"}[i%3])
			}
		}
	}()
	for i := 0; i < 40; i++ {
		_ = layoutFrame(ui, 440, 680, 1.0)
	}
	<-done
}

func TestSettingsActionsSplitKillSubscriptionsUpdates(t *testing.T) {
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	ui.OpenSheet(SheetSettings, time.Time{})

	// Split-tunnel entry validation.
	for raw, want := range map[string]string{"Example.COM": "example.com", "*.corp.internal": "*.corp.internal", "sub.example.org.": "sub.example.org"} {
		if got, ok := normalizeDomainEntry(raw); !ok || got != want {
			t.Errorf("domain %q -> %q,%v", raw, got, ok)
		}
	}
	for _, bad := range []string{"", "exa mple.com", "http://x.com", "-bad.com", "a..b"} {
		if _, ok := normalizeDomainEntry(bad); ok {
			t.Errorf("domain %q should be rejected", bad)
		}
	}
	for raw, want := range map[string]string{"10.1.2.3/8": "10.0.0.0/8", "192.168.1.1": "192.168.1.1/32", "2001:db8::1/32": "2001:db8::/32"} {
		if got, ok := normalizeCIDREntry(raw); !ok || got != want {
			t.Errorf("cidr %q -> %q,%v", raw, got, ok)
		}
	}
	if _, ok := normalizeCIDREntry("10.0.0.0/33"); ok {
		t.Errorf("invalid CIDR accepted")
	}
	if !ui.saveSplitTunnel(settings.SplitTunnelSettings{Mode: settings.SplitTunnelExclude, Domains: []string{"example.com"}, CIDRs: []string{"10.0.0.0/8"}}) {
		t.Fatalf("saveSplitTunnel failed")
	}
	if got := mb.GetSettings().SplitTunnel; got.Mode != settings.SplitTunnelExclude || len(got.Domains) != 1 || len(got.CIDRs) != 1 {
		t.Fatalf("split tunnel not persisted: %+v", got)
	}

	// Kill switch disengage from banner/settings.
	mb.mu.Lock()
	mb.snap.KillSwitchActive = true
	mb.mu.Unlock()
	ui.disengageKillSwitchAsync()
	waitFor(t, func() bool { return !mb.Snapshot().KillSwitchActive })

	// Subscription add -> async -> drained on next frame.
	ui.addSubscriptionAsync("EU", "https://sub.example.net/x", true, 24)
	waitFor(t, func() bool {
		ui.asyncMu.Lock()
		defer ui.asyncMu.Unlock()
		return !ui.set.async.subAdding
	})
	_ = layoutFrame(ui, 440, 680, 1.0)
	if len(ui.prefs.Subscriptions) != 1 || ui.prefs.Subscriptions[0].Name != "EU" {
		t.Fatalf("subscription not reflected in UI prefs: %+v", ui.prefs.Subscriptions)
	}

	// Update check -> footer chip + skip.
	mb.mu.Lock()
	mb.latest = sampleRelease()
	mb.mu.Unlock()
	ui.checkForUpdateAsync()
	waitFor(t, func() bool {
		ui.asyncMu.Lock()
		defer ui.asyncMu.Unlock()
		return !ui.set.async.checking
	})
	if rel := ui.availableUpdate(); rel == nil || rel.Version != "1.2.0" {
		t.Fatalf("available update not surfaced: %+v", rel)
	}
	ui.updatePrefs(func(s *settings.Settings) { s.SkippedVersion = "1.2.0" })
	if ui.availableUpdate() != nil {
		t.Fatalf("skipped version must hide the update chip")
	}

	// Install triggers the restart hook. The worker hands its result to the
	// next frame, so keep rendering frames until the hook fires.
	restarted := make(chan struct{}, 1)
	ui.SetOnRestart(func() { restarted <- struct{}{} })
	ui.installUpdateAsync(sampleRelease())
	deadline := time.Now().Add(3 * time.Second)
	for {
		_ = layoutFrame(ui, 440, 680, 1.0)
		select {
		case <-restarted:
			goto restartDone
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("restart hook not invoked after install")
		}
		time.Sleep(5 * time.Millisecond)
	}
restartDone:

	// Subscription URLs (which may embed tokens) never reach rendered text.
	if name := subscriptions.RedactURL("https://user:pw@sub.example.net/u/tok"); strings.Contains(name, "pw") {
		t.Fatalf("RedactURL leaked credentials: %q", name)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- Live throughput sparkline ---------------------------------------------------

func TestSparklineScaleAndPoints(t *testing.T) {
	if got := sparklineScale(nil, nil); got != sparkScaleFloorBps {
		t.Fatalf("empty scale = %v, want floor %v", got, sparkScaleFloorBps)
	}
	if got := sparklineScale([]float64{1000}, []float64{2000}); got != sparkScaleFloorBps {
		t.Fatalf("near-idle traffic must stay on the floor scale, got %v", got)
	}
	if got := sparklineScale([]float64{1_000_000}, []float64{50_000}); got != 1_150_000 {
		t.Fatalf("scale = %v, want peak*1.15", got)
	}

	// 3 samples in 60 slots: right-aligned, newest exactly on the right edge.
	pts := sparklinePoints([]float64{0, 50, 100}, 60, 590, 10, 110, 100)
	if len(pts) != 3 {
		t.Fatalf("points = %d", len(pts))
	}
	if pts[2].X != 590 || pts[1].X != 580 || pts[0].X != 570 {
		t.Fatalf("x not right-aligned: %+v", pts)
	}
	if pts[0].Y != 110 || pts[1].Y != 60 || pts[2].Y != 10 {
		t.Fatalf("y mapping wrong (0 B/s must sit on the baseline): %+v", pts)
	}
	// Over-scale clamps to the top, negative/NaN rest on the baseline.
	nan := 0.0
	nan = nan / nan
	pts = sparklinePoints([]float64{500, -4, nan}, 3, 100, 0, 50, 100)
	if pts[0].Y != 0 || pts[1].Y != 50 || pts[2].Y != 50 {
		t.Fatalf("clamping wrong: %+v", pts)
	}
	if sparklinePoints(nil, 60, 100, 0, 50, 100) != nil {
		t.Fatalf("no samples must produce no points")
	}
}

func TestRateFormattingLocalized(t *testing.T) {
	en, ru := NewLocalizer(LangEN), NewLocalizer(LangRU)
	cases := []struct {
		bps    float64
		en, ru string
	}{
		{0, "0 B/s", "0 Б/с"},
		{-5, "0 B/s", "0 Б/с"},
		{999, "999 B/s", "999 Б/с"},
		{1_240_000, "1.2 MB/s", "1.2 МБ/с"},
		{312_000, "312.0 KB/s", "312.0 КБ/с"},
	}
	for _, c := range cases {
		if got := en.Rate(c.bps); got != c.en {
			t.Errorf("EN Rate(%v) = %q want %q", c.bps, got, c.en)
		}
		if got := ru.Rate(c.bps); got != c.ru {
			t.Errorf("RU Rate(%v) = %q want %q", c.bps, got, c.ru)
		}
	}
}

func TestThroughputBandVisibilityAndGeometry(t *testing.T) {
	// Idle, never connected, no samples: hidden (calm idle screen).
	mb := newMockBackend()
	mb.profiles = buildSampleProfiles()
	ui, err := newSceneUI(mb)
	if err != nil {
		t.Fatal(err)
	}
	_ = layoutFrame(ui, 440, 680, 1.0)
	if _, _, show := ui.throughputBandState(mb.Snapshot()); show {
		t.Fatalf("idle screen without a session must not show the sparkline")
	}

	// Running before the first 1 s sample: shown as a flat live baseline.
	mb.mu.Lock()
	mb.snap = core.Snapshot{SessionID: 1, State: core.StateRunning, Mode: core.ModeLocal, ProfileID: "p-home"}
	mb.mu.Unlock()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if s, live, show := ui.throughputBandState(mb.Snapshot()); !show || !live || len(s) != 0 {
		t.Fatalf("running with no samples: show=%v live=%v n=%d", show, live, len(s))
	}

	// Live samples, then Stop: retained (dimmed, not live) history.
	mb.mu.Lock()
	mb.traffic = sampleTraffic(60)
	mb.mu.Unlock()
	_ = layoutFrame(ui, 440, 680, 1.0)
	_ = mb.StopSession(context.Background())
	_ = layoutFrame(ui, 440, 680, 1.0)
	if s, live, show := ui.throughputBandState(mb.Snapshot()); !show || live || len(s) != 60 {
		t.Fatalf("retained: show=%v live=%v n=%d", show, live, len(s))
	}

	// Geometry: below the wire counters, clear of the telemetry strip, never
	// taller than 48dp, hidden rather than overlapping when space runs out.
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	topBar := int(theme.TopBarHeight) + 1
	counterBottom := topBar + int(theme.HeroCounterWireY) + 16
	telem := int(theme.TelemetryHeight) + int(theme.FooterHeight)
	for _, c := range []struct {
		name         string
		w, h, banner int
		wantShow     bool
	}{
		{"default 440x680", 440, 680, 0, true},
		{"tall 640x760", 640, 760, 0, true},
		{"default + banner", 440, 680, 44, true},
		{"minimum 400x600", 400, 600, 0, true},
		{"minimum + banner", 400, 600, 44, true},
		{"minimum + tall banner", 400, 600, 88, true},
	} {
		heroTop := topBar + c.banner
		heroEnd := heroTop + int(theme.HeroHeight)
		bottomStart := max(heroEnd, c.h-telem)
		r, ok := throughputBandRect(gtx, c.w, heroTop, bottomStart)
		if ok != c.wantShow {
			t.Errorf("%s: show=%v want %v (rect %v)", c.name, ok, c.wantShow, r)
			continue
		}
		if !ok {
			continue
		}
		if r.Min.Y < counterBottom+c.banner+int(sparkGapCompact) {
			t.Errorf("%s: band %v crowds the counters (end %d)", c.name, r, counterBottom+c.banner)
		}
		if r.Max.Y > bottomStart-int(sparkGapCompact) {
			t.Errorf("%s: band %v overlaps telemetry at %d", c.name, r, bottomStart)
		}
		if r.Dy() > int(sparkMaxH) || r.Dy() < int(sparkMinH) {
			t.Errorf("%s: band height %d outside [%d,%d]", c.name, r.Dy(), int(sparkMinH), int(sparkMaxH))
		}
		if r.Min.X != int(theme.GutterDesktop) || r.Max.X != c.w-int(theme.GutterDesktop) {
			t.Errorf("%s: band %v not aligned to gutters", c.name, r)
		}
	}
	if r, ok := throughputBandRect(gtx, 440, topBar, max(topBar+int(theme.HeroHeight), 680-telem)); !ok || r.Dy() < 44 {
		t.Errorf("default window must get the full 44-48dp sparkline, got %v", r)
	}
}

// ---- Logs tab, filters and bundle export -------------------------------------------

func TestLogsTabFilterCopyClearAndRedaction(t *testing.T) {
	for _, lang := range []string{LangSettingEN, LangSettingRU} {
		t.Run(lang, func(t *testing.T) {
			ui, err := logsTabScene(lang, 0, "")()
			if err != nil {
				t.Fatal(err)
			}
			mb := ui.backend.(*mockBackend)
			for _, sz := range [][2]int{{440, 680}, {400, 600}, {640, 760}} {
				_ = layoutFrame(ui, sz[0], sz[1], 1.0)
			}
			if n := len(mb.Logs("", "")); n != 7 {
				t.Fatalf("seeded logs = %d", n)
			}

			// Level strip on Overview Logs panel (All=0, INFO=1, DEBUG=2, WARN=3, ERROR=4).
			ui.overview.logsToolbarOpen = true
			_ = layoutFrame(ui, 1440, 900, 1.0)
			ui.overview.logsLevelBtns[3].Click()
			_ = layoutFrame(ui, 1440, 900, 1.0)
			if overviewLogLevels[ui.overview.logsLevel] != "warn" {
				t.Fatalf("warn chip not applied: %q", overviewLogLevels[ui.overview.logsLevel])
			}
			for _, e := range ui.filteredLogs() {
				if e.Level != logbuf.LevelWarn {
					t.Fatalf("warn filter leaked %+v", e)
				}
			}
			ui.overview.logsLevelBtns[4].Click()
			_ = layoutFrame(ui, 1440, 900, 1.0)
			if got := ui.filteredLogs(); len(got) != 1 || got[0].Level != logbuf.LevelError {
				t.Fatalf("error filter = %+v", got)
			}

			// Query filter combines with the level (case-insensitive).
			ui.overview.logsLevel = 0
			ui.overview.logsSearchEd.SetText("  DNS ")
			_ = layoutFrame(ui, 1440, 900, 1.0)
			if got := ui.filteredLogs(); len(got) != 1 || got[0].Component != "dns" {
				t.Fatalf("query filter = %+v", got)
			}
			ui.overview.logsSearchEd.SetText("")

			// Copy text is redacted (the subscription token never appears) and
			// uses the viewer's columns.
			text := formatLogsForCopy(mb.Logs("", ""))
			for _, secret := range []string{"secret-token-123", "token=abc"} {
				if strings.Contains(text, secret) {
					t.Fatalf("copied logs leak %q:\n%s", secret, text)
				}
			}
			if !strings.Contains(text, "WARN  balance: de-fra-2 cooling") || !strings.Contains(text, "ERROR subs:") {
				t.Fatalf("copy format unexpected:\n%s", text)
			}
			ui.overview.logsCopyBtn.Click()
			_ = layoutFrame(ui, 1440, 900, 1.0)
			if ui.toastText != ui.t("toast.copied") {
				t.Fatalf("copy toast = %q", ui.toastText)
			}

			// Clear empties the ring and shows the empty state next frame.
			ui.overview.logsClearBtn.Click()
			_ = layoutFrame(ui, 1440, 900, 1.0)
			_ = layoutFrame(ui, 440, 680, 1.0)
			if n := len(mb.Logs("", "")); n != 0 {
				t.Fatalf("clear left %d entries", n)
			}
			if ui.toastText != ui.t("toast.logsCleared") {
				t.Fatalf("clear toast = %q", ui.toastText)
			}
		})
	}
	if logLevelTag("warning") != "WARN" || logLevelTag("") != "INFO" || logLevelTag(logbuf.LevelError) != "ERROR" {
		t.Fatalf("level tags wrong")
	}
	if logLevelColor(logbuf.LevelWarn) != theme.StatusWarning || logLevelColor(logbuf.LevelError) != theme.StatusDanger || logLevelColor(logbuf.LevelInfo) != theme.TextSecondary {
		t.Fatalf("level colors must be bone / ochre / brick")
	}
}

func TestDiagnosticBundleExportSavedAndMemoryOnly(t *testing.T) {
	// Persistent: file written with 0600 perms, path toast, report included.
	ui, err := buildDiagnosticsSheetScene()
	if err != nil {
		t.Fatal(err)
	}
	mb := ui.backend.(*mockBackend)
	dir := t.TempDir()
	mb.exportDir = dir
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.diagPage.exportBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	waitFor(t, func() bool { return !ui.isExporting() && mb.exportCallsN() == 1 })
	_ = layoutFrame(ui, 440, 680, 1.0)
	if !strings.HasPrefix(ui.toastText, strings.TrimSuffix(ui.t("toast.bundleSaved"), "%s")) {
		t.Fatalf("saved toast = %q", ui.toastText)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "protom-diag-*.json"))
	if len(files) != 1 {
		t.Fatalf("bundle files = %v", files)
	}
	st, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("bundle perms = %v", st.Mode().Perm())
	}
	data, _ := os.ReadFile(files[0])
	if strings.Contains(string(data), "secret-token-123") {
		t.Fatalf("bundle leaks a subscription token")
	}
	if mb.exportedDiagText() == "" || !strings.Contains(mb.exportedDiagText(), "nl-ams-1") {
		t.Fatalf("export must include the current diagnose report, got %q", mb.exportedDiagText())
	}

	// Memory-only: nothing written, redacted bundle goes to the clipboard,
	// triggered from the Logs tab footer in Russian.
	ui2, err := logsTabScene(LangSettingRU, 0, "")()
	if err != nil {
		t.Fatal(err)
	}
	mb2 := ui2.backend.(*mockBackend)
	ui2.overview.logsToolbarOpen = true
	_ = layoutFrame(ui2, 1440, 900, 1.0)
	ui2.overview.logsExportBtn.Click()
	_ = layoutFrame(ui2, 1440, 900, 1.0)
	waitFor(t, func() bool {
		ui2.asyncMu.Lock()
		defer ui2.asyncMu.Unlock()
		return !ui2.exportBusy && (ui2.pendingClipboard != "" || ui2.pendingToast != "")
	})
	ui2.asyncMu.Lock()
	clipText := ui2.pendingClipboard
	ui2.asyncMu.Unlock()
	if clipText == "" || strings.Contains(clipText, "secret-token-123") {
		t.Fatalf("memory-only bundle clipboard content invalid (len %d)", len(clipText))
	}
	_ = layoutFrame(ui2, 440, 680, 1.0)
	if ui2.toastText != "Бандл скопирован в буфер обмена" {
		t.Fatalf("RU memory-only toast = %q", ui2.toastText)
	}
	if mb2.exportCallsN() != 1 {
		t.Fatalf("export calls = %d", mb2.exportCallsN())
	}

	// Failure surfaces a toast and re-enables the button.
	mb2.mu.Lock()
	mb2.exportErr = errors.New("disk full")
	mb2.mu.Unlock()
	ui2.exportBundleAsync()
	waitFor(t, func() bool { return !ui2.isExporting() && mb2.exportCallsN() == 2 })
	_ = layoutFrame(ui2, 440, 680, 1.0)
	if ui2.toastText != "Не удалось экспортировать бандл" {
		t.Fatalf("RU failure toast = %q", ui2.toastText)
	}

	if got := shortenPath("/var/lib/protom/state/exports/very/long/nested/protom-diag-20261217-120000.json", 44); got != "…"+string(filepath.Separator)+filepath.Join("nested", "protom-diag-20261217-120000.json") {
		t.Fatalf("shortenPath = %q", got)
	}
}

func (m *mockBackend) exportCallsN() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.exportCalls
}

func (m *mockBackend) exportedDiagText() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.exportedDiag
}

// TestDiagnosticsTabsAndLogsLabelsFit checks the new segmented tracks fit in
// both languages at the 400dp minimum window.
func TestDiagnosticsTabsAndLogsLabelsFit(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(400, 600))}
	width := func(st theme.TextStyle, s string) int { return measureStyledText(gtx, ui.shaper, st, 1, s).Size.X }
	innerW := 400 - 2*int(theme.GutterDesktop)
	for _, lang := range []Lang{LangEN, LangRU} {
		l := NewLocalizer(lang)
		need := 2 * int(theme.SegmentedPad)
		for _, k := range []string{"log.all", "log.info", "log.warn", "log.error"} {
			need += width(theme.StyleLabelSmall, l.T(k)) + int(theme.Space16)
		}
		countW := width(theme.StyleMonoSmall, l.N("entries", 500))
		if need+countW+int(theme.Space12) > innerW {
			t.Errorf("[%s] level strip (%ddp) + count (%ddp) overflow %ddp", lang, need, countW, innerW)
		}
		tabs := width(theme.StyleLabelSmall, l.T("diag.tab.diag")) + width(theme.StyleLabelSmall, l.T("diag.tab.logs")) + 2*int(theme.Space16)
		if tabs > innerW {
			t.Errorf("[%s] diagnostics tabs overflow", lang)
		}
		footer := width(theme.StyleLabel, l.T("log.export")) + 2*int(theme.ButtonOutlinePadH) +
			width(theme.StyleLabelSmall, l.T("common.copy")) + width(theme.StyleLabelSmall, l.T("common.clear")) +
			4*int(theme.ButtonGhostPadH) + int(theme.Space4) + int(theme.Space8)
		if footer > innerW {
			t.Errorf("[%s] logs footer needs %ddp > %ddp", lang, footer, innerW)
		}
		// Rate readouts fit beside the TX/RX overlines in a 400dp column.
		colW := (innerW - int(theme.CounterColumnGap)) / 2
		rate := width(theme.StyleMonoSmall, "↓ "+l.Rate(999_900_000))
		if rate+width(theme.StyleOverline, l.T("cnt.rx"))+int(theme.Space8) > colW {
			t.Errorf("[%s] rate readout %ddp does not fit a %ddp counter column", lang, rate, colW)
		}
	}
}
