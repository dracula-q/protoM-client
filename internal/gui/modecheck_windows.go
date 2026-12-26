//go:build windows

package gui

import (
	"errors"

	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/platform"
)

func checkPlatformTunAvailability(wintunDir, helperIPC string) ModeAvailability {
	dllPath, err := platform.ResolveWintunDLLPath(wintunDir)
	if err != nil {
		if errors.Is(err, platform.ErrWintunMissing) {
			return ModeAvailability{Available: false, Reason: "Wintun not found"}
		}
		return ModeAvailability{Available: false, Reason: "Wintun validation failed"}
	}
	if _, err := platform.ValidateWintunDLL(dllPath, ""); err != nil {
		if errors.Is(err, platform.ErrWintunMissing) {
			return ModeAvailability{Available: false, Reason: "Wintun not found"}
		}
		return ModeAvailability{Available: false, Reason: "Wintun validation failed"}
	}
	if err := platform.CheckWindowsTunPrivileges(); err != nil {
		if isHelperAvailable(helperIPC) || desktopshared.CanAutoElevateTunHelper() {
			return ModeAvailability{Available: true}
		}
		return ModeAvailability{Available: false, Reason: "helper not installed"}
	}
	return ModeAvailability{Available: true}
}

func recoverPlatformResolvConf() error {
	return nil
}

func recoverPlatformTunBypassRoutes() error {
	return platform.RecoverPlatformTunBypassRoutes()
}
