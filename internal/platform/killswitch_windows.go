//go:build windows

package platform

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

const windowsKillSwitchMetric = "50"

// DefaultRootKillSwitchStateDir returns the elevated system-wide Kill Switch
// journal directory on Windows when running as Administrator, or "" otherwise.
func DefaultRootKillSwitchStateDir() string {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return ""
	}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, "protoM")
	}
	return os.TempDir()
}

type windowsKillSwitchOps struct {
	runOutput func(name string, args ...string) (string, error)
}

func defaultKillSwitchBackend() killSwitchBackend {
	return &windowsKillSwitchBackend{
		ops: windowsKillSwitchOps{
			runOutput: runWinNetCmdOutput,
		},
	}
}

type windowsKillSwitchBackend struct {
	ops windowsKillSwitchOps
}

func (b *windowsKillSwitchBackend) run(name string, args ...string) error {
	_, err := b.ops.runOutput(name, args...)
	return err
}

func (b *windowsKillSwitchBackend) queryDefaultGatewayV4() (string, error) {
	out, err := b.ops.runOutput("route", "print", "-4", "0.0.0.0")
	if err != nil {
		return "", err
	}
	return parseWindowsDefaultGatewayV4(out)
}

func (b *windowsKillSwitchBackend) queryDefaultRouteV6() (windowsDefaultRouteV6, bool) {
	out, err := b.ops.runOutput("netsh", "interface", "ipv6", "show", "route")
	if err != nil {
		return windowsDefaultRouteV6{}, false
	}
	return parseWindowsDefaultRouteV6(out)
}

func windowsKillSwitchAddCmd(r KillSwitchRoute) (string, []string) {
	if r.Family == "ipv4" {
		p := netip.MustParsePrefix(r.Prefix)
		mask := ipv4PrefixMaskString(p.Bits())
		metric := r.Metric
		if metric == "" {
			metric = "1"
		}
		return "route", []string{"add", p.Addr().String(), "mask", mask, r.Gateway, "metric", metric}
	}
	args := []string{"interface", "ipv6", "add", "route", r.Prefix, "interface=" + r.Dev}
	if r.Gateway != "" {
		args = append(args, "nexthop="+r.Gateway)
	}
	metric := r.Metric
	if metric == "" {
		metric = "1"
	}
	args = append(args, "metric="+metric, "store=active")
	return "netsh", args
}

func windowsKillSwitchDelCmd(r KillSwitchRoute) (string, []string) {
	if r.Family == "ipv4" {
		p := netip.MustParsePrefix(r.Prefix)
		mask := ipv4PrefixMaskString(p.Bits())
		return "route", []string{"delete", p.Addr().String(), "mask", mask, r.Gateway}
	}
	args := []string{"interface", "ipv6", "delete", "route", r.Prefix, "interface=" + r.Dev}
	if r.Gateway != "" {
		args = append(args, "nexthop="+r.Gateway)
	}
	return "netsh", args
}

func isWindowsRouteMissingErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "element not found")
}

func isWindowsRouteExistsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "object already exists")
}

