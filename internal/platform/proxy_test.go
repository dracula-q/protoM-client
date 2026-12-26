package platform

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"testing"
)

type fakeProxyDriver struct {
	mu           sync.Mutex
	supportedErr error
	state        ProxyState
	readErr      error
	writeErr     error
	writes       []ProxyState
	tamperAfter  bool // if true, WriteState alters port so verification fails
}

func (f *fakeProxyDriver) Supported() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.supportedErr
}

func (f *fakeProxyDriver) ReadState() (ProxyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return ProxyState{}, f.readErr
	}
	return f.state.Normalize(), nil
}

func (f *fakeProxyDriver) WriteState(st ProxyState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return f.writeErr
	}
	norm := st.Normalize()
	f.writes = append(f.writes, norm)
	if f.tamperAfter {
		norm.HTTP.Port++
	}
	f.state = norm
	return nil
}

func (f *fakeProxyDriver) setExternal(st ProxyState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = st.Normalize()
}

func (f *fakeProxyDriver) current() ProxyState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.Normalize()
}

// Mandatory scenario (a): user had a PAC URL before Start -> PAC is restored on Stop.
func TestProxyManager_RestoresPACAfterStop(t *testing.T) {
	dir := t.TempDir()
	original := ProxyState{
		Enabled:    true,
		Mode:       ProxyModePAC,
		PACURL:     "http://corp.example.internal/proxy.pac",
		AutoDetect: true,
	}
	drv := &fakeProxyDriver{state: original}

	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}

	target, err := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
	if err != nil {
		t.Fatalf("ManualProxyState: %v", err)
	}
	if err := mgr.Apply(target); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Verify journal exists with 0600 permissions and records original + applied + owner ID.
	fi, err := os.Stat(mgr.JournalPath())
	if err != nil {
		t.Fatalf("journal stat: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode = %o, want 0600", fi.Mode().Perm())
	}
	j, err := readProxyJournal(mgr.JournalPath())
	if err != nil {
		t.Fatalf("readProxyJournal: %v", err)
	}
	if j.OwnerID != mgr.OwnerID() {
		t.Fatalf("journal owner = %q, want %q", j.OwnerID, mgr.OwnerID())
	}
	if !j.Original.Equal(original) {
		t.Fatalf("journal original = %+v, want %+v", j.Original, original)
	}
	if !drv.current().Equal(target) {
		t.Fatalf("applied OS state = %+v, want %+v", drv.current(), target)
	}

	// Stop -> restore exact PAC state and delete journal.
	if err := mgr.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !drv.current().Equal(original) {
		t.Fatalf("restored OS state = %+v, want %+v", drv.current(), original)
	}
	if drv.current().PACURL != original.PACURL || !drv.current().AutoDetect {
		t.Fatalf("PACURL/AutoDetect not preserved: %+v", drv.current())
	}
	if _, err := os.Stat(mgr.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal should be removed after Restore, stat err = %v", err)
	}
}

// Mandatory scenario (b): user switched to another proxy while protoM was running ->
// Stop preserves the user's new proxy, returns ErrProxyConflict, and clears journal.
func TestProxyManager_PreservesExternalUserChangeOnConflict(t *testing.T) {
	dir := t.TempDir()
	original := ProxyState{Enabled: false, Mode: ProxyModeNone}
	drv := &fakeProxyDriver{state: original}

	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}

	target, err := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
	if err != nil {
		t.Fatalf("ManualProxyState: %v", err)
	}
	if err := mgr.Apply(target); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Simulate user manually switching OS proxy while protoM is running.
	userChoice, err := ManualProxyState("10.20.30.40:3128", "", []string{"localhost", "*.corp.local"})
	if err != nil {
		t.Fatalf("ManualProxyState userChoice: %v", err)
	}
	drv.setExternal(userChoice)
	writesBefore := len(drv.writes)

	err = mgr.Restore()
	if !errors.Is(err, ErrProxyConflict) {
		t.Fatalf("Restore err = %v, want ErrProxyConflict", err)
	}
	// Must NOT have overwritten user's settings.
	if len(drv.writes) != writesBefore {
		t.Fatalf("driver WriteState was called on conflict (%d -> %d)", writesBefore, len(drv.writes))
	}
	if !drv.current().Equal(userChoice) {
		t.Fatalf("OS state = %+v, want preserved userChoice %+v", drv.current(), userChoice)
	}
	// Journal must be removed once conflict is resolved.
	if _, err := os.Stat(mgr.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal should be removed after conflict resolution, stat err = %v", err)
	}
}

