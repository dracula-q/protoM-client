//go:build (!linux || android) && !windows

package platform

func setPlatformAutostart(AutostartOptions, bool) error {
	return ErrUnsupported
}

func isPlatformAutostartEnabled(string) (bool, error) {
	return false, ErrUnsupported
}
