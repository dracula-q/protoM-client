//go:build (!linux || android) && !windows

package platform

func newPlatformTray(TrayConfig) (platformTrayBackend, error) {
	return nil, ErrUnsupported
}
