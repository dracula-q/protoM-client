package desktopshared

import (
	"errors"
	"sync/atomic"
	"testing"
)

const AutoHelperCommand = "_tun-helper"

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
