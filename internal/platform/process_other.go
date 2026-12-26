//go:build (!linux || android) && !windows

package platform

import "net/netip"

func resolveSocketProcessOS(network string, src, dst netip.AddrPort) (ProcessInfo, bool) {
	return ProcessInfo{}, false
}

func listInstalledDesktopAppsOS() []DesktopAppInfo {
	return nil
}

func clearProcessCacheOS() {}
