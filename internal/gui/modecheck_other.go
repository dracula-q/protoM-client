//go:build !linux && !windows

package gui

func checkPlatformTunAvailability(_, _ string) ModeAvailability {
	return ModeAvailability{
		Available: false,
		Reason:    "TUN unsupported here",
	}
}

func recoverPlatformResolvConf() error {
	return nil
}

func recoverPlatformTunBypassRoutes() error {
	return nil
}
