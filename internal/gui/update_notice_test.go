package gui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/gui/theme"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/updater"
)

func noticeSampleRelease() *updater.ReleaseInfo {
	rel := sampleRelease()
	rel.Version = "v1.2.0"
	rel.AssetName = "protom-gui-linux-amd64.tar.gz"
	rel.AssetURL = "https://example.invalid/protom-gui-linux-amd64.tar.gz"
	rel.AssetSize = 1024
	rel.ChecksumsURL = "https://example.invalid/SHA256SUMS"
	return rel
}

func noticeSetLatest(mb *mockBackend, rel *updater.ReleaseInfo) {
	mb.mu.Lock()
	if rel == nil {
		mb.latest = nil
	} else {
		cp := *rel
		mb.latest = &cp
	}
	mb.mu.Unlock()
}

type noticeHarness struct {
	t         *testing.T
	ui        *UI
	mb        *mockBackend
	router    input.Router
	now       time.Time
	w, h      int
	scale     float32
	fontScale float32
}

func newNoticeHarness(t *testing.T, backend Backend, mb *mockBackend, w, h int, scale float32) *noticeHarness {
	t.Helper()
	ui, err := NewUI(backend, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	return &noticeHarness{
		t: t, ui: ui, mb: mb,
		now: testNow, w: w, h: h, scale: scale, fontScale: scale,
	}
}

func (h *noticeHarness) frame() {
	h.t.Helper()
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Source:      h.router.Source(),
		Now:         h.now,
		Metric:      unit.Metric{PxPerDp: h.scale, PxPerSp: h.scale},
		Constraints: layout.Exact(image.Pt(h.w, h.h)),
	}
	dims := h.ui.Layout(gtx)
	if dims.Size != image.Pt(h.w, h.h) {
		h.t.Fatalf("frame size = %v, want %v", dims.Size, image.Pt(h.w, h.h))
	}
	h.router.Frame(&ops)
}

func (h *noticeHarness) at(d time.Duration) {
	h.now = testNow.Add(d)
	h.frame()
}

func (h *noticeHarness) clickAt(x, y int) {
	h.t.Helper()
	pos := f32.Pt(float32(x), float32(y))
	h.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary})
	h.frame()
	h.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos, Buttons: pointer.ButtonPrimary})
	h.frame()
	h.frame()
}

func (h *noticeHarness) clickRect(r image.Rectangle) {
	h.t.Helper()
	if r.Empty() {
		h.t.Fatalf("click target rect is empty")
	}
	c := r.Min.Add(r.Max).Div(2)
	h.clickAt(c.X, c.Y)
}

type noticeDownloadMock struct {
	*mockBackend
	mu     sync.Mutex
	calls  int
	last   updater.ReleaseInfo
	gate   chan struct{}
	err    error
	onProg bool
}

