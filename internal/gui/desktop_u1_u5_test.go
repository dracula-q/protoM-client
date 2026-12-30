package gui

import (
	"context"
	"crypto/rand"
	"errors"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	config "github.com/dracula-q/protoM/apis/profile"
)

// =============================================================================
// U1 · Subscriptions Button & Shared Icon+Label Measurement
// =============================================================================

func TestU1_SubscriptionsAndIconLabelMeasurement(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	// Verify exact RU & EN labels for servers.openSubscriptions.
	ui.SetLanguageSetting(LangSettingRU)
	if got := ui.t("servers.openSubscriptions"); got != "Подписки" {
		t.Fatalf("RU servers.openSubscriptions = %q, want %q", got, "Подписки")
	}
	ui.SetLanguageSetting(LangSettingEN)
	if got := ui.t("servers.openSubscriptions"); got != "Subscriptions" {
		t.Fatalf("EN servers.openSubscriptions = %q, want %q", got, "Subscriptions")
	}

	// Verify unified measurement across RU/EN, scales, and font scales never clips text or icon.
	buttons := []struct {
		icon    string
		key     string
		primary bool
	}{
		{"subscriptions", "servers.openSubscriptions", false},
		{"diagnostics", "servers.probeAll", false},
		{"folder", "import.fromFile", false},
		{"copy", "import.paste", false},
		{"check", "import.check", false},
		{"refresh", "set.checkNow", false},
		{"import", "diag.exportReport", false},
		{"add", "profiles.newProfile", true},
		{"add", "subs.addSubscription", true},
		{"add", "routes.createSet", true},
		{"delete", "common.delete", false},
	}

	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui.SetLanguageSetting(lang)
		for _, dpi := range []float32{1.0, 1.5, 2.0} {
			for _, fontScale := range []float32{1.0, 1.35, 1.75} {
				var ops op.Ops
				gtx := layout.Context{
					Ops:         &ops,
					Metric:      unit.Metric{PxPerDp: dpi, PxPerSp: dpi * fontScale},
					Constraints: layout.Exact(image.Pt(1440, 900)),
				}
				for _, b := range buttons {
					lbl := ui.t(b.key)
					st := pmStyleButtonSec
					if b.primary {
						st = pmStyleButton
					}
					m := measureButtonContent(gtx, ui.shaper, st, b.icon, lbl)
					lm := measureStyledText(gtx, ui.shaper, st, 1, lbl)
					minNeed := m.padLeftPx + m.iconPx + m.gapPx + lm.Size.X + m.padRightPx
					if m.minBoxW < minNeed {
						t.Fatalf("lang=%s dpi=%.1f scale=%.2f key=%s: minBoxW=%d < minNeed=%d", lang, dpi, fontScale, b.key, m.minBoxW, minNeed)
					}
					if b.icon != "" && (m.iconPx <= 0 || m.gapPx <= 0) {
						t.Fatalf("lang=%s key=%s: expected non-zero iconPx/gapPx, got %+v", lang, b.key, m)
					}
				}
			}
		}
	}

	// Verify clicking Subscriptions button on Servers navigates cleanly to PageSubscriptions
	// (subscription sources were moved out of Servers into the Subscriptions page).
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageServers)
	ui.serversPage.tab = serversTabLibrary
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.serversPage.openSubsBtn.Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.ActivePage() != PageSubscriptions {
		t.Fatalf("clicking Subscriptions button on Servers tab: ActivePage=%v, want PageSubscriptions", ui.ActivePage())
	}
}

// =============================================================================
// U2 · Zero-Lag Add Server (4 Entry Points + 20+ Runs + 2s Simulated Slow Store)
// =============================================================================

type slowImportMockBackend struct {
	*mockBackend
	mu           sync.Mutex
	previewDelay time.Duration
	saveDelay    time.Duration
	saveErr      error
	saveCalls    atomic.Int32
	previewCalls atomic.Int32
	existingAddr string
}

func (s *slowImportMockBackend) PreviewImport(raw []byte, allowExternal bool) profiles.ImportPreview {
	p, _ := s.PreviewImportContext(context.Background(), raw, allowExternal)
	return p
}

func (s *slowImportMockBackend) PreviewImportContext(ctx context.Context, raw []byte, allowExternal bool) (profiles.ImportPreview, error) {
	s.previewCalls.Add(1)
	if s.previewDelay > 0 {
		t := time.NewTimer(s.previewDelay)
		select {
		case <-ctx.Done():
			t.Stop()
			return profiles.ImportPreview{}, ctx.Err()
		case <-t.C:
		}
	}
	prev := profiles.PreviewImportSyntax(raw, profiles.BundleImportOptions{AllowExternalListen: allowExternal})
	if s.existingAddr != "" {
		for i := range prev.Servers {
			if prev.Servers[i].Address == s.existingAddr {
				prev.Servers[i].DuplicateOfServerID = "srv-existing-1"
				prev.DuplicateCount++
			}
		}
	}
	return prev, nil
}

func (s *slowImportMockBackend) ImportBundle(raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	return s.ImportBundleContext(context.Background(), raw, opts, forceMemory)
}

func (s *slowImportMockBackend) ImportBundleContext(ctx context.Context, raw []byte, opts profiles.BundleImportOptions, forceMemory bool) (profiles.BundleImportResult, error) {
	s.saveCalls.Add(1)
	s.mu.Lock()
	delay := s.saveDelay
	retErr := s.saveErr
	s.mu.Unlock()
	if delay > 0 {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return profiles.BundleImportResult{}, ctx.Err()
		case <-t.C:
		}
	}
	if retErr != nil {
		return profiles.BundleImportResult{}, retErr
	}
	return profiles.BundleImportResult{
		CreatedProfiles:  []profiles.ProfileMeta{{ID: "p-new-1", Name: "Added"}},
		PrimaryProfileID: "p-new-1",
		AddedServers:     []profiles.ServerMeta{{ID: "srv-new-1", Name: "Added"}},
	}, nil
}

func (s *slowImportMockBackend) Connections() []core.ConnectionRecord                    { return nil }
func (s *slowImportMockBackend) ListServers() []profiles.ServerMeta                      { return nil }
func (s *slowImportMockBackend) UpdateServerName(string, string) error                   { return nil }
func (s *slowImportMockBackend) DuplicateServer(string, string) error                    { return nil }
func (s *slowImportMockBackend) DeleteServer(string, profiles.DeleteServerOptions) error { return nil }
func (s *slowImportMockBackend) InspectServerImpact(id string) profiles.ServerImpact {
	return profiles.ServerImpact{ServerID: id}
}
func (s *slowImportMockBackend) ProbeServerByID(context.Context, string) error { return nil }
func (s *slowImportMockBackend) CreateProfile(profiles.ProfileSpec) (ProfileSummary, error) {
	return ProfileSummary{ID: "p-1"}, nil
}
func (s *slowImportMockBackend) SaveProfile(string, profiles.ProfileSpec) error { return nil }
func (s *slowImportMockBackend) DuplicateProfile(string) (ProfileSummary, error) {
	return ProfileSummary{ID: "p-dup"}, nil
}
func (s *slowImportMockBackend) SaveProfileRoutes(string, []profiles.RouteRule) error { return nil }
func (s *slowImportMockBackend) ListRuleSets() []profiles.RuleSet                     { return nil }
func (s *slowImportMockBackend) UpsertRuleSet(rs profiles.RuleSet) (profiles.RuleSet, error) {
	return rs, nil
}
func (s *slowImportMockBackend) InspectRuleSetImpact(id string) profiles.RuleSetImpact {
	return profiles.RuleSetImpact{RuleSetID: id}
}
func (s *slowImportMockBackend) OpenProfileFile(context.Context, string) ([]byte, string, error) {
	return nil, "", platform.ErrDialogCancelled
}
func (s *slowImportMockBackend) PerAppSupport() platform.PerAppSplitCapability {
	return platform.PerAppSplitSupport()
}

