package profiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type cancelOnSetBackend struct {
	*fakePersistentBackend
	once   sync.Once
	cancel context.CancelFunc
}

func (b *cancelOnSetBackend) Set(ref string, secret []byte) error {
	b.once.Do(b.cancel)
	return b.fakePersistentBackend.Set(ref, secret)
}

func TestImportBundleContextCancellationRollsBackBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	backend := &cancelOnSetBackend{
		fakePersistentBackend: newFakePersistentBackend(),
		cancel:                cancel,
	}
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	raw := []byte(sampleLink("CancelNode", "198.51.100.70:443", 0x70).String())
	_, err = store.ImportBundleContext(ctx, raw, BundleImportOptions{Mode: ImportModeSingleProfile})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ImportBundleContext error = %v, want context.Canceled", err)
	}

	if got := store.List(); len(got) != 0 {
		t.Fatalf("canceled import committed %d profile(s): %+v", len(got), got)
	}
	if got := store.ListServers(); len(got) != 0 {
		t.Fatalf("canceled import committed %d server(s): %+v", len(got), got)
	}
	if n := backend.count(); n != 0 {
		t.Fatalf("canceled import leaked %d secret backend entries", n)
	}
	blobs, berr := os.ReadDir(filepath.Join(dir, "blobs"))
	if berr == nil {
		for _, entry := range blobs {
			t.Fatalf("canceled import leaked blob file %q", entry.Name())
		}
	} else if !errors.Is(berr, os.ErrNotExist) {
		t.Fatalf("read blobs dir: %v", berr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "profiles.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("profiles.json must not be written on canceled import (stat err=%v)", statErr)
	}
}
