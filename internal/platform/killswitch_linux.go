//go:build linux && !android

package platform

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// DefaultRootKillSwitchStateDir returns the canonical root-owned Kill Switch
// journal directory ("/run/protom") when running as root, or "" otherwise.
func DefaultRootKillSwitchStateDir() string {
	if os.Geteuid() == 0 {
		return "/run/protom"
	}
	return ""
}

type linuxKillSwitchOps struct {
	runOutput      func(name string, args ...string) (string, error)
	runWithStdin   func(stdin string, name string, args ...string) error
	lookPath       func(file string) (string, error)
	checkTunUp     func(tunName string) bool
	enableFirewall bool
}

func defaultKillSwitchBackend() killSwitchBackend {
	return &linuxKillSwitchBackend{
		ops: linuxKillSwitchOps{
			runOutput:      runNetCmdOutput,
			runWithStdin:   runNetCmdWithStdin,
			lookPath:       exec.LookPath,
			enableFirewall: true,
		},
	}
}

type linuxKillSwitchBackend struct {
	ops         linuxKillSwitchOps
	unreachable bool
}

// EngageFallback is called only after repeated failures to install blackholes.
// An unreachable route also rejects traffic instead of using the default route.
func (k *KillSwitch) EngageFallback(ips []netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.active {
		return nil
	}
	b, ok := k.backend.(*linuxKillSwitchBackend)
	if !ok {
		return ErrUnsupported
	}
	fallback := *b
	fallback.unreachable = true
	return k.installLocked(&fallback, ips)
}

func (b *linuxKillSwitchBackend) run(name string, args ...string) error {
	_, err := b.ops.runOutput(name, args...)
	return err
}

func (b *linuxKillSwitchBackend) queryDefaultRoute(family string) (linuxDefaultRoute, error) {
	out, err := b.ops.runOutput("ip", family, "route", "show", "default")
	if err != nil {
		return linuxDefaultRoute{}, err
	}
	return parseLinuxDefaultRoute(out)
}

func (b *linuxKillSwitchBackend) queryDefaultRouteV6() (linuxDefaultRoute, bool, error) {
	out, err := b.ops.runOutput("ip", "-6", "route", "show", "default")
	if err != nil {
		return linuxDefaultRoute{}, false, err
	}
	r, err := parseLinuxDefaultRoute(out)
	if err != nil {
		return linuxDefaultRoute{}, false, nil
	}
	return r, true, nil
}

func (b *linuxKillSwitchBackend) routeExists(family, prefix string) (bool, error) {
	out, err := b.ops.runOutput("ip", family, "route", "show", "exact", prefix)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func linuxKillSwitchAddArgs(r KillSwitchRoute) []string {
	fam := "-4"
	if r.Family == "ipv6" {
		fam = "-6"
	}
	if r.Kind == "block" {
		args := []string{fam, "route", "add", "blackhole", r.Prefix}
		if r.Unreachable {
			args[3] = "unreachable"
		}
		if r.Metric != "" {
			args = append(args, "metric", r.Metric)
		}
		return args
	}
	args := []string{fam, "route", "add", r.Prefix}
	if r.Gateway != "" {
		args = append(args, "via", r.Gateway)
	}
	if r.Dev != "" {
		args = append(args, "dev", r.Dev)
	}
	return args
}

func linuxKillSwitchDelArgs(r KillSwitchRoute) []string {
	fam := "-4"
	if r.Family == "ipv6" {
		fam = "-6"
	}
	if r.Kind == "block" {
		args := []string{fam, "route", "del", "blackhole", r.Prefix}
		if r.Unreachable {
			args[3] = "unreachable"
		}
		if r.Metric != "" {
			args = append(args, "metric", r.Metric)
		}
		return args
	}
	args := []string{fam, "route", "del", r.Prefix}
	if r.Gateway != "" {
		args = append(args, "via", r.Gateway)
	}
	if r.Dev != "" {
		args = append(args, "dev", r.Dev)
	}
	return args
}

func isLinuxRouteMissingErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such process") || strings.Contains(msg, "not found")
}

