package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func seedDesktopSettings(t *testing.T, stateDir string, fn func(*settings.Settings)) {
	t.Helper()
	st, err := settings.Open(stateDir, false)
	if err != nil {
		t.Fatalf("settings.Open: %v", err)
	}
	if _, err := st.Update(func(s *settings.Settings) error {
		fn(s)
		return nil
	}); err != nil {
		t.Fatalf("settings.Update: %v", err)
	}
}

func releaseTagServer(t *testing.T, requests *atomic.Int32, tag *atomic.Value) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag.Load().(string),
			"body":     "Release notes",
		})
	}))
}

func waitForCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A restart within the persisted check window must still perform an initial
// check because the in-memory latest-release cache was lost.
func TestBackgroundUpdateChecksOnRestartDespiteRecentLastCheck(t *testing.T) {
	stateDir := t.TempDir()
	seedDesktopSettings(t, stateDir, func(s *settings.Settings) {
		s.AutoUpdateCheck = true
		s.LastUpdateCheck = time.Now().UTC().Add(-2 * time.Hour)
	})
	var requests atomic.Int32
	var tag atomic.Value
	tag.Store("v1.0.2")
	srv := releaseTagServer(t, &requests, &tag)
	defer srv.Close()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 2 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:                stateDir,
		SecretBackend:           persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:           checker,
		CurrentVersion:          "1.0.0",
		AutoUpdateInitialDelay:  10 * time.Millisecond,
		AutoUpdateCheckInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	waitForCondition(t, 3*time.Second, "startup check despite recent LastUpdateCheck", func() bool {
		rel := lb.LatestUpdate()
		return rel != nil && rel.UpdateAvailable && rel.Version == "v1.0.2"
	})
	time.Sleep(80 * time.Millisecond)
	if got := requests.Load(); got != 1 {
		t.Fatalf("startup check requests = %d, want exactly 1", got)
	}

	// A fresh UI over the restarted backend surfaces the restored release via
	// both the transient notice and the persistent Overview banner.
	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 440, 680, 1.0)
	if ui.updateNotice.phase != updateNoticeVisible || ui.overview.updateBannerRect.Empty() {
		t.Fatalf("restart UI did not surface update: notice=%v banner=%v", ui.updateNotice.phase, ui.overview.updateBannerRect)
	}
}

