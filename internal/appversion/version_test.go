package appversion

import (
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/internal/updater"
)

func TestCurrentFallsBackToDevForBlankValue(t *testing.T) {
	orig := Version
	t.Cleanup(func() { Version = orig })

	Version = ""
	if got := Current(); got != "dev" {
		t.Fatalf("Current() = %q, want dev", got)
	}
	Version = " 1.0.7 "
	if got := Current(); got != "1.0.7" {
		t.Fatalf("Current() = %q, want 1.0.7", got)
	}
}

func TestDefaultVersionIsNeverOfferedAsNewerThanRelease(t *testing.T) {
	orig := Version
	t.Cleanup(func() { Version = orig })

	Version = "dev"
	if strings.TrimSpace(Version) == "" {
		t.Fatal("default version is empty")
	}
	if got := updater.CompareVersions(Current(), "v1.0.1"); got >= 0 {
		t.Fatalf("CompareVersions(dev, v1.0.1) = %d, want < 0", got)
	}
	// An injected release version must compare equal to its GitHub tag so the
	// updater does not re-offer the already installed release.
	Version = "1.0.42"
	if got := updater.CompareVersions(Current(), "v1.0.42"); got != 0 {
		t.Fatalf("CompareVersions(1.0.42, v1.0.42) = %d, want 0", got)
	}
	if got := updater.CompareVersions(Current(), "v1.0.43"); got >= 0 {
		t.Fatalf("CompareVersions(1.0.42, v1.0.43) = %d, want < 0", got)
	}
}