func (b *linuxKillSwitchBackend) engage(bypassIPs []netip.Addr) ([]KillSwitchRoute, error) {
	var installed []KillSwitchRoute
	rollback := func(err error) ([]KillSwitchRoute, error) {
		_, _ = removeRoutesBestEffort(b, installed)
		return nil, err
	}

	defV4, v4Err := b.queryDefaultRoute("-4")
	defV6, hasV6, v6QueryErr := b.queryDefaultRouteV6()

	// 1. Install bypass host routes first so protoM server remains reachable
	// before blackhole /1 routes take effect. Loopback is naturally preserved.
	if v4Err == nil || hasV6 {
		seen := make(map[netip.Addr]bool, len(bypassIPs))
		for _, raw := range bypassIPs {
			ip := raw.Unmap()
			if !ip.IsValid() || ip.IsLoopback() || seen[ip] {
				continue
			}
			seen[ip] = true

			var r KillSwitchRoute
			var fam string
			switch {
			case ip.Is4() && v4Err == nil:
				fam = "-4"
				r = KillSwitchRoute{
					Family:  "ipv4",
					Kind:    "bypass",
					Prefix:  ip.String() + "/32",
					Gateway: defV4.Gateway,
					Dev:     defV4.Dev,
				}
			case ip.Is6() && hasV6:
				fam = "-6"
				r = KillSwitchRoute{
					Family:  "ipv6",
					Kind:    "bypass",
					Prefix:  ip.String() + "/128",
					Gateway: defV6.Gateway,
					Dev:     defV6.Dev,
				}
			default:
				continue
			}

			exists, checkErr := b.routeExists(fam, r.Prefix)
			if checkErr != nil {
				return rollback(fmt.Errorf("platform: check kill switch bypass route %s: %w", r.Prefix, checkErr))
			}
			if exists {
				// Preserve existing foreign host route without taking ownership.
				continue
			}
			if err := b.run("ip", linuxKillSwitchAddArgs(r)...); err != nil {
				if isLinuxRouteExistsErr(err) {
					continue
				}
				return rollback(fmt.Errorf("platform: install kill switch bypass route %s: %w", r.Prefix, err))
			}
			installed = append(installed, r)
		}
	}

	// 2. Install IPv4 blackhole split routes (0.0.0.0/1, 128.0.0.0/1) with
	// dedicated metric so TUN's metric-0 /1 routes layer cleanly above Kill Switch.
	// On EEXIST, verify the existing route is genuinely a blackhole/unreachable
	// route at our metric; NEVER accept a unicast route as a block and NEVER
	// claim ownership of a pre-existing foreign blackhole route.
	for _, prefix := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		r := KillSwitchRoute{
			Family:      "ipv4",
			Kind:        "block",
			Prefix:      prefix,
			Metric:      linuxKillSwitchRouteMetric,
			Unreachable: b.unreachable,
		}
		if err := b.run("ip", linuxKillSwitchAddArgs(r)...); err != nil {
			if !isLinuxRouteExistsErr(err) {
				return rollback(fmt.Errorf("platform: install IPv4 kill switch route %s: %w", prefix, err))
			}
			existing, qerr := b.ops.runOutput("ip", "-4", "route", "show", "exact", prefix)
			if qerr != nil {
				return rollback(fmt.Errorf("platform: inspect conflicting IPv4 kill switch route %s: %w", prefix, qerr))
			}
			if !isLinuxBlockingRouteOutput(existing, r.Metric) {
				return rollback(fmt.Errorf("%w: conflicting non-blocking IPv4 route exists for %s metric %s (%s)",
					ErrTunConflict, prefix, r.Metric, strings.TrimSpace(existing)))
			}
			// Pre-existing foreign blackhole route already blocks this half-space;
			// preserve it untouched and do not claim ownership.
			continue
		}
		installed = append(installed, r)
	}

	// 3. Install IPv6 blackhole split routes (::/1, 8000::/1) unless IPv6 is disabled in kernel.
	if v6QueryErr == nil || !isLinuxIPv6DisabledErr(v6QueryErr) {
		for _, prefix := range []string{"::/1", "8000::/1"} {
			r := KillSwitchRoute{
				Family:      "ipv6",
				Kind:        "block",
				Prefix:      prefix,
				Metric:      linuxKillSwitchRouteMetric,
				Unreachable: b.unreachable,
			}
			if err := b.run("ip", linuxKillSwitchAddArgs(r)...); err != nil {
				if isLinuxIPv6DisabledErr(err) && !hasV6 {
					break
				}
				if !isLinuxRouteExistsErr(err) {
					return rollback(fmt.Errorf("platform: install IPv6 kill switch route %s: %w", prefix, err))
				}
				existing, qerr := b.ops.runOutput("ip", "-6", "route", "show", "exact", prefix)
				if qerr != nil {
					return rollback(fmt.Errorf("platform: inspect conflicting IPv6 kill switch route %s: %w", prefix, qerr))
				}
				if !isLinuxBlockingRouteOutput(existing, r.Metric) {
					return rollback(fmt.Errorf("%w: conflicting non-blocking IPv6 route exists for %s metric %s (%s)",
						ErrTunConflict, prefix, r.Metric, strings.TrimSpace(existing)))
				}
				continue
			}
			installed = append(installed, r)
		}
	}

	return installed, nil
}

