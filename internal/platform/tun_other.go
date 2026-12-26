//go:build !linux && !windows

package platform

func openPlatformTun(TunConfig) (TunDevice, error) {
	return nil, ErrUnsupported
}

// RecoverPlatformTunBypassRoutes is a no-op on platforms without OS-managed
// desktop TUN bypass journals.
func RecoverPlatformTunBypassRoutes() error {
	return nil
}