func (b *noticeDownloadMock) DownloadAndApplyUpdate(ctx context.Context, info *updater.ReleaseInfo, onProgress func(downloaded, total int64)) (string, error) {
	b.mu.Lock()
	b.calls++
	if info != nil {
		b.last = *info
	}
	gate := b.gate
	err := b.err
	prog := b.onProg
	b.mu.Unlock()
	if prog && onProgress != nil {
		onProgress(50, 100)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err != nil {
		return "", err
	}
	return "/tmp/notice-staged", nil
}

func (b *noticeDownloadMock) callCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func (b *noticeDownloadMock) setErr(err error) {
	b.mu.Lock()
	b.err = err
	b.mu.Unlock()
}

func noticeWaitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// noticeWaitFrames renders frames until cond observes the applied UI state or
// the deadline expires. Async download completion is handed to the next frame
// via pendingResult, so waiting only on the worker flag is racy.
func noticeWaitFrames(t *testing.T, frame func(), cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		frame()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *noticeHarness) waitFor(cond func() bool) {
	h.t.Helper()
	noticeWaitFrames(h.t, h.frame, cond)
}

func TestUpdateNotice_NoUpdateOffline404AndDisabledAutoCheck(t *testing.T) {
	// No update available -> notice never appears and no timers/rects are stored.
	t.Run("no update", func(t *testing.T) {
		base := newMockBackend()
		h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
		h.ui.SetReducedMotion(true)
		h.at(0)
		h.at(time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden || !h.ui.updateNotice.cardRect.Empty() {
			t.Fatalf("notice shown without update: %+v", h.ui.updateNotice)
		}
		noticeSetLatest(base, &updater.ReleaseInfo{UpdateAvailable: false, CurrentVersion: "v1.0.0", Version: "v1.0.0"})
		h.at(2 * time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("notice shown for non-newer release: %+v", h.ui.updateNotice)
		}
	})

	t.Run("respects auto_update_check and skipped version", func(t *testing.T) {
		base := newMockBackend()
		base.prefs.AutoUpdateCheck = false
		noticeSetLatest(base, noticeSampleRelease())
		h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
		h.ui.SetReducedMotion(true)
		h.at(0)
		h.at(time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("notice shown while auto_update_check=false: %+v", h.ui.updateNotice)
		}
		// Enabling auto check reveals the cached update once.
		h.ui.updatePrefs(func(s *settings.Settings) { s.AutoUpdateCheck = true })
		h.at(2 * time.Second)
		if h.ui.updateNotice.phase != updateNoticeVisible {
			t.Fatalf("notice not shown after enabling auto check: %+v", h.ui.updateNotice)
		}
		// Disabling it again hides an active notice immediately.
		h.ui.updatePrefs(func(s *settings.Settings) { s.AutoUpdateCheck = false })
		h.at(3 * time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("active notice not hidden after auto check disabled: %+v", h.ui.updateNotice)
		}
		// Re-enabling must not re-show the same version in the same session.
		h.ui.updatePrefs(func(s *settings.Settings) { s.AutoUpdateCheck = true })
		h.at(4 * time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("same version re-shown after toggle: %+v", h.ui.updateNotice)
		}
	})

	t.Run("skipped version is suppressed and hides active notice", func(t *testing.T) {
		base := newMockBackend()
		base.prefs.SkippedVersion = "v1.2.0"
		noticeSetLatest(base, noticeSampleRelease())
		h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
		h.ui.SetReducedMotion(true)
		h.at(0)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("skipped version shown: %+v", h.ui.updateNotice)
		}
		// Fresh session: show, then skip while visible.
		base2 := newMockBackend()
		noticeSetLatest(base2, noticeSampleRelease())
		h2 := newNoticeHarness(t, base2, base2, 1440, 900, 1.0)
		h2.ui.SetReducedMotion(true)
		h2.at(0)
		if h2.ui.updateNotice.phase != updateNoticeVisible {
			t.Fatalf("notice not visible before skip: %+v", h2.ui.updateNotice)
		}
		h2.ui.updatePrefs(func(s *settings.Settings) { s.SkippedVersion = "1.2.0" })
		h2.at(time.Second)
		if h2.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("skip did not hide active notice: %+v", h2.ui.updateNotice)
		}
	})

	t.Run("404 and offline are silent with no tokens in UI", func(t *testing.T) {
		var requests atomic.Int32
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			http.NotFound(w, r)
		}))
		endpoint := srv.URL + "/releases/latest?token=SECRET-TOKEN-123"
		checker := updater.NewChecker("dracula-q/protoM-client", endpoint, srv.Client())
		checker.AssetKind = "gui"
		checker.Timeout = 300 * time.Millisecond
		checker.DownloadTimeout = 300 * time.Millisecond
		lb, err := NewLiveBackend(LiveBackendOptions{
			StateDir:               t.TempDir(),
			SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
			UpdateChecker:          checker,
			CurrentVersion:         "v1.0.0",
			DisableAutoUpdateCheck: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer lb.Close()
		ui, err := NewUI(lb, nil)
		if err != nil {
			t.Fatal(err)
		}
		ui.SetReducedMotion(true)
		var router input.Router
		frame := func(now time.Time) {
			var ops op.Ops
			gtx := layout.Context{Ops: &ops, Source: router.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900))}
			ui.Layout(gtx)
			router.Frame(&ops)
		}
		if _, err := lb.CheckForUpdate(context.Background()); err == nil {
			t.Fatal("expected 404 check error")
		}
		frame(testNow)
		frame(testNow.Add(time.Second))
		if ui.updateNotice.phase != updateNoticeHidden || !ui.updateNotice.cardRect.Empty() || ui.toastText != "" {
			t.Fatalf("404 surfaced an error/notice: phase=%v toast=%q", ui.updateNotice.phase, ui.toastText)
		}
		if requests.Load() == 0 {
			t.Fatal("404 endpoint was not queried")
		}
		// Offline: close the loopback server for a real connection failure.
		srv.Close()
		if _, err := lb.CheckForUpdate(context.Background()); err == nil {
			t.Fatal("expected offline check error")
		}
		frame(testNow.Add(2 * time.Second))
		if ui.updateNotice.phase != updateNoticeHidden || !ui.updateNotice.cardRect.Empty() || ui.toastText != "" {
			t.Fatalf("offline surfaced an error/notice: phase=%v toast=%q", ui.updateNotice.phase, ui.toastText)
		}
		// No error/URL/token can enter the notice text helpers even if strings are inspected.
		for _, s := range []string{ui.t("notice.updateTitle"), ui.t("notice.updateBody"), ui.t("notice.noAsset")} {
			for _, bad := range []string{"SECRET-TOKEN", "http", "404", "updater:"} {
				if strings.Contains(s, bad) {
					t.Fatalf("notice text %q leaked %q", s, bad)
				}
			}
		}
	})
}

