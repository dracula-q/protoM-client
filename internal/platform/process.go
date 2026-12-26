package platform

import (
	"net/netip"
	"sort"
	"strings"
)

// ProcessInfo describes the OS process owning a local network socket.
type ProcessInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
	User string `json:"user,omitempty"`
}

// DesktopAppInfo describes a running or installed desktop application that can
// be selected in per-app split tunneling rules.
type DesktopAppInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Executable string `json:"executable"`
	Path       string `json:"path,omitempty"`
	Running    bool   `json:"running"`
}

// ResolveSocketProcess looks up the local OS process owning a TCP or UDP socket
// identified by (network, src, dst), where src is the local client socket
// address and dst is the remote peer (or local proxy listener) address.
func ResolveSocketProcess(network string, src, dst netip.AddrPort) (ProcessInfo, bool) {
	if !src.IsValid() || src.Port() == 0 {
		return ProcessInfo{}, false
	}
	netNorm := normalizeSocketNetwork(network)
	if netNorm == "" {
		return ProcessInfo{}, false
	}
	src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
	if dst.IsValid() {
		dst = netip.AddrPortFrom(dst.Addr().Unmap(), dst.Port())
	}
	return resolveSocketProcessOS(netNorm, src, dst)
}

// ListInstalledDesktopApps returns deduplicated running and installed desktop
// applications sorted with running apps first, then alphabetically by name.
func ListInstalledDesktopApps() []DesktopAppInfo {
	apps := listInstalledDesktopAppsOS()
	sortDesktopApps(apps)
	return apps
}

// ClearProcessCache flushes cached socket-to-PID / PID-to-path attribution entries
// (e.g. on network change or sleep/wake) so stale socket/PID mappings are never reused (R4).
func ClearProcessCache() {
	clearProcessCacheOS()
}

func normalizeSocketNetwork(network string) string {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "tcp", "tcp4", "tcp6":
		return "tcp"
	case "udp", "udp4", "udp6":
		return "udp"
	default:
		return ""
	}
}

func sortDesktopApps(apps []DesktopAppInfo) {
	sort.Slice(apps, func(i, j int) bool {
		if apps[i].Running != apps[j].Running {
			return apps[i].Running
		}
		ni := strings.ToLower(apps[i].Name)
		nj := strings.ToLower(apps[j].Name)
		if ni != nj {
			return ni < nj
		}
		return strings.ToLower(apps[i].Executable) < strings.ToLower(apps[j].Executable)
	})
}