func percentileDuration(samples []time.Duration, pct float64) time.Duration {
	cp := append([]time.Duration(nil), samples...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if len(cp) == 0 {
		return 0
	}
	idx := int(float64(len(cp)-1) * pct)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func makeValidTestLink(t *testing.T, name, addr string) string {
	t.Helper()
	var uid [8]byte
	var psk, sec [32]byte
	_, _ = rand.Read(uid[:])
	_, _ = rand.Read(psk[:])
	_, _ = rand.Read(sec[:])
	l := config.Link{
		Name:          name,
		Server:        addr,
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	return l.String()
}

func TestU2_AddServerLatencyAndAsyncImport(t *testing.T) {
	validLink := makeValidTestLink(t, "Edge-U2", "198.51.100.77:443")

	for _, populated := range []bool{false, true} {
		label := "empty"
		if populated {
			label = "populated"
		}
		t.Run(label, func(t *testing.T) {
			mb := newMockBackend()
			if !populated {
				mb.profiles = nil
			}
			sb := &slowImportMockBackend{
				mockBackend:  mb,
				previewDelay: 2 * time.Second, // 2s simulated slow store!
				saveDelay:    2 * time.Second,
				existingAddr: "198.51.100.77:443",
			}
			var invalidations atomic.Int32
			ui, err := NewUI(sb, func() { invalidations.Add(1) })
			if err != nil {
				t.Fatalf("NewUI: %v", err)
			}
			ui.SetReducedMotion(true)

			const runs = 24
			openLatencies := make([]time.Duration, 0, runs)
			saveFeedbackLatencies := make([]time.Duration, 0, runs)

			for i := 0; i < runs; i++ {
				ui.Navigate(PageOverview)
				_ = layoutFrame(ui, 1280, 800, 1.0)

				// Measure all 3 entry points cycling across runs.
				start := time.Now()
				switch i % 3 {
				case 0:
					if !populated {
						// Entry 1: Overview "Add server" button
						ui.connectBtn.Click()
					} else {
						// Entry 2: Sidebar "+" next to Servers
						ui.nav.serversAddBtn.Click()
					}
				case 1:
					// Entry 2: Sidebar "+" next to Servers
					ui.nav.serversAddBtn.Click()
				case 2:
					// Entry 3: Servers -> Add tab
					ui.Navigate(PageServers)
					ui.serversPage.tab = serversTabLibrary
					_ = layoutFrame(ui, 1280, 800, 1.0)
					start = time.Now()
					ui.serversPage.tabBtns[serversTabAdd].Click()
				}
				_ = layoutFrame(ui, 1280, 800, 1.0)
				elapsed := time.Since(start)
				openLatencies = append(openLatencies, elapsed)

				if ui.ActivePage() != PageServers || ui.serversPage.tab != serversTabAdd {
					t.Fatalf("run %d: expected Servers -> Add on first frame, got page=%v tab=%v", i, ui.ActivePage(), ui.serversPage.tab)
				}

				// Typing / pasting renders syntax preview immediately without waiting for 2s store.
				ui.serversPage.importEd.SetText(validLink)
				_ = layoutFrame(ui, 1280, 800, 1.0)
				if !ui.serversPage.importHasPreview || len(ui.serversPage.importPreview.Servers) != 1 {
					t.Fatalf("run %d: expected instant syntax preview, got has=%v n=%d", i, ui.serversPage.importHasPreview, len(ui.serversPage.importPreview.Servers))
				}

				// Entry 4: Save press feedback latency with 2s simulated slow store MUST be <= 100ms!
				callsBeforeFirst := sb.saveCalls.Load()
				saveStart := time.Now()
				ui.serversPage.importAddBtn.Click()
				_ = layoutFrame(ui, 1280, 800, 1.0)
				saveFeedbackLatencies = append(saveFeedbackLatencies, time.Since(saveStart))

				ui.frameMu.Lock()
				busy := ui.serversPage.importSaving
				ui.frameMu.Unlock()
				if !busy {
					t.Fatalf("run %d: expected immediate busy state on save press", i)
				}

				// Double-click while saving MUST NOT trigger duplicate write!
				ui.serversPage.importAddBtn.Click()
				_ = layoutFrame(ui, 1280, 800, 1.0)
				waitFor(t, func() bool { return sb.saveCalls.Load() >= callsBeforeFirst+1 })
				if got := sb.saveCalls.Load(); got != callsBeforeFirst+1 {
					t.Fatalf("run %d: double-submit triggered extra save call: got %d, want %d", i, got, callsBeforeFirst+1)
				}

				// Leaving page cancels/discards in-flight save cleanly without blocking!
				ui.Navigate(PageOverview)
				_ = layoutFrame(ui, 1280, 800, 1.0)
			}

			openP95 := percentileDuration(openLatencies, 0.95)
			saveP95 := percentileDuration(saveFeedbackLatencies, 0.95)
			t.Logf("U2 (%s, %d runs, 2s slow store): open p95=%v, save-feedback p95=%v", label, runs, openP95, saveP95)
			if openP95 > 100*time.Millisecond {
				t.Fatalf("U2 open p95 = %v > 100ms", openP95)
			}
			if saveP95 > 100*time.Millisecond {
				t.Fatalf("U2 save-feedback p95 = %v > 100ms", saveP95)
			}
		})
	}

	// Verify error recovery keeps draft editable AND real success switches to library only after write.
	t.Run("error_recovery_and_late_discard", func(t *testing.T) {
		mb := newMockBackend()
		sb := &slowImportMockBackend{
			mockBackend:  mb,
			previewDelay: 10 * time.Millisecond,
			saveDelay:    40 * time.Millisecond,
			saveErr:      errors.New("simulated keyring failure"),
		}
		ui, err := NewUI(sb, nil)
		if err != nil {
			t.Fatalf("NewUI: %v", err)
		}
		ui.OpenImportPage()
		ui.serversPage.importDebounceDelay = 10 * time.Millisecond
		ui.serversPage.importEd.SetText(validLink)
		_ = layoutFrame(ui, 1280, 800, 1.0)

		// Save fails -> returns to editable state with error message and draft preserved!
		ui.serversPage.importAddBtn.Click()
		_ = layoutFrame(ui, 1280, 800, 1.0)
		waitFor(t, func() bool {
			ui.frameMu.Lock()
			defer ui.frameMu.Unlock()
			return !ui.serversPage.importSaving
		})
		_ = layoutFrame(ui, 1280, 800, 1.0)
		if ui.serversPage.importFileErr == "" || ui.serversPage.importEd.Text() != validLink {
			t.Fatalf("expected error + preserved editable draft on failure, err=%q len=%d", ui.serversPage.importFileErr, ui.serversPage.importEd.Len())
		}
		if ui.serversPage.tab != serversTabAdd {
			t.Fatalf("expected to remain on Add tab after save error, got %v", ui.serversPage.tab)
		}

		// Now let save succeed -> toast announced ONLY after write completes!
		sb.mu.Lock()
		sb.saveErr = nil
		sb.mu.Unlock()
		ui.serversPage.importAddBtn.Click()
		_ = layoutFrame(ui, 1280, 800, 1.0)
		if ui.toastText != "" {
			t.Fatalf("must not announce success before write completes, got toast=%q", ui.toastText)
		}
		waitFor(t, func() bool {
			ui.frameMu.Lock()
			defer ui.frameMu.Unlock()
			return !ui.serversPage.importSaving && ui.serversPage.tab == serversTabLibrary
		})
		_ = layoutFrame(ui, 1280, 800, 1.0)
		if ui.toastText == "" {
			t.Fatal("expected success toast after real write completed")
		}
	})
}

// =============================================================================
// U3 · Zero-Lag First-Frame Tab Selection (Single Click, Stationary Mouse)
// =============================================================================

func TestU3_FirstFrameTabSelectionZeroLag(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)

	// 1. Direct drawPMTabs first-frame verification: single click on tab 2 updates
	//    rendered active tab BEFORE drawing in that exact frame!
	var btns [4]widget.Clickable
	labels := []string{"Выбор сервера", "Домены", "Наборы правил", "Приложения"}
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(900, 80)),
	}
	// Frame 0: establish layout with active=0.
	clicked, _ := drawPMTabs(gtx, ui.shaper, ui.pal, labels, 0, btns[:])
	if clicked != -1 {
		t.Fatalf("unexpected initial click %d", clicked)
	}
	// Single click on tab 2 ("Наборы правил") with NO second pointer event.
	btns[2].Click()
	ops.Reset()
	clicked, _ = drawPMTabs(gtx, ui.shaper, ui.pal, labels, 0, btns[:])
	if clicked != 2 {
		t.Fatalf("drawPMTabs single click returned %d, want 2 on first frame", clicked)
	}

	// 2. Full-page single-click first-frame test across Routes, Servers, Settings, and Dock tabs!
	// Routes: Personal rules -> Domains & sets (contextual "+ Create set" button & tab switch on Frame #1).
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabRules
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.routesPage.tabBtns[routesTabLists].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.routesPage.tab != routesTabLists {
		t.Fatalf("Routes tab did not switch on frame #1: got %v", ui.routesPage.tab)
	}
	// Rapid back-and-forth without waiting for telemetry.
	ui.routesPage.tabBtns[routesTabApps].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.routesPage.tab != routesTabApps {
		t.Fatalf("Routes tab did not switch to Apps on frame #1: got %v", ui.routesPage.tab)
	}

	// Servers: Library -> Add on Frame #1 (Sources sub-tab removed; subscriptions live on their own page).
	if serversTabCount != 2 {
		t.Fatalf("expected exactly Library and Add server tabs, got count %d", serversTabCount)
	}
	ui.Navigate(PageServers)
	ui.serversPage.tab = serversTabLibrary
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.serversPage.tabBtns[serversTabAdd].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.serversPage.tab != serversTabAdd {
		t.Fatalf("Servers tab did not switch to Add on frame #1: got %v", ui.serversPage.tab)
	}

	// Settings: General -> About on Frame #1.
	ui.Navigate(PageSettings)
	ui.dset.tab = dSetGeneral
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.dset.tabBtns[dSetAbout].Click()
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.dset.tab != dSetAbout {
		t.Fatalf("Settings tab did not switch to About on frame #1: got %v", ui.dset.tab)
	}

	// Overview Monitoring Dock compact tabs: Charts -> Logs on Frame #1!
	ui.Navigate(PageOverview)
	ui.dock.CompactActive = PanelCharts
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.dock.tabClicks[PanelLogs].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.dock.CompactActive != PanelLogs {
		t.Fatalf("Overview compact monitoring tab did not switch to Logs on frame #1: got %v", ui.dock.CompactActive)
	}
}