// A successful manual check during the startup delay counts as this session's
// check; when the initial timer fires the background loop must not duplicate it.
func TestBackgroundUpdateNoDuplicateAfterManualCheckDuringStartupDelay(t *testing.T) {
	stateDir := t.TempDir()
	seedDesktopSettings(t, stateDir, func(s *settings.Settings) {
		s.AutoUpdateCheck = true
	})
	var requests atomic.Int32
	var tag atomic.Value
	tag.Store("v1.0.2")
	srv := releaseTagServer(t, &requests, &tag)
	defer srv.Close()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 2 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:                stateDir,
		SecretBackend:           persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:           checker,
		CurrentVersion:          "1.0.0",
		AutoUpdateInitialDelay:  300 * time.Millisecond,
		AutoUpdateCheckInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	rel, err := lb.CheckForUpdate(ctx)
	cancel()
	if err != nil || rel == nil || !rel.UpdateAvailable {
		t.Fatalf("manual check: rel=%v err=%v", rel, err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("precondition: manual check requests = %d, want 1", got)
	}

	// Let the initial delay and a scheduling wake-up pass.
	time.Sleep(850 * time.Millisecond)
	if got := requests.Load(); got != 1 {
		t.Fatalf("duplicate background request after manual check during startup delay: requests = %d, want 1", got)
	}
}

// A recent persisted LastUpdateCheck must postpone the automatic request to the
// normal interval instead of suppressing automatic checks until the next restart.
func TestBackgroundUpdateReschedulesAfterRecentLastCheck(t *testing.T) {
	stateDir := t.TempDir()
	seedDesktopSettings(t, stateDir, func(s *settings.Settings) {
		s.AutoUpdateCheck = true
		s.LastUpdateCheck = time.Now().UTC()
	})
	var requests atomic.Int32
	var tag atomic.Value
	tag.Store("v1.0.0")
	srv := releaseTagServer(t, &requests, &tag)
	defer srv.Close()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 2 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:                stateDir,
		SecretBackend:           persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:           checker,
		CurrentVersion:          "1.0.0",
		AutoUpdateInitialDelay:  10 * time.Millisecond,
		AutoUpdateCheckInterval: 120 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	waitForCondition(t, 3*time.Second, "scheduled check after recent LastUpdateCheck", func() bool {
		return requests.Load() >= 1
	})
	if rel := lb.LatestUpdate(); rel != nil && rel.UpdateAvailable {
		t.Fatalf("unexpected update for current release: %+v", rel)
	}

	// Publish a newer release while the app stays open; the periodic check must
	// discover it without a restart.
	requests.Store(0)
	tag.Store("v1.0.2")
	waitForCondition(t, 3*time.Second, "periodic discovery of newer release", func() bool {
		rel := lb.LatestUpdate()
		return rel != nil && rel.UpdateAvailable && rel.Version == "v1.0.2"
	})
}

// A newer release discovered by the periodic background loop must replace a
// stale manual check result in the banner, settings card, and one-shot notice.
func TestBackgroundNewerReleaseOverridesStaleManualResult(t *testing.T) {
	stateDir := t.TempDir()
	seedDesktopSettings(t, stateDir, func(s *settings.Settings) {
		s.AutoUpdateCheck = true
	})
	var requests atomic.Int32
	var tag atomic.Value
	tag.Store("v1.0.2")
	srv := releaseTagServer(t, &requests, &tag)
	defer srv.Close()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 2 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:                stateDir,
		SecretBackend:           persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:           checker,
		CurrentVersion:          "1.0.0",
		AutoUpdateInitialDelay:  10 * time.Millisecond,
		AutoUpdateCheckInterval: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	waitForCondition(t, 3*time.Second, "startup release v1.0.2", func() bool {
		rel := lb.LatestUpdate()
		return rel != nil && rel.UpdateAvailable && rel.Version == "v1.0.2"
	})

	ui, err := NewUI(lb, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	ui.Navigate(PageOverview)
	_ = layoutFrame(ui, 800, 600, 1.0)
	if ui.updateNotice.phase != updateNoticeVisible || ui.updateNotice.versionLabel != "v1.0.2" {
		t.Fatalf("initial notice = phase %v label %q, want visible v1.0.2", ui.updateNotice.phase, ui.updateNotice.versionLabel)
	}

	// Manual check while the server still serves v1.0.2 stores a manual result.
	ui.checkForUpdateAsync()
	waitForCondition(t, 3*time.Second, "manual check result", func() bool {
		ui.asyncMu.Lock()
		defer ui.asyncMu.Unlock()
		return ui.set.async.checkedRelease != nil
	})
	_ = layoutFrame(ui, 800, 600, 1.0)

	// Publish a newer release; the periodic background loop must discover it.
	tag.Store("v1.0.4")
	waitForCondition(t, 3*time.Second, "periodic discovery of v1.0.4", func() bool {
		rel := lb.LatestUpdate()
		return rel != nil && rel.UpdateAvailable && rel.Version == "v1.0.4"
	})

	_ = layoutFrame(ui, 800, 600, 1.0)
	if rel := ui.updateBannerRelease(); rel == nil || rel.Version != "v1.0.4" {
		t.Fatalf("banner release = %v, want v1.0.4", rel)
	}
	if kr := ui.knownRelease(); kr == nil || kr.Version != "v1.0.4" {
		t.Fatalf("settings card release = %v, want v1.0.4", kr)
	}
	if ui.updateNotice.phase != updateNoticeVisible || ui.updateNotice.versionLabel != "v1.0.4" {
		t.Fatalf("notice after background discovery = phase %v label %q, want visible v1.0.4", ui.updateNotice.phase, ui.updateNotice.versionLabel)
	}
}

// knownRelease must pick the newest available version from either source, never
// letting an older cached result win solely because of its origin.
func TestKnownReleaseChoosesNewestAvailableVersion(t *testing.T) {
	base := newMockBackend()
	ui, err := NewUI(base, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	setManual := func(rel *updater.ReleaseInfo) {
		ui.asyncMu.Lock()
		ui.set.async.checkedRelease = rel
		ui.asyncMu.Unlock()
	}
	old := &updater.ReleaseInfo{UpdateAvailable: true, Version: "v1.0.2", ReleaseNotes: "old"}
	newer := &updater.ReleaseInfo{UpdateAvailable: true, Version: "v1.0.4", ReleaseNotes: "new"}

	noticeSetLatest(base, old)
	setManual(newer)
	if rel := ui.knownRelease(); rel == nil || rel.Version != "v1.0.4" {
		t.Fatalf("manual newer release shadowed by background: %v", rel)
	}

	noticeSetLatest(base, newer)
	setManual(old)
	if rel := ui.knownRelease(); rel == nil || rel.Version != "v1.0.4" {
		t.Fatalf("background newer release shadowed by stale manual: %v", rel)
	}

	noticeSetLatest(base, &updater.ReleaseInfo{UpdateAvailable: true, Version: "1.0.4", ReleaseNotes: "bg"})
	setManual(&updater.ReleaseInfo{UpdateAvailable: true, Version: "v1.0.4", ReleaseNotes: "manual"})
	if rel := ui.knownRelease(); rel == nil || rel.Version != "v1.0.4" || rel.ReleaseNotes != "manual" {
		t.Fatalf("equal release did not prefer manual result: %v", rel)
	}

	noticeSetLatest(base, &updater.ReleaseInfo{UpdateAvailable: false, Version: "v1.0.4"})
	setManual(newer)
	if rel := ui.knownRelease(); rel == nil || rel.Version != "v1.0.4" || !rel.UpdateAvailable {
		t.Fatalf("up-to-date background result hid manual release: %v", rel)
	}
}

// Explicitly disabling automatic checks must prevent both startup and interval
// requests; re-enabling in the same session must resume checks without a restart.
func TestBackgroundUpdateRespectsAutoUpdateSettingChanges(t *testing.T) {
	stateDir := t.TempDir()
	seedDesktopSettings(t, stateDir, func(s *settings.Settings) {
		s.AutoUpdateCheck = false
	})
	var requests atomic.Int32
	var tag atomic.Value
	tag.Store("v1.0.2")
	srv := releaseTagServer(t, &requests, &tag)
	defer srv.Close()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 2 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:                stateDir,
		SecretBackend:           persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:           checker,
		CurrentVersion:          "1.0.0",
		AutoUpdateInitialDelay:  5 * time.Millisecond,
		AutoUpdateCheckInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	time.Sleep(160 * time.Millisecond)
	if got := requests.Load(); got != 0 {
		t.Fatalf("disabled auto-update issued %d requests, want 0", got)
	}

	if _, err := lb.UpdateSettings(func(s *settings.Settings) error {
		s.AutoUpdateCheck = true
		return nil
	}); err != nil {
		t.Fatalf("enable auto-update: %v", err)
	}
	waitForCondition(t, 3*time.Second, "check after enabling auto-update", func() bool {
		rel := lb.LatestUpdate()
		return rel != nil && rel.UpdateAvailable && rel.Version == "v1.0.2"
	})

	if _, err := lb.UpdateSettings(func(s *settings.Settings) error {
		s.AutoUpdateCheck = false
		return nil
	}); err != nil {
		t.Fatalf("disable auto-update: %v", err)
	}
	requests.Store(0)
	time.Sleep(180 * time.Millisecond)
	if got := requests.Load(); got != 0 {
		t.Fatalf("requests continued after disabling auto-update: %d", got)
	}
}

// A manual check and the background scheduler must share one in-flight request
// instead of launching duplicate concurrent checks.
func TestCheckForUpdateCoalescesConcurrentChecks(t *testing.T) {
	var requests atomic.Int32
	var active atomic.Int32
	var maxActive atomic.Int32
	var once sync.Once
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		once.Do(func() { entered <- struct{}{} })
		<-release
		active.Add(-1)
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.0.0"})
	}))
	defer srv.Close()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()

	checker := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"
	checker.Timeout = 3 * time.Second
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               t.TempDir(),
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		UpdateChecker:          checker,
		CurrentVersion:         "1.0.0",
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	type result struct {
		info *updater.ReleaseInfo
		err  error
	}
	first := make(chan result, 1)
	second := make(chan result, 1)
	go func() {
		info, err := lb.CheckForUpdate(context.Background())
		first <- result{info, err}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first check did not reach endpoint")
	}
	go func() {
		info, err := lb.CheckForUpdate(context.Background())
		second <- result{info, err}
	}()
	time.Sleep(40 * time.Millisecond)
	if requests.Load() != 1 || maxActive.Load() != 1 {
		t.Fatalf("concurrent checks issued duplicate requests: requests=%d maxActive=%d", requests.Load(), maxActive.Load())
	}
	unblock()
	for name, ch := range map[string]chan result{"first": first, "second": second} {
		select {
		case res := <-ch:
			if res.err != nil || res.info == nil || res.info.Version != "v1.0.0" {
				t.Fatalf("%s check result = %+v, err=%v", name, res.info, res.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s check did not finish", name)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("coalesced checks issued %d requests, want 1", got)
	}
}

// Zero-sized or minimized frames must not consume the one-shot notice; once the
// window becomes visible the same version is still offered.
func TestUpdateNotice_NotConsumedWhileZeroSizedOrMinimized(t *testing.T) {
	base := newMockBackend()
	noticeSetLatest(base, noticeSampleRelease())
	ui, err := NewUI(base, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)

	var router input.Router
	frame := func(w, h int) {
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Source:      router.Source(),
			Now:         testNow,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(w, h)),
		}
		ui.Layout(gtx)
		router.Frame(&ops)
	}

	frame(0, 0)
	if ui.updateNotice.phase != updateNoticeHidden || len(ui.updateNotice.shownVersions) != 0 {
		t.Fatalf("zero-size frame consumed notice: phase=%v shown=%v", ui.updateNotice.phase, ui.updateNotice.shownVersions)
	}

	ui.SetWindowConfig(app.Config{Mode: app.Minimized})
	frame(440, 680)
	if ui.updateNotice.phase != updateNoticeHidden || len(ui.updateNotice.shownVersions) != 0 {
		t.Fatalf("minimized frame consumed notice: phase=%v shown=%v", ui.updateNotice.phase, ui.updateNotice.shownVersions)
	}

	ui.SetWindowConfig(app.Config{Mode: app.Windowed})
	frame(440, 680)
	if ui.updateNotice.phase != updateNoticeVisible || ui.updateNotice.versionLabel != "v1.2.0" {
		t.Fatalf("visible window did not show pending notice: phase=%v label=%q", ui.updateNotice.phase, ui.updateNotice.versionLabel)
	}
}

// After the transient 8-second notice disappears the main screen must keep a
// visible, accessible update banner with the version and an explicit action
// that opens the stock Settings -> Updates flow. Must fit RU/EN and narrow windows.
func TestOverviewPersistentUpdateBannerAfterNoticeAndAction(t *testing.T) {
	type viewport struct{ w, h int }
	views := []viewport{{1440, 900}, {440, 680}, {400, 560}}
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		for _, vp := range views {
			t.Run(lang+"-"+fmt.Sprintf("%dx%d", vp.w, vp.h), func(t *testing.T) {
				base := newMockBackend()
				base.prefs.Language = lang
				noticeSetLatest(base, noticeSampleRelease())
				h := newNoticeHarness(t, base, base, vp.w, vp.h, 1.0)
				h.ui.SetReducedMotion(true)
				h.ui.Navigate(PageOverview)
				h.at(0)

				if h.ui.updateNotice.phase != updateNoticeVisible {
					t.Fatalf("transient notice not visible initially: %v", h.ui.updateNotice.phase)
				}
				banner := h.ui.currentBanner(base.Snapshot())
				if !banner.show || banner.kind != "update" || !strings.Contains(banner.message, "v1.2.0") || !strings.Contains(banner.actionLbl, "v1.2.0") {
					t.Fatalf("persistent update banner = %+v", banner)
				}
				if lang == LangSettingRU {
					if !strings.Contains(banner.actionLbl, "Обновить до") {
						t.Fatalf("missing RU action wording: %q", banner.actionLbl)
					}
				} else if !strings.Contains(banner.actionLbl, "Update to") {
					t.Fatalf("missing EN action wording: %q", banner.actionLbl)
				}
				win := image.Rect(0, 0, vp.w, vp.h)
				br := h.ui.overview.updateBannerRect
				ar := h.ui.overview.updateBannerActionRect
				if br.Empty() || !br.In(win) {
					t.Fatalf("update banner rect %v not inside window %v", br, win)
				}
				if ar.Empty() || !ar.In(br) {
					t.Fatalf("update banner action rect %v not inside banner %v", ar, br)
				}
				for _, pid := range allPanelIDs {
					if r, ok := h.ui.dock.leafRects[pid]; ok && !r.Empty() {
						abs := r.Add(image.Pt(h.ui.pageOriginX, 0))
						if br.Overlaps(abs) {
							t.Fatalf("update banner %v overlaps panel %s %v", br, pid, abs)
						}
					}
				}

				// Let the transient notice auto-hide; the persistent banner must remain.
				h.at(10 * time.Second)
				if h.ui.updateNotice.phase != updateNoticeHidden {
					t.Fatalf("transient notice did not hide: %v", h.ui.updateNotice.phase)
				}
				if got := h.ui.overview.updateBannerRect; got.Empty() || !got.In(win) {
					t.Fatalf("persistent banner disappeared with notice: %v", got)
				}
				ar = h.ui.overview.updateBannerActionRect
				if ar.Empty() || !ar.In(h.ui.overview.updateBannerRect) {
					t.Fatalf("update action rect invalid after notice hide: %v", ar)
				}

				// Real pointer click on the banner action opens Settings -> Updates.
				h.clickRect(ar)
				if h.ui.ActivePage() != PageSettings || h.ui.dset.tab != dSetUpdates {
					t.Fatalf("banner action did not open Settings/Updates: page=%v tab=%v", h.ui.ActivePage(), h.ui.dset.tab)
				}
			})
		}
	}
}

