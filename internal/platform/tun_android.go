//go:build android

package platform

import "fmt"

// AdoptTunFD takes single ownership of a detached Android VpnService TUN file
// descriptor (from ParcelFileDescriptor.detachFd()). If adoption fails, fd is
// closed before returning the error. On Close(), fd is closed exactly once via
// sync.Once (never leaked, never double-closed).
func AdoptTunFD(fd int, mtu int) (TunDevice, error) {
	return newFDTunDevice(fd, "android-tun", mtu, nil)
}

func openPlatformTun(TunConfig) (TunDevice, error) {
	return nil, fmt.Errorf("%w: Android TUN must be opened via VpnService.Builder.establish() and passed to AdoptTunFD", ErrUnsupported)
}

// RecoverPlatformTunBypassRoutes is a no-op on Android (VpnService manages routes).
func RecoverPlatformTunBypassRoutes() error {
	return nil
}