// =============================================================================
// U4 · Native Save-As Dialog for Diagnostic Export
// =============================================================================

func TestU4_NativeSaveAsDiagnosticExport(t *testing.T) {
	stateDir := t.TempDir()
	saveDir := t.TempDir()
	saveTarget := filepath.Join(saveDir, "отчёт-u4.json")

	var mu sync.Mutex
	var dialogCalls int
	var lastOpts platform.SaveFileDialogOptions
	dialogGate := make(chan struct{})
	var dialogMode string // "cancel", "save", "gate", "ro_error"
	var roTarget string

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               stateDir,
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
		SaveFileDialogFn: func(ctx context.Context, opts platform.SaveFileDialogOptions) (string, error) {
			mu.Lock()
			dialogCalls++
			lastOpts = opts
			mode := dialogMode
			ro := roTarget
			mu.Unlock()
			switch mode {
			case "cancel":
				return "", platform.ErrDialogCancelled
			case "gate":
				<-dialogGate
				return saveTarget, nil
			case "ro_error":
				return ro, nil
			default:
				return saveTarget, nil
			}
		},
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetParentWindowHandle("x11:1234", 0)

	// 1. Cancel creates nothing, is NOT an error, and leaves stateDir/exports absent.
	mu.Lock()
	dialogMode = "cancel"
	mu.Unlock()
	ui.exportBundleAsync()
	waitFor(t, func() bool { return !ui.isExporting() })
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if ui.toastText != "" {
		t.Fatalf("Cancel must not show an error toast, got %q", ui.toastText)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "exports")); !os.IsNotExist(err) {
		t.Fatalf("Cancel must not create stateDir/exports")
	}
	mu.Lock()
	nameRE := regexp.MustCompile(`^protom-diag-\d{8}-\d{6}\.json$`)
	if !nameRE.MatchString(lastOpts.DefaultName) {
		t.Fatalf("DefaultName = %q, want protom-diag-YYYYMMDD-HHMMSS.json", lastOpts.DefaultName)
	}
	if lastOpts.ParentWindow != "x11:1234" {
		t.Fatalf("ParentWindow = %q, want x11:1234", lastOpts.ParentWindow)
	}
	mu.Unlock()

	// 2. Single-flight guard: repeat click while dialog is open must NOT open a second dialog!
	mu.Lock()
	dialogMode = "gate"
	callsBefore := dialogCalls
	mu.Unlock()
	ui.exportBundleAsync()
	ui.exportBundleAsync() // second click while in-flight
	close(dialogGate)
	waitFor(t, func() bool { return !ui.isExporting() })
	_ = layoutFrame(ui, 1280, 800, 1.0)

	mu.Lock()
	gotCalls := dialogCalls
	mu.Unlock()
	if gotCalls != callsBefore+1 {
		t.Fatalf("single-flight guard broken: dialogCalls=%d, want %d", gotCalls, callsBefore+1)
	}

	// Verify saved file exists with 0600 perms, NO temp copy in stateDir/exports,
	// remembered directory in settings, "Open folder" toast action, and NO path logged!
	info, err := os.Stat(saveTarget)
	if err != nil {
		t.Fatalf("saved diagnostic file missing: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms, got %o", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "exports")); !os.IsNotExist(err) {
		t.Fatalf("interactive save must NEVER create temp copy in stateDir/exports")
	}
	if gotDir := lb.GetSettings().Workspace.LastExportDir; gotDir != saveDir {
		t.Fatalf("LastExportDir = %q, want %q", gotDir, saveDir)
	}
	if ui.toastActionLbl == "" || ui.toastActionFn == nil {
		t.Fatalf("expected Open folder action in success toast, got lbl=%q", ui.toastActionLbl)
	}
	for _, entry := range lb.Logs("", "") {
		if strings.Contains(entry.Message, saveDir) || strings.Contains(entry.Message, "отчёт-u4") {
			t.Fatalf("U4 privacy violation: file path leaked into log entry: %q", entry.Message)
		}
	}

	// 3. Permission error preserves existing file and offers Retry action!
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := t.TempDir()
		existing := filepath.Join(roDir, "keep.json")
		_ = os.WriteFile(existing, []byte("keep-original"), 0o600)
		_ = os.Chmod(roDir, 0o500)
		defer os.Chmod(roDir, 0o700)

		mu.Lock()
		dialogMode = "ro_error"
		roTarget = existing
		mu.Unlock()
		ui.exportBundleAsync()
		waitFor(t, func() bool { return !ui.isExporting() })
		_ = layoutFrame(ui, 1280, 800, 1.0)
		if ui.toastActionLbl == "" || ui.toastActionFn == nil {
			t.Fatalf("expected Retry action in export permission error toast, got toast=%q", ui.toastText)
		}
		kept, _ := os.ReadFile(existing)
		if string(kept) != "keep-original" {
			t.Fatalf("existing file corrupted on failed write: %q", string(kept))
		}
	}

	// 4. Memory-only mode NEVER invokes SaveFileDialog and copies redacted bundle to clipboard.
	memDialogCalled := false
	memLB, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:             true,
		DisableAutoUpdateCheck: true,
		SaveFileDialogFn: func(context.Context, platform.SaveFileDialogOptions) (string, error) {
			memDialogCalled = true
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("NewLiveBackend(memoryOnly): %v", err)
	}
	defer memLB.Close()
	memUI, err := NewUI(memLB, nil)
	if err != nil {
		t.Fatalf("NewUI(memoryOnly): %v", err)
	}
	memUI.exportBundleAsync()
	waitFor(t, func() bool { return !memUI.isExporting() })
	if memDialogCalled {
		t.Fatal("memory-only export must NOT invoke SaveFileDialog")
	}
	memUI.asyncMu.Lock()
	clip := memUI.pendingClipboard
	memUI.asyncMu.Unlock()
	if !strings.Contains(clip, `"memory_only": true`) {
		t.Fatalf("expected redacted memory-only JSON in clipboard, got len=%d", len(clip))
	}
}

// =============================================================================
// U5 · Multi-Size Responsive Layout, Thresholds, Empty Chart & Dock Preservation
// =============================================================================

func TestU5_ResponsiveLayoutAllSizesAndDockPreservation(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	// Customize wide dock split ratio before testing narrow mode round-trip.
	ui.dock.Root.Ratio = 0.62
	savedWideJSON := ui.dock.MarshalJSONString()

	sizes := [][2]int{
		{400, 560},   // minimum
		{440, 680},   // narrow portrait
		{440, 960},   // narrow tall
		{800, 600},   // medium compact
		{952, 720},   // bpCompact threshold -8dp
		{959, 720},   // bpCompact threshold -1dp
		{960, 720},   // bpMedium exact threshold
		{961, 720},   // bpMedium threshold +1dp
		{968, 720},   // bpMedium threshold +8dp
		{1024, 720},  // standard laptop
		{1112, 720},  // sidebar compact threshold -8dp
		{1119, 720},  // sidebar compact threshold -1dp
		{1120, 720},  // sidebar expand exact threshold
		{1121, 720},  // sidebar expand +1dp
		{1272, 800},  // bpWide threshold -8dp
		{1279, 800},  // bpWide threshold -1dp
		{1280, 560},  // wide short (requires vertical scroll!)
		{1280, 800},  // bpWide exact threshold
		{1281, 800},  // bpWide +1dp
		{1440, 900},  // default desktop
		{1920, 1080}, // full HD
	}

	pages := []PageID{
		PageOverview,
		PageProfiles,
		PageServers,
		PageRoutes,
		PageSubscriptions,
		PageDiagnostics,
		PageSettings,
	}

	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui.SetLanguageSetting(lang)
		for _, themeID := range []string{theme.ThemeDark, theme.ThemeLight} {
			ui.SetTheme(themeID)
			for _, sz := range sizes {
				for _, page := range pages {
					ui.Navigate(page)
					ops := layoutFrame(ui, sz[0], sz[1], 1.0)
					if ops == nil {
						t.Fatalf("page=%v size=%dx%d lang=%s theme=%s: nil ops", page, sz[0], sz[1], lang, themeID)
					}
				}
			}
		}
	}

	// Verify narrow mode transitions NEVER overwrote saved wide dock split layout!
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if got := ui.dock.MarshalJSONString(); got != savedWideJSON {
		t.Fatalf("narrow mode mutated saved wide dock layout:\ngot:  %s\nwant: %s", got, savedWideJSON)
	}

	// Verify mascot reserve scales smoothly down to ~720-800px wide windows when space exists
	// instead of disappearing abruptly at 760dp!
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 800, 600, 1.0)
	if ui.shorohHomeRect.Empty() {
		t.Fatalf("expected smooth mascot reserve to remain visible at 800x600 when free space exists")
	}
}

