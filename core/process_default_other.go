//go:build (!linux || android) && !windows

package core

import "net/netip"

func defaultProcessResolver() func(network string, src, dst netip.AddrPort) (string, bool) {
	return nil
}

func clearDesktopProcessCache() {}
