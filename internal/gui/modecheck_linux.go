//go:build linux && !android

package gui

import (
	"errors"
	"os"
	"strings"

	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/platform"
)

func checkPlatformTunAvailability(_, helperIPC string) ModeAvailability {
	if _, err := os.Stat("/dev/net/tun"); err != nil {
		return ModeAvailability{
			Available: false,
			Reason:    "/dev/net/tun missing",
		}
	}
	err := platform.CheckLinuxTunPrivileges()
	if err == nil {
		return ModeAvailability{Available: true}
	}
	if errors.Is(err, platform.ErrTunPermission) {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "/dev/net/tun") {
			return ModeAvailability{Available: false, Reason: "/dev/net/tun missing"}
		}
		if isHelperAvailable(helperIPC) || desktopshared.CanAutoElevateTunHelper() {
			return ModeAvailability{Available: true}
		}
		return ModeAvailability{Available: false, Reason: "helper not installed"}
	}
	return ModeAvailability{Available: false, Reason: "TUN unavailable on this host"}
}

func recoverPlatformResolvConf() error {
	return platform.RecoverLinuxResolvConf()
}

func recoverPlatformTunBypassRoutes() error {
	return platform.RecoverPlatformTunBypassRoutes()
}