// =============================================================================
// Mascot Integration: Window-Wide Gaze, Right-Click Reset & Debug Triggers
// =============================================================================

func TestMascotWindowWideGazeAndDebugTriggers(t *testing.T) {
	mb := newMockBackend()
	ui, err := NewUI(mb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(false)
	ui.Navigate(PageOverview)

	var router input.Router
	now := testNow
	step := func() {
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Source:      router.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)),
		}
		ui.Layout(gtx)
		router.Frame(gtx.Ops)
	}
	step()

	// Move pointer far to the bottom-left corner of the window (outside mascot box).
	router.Queue(pointer.Event{
		Kind:     pointer.Move,
		Source:   pointer.Mouse,
		Position: f32.Pt(120, 780),
	})
	now = now.Add(32 * time.Millisecond)
	step()

	// Trigger debug states cleanly for QA/video hooks.
	for _, state := range []string{"sleep", "globe", "error", "hang", "walk", "reset"} {
		now = now.Add(50 * time.Millisecond)
		if !ui.TriggerMascotDebugState(state, now) {
			t.Fatalf("TriggerMascotDebugState(%q) returned false", state)
		}
		step()
	}

	m := ui.MascotMetrics()
	if m.BoneCount == 0 {
		t.Fatalf("expected rigged mascot to report BoneCount > 0, got %+v", m)
	}
}

// =============================================================================
// Desktop R1–R4 UI Integration (Decoupled Layers, Catalog Search, Connections App)
// =============================================================================

func TestDesktop_R1R4_RoutesAndConnectionsUI(t *testing.T) {
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               t.TempDir(),
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	// Seed two profiles so we can edit profile B while profile A stays active.
	_, err = lb.ImportBundle(
		[]byte(makeValidTestLink(t, "Alpha", "198.51.100.10:443")),
		profiles.BundleImportOptions{Mode: profiles.ImportModeSingleProfile, ProfileName: "Profile Alpha"},
		false,
	)
	if err != nil {
		t.Fatalf("seed Alpha: %v", err)
	}
	_, err = lb.ImportBundle(
		[]byte(makeValidTestLink(t, "Beta", "198.51.100.20:443")),
		profiles.BundleImportOptions{Mode: profiles.ImportModeSingleProfile, ProfileName: "Profile Beta"},
		false,
	)
	if err != nil {
		t.Fatalf("seed Beta: %v", err)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.RefreshProfiles()
	if len(ui.profiles) < 2 {
		t.Fatalf("expected 2 profiles, got %d", len(ui.profiles))
	}
	profA := ui.profiles[0].ID
	profB := ui.profiles[1].ID
	ui.activeProfileID = profA
	ui.routesPage.profileID = profB

	// Save a personal rule + custom DefaultRouteAction on Profile B, then apply & remove a layer.
	if err := lb.SaveProfileRoutingConfig(profB, 0, []profiles.RouteRule{
		{ID: "my-custom", Enabled: true, MatchType: profiles.RouteMatchDomainSuffix, Value: "internal.corp", Action: profiles.RouteActionDirect},
	}, profiles.RouteActionProxy); err != nil {
		t.Fatalf("SaveProfileRoutingConfig: %v", err)
	}
	if _, err := lb.ApplyRoutingLayer(profB, profiles.PresetProxyAntiZapret, profiles.ApplyPresetOptions{MatchesOnly: true}); err != nil {
		t.Fatalf("ApplyRoutingLayer: %v", err)
	}
	if _, err := lb.RemoveRoutingLayer(profB, profiles.PresetProxyAntiZapret); err != nil {
		t.Fatalf("RemoveRoutingLayer: %v", err)
	}

	// Verify personal rule & default action survived layer toggle and Profile A was untouched.
	profs := lb.ListProfiles()
	var gotA, gotB ProfileSummary
	for _, p := range profs {
		if p.ID == profA {
			gotA = p
		} else if p.ID == profB {
			gotB = p
		}
	}
	if gotB.DefaultRouteAction != profiles.RouteActionProxy || len(gotB.RoutingRules) != 1 || gotB.RoutingRules[0].Value != "internal.corp" {
		t.Fatalf("Profile B personal routing was damaged by layer add/remove: %+v", gotB)
	}
	if len(gotA.RoutingLayers) != 0 || len(gotA.RuleSetLinks) != 0 {
		t.Fatalf("Profile A was mutated when editing Profile B: %+v", gotA)
	}

	// Render Routes page across all 3 tabs (including Catalog search) & Overview Connections with ProcessName.
	ui.Navigate(PageRoutes)
	for tab := routesTabRules; tab < routesTabCount; tab++ {
		ui.routesPage.tab = tab
		if tab == routesTabLists {
			ui.routesPage.catalogSearchEd.SetText("youtube")
		}
		_ = layoutFrame(ui, 1280, 800, 1.0)
	}
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 1280, 800, 1.0)
}

// =============================================================================
// User Live-Testing Polish: Real Dropdowns, LMB Dismissal, Animated Switches,
// Logs Toolbar, Mouse-Resizable Sidebar, Smooth Drag-and-Drop, New Mascot Hooks
// =============================================================================

