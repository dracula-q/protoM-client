package profiles

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type failingSetBackend struct {
	*fakePersistentBackend
	failOnSet int32
	setCalls  atomic.Int32
}

func (f *failingSetBackend) Set(ref string, secret []byte) error {
	if f.setCalls.Add(1) == f.failOnSet {
		return errors.New("simulated keystore write error")
	}
	return f.fakePersistentBackend.Set(ref, secret)
}

func TestConcurrentPreOpenedStoresImportAndReaderRefresh(t *testing.T) {
	opts := StoreOptions{Dir: t.TempDir(), Backend: newFakePersistentBackend()}
	open := func() *Store {
		t.Helper()
		st, err := OpenStore(opts)
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		return st
	}

	// Matches TestReviewStores: two pre-opened Store instances each import a profile.
	a, b := open(), open()
	rawA := []byte(sampleLink("node-a", "127.0.0.1:4433", 1).String())
	rawB := []byte(sampleLink("node-b", "127.0.0.1:4434", 2).String())

	metaA, err := a.ImportAndSave(rawA, ImportOptions{Name: "Profile A"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("a.ImportAndSave: %v", err)
	}
	metaB, err := b.ImportAndSave(rawB, ImportOptions{Name: "Profile B"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("b.ImportAndSave: %v", err)
	}

	// Reopening sees both profiles.
	reopened := open()
	if got := len(reopened.List()); got != 2 {
		t.Fatalf("reopened.List() = %d, want 2", got)
	}
	if rev := reopened.Revision(); rev != 2 {
		t.Fatalf("reopened.Revision() = %d, want 2", rev)
	}

	// Pre-opened reader stores automatically refresh their cache.
	if got := len(a.List()); got != 2 {
		t.Fatalf("pre-opened a.List() = %d, want 2", got)
	}
	if got := len(b.List()); got != 2 {
		t.Fatalf("pre-opened b.List() = %d, want 2", got)
	}
	if _, err := a.GetMeta(metaB.ID); err != nil {
		t.Fatalf("a.GetMeta(metaB) failed: %v", err)
	}
	loadedB, err := a.Load(metaB.ID)
	if err != nil {
		t.Fatalf("a.Load(metaB) failed: %v", err)
	}
	if loadedB.Servers[0].Name != "node-b" {
		t.Fatalf("a.Load(metaB) server = %q, want node-b", loadedB.Servers[0].Name)
	}
	loadedA, err := b.Load(metaA.ID)
	if err != nil {
		t.Fatalf("b.Load(metaA) failed: %v", err)
	}
	if loadedA.Servers[0].Name != "node-a" {
		t.Fatalf("b.Load(metaA) server = %q, want node-a", loadedA.Servers[0].Name)
	}
}

func TestParallelMultiStoreImportReadUnderRace(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	const workers = 8

	stores := make([]*Store, workers)
	for i := range stores {
		st, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
		if err != nil {
			t.Fatalf("OpenStore[%d]: %v", i, err)
		}
		stores[i] = st
	}

	ids := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			raw := []byte(sampleLink(fmt.Sprintf("srv-%d", idx), fmt.Sprintf("127.0.0.1:%d", 4400+idx), byte(idx+10)).String())
			meta, err := stores[idx].ImportAndSave(raw, ImportOptions{Name: fmt.Sprintf("P%d", idx)}, ModeDefaults{})
			if err != nil {
				errs[idx] = err
				return
			}
			ids[idx] = meta.ID
			_ = stores[idx].List()
			if _, err := stores[idx].Load(meta.ID); err != nil {
				errs[idx] = err
			}
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d failed: %v", i, err)
		}
	}

	check, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := len(check.List()); got != workers {
		t.Fatalf("total profiles = %d, want %d", got, workers)
	}
	if rev := check.Revision(); rev != workers {
		t.Fatalf("revision = %d, want %d", rev, workers)
	}
	for i, id := range ids {
		loaded, err := stores[0].Load(id)
		if err != nil {
			t.Fatalf("stores[0].Load(%s): %v", id, err)
		}
		wantSrv := fmt.Sprintf("srv-%d", i)
		if loaded.Servers[0].Name != wantSrv {
			t.Fatalf("profile %d server = %q, want %q", i, loaded.Servers[0].Name, wantSrv)
		}
	}
}

