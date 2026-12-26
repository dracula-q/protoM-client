//go:build linux && !android

package main

import "github.com/dracula-q/protoM-client/internal/platform"

func recoverPlatformResolvConf() error {
	return platform.RecoverLinuxResolvConf()
}

func recoverPlatformTunBypassRoutes() error {
	return platform.RecoverPlatformTunBypassRoutes()
}