func TestDesktop_Polish_DropdownsSwitchesSidebarDragAndMascot(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("buildRedesignDemoUIWithTheme: %v", err)
	}
	ui.ReducedMotion = false

	// 1. Verify NO "72 dp" string appears in RU or EN settings labels.
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui.SetLanguageSetting(lang)
		lbl := ui.t("set.compactSidebar")
		if strings.Contains(strings.ToLower(lbl), "72") {
			t.Fatalf("lang=%s set.compactSidebar must not mention 72 dp, got %q", lang, lbl)
		}
	}
	ui.SetLanguageSetting(LangSettingRU)

	// 2. Smooth 150ms toggle switch animation interpolation.
	var sw widget.Clickable
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	gtx := layout.Context{Ops: new(op.Ops), Now: t0, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if p := advanceSwitchAnim(gtx, &sw, false); p != 0 {
		t.Fatalf("initial switch pos = %v, want 0", p)
	}
	gtx.Now = t0.Add(16 * time.Millisecond)
	_ = advanceSwitchAnim(gtx, &sw, true) // starts transition at t0+16ms
	gtx.Now = t0.Add(76 * time.Millisecond)
	mid := advanceSwitchAnim(gtx, &sw, true)
	if mid <= 0.05 || mid >= 0.95 {
		t.Fatalf("expected smooth intermediate switch position at 60ms, got %v", mid)
	}
	gtx.Now = t0.Add(200 * time.Millisecond)
	if end := advanceSwitchAnim(gtx, &sw, true); end != 1 {
		t.Fatalf("expected settled switch position 1.0 at 184ms, got %v", end)
	}

	// 3. Real floating dropdowns (Settings Mascot freq + Overview Charts 15 мин) + LMB click-outside dismissal.
	ui.Navigate(PageSettings)
	ui.dset.tab = dSetShoroh
	_ = layoutFrame(ui, 1440, 900, 1.0)
	prevFreq := ui.prefs.Shoroh.AutonomousFreq
	ui.dset.shorohFreqBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.openDropdownID != "mascot-freq" {
		t.Fatalf("expected shorohFreqBtn to open real dropdown 'mascot-freq', got %q", ui.openDropdownID)
	}
	if ui.prefs.Shoroh.AutonomousFreq != prevFreq {
		t.Fatalf("clicking dropdown trigger must open menu, not silently cycle value from %q to %q", prevFreq, ui.prefs.Shoroh.AutonomousFreq)
	}
	// Select "Часто" (index 3) from real dropdown.
	if len(ui.dropdownClicks) < 4 {
		t.Fatalf("expected 4 dropdown items for mascot-freq, got %d", len(ui.dropdownClicks))
	}
	ui.dropdownClicks[3].Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.prefs.Shoroh.AutonomousFreq != "often" || ui.openDropdownID != "" {
		t.Fatalf("expected selecting 'often' to apply and close dropdown, got freq=%q open=%q", ui.prefs.Shoroh.AutonomousFreq, ui.openDropdownID)
	}

	// Re-open dropdown and verify LMB click outside closes it immediately.
	ui.dset.shorohFreqBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.openDropdownID != "mascot-freq" {
		t.Fatalf("expected mascot-freq reopened")
	}
	var router input.Router
	stepWithRouter := func(now time.Time) {
		ops := new(op.Ops)
		g := layout.Context{
			Ops:         ops,
			Source:      router.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)),
		}
		ui.Layout(g)
		router.Frame(ops)
	}
	stepWithRouter(t0.Add(300 * time.Millisecond))
	router.Queue(
		pointer.Event{
			Kind:     pointer.Press,
			Source:   pointer.Mouse,
			Buttons:  pointer.ButtonPrimary,
			Position: f32.Pt(1380, 860), // far bottom-right outside dropdown
		},
		pointer.Event{
			Kind:     pointer.Release,
			Source:   pointer.Mouse,
			Position: f32.Pt(1380, 860),
		},
	)
	stepWithRouter(t0.Add(320 * time.Millisecond))
	if ui.openDropdownID != "" {
		t.Fatalf("LMB click outside dropdown must close it immediately, still open: %q", ui.openDropdownID)
	}

	// Overview Charts period dropdown: real menu + unclipped "15 мин" trigger width.
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.overview.chartPeriodBtn.Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.openDropdownID != "chart-period" {
		t.Fatalf("expected chartPeriodBtn to open real dropdown 'chart-period', got %q", ui.openDropdownID)
	}
	ui.dropdownClicks[2].Click() // 15 min
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.overview.chartPeriodSec != 900 {
		t.Fatalf("expected chartPeriodSec=900 after selecting 15 мин, got %d", ui.overview.chartPeriodSec)
	}
	if needW := measureSelectDropdownWidth(gtx, ui.shaper, ui.t("chart.15m")); needW <= measureStyledText(gtx, ui.shaper, pmStyleTable, 1, ui.t("chart.15m")).Size.X+gtx.Dp(32) {
		t.Fatalf("measureSelectDropdownWidth too narrow for 15 мин: %d", needW)
	}

	// 4. Sidebar: mouse-resizable border + persists width + compact snap <128dp (NO RMB compact toggle!).
	var sideRouter input.Router
	stepSide := func(now time.Time) {
		ops := new(op.Ops)
		g := layout.Context{
			Ops:         ops,
			Source:      sideRouter.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1440, 900)),
		}
		ui.Layout(g)
		sideRouter.Frame(ops)
	}
	stepSide(t0.Add(400 * time.Millisecond))
	sideRouter.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(240, 300)})
	stepSide(t0.Add(410 * time.Millisecond))
	sideRouter.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(290, 300)})
	stepSide(t0.Add(420 * time.Millisecond))
	sideRouter.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(290, 300)})
	stepSide(t0.Add(430 * time.Millisecond))
	if ui.nav.compactPref || ui.nav.widthDp < 285 || ui.nav.widthDp > 295 {
		t.Fatalf("expected dragging sidebar border to 290dp to resize widthDp, got compact=%v widthDp=%v resizing=%v", ui.nav.compactPref, ui.nav.widthDp, ui.nav.resizing)
	}
	// Dragging narrow (<128dp) snaps smoothly into compact icon mode.
	sideRouter.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(290, 300)})
	stepSide(t0.Add(440 * time.Millisecond))
	sideRouter.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(95, 300)})
	stepSide(t0.Add(450 * time.Millisecond))
	sideRouter.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(95, 300)})
	stepSide(t0.Add(460 * time.Millisecond))
	if !ui.nav.compactPref {
		t.Fatalf("expected dragging sidebar border <128dp to snap into compact mode")
	}
	ui.nav.compactPref = false
	ui.nav.widthDp = 240

	// 5. Logs toolbar & Dock drag overlay + Route drag visual card render cleanly without panic.
	ui.overview.logsToolbarOpen = true
	ui.dock.Dragging = true
	ui.dock.DragPanel = PanelLogs
	ui.dock.DragPos = f32.Pt(500, 320)
	ui.dock.HoverTarget = PanelCharts
	ui.dock.HoverZone = DropRight
	ui.dock.DragStartedAt = t0
	_ = layoutFrame(ui, 1280, 800, 1.0)
	ui.dock.CancelDrag()

	ui.Navigate(PageRoutes)
	_ = layoutFrame(ui, 1280, 800, 1.0)
	if len(ui.routesPage.rules) > 0 {
		ui.routesPage.dragRowID = ui.routesPage.rules[0].id
		ui.routesPage.dragCardY = 260
		_ = layoutFrame(ui, 1280, 800, 1.0)
		ui.cancelRouteDrag()
	}

	// 6. New Mascot controller hooks (pouf, preview, knock, privacy, expanded debug states).
	ui.Navigate(PageOverview)
	ui.SetMascotPrivacyMode(true, t0)
	for _, st := range []string{"pouf_sit", "curled_sleep", "mug", "headpat", "poke", "hide_hood", "knock", "peek_bottom", "peek_side", "peek_top", "reset"} {
		if !ui.TriggerMascotDebugState(st, t0) {
			t.Fatalf("TriggerMascotDebugState(%q) returned false", st)
		}
		_ = layoutFrame(ui, 1280, 800, 1.0)
	}
	ui.SetMascotPrivacyMode(false, t0)
}

func TestOverviewMascotPanelRectsDeterministicOrder(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("buildRedesignDemoUIWithTheme: %v", err)
	}
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	baseline := append([]image.Rectangle(nil), ui.shorohPanelRects...)
	if len(baseline) != len(allPanelIDs) {
		t.Fatalf("expected %d panel rects, got %d (%v)", len(allPanelIDs), len(baseline), baseline)
	}
	for frame := 0; frame < 50; frame++ {
		_ = layoutFrame(ui, 1440, 900, 1.0)
		if len(ui.shorohPanelRects) != len(baseline) {
			t.Fatalf("frame %d: panel rect count changed: got %d, want %d", frame, len(ui.shorohPanelRects), len(baseline))
		}
		for i := range baseline {
			if ui.shorohPanelRects[i] != baseline[i] {
				t.Fatalf("frame %d: panel rect[%d] changed order/value: got %v, want %v (full=%v)", frame, i, ui.shorohPanelRects[i], baseline[i], ui.shorohPanelRects)
			}
		}
	}
}

func TestProfiles_FirstFrameCheckboxUnclippedAndServerDrag(t *testing.T) {
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("buildRedesignDemoUIWithTheme: %v", err)
	}
	ui.SetReducedMotion(false)
	ui.Navigate(PageProfiles)
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// 1. Verify measurePMCheckboxWidth covers full box + gap + text width with zero clipping
	// across scales for long labels like "Proxy Antizapret".
	for _, scale := range []float32{1.0, 1.25, 1.5} {
		gtx := layout.Context{
			Ops: new(op.Ops),
			Metric: unit.Metric{
				PxPerDp: scale,
				PxPerSp: scale,
			},
			Constraints: layout.Exact(image.Pt(1440, 900)),
		}
		for _, lbl := range []string{"Proxy Antizapret", "Bypass Russian Domains", "Только совпадения"} {
			got := measurePMCheckboxWidth(gtx, ui.shaper, lbl)
			txtW := measureStyledText(gtx, ui.shaper, pmStyleTable, 1, lbl).Size.X
			minNeed := gtx.Dp(18) + gtx.Dp(10) + txtW
			if got < minNeed {
				t.Fatalf("scale=%.2f label=%q: measurePMCheckboxWidth=%d < minNeed=%d (would clip!)", scale, lbl, got, minNeed)
			}
		}
	}

	// 2. Stationary-mouse first-frame ready-set checkbox toggle on Routes -> Domains & sets.
	// Profiles no longer duplicate routing checkboxes; one control lives in the combined page.
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	sets := ui.backendListRuleSets()
	if len(sets) == 0 {
		t.Fatal("expected demo rule sets")
	}
	targetRS := sets[0].ID
	profBefore, _ := ui.activeRoutesProfile()
	wasChecked := readyRuleStateForProfile(profBefore, targetRS).checked
	cb := ensureClickMap(ui.routesPage.setCheckClicks, targetRS)
	cb.Click()
	// Single frame with NO mouse movement or telemetry wait must flip state immediately!
	_ = layoutFrame(ui, 1440, 900, 1.0)
	profAfter, _ := ui.activeRoutesProfile()
	nowChecked := readyRuleStateForProfile(profAfter, targetRS).checked
	if nowChecked == wasChecked {
		t.Fatalf("first-frame stationary-mouse checkbox click did not flip ruleSet %q (still %v)", targetRS, nowChecked)
	}
	if ui.routesPage.setDetailsOpen {
		t.Fatal("checkbox toggle must not expand details")
	}
	ui.Navigate(PageProfiles)
	p := &ui.profilesPage
	p.serverIDs = []string{"srv-ams", "srv-hel", "srv-fra"}
	p.dirty = false
	frame := mouseFrames(func(g layout.Context) {
		ui.layoutProfileEditorPane(g, ui.backend.Snapshot(), image.Rect(0, 0, 960, 760))
	})
	frame(0, 0, image.Point{})
	before := slices.Clone(p.serverIDs)
	h := p.dragRowH
	if h <= 0 || p.dragListRect.Empty() {
		t.Fatalf("expected non-empty server dragListRect & dragRowH, got rect=%v h=%d", p.dragListRect, h)
	}
	start := image.Pt(p.dragListRect.Min.X+10, p.dragListRect.Min.Y+2*h+h/2)
	frame(pointer.Press, pointer.ButtonPrimary, start)
	if p.dragSrvID != before[2] {
		t.Fatalf("did not grab 3rd server row: dragSrvID=%q want %q", p.dragSrvID, before[2])
	}
	// Drag smoothly from row 2 up to row 0.
	end := image.Pt(start.X, p.dragListRect.Min.Y+h/4)
	for step := 1; step <= 8; step++ {
		y := start.Y + (end.Y-start.Y)*step/8
		frame(pointer.Move, pointer.ButtonPrimary, image.Pt(start.X, y))
	}
	frame(pointer.Release, 0, end)
	if p.dragSrvID != "" {
		t.Fatalf("expected dragSrvID cleared on release, got %q", p.dragSrvID)
	}
	wantOrder := []string{before[2], before[0], before[1]}
	if !slices.Equal(p.serverIDs, wantOrder) {
		t.Fatalf("server order after drag = %v, want %v", p.serverIDs, wantOrder)
	}
	if !p.dirty {
		t.Fatal("expected p.dirty=true after dragging profile servers")
	}

	// Verify Escape cancels an in-progress server drag and restores original order.
	origBeforeCancel := slices.Clone(p.serverIDs)
	frame(pointer.Press, pointer.ButtonPrimary, image.Pt(start.X, p.dragListRect.Min.Y+2*h+h/2))
	frame(pointer.Move, pointer.ButtonPrimary, image.Pt(start.X, p.dragListRect.Min.Y+h/4))
	if !ui.cancelProfileServerDrag() {
		t.Fatal("expected cancelProfileServerDrag() to return true during active drag")
	}
	if !slices.Equal(p.serverIDs, origBeforeCancel) {
		t.Fatalf("cancelProfileServerDrag did not restore order: got %v want %v", p.serverIDs, origBeforeCancel)
	}
}

