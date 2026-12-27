package gui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/updater"
)

type updateStatusTestBackend struct {
	*mockBackend

	mu      sync.Mutex
	gate    <-chan struct{}
	err     error
	release *updater.ReleaseInfo
}

func (b *updateStatusTestBackend) setResult(gate <-chan struct{}, err error, rel *updater.ReleaseInfo) {
	b.mu.Lock()
	b.gate, b.err, b.release = gate, err, rel
	b.mu.Unlock()
}

func (b *updateStatusTestBackend) CheckForUpdate(ctx context.Context) (*updater.ReleaseInfo, error) {
	b.mu.Lock()
	gate, err, rel := b.gate, b.err, b.release
	b.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return &updater.ReleaseInfo{UpdateAvailable: false, CurrentVersion: "1.0.0", Version: "1.0.0"}, nil
	}
	cp := *rel
	return &cp, nil
}

func waitUpdateStatusCheckDone(t *testing.T, ui *UI) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		ui.asyncMu.Lock()
		checking := ui.set.async.checking
		ui.asyncMu.Unlock()
		if !checking {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("update check did not finish in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func updateStatusUpToDateLine(ui *UI, now time.Time) (string, bool) {
	ui.asyncMu.Lock()
	a := ui.set.async
	ui.asyncMu.Unlock()
	return ui.updateUpToDateStatus(now, a.checking, a.checkErr, a.checkOK, a.checkedAt)
}

// TestUpdateUpToDateStatusRequiresSuccessfulCheck guards against showing
// "up to date" before a successful response, during a request, after an error,
// or solely from the persisted timestamp of an earlier attempt.
func TestUpdateUpToDateStatusRequiresSuccessfulCheck(t *testing.T) {
	mb := newMockBackend()
	mb.prefs.LastUpdateCheck = time.Now().Add(-24 * time.Hour).UTC()
	b := &updateStatusTestBackend{mockBackend: mb}
	ui, err := NewUI(b, nil)
	if err != nil {
		t.Fatalf("NewUI: %v", err)
	}
	ui.SetReducedMotion(true)
	if ui.prefs.LastUpdateCheck.IsZero() {
		t.Fatal("test setup: persisted LastUpdateCheck not loaded")
	}
	now := time.Now()

	// Idle with only an old persisted attempt timestamp.
	if msg, ok := updateStatusUpToDateLine(ui, now); ok || msg != "" {
		t.Fatalf("idle/old timestamp shows up to date: ok=%v msg=%q", ok, msg)
	}
	// Exercise both Settings -> Updates renderers in this idle state.
	ui.OpenSheet(SheetSettings, now)
	ui.set.tab = settingsTabUpdates
	_ = layoutFrame(ui, 440, 680, 1.0)
	ui.dset.tab = dSetUpdates
	_ = layoutFrame(ui, 1440, 900, 1.0)

	// Request in flight, then failure: never show up to date.
	gate1 := make(chan struct{})
	b.setResult(gate1, errors.New("test offline"), nil)
	ui.checkForUpdateAsync()
	if msg, ok := updateStatusUpToDateLine(ui, now); ok || msg != "" {
		t.Fatalf("in-flight check shows up to date: ok=%v msg=%q", ok, msg)
	}
	close(gate1)
	waitUpdateStatusCheckDone(t, ui)
	ui.asyncMu.Lock()
	checkErr, checkOK := ui.set.async.checkErr, ui.set.async.checkOK
	ui.asyncMu.Unlock()
	if !checkErr || checkOK {
		t.Fatalf("failed check state: checkErr=%v checkOK=%v", checkErr, checkOK)
	}
	if msg, ok := updateStatusUpToDateLine(ui, now); ok || msg != "" {
		t.Fatalf("failed check shows up to date: ok=%v msg=%q", ok, msg)
	}

	// Successful no-update response enables the localized status.
	gate2 := make(chan struct{})
	b.setResult(gate2, nil, &updater.ReleaseInfo{UpdateAvailable: false, CurrentVersion: "1.0.0", Version: "1.0.0"})
	ui.checkForUpdateAsync()
	if msg, ok := updateStatusUpToDateLine(ui, now); ok || msg != "" {
		t.Fatalf("new in-flight check shows old state: ok=%v msg=%q", ok, msg)
	}
	close(gate2)
	waitUpdateStatusCheckDone(t, ui)
	ui.asyncMu.Lock()
	checkErr, checkOK = ui.set.async.checkErr, ui.set.async.checkOK
	checkedAt := ui.set.async.checkedAt
	ui.asyncMu.Unlock()
	if checkErr || !checkOK || checkedAt.IsZero() {
		t.Fatalf("successful check state: checkErr=%v checkOK=%v checkedAt=%v", checkErr, checkOK, checkedAt)
	}
	statusNow := time.Now()
	msg, ok := updateStatusUpToDateLine(ui, statusNow)
	want := ui.t("set.upToDate") + " · " + ui.tf("set.checked", ui.loc.Ago(statusNow, checkedAt))
	if !ok || msg != want {
		t.Fatalf("successful check status = %q, %v; want %q, true", msg, ok, want)
	}

	// Russian localization remains intact.
	ui.langSetting = LangSettingRU
	ui.loc = NewLocalizer(LangRU)
	ruMsg, ok := updateStatusUpToDateLine(ui, statusNow)
	if !ok || !strings.Contains(ruMsg, "Установлена актуальная версия.") || !strings.Contains(ruMsg, "проверено") {
		t.Fatalf("RU status = %q, ok=%v", ruMsg, ok)
	}

	// A later failed attempt hides the previous successful result.
	gate3 := make(chan struct{})
	b.setResult(gate3, errors.New("test offline again"), nil)
	ui.checkForUpdateAsync()
	if msg, ok := updateStatusUpToDateLine(ui, statusNow); ok || msg != "" {
		t.Fatalf("new in-flight check shows previous up-to-date result: ok=%v msg=%q", ok, msg)
	}
	close(gate3)
	waitUpdateStatusCheckDone(t, ui)
	if msg, ok := updateStatusUpToDateLine(ui, statusNow); ok || msg != "" {
		t.Fatalf("failed retry shows previous up-to-date result: ok=%v msg=%q", ok, msg)
	}
}
