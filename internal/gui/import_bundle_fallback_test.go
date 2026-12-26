package gui

import (
	"context"
	"os"
	"testing"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestImportBundleMemoryFallbackRebindsSchedulerAndStore(t *testing.T) {
	raw, err := os.ReadFile("../../configs/client.example.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sb := newSwitchableSecretBackend(false)
	b, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          sb,
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	b.mu.Lock()
	oldSched := b.scheduler
	b.mu.Unlock()
	if oldSched == nil {
		t.Fatal("expected persistent backend to start a subscription scheduler")
	}

	// Simulate the OS secret store becoming unavailable before bundle import.
	sb.mu.Lock()
	sb.unavailable = true
	sb.mu.Unlock()

	res, err := b.ImportBundleContext(context.Background(), raw, profiles.BundleImportOptions{
		Mode: profiles.ImportModeJSONProfile,
	}, true)
	if err != nil {
		t.Fatalf("ImportBundleContext with forced memory fallback: %v", err)
	}
	if res.PrimaryProfileID == "" {
		t.Fatalf("expected imported profile, got %+v", res)
	}

	b.mu.Lock()
	newSched := b.scheduler
	newStore := b.store
	b.mu.Unlock()
	if newStore == nil || !newStore.InMemoryOnly() {
		t.Fatalf("expected active store to switch to memory-only fallback")
	}
	if newSched == nil || newSched == oldSched {
		t.Fatalf("subscription scheduler was not rebound to the fallback store (old=%p new=%p)", oldSched, newSched)
	}

	list := b.ListProfiles()
	if len(list) != 1 || list[0].ID != res.PrimaryProfileID {
		t.Fatalf("profiles after fallback = %+v, want [%s]", list, res.PrimaryProfileID)
	}

	// Old scheduler close runs asynchronously; a second Close waits for completion.
	_ = oldSched.Close()
}
