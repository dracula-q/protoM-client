package gui

import (
	"context"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/settings"
)

type disconnectedBackend struct {
	Backend
	stopped chan struct{}
}

func (*disconnectedBackend) Snapshot() core.Snapshot             { return core.Snapshot{State: core.StateRunning} }
func (b *disconnectedBackend) StopSession(context.Context) error { close(b.stopped); return nil }

func TestDisconnectWithoutProfiles(t *testing.T) {
	b := &disconnectedBackend{stopped: make(chan struct{})}
	u := UI{backend: b}
	u.triggerConnectAction(time.Now())
	select {
	case <-b.stopped:
	case <-time.After(time.Second):
		t.Fatal("empty list prevented disconnect")
	}
}

type missingProfileBackend struct{ Backend }

func (*missingProfileBackend) GetSettings() settings.Settings {
	return settings.Settings{AutoConnect: true, SelectedProfileID: "removed"}
}
func TestAutoConnectSkipsFallbackProfile(t *testing.T) {
	u := UI{backend: &missingProfileBackend{}, activeProfileID: "other", profiles: []ProfileSummary{{ID: "other"}}}
	if u.AutoConnectOnLaunch() {
		t.Fatal("auto-connected to fallback profile")
	}
}