func TestRoutes_AppMatchCatchAllServerAndAppPinning(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)
	srvs := lb.ListServers()
	if len(srvs) < 2 {
		t.Fatalf("expected at least 2 library servers, got %d", len(srvs))
	}
	srv1, srv2 := srvs[0], srvs[1]

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.SetLanguageSetting(LangSettingRU)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.syncRoutesSelection()

	// 1. Verify RouteMatchApp is available in MatchType dropdown & localized in RU/EN.
	if !slices.Contains(allRouteMatchTypes, profiles.RouteMatchApp) {
		t.Fatalf("allRouteMatchTypes missing RouteMatchApp: %v", allRouteMatchTypes)
	}
	if lbl := ui.matchTypeLabel(profiles.RouteMatchApp); lbl != "Приложение" {
		t.Fatalf("RU matchTypeLabel(app) = %q, want Приложение", lbl)
	}
	ui.SetLanguageSetting(LangSettingEN)
	if lbl := ui.matchTypeLabel(profiles.RouteMatchApp); lbl != "Application" {
		t.Fatalf("EN matchTypeLabel(app) = %q, want Application", lbl)
	}
	ui.SetLanguageSetting(LangSettingRU)

	// 2. Configure: firefox -> srv1, youtube.com -> srv1, Остальное -> srv2.
	appRow := &routeRowDraft{
		id:         "r-app-ff",
		enabled:    true,
		matchType:  profiles.RouteMatchApp,
		action:     profiles.RouteActionServer,
		serverID:   srv1.ID,
		serverName: srv1.Name,
	}
	appRow.valueEd.SetText("firefox")
	domRow := &routeRowDraft{
		id:         "r-dom-yt",
		enabled:    true,
		matchType:  profiles.RouteMatchDomain,
		action:     profiles.RouteActionServer,
		serverID:   srv1.ID,
		serverName: srv1.Name,
	}
	domRow.valueEd.SetText("youtube.com")
	ui.routesPage.rules = []*routeRowDraft{appRow, domRow}
	ui.routesPage.defaultRouteAction = profiles.RouteActionServer
	ui.routesPage.defaultRouteServerID = srv2.ID
	ui.routesPage.defaultRouteServerName = srv2.Name

	if lbl := ui.catchAllActionLabel(ui.routesPage.defaultRouteAction, ui.routesPage.defaultRouteServerName, "single", nil); !strings.Contains(lbl, srv2.Name) {
		t.Fatalf("catchAllActionLabel = %q, want server %q", lbl, srv2.Name)
	}

	// Open catch-all floating dropdown & render a frame to ensure no panic / clean overlay registration.
	ui.routesPage.openCatchAllMenu = true
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.openDropdownID != "routes-catchall" {
		t.Fatalf("expected openDropdownID=routes-catchall, got %q", ui.openDropdownID)
	}
	ui.closeRoutesDropdowns()

	// 3. Save & reload in a brand-new UI instance to verify lossless round-trip!
	ui.saveRoutesDraft(testNow)
	if ui.routesPage.rulesDraftErr != "" {
		t.Fatalf("saveRoutesDraft failed: %s", ui.routesPage.rulesDraftErr)
	}

	ui2, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI reload: %v", err)
	}
	ui2.SetReducedMotion(true)
	ui2.Navigate(PageRoutes)
	ui2.routesPage.profileID = ps.ID
	ui2.syncRoutesSelection()
	if ui2.routesPage.defaultRouteAction != profiles.RouteActionServer ||
		ui2.routesPage.defaultRouteServerID != srv2.ID ||
		ui2.routesPage.defaultRouteServerName != srv2.Name {
		t.Fatalf("reloaded catch-all = (%q, %q, %q), want (server, %q, %q)",
			ui2.routesPage.defaultRouteAction, ui2.routesPage.defaultRouteServerID, ui2.routesPage.defaultRouteServerName, srv2.ID, srv2.Name)
	}

	// 4. Dry-run & compiled routing config verify: firefox -> srv1, youtube.com -> srv1, other -> srv2!
	cfg := ui2.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	decApp, err := core.EvaluateRoute(cfg, core.RouteTarget{Network: "tcp", Host: "example.org", App: "/usr/bin/firefox"})
	if err != nil || decApp.Action != core.ServerAction(srv1.Name) {
		t.Fatalf("firefox decision = %q (err=%v), want server:%s", decApp.Action, err, srv1.Name)
	}
	decDom, err := core.EvaluateRoute(cfg, core.RouteTarget{Network: "tcp", Host: "www.youtube.com"})
	if err != nil || decDom.Action != core.ServerAction(srv1.Name) {
		t.Fatalf("youtube.com decision = %q (err=%v), want server:%s", decDom.Action, err, srv1.Name)
	}
	decOther, err := core.EvaluateRoute(cfg, core.RouteTarget{Network: "tcp", Host: "example.org", App: "curl"})
	if err != nil || decOther.Action != core.ServerAction(srv2.Name) {
		t.Fatalf("remaining decision = %q (err=%v), want server:%s", decOther.Action, err, srv2.Name)
	}
	ui2.routesPage.testEd.SetText("app:firefox example.org")
	ui2.runRouteDryRunTest(lb.Snapshot(), "single")
	if !strings.Contains(ui2.routesPage.testResult, srv1.Name) {
		t.Fatalf("dry-run app:firefox = %q, want %q", ui2.routesPage.testResult, srv1.Name)
	}

	// 5. Per-app server pinning directly from Маршрутизация → Приложения tab!
	steamApp := platform.DesktopAppInfo{ID: "steam", Name: "Steam", Executable: "steam", Path: "/usr/bin/steam"}
	ui2.routesPage.tab = routesTabApps
	ui2.routesPage.appsCatalog = []platform.DesktopAppInfo{
		{ID: "firefox", Name: "Firefox", Executable: "firefox", Path: "/usr/bin/firefox", Running: true},
		steamApp,
	}
	ui2.routesPage.appsCatalogLoaded = true
	_ = layoutFrame(ui2, 1440, 900, 1.0)

	ui2.setAppPinnedServer(testNow, steamApp, srv1.ID, srv1.Name)
	if ui2.routesPage.rulesDraftErr != "" {
		t.Fatalf("setAppPinnedServer failed: %s", ui2.routesPage.rulesDraftErr)
	}
	if _, gotName, pinned := ui2.pinnedServerForApp(steamApp); !pinned || gotName != srv1.Name {
		t.Fatalf("pinnedServerForApp(steam) = (%q, %v), want (%q, true)", gotName, pinned, srv1.Name)
	}
	cfg2 := ui2.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	decSteam, err := core.EvaluateRoute(cfg2, core.RouteTarget{Network: "tcp", Host: "steampowered.com", App: "steam"})
	if err != nil || decSteam.Action != core.ServerAction(srv1.Name) {
		t.Fatalf("pinned steam decision = %q (err=%v), want server:%s", decSteam.Action, err, srv1.Name)
	}

	// Unpin Steam -> falls back to Остальное (srv2)!
	ui2.setAppPinnedServer(testNow, steamApp, "", "")
	if _, _, pinned := ui2.pinnedServerForApp(steamApp); pinned {
		t.Fatal("expected steam to be unpinned")
	}
	cfg3 := ui2.buildRoutingConfigFromDraft(lb.Snapshot(), "single")
	decSteamAfter, err := core.EvaluateRoute(cfg3, core.RouteTarget{Network: "tcp", Host: "steampowered.com", App: "steam"})
	if err != nil || decSteamAfter.Action != core.ServerAction(srv2.Name) {
		t.Fatalf("unpinned steam decision = %q (err=%v), want server:%s", decSteamAfter.Action, err, srv2.Name)
	}
}

