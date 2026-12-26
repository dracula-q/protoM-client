//go:build linux && !android

package platform

import (
	"context"

	"github.com/godbus/dbus/v5"
)

const (
	login1ObjectPath = dbus.ObjectPath("/org/freedesktop/login1")
	login1Interface  = "org.freedesktop.login1.Manager"
	login1SignalName = "org.freedesktop.login1.Manager.PrepareForSleep"
)

func watchPlatformSleepResume(ctx context.Context, onWake func()) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		// System D-Bus unavailable (container, non-systemd host, sandbox):
		// fall back gracefully to the portable clock-jump detector.
		return
	}
	defer conn.Close()

	if err := conn.AddMatchSignal(
		dbus.WithMatchObjectPath(login1ObjectPath),
		dbus.WithMatchInterface(login1Interface),
		dbus.WithMatchMember("PrepareForSleep"),
	); err != nil {
		return
	}

	sigCh := make(chan *dbus.Signal, 8)
	conn.Signal(sigCh)
	defer conn.RemoveSignal(sigCh)

	for {
		select {
		case <-ctx.Done():
			return
		case sig, ok := <-sigCh:
			if !ok {
				return
			}
			if isLogin1WakeSignal(sig) {
				onWake()
			}
		}
	}
}

// isLogin1WakeSignal returns true when sig is org.freedesktop.login1.Manager.PrepareForSleep(false),
// which systemd-logind emits upon resuming from suspend/hibernate.
func isLogin1WakeSignal(sig *dbus.Signal) bool {
	if sig == nil || sig.Name != login1SignalName || len(sig.Body) == 0 {
		return false
	}
	enteringSleep, ok := sig.Body[0].(bool)
	return ok && !enteringSleep
}
