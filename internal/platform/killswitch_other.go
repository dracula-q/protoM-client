//go:build (!linux || android) && !windows

package platform

func defaultKillSwitchBackend() killSwitchBackend {
	return nil
}

// DefaultRootKillSwitchStateDir returns "" on platforms without a canonical
// root-owned Kill Switch journal directory.
func DefaultRootKillSwitchStateDir() string {
	return ""
}