type elevCancelBackend struct {
	*mockBackend
}

func (e *elevCancelBackend) StartSession(_ context.Context, _ string, _ core.Mode) (uint64, error) {
	return 0, desktopshared.ErrElevationCancelled
}

func TestUXPolish_ClearAppsModesCleanProfilesEmptyRoutesAndElevationCancel(t *testing.T) {
	// 1. Verify clear Apps tab mode labels & dynamic descriptions in RU and EN.
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("buildRedesignDemoUIWithTheme: %v", err)
	}
	ui.SetReducedMotion(true)
	if got := ui.t("apps.modeDisabled"); got != "Все через VPN" {
		t.Fatalf("RU apps.modeDisabled = %q, want Все через VPN", got)
	}
	if got := ui.t("apps.modeExclude"); got != "Кроме выбранных" {
		t.Fatalf("RU apps.modeExclude = %q, want Кроме выбранных", got)
	}
	if got := ui.t("apps.modeInclude"); got != "Только выбранные" {
		t.Fatalf("RU apps.modeInclude = %q, want Только выбранные", got)
	}
	if got := ui.t("routes.quickZones"); got != "Домены — напрямую:" {
		t.Fatalf("RU routes.quickZones = %q, want Домены — напрямую:", got)
	}
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabApps
	ui.routesPage.appsCatalog = ui.backendListInstalledDesktopApps()
	ui.routesPage.appsCatalogLoaded = true
	_ = layoutFrame(ui, 1440, 900, 1.0)
	// First-frame mode button switch works cleanly across all 3 modes.
	ui.routesPage.appsModeBtns[1].Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.appsMode != profiles.AppSplitExclude {
		t.Fatalf("appsMode after clicking Exclude = %q, want exclude", ui.routesPage.appsMode)
	}
	ui.routesPage.appsModeBtns[2].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.routesPage.appsMode != profiles.AppSplitInclude {
		t.Fatalf("appsMode after clicking Include = %q, want include", ui.routesPage.appsMode)
	}

	// 2. Verify empty Personal Rules guide + clean catch-all bar render cleanly at 1440x900 & 440x680 (RU & EN).
	ui.routesPage.tab = routesTabRules
	ui.routesPage.rules = nil
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.SetLanguageSetting(LangSettingEN)
	if got := ui.t("apps.modeDisabled"); got != "All via VPN" {
		t.Fatalf("EN apps.modeDisabled = %q, want All via VPN", got)
	}
	if got := ui.t("routes.quickZones"); got != "Domains — direct:" {
		t.Fatalf("EN routes.quickZones = %q, want Domains — direct:", got)
	}
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)

	// 3. Verify Profiles clean server rows render cleanly in both site & single balance modes.
	ui.Navigate(PageProfiles)
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.profilesPage.balanceMode = "single"
	_ = layoutFrame(ui, 1440, 900, 1.0)
	_ = layoutFrame(ui, 440, 680, 1.0)

	// 4. Verify ErrElevationCancelled produces a friendly localized toast instead of raw error.
	eb := &elevCancelBackend{mockBackend: newMockBackend()}
	eb.profiles = []ProfileSummary{{ID: "p-tun", Name: "Home", ServerCount: 1, ServerNames: []string{"nl-ams-1"}}}
	uiElev, err := NewUI(eb, nil)
	if err != nil {
		t.Fatalf("NewUI(elevCancelBackend): %v", err)
	}
	uiElev.SetReducedMotion(true)
	uiElev.SetLanguageSetting(LangSettingRU)
	uiElev.SelectMode(core.ModeTUN)
	uiElev.triggerConnectAction(testNow)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = layoutFrame(uiElev, 1280, 800, 1.0)
		if uiElev.toastText != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if uiElev.toastText != "Запрос прав администратора отменён" {
		t.Fatalf("RU elevation cancel toast = %q, want Запрос прав администратора отменён", uiElev.toastText)
	}

	// 5. On Linux with /dev/net/tun and pkexec available, checkPlatformTunAvailability reports Available=true.
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/dev/net/tun"); err == nil && desktopshared.CanAutoElevateTunHelper() {
			avail := checkPlatformTunAvailability("", "")
			if !avail.Available {
				t.Fatalf("checkPlatformTunAvailability() = %+v, want Available=true when /dev/net/tun and pkexec exist", avail)
			}
		}
	}
}

func TestLiveUXBatch2_UnreachableNoOverlapBypassCopyAndNoFalseConflict(t *testing.T) {
	// 1. Verify "Сервер недоступен" / "Server unreachable" NEVER overlaps Streams ("0") across widths & scales.
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		ui, err := buildRedesignDemoUIWithTheme(lang, theme.ThemeDark, true)
		if err != nil {
			t.Fatalf("buildRedesignDemoUIWithTheme(%s): %v", lang, err)
		}
		for _, scale := range []float32{1.0, 1.25} {
			for _, innerW := range []int{760, 900, 1120, 1400} {
				gtx := layout.Context{
					Ops: new(op.Ops),
					Metric: unit.Metric{
						PxPerDp: scale,
						PxPerSp: scale,
					},
					Constraints: layout.Exact(image.Pt(innerW, 800)),
				}
				_, _, cLat, cStr := ui.serverLibraryColumns(gtx, innerW)
				unreachW := measureStyledText(gtx, ui.shaper, pmStyleMono, 1, ui.t("diag.unreachable")).Size.X
				if cLat+unreachW >= cStr {
					t.Fatalf("lang=%s scale=%.2f innerW=%d: unreachable text overlaps Streams (cLat=%d + unreachW=%d >= cStr=%d)",
						lang, scale, innerW, cLat, unreachW, cStr)
				}
			}
		}
	}

	// 2. Verify clear Domains labels/subtitles & plain-Russian Routes copy (RU & EN).
	ui, err := buildRedesignDemoUIWithTheme(LangSettingRU, theme.ThemeDark, true)
	if err != nil {
		t.Fatalf("buildRedesignDemoUIWithTheme: %v", err)
	}
	ui.SetReducedMotion(true)
	if got := ui.t("split.disabled"); got != "Все через VPN" {
		t.Fatalf("RU split.disabled = %q, want Все через VPN", got)
	}
	if got := ui.t("split.exclude"); got != "Список — напрямую" {
		t.Fatalf("RU split.exclude = %q, want Список — напрямую", got)
	}
	if got := ui.t("split.include"); got != "Только список — через VPN" {
		t.Fatalf("RU split.include = %q, want Только список — через VPN", got)
	}
	if got := ui.t("routes.catchAllLabel"); got != "Для остальных сайтов и приложений:" {
		t.Fatalf("RU routes.catchAllLabel = %q", got)
	}
	if got := ui.catchAllActionLabel("", "", "site", nil); got != "Через VPN (автовыбор сервера)" {
		t.Fatalf("RU catchAll(site) = %q, want Через VPN (автовыбор сервера)", got)
	}
	if got := ui.catchAllActionLabel("", "", "single", nil); got != "Через VPN (основной сервер)" {
		t.Fatalf("RU catchAll(single) = %q, want Через VPN (основной сервер)", got)
	}
	if got := ui.catchAllActionLabel("", "", "random", nil); got != "Через VPN (случайный сервер)" {
		t.Fatalf("RU catchAll(random) = %q, want Через VPN (случайный сервер)", got)
	}
	ui.Navigate(PageRoutes)
	ui.routesPage.tab = routesTabLists
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.bypassModeBtns[1].Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ui.routesPage.bypassModeBtns[2].Click()
	_ = layoutFrame(ui, 440, 680, 1.0)

	ui.SetLanguageSetting(LangSettingEN)
	if got := ui.t("split.exclude"); got != "List — direct" {
		t.Fatalf("EN split.exclude = %q, want List — direct", got)
	}
	if got := ui.catchAllActionLabel("", "", "site", nil); got != "Via VPN (auto-select server)" {
		t.Fatalf("EN catchAll(site) = %q", got)
	}

	// 3. Verify NO false ErrProfileConflict after in-app mutations + clickable Reload recovery on genuine external conflict!
	lb, ps := newV3TestLiveBackend(t)
	srvs := lb.ListServers()
	if len(srvs) < 2 {
		t.Fatalf("expected >= 2 servers, got %d", len(srvs))
	}
	srv2 := srvs[1]

	uiLive, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI(lb): %v", err)
	}
	uiLive.SetReducedMotion(true)
	uiLive.SetLanguageSetting(LangSettingRU)
	uiLive.Navigate(PageRoutes)
	uiLive.routesPage.profileID = ps.ID
	uiLive.syncRoutesSelection()
	_ = layoutFrame(uiLive, 1440, 900, 1.0)

	// Simulate an in-app mutation in another area (e.g. server rename) bumping profile SecretVer while Routes draft is clean.
	if err := lb.UpdateServerName(srvs[0].ID, "Amsterdam-Renamed"); err != nil {
		t.Fatalf("UpdateServerName: %v", err)
	}
	uiLive.RefreshProfiles()
	uiLive.syncRoutesVersionAfterInAppSave("")
	// Now user opens Routes -> changes catch-all to srv2 and clicks Save -> MUST succeed with zero conflict!
	uiLive.routesPage.defaultRouteAction = profiles.RouteActionServer
	uiLive.routesPage.defaultRouteServerID = srv2.ID
	uiLive.routesPage.defaultRouteServerName = srv2.Name
	uiLive.routesPage.rulesDirty = true
	uiLive.saveRoutesDraft(testNow)
	if uiLive.routesPage.rulesDraftErr != "" || uiLive.routesPage.rulesConflict {
		t.Fatalf("spurious conflict after in-app mutation: err=%q conflict=%v", uiLive.routesPage.rulesDraftErr, uiLive.routesPage.rulesConflict)
	}

	// Now simulate a genuine out-of-process external edit directly on lb.store while draft is dirty!
	newName := "Externally-Modified"
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{Name: &newName}); err != nil {
		t.Fatalf("external PatchProfile: %v", err)
	}
	uiLive.routesPage.defaultRouteAction = profiles.RouteActionDirect
	uiLive.routesPage.defaultRouteServerID = ""
	uiLive.routesPage.defaultRouteServerName = ""
	uiLive.routesPage.rulesDirty = true
	uiLive.saveRoutesDraft(testNow)
	if !uiLive.routesPage.rulesConflict || uiLive.routesPage.rulesDraftErr == "" {
		t.Fatalf("expected genuine external conflict flag+error, got conflict=%v err=%q", uiLive.routesPage.rulesConflict, uiLive.routesPage.rulesDraftErr)
	}
	// Clicking the inline Reload button recovers cleanly without user getting stuck!
	_ = layoutFrame(uiLive, 1440, 900, 1.0)
	uiLive.routesPage.reloadRoutesBtn.Click()
	_ = layoutFrame(uiLive, 1440, 900, 1.0)
	if uiLive.routesPage.rulesConflict || uiLive.routesPage.rulesDraftErr != "" {
		t.Fatalf("Reload button did not clear conflict: conflict=%v err=%q", uiLive.routesPage.rulesConflict, uiLive.routesPage.rulesDraftErr)
	}
	// Saving after Reload succeeds!
	uiLive.routesPage.defaultRouteAction = profiles.RouteActionDirect
	uiLive.routesPage.rulesDirty = true
	uiLive.saveRoutesDraft(testNow)
	if uiLive.routesPage.rulesDraftErr != "" {
		t.Fatalf("save after Reload failed: %s", uiLive.routesPage.rulesDraftErr)
	}
}