func TestConcurrentUpdateDeleteVersionProtection(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()

	a, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("open a: %v", err)
	}
	p1, err := a.ImportAndSave([]byte(sampleLink("p1-v1", "127.0.0.1:4431", 1).String()), ImportOptions{Name: "One"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("import p1: %v", err)
	}
	p2, err := a.ImportAndSave([]byte(sampleLink("p2-v1", "127.0.0.1:4432", 2).String()), ImportOptions{Name: "Two"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("import p2: %v", err)
	}

	// Open b while both p1 and p2 are at SecretVer == 1.
	b, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("open b: %v", err)
	}

	// Non-conflicting updates on different profiles: a updates p1, b updates p2.
	p1v2, err := a.Update(p1.ID, []byte(sampleLink("p1-v2", "127.0.0.1:4431", 3).String()), ImportOptions{}, nil)
	if err != nil {
		t.Fatalf("a.Update(p1): %v", err)
	}
	if p1v2.SecretVer != 2 {
		t.Fatalf("p1v2.SecretVer = %d, want 2", p1v2.SecretVer)
	}
	p2v2, err := b.Update(p2.ID, []byte(sampleLink("p2-v2", "127.0.0.1:4432", 4).String()), ImportOptions{}, nil)
	if err != nil {
		t.Fatalf("non-conflicting b.Update(p2) failed: %v", err)
	}
	if p2v2.SecretVer != 2 {
		t.Fatalf("p2v2.SecretVer = %d, want 2", p2v2.SecretVer)
	}

	// Both updates must be preserved on disk.
	l1, err := b.Load(p1.ID)
	if err != nil || l1.Servers[0].Name != "p1-v2" {
		t.Fatalf("p1 after non-conflicting b.Update(p2): err=%v loaded=%+v", err, l1)
	}
	l2, err := a.Load(p2.ID)
	if err != nil || l2.Servers[0].Name != "p2-v2" {
		t.Fatalf("p2 after non-conflicting b.Update(p2): err=%v loaded=%+v", err, l2)
	}

	// Now both a and b know p1 is at v2. Advance p1 to v3 via a.
	if _, err := a.Update(p1.ID, []byte(sampleLink("p1-v3", "127.0.0.1:4431", 5).String()), ImportOptions{}, nil); err != nil {
		t.Fatalf("a.Update(p1 -> v3): %v", err)
	}

	// Stale b.Update(p1) must return ErrProfileConflict without clobbering v3.
	_, err = b.Update(p1.ID, []byte(sampleLink("p1-stale", "127.0.0.1:4431", 6).String()), ImportOptions{}, nil)
	if !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("stale b.Update(p1) err = %v, want ErrProfileConflict", err)
	}
	l1After, err := a.Load(p1.ID)
	if err != nil || l1After.Servers[0].Name != "p1-v3" {
		t.Fatalf("p1 clobbered by stale update: err=%v loaded=%+v", err, l1After)
	}

	// Conflict refreshed b's cache to v3, so retrying b.Update(p1) now succeeds -> v4.
	p1v4, err := b.Update(p1.ID, []byte(sampleLink("p1-v4", "127.0.0.1:4431", 7).String()), ImportOptions{}, nil)
	if err != nil {
		t.Fatalf("retry b.Update(p1) after conflict refresh failed: %v", err)
	}
	if p1v4.SecretVer != 4 {
		t.Fatalf("p1v4.SecretVer = %d, want 4", p1v4.SecretVer)
	}

	// Stale a.Delete(p1) (a still saw v3 while disk has v4) must return ErrProfileConflict.
	if err := a.Delete(p1.ID); !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("stale a.Delete(p1) err = %v, want ErrProfileConflict", err)
	}
	// Profile still exists at v4.
	if _, err := b.GetMeta(p1.ID); err != nil {
		t.Fatalf("p1 deleted despite stale conflict: %v", err)
	}
	// Retrying a.Delete(p1) now succeeds because conflict refreshed a's cache.
	if err := a.Delete(p1.ID); err != nil {
		t.Fatalf("retry a.Delete(p1) failed: %v", err)
	}
	// Subsequent stale delete/update on already-deleted profile returns ErrProfileNotFound.
	if err := b.Delete(p1.ID); !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("b.Delete(already deleted) = %v, want ErrProfileNotFound", err)
	}
	if _, err := b.Update(p1.ID, []byte(sampleLink("p1-ghost", "127.0.0.1:4431", 8).String()), ImportOptions{}, nil); !errors.Is(err, ErrProfileNotFound) {
		t.Fatalf("b.Update(already deleted) = %v, want ErrProfileNotFound", err)
	}
}

