package desktopshared

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

var reHex64Arg = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])[0-9a-f]{64}(?:$|[^0-9a-z])`)

// LooksLikeSecretArg detects accidental raw links, JSON configs, or hex keys in
// process arguments. Matching arguments are rejected immediately without ever
// echoing their value.
func LooksLikeSecretArg(arg string) bool {
	s := strings.TrimSpace(arg)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.Contains(lower, "protom://") {
		return true
	}
	if strings.HasPrefix(s, "{") && (strings.Contains(lower, "\"links\"") ||
		strings.Contains(lower, "\"psk\"") ||
		strings.Contains(lower, "\"secret\"") ||
		strings.Contains(lower, "\"dialect_secret\"") ||
		strings.Contains(lower, "\"socks5\"") ||
		strings.Contains(lower, "\"servers\"")) {
		return true
	}
	if reHex64Arg.MatchString(s) {
		return true
	}
	return false
}

type KillSwitchController interface {
	Engage(bypassIPs []netip.Addr) error
	UpdateBypassIPs(ips []netip.Addr) error
	Disengage() error
	Active() bool
}

type tunHelperHostCacheEntry struct {
	ips       []string
	expiresAt time.Time
}

// NewTunHelper shares the same authenticated IPC operations and lease handling
// between an explicitly installed helper and a same-privilege Linux child.
func NewTunHelper(opener func(platform.TunConfig) (platform.TunDevice, error), ks KillSwitchController, logf func(string, ...any)) *tunHelperState {
	h := &tunHelperState{
		opener:     opener,
		killSwitch: ks,
		logf:       logf,
		hostCache:  make(map[string]tunHelperHostCacheEntry),
	}
	if ks != nil && ks.Active() {
		if bp, ok := ks.(interface {
			BypassState() ([]netip.Addr, []platform.BypassEndpoint)
		}); ok {
			h.ksEngageBypass, h.ksEngageEndpoints = bp.BypassState()
		}
	}
	return h
}

// Close explicitly tears down any active TUN and disengages Kill Switch
// (used by explicit cleanup / tests). Process signal termination (SIGTERM)
// MUST call Shutdown instead so active or armed Kill Switch protection
// survives helper restarts.
func (h *tunHelperState) Close() {
	_, _ = h.tunDown()
	h.disengageKillSwitch()
}

// Shutdown handles helper process termination (SIGTERM/SIGINT) WITHOUT opening
// the network when Kill Switch is active or armed:
//   - If a Kill Switch TUN session is active, it engages strict Kill Switch
//     protection before closing TUN and leaves the Kill Switch active on exit.
//   - If Kill Switch is already active (or an emergency TUN is retained), it
//     preserves the protection and releases the journal lock for adoption by a
//     restarted helper.
//   - If a non-Kill-Switch TUN session is active, it tears down TUN cleanly.
func (h *tunHelperState) Shutdown() {
	h.mu.Lock()
	h.closingServer = true
	h.waitClosingLocked()
	ks := h.killSwitch
	if h.dev != nil {
		if h.killSwitchEnabled && ks != nil {
			_, _, _ = h.teardownUnlocked(true)
			if rel, ok := ks.(interface{ ReleaseLockForShutdown() }); ok {
				rel.ReleaseLockForShutdown()
			}
			return
		}
		_, _, _ = h.teardownUnlocked(false)
		return
	}
	ksActive := (ks != nil && ks.Active()) || h.retained != nil || h.retainOnDown
	h.mu.Unlock()
	if ksActive && ks != nil {
		if rel, ok := ks.(interface{ ReleaseLockForShutdown() }); ok {
			rel.ReleaseLockForShutdown()
		}
	}
}

type tunHelperState struct {
	logf          func(string, ...any)
	closingServer bool
	retained      platform.TunDevice
	retainOnDown  bool

	mu                sync.Mutex
	dev               platform.TunDevice
	cfg               platform.TunConfig
	sessionSeq        uint64
	stopLease         func()
	dataPipe          *platform.TunDataPipeServer
	dataPipeCancel    context.CancelFunc
	closing           chan struct{}
	updating          chan struct{}
	killSwitchEnabled bool
	bypassIPs         []netip.Addr
	bypassEndpoints   []platform.BypassEndpoint
	bypassCIDRs       []netip.Prefix
	allowDirectDev    string
	ksEngageBypass    []netip.Addr
	ksEngageEndpoints []platform.BypassEndpoint
	hostCache         map[string]tunHelperHostCacheEntry
	opener            func(platform.TunConfig) (platform.TunDevice, error)
	killSwitch        KillSwitchController
}

func (h *tunHelperState) saveHostCacheLocked(hostIPs map[string][]string) {
	if len(hostIPs) == 0 {
		return
	}
	if h.hostCache == nil {
		h.hostCache = make(map[string]tunHelperHostCacheEntry)
	}
	exp := time.Now().UTC().Add(DefaultHostCacheTTL)
	for host, ips := range hostIPs {
		norm := normalizeCacheHost(host)
		if norm == "" || len(ips) == 0 {
			continue
		}
		var valid []string
		for _, s := range ips {
			if ip, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
				valid = append(valid, ip.Unmap().String())
			}
		}
		if len(valid) > 0 {
			h.hostCache[norm] = tunHelperHostCacheEntry{ips: valid, expiresAt: exp}
		}
	}
}

func (h *tunHelperState) cachedHostsLocked() map[string][]string {
	if len(h.hostCache) == 0 {
		return nil
	}
	now := time.Now().UTC()
	out := make(map[string][]string)
	for host, e := range h.hostCache {
		if !e.expiresAt.After(now) {
			delete(h.hostCache, host)
			continue
		}
		if len(e.ips) > 0 {
			out[host] = slices.Clone(e.ips)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func joinDirectDevs(dev4, dev6 string) string {
	dev4 = strings.TrimSpace(dev4)
	dev6 = strings.TrimSpace(dev6)
	switch {
	case dev4 == "":
		return dev6
	case dev6 == "" || dev6 == dev4:
		return dev4
	default:
		return dev4 + "," + dev6
	}
}

func fillHelperTunEgress(st *HelperTunStatus, dev platform.TunDevice) {
	if st == nil || dev == nil {
		return
	}
	if prov, ok := dev.(platform.PhysicalEgressProvider); ok {
		eg := prov.PhysicalEgress()
		st.PhysDev4 = eg.IPv4Dev
		st.PhysDev6 = eg.IPv6Dev
		st.PhysIfIdx4 = eg.IPv4IfIndex
		st.PhysIfIdx6 = eg.IPv6IfIndex
	}
}

func parseHelperBypassCIDR(raw string) (netip.Prefix, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "/") {
		pfx, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return netip.Prefix{}, err
		}
		addr := pfx.Addr()
		bits := pfx.Bits()
		if addr.Is4In6() {
			if bits < 96 {
				return netip.Prefix{}, fmt.Errorf("IPv4-mapped IPv6 CIDR %q must have prefix length >= 96", raw)
			}
			addr = addr.Unmap()
			bits -= 96
		}
		out := netip.PrefixFrom(addr, bits).Masked()
		if !out.IsValid() {
			return netip.Prefix{}, fmt.Errorf("invalid CIDR %q", raw)
		}
		return out, nil
	}
	trimmed = strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
	ip, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Prefix{}, err
	}
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()), nil
}

func parseHelperBypassIPs(raw []string) ([]netip.Addr, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	ips := make([]netip.Addr, 0, len(raw))
	for _, s := range raw {
		ip, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("invalid bypass_ips entry %q", profiles.SanitizeText(s))
		}
		ips = append(ips, ip.Unmap())
	}
	return ips, nil
}

func parseHelperBypassEndpoints(raw []platform.BypassEndpoint) ([]platform.BypassEndpoint, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]platform.BypassEndpoint, 0, len(raw))
	for _, ep := range raw {
		if !ep.IP.IsValid() {
			return nil, fmt.Errorf("invalid bypass_endpoints IP")
		}
		ep.IP = ep.IP.Unmap()
		proto := strings.ToLower(strings.TrimSpace(ep.Proto))
		if proto != "" && proto != "tcp" && proto != "udp" {
			return nil, fmt.Errorf("invalid bypass_endpoints proto %q", profiles.SanitizeText(ep.Proto))
		}
		ep.Proto = proto
		out = append(out, ep)
	}
	return out, nil
}

func (h *tunHelperState) waitClosingLocked() {
	for h.closing != nil || h.updating != nil {
		ch := h.closing
		if ch == nil {
			ch = h.updating
		}
		h.mu.Unlock()
		<-ch
		h.mu.Lock()
	}
}

func (h *tunHelperState) Handle(_ context.Context, _ platform.IPCPeer, req platform.IPCRequest) (any, error) {
	switch req.Op {
	case platform.IPCOpTunUp:
		return h.tunUp(req.Params)
	case platform.IPCOpTunDown:
		return h.tunDown()
	case platform.IPCOpTunStatus:
		return h.tunStatus(), nil
	case platform.IPCOpTunUpdateBypass:
		return h.tunUpdateBypass(req.Params)
	case platform.IPCOpTunKillSwitch:
		return h.tunKillSwitch(req.Params)
	default:
		// Minimal privileged helper strictly forbids all operations outside
		// tun.up, tun.down, tun.status, tun.update_bypass, and tun.kill_switch.
		return nil, fmt.Errorf("%w: %q", platform.ErrIPCUnknownOp, req.Op)
	}
}

func (h *tunHelperState) tunUp(rawParams json.RawMessage) (any, error) {
	var p HelperTunUpParams
	if len(bytes.TrimSpace(rawParams)) > 0 {
		if LooksLikeSecretArg(string(rawParams)) {
			return nil, errors.New("helper refuses secret or link material in tun.up parameters")
		}
		dec := json.NewDecoder(bytes.NewReader(rawParams))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("invalid tun.up parameters: %s", profiles.RedactError(err))
		}
		if dec.More() {
			return nil, errors.New("unexpected trailing JSON in tun.up parameters")
		}
	}

	cfg := platform.DefaultTunConfig()
	if strings.TrimSpace(p.Name) != "" {
		cfg.Name = strings.TrimSpace(p.Name)
	}
	if p.MTU != 0 {
		cfg.MTU = p.MTU
	}
	if strings.TrimSpace(p.IPv4CIDR) != "" {
		cfg.IPv4CIDR = strings.TrimSpace(p.IPv4CIDR)
	}
	if strings.TrimSpace(p.IPv6CIDR) != "" {
		cfg.IPv6CIDR = strings.TrimSpace(p.IPv6CIDR)
	}
	if len(p.DNSServers) > 0 {
		cfg.DNSServers = p.DNSServers
	}
	if p.RouteDefault != nil {
		cfg.RouteDefault = *p.RouteDefault
	}
	// Security: never allow an untrusted IPC client to specify a DLL path or
	// digest for the privileged helper to LoadLibrary. Resolve wintun.dll
	// strictly from the helper's own protected installation directory.
	if strings.TrimSpace(p.WintunDLLDir) != "" || strings.TrimSpace(p.WintunSHA256) != "" {
		return nil, errors.New("helper refuses client-supplied wintun_dll_dir or wintun_sha256")
	}
	if dllPath, rerr := platform.ResolveWintunDLLPath(""); rerr == nil {
		cfg.WintunDLLDir = dllPath
	}

	bypassIPs, err := parseHelperBypassIPs(p.BypassIPs)
	if err != nil {
		return nil, err
	}
	cfg.BypassIPs = bypassIPs
	endpoints, err := parseHelperBypassEndpoints(p.BypassEndpoints)
	if err != nil {
		return nil, err
	}
	cfg.BypassEndpoints = endpoints
	for _, s := range p.BypassCIDRs {
		if strings.TrimSpace(s) == "" {
			continue
		}
		pfx, err := parseHelperBypassCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("invalid bypass_cidrs entry %q", profiles.SanitizeText(s))
		}
		cfg.BypassCIDRs = append(cfg.BypassCIDRs, pfx)
	}
	cfg.AllowDirectBypass = p.AllowDirectBypass

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.waitClosingLocked()
	defer h.mu.Unlock()
	if h.closingServer {
		return nil, errors.New("TUN helper is shutting down")
	}
	if h.retained != nil {
		return nil, errors.New("emergency TUN block active: release Kill Switch before reconnecting")
	}
	if h.dev != nil {
		return nil, errors.New("helper TUN device is already active")
	}
	if err := platform.PreflightTun(cfg); err != nil {
		return nil, err
	}
	// Install an initial deny filter before the opener can touch routes or DNS.
	// Reconnects retain the existing emergency block until the final transition.
	var undoGuard func() error
	defer func() {
		if undoGuard != nil {
			if e := undoGuard(); e != nil {
				h.warn("rollback initial TUN guard: %v", e)
			}
		}
	}()
	if p.KillSwitch {
		if guard, ok := h.killSwitch.(interface{ PrepareTunFirewall() (func() error, error) }); ok {
			var err error
			undoGuard, err = guard.PrepareTunFirewall()
			if err != nil {
				return nil, fmt.Errorf("prepare TUN firewall: %w", err)
			}
		}
	}
	// In strict mode the user-space split matcher selects every direct flow.
	// A system-wide CIDR exception would survive the death of both processes.
	cfg.StrictEgress = runtime.GOOS == "linux" && p.KillSwitch
	markedSplit := cfg.StrictEgress && (cfg.AllowDirectBypass || len(cfg.BypassCIDRs) > 0)
	if markedSplit {
		cfg.AllowDirectBypass = true
		cfg.BypassCIDRs = nil
	}
	dev, err := h.opener(cfg)
	if err != nil {
		return nil, err
	}
	h.sessionSeq++
	seq := h.sessionSeq

	status := HelperTunStatus{
		Active:   true,
		Name:     dev.Name(),
		MTU:      dev.MTU(),
		IPv4CIDR: cfg.IPv4CIDR,
	}
	fillHelperTunEgress(&status, dev)

	allowDirectDev := ""
	if cfg.AllowDirectBypass {
		allowDirectDev = joinDirectDevs(status.PhysDev4, status.PhysDev6)
	}

	transitionKillSwitchForTun := func() (retain bool, reinstallBypass []netip.Addr, err error) {
		if h.killSwitch == nil {
			return false, nil, nil
		}
		prevBypass := slices.Clone(h.ksEngageBypass)
		prevEndpoints := slices.Clone(h.ksEngageEndpoints)
		if p.KillSwitch {
			if armer, ok := h.killSwitch.(interface {
				ArmForTun(tunName string, endpoints []platform.BypassEndpoint, fallbackIPs []netip.Addr, allowCIDRs []netip.Prefix, allowDirectDev string) error
			}); ok {
				wasActive := h.killSwitch.Active()
				if aerr := armer.ArmForTun(dev.Name(), cfg.BypassEndpoints, cfg.BypassIPs, cfg.BypassCIDRs, allowDirectDev); aerr != nil {
					if wasActive && !h.killSwitch.Active() {
						h.ksEngageBypass = nil
						h.ksEngageEndpoints = nil
						return true, nil, aerr
					}
					return false, nil, aerr
				}
				h.ksEngageBypass = nil
				h.ksEngageEndpoints = nil
				if wasActive && len(cfg.BypassIPs) > 0 {
					var uerr error
					if updEp, ok := dev.(interface {
						UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint) error
					}); ok {
						uerr = updEp.UpdateBypassEndpoints(cfg.BypassIPs, cfg.BypassEndpoints)
					} else if upd, ok := dev.(platform.BypassRouteUpdater); ok {
						uerr = upd.UpdateBypassIPs(cfg.BypassIPs)
					}
					if uerr != nil {
						if rerr := h.engageWithEndpoints(h.killSwitch, prevBypass, prevEndpoints); rerr != nil {
							return true, nil, fmt.Errorf("reinstall TUN bypass routes after kill switch transition: %w (re-engage kill switch failed: %v)", uerr, rerr)
						}
						h.ksEngageBypass = slices.Clone(prevBypass)
						h.ksEngageEndpoints = slices.Clone(prevEndpoints)
						return false, prevBypass, fmt.Errorf("reinstall TUN bypass routes after kill switch transition: %w", uerr)
					}
				}
				return false, nil, nil
			}
		}

		if !h.killSwitch.Active() {
			if !p.KillSwitch {
				if disarmer, ok := h.killSwitch.(interface{ Disarm() error }); ok {
					_ = disarmer.Disarm()
				}
			}
			return false, nil, nil
		}
		if derr := h.killSwitch.Disengage(); derr != nil {
			if !h.killSwitch.Active() {
				// Partial disengage broke Kill Switch blocking and could not restore it;
				// retain the open TUN fail-closed until explicit release.
				h.ksEngageBypass = nil
				h.ksEngageEndpoints = nil
				return true, nil, derr
			}
			return false, nil, derr
		}
		h.ksEngageBypass = nil
		h.ksEngageEndpoints = nil
		// Direction B (KillSwitch -> Reconnect -> TUN): KillSwitch.Disengage()
		// deleted KillSwitch's copy of <serverIP>/32 (/128). Immediately
		// reinstall them on dev so TUN owns them before tun.up returns.
		if upd, ok := dev.(platform.BypassRouteUpdater); ok && len(cfg.BypassIPs) > 0 {
			if uerr := upd.UpdateBypassIPs(cfg.BypassIPs); uerr != nil {
				// Fail closed on reconnect abort: restore Kill Switch before caller closes dev.
				if rerr := h.engageWithEndpoints(h.killSwitch, prevBypass, prevEndpoints); rerr != nil {
					return true, nil, fmt.Errorf("reinstall TUN bypass routes after kill switch disengage: %w (re-engage kill switch failed: %v)", uerr, rerr)
				}
				h.ksEngageBypass = slices.Clone(prevBypass)
				h.ksEngageEndpoints = slices.Clone(prevEndpoints)
				return false, prevBypass, fmt.Errorf("reinstall TUN bypass routes after kill switch disengage: %w", uerr)
			}
		}
		return false, nil, nil
	}

	cleanupFailedTunUpLocked := func(retain bool, reinstallBypass []netip.Addr) {
		if retain {
			h.retainDevLocked(dev)
			return
		}
		if cerr := dev.Close(); cerr != nil {
			h.warn("close TUN after failed tun.up: %v", cerr)
		}
		if len(reinstallBypass) > 0 && h.killSwitch != nil && h.killSwitch.Active() {
			if berr := h.killSwitch.UpdateBypassIPs(reinstallBypass); berr != nil {
				h.warn("update Kill Switch bypass routes after failed tun.up: %v", berr)
			}
		}
	}

	commitSessionLocked := func(stopLease func(), pipeSrv *platform.TunDataPipeServer, pipeCancel context.CancelFunc) {
		undoGuard = nil
		h.dev = dev
		h.cfg = cfg
		h.stopLease = stopLease
		h.dataPipe = pipeSrv
		h.dataPipeCancel = pipeCancel
		h.killSwitchEnabled = p.KillSwitch
		h.bypassIPs = slices.Clone(cfg.BypassIPs)
		h.bypassEndpoints = slices.Clone(cfg.BypassEndpoints)
		h.bypassCIDRs = slices.Clone(cfg.BypassCIDRs)
		h.allowDirectDev = allowDirectDev
		h.saveHostCacheLocked(p.HostIPs)
	}

	if platform.SupportsIPCFDPassing() {
		if fdProv, ok := dev.(platform.TunFDProvider); ok {
			dupFD, derr := fdProv.DupFD()
			if derr != nil {
				_ = dev.Close()
				return nil, fmt.Errorf("duplicate helper TUN descriptor: %w", derr)
			}
			serverLeaseFD, clientLeaseFD, lerr := platform.NewLeasePair()
			if lerr != nil {
				_ = platform.CloseFD(dupFD)
				_ = dev.Close()
				return nil, fmt.Errorf("create helper lease socketpair: %w", lerr)
			}
			stopLease := platform.WatchLeaseEOF(serverLeaseFD, func() {
				_, _ = h.tunCrashForSession(seq)
			})
			fds := []int{dupFD, clientLeaseFD}
			if markedSplit {
				markerFD, stopMarker, err := platform.StartDirectMarker()
				if err != nil {
					stopLease()
					CloseRawFDs(fds)
					_ = dev.Close()
					return nil, fmt.Errorf("create split socket channel: %w", err)
				}
				stopWatch := stopLease
				stopLease = func() { stopMarker(); stopWatch() }
				fds = append(fds, markerFD)
			}
			// Replace the initial guard with the session's scoped permissions.
			if retain, reinstallBypass, kerr := transitionKillSwitchForTun(); kerr != nil {
				stopLease()
				CloseRawFDs(fds)
				cleanupFailedTunUpLocked(retain, reinstallBypass)
				return nil, fmt.Errorf("disengage helper kill switch after tun.up: %w", kerr)
			}
			commitSessionLocked(stopLease, nil, nil)
			return platform.IPCResultWithFD{
				Result:         status,
				FDs:            fds,
				CloseAfterSend: true,
			}, nil
		}
		// Fallback for non-FD test stub devices on Unix.
		if retain, reinstallBypass, kerr := transitionKillSwitchForTun(); kerr != nil {
			cleanupFailedTunUpLocked(retain, reinstallBypass)
			return nil, fmt.Errorf("disengage helper kill switch after tun.up: %w", kerr)
		}
		commitSessionLocked(nil, nil, nil)
		return status, nil
	}

	// Windows (platforms without SCM_RIGHTS FD passing): expose a per-session
	// authenticated Named Pipe data channel whose unexpected EOF triggers crash handling.
	pipeName, perr := platform.DefaultIPCEndpoint(fmt.Sprintf("tun-data-%d-%d", os.Getpid(), seq))
	if perr != nil {
		_ = dev.Close()
		return nil, fmt.Errorf("resolve helper data pipe path: %w", perr)
	}
	pipeCtx, pipeCancel := context.WithCancel(context.Background())
	pipeSrv, serr := platform.StartTunDataPipe(pipeCtx, pipeName, dev, func() bool {
		_, keepOpen, _ := h.tunCrashForSessionRetain(seq)
		return keepOpen
	})
	if serr != nil {
		pipeCancel()
		_ = dev.Close()
		return nil, fmt.Errorf("start helper TUN data pipe: %w", serr)
	}
	if retain, reinstallBypass, kerr := transitionKillSwitchForTun(); kerr != nil {
		if retain {
			_ = pipeSrv.CloseKeepDevice()
		} else {
			_ = pipeSrv.Close()
		}
		pipeCancel()
		cleanupFailedTunUpLocked(retain, reinstallBypass)
		return nil, fmt.Errorf("disengage helper kill switch after tun.up: %w", kerr)
	}
	commitSessionLocked(nil, pipeSrv, pipeCancel)
	status.DataPipe = pipeSrv.PipeName()
	return status, nil
}

// tunCrashForSession handles unexpected client death (Unix lease EOF or Windows
// data pipe disconnect without prior explicit tun.down).
func (h *tunHelperState) tunCrashForSession(seq uint64) (any, error) {
	res, _, err := h.tunCrashForSessionRetain(seq)
	return res, err
}

func (h *tunHelperState) tunCrashForSessionRetain(seq uint64) (any, bool, error) {
	h.mu.Lock()
	if h.sessionSeq != seq || h.dev == nil {
		h.mu.Unlock()
		return HelperTunStatus{Active: false}, false, nil
	}
	return h.teardownUnlocked(true)
}

// tunDown handles explicit graceful disconnect over IPC (never engages Kill Switch).
func (h *tunHelperState) tunDown() (any, error) {
	h.mu.Lock()
	if h.dev == nil {
		h.waitClosingLocked()
		h.mu.Unlock()
		return HelperTunStatus{Active: false}, nil
	}
	res, _, err := h.teardownUnlocked(false)
	return res, err
}

// teardownUnlocked expects h.mu to be held by the caller and releases it before
// engaging Kill Switch (on unexpected crash) and closing lease, pipe server,
// and TUN device. The second return value reports whether dev was retained as
// an emergency block and must remain open.
func (h *tunHelperState) teardownUnlocked(unexpectedCrash bool) (any, bool, error) {
	dev := h.dev
	stopLease := h.stopLease
	pipeSrv := h.dataPipe
	pipeCancel := h.dataPipeCancel
	ks := h.killSwitch
	engageKS := unexpectedCrash && h.killSwitchEnabled && ks != nil
	retain := h.retainOnDown
	h.retainOnDown = false
	bypassIPs := slices.Clone(h.bypassIPs)
	bypassEndpoints := slices.Clone(h.bypassEndpoints)
	ksEngageBypass := slices.Clone(h.ksEngageBypass)
	ksEngageEndpoints := slices.Clone(h.ksEngageEndpoints)

	done := make(chan struct{})
	h.closing = done
	h.dev = nil
	h.cfg = platform.TunConfig{}
	h.stopLease = nil
	h.dataPipe = nil
	h.dataPipeCancel = nil
	h.killSwitchEnabled = false
	h.bypassIPs = nil
	h.bypassEndpoints = nil
	h.bypassCIDRs = nil
	h.allowDirectDev = ""
	h.ksEngageBypass = nil
	h.ksEngageEndpoints = nil
	h.mu.Unlock()

	defer func() {
		close(done)
		h.mu.Lock()
		if h.closing == done {
			h.closing = nil
		}
		h.mu.Unlock()
	}()

	// On unexpected client death with Kill Switch armed: install Kill Switch
	// strict firewall + blackhole routes FIRST (strictly BEFORE removing TUN
	// routes/device) so there is zero traffic leak window, and keep Kill Switch engaged.
	ksEngaged := false
	if engageKS {
		if h.engageWithEndpoints(ks, bypassIPs, bypassEndpoints) != nil {
			retain = true
		} else {
			ksEngaged = true
		}
	}
	if stopLease != nil {
		stopLease()
	}
	if pipeSrv != nil && !unexpectedCrash {
		if retain {
			_ = pipeSrv.CloseKeepDevice()
		} else {
			_ = pipeSrv.Close()
		}
	}
	if pipeCancel != nil {
		pipeCancel()
	}
	if dev != nil && retain {
		// With no usable blocking routes, the helper's open descriptor keeps
		// traffic pointing at an unread TUN until explicit release.
		if blocker, ok := dev.(interface{ DropBypassRoutes() error }); ok {
			if err := blocker.DropBypassRoutes(); err != nil {
				h.warn("remove bypass routes: %v", err)
			}
		}
		h.mu.Lock()
		h.retained = dev
		h.mu.Unlock()
		return HelperTunStatus{Active: false}, true, nil
	} else if dev != nil {
		closeErr := dev.Close()
		if closeErr != nil {
			h.warn("close TUN: %v", closeErr)
		}
		if ksEngaged {
			if len(bypassIPs) > 0 {
				if err := ks.UpdateBypassIPs(bypassIPs); err != nil {
					h.warn("update Kill Switch bypass routes after TUN close: %v", err)
				}
			}
			h.mu.Lock()
			if h.killSwitch == ks && ks.Active() {
				h.ksEngageBypass = slices.Clone(bypassIPs)
				h.ksEngageEndpoints = slices.Clone(bypassEndpoints)
			}
			h.mu.Unlock()
		} else if !unexpectedCrash && ks != nil && ks.Active() {
			if len(ksEngageBypass) > 0 {
				if err := ks.UpdateBypassIPs(ksEngageBypass); err != nil {
					h.warn("update Kill Switch bypass routes after TUN down: %v", err)
				}
			}
			h.mu.Lock()
			if h.killSwitch == ks && ks.Active() {
				h.ksEngageBypass = slices.Clone(ksEngageBypass)
				h.ksEngageEndpoints = slices.Clone(ksEngageEndpoints)
			}
			h.mu.Unlock()
		} else if !unexpectedCrash && ks != nil && !ks.Active() {
			// Explicit graceful tun.down disarms any armed TUN egress firewall.
			if disarmer, ok := ks.(interface{ Disarm() error }); ok {
				if derr := disarmer.Disarm(); derr != nil {
					h.warn("disarm Kill Switch firewall on tun.down: %v", derr)
				}
			}
		}
		if closeErr != nil {
			return nil, false, closeErr
		}
	}
	return HelperTunStatus{Active: false}, false, nil
}

func (h *tunHelperState) tunUpdateBypass(rawParams json.RawMessage) (any, error) {
	if LooksLikeSecretArg(string(rawParams)) {
		return nil, errors.New("helper refuses secret or link material in tun.update_bypass parameters")
	}
	var p HelperBypassUpdateParams
	if len(bytes.TrimSpace(rawParams)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(rawParams))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("invalid tun.update_bypass parameters: %s", profiles.RedactError(err))
		}
		if dec.More() {
			return nil, errors.New("unexpected trailing JSON in tun.update_bypass parameters")
		}
	}

	ips, err := parseHelperBypassIPs(p.BypassIPs)
	if err != nil {
		return nil, err
	}
	endpoints, err := parseHelperBypassEndpoints(p.BypassEndpoints)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.waitClosingLocked()
	if h.closingServer {
		h.mu.Unlock()
		return nil, errors.New("TUN helper is shutting down")
	}
	dev := h.dev
	if dev == nil {
		h.mu.Unlock()
		return nil, errors.New("helper TUN device is not active")
	}
	updDone := make(chan struct{})
	h.updating = updDone
	ks := h.killSwitch
	tunName := dev.Name()
	bypassCIDRs := slices.Clone(h.bypassCIDRs)
	allowDirect := h.cfg.AllowDirectBypass
	h.bypassIPs = slices.Clone(ips)
	if len(endpoints) > 0 {
		h.bypassEndpoints = slices.Clone(endpoints)
	}
	h.saveHostCacheLocked(p.HostIPs)
	curEndpoints := slices.Clone(h.bypassEndpoints)
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		if h.updating == updDone {
			h.updating = nil
		}
		h.mu.Unlock()
		close(updDone)
	}()
	if updEp, ok := dev.(interface {
		UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint) error
	}); ok && len(curEndpoints) > 0 {
		if err := updEp.UpdateBypassEndpoints(ips, curEndpoints); err != nil {
			return nil, err
		}
	} else if upd, ok := dev.(platform.BypassRouteUpdater); ok {
		if err := upd.UpdateBypassIPs(ips); err != nil {
			return nil, err
		}
	}

	res := HelperBypassUpdateResult{Updated: true, Count: len(ips)}
	allowDirectDev := ""
	if prov, ok := dev.(platform.PhysicalEgressProvider); ok {
		eg := prov.PhysicalEgress()
		res.PhysDev4 = eg.IPv4Dev
		res.PhysDev6 = eg.IPv6Dev
		res.PhysIfIdx4 = eg.IPv4IfIndex
		res.PhysIfIdx6 = eg.IPv6IfIndex
		if allowDirect {
			allowDirectDev = joinDirectDevs(eg.IPv4Dev, eg.IPv6Dev)
		}
	}

	if ks != nil {
		if updKS, ok := ks.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint, string, []netip.Prefix, string) error
		}); ok {
			if err := updKS.UpdateBypassEndpoints(ips, curEndpoints, tunName, bypassCIDRs, allowDirectDev); err != nil {
				return nil, err
			}
		} else if ks.Active() {
			if err := ks.UpdateBypassIPs(ips); err != nil {
				return nil, err
			}
		}
		h.mu.Lock()
		if h.killSwitch == ks && ks.Active() {
			h.ksEngageBypass = slices.Clone(ips)
			h.ksEngageEndpoints = slices.Clone(curEndpoints)
		}
		h.allowDirectDev = allowDirectDev
		h.mu.Unlock()
	}
	return res, nil
}

func (h *tunHelperState) warn(format string, args ...any) {
	if h.logf != nil {
		h.logf(format, args...)
	}
}

func (h *tunHelperState) engage(ks KillSwitchController, ips []netip.Addr) error {
	return h.engageWithEndpoints(ks, ips, nil)
}

func (h *tunHelperState) engageWithEndpoints(ks KillSwitchController, ips []netip.Addr, endpoints []platform.BypassEndpoint) error {
	var err error
	for attempt := 1; attempt <= 2; attempt++ {
		if engEp, ok := ks.(interface {
			EngageWithEndpoints([]netip.Addr, []platform.BypassEndpoint) error
		}); ok && len(endpoints) > 0 {
			err = engEp.EngageWithEndpoints(ips, endpoints)
		} else {
			err = ks.Engage(ips)
		}
		if err == nil {
			return nil
		}
		h.warn("Kill Switch attempt %d failed: %v", attempt, err)
		if attempt == 1 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if fallback, ok := ks.(interface{ EngageFallback([]netip.Addr) error }); ok {
		if err = fallback.EngageFallback(ips); err == nil {
			h.warn("Kill Switch using fallback routes")
			return nil
		}
	}
	h.warn("Kill Switch routing failed, retaining TUN until explicit release: %v", err)
	return err
}

func (h *tunHelperState) tunKillSwitch(rawParams json.RawMessage) (any, error) {
	if LooksLikeSecretArg(string(rawParams)) {
		return nil, errors.New("helper refuses secret or link material in tun.kill_switch parameters")
	}
	var p HelperKillSwitchParams
	if len(bytes.TrimSpace(rawParams)) == 0 {
		return nil, errors.New("tun.kill_switch requires parameters with action")
	}
	dec := json.NewDecoder(bytes.NewReader(rawParams))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("invalid tun.kill_switch parameters: %s", profiles.RedactError(err))
	}
	if dec.More() {
		return nil, errors.New("unexpected trailing JSON in tun.kill_switch parameters")
	}

	ips, err := parseHelperBypassIPs(p.BypassIPs)
	if err != nil {
		return nil, err
	}

	endpoints, err := parseHelperBypassEndpoints(p.BypassEndpoints)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.waitClosingLocked()
	defer h.mu.Unlock()
	ks := h.killSwitch
	if ks == nil {
		return nil, platform.ErrUnsupported
	}

	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case "engage":
		if h.closingServer {
			return nil, errors.New("TUN helper is shutting down")
		}
		if len(endpoints) == 0 {
			endpoints = slices.Clone(h.bypassEndpoints)
		}
		if err := h.engageWithEndpoints(ks, ips, endpoints); err != nil {
			if h.dev == nil {
				return nil, err
			}
			h.retainOnDown = true
		} else {
			h.retainOnDown = false
			h.ksEngageBypass = slices.Clone(ips)
			h.ksEngageEndpoints = slices.Clone(endpoints)
		}
	case "disengage":
		// tun.up has already exchanged the outage block for the new session
		// firewall. A late release of the old block must not disarm that TUN.
		if h.dev != nil && h.killSwitchEnabled && !ks.Active() && !h.retainOnDown {
			break
		}
		if err := h.releaseLocked(); err != nil {
			return nil, err
		}
	case "update_bypass":
		if updEp, ok := ks.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint, string, []netip.Prefix, string) error
		}); ok && len(endpoints) > 0 {
			if err := updEp.UpdateBypassEndpoints(ips, endpoints, "", nil, ""); err != nil {
				return nil, err
			}
		} else if err := ks.UpdateBypassIPs(ips); err != nil {
			return nil, err
		}
		if ks.Active() {
			h.ksEngageBypass = slices.Clone(ips)
			if len(endpoints) > 0 {
				h.ksEngageEndpoints = slices.Clone(endpoints)
			}
		}
	case "status":
	default:
		return nil, fmt.Errorf("invalid tun.kill_switch action %q (must be engage, disengage, update_bypass, or status)", profiles.SanitizeText(p.Action))
	}

	return HelperKillSwitchStatus{
		Active:      ks.Active() || h.retained != nil || h.retainOnDown,
		CachedHosts: h.cachedHostsLocked(),
	}, nil
}

func killSwitchHasState(ks KillSwitchController) bool {
	if ks == nil {
		return false
	}
	if ks.Active() {
		return true
	}
	if hfw, ok := ks.(interface{ HasFirewallOrRoutes() bool }); ok {
		return hfw.HasFirewallOrRoutes()
	}
	if rp, ok := ks.(interface {
		Routes() []platform.KillSwitchRoute
	}); ok {
		return len(rp.Routes()) > 0
	}
	return false
}

func (h *tunHelperState) retainDevLocked(dev platform.TunDevice) {
	if dev == nil {
		return
	}
	if blocker, ok := dev.(interface{ DropBypassRoutes() error }); ok {
		if err := blocker.DropBypassRoutes(); err != nil {
			h.warn("remove bypass routes: %v", err)
		}
	}
	h.retained = dev
}

func (h *tunHelperState) releaseLocked() error {
	h.retainOnDown = false
	if killSwitchHasState(h.killSwitch) {
		if err := h.killSwitch.Disengage(); err != nil {
			if !h.killSwitch.Active() {
				h.ksEngageBypass = nil
				h.ksEngageEndpoints = nil
			}
			return err
		}
	}
	h.ksEngageBypass = nil
	h.ksEngageEndpoints = nil
	if h.retained != nil {
		dev := h.retained
		h.retained = nil
		return dev.Close()
	}
	return nil
}

func (h *tunHelperState) disengageKillSwitch() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.releaseLocked(); err != nil {
		h.warn("release Kill Switch: %v", err)
	}
}

func (h *tunHelperState) tunStatus() HelperTunStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dev == nil {
		return HelperTunStatus{Active: false}
	}
	st := HelperTunStatus{
		Active:   true,
		Name:     h.dev.Name(),
		MTU:      h.dev.MTU(),
		IPv4CIDR: h.cfg.IPv4CIDR,
	}
	fillHelperTunEgress(&st, h.dev)
	if h.dataPipe != nil {
		st.DataPipe = h.dataPipe.PipeName()
	}
	return st
}