func (b *windowsKillSwitchBackend) engage(bypassIPs []netip.Addr) ([]KillSwitchRoute, error) {
	var installed []KillSwitchRoute
	rollback := func(err error) ([]KillSwitchRoute, error) {
		_, _ = removeRoutesBestEffort(b, installed)
		return nil, err
	}

	gwV4, gwErr := b.queryDefaultGatewayV4()
	defV6, hasV6 := b.queryDefaultRouteV6()

	// 1. Install bypass host routes first so protoM server remains reachable.
	seen := make(map[netip.Addr]bool, len(bypassIPs))
	for _, raw := range bypassIPs {
		ip := raw.Unmap()
		if !ip.IsValid() || ip.IsLoopback() || seen[ip] {
			continue
		}
		seen[ip] = true

		var r KillSwitchRoute
		switch {
		case ip.Is4() && gwErr == nil:
			r = KillSwitchRoute{
				Family:  "ipv4",
				Kind:    "bypass",
				Prefix:  ip.String() + "/32",
				Gateway: gwV4,
				Metric:  "1",
			}
		case ip.Is6() && hasV6:
			r = KillSwitchRoute{
				Family:  "ipv6",
				Kind:    "bypass",
				Prefix:  ip.String() + "/128",
				Gateway: defV6.Gateway,
				Dev:     defV6.InterfaceIdx,
				Metric:  "1",
			}
		default:
			continue
		}
		cmd, args := windowsKillSwitchAddCmd(r)
		if err := b.run(cmd, args...); err != nil {
			if isWindowsRouteExistsErr(err) {
				// Route already exists (e.g. TUN still holds <serverIP>/32 before
				// dev.Close() or a pre-existing foreign route). Do not fail engage
				// and do not claim ownership until updateBypass installs it cleanly.
				continue
			}
			return rollback(fmt.Errorf("platform: install Windows kill switch bypass %s: %w", r.Prefix, err))
		}
		installed = append(installed, r)
	}

	// 2. Install IPv4 split /1 loopback blackhole routes (metric 50 > TUN metric 5).
	// On EEXIST, verify the existing route actually points to loopback 127.0.0.1
	// and never claim ownership of a pre-existing foreign route.
	for _, prefix := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		r := KillSwitchRoute{
			Family:  "ipv4",
			Kind:    "block",
			Prefix:  prefix,
			Gateway: "127.0.0.1",
			Metric:  windowsKillSwitchMetric,
		}
		cmd, args := windowsKillSwitchAddCmd(r)
		if err := b.run(cmd, args...); err != nil {
			if !isWindowsRouteExistsErr(err) {
				return rollback(fmt.Errorf("platform: install Windows IPv4 kill switch route %s: %w", prefix, err))
			}
			if !b.hasWindowsLoopbackBlockV4(prefix) {
				return rollback(fmt.Errorf("%w: conflicting non-blackhole Windows IPv4 route exists for %s", ErrTunConflict, prefix))
			}
			continue
		}
		installed = append(installed, r)
	}

	// 3. Install IPv6 split /1 loopback blackhole routes on interface index 1 (Loopback).
	for _, prefix := range []string{"::/1", "8000::/1"} {
		r := KillSwitchRoute{
			Family: "ipv6",
			Kind:   "block",
			Prefix: prefix,
			Dev:    "1",
			Metric: windowsKillSwitchMetric,
		}
		cmd, args := windowsKillSwitchAddCmd(r)
		if err := b.run(cmd, args...); err != nil {
			if !isWindowsRouteExistsErr(err) {
				// No current default route does not guarantee IPv6 stays offline.
				return rollback(fmt.Errorf("platform: install Windows IPv6 kill switch route %s: %w", prefix, err))
			}
			if !b.hasWindowsLoopbackBlockV6(prefix) {
				return rollback(fmt.Errorf("%w: conflicting non-blackhole Windows IPv6 route exists for %s", ErrTunConflict, prefix))
			}
			continue
		}
		installed = append(installed, r)
	}

	return installed, nil
}

func (b *windowsKillSwitchBackend) hasWindowsLoopbackBlockV4(prefix string) bool {
	p, err := netip.ParsePrefix(prefix)
	if err != nil {
		return false
	}
	netAddr := p.Addr().String()
	mask := ipv4PrefixMaskString(p.Bits())
	out, err := b.ops.runOutput("route", "print", "-4", netAddr)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == netAddr && fields[1] == mask && fields[2] == "127.0.0.1" {
			return true
		}
	}
	return false
}

func (b *windowsKillSwitchBackend) hasWindowsLoopbackBlockV6(prefix string) bool {
	out, err := b.ops.runOutput("netsh", "interface", "ipv6", "show", "route")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 5 && strings.EqualFold(fields[3], prefix) && fields[4] == "1" {
			return true
		}
	}
	return false
}