func TestUpdateNotice_AnimationAutoHideOncePerSessionAndReducedMotion(t *testing.T) {
	base := newMockBackend()
	noticeSetLatest(base, noticeSampleRelease())
	h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
	h.ui.SetReducedMotion(false)

	// Trigger at t=0: entering phase, 8s auto-hide deadline, initial layout at top.
	h.at(0)
	n := &h.ui.updateNotice
	if n.phase != updateNoticeEntering {
		t.Fatalf("phase after trigger = %v, want entering", n.phase)
	}
	if !n.hideAt.Equal(testNow.Add(8 * time.Second)) {
		t.Fatalf("hideAt = %v, want +8s", n.hideAt)
	}
	if n.cardRect.Empty() || n.cardRect.Min.Y < 0 || n.cardRect.Max.Y > 900 {
		t.Fatalf("invalid initial card rect: %v", n.cardRect)
	}
	startY := n.cardRect.Min.Y
	firstHideAt := n.hideAt
	firstPhaseStart := n.phaseStart

	// Mid-enter: slide downward progress, same hideAt/version.
	h.at(130 * time.Millisecond)
	if n.phase != updateNoticeEntering {
		t.Fatalf("phase mid-enter = %v", n.phase)
	}
	if n.cardRect.Min.Y <= startY {
		t.Fatalf("card did not slide down during enter: startY=%d midY=%d", startY, n.cardRect.Min.Y)
	}
	if !n.hideAt.Equal(firstHideAt) || !n.phaseStart.Equal(firstPhaseStart) {
		t.Fatalf("animation restarted on frame: hideAt=%v phaseStart=%v", n.hideAt, n.phaseStart)
	}

	// Enter completes -> visible, then many frames must not reset timer or re-trigger.
	h.at(400 * time.Millisecond)
	if n.phase != updateNoticeVisible {
		t.Fatalf("phase after enter = %v", n.phase)
	}
	finalY := n.cardRect.Min.Y
	if n.cardRect.Min.Y < startY {
		t.Fatalf("final notice position above start: %d < %d", finalY, startY)
	}
	if wake := h.ui.updateNoticeWakeTime(); !wake.Equal(firstHideAt) {
		t.Fatalf("wake time = %v, want %v", wake, firstHideAt)
	}
	for _, d := range []time.Duration{time.Second, 4 * time.Second, 7900 * time.Millisecond} {
		h.at(d)
		if n.phase != updateNoticeVisible {
			t.Fatalf("notice left early at %v: phase=%v", d, n.phase)
		}
		if !n.hideAt.Equal(firstHideAt) || !n.phaseStart.Equal(firstPhaseStart) {
			t.Fatalf("frame at %v reset notice timing", d)
		}
		if len(n.shownVersions) != 1 {
			t.Fatalf("shownVersions grew to %d", len(n.shownVersions))
		}
	}
	if n.shownVersions["1.2.0"] != true {
		t.Fatalf("version key not marked shown: %+v", n.shownVersions)
	}

	// At ~8s auto-hide begins with slide-up+fade exit, then fully hidden at ~8.2s.
	h.at(8 * time.Second)
	if n.phase != updateNoticeLeaving {
		t.Fatalf("phase at 8s = %v, want leaving", n.phase)
	}
	leaveY := n.cardRect.Min.Y
	h.at(8100 * time.Millisecond)
	if n.phase != updateNoticeLeaving || n.cardRect.Min.Y >= leaveY {
		t.Fatalf("exit did not slide smoothly: phase=%v y=%d prev=%d", n.phase, n.cardRect.Min.Y, leaveY)
	}
	h.at(8250 * time.Millisecond)
	if n.phase != updateNoticeHidden || !n.cardRect.Empty() {
		t.Fatalf("notice not hidden after exit: phase=%v rect=%v", n.phase, n.cardRect)
	}
	if wake := h.ui.updateNoticeWakeTime(); !wake.IsZero() {
		t.Fatalf("timer not cancelled after hide: %v", wake)
	}
	if total := 8250 * time.Millisecond; total < 7*time.Second || total > 9*time.Second {
		t.Fatalf("auto-hide duration out of 7-9s: %v", total)
	}

	// Same version never re-shows in this session.
	h.at(9 * time.Second)
	h.at(10 * time.Second)
	if n.phase != updateNoticeHidden {
		t.Fatalf("same version re-shown in session: %+v", n.phase)
	}

	// A newer release is offered once as well.
	next := noticeSampleRelease()
	next.Version = "v1.3.0"
	noticeSetLatest(base, next)
	h.at(11 * time.Second)
	if n.phase != updateNoticeEntering {
		t.Fatalf("new version not offered: %+v", n.phase)
	}
	h.at(12 * time.Second)
	if n.phase != updateNoticeVisible {
		t.Fatalf("new version not visible after enter: %+v", n.phase)
	}
	if len(n.shownVersions) != 2 {
		t.Fatalf("shownVersions = %+v, want 2 versions", n.shownVersions)
	}
	h.at(19 * time.Second)
	if n.phase != updateNoticeLeaving {
		t.Fatalf("new version did not begin auto-hide at +8s: %+v", n.phase)
	}
	h.at(19300 * time.Millisecond)
	if n.phase != updateNoticeHidden {
		t.Fatalf("new version did not auto-hide: %+v", n.phase)
	}

	// Reduced motion: immediate visible/hide, no entering/leaving phases.
	baseRM := newMockBackend()
	noticeSetLatest(baseRM, noticeSampleRelease())
	hRM := newNoticeHarness(t, baseRM, baseRM, 440, 680, 1.0)
	hRM.ui.SetReducedMotion(true)
	hRM.at(0)
	nRM := &hRM.ui.updateNotice
	if nRM.phase != updateNoticeVisible {
		t.Fatalf("reduced motion phase = %v, want visible immediately", nRM.phase)
	}
	hRM.at(7900 * time.Millisecond)
	if nRM.phase != updateNoticeVisible {
		t.Fatalf("reduced motion hid early: %v", nRM.phase)
	}
	hRM.at(8 * time.Second)
	if nRM.phase != updateNoticeHidden || !nRM.cardRect.Empty() {
		t.Fatalf("reduced motion did not auto-hide at 8s: %+v", nRM.phase)
	}

	// Reduced motion persisted in settings (without calling SetReducedMotion) also applies.
	basePrefsRM := newMockBackend()
	basePrefsRM.prefs.Shoroh.ReducedMotion = true
	noticeSetLatest(basePrefsRM, noticeSampleRelease())
	hPrefsRM := newNoticeHarness(t, basePrefsRM, basePrefsRM, 440, 680, 1.0)
	hPrefsRM.at(0)
	if hPrefsRM.ui.updateNotice.phase != updateNoticeVisible {
		t.Fatalf("prefs reduced motion phase = %v, want visible immediately", hPrefsRM.ui.updateNotice.phase)
	}
}