// Mandatory scenario (c): crash recovery on next startup restores orphaned protoM state.
func TestProxyManager_CrashRecoveryRestoresOrphanedState(t *testing.T) {
	dir := t.TempDir()
	original := ProxyState{
		Enabled: true,
		Mode:    ProxyModePAC,
		PACURL:  "https://example.org/auto.pac",
	}
	applied, err := ManualProxyState("127.0.0.1:8088", "127.0.0.1:1088", nil)
	if err != nil {
		t.Fatalf("ManualProxyState: %v", err)
	}

	// Simulate a crashed process: journal left on disk, OS still has applied proxy,
	// and OS released the lock when the dead process exited.
	if err := writeProxyJournal(proxyJournalPath(dir), &ProxyJournal{
		Version:  proxyJournalVersion,
		OwnerID:  "crashed-owner-id",
		Original: original,
		Applied:  applied,
	}); err != nil {
		t.Fatalf("writeProxyJournal: %v", err)
	}

	drv := &fakeProxyDriver{state: applied}
	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}
	if err := mgr.RecoverStale(); err != nil {
		t.Fatalf("RecoverStale: %v", err)
	}
	if !drv.current().Equal(original) {
		t.Fatalf("recovered OS state = %+v, want %+v", drv.current(), original)
	}
	if _, err := os.Stat(mgr.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale journal should be removed, stat err = %v", err)
	}
}

// Mandatory scenario (d): concurrent writer lock refusal prevents two instances
// from modifying OS proxy concurrently.
func TestProxyManager_ConcurrentWriterLockRefusal(t *testing.T) {
	dir := t.TempDir()
	drv := &fakeProxyDriver{state: ProxyState{Mode: ProxyModeNone}}

	mgr1, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager 1: %v", err)
	}
	mgr2, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager 2: %v", err)
	}

	target1, _ := ManualProxyState("127.0.0.1:8081", "127.0.0.1:1081", nil)
	target2, _ := ManualProxyState("127.0.0.1:8082", "127.0.0.1:1082", nil)

	if err := mgr1.Apply(target1); err != nil {
		t.Fatalf("mgr1.Apply: %v", err)
	}

	// Second manager must be refused while first holds the lock.
	if err := mgr2.Apply(target2); !errors.Is(err, ErrProxyLocked) {
		t.Fatalf("mgr2.Apply err = %v, want ErrProxyLocked", err)
	}
	if err := mgr2.RecoverStale(); !errors.Is(err, ErrProxyLocked) {
		t.Fatalf("mgr2.RecoverStale err = %v, want ErrProxyLocked", err)
	}
	if !drv.current().Equal(target1) {
		t.Fatalf("OS state changed despite lock refusal: %+v", drv.current())
	}

	// After first restores and releases lock, second can acquire and apply cleanly.
	if err := mgr1.Restore(); err != nil {
		t.Fatalf("mgr1.Restore: %v", err)
	}
	if err := mgr2.Apply(target2); err != nil {
		t.Fatalf("mgr2.Apply after release: %v", err)
	}
	if err := mgr2.Restore(); err != nil {
		t.Fatalf("mgr2.Restore: %v", err)
	}
}

func TestProxyManager_KeepsJournalOnRestoreFailureForRetry(t *testing.T) {
	dir := t.TempDir()
	original := ProxyState{Mode: ProxyModeNone}
	drv := &fakeProxyDriver{state: original}

	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}
	target, _ := ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", nil)
	if err := mgr.Apply(target); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Inject transient OS write error during Restore.
	drv.mu.Lock()
	drv.writeErr = errors.New("simulated dbus failure")
	drv.mu.Unlock()

	if err := mgr.Restore(); err == nil {
		t.Fatal("Restore unexpectedly succeeded during write failure")
	}
	// Journal must remain on disk so retry succeeds!
	if _, err := os.Stat(mgr.JournalPath()); err != nil {
		t.Fatalf("journal must be retained on failed restore: %v", err)
	}

	// Clear transient error and retry Restore.
	drv.mu.Lock()
	drv.writeErr = nil
	drv.mu.Unlock()

	if err := mgr.Restore(); err != nil {
		t.Fatalf("Restore retry failed: %v", err)
	}
	if !drv.current().Equal(original) {
		t.Fatalf("restored state = %+v, want %+v", drv.current(), original)
	}
	if _, err := os.Stat(mgr.JournalPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal should be removed after retry succeeded, err = %v", err)
	}
}

func TestProxyManager_RollsBackOnVerifyMismatch(t *testing.T) {
	dir := t.TempDir()
	original := ProxyState{Mode: ProxyModeNone}
	drv := &fakeProxyDriver{state: original, tamperAfter: true}

	mgr, err := NewProxyManager(dir, drv)
	if err != nil {
		t.Fatalf("NewProxyManager: %v", err)
	}
	target, _ := ManualProxyState("127.0.0.1:8080", "", nil)
	if err := mgr.Apply(target); !errors.Is(err, ErrProxyVerifyFailed) {
		t.Fatalf("Apply err = %v, want ErrProxyVerifyFailed", err)
	}
	if !drv.current().Equal(original) {
		t.Fatalf("OS state after verification rollback = %+v, want %+v", drv.current(), original)
	}
}