func (b *windowsKillSwitchBackend) updateBypass(owned []KillSwitchRoute, bypassIPs []netip.Addr) ([]KillSwitchRoute, error) {
	var blockRoutes []KillSwitchRoute
	ownedBypass := make(map[string]KillSwitchRoute)
	for _, r := range owned {
		if r.Kind == "block" {
			blockRoutes = append(blockRoutes, r)
		} else {
			ownedBypass[r.Prefix] = r
		}
	}

	gwV4, gwErr := b.queryDefaultGatewayV4()
	defV6, hasV6 := b.queryDefaultRouteV6()

	desired := make(map[string]KillSwitchRoute, len(bypassIPs))
	for _, raw := range bypassIPs {
		ip := raw.Unmap()
		if !ip.IsValid() || ip.IsLoopback() {
			continue
		}
		if ip.Is4() && gwErr == nil {
			prefix := ip.String() + "/32"
			desired[prefix] = KillSwitchRoute{
				Family:  "ipv4",
				Kind:    "bypass",
				Prefix:  prefix,
				Gateway: gwV4,
				Metric:  "1",
			}
		} else if ip.Is6() && hasV6 {
			prefix := ip.String() + "/128"
			desired[prefix] = KillSwitchRoute{
				Family:  "ipv6",
				Kind:    "bypass",
				Prefix:  prefix,
				Gateway: defV6.Gateway,
				Dev:     defV6.InterfaceIdx,
				Metric:  "1",
			}
		}
	}

	var errs []error
	desiredKeys := make([]string, 0, len(desired))
	for k := range desired {
		desiredKeys = append(desiredKeys, k)
	}
	slices.Sort(desiredKeys)

	for _, prefix := range desiredKeys {
		want := desired[prefix]
		if cur, ok := ownedBypass[prefix]; ok {
			if cur == want {
				continue
			}
			dcmd, dargs := windowsKillSwitchDelCmd(cur)
			if err := b.run(dcmd, dargs...); err != nil && !isWindowsRouteMissingErr(err) {
				errs = append(errs, fmt.Errorf("delete old Windows kill switch bypass %s: %w", prefix, err))
				continue
			}
			delete(ownedBypass, prefix)
		}
		acmd, aargs := windowsKillSwitchAddCmd(want)
		if err := b.run(acmd, aargs...); err != nil {
			if isWindowsRouteExistsErr(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("install Windows kill switch bypass %s: %w", prefix, err))
			continue
		}
		ownedBypass[prefix] = want
	}

	ownedKeys := make([]string, 0, len(ownedBypass))
	for k := range ownedBypass {
		ownedKeys = append(ownedKeys, k)
	}
	slices.Sort(ownedKeys)
	for _, prefix := range ownedKeys {
		if _, keep := desired[prefix]; keep {
			continue
		}
		cur := ownedBypass[prefix]
		dcmd, dargs := windowsKillSwitchDelCmd(cur)
		if err := b.run(dcmd, dargs...); err != nil && !isWindowsRouteMissingErr(err) {
			errs = append(errs, fmt.Errorf("delete stale Windows kill switch bypass %s: %w", prefix, err))
			continue
		}
		delete(ownedBypass, prefix)
	}

	next := make([]KillSwitchRoute, 0, len(ownedBypass)+len(blockRoutes))
	remaining := make([]string, 0, len(ownedBypass))
	for k := range ownedBypass {
		remaining = append(remaining, k)
	}
	slices.Sort(remaining)
	for _, k := range remaining {
		next = append(next, ownedBypass[k])
	}
	next = append(next, blockRoutes...)
	return next, errors.Join(errs...)
}

func (b *windowsKillSwitchBackend) addRoute(r KillSwitchRoute) error {
	cmd, args := windowsKillSwitchAddCmd(r)
	if err := b.run(cmd, args...); err != nil {
		if !isWindowsRouteExistsErr(err) {
			return fmt.Errorf("restore Windows kill switch route %s: %w", r.Prefix, err)
		}
		if r.Kind == "block" {
			ok := b.hasWindowsLoopbackBlockV4(r.Prefix)
			if r.Family == "ipv6" {
				ok = b.hasWindowsLoopbackBlockV6(r.Prefix)
			}
			if !ok {
				return fmt.Errorf("%w: conflicting non-blackhole Windows route exists for %s", ErrTunConflict, r.Prefix)
			}
		}
	}
	return nil
}

func (b *windowsKillSwitchBackend) removeRoute(r KillSwitchRoute) error {
	cmd, args := windowsKillSwitchDelCmd(r)
	if err := b.run(cmd, args...); err != nil && !isWindowsRouteMissingErr(err) {
		return fmt.Errorf("remove Windows kill switch route %s: %w", r.Prefix, err)
	}
	return nil
}