func TestSettingsUpdatesCardManualCheckSkipAndInstall(t *testing.T) {
	base := newMockBackend()
	base.profiles = buildSampleProfiles()
	noticeSetLatest(base, noticeSampleRelease())
	h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
	h.ui.SetReducedMotion(true)
	h.ui.OpenSheet(SheetSettings, testNow)
	h.ui.dset.tab = dSetUpdates
	h.at(0)
	if h.ui.updateNotice.phase != updateNoticeVisible {
		t.Fatalf("notice not visible: %v", h.ui.updateNotice.phase)
	}
	// Manual Skip button on Settings -> Updates hides the notice and persists skip.
	h.ui.set.skipBtn.Click()
	h.at(time.Second)
	if got := base.GetSettings().SkippedVersion; got != "v1.2.0" {
		t.Fatalf("skip not persisted: %q", got)
	}
	if h.ui.updateNotice.phase != updateNoticeHidden {
		t.Fatalf("skipped version still shown in notice: %v", h.ui.updateNotice.phase)
	}
	if h.ui.availableUpdate() != nil {
		t.Fatal("availableUpdate returned skipped release")
	}
	// Clear skip, click install on the manual card; existing labeled Install & restart flow runs.
	h.ui.updatePrefs(func(s *settings.Settings) { s.SkippedVersion = "" })
	h.at(2 * time.Second)
	restarted := make(chan struct{}, 1)
	h.ui.SetOnRestart(func() { restarted <- struct{}{} })
	h.ui.set.installBtn.Click()
	h.at(3 * time.Second)
	noticeWaitFrames(t, h.frame, func() bool {
		select {
		case <-restarted:
			return true
		default:
			return false
		}
	})
}

