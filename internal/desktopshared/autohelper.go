package desktopshared

import (
	"errors"
	"sync/atomic"
	"testing"
)

const AutoHelperCommand = "_tun-helper"

// DispatchPrivilegedOSArgs handles helper, install, and uninstall re-exec
// commands used by production GUI/CLI entrypoints. handled is false when args
// are a normal client invocation.
func DispatchPrivilegedOSArgs(args []string) (handled bool, err error) {
	if len(args) < 1 {
		return false, nil
	}
	switch args[0] {
	case AutoHelperCommand:
		return true, RunAutoHelper()
	case HelperInstallCommand, HelperUninstallCommand:
		return true, runHelperAdminCommand(args[0], args[1:])
	default:
		return false, nil
	}
}

// ErrElevationCancelled is returned by EnsureTunHelper when the user dismisses
// or cancels the OS privilege elevation prompt (Polkit on Linux, UAC on Windows).
var ErrElevationCancelled = errors.New("administrator privilege elevation cancelled")

var autoHelperRegistered atomic.Bool

// RegisterAutoHelper opts the running binary into self-re-exec as a detached
// `_tun-helper` child process. Call this ONLY from production entrypoints
// (`cmd/protom-desktop` and `cmd/protom-gui`) whose main() dispatches
// AutoHelperCommand. Under `go test`, self-re-exec is always refused even if
// registered, preventing recursive test fork bombs.
func RegisterAutoHelper() {
	autoHelperRegistered.Store(true)
}

func canAutoSpawnHelper() bool {
	return autoHelperRegistered.Load() && !testing.Testing()
}
