//go:build (linux && !android) || windows

package core

import (
	"net/netip"

	"github.com/dracula-q/protoM-client/internal/platform"
)

func defaultProcessResolver() func(network string, src, dst netip.AddrPort) (string, bool) {
	return func(network string, src, dst netip.AddrPort) (string, bool) {
		info, ok := platform.ResolveSocketProcess(network, src, dst)
		if !ok {
			return "", false
		}
		if info.Path != "" {
			return info.Path, true
		}
		if info.Name != "" {
			return info.Name, true
		}
		return "", false
	}
}

func clearDesktopProcessCache() {
	platform.ClearProcessCache()
}