func TestUpdateNotice_InstallOnlyOnClickRestartOfferAndErrors(t *testing.T) {
	t.Run("install click, progress, paused auto-hide, restart offer", func(t *testing.T) {
		base := newMockBackend()
		noticeSetLatest(base, noticeSampleRelease())
		nm := &noticeDownloadMock{mockBackend: base, gate: make(chan struct{}), onProg: true}
		h := newNoticeHarness(t, nm, base, 1440, 900, 1.0)
		h.ui.SetReducedMotion(true)
		restarted := make(chan struct{}, 2)
		h.ui.SetOnRestart(func() { restarted <- struct{}{} })
		h.at(0)
		n := &h.ui.updateNotice
		if n.phase != updateNoticeVisible || n.installRect.Empty() {
			t.Fatalf("notice not visible with install action: %+v", n)
		}
		// Merely showing the notice must never start a download/install.
		if nm.callCount() != 0 {
			t.Fatalf("download started without click: calls=%d", nm.callCount())
		}
		if n.installRect.Dx() <= 0 || n.installRect.Max.X > 1440 || n.installRect.Max.Y > 900 {
			t.Fatalf("install rect out of bounds: %v", n.installRect)
		}
		// Programmatic click models the user clicking Install. The worker runs
		// asynchronously and reports progress from its goroutine, so observe
		// both the mock invocation and the progress callback before asserting.
		n.installBtn.Click()
		h.at(100 * time.Millisecond)
		noticeWaitFor(t, func() bool {
			if nm.callCount() != 1 {
				return false
			}
			done, total := h.ui.updateDownloadProgress()
			return total > 0 && done*100 >= 50*total
		})
		if nm.callCount() != 1 || !n.installing || n.installed {
			t.Fatalf("click did not start one download: calls=%d installing=%v installed=%v", nm.callCount(), n.installing, n.installed)
		}
		_, _, action, show, restart, enabled := h.ui.updateNoticeTextView()
		if !show || restart || enabled || !strings.Contains(action, "50%") {
			t.Fatalf("downloading action = %q show=%v restart=%v enabled=%v", action, show, restart, enabled)
		}
		// Clicking Install again while downloading must not start a second worker.
		n.installBtn.Click()
		h.at(200 * time.Millisecond)
		if nm.callCount() != 1 {
			t.Fatalf("duplicate install started: calls=%d", nm.callCount())
		}
		// Auto-hide is paused while the user-requested install is in flight.
		h.at(10 * time.Second)
		if n.phase != updateNoticeVisible {
			t.Fatalf("notice hid during active install: phase=%v", n.phase)
		}
		if wake := h.ui.updateNoticeWakeTime(); !wake.IsZero() {
			t.Fatalf("timer scheduled while installing: %v", wake)
		}
		// Complete download (verified path invoked) -> installed state offering Restart.
		close(nm.gate)
		h.waitFor(func() bool { return !h.ui.updateDownloading() && n.installed && !n.installing })
		h.at(10 * time.Second)
		if !n.installed || n.installing {
			t.Fatalf("installed state not applied: installed=%v installing=%v", n.installed, n.installing)
		}
		if n.restartRect.Empty() || !n.installRect.Empty() {
			t.Fatalf("restart action not offered: restartRect=%v installRect=%v", n.restartRect, n.installRect)
		}
		// No automatic restart before the user clicks Restart.
		select {
		case <-restarted:
			t.Fatal("restart hook invoked without restart click")
		default:
		}
		if base.Snapshot().State != core.StateIdle {
			t.Fatalf("unexpected state mutation: %v", base.Snapshot().State)
		}
		// Only the explicit Restart click invokes the host restart hook.
		n.restartBtn.Click()
		h.at(10 * time.Second)
		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatal("restart hook not invoked after restart click")
		}
		if n.phase != updateNoticeHidden {
			t.Fatalf("notice not hidden after restart click: %v", n.phase)
		}
	})

	t.Run("active VPN is not stopped on install without restart click", func(t *testing.T) {
		base := newMockBackend()
		base.snap = core.Snapshot{SessionID: 9, State: core.StateRunning, Mode: core.ModeTUN, ProfileID: "p-home"}
		noticeSetLatest(base, noticeSampleRelease())
		nm := &noticeDownloadMock{mockBackend: base}
		h := newNoticeHarness(t, nm, base, 440, 680, 1.0)
		h.ui.SetReducedMotion(true)
		restarted := make(chan struct{}, 1)
		h.ui.SetOnRestart(func() { restarted <- struct{}{} })
		h.at(0)
		h.ui.updateNotice.installBtn.Click()
		h.at(time.Second)
		h.waitFor(func() bool {
			return !h.ui.updateDownloading() && h.ui.updateNotice.installed && !h.ui.updateNotice.installing
		})
		h.at(2 * time.Second)
		if !h.ui.updateNotice.installed {
			t.Fatal("install did not complete")
		}
		if base.Snapshot().State != core.StateRunning || base.Snapshot().SessionID != 9 {
			t.Fatalf("active session changed unexpectedly: %+v", base.Snapshot())
		}
		select {
		case <-restarted:
			t.Fatal("active VPN restart hook invoked automatically")
		default:
		}
		// If the user ignores the notice, it auto-hides and leaves the session alone.
		h.at(11 * time.Second)
		if h.ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("installed notice did not auto-hide: %v", h.ui.updateNotice.phase)
		}
		if base.Snapshot().State != core.StateRunning {
			t.Fatalf("session dropped after ignoring installed notice: %+v", base.Snapshot())
		}
	})

	t.Run("install error shows generic toast, keeps retry, never leaks error text", func(t *testing.T) {
		base := newMockBackend()
		noticeSetLatest(base, noticeSampleRelease())
		nm := &noticeDownloadMock{mockBackend: base, err: errors.New("https://user:pass@host/?token=SECRET-DL")}
		h := newNoticeHarness(t, nm, base, 1440, 900, 1.0)
		h.ui.SetReducedMotion(true)
		restarted := make(chan struct{}, 1)
		h.ui.SetOnRestart(func() { restarted <- struct{}{} })
		h.at(0)
		n := &h.ui.updateNotice
		n.installBtn.Click()
		h.at(time.Second)
		h.waitFor(func() bool {
			return !h.ui.updateDownloading() && !n.installing && h.ui.toastText == h.ui.t("toast.updateFailed")
		})
		h.at(2 * time.Second)
		if n.installed || n.installing || n.phase != updateNoticeVisible {
			t.Fatalf("failed install state wrong: installed=%v installing=%v phase=%v", n.installed, n.installing, n.phase)
		}
		if h.ui.toastText != h.ui.t("toast.updateFailed") {
			t.Fatalf("toast = %q, want %q", h.ui.toastText, h.ui.t("toast.updateFailed"))
		}
		title, body, action, show, restart, enabled := h.ui.updateNoticeTextView()
		for _, s := range []string{title, body, action} {
			for _, bad := range []string{"SECRET-DL", "user:pass", "http"} {
				if strings.Contains(s, bad) {
					t.Fatalf("notice text leaked %q: %q", bad, s)
				}
			}
		}
		if !show || restart || !enabled || action != h.ui.t("notice.install") {
			t.Fatalf("retry action not restored: action=%q show=%v restart=%v enabled=%v", action, show, restart, enabled)
		}
		select {
		case <-restarted:
			t.Fatal("restart fired on install failure")
		default:
		}
		// Retry succeeds after transient failure.
		nm.setErr(nil)
		n.installBtn.Click()
		h.at(3 * time.Second)
		h.waitFor(func() bool { return !h.ui.updateDownloading() && n.installed && !n.installing })
		h.at(4 * time.Second)
		if !n.installed || n.installing || nm.callCount() != 2 {
			t.Fatalf("retry did not complete: installed=%v installing=%v calls=%d", n.installed, n.installing, nm.callCount())
		}
	})
}

