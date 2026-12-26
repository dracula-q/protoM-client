package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	killSwitchJournalVersion  = 1
	killSwitchJournalFilename = "killswitch-recovery.json"

	KillSwitchStateActive      = "active"
	KillSwitchStateArmed       = "armed"
	KillSwitchStateDisengaging = "disengaging"
)

// KillSwitchRoute describes one OS routing rule installed by KillSwitch and
// persisted in the crash-recovery journal.
type KillSwitchRoute struct {
	Family      string `json:"family"`            // "ipv4" or "ipv6"
	Kind        string `json:"kind"`              // "block" or "bypass"
	Prefix      string `json:"prefix"`            // e.g. "0.0.0.0/1" or "203.0.113.10/32"
	Gateway     string `json:"gateway,omitempty"` // next-hop gateway if applicable
	Dev         string `json:"dev,omitempty"`     // interface name (Linux) or interface index (Windows)
	Metric      string `json:"metric,omitempty"`
	Unreachable bool   `json:"unreachable,omitempty"`
}

// KillSwitchJournal persists active or armed Kill Switch state on disk so a
// restarted helper can adopt an active emergency block or finish cleaning up
// an interrupted disengagement.
type KillSwitchJournal struct {
	Version         int               `json:"version"`
	State           string            `json:"state,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	Routes          []KillSwitchRoute `json:"routes"`
	Firewall        bool              `json:"firewall,omitempty"`
	TunName         string            `json:"tun_name,omitempty"`
	BypassEndpoints []BypassEndpoint  `json:"bypass_endpoints,omitempty"`
}

type killSwitchBackend interface {
	engage(bypassIPs []netip.Addr) ([]KillSwitchRoute, error)
	updateBypass(owned []KillSwitchRoute, bypassIPs []netip.Addr) ([]KillSwitchRoute, error)
	addRoute(r KillSwitchRoute) error
	removeRoute(r KillSwitchRoute) error
}

type killSwitchFirewallBackend interface {
	firewallEnabled() bool
	applyFirewall(tunName string, endpoints []BypassEndpoint, fallbackIPs []netip.Addr, allowCIDRs []netip.Prefix, allowDirectDev string) error
	removeFirewall() error
	verifyFirewallActive() bool
	verifyBlockRoutesPresent(routes []KillSwitchRoute) bool
	isTunInterfaceUp(tunName string) bool
}

func removeRoutesBestEffort(backend killSwitchBackend, routes []KillSwitchRoute) ([]KillSwitchRoute, error) {
	var errs []error
	var remaining []KillSwitchRoute
	// Remove in reverse order: block routes first, then owned bypass routes.
	for i := len(routes) - 1; i >= 0; i-- {
		if err := backend.removeRoute(routes[i]); err != nil {
			errs = append(errs, err)
			remaining = append(remaining, routes[i])
		}
	}
	slices.Reverse(remaining)
	return remaining, errors.Join(errs...)
}

// removeRoutesWithBlockRollback removes routes in reverse order (block routes
// first, then bypass routes). When restoreOnFailure is true and removing any
// route fails, every already-removed block route is immediately restored so no
// half-space is left unblocked. The boolean return reports whether all block
// routes remain intact after rollback.
func removeRoutesWithBlockRollback(backend killSwitchBackend, routes []KillSwitchRoute, restoreOnFailure bool) ([]KillSwitchRoute, bool, error) {
	if !restoreOnFailure {
		rem, err := removeRoutesBestEffort(backend, routes)
		return rem, false, err
	}
	var removed []KillSwitchRoute
	for i := len(routes) - 1; i >= 0; i-- {
		r := routes[i]
		err := backend.removeRoute(r)
		if err == nil {
			removed = append(removed, r)
			continue
		}
		var restoredBlocks []KillSwitchRoute
		var restoreErrs []error
		allBlocksRestored := true
		for j := len(removed) - 1; j >= 0; j-- {
			rem := removed[j]
			if rem.Kind != "block" {
				continue
			}
			if aerr := backend.addRoute(rem); aerr != nil {
				allBlocksRestored = false
				restoreErrs = append(restoreErrs, aerr)
			} else {
				restoredBlocks = append(restoredBlocks, rem)
			}
		}
		remaining := make([]KillSwitchRoute, 0, i+1+len(restoredBlocks))
		remaining = append(remaining, routes[:i+1]...)
		remaining = append(remaining, restoredBlocks...)
		return remaining, allBlocksRestored, errors.Join(append([]error{err}, restoreErrs...)...)
	}
	return nil, false, nil
}

// KillSwitch enforces fail-closed OS routing rules that block all non-loopback
// traffic outside protoM's TUN interface while preserving explicit host bypass
// routes for protoM server/relay IPs.
type KillSwitch struct {
	stateDir string
	backend  killSwitchBackend

	mu              sync.Mutex
	active          bool
	armed           bool
	firewallActive  bool
	tunName         string
	routes          []KillSwitchRoute
	bypassEndpoints []BypassEndpoint
	fallbackIPs     []netip.Addr
	lock            *fileLock
}

// NewKillSwitch creates a KillSwitch controller. When stateDir is non-empty,
// active routes are atomically journaled to stateDir/killswitch-recovery.json
// for crash recovery.
func NewKillSwitch(stateDir string) *KillSwitch {
	return newKillSwitchWithBackend(stateDir, defaultKillSwitchBackend())
}

// NewKillSwitchWithoutFirewall creates a KillSwitch controller with kernel
// nftables filtering disabled (for unprivileged test runners using synthetic
// TUN devices). Production helpers always use NewKillSwitch.
func NewKillSwitchWithoutFirewall(stateDir string) *KillSwitch {
	b := defaultKillSwitchBackend()
	if dis, ok := b.(interface{ disableFirewall() }); ok {
		dis.disableFirewall()
	}
	return newKillSwitchWithBackend(stateDir, b)
}

func newKillSwitchWithBackend(stateDir string, backend killSwitchBackend) *KillSwitch {
	return &KillSwitch{
		stateDir: stateDir,
		backend:  backend,
	}
}

// Active reports whether the Kill Switch emergency block is currently active.
func (k *KillSwitch) Active() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.active
}

// HasFirewallOrRoutes reports whether this KillSwitch holds any OS blocking
// routes or firewall rules (active, armed, or partially cleaned up).
func (k *KillSwitch) HasFirewallOrRoutes() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.active || k.armed || k.firewallActive || len(k.routes) > 0
}

// Routes returns a copy of the OS routes currently owned by this KillSwitch.
func (k *KillSwitch) Routes() []KillSwitchRoute {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.routes)
}

// BypassState returns copies of the currently tracked fallback bypass IPs and
// scoped bypass endpoints so a restarted helper can seed rollback metadata from
// an adopted Kill Switch.
func (k *KillSwitch) BypassState() ([]netip.Addr, []BypassEndpoint) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.fallbackIPs), slices.Clone(k.bypassEndpoints)
}

func (k *KillSwitch) fwBackend() killSwitchFirewallBackend {
	if fw, ok := k.backend.(killSwitchFirewallBackend); ok && fw.firewallEnabled() {
		return fw
	}
	return nil
}

// ArmForTun installs the kernel egress filter for an active Kill Switch TUN
// session BEFORE traffic runs so protection survives simultaneous SIGKILL of
// both helper and client. Any previous Kill Switch blackhole routes are removed
// cleanly without dropping the kernel firewall.
func (k *KillSwitch) ArmForTun(
	tunName string,
	endpoints []BypassEndpoint,
	fallbackIPs []netip.Addr,
	allowCIDRs []netip.Prefix,
	allowDirectDev string,
) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.backend == nil {
		return ErrUnsupported
	}
	lock := k.lock
	acquiredLock := false
	if lock == nil && k.stateDir != "" {
		jLockPath := filepath.Join(k.stateDir, killSwitchJournalFilename+".lock")
		l, lerr := acquireFileLock(jLockPath)
		if lerr != nil {
			return fmt.Errorf("platform: lock kill switch journal: %w", lerr)
		}
		lock = l
		acquiredLock = true
	}

	fw := k.fwBackend()
	prevActive := k.active
	prevFirewall := k.firewallActive
	prevEndpoints := slices.Clone(k.bypassEndpoints)
	prevFallback := slices.Clone(k.fallbackIPs)

	if fw != nil {
		if err := fw.applyFirewall(tunName, endpoints, fallbackIPs, allowCIDRs, allowDirectDev); err != nil {
			if acquiredLock && lock != nil {
				_ = lock.Close()
			}
			return err
		}
	}

	// Remove any prior Kill Switch routes (e.g. reconnecting from active Kill Switch)
	// transactionally: on the first block-route deletion failure, immediately stop
	// and restore every already-removed block route so no half-space leaks.
	prevRoutes := slices.Clone(k.routes)
	if len(k.routes) > 0 {
		remaining, allBlocksRestored, rerr := removeRoutesWithBlockRollback(k.backend, k.routes, prevActive)
		if rerr != nil {
			k.routes = remaining
			if prevActive && fw != nil {
				_ = fw.applyFirewall("", prevEndpoints, prevFallback, nil, "")
			}
			k.active = prevActive && allBlocksRestored
			k.firewallActive = prevFirewall || fw != nil
			k.lock = lock
			state := KillSwitchStateDisengaging
			if k.active {
				state = KillSwitchStateActive
			}
			if jerr := k.saveJournalStateLocked(state); jerr != nil {
				return errors.Join(rerr, jerr)
			}
			return rerr
		}
		k.routes = nil
	}

	k.active = false
	k.armed = true
	k.firewallActive = fw != nil
	k.tunName = tunName
	k.bypassEndpoints = slices.Clone(endpoints)
	k.fallbackIPs = slices.Clone(fallbackIPs)
	k.lock = lock

	if jerr := k.saveJournalStateLocked(KillSwitchStateArmed); jerr != nil {
		k.armed = false
		k.tunName = ""
		if prevActive {
			if fw != nil {
				_ = fw.applyFirewall("", prevEndpoints, prevFallback, nil, "")
				k.firewallActive = true
			}
			k.bypassEndpoints = prevEndpoints
			k.fallbackIPs = prevFallback
			var restored []KillSwitchRoute
			allBlocksRestored := true
			for _, pr := range prevRoutes {
				if pr.Kind != "block" {
					continue
				}
				if aerr := k.backend.addRoute(pr); aerr != nil {
					allBlocksRestored = false
				} else {
					restored = append(restored, pr)
				}
			}
			k.routes = restored
			k.active = allBlocksRestored
			k.lock = lock
		} else {
			if fw != nil && !prevFirewall {
				_ = fw.removeFirewall()
				k.firewallActive = false
			}
			if acquiredLock && lock != nil {
				_ = lock.Close()
				k.lock = nil
			}
		}
		return fmt.Errorf("platform: write armed kill switch journal: %w", jerr)
	}
	return nil
}

// Disarm removes the armed TUN egress firewall on explicit graceful TUN close
// without affecting an actively triggered Kill Switch.
func (k *KillSwitch) Disarm() error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.active {
		return nil
	}
	if !k.armed && !k.firewallActive {
		return nil
	}
	var errs []error
	if fw := k.fwBackend(); fw != nil && k.firewallActive {
		if err := fw.removeFirewall(); err != nil {
			errs = append(errs, err)
		} else {
			k.firewallActive = false
		}
	}
	k.armed = false
	k.tunName = ""
	if len(k.routes) == 0 && !k.firewallActive {
		if jerr := k.removeJournalLocked(); jerr != nil {
			errs = append(errs, jerr)
		}
		if k.lock != nil {
			_ = k.lock.Close()
			k.lock = nil
		}
	}
	return errors.Join(errs...)
}

// EngageWithEndpoints activates strict fail-closed blocking while allowing
// scoped VPN server/relay endpoints.
func (k *KillSwitch) EngageWithEndpoints(bypassIPs []netip.Addr, endpoints []BypassEndpoint) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.backend == nil {
		return ErrUnsupported
	}
	k.bypassEndpoints = slices.Clone(endpoints)
	k.fallbackIPs = slices.Clone(bypassIPs)
	if k.active {
		if fw := k.fwBackend(); fw != nil {
			if err := fw.applyFirewall("", k.bypassEndpoints, bypassIPs, nil, ""); err != nil {
				return err
			}
			k.firewallActive = true
		}
		updated, err := k.backend.updateBypass(k.routes, bypassIPs)
		k.routes = updated
		_ = k.saveJournalStateLocked(KillSwitchStateActive)
		return err
	}
	return k.installLocked(k.backend, bypassIPs)
}

// Engage installs fail-closed blocking routes while preserving host bypass
// routes for bypassIPs and local loopback traffic. Calling Engage when already
// active is idempotent and updates bypass routes in place.
func (k *KillSwitch) Engage(bypassIPs []netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.backend == nil {
		return ErrUnsupported
	}
	k.fallbackIPs = slices.Clone(bypassIPs)
	if k.active {
		if fw := k.fwBackend(); fw != nil {
			if err := fw.applyFirewall("", k.bypassEndpoints, bypassIPs, nil, ""); err != nil {
				return err
			}
			k.firewallActive = true
		}
		updated, err := k.backend.updateBypass(k.routes, bypassIPs)
		k.routes = updated
		_ = k.saveJournalStateLocked(KillSwitchStateActive)
		return err
	}

	return k.installLocked(k.backend, bypassIPs)
}

func (k *KillSwitch) installLocked(backend killSwitchBackend, bypassIPs []netip.Addr) error {
	lock := k.lock
	acquiredLock := false
	if lock == nil && k.stateDir != "" {
		jLockPath := filepath.Join(k.stateDir, killSwitchJournalFilename+".lock")
		l, lerr := acquireFileLock(jLockPath)
		if lerr != nil {
			return fmt.Errorf("platform: lock kill switch journal: %w", lerr)
		}
		lock = l
		acquiredLock = true
	}

	wasArmed := k.armed || k.firewallActive
	fw, _ := backend.(killSwitchFirewallBackend)
	if fw != nil && !fw.firewallEnabled() {
		fw = nil
	}
	fwInstalledNow := false
	if fw != nil {
		if err := fw.applyFirewall("", k.bypassEndpoints, bypassIPs, nil, ""); err != nil {
			if acquiredLock && lock != nil {
				_ = lock.Close()
			}
			return err
		}
		fwInstalledNow = true
	}

	routes, err := backend.engage(bypassIPs)
	if err != nil {
		if fw != nil && fwInstalledNow {
			if wasArmed {
				// Keep the strict firewall up when promoting from an armed TUN so
				// there is never a leak window while helper retains the TUN device.
				k.firewallActive = true
				k.lock = lock
				_ = k.saveJournalStateLocked(KillSwitchStateActive)
			} else {
				_ = fw.removeFirewall()
			}
		}
		if acquiredLock && lock != nil && !wasArmed {
			_ = lock.Close()
		}
		return err
	}
	if len(k.routes) > 0 {
		seen := make(map[KillSwitchRoute]bool, len(routes))
		for _, r := range routes {
			seen[r] = true
		}
		merged := make([]KillSwitchRoute, 0, len(k.routes)+len(routes))
		for _, prev := range k.routes {
			if !seen[prev] && prev.Kind == "bypass" {
				merged = append(merged, prev)
			}
		}
		merged = append(merged, routes...)
		for _, prev := range k.routes {
			if !seen[prev] && prev.Kind == "block" {
				merged = append(merged, prev)
			}
		}
		routes = merged
	}
	prevRoutes := k.routes
	k.routes = routes
	k.active = true
	k.armed = false
	k.tunName = ""
	if fw != nil {
		k.firewallActive = true
	}
	k.lock = lock
	if jerr := k.saveJournalStateLocked(KillSwitchStateActive); jerr != nil {
		rem, _ := removeRoutesBestEffort(k.backend, routes)
		k.routes = rem
		k.active = false
		if fw != nil && !wasArmed {
			_ = fw.removeFirewall()
			k.firewallActive = false
		}
		if len(rem) == 0 && !k.firewallActive {
			if len(prevRoutes) > 0 {
				_ = k.removeJournalLocked()
			}
			if k.lock != nil {
				_ = k.lock.Close()
				k.lock = nil
			}
		}
		return fmt.Errorf("platform: write kill switch journal: %w", jerr)
	}
	return nil
}

// UpdateBypassEndpoints updates both routing bypasses and firewall endpoint
// rules while the Kill Switch is active or armed.
func (k *KillSwitch) UpdateBypassEndpoints(ips []netip.Addr, endpoints []BypassEndpoint, tunName string, allowCIDRs []netip.Prefix, allowDirectDev string) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	k.bypassEndpoints = slices.Clone(endpoints)
	k.fallbackIPs = slices.Clone(ips)
	if k.backend == nil {
		return ErrUnsupported
	}
	if k.armed && !k.active {
		if fw := k.fwBackend(); fw != nil {
			if err := fw.applyFirewall(tunName, endpoints, ips, allowCIDRs, allowDirectDev); err != nil {
				return err
			}
			k.firewallActive = true
			return k.saveJournalStateLocked(KillSwitchStateArmed)
		}
		return nil
	}
	if !k.active {
		return nil
	}
	if fw := k.fwBackend(); fw != nil {
		if err := fw.applyFirewall("", endpoints, ips, nil, ""); err != nil {
			return err
		}
		k.firewallActive = true
	}
	updated, err := k.backend.updateBypass(k.routes, ips)
	k.routes = updated
	if jerr := k.saveJournalStateLocked(KillSwitchStateActive); jerr != nil && err == nil {
		err = jerr
	}
	return err
}

// projectEndpointsForIPs preserves port/proto endpoint scoping when only a new
// IP list is provided (e.g. via UpdateBypassIPs after DNS rotation or Kill
// Switch handoff), avoiding both downgrading scoped endpoints to IP-wide rules
// and blocking newly rotated server IPs in nftables.
func projectEndpointsForIPs(existing []BypassEndpoint, ips []netip.Addr) []BypassEndpoint {
	if len(existing) == 0 || len(ips) == 0 {
		return nil
	}
	wantIPs := make([]netip.Addr, 0, len(ips))
	wantSet := make(map[netip.Addr]bool, len(ips))
	for _, raw := range ips {
		ip := raw.Unmap()
		if !ip.IsValid() || wantSet[ip] {
			continue
		}
		wantSet[ip] = true
		wantIPs = append(wantIPs, ip)
	}
	if len(wantIPs) == 0 {
		return nil
	}
	type portProto struct {
		portLow  uint16
		portHigh uint16
		proto    string
	}
	var out []BypassEndpoint
	covered := make(map[netip.Addr]bool, len(wantIPs))
	var templates []portProto
	seenTpl := make(map[portProto]bool)
	for _, ep := range existing {
		ip := ep.IP.Unmap()
		if ep.PortLow > 0 {
			tpl := portProto{portLow: ep.PortLow, portHigh: ep.PortHigh, proto: ep.Proto}
			if !seenTpl[tpl] {
				seenTpl[tpl] = true
				templates = append(templates, tpl)
			}
		}
		if wantSet[ip] {
			ep.IP = ip
			out = append(out, ep)
			covered[ip] = true
		}
	}
	for _, ip := range wantIPs {
		if covered[ip] {
			continue
		}
		for _, tpl := range templates {
			out = append(out, BypassEndpoint{IP: ip, PortLow: tpl.portLow, PortHigh: tpl.portHigh, Proto: tpl.proto})
		}
	}
	return out
}

// UpdateBypassIPs dynamically updates host bypass routes while the Kill Switch
// is engaged without dropping the blocking rules or clobbering foreign routes.
// If the Kill Switch is not active, UpdateBypassIPs is a no-op.
func (k *KillSwitch) UpdateBypassIPs(ips []netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if !k.active {
		return nil
	}
	if k.backend == nil {
		return ErrUnsupported
	}
	k.fallbackIPs = slices.Clone(ips)
	if fw := k.fwBackend(); fw != nil {
		projected := projectEndpointsForIPs(k.bypassEndpoints, ips)
		if len(projected) > 0 {
			k.bypassEndpoints = projected
		}
		if err := fw.applyFirewall("", projected, ips, nil, ""); err != nil {
			return err
		}
		k.firewallActive = true
	}
	updated, err := k.backend.updateBypass(k.routes, ips)
	k.routes = updated
	if jerr := k.saveJournalStateLocked(KillSwitchStateActive); jerr != nil && err == nil {
		err = jerr
	}
	return err
}

// ReleaseLockForShutdown releases the journal lock file on helper process
// termination (SIGTERM/SIGINT) WITHOUT removing active Kill Switch firewall
// rules, routes, or the persisted journal so a restarted helper can adopt them.
func (k *KillSwitch) ReleaseLockForShutdown() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.lock != nil {
		_ = k.lock.Close()
		k.lock = nil
	}
}

// Disengage cleanly removes ONLY the routes installed by this KillSwitch and
// clears the crash-recovery journal. Calling Disengage when inactive with no
// leftover routes is a no-op.
//
// If removing a blocking route fails while active, Disengage stops immediately
// and attempts to restore every blocking route already removed. If restoration
// succeeds, active remains true with full blocking intact. If restoration
// fails, active becomes false and only the routes still present in the OS are
// retained in memory and the journal for retry cleanup.
func (k *KillSwitch) Disengage() error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if !k.active && !k.armed && !k.firewallActive && len(k.routes) == 0 {
		return nil
	}
	if k.backend == nil {
		k.active = false
		k.armed = false
		k.firewallActive = false
		k.routes = nil
		return nil
	}

	// Mark journal as disengaging before tearing down rules so an interrupted
	// disengage is completed on restart instead of being adopted as active.
	_ = k.saveJournalStateLocked(KillSwitchStateDisengaging)

	if !k.active {
		remaining, err := removeRoutesBestEffort(k.backend, k.routes)
		k.routes = remaining
		var fwErr error
		if len(remaining) == 0 {
			if fw := k.fwBackend(); fw != nil && k.firewallActive {
				if ferr := fw.removeFirewall(); ferr != nil {
					fwErr = ferr
				} else {
					k.firewallActive = false
				}
			} else {
				k.firewallActive = false
			}
		}
		k.armed = false
		k.tunName = ""
		if len(remaining) > 0 || k.firewallActive {
			if jerr := k.saveJournalStateLocked(KillSwitchStateDisengaging); jerr != nil {
				err = errors.Join(err, fwErr, jerr)
			} else {
				err = errors.Join(err, fwErr)
			}
			return err
		}
		jerr := k.removeJournalLocked()
		if k.lock != nil {
			_ = k.lock.Close()
			k.lock = nil
		}
		return errors.Join(err, fwErr, jerr)
	}

	var removed []KillSwitchRoute
	for i := len(k.routes) - 1; i >= 0; i-- {
		r := k.routes[i]
		err := k.backend.removeRoute(r)
		if err == nil {
			removed = append(removed, r)
			continue
		}

		if r.Kind == "block" {
			var restoredBlocks []KillSwitchRoute
			var restoreErrs []error
			allBlocksRestored := true
			for j := len(removed) - 1; j >= 0; j-- {
				rem := removed[j]
				if rem.Kind != "block" {
					continue
				}
				if aerr := k.backend.addRoute(rem); aerr != nil {
					allBlocksRestored = false
					restoreErrs = append(restoreErrs, aerr)
				} else {
					restoredBlocks = append(restoredBlocks, rem)
				}
			}
			remaining := make([]KillSwitchRoute, 0, i+1+len(restoredBlocks))
			remaining = append(remaining, k.routes[:i+1]...)
			remaining = append(remaining, restoredBlocks...)
			k.routes = remaining
			stillBlocking := allBlocksRestored || k.firewallActive
			k.active = stillBlocking
			state := KillSwitchStateDisengaging
			if stillBlocking {
				state = KillSwitchStateActive
			}
			if jerr := k.saveJournalStateLocked(state); jerr != nil {
				restoreErrs = append(restoreErrs, jerr)
			}
			return errors.Join(append([]error{err}, restoreErrs...)...)
		}

		// All block routes have already been deleted; attempt to delete any
		// remaining bypass routes and keep only those that failed.
		errs := []error{err}
		remaining := []KillSwitchRoute{r}
		for j := i - 1; j >= 0; j-- {
			if berr := k.backend.removeRoute(k.routes[j]); berr != nil {
				errs = append(errs, berr)
				remaining = append(remaining, k.routes[j])
			}
		}
		slices.Reverse(remaining)
		k.routes = remaining
		k.active = false
		k.armed = false
		k.tunName = ""
		if fw := k.fwBackend(); fw != nil && k.firewallActive {
			if ferr := fw.removeFirewall(); ferr != nil {
				errs = append(errs, ferr)
			} else {
				k.firewallActive = false
			}
		} else {
			k.firewallActive = false
		}
		if jerr := k.saveJournalStateLocked(KillSwitchStateDisengaging); jerr != nil {
			errs = append(errs, jerr)
		}
		return errors.Join(errs...)
	}

	k.routes = nil
	k.active = false
	k.armed = false
	k.tunName = ""
	var fwErr error
	if fw := k.fwBackend(); fw != nil && k.firewallActive {
		if ferr := fw.removeFirewall(); ferr != nil {
			fwErr = ferr
		} else {
			k.firewallActive = false
		}
	} else {
		k.firewallActive = false
	}
	if k.firewallActive {
		_ = k.saveJournalStateLocked(KillSwitchStateDisengaging)
		return fwErr
	}
	err := k.removeJournalLocked()
	if k.lock != nil {
		_ = k.lock.Close()
		k.lock = nil
	}
	return errors.Join(fwErr, err)
}

// AdoptOrRecover inspects the persisted Kill Switch journal on helper startup.
// Unlike Recover (which unconditionally removes stale rules), AdoptOrRecover:
//   - adopts an active emergency block (State == "active"), verifying that the
//     kernel firewall and block routes remain enforced;
//   - promotes an armed TUN block (State == "armed") to active if the TUN
//     interface is already gone, or preserves it if the TUN interface is live;
//   - finishes cleaning up an interrupted disengagement (State == "disengaging").
func (k *KillSwitch) AdoptOrRecover() (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.stateDir == "" {
		return false, nil
	}
	jPath := filepath.Join(k.stateDir, killSwitchJournalFilename)
	if _, err := os.Stat(jPath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	lock, lerr := acquireFileLock(jPath + ".lock")
	if lerr != nil {
		if errors.Is(lerr, ErrProxyLocked) {
			return false, nil // Another live helper owns the journal.
		}
		return false, lerr
	}

	j, err := readKillSwitchJournal(jPath)
	if err != nil {
		_ = lock.Close()
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if k.backend == nil {
		_ = lock.Close()
		return false, ErrUnsupported
	}

	fw := k.fwBackend()
	bypassIPs := bypassIPsFromKillSwitchJournal(j)

	switch j.State {
	case KillSwitchStateActive:
		fwActive := false
		var fwErr error
		if fw != nil && (j.Firewall || fw.verifyFirewallActive()) {
			if aerr := fw.applyFirewall("", j.BypassEndpoints, bypassIPs, nil, ""); aerr != nil {
				if !fw.verifyFirewallActive() {
					_ = lock.Close()
					return false, fmt.Errorf("platform: re-verify adopted kill switch firewall: %w", aerr)
				}
				// Existing nftables table is still actively blocking all non-bypass
				// traffic in the kernel; keep it adopted and surface the refresh error.
				fwErr = fmt.Errorf("platform: re-verify adopted kill switch firewall: %w", aerr)
				fwActive = true
			} else {
				fwActive = true
			}
		}
		// Ensure every persisted block route is still enforced in the OS table.
		activeRoutes := make([]KillSwitchRoute, 0, len(j.Routes))
		var routeErrs []error
		for _, r := range j.Routes {
			if r.Kind != "block" {
				activeRoutes = append(activeRoutes, r)
				continue
			}
			if fw != nil && fw.verifyBlockRoutesPresent([]KillSwitchRoute{r}) {
				activeRoutes = append(activeRoutes, r)
				continue
			}
			if aerr := k.backend.addRoute(r); aerr != nil {
				// Re-verify if route already existed.
				if fw == nil || !fw.verifyBlockRoutesPresent([]KillSwitchRoute{r}) {
					routeErrs = append(routeErrs, fmt.Errorf("platform: restore adopted kill switch route %s: %w", r.Prefix, aerr))
					continue
				}
			}
			activeRoutes = append(activeRoutes, r)
		}
		allErrs := errors.Join(append([]error{fwErr}, routeErrs...)...)
		if allErrs != nil {
			if fwActive {
				// Even if refreshing firewall rules or restoring a block route failed,
				// the strict firewall is actively blocking all non-bypass traffic.
				k.lock = lock
				k.routes = activeRoutes
				k.bypassEndpoints = slices.Clone(j.BypassEndpoints)
				k.fallbackIPs = bypassIPs
				k.firewallActive = true
				k.active = true
				k.armed = false
				return true, allErrs
			}
			if len(activeRoutes) > 0 {
				// Partial routes remain in the OS table without an active firewall:
				// report active=false (blocking is incomplete) but retain ownership
				// of activeRoutes and lock so Disengage() can clean them up cleanly.
				k.lock = lock
				k.routes = activeRoutes
				k.bypassEndpoints = slices.Clone(j.BypassEndpoints)
				k.fallbackIPs = bypassIPs
				k.firewallActive = false
				k.active = false
				k.armed = false
				return false, allErrs
			}
			_ = lock.Close()
			return false, allErrs
		}
		k.lock = lock
		k.routes = activeRoutes
		k.bypassEndpoints = slices.Clone(j.BypassEndpoints)
		k.fallbackIPs = bypassIPs
		k.firewallActive = fwActive
		k.active = true
		k.armed = false
		return true, nil

	case KillSwitchStateArmed:
		if fw != nil && j.TunName != "" && fw.isTunInterfaceUp(j.TunName) {
			// A live TUN session still owns this interface; preserve its armed protection.
			k.lock = lock
			k.armed = true
			k.active = false
			k.tunName = j.TunName
			k.firewallActive = j.Firewall || fw.verifyFirewallActive()
			k.bypassEndpoints = slices.Clone(j.BypassEndpoints)
			k.fallbackIPs = bypassIPs
			return false, nil
		}
		// TUN interface is gone after helper/client crash -> promote to active emergency block!
		k.lock = lock
		k.armed = true
		k.firewallActive = false
		k.bypassEndpoints = slices.Clone(j.BypassEndpoints)
		k.fallbackIPs = bypassIPs
		if err := k.installLocked(k.backend, bypassIPs); err != nil {
			// Even if route installation or firewall refresh failed, keep adopted
			// as active if a strict firewall table is still enforcing in the kernel.
			if k.firewallActive || (fw != nil && fw.verifyFirewallActive()) {
				k.firewallActive = true
				k.active = true
				k.armed = false
				_ = k.saveJournalStateLocked(KillSwitchStateActive)
				return true, err
			}
			if len(k.routes) > 0 {
				k.armed = false
				k.active = false
				return false, err
			}
			k.armed = false
			k.bypassEndpoints = nil
			k.fallbackIPs = nil
			_ = lock.Close()
			k.lock = nil
			return false, err
		}
		return true, nil
	}

	// State == "disengaging" or legacy v1 journal: finish cleanup and remove journal.
	defer lock.Close()
	var errs []error
	if len(j.Routes) > 0 {
		remaining, rerr := removeRoutesBestEffort(k.backend, j.Routes)
		if rerr != nil {
			errs = append(errs, rerr)
		}
		if len(remaining) > 0 {
			updated := &KillSwitchJournal{
				Version:         killSwitchJournalVersion,
				State:           KillSwitchStateDisengaging,
				CreatedAt:       j.CreatedAt,
				Routes:          remaining,
				Firewall:        j.Firewall,
				BypassEndpoints: j.BypassEndpoints,
			}
			if werr := writeKillSwitchJournal(jPath, updated); werr != nil {
				errs = append(errs, fmt.Errorf("platform: update kill switch journal %s: %w", jPath, werr))
			}
			k.active = false
			k.routes = nil
			return false, errors.Join(errs...)
		}
	}
	if fw != nil && (j.Firewall || fw.verifyFirewallActive()) {
		if ferr := fw.removeFirewall(); ferr != nil {
			errs = append(errs, ferr)
			return false, errors.Join(errs...)
		}
	}
	if derr := os.Remove(jPath); derr != nil && !errors.Is(derr, os.ErrNotExist) {
		errs = append(errs, derr)
	}
	k.active = false
	k.armed = false
	k.firewallActive = false
	k.routes = nil
	return false, errors.Join(errs...)
}

func bypassIPsFromKillSwitchJournal(j *KillSwitchJournal) []netip.Addr {
	if j == nil {
		return nil
	}
	var out []netip.Addr
	seen := make(map[netip.Addr]bool)
	add := func(ip netip.Addr) {
		u := ip.Unmap()
		if !u.IsValid() || u.IsLoopback() || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, ep := range j.BypassEndpoints {
		add(ep.IP)
	}
	for _, r := range j.Routes {
		if r.Kind != "bypass" {
			continue
		}
		if pfx, err := netip.ParsePrefix(r.Prefix); err == nil {
			add(pfx.Addr())
		}
	}
	return out
}

// Recover removes any stale Kill Switch routes and firewall table left behind
// by a crashed process using the persisted crash-recovery journal in stateDir.
// If a live process holds the journal lock, Recover is a safe no-op.
func (k *KillSwitch) Recover() error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.stateDir == "" {
		return nil
	}
	jPath := filepath.Join(k.stateDir, killSwitchJournalFilename)
	if _, err := os.Stat(jPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, lerr := acquireFileLock(jPath + ".lock")
	if lerr != nil {
		if errors.Is(lerr, ErrProxyLocked) {
			return nil // Live owner holds active Kill Switch; do not clobber.
		}
		return lerr
	}
	defer lock.Close()

	j, err := readKillSwitchJournal(jPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if k.backend == nil {
		return ErrUnsupported
	}
	var errs []error
	if len(j.Routes) > 0 {
		remaining, rerr := removeRoutesBestEffort(k.backend, j.Routes)
		if rerr != nil {
			errs = append(errs, rerr)
		}
		if len(remaining) > 0 {
			updated := &KillSwitchJournal{
				Version:         killSwitchJournalVersion,
				State:           KillSwitchStateDisengaging,
				CreatedAt:       j.CreatedAt,
				Routes:          remaining,
				Firewall:        j.Firewall,
				BypassEndpoints: j.BypassEndpoints,
			}
			if werr := writeKillSwitchJournal(jPath, updated); werr != nil {
				errs = append(errs, fmt.Errorf("platform: update kill switch journal %s: %w", jPath, werr))
			}
			k.active = false
			k.routes = nil
			return errors.Join(errs...)
		}
	}
	if fw := k.fwBackend(); fw != nil && (j.Firewall || fw.verifyFirewallActive()) {
		if ferr := fw.removeFirewall(); ferr != nil {
			errs = append(errs, ferr)
			return errors.Join(errs...)
		}
	}
	if derr := os.Remove(jPath); derr != nil && !errors.Is(derr, os.ErrNotExist) {
		errs = append(errs, derr)
	}
	k.active = false
	k.armed = false
	k.firewallActive = false
	k.routes = nil
	return errors.Join(errs...)
}

// RecoverKillSwitch is a convenience wrapper that recovers any orphaned Kill
// Switch routes recorded in stateDir.
func RecoverKillSwitch(stateDir string) error {
	return NewKillSwitch(stateDir).Recover()
}

// RecoverIncompleteKillSwitch cleans up only interrupted Kill Switch
// disengagements (State == "disengaging") without tearing down an active
// emergency block (State == "active") or an armed TUN block (State == "armed").
// Non-helper processes call this on startup so they never silently open the
// network when a helper died while Kill Switch protection was active.
func RecoverIncompleteKillSwitch(stateDir string) error {
	if stateDir == "" {
		return nil
	}
	jPath := filepath.Join(stateDir, killSwitchJournalFilename)
	if _, err := os.Stat(jPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	lock, lerr := acquireFileLock(jPath + ".lock")
	if lerr != nil {
		if errors.Is(lerr, ErrProxyLocked) {
			return nil
		}
		return lerr
	}
	j, err := readKillSwitchJournal(jPath)
	_ = lock.Close()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if j.State == KillSwitchStateActive || j.State == KillSwitchStateArmed {
		return nil
	}
	return NewKillSwitch(stateDir).Recover()
}

func (k *KillSwitch) saveJournalLocked() error {
	state := KillSwitchStateActive
	if !k.active {
		if k.armed {
			state = KillSwitchStateArmed
		} else {
			state = KillSwitchStateDisengaging
		}
	}
	return k.saveJournalStateLocked(state)
}

func (k *KillSwitch) saveJournalStateLocked(state string) error {
	if k.stateDir == "" {
		return nil
	}
	jPath := filepath.Join(k.stateDir, killSwitchJournalFilename)
	j := &KillSwitchJournal{
		Version:         killSwitchJournalVersion,
		State:           state,
		CreatedAt:       time.Now().UTC(),
		Routes:          slices.Clone(k.routes),
		Firewall:        k.firewallActive,
		TunName:         k.tunName,
		BypassEndpoints: slices.Clone(k.bypassEndpoints),
	}
	return writeKillSwitchJournal(jPath, j)
}

func (k *KillSwitch) removeJournalLocked() error {
	if k.stateDir == "" {
		return nil
	}
	jPath := filepath.Join(k.stateDir, killSwitchJournalFilename)
	err := os.Remove(jPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func writeKillSwitchJournal(path string, j *KillSwitchJournal) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(path), ".killswitch-recovery-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

var (
	reKillSwitchDev    = regexp.MustCompile(`^[a-zA-Z0-9_.: -]+$`)
	reKillSwitchMetric = regexp.MustCompile(`^[0-9]+$`)
)

func validateKillSwitchRoute(r KillSwitchRoute) error {
	if r.Family != "ipv4" && r.Family != "ipv6" {
		return fmt.Errorf("invalid family %q", r.Family)
	}
	if r.Kind != "block" && r.Kind != "bypass" {
		return fmt.Errorf("invalid kind %q", r.Kind)
	}
	pfx, err := netip.ParsePrefix(r.Prefix)
	if err != nil {
		return fmt.Errorf("invalid prefix %q: %w", r.Prefix, err)
	}
	if pfx.Bits() == 0 {
		return fmt.Errorf("refusing zero-length prefix %q", r.Prefix)
	}
	if r.Family == "ipv4" && !pfx.Addr().Is4() {
		return fmt.Errorf("prefix %q does not match family ipv4", r.Prefix)
	}
	if r.Family == "ipv6" && !pfx.Addr().Is6() {
		return fmt.Errorf("prefix %q does not match family ipv6", r.Prefix)
	}
	if r.Gateway != "" {
		gw, err := netip.ParseAddr(r.Gateway)
		if err != nil || gw.Zone() != "" {
			return fmt.Errorf("invalid gateway %q", r.Gateway)
		}
		if r.Family == "ipv4" && !gw.Is4() {
			return fmt.Errorf("gateway %q does not match family ipv4", r.Gateway)
		}
		if r.Family == "ipv6" && !gw.Is6() {
			return fmt.Errorf("gateway %q does not match family ipv6", r.Gateway)
		}
	}
	if r.Dev != "" {
		trimmed := strings.TrimSpace(r.Dev)
		if trimmed == "" || len(r.Dev) > 256 || r.Dev[0] == '-' || trimmed[0] == '-' || !reKillSwitchDev.MatchString(r.Dev) {
			return fmt.Errorf("invalid dev %q", r.Dev)
		}
	}
	if r.Metric != "" && !reKillSwitchMetric.MatchString(r.Metric) {
		return fmt.Errorf("invalid metric %q", r.Metric)
	}
	return nil
}

func readKillSwitchJournal(path string) (*KillSwitchJournal, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("platform: refusing non-regular kill switch journal %s", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var j KillSwitchJournal
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("platform: corrupt kill switch journal %s: %w", path, err)
	}
	if j.Version != killSwitchJournalVersion {
		return nil, fmt.Errorf("platform: unsupported kill switch journal version %d", j.Version)
	}
	for i, r := range j.Routes {
		if err := validateKillSwitchRoute(r); err != nil {
			return nil, fmt.Errorf("platform: invalid kill switch journal route[%d] in %s: %w", i, path, err)
		}
	}
	return &j, nil
}