func TestCrossProcessFileLockBlocksStore(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	// Acquire OS-level exclusive lock directly on .profiles.lock, simulating another process.
	lockPath := filepath.Join(dir, storeLockFileName)
	extLock, err := acquireStoreFileLock(lockPath, true)
	if err != nil {
		t.Fatalf("acquireStoreFileLock: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		raw := []byte(sampleLink("blocked-srv", "127.0.0.1:4435", 9).String())
		_, err := store.ImportAndSave(raw, ImportOptions{Name: "Blocked"}, ModeDefaults{})
		done <- err
	}()

	select {
	case err := <-done:
		_ = extLock.Close()
		t.Fatalf("ImportAndSave completed while external file lock was held (err=%v)", err)
	case <-time.After(80 * time.Millisecond):
		// Expected: blocked waiting for OS file lock.
	}

	if err := extLock.Close(); err != nil {
		t.Fatalf("extLock.Close: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ImportAndSave after lock release failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("ImportAndSave did not resume after external file lock release")
	}

	if got := len(store.List()); got != 1 {
		t.Fatalf("store.List() = %d, want 1", got)
	}
}

func TestMigrateFromPreservesIDsMetadataAndMergesExisting(t *testing.T) {
	src, err := OpenStore(StoreOptions{
		Dir:        t.TempDir(),
		MemoryOnly: true,
	})
	if err != nil {
		t.Fatalf("open src: %v", err)
	}

	l1 := sampleLink("mem-eu", "198.51.100.1:443", 0x11)
	l2 := sampleLink("mem-us", "203.0.113.2:8443", 0x22)
	json1 := `{"socks5":"127.0.0.1:1080","socks5_auth":{"username":"u","password":"secret-migrate-pass"},"links":["` + l1.String() + `"]}`

	m1, err := src.ImportAndSave([]byte(json1), ImportOptions{Name: "Work"}, ModeDefaults{
		DefaultMode:         "system-proxy",
		AllowExternalListen: false,
	})
	if err != nil {
		t.Fatalf("src import 1: %v", err)
	}
	m2, err := src.ImportAndSave([]byte(l2.String()), ImportOptions{
		Name:             "Mobile TUN",
		AllowEmptySOCKS5: true,
	}, ModeDefaults{
		DefaultMode:      "tun",
		AllowEmptySOCKS5: true,
	})
	if err != nil {
		t.Fatalf("src import 2: %v", err)
	}

	dstDir := t.TempDir()
	dstBackend := newFakePersistentBackend()
	dst, err := OpenStore(StoreOptions{Dir: dstDir, Backend: dstBackend})
	if err != nil {
		t.Fatalf("open dst: %v", err)
	}

	// Pre-populate dst with an existing persistent profile that must survive migration.
	l0 := sampleLink("disk-existing", "198.51.100.99:443", 0x33)
	m0, err := dst.ImportAndSave([]byte(l0.String()), ImportOptions{Name: "Existing"}, ModeDefaults{DefaultMode: "local"})
	if err != nil {
		t.Fatalf("dst import existing: %v", err)
	}

	if err := dst.MigrateFrom(src); err != nil {
		t.Fatalf("MigrateFrom: %v", err)
	}

	// Reopen destination from disk to prove durability.
	reopened, err := OpenStore(StoreOptions{Dir: dstDir, Backend: dstBackend})
	if err != nil {
		t.Fatalf("reopen dst: %v", err)
	}
	list := reopened.List()
	if len(list) != 3 {
		t.Fatalf("reopened.List() = %d, want 3", len(list))
	}

	got1, err := reopened.GetMeta(m1.ID)
	if err != nil {
		t.Fatalf("GetMeta(m1.ID): %v", err)
	}
	if got1.Name != m1.Name || !got1.CreatedAt.Equal(m1.CreatedAt) || !got1.UpdatedAt.Equal(m1.UpdatedAt) ||
		got1.ModeDefaults != m1.ModeDefaults || !got1.HasAuth {
		t.Fatalf("m1 metadata mismatch: got=%+v want=%+v", got1, m1)
	}
	loaded1, err := reopened.Load(m1.ID)
	if err != nil {
		t.Fatalf("Load(m1.ID): %v", err)
	}
	if loaded1.Config.SOCKS5Auth == nil || loaded1.Config.SOCKS5Auth.Password != "secret-migrate-pass" {
		t.Fatalf("m1 auth config not preserved after migration")
	}

	got2, err := reopened.GetMeta(m2.ID)
	if err != nil {
		t.Fatalf("GetMeta(m2.ID): %v", err)
	}
	if got2.Name != m2.Name || got2.ModeDefaults != m2.ModeDefaults || !got2.CreatedAt.Equal(m2.CreatedAt) {
		t.Fatalf("m2 metadata mismatch: got=%+v want=%+v", got2, m2)
	}
	if _, err := reopened.Load(m2.ID); err != nil {
		t.Fatalf("Load(m2.ID): %v", err)
	}
	if _, err := reopened.Load(m0.ID); err != nil {
		t.Fatalf("Load(existing m0.ID): %v", err)
	}

	// Source store must remain untouched and readable.
	if len(src.List()) != 2 {
		t.Fatalf("src.List() = %d, want 2", len(src.List()))
	}
	if _, err := src.Load(m1.ID); err != nil {
		t.Fatalf("src.Load(m1.ID) after migrate: %v", err)
	}

	// Re-migrating the same src updates existing IDs in place without duplicating entries or leaking keys.
	if err := reopened.MigrateFrom(src); err != nil {
		t.Fatalf("second MigrateFrom: %v", err)
	}
	if len(reopened.List()) != 3 {
		t.Fatalf("after re-migrate, list len = %d, want 3", len(reopened.List()))
	}
	if dstBackend.count() != 3 {
		t.Fatalf("after re-migrate, backend secret count = %d, want 3", dstBackend.count())
	}
}

func TestMigrateFromRollbackLeavesDestCleanAndSourceIntact(t *testing.T) {
	src, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	m1, err := src.ImportAndSave([]byte(sampleLink("s1", "127.0.0.1:4431", 1).String()), ImportOptions{Name: "S1"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("src import 1: %v", err)
	}
	m2, err := src.ImportAndSave([]byte(sampleLink("s2", "127.0.0.1:4432", 2).String()), ImportOptions{Name: "S2"}, ModeDefaults{})
	if err != nil {
		t.Fatalf("src import 2: %v", err)
	}

	t.Run("backendSetFailure", func(t *testing.T) {
		dstDir := t.TempDir()
		fb := &failingSetBackend{
			fakePersistentBackend: newFakePersistentBackend(),
			failOnSet:             2, // 1st profile succeeds, 2nd fails
		}
		dst, err := OpenStore(StoreOptions{Dir: dstDir, Backend: fb})
		if err != nil {
			t.Fatalf("open dst: %v", err)
		}

		if err := dst.MigrateFrom(src); err == nil {
			t.Fatalf("expected MigrateFrom to fail on 2nd secret write")
		}
		if len(dst.List()) != 0 {
			t.Fatalf("dst.List() = %d, want 0 after rollback", len(dst.List()))
		}
		if fb.count() != 0 {
			t.Fatalf("leaked secrets in dst backend: %d", fb.count())
		}
		blobs, err := os.ReadDir(filepath.Join(dstDir, "blobs"))
		if err != nil {
			t.Fatalf("ReadDir blobs: %v", err)
		}
		if len(blobs) != 0 {
			t.Fatalf("leaked blobs after rollback: %d", len(blobs))
		}
		// Source store remains untouched and openable.
		if _, err := src.Load(m1.ID); err != nil {
			t.Fatalf("src.Load(m1) failed after failed migrate: %v", err)
		}
		if _, err := src.Load(m2.ID); err != nil {
			t.Fatalf("src.Load(m2) failed after failed migrate: %v", err)
		}
	})

	t.Run("indexCommitFailure", func(t *testing.T) {
		dstDir := t.TempDir()
		dstBackend := newFakePersistentBackend()
		failCommit := false
		dst, err := OpenStore(StoreOptions{
			Dir:     dstDir,
			Backend: dstBackend,
			beforeIndexWrite: func(string, []byte) error {
				if failCommit {
					return errors.New("simulated index commit error")
				}
				return nil
			},
		})
		if err != nil {
			t.Fatalf("open dst: %v", err)
		}
		existing, err := dst.ImportAndSave([]byte(sampleLink("keep", "127.0.0.1:4439", 9).String()), ImportOptions{Name: "Keep"}, ModeDefaults{})
		if err != nil {
			t.Fatalf("dst import existing: %v", err)
		}

		failCommit = true
		if err := dst.MigrateFrom(src); err == nil {
			t.Fatalf("expected MigrateFrom to fail on commit error")
		}
		failCommit = false

		// Existing profile preserved, zero leaked secrets or blobs from migrated profiles.
		if len(dst.List()) != 1 {
			t.Fatalf("dst.List() = %d, want 1", len(dst.List()))
		}
		if dstBackend.count() != 1 || !dstBackend.has(existing.SecretRef) {
			t.Fatalf("dst backend state corrupted: count=%d hasExisting=%v", dstBackend.count(), dstBackend.has(existing.SecretRef))
		}
		blobs, err := os.ReadDir(filepath.Join(dstDir, "blobs"))
		if err != nil {
			t.Fatalf("ReadDir blobs: %v", err)
		}
		if len(blobs) != 1 || blobs[0].Name() != existing.BlobFile {
			t.Fatalf("unexpected blobs after rollback: %+v", blobs)
		}
		if _, err := dst.Load(existing.ID); err != nil {
			t.Fatalf("existing profile unreadable after rollback: %v", err)
		}
		if _, err := src.Load(m1.ID); err != nil {
			t.Fatalf("src.Load(m1) failed: %v", err)
		}
	})
}

func TestOpenStoreMemoryOnlyNeverWritesDisk(t *testing.T) {
	t.Run("MemoryOnlyOverridesPersistentBackend", func(t *testing.T) {
		dir := t.TempDir()
		st, err := OpenStore(StoreOptions{
			Dir:        dir,
			Backend:    newFakePersistentBackend(),
			MemoryOnly: true,
		})
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		if !st.InMemoryOnly() || st.IndexPath() != "" || st.BackendName() != "memory" {
			t.Fatalf("unexpected memory-only store state: inMem=%v index=%q backend=%q", st.InMemoryOnly(), st.IndexPath(), st.BackendName())
		}
		meta, err := st.ImportAndSave([]byte(sampleLink("mem", "127.0.0.1:4433", 1).String()), ImportOptions{Name: "Mem"}, ModeDefaults{})
		if err != nil {
			t.Fatalf("ImportAndSave: %v", err)
		}
		if _, err := st.Load(meta.ID); err != nil {
			t.Fatalf("Load: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 files on disk in MemoryOnly mode, got %d", len(entries))
		}
	})

	t.Run("MemoryBackendWithAllowInMemoryOnly", func(t *testing.T) {
		dir := t.TempDir()
		st, err := OpenStore(StoreOptions{
			Dir:               dir,
			Backend:           NewMemorySecretBackend(),
			AllowInMemoryOnly: true,
		})
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		if !st.InMemoryOnly() || st.IndexPath() != "" {
			t.Fatalf("expected InMemoryOnly() == true and empty IndexPath()")
		}
		if _, err := st.ImportAndSave([]byte(sampleLink("mem2", "127.0.0.1:4433", 2).String()), ImportOptions{Name: "Mem2"}, ModeDefaults{}); err != nil {
			t.Fatalf("ImportAndSave: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 files on disk with NewMemorySecretBackend, got %d", len(entries))
		}
	})
}

func TestStoreFileLock_RefusesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("O_NOFOLLOW symlink lock test is Unix-specific")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	lockLink := filepath.Join(dir, "profiles.lock")
	if err := os.Symlink(target, lockLink); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	l, err := acquireStoreFileLock(lockLink, true)
	if err == nil {
		_ = l.Close()
		t.Fatal("acquireStoreFileLock followed symlink; expected O_NOFOLLOW rejection")
	}
}