func TestUpdateNotice_NoAssetHonestStateAndSanitizedText(t *testing.T) {
	base := newMockBackend()
	rel := noticeSampleRelease()
	rel.Version = "v2.0.0\nhttps://evil.invalid/?token=SECRET1234567890abcdef"
	rel.AssetURL = ""
	rel.ChecksumsURL = ""
	noticeSetLatest(base, rel)
	h := newNoticeHarness(t, base, base, 440, 680, 1.0)
	h.ui.SetReducedMotion(true)
	h.at(0)
	n := &h.ui.updateNotice
	if n.phase != updateNoticeVisible {
		t.Fatalf("notice not visible: %v", n.phase)
	}
	title, body, action, show, _, _ := h.ui.updateNoticeTextView()
	if show || action != "" || n.installRect.Empty() == false {
		t.Fatalf("install action offered without asset: show=%v action=%q rect=%v", show, action, n.installRect)
	}
	if body != h.ui.t("notice.noAsset") {
		t.Fatalf("body = %q, want noAsset", body)
	}
	for _, s := range []string{title, body, n.versionLabel} {
		for _, bad := range []string{"http", "token", "SECRET", "\n"} {
			if strings.Contains(s, bad) {
				t.Fatalf("sanitized notice leaked %q in %q", bad, s)
			}
		}
	}
	if strings.Contains(n.versionLabel, "…") {
		t.Fatalf("long version not bounded with ellipsis: %q", n.versionLabel)
	}
	// Clicking/ignoring: no download call and auto-hide still works.
	h.at(8 * time.Second)
	if n.phase != updateNoticeHidden {
		t.Fatalf("no-asset notice did not auto-hide: %v", n.phase)
	}
}

func TestUpdateNotice_DismissClickThroughAndRestartNotForced(t *testing.T) {
	base := newMockBackend()
	base.profiles = buildSampleProfiles()
	noticeSetLatest(base, noticeSampleRelease())
	h := newNoticeHarness(t, base, base, 1440, 900, 1.0)
	h.ui.SetReducedMotion(true)
	h.at(0)
	n := &h.ui.updateNotice
	if n.phase != updateNoticeVisible {
		t.Fatalf("notice not visible: %v", n.phase)
	}
	// Clicking a sidebar navigation item outside the notice still works unobstructed.
	// Profiles row: x 12..228, y 146..194 (second nav row).
	h.clickAt(100, 160)
	if h.ui.ActivePage() != PageProfiles {
		t.Fatalf("click outside notice blocked: active page = %v, want Profiles", h.ui.ActivePage())
	}
	if n.phase != updateNoticeVisible {
		t.Fatalf("outside click hid notice: %v", n.phase)
	}
	// Pointer click on the dismiss button works and does not trigger install/restart.
	restarted := make(chan struct{}, 1)
	h.ui.SetOnRestart(func() { restarted <- struct{}{} })
	h.clickRect(n.dismissRect)
	if n.phase != updateNoticeHidden {
		t.Fatalf("dismiss click did not hide notice: %v", n.phase)
	}
	if n.shownVersions["1.2.0"] != true {
		t.Fatal("dismissed version not remembered for session")
	}
	h.at(time.Second)
	if n.phase != updateNoticeHidden {
		t.Fatalf("same version re-appeared after dismiss: %v", n.phase)
	}
	select {
	case <-restarted:
		t.Fatal("dismiss triggered restart")
	default:
	}
}

func TestUpdateNotice_PointerClicksInstallButton(t *testing.T) {
	base := newMockBackend()
	noticeSetLatest(base, noticeSampleRelease())
	nm := &noticeDownloadMock{mockBackend: base}
	h := newNoticeHarness(t, nm, base, 1440, 900, 1.0)
	h.ui.SetReducedMotion(true)
	h.at(0)
	n := &h.ui.updateNotice
	if n.installRect.Empty() {
		t.Fatal("missing install rect")
	}
	h.clickRect(n.installRect)
	noticeWaitFor(t, func() bool { return nm.callCount() == 1 })
	h.waitFor(func() bool { return !h.ui.updateDownloading() && n.installed && !n.installing })
	h.at(time.Second)
	if !n.installed {
		t.Fatalf("pointer install click did not reach verified download flow: installed=%v calls=%d", n.installed, nm.callCount())
	}
}

