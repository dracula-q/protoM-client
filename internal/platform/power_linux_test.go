//go:build linux && !android

package platform

import (
	"context"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestIsLogin1WakeSignal(t *testing.T) {
	if !isLogin1WakeSignal(&dbus.Signal{
		Name: login1SignalName,
		Body: []any{false},
	}) {
		t.Fatal("PrepareForSleep(false) must be treated as wake signal")
	}
	if isLogin1WakeSignal(&dbus.Signal{
		Name: login1SignalName,
		Body: []any{true},
	}) {
		t.Fatal("PrepareForSleep(true) means entering sleep, not waking")
	}
	if isLogin1WakeSignal(&dbus.Signal{
		Name: "org.freedesktop.login1.Manager.SessionNew",
		Body: []any{false},
	}) {
		t.Fatal("unrelated signal must be ignored")
	}
	if isLogin1WakeSignal(nil) {
		t.Fatal("nil signal must return false")
	}
}

func TestWatchSleepResume_PublicCancelCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		WatchSleepResume(ctx, func() {})
	}()
	time.Sleep(25 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("WatchSleepResume did not exit cleanly after cancel")
	}
}