func TestOverviewUpdateBannerRespectsDisableSkipAndNoRelease(t *testing.T) {
	// No release -> no banner.
	base := newMockBackend()
	h := newNoticeHarness(t, base, base, 440, 680, 1.0)
	h.ui.SetReducedMotion(true)
	h.at(0)
	if b := h.ui.currentBanner(base.Snapshot()); b.show {
		t.Fatalf("unexpected banner without release: %+v", b)
	}
	if !h.ui.overview.updateBannerRect.Empty() {
		t.Fatalf("unexpected banner rect without release: %v", h.ui.overview.updateBannerRect)
	}

	// Manual dismiss of the transient notice suppresses the persistent banner
	// for this session; a fresh session shows it again until the version is skipped.
	dismissBase := newMockBackend()
	noticeSetLatest(dismissBase, noticeSampleRelease())
	dh := newNoticeHarness(t, dismissBase, dismissBase, 440, 680, 1.0)
	dh.ui.SetReducedMotion(true)
	dh.at(0)
	if dh.ui.overview.updateBannerRect.Empty() {
		t.Fatal("expected persistent banner before dismiss")
	}
	dh.clickRect(dh.ui.updateNotice.dismissRect)
	dh.at(2 * time.Second)
	if b := dh.ui.currentBanner(dismissBase.Snapshot()); b.show && b.kind == "update" {
		t.Fatalf("banner remained after dismissing current version: %+v", b)
	}
	if !dh.ui.overview.updateBannerRect.Empty() {
		t.Fatalf("banner rect remained after dismiss: %v", dh.ui.overview.updateBannerRect)
	}
	dh2 := newNoticeHarness(t, dismissBase, dismissBase, 440, 680, 1.0)
	dh2.ui.SetReducedMotion(true)
	dh2.at(0)
	if dh2.ui.overview.updateBannerRect.Empty() {
		t.Fatal("restarted session did not offer persistent update banner again")
	}

	// Explicitly disabled auto-check suppresses banner even with cached release.
	base2 := newMockBackend()
	base2.prefs.AutoUpdateCheck = false
	noticeSetLatest(base2, noticeSampleRelease())
	h2 := newNoticeHarness(t, base2, base2, 440, 680, 1.0)
	h2.ui.SetReducedMotion(true)
	h2.at(0)
	if b := h2.ui.currentBanner(base2.Snapshot()); b.show || b.kind == "update" {
		t.Fatalf("banner shown while auto_update_check=false: %+v", b)
	}
	if !h2.ui.overview.updateBannerRect.Empty() {
		t.Fatalf("banner rect shown while disabled: %v", h2.ui.overview.updateBannerRect)
	}

	// Skipped version suppresses banner.
	base3 := newMockBackend()
	base3.prefs.SkippedVersion = "v1.2.0"
	noticeSetLatest(base3, noticeSampleRelease())
	h3 := newNoticeHarness(t, base3, base3, 440, 680, 1.0)
	h3.ui.SetReducedMotion(true)
	h3.at(0)
	if b := h3.ui.currentBanner(base3.Snapshot()); b.show || b.kind == "update" {
		t.Fatalf("banner shown for skipped version: %+v", b)
	}
	if !h3.ui.overview.updateBannerRect.Empty() {
		t.Fatalf("banner rect shown for skipped version: %v", h3.ui.overview.updateBannerRect)
	}
}