func TestUpdateNotice_ResponsiveThemesLanguagesAndScale(t *testing.T) {
	type layoutCase struct {
		name  string
		w, h  int
		scale float32
	}
	cases := []layoutCase{
		{"min-400x560-1x", 400, 560, 1.0},
		{"compact-440x680-1x", 440, 680, 1.0},
		{"compact-440x680-1.5x", 660, 1020, 1.5},
		{"compact-440x680-2x", 880, 1360, 2.0},
		{"medium-1024x720-1x", 1024, 720, 1.0},
		{"wide-1440x900-1x", 1440, 900, 1.0},
	}
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		for _, themeID := range []string{theme.ThemeDark, theme.ThemeLight} {
			for _, lc := range cases {
				t.Run(fmt.Sprintf("%s/%s/%s", lang, themeID, lc.name), func(t *testing.T) {
					base := newMockBackend()
					base.prefs.Language = lang
					base.prefs.Theme = themeID
					rel := noticeSampleRelease()
					rel.Version = "v9.8.7-rc.1+build.1234567890"
					noticeSetLatest(base, rel)
					h := newNoticeHarness(t, base, base, lc.w, lc.h, lc.scale)
					h.ui.SetReducedMotion(true)
					h.at(0)
					n := &h.ui.updateNotice
					if n.phase != updateNoticeVisible {
						t.Fatalf("phase = %v", n.phase)
					}
					win := image.Rect(0, 0, lc.w, lc.h)
					if n.cardRect.Empty() || !n.cardRect.In(win) {
						t.Fatalf("card rect %v outside window %v", n.cardRect, win)
					}
					// Card stays a compact top drawer (not a full-screen modal).
					maxH := int(float32(110)*lc.scale) + 2
					if n.cardRect.Dy() > maxH {
						t.Fatalf("card too tall for compact drawer: %d > %d", n.cardRect.Dy(), maxH)
					}
					if n.cardRect.Min.Y < int(38*lc.scale) {
						t.Fatalf("card overlaps window chrome: top=%d", n.cardRect.Min.Y)
					}
					if n.cardRect.Dx() > lc.w-2*int(12*lc.scale) {
						t.Fatalf("card wider than window margins: %d > %d", n.cardRect.Dx(), lc.w-2*int(12*lc.scale))
					}
					if n.installRect.Empty() || !n.installRect.In(n.cardRect) || n.dismissRect.Empty() || !n.dismissRect.In(n.cardRect) {
						t.Fatalf("button rects invalid: install=%v dismiss=%v card=%v", n.installRect, n.dismissRect, n.cardRect)
					}
					title, body, action, show, _, _ := h.ui.updateNoticeTextView()
					if !show || title == "" || body == "" || action == "" {
						t.Fatalf("empty notice texts: %q %q %q", title, body, action)
					}
					if strings.Contains(body, "%s") || strings.Contains(body, "%!") {
						t.Fatalf("formatting left unresolved: %q", body)
					}
					// Layout all notice states in this geometry/theme/font.
					n.installing = true
					h.at(100 * time.Millisecond)
					if n.cardRect.Empty() || !n.cardRect.In(win) {
						t.Fatalf("downloading card rect %v outside %v", n.cardRect, win)
					}
					n.installing = false
					n.installed = true
					h.at(200 * time.Millisecond)
					if n.cardRect.Empty() || !n.cardRect.In(win) {
						t.Fatalf("installed card rect %v outside %v", n.cardRect, win)
					}
					n.installed = false
					n.release.AssetURL = ""
					h.at(300 * time.Millisecond)
					if n.cardRect.Empty() || !n.cardRect.In(win) || !n.installRect.Empty() {
						t.Fatalf("no-asset state invalid: card=%v install=%v", n.cardRect, n.installRect)
					}
				})
			}
		}
	}
}

func TestUpdateNotice_FontScaleCompactWindows(t *testing.T) {
	for _, lang := range []string{LangSettingRU, LangSettingEN} {
		for _, fs := range []float32{1.35, 1.75} {
			base := newMockBackend()
			base.prefs.Language = lang
			noticeSetLatest(base, noticeSampleRelease())
			h := newNoticeHarness(t, base, base, 440, 680, 1.0)
			h.fontScale = fs
			h.ui.SetReducedMotion(true)
			h.at(0)
			n := &h.ui.updateNotice
			if n.phase != updateNoticeVisible || n.cardRect.Empty() || !n.cardRect.In(image.Rect(0, 0, 440, 680)) {
				t.Fatalf("lang=%s fontScale=%.2f invalid card rect: phase=%v rect=%v", lang, fs, n.phase, n.cardRect)
			}
			if n.cardRect.Dy() > 150 {
				t.Fatalf("lang=%s fontScale=%.2f card too tall: %d", lang, fs, n.cardRect.Dy())
			}
			if n.installRect.Empty() || !n.installRect.In(n.cardRect) || n.dismissRect.Empty() || !n.dismissRect.In(n.cardRect) {
				t.Fatalf("lang=%s fontScale=%.2f buttons outside card: install=%v dismiss=%v card=%v", lang, fs, n.installRect, n.dismissRect, n.cardRect)
			}
		}
	}
}