func TestCombinedReadySetToggleCreatesRuleSetLinkAndRoutesRegRuDirect(t *testing.T) {
	lb, ps := newV3TestLiveBackend(t)

	// Confirm built-in Bypass Russia starts globally disabled (R1 decoupled catalog).
	const wantBypassRUID = "builtin-bypass-ru"
	var bypassRUID string
	for _, rs := range lb.ListRuleSets() {
		if rs.ID == wantBypassRUID {
			bypassRUID = rs.ID
			if rs.Enabled {
				t.Fatalf("expected %s to start globally Enabled=false", rs.ID)
			}
		}
	}
	if bypassRUID == "" {
		t.Fatalf("expected built-in rule set %s in store", wantBypassRUID)
	}

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageRoutes)
	ui.routesPage.profileID = ps.ID
	ui.routesPage.tab = routesTabLists
	ui.syncRoutesSelection()
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// Check "Bypass Russia (GeoSite + GeoIP RU)" via the real ready-set checkbox.
	ensureClickMap(ui.routesPage.setCheckClicks, bypassRUID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("ready-set toggle failed: %s", ui.routesPage.setErr)
	}
	profAfter, _ := ui.activeRoutesProfile()
	if !readyRuleStateForProfile(profAfter, bypassRUID).checked {
		t.Fatalf("checking %s did not enable it for the profile", bypassRUID)
	}

	// 1. Verify enabled ProfileRuleSetLink created on profile without mutating global RuleSet.Enabled.
	meta, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	foundLink := false
	for _, l := range meta.RuleSetLinks {
		if l.RuleSetID == bypassRUID && l.Enabled {
			foundLink = true
			break
		}
	}
	if !foundLink {
		t.Fatalf("expected enabled ProfileRuleSetLink for %s, got %+v", bypassRUID, meta.RuleSetLinks)
	}
	for _, rs := range lb.ListRuleSets() {
		if rs.ID == bypassRUID && rs.Enabled {
			t.Fatalf("ready-set toggle must NOT flip global %s.Enabled to true (R1)", bypassRUID)
		}
	}

	// 2. Verify LiveBackend compiles Bypass Russia, reg.ru routes Direct, and
	// the desktop adapter enables the protected direct socket path.
	cfg := lb.buildCoreRoutingConfig(meta, core.SplitTunnelConfig{})
	if cfg == nil {
		t.Fatal("buildCoreRoutingConfig returned nil after enabling Bypass Russia")
	}
	router, err := core.NewRouter(*cfg)
	if err != nil {
		t.Fatalf("core.NewRouter: %v", err)
	}
	dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "reg.ru"})
	if dec.Action != core.RouteActionDirect {
		t.Fatalf("router.Evaluate(reg.ru) = %+v, want direct", dec)
	}
	var tunPolicy platform.TunConfig
	if err := desktopshared.ConfigureTunRouting(&tunPolicy, core.SplitTunnelConfig{}, router); err != nil || !tunPolicy.AllowDirectBypass {
		t.Fatalf("desktop direct socket path is unavailable for Bypass Russia rules: %v", err)
	}

	// 3. Verify existing per-link Action/ServerName survives profile save and checkbox off/on.
	customLink := []profiles.ProfileRuleSetLink{{
		RuleSetID:  bypassRUID,
		Enabled:    true,
		Action:     profiles.RouteActionDirect,
		ServerName: "custom-keep",
	}}
	if _, err := lb.store.PatchProfile(ps.ID, profiles.ProfilePatch{RuleSetLinks: &customLink}); err != nil {
		t.Fatalf("PatchProfile custom link: %v", err)
	}
	ui.RefreshProfiles()
	ui.loadProfileIntoDraft(ps.ID)
	ui.profilesPage.nameEd.SetText("Home Keep Link")
	ui.saveProfileDraft(testNow, lb.Snapshot())
	if ui.profilesPage.draftErr != "" {
		t.Fatalf("saveProfileDraft preserving link failed: %s", ui.profilesPage.draftErr)
	}
	meta2, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta after rename: %v", err)
	}
	if len(meta2.RuleSetLinks) != 1 || meta2.RuleSetLinks[0].Action != profiles.RouteActionDirect || meta2.RuleSetLinks[0].ServerName != "custom-keep" {
		t.Fatalf("profile save clobbered per-link metadata: %+v", meta2.RuleSetLinks)
	}

	// 4. Uncheck Bypass Russia in Routes -> Domains & sets -> routing no longer bypasses,
	// disabled link metadata is preserved, and RuleSetIDs stay consistent.
	_ = layoutFrame(ui, 1440, 900, 1.0)
	ensureClickMap(ui.routesPage.setCheckClicks, bypassRUID).Click()
	_ = layoutFrame(ui, 1440, 900, 1.0)
	if ui.routesPage.setErr != "" {
		t.Fatalf("ready-set uncheck failed: %s", ui.routesPage.setErr)
	}
	meta3, err := lb.store.GetMeta(ps.ID)
	if err != nil {
		t.Fatalf("GetMeta after uncheck: %v", err)
	}
	if len(meta3.RuleSetIDs) != 0 {
		t.Fatalf("expected empty RuleSetIDs after uncheck, got %+v", meta3.RuleSetIDs)
	}
	if len(meta3.RuleSetLinks) != 1 || meta3.RuleSetLinks[0].Enabled {
		t.Fatalf("expected preserved disabled RuleSetLink after uncheck, got %+v", meta3.RuleSetLinks)
	}
	if meta3.RuleSetLinks[0].Action != profiles.RouteActionDirect || meta3.RuleSetLinks[0].ServerName != "custom-keep" {
		t.Fatalf("uncheck clobbered per-link metadata: %+v", meta3.RuleSetLinks)
	}
	cfg3 := lb.buildCoreRoutingConfig(meta3, core.SplitTunnelConfig{})
	if cfg3 != nil {
		r3, rerr := core.NewRouter(*cfg3)
		if rerr == nil {
			dec3 := r3.Evaluate(core.RouteTarget{Network: "tcp", Host: "reg.ru"})
			if dec3.Action == core.RouteActionDirect {
				t.Fatalf("reg.ru still routes direct after uncheck: %+v", dec3)
			}
		}
	}
}