func (b *linuxKillSwitchBackend) updateBypass(owned []KillSwitchRoute, bypassIPs []netip.Addr) ([]KillSwitchRoute, error) {
	var blockRoutes []KillSwitchRoute
	ownedBypass := make(map[string]KillSwitchRoute)
	for _, r := range owned {
		if r.Kind == "block" {
			blockRoutes = append(blockRoutes, r)
		} else {
			ownedBypass[r.Prefix] = r
		}
	}

	defV4, v4Err := b.queryDefaultRoute("-4")
	defV6, hasV6, _ := b.queryDefaultRouteV6()

	desired := make(map[string]KillSwitchRoute, len(bypassIPs))
	for _, raw := range bypassIPs {
		ip := raw.Unmap()
		if !ip.IsValid() || ip.IsLoopback() {
			continue
		}
		if ip.Is4() && v4Err == nil {
			prefix := ip.String() + "/32"
			desired[prefix] = KillSwitchRoute{
				Family:  "ipv4",
				Kind:    "bypass",
				Prefix:  prefix,
				Gateway: defV4.Gateway,
				Dev:     defV4.Dev,
			}
		} else if ip.Is6() && hasV6 {
			prefix := ip.String() + "/128"
			desired[prefix] = KillSwitchRoute{
				Family:  "ipv6",
				Kind:    "bypass",
				Prefix:  prefix,
				Gateway: defV6.Gateway,
				Dev:     defV6.Dev,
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
			if err := b.run("ip", linuxKillSwitchDelArgs(cur)...); err != nil && !isLinuxRouteMissingErr(err) {
				errs = append(errs, fmt.Errorf("remove old kill switch bypass %s: %w", prefix, err))
				continue
			}
			delete(ownedBypass, prefix)
			if err := b.run("ip", linuxKillSwitchAddArgs(want)...); err != nil {
				errs = append(errs, fmt.Errorf("update kill switch bypass %s: %w", prefix, err))
				continue
			}
			ownedBypass[prefix] = want
			continue
		}
		fam := "-4"
		if want.Family == "ipv6" {
			fam = "-6"
		}
		exists, checkErr := b.routeExists(fam, prefix)
		if checkErr != nil {
			errs = append(errs, fmt.Errorf("check kill switch bypass %s: %w", prefix, checkErr))
			continue
		}
		if exists {
			continue
		}
		if err := b.run("ip", linuxKillSwitchAddArgs(want)...); err != nil {
			if isLinuxRouteExistsErr(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("install kill switch bypass %s: %w", prefix, err))
			continue
		}
		ownedBypass[prefix] = want
	}

	// Remove stale owned bypass routes.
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
		if err := b.run("ip", linuxKillSwitchDelArgs(cur)...); err != nil && !isLinuxRouteMissingErr(err) {
			errs = append(errs, fmt.Errorf("remove stale kill switch bypass %s: %w", prefix, err))
			continue
		}
		delete(ownedBypass, prefix)
	}

	// Rebuild canonical order: bypass routes first, block routes last (so
	// reverse-order removal always clears blackholes before bypasses).
	next := make([]KillSwitchRoute, 0, len(ownedBypass)+len(blockRoutes))
	remainingKeys := make([]string, 0, len(ownedBypass))
	for k := range ownedBypass {
		remainingKeys = append(remainingKeys, k)
	}
	slices.Sort(remainingKeys)
	for _, k := range remainingKeys {
		next = append(next, ownedBypass[k])
	}
	next = append(next, blockRoutes...)
	return next, errors.Join(errs...)
}

func (b *linuxKillSwitchBackend) addRoute(r KillSwitchRoute) error {
	if err := b.run("ip", linuxKillSwitchAddArgs(r)...); err != nil {
		if !isLinuxRouteExistsErr(err) {
			return fmt.Errorf("restore kill switch route %s: %w", r.Prefix, err)
		}
		if r.Kind == "block" {
			fam := "-4"
			if r.Family == "ipv6" {
				fam = "-6"
			}
			existing, qerr := b.ops.runOutput("ip", fam, "route", "show", "exact", r.Prefix)
			if qerr != nil {
				return fmt.Errorf("inspect conflicting kill switch route %s: %w", r.Prefix, qerr)
			}
			if !isLinuxBlockingRouteOutput(existing, r.Metric) {
				return fmt.Errorf("%w: conflicting non-blocking route exists for %s metric %s (%s)",
					ErrTunConflict, r.Prefix, r.Metric, strings.TrimSpace(existing))
			}
		}
	}
	return nil
}

func (b *linuxKillSwitchBackend) removeRoute(r KillSwitchRoute) error {
	if err := b.run("ip", linuxKillSwitchDelArgs(r)...); err != nil && !isLinuxRouteMissingErr(err) {
		return fmt.Errorf("remove kill switch route %s: %w", r.Prefix, err)
	}
	return nil
}