func TestUpdateNotice_LoopbackBackgroundCheckAndVerifiedInstall(t *testing.T) {
	newBin := []byte("protom-gui-v1.0.1-verified")
	sum := sha256.Sum256(newBin)
	assetName := fmt.Sprintf("protom-gui-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	var requests atomic.Int32
	var releaseTag atomic.Value
	releaseTag.Store("v1.0.1")
	var checksumHex atomic.Value
	checksumHex.Store(hex.EncodeToString(sum[:]))
	var serveBadChecksum atomic.Bool

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/release":
			tag, _ := releaseTag.Load().(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag,
				"body":     "Security fixes",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/bin/" + assetName, "size": len(newBin)},
					{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/SHA256SUMS", "size": 128},
				},
			})
		case "/bin/" + assetName:
			_, _ = w.Write(newBin)
		case "/SHA256SUMS":
			h, _ := checksumHex.Load().(string)
			fmt.Fprintf(w, "%s  %s\n", h, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	newChecker := func() *updater.Checker {
		c := updater.NewChecker("dracula-q/protoM-client", srv.URL+"/release", srv.Client())
		c.AssetKind = "gui"
		return c
	}
	newFakeExe := func(t *testing.T) string {
		name := "protom-gui"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		exe := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(exe, []byte("old-gui"), 0o755); err != nil {
			t.Fatal(err)
		}
		return exe
	}

	t.Run("background check on launch shows once and click installs verified binary", func(t *testing.T) {
		requests.Store(0)
		releaseTag.Store("v1.0.1")
		checksumHex.Store(hex.EncodeToString(sum[:]))
		serveBadChecksum.Store(false)
		fakeExe := newFakeExe(t)
		lb, err := NewLiveBackend(LiveBackendOptions{
			StateDir:               t.TempDir(),
			SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
			UpdateChecker:          newChecker(),
			CurrentVersion:         "v1.0.0",
			ExecutablePath:         fakeExe,
			AutoUpdateInitialDelay: 15 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer lb.Close()
		noticeWaitFor(t, func() bool { return lb.LatestUpdate() != nil })
		ui, err := NewUI(lb, nil)
		if err != nil {
			t.Fatal(err)
		}
		ui.SetReducedMotion(true)
		restarted := make(chan struct{}, 1)
		ui.SetOnRestart(func() { restarted <- struct{}{} })
		var router input.Router
		now := testNow
		frame := func() {
			var ops op.Ops
			gtx := layout.Context{Ops: &ops, Source: router.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900))}
			ui.Layout(gtx)
			router.Frame(&ops)
		}
		frame()
		now = now.Add(time.Second)
		frame()
		n := &ui.updateNotice
		if n.phase != updateNoticeVisible || n.versionLabel != "v1.0.1" {
			t.Fatalf("launch notice not visible for real release: phase=%v label=%q", n.phase, n.versionLabel)
		}
		if _, err := os.Stat(fakeExe); err != nil {
			t.Fatalf("fake exe missing: %v", err)
		}
		// Still not installed before the click.
		if got, _ := os.ReadFile(fakeExe); string(got) != "old-gui" {
			t.Fatalf("binary changed without click: %q", got)
		}
		n.installBtn.Click()
		frame()
		noticeWaitFrames(t, frame, func() bool {
			return !ui.updateDownloading() && n.installed && !n.installing
		})
		now = now.Add(time.Second)
		frame()
		frame()
		if !n.installed || n.installing {
			t.Fatalf("verified loopback install did not complete: installed=%v installing=%v", n.installed, n.installing)
		}
		got, err := os.ReadFile(fakeExe)
		if err != nil || string(got) != string(newBin) {
			t.Fatalf("verified binary not applied: got=%q err=%v", got, err)
		}
		select {
		case <-restarted:
			t.Fatal("restart happened before click")
		default:
		}
		n.restartBtn.Click()
		frame()
		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatal("restart callback not invoked after explicit click")
		}
	})

	t.Run("checksum mismatch blocks install and keeps old binary", func(t *testing.T) {
		requests.Store(0)
		releaseTag.Store("v1.0.1")
		checksumHex.Store(strings.Repeat("0", 64))
		serveBadChecksum.Store(true)
		fakeExe := newFakeExe(t)
		lb, err := NewLiveBackend(LiveBackendOptions{
			StateDir:               t.TempDir(),
			SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
			UpdateChecker:          newChecker(),
			CurrentVersion:         "v1.0.0",
			ExecutablePath:         fakeExe,
			DisableAutoUpdateCheck: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer lb.Close()
		info, err := lb.CheckForUpdate(context.Background())
		if err != nil || info == nil || !info.UpdateAvailable {
			t.Fatalf("check: info=%+v err=%v", info, err)
		}
		ui, err := NewUI(lb, nil)
		if err != nil {
			t.Fatal(err)
		}
		ui.SetReducedMotion(true)
		var router input.Router
		now := testNow
		frame := func() {
			var ops op.Ops
			gtx := layout.Context{Ops: &ops, Source: router.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900))}
			ui.Layout(gtx)
			router.Frame(&ops)
		}
		frame()
		now = now.Add(time.Second)
		frame()
		n := &ui.updateNotice
		if n.phase != updateNoticeVisible {
			t.Fatalf("notice not visible: %v", n.phase)
		}
		n.installBtn.Click()
		frame()
		noticeWaitFrames(t, frame, func() bool {
			return !ui.updateDownloading() && !n.installing && ui.toastText == ui.t("toast.updateFailed")
		})
		now = now.Add(time.Second)
		frame()
		frame()
		if n.installed || n.installing {
			t.Fatalf("bad checksum marked installed: installed=%v installing=%v", n.installed, n.installing)
		}
		if ui.toastText != ui.t("toast.updateFailed") {
			t.Fatalf("toast = %q, want updateFailed", ui.toastText)
		}
		got, err := os.ReadFile(fakeExe)
		if err != nil || string(got) != "old-gui" {
			t.Fatalf("old binary modified after checksum mismatch: got=%q err=%v", got, err)
		}
	})

	t.Run("no update from loopback yields no notice", func(t *testing.T) {
		requests.Store(0)
		releaseTag.Store("v1.0.0")
		checksumHex.Store(hex.EncodeToString(sum[:]))
		fakeExe := newFakeExe(t)
		lb, err := NewLiveBackend(LiveBackendOptions{
			StateDir:               t.TempDir(),
			SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
			UpdateChecker:          newChecker(),
			CurrentVersion:         "v1.0.0",
			ExecutablePath:         fakeExe,
			DisableAutoUpdateCheck: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer lb.Close()
		info, err := lb.CheckForUpdate(context.Background())
		if err != nil || info == nil || info.UpdateAvailable {
			t.Fatalf("check: info=%+v err=%v", info, err)
		}
		ui, err := NewUI(lb, nil)
		if err != nil {
			t.Fatal(err)
		}
		ui.SetReducedMotion(true)
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: testNow, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1440, 900))}
		ui.Layout(gtx)
		if ui.updateNotice.phase != updateNoticeHidden {
			t.Fatalf("notice shown when up to date: %v", ui.updateNotice.phase)
		}
	})
}