// Synthetic fixture matching the manually verified public release payload:
// tag_name v1.0.8 with protom-desktop-linux-amd64.tar.gz,
// protom-desktop-win-amd64.zip and SHA256SUMS assets.
func TestDesktopUpdateMatchesPublicReleaseAssetLayout(t *testing.T) {
	const releaseJSON = `{
  "tag_name": "v1.0.8",
  "body": "Release notes",
  "assets": [
    {"name":"protom-android-arm64-release.apk","browser_download_url":"https://example.invalid/protom-android-arm64-release.apk","size":100},
    {"name":"protom-client-linux-amd64.tar.gz","browser_download_url":"https://example.invalid/protom-client-linux-amd64.tar.gz","size":101},
    {"name":"protom-client-win-amd64.zip","browser_download_url":"https://example.invalid/protom-client-win-amd64.zip","size":102},
    {"name":"protom-desktop-linux-amd64.tar.gz","browser_download_url":"https://example.invalid/protom-desktop-linux-amd64.tar.gz","size":123},
    {"name":"protom-desktop-win-amd64.zip","browser_download_url":"https://example.invalid/protom-desktop-win-amd64.zip","size":456},
    {"name":"protom-gui.exe","browser_download_url":"https://example.invalid/protom-gui.exe","size":789},
    {"name":"SHA256SUMS","browser_download_url":"https://example.invalid/SHA256SUMS","size":200}
  ]
}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(releaseJSON))
	}))
	defer srv.Close()

	cases := []struct {
		goos, asset string
		size        int64
	}{
		{"linux", "protom-desktop-linux-amd64.tar.gz", 123},
		{"windows", "protom-desktop-win-amd64.zip", 456},
	}
	for _, tc := range cases {
		c := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
		c.TargetOS = tc.goos
		c.TargetArch = "amd64"
		c.AssetKind = "gui"
		rel, err := c.Check(context.Background(), "1.0.7")
		if err != nil {
			t.Fatalf("%s Check: %v", tc.goos, err)
		}
		if !rel.UpdateAvailable || rel.Version != "v1.0.8" || rel.AssetName != tc.asset || rel.AssetSize != tc.size ||
			rel.ChecksumsURL != "https://example.invalid/SHA256SUMS" || !rel.Installable() {
			t.Fatalf("%s release selection = %+v", tc.goos, rel)
		}
		upToDate, err := c.Check(context.Background(), "1.0.8")
		if err != nil {
			t.Fatalf("%s up-to-date Check: %v", tc.goos, err)
		}
		if upToDate.UpdateAvailable {
			t.Fatalf("%s v1.0.8 reported as update to itself: %+v", tc.goos, upToDate)
		}
	}
}

// Dismissing keeps the current session quiet even when the same release is
// fetched again, but a new session offers it again unless it was explicitly skipped.
func TestUpdateNotice_DismissedStaysQuietUntilRestartUnlessSkipped(t *testing.T) {
	base := newMockBackend()
	noticeSetLatest(base, noticeSampleRelease())
	h := newNoticeHarness(t, base, base, 440, 680, 1.0)
	h.ui.SetReducedMotion(true)
	h.at(0)
	first := &h.ui.updateNotice
	if first.phase != updateNoticeVisible {
		t.Fatalf("initial notice phase = %v, want visible", first.phase)
	}
	h.clickRect(first.dismissRect)
	if first.phase != updateNoticeHidden {
		t.Fatalf("dismiss did not hide notice: %v", first.phase)
	}
	// A refreshed background/manual result for the same version stays quiet.
	noticeSetLatest(base, noticeSampleRelease())
	h.at(time.Second)
	h.at(2 * time.Second)
	if first.phase != updateNoticeHidden {
		t.Fatalf("dismissed version re-appeared in same session: %v", first.phase)
	}

	// Restart (fresh UI over the same persisted backend): offered once again.
	h2 := newNoticeHarness(t, base, base, 440, 680, 1.0)
	h2.ui.SetReducedMotion(true)
	h2.at(0)
	if h2.ui.updateNotice.phase != updateNoticeVisible {
		t.Fatalf("restart did not offer pending update again: %v", h2.ui.updateNotice.phase)
	}
	// Explicit skip persists across restart and suppresses the notice.
	h2.ui.updatePrefs(func(s *settings.Settings) { s.SkippedVersion = "v1.2.0" })
	h3 := newNoticeHarness(t, base, base, 440, 680, 1.0)
	h3.ui.SetReducedMotion(true)
	h3.at(0)
	if h3.ui.updateNotice.phase != updateNoticeHidden {
		t.Fatalf("explicitly skipped version shown after restart: %v", h3.ui.updateNotice.phase)
	}
}
