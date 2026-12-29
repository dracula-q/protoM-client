package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/desktopshared"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/tunnel"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
)

const (
	stopTimeoutDefault = 10 * time.Second
	ipcCallTimeout     = 15 * time.Second
)

func collectProfileSecrets(cfg *config.Client) []string {
	if cfg == nil || cfg.SOCKS5Auth == nil {
		return nil
	}
	var out []string
	if cfg.SOCKS5Auth.Password != "" {
		out = append(out, cfg.SOCKS5Auth.Password)
	}
	return out
}

func redactSnapshot(snap core.Snapshot, extraSecrets ...string) core.Snapshot {
	snap.ProfileName = profiles.SanitizeWithSecrets(snap.ProfileName, extraSecrets...)
	snap.LastError = profiles.SanitizeWithSecrets(snap.LastError, extraSecrets...)
	if len(snap.Servers) > 0 {
		cp := make([]core.ServerSnapshot, len(snap.Servers))
		for i, s := range snap.Servers {
			s.Name = profiles.SanitizeWithSecrets(s.Name, extraSecrets...)
			s.Address = profiles.SanitizeWithSecrets(s.Address, extraSecrets...)
			cp[i] = s
		}
		snap.Servers = cp
	}
	return snap
}

func parseCSVList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func settingsToCoreSplitTunnel(s settings.SplitTunnelSettings) core.SplitTunnelConfig {
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	switch mode {
	case "", settings.SplitTunnelDisabled, settings.SplitTunnelOff:
		mode = string(core.SplitTunnelDisabled)
	case settings.SplitTunnelExclude, settings.SplitTunnelBypass:
		mode = string(core.SplitTunnelExclude)
	case settings.SplitTunnelInclude, settings.SplitTunnelOnly:
		mode = string(core.SplitTunnelInclude)
	}
	return core.SplitTunnelConfig{
		Mode:    core.SplitTunnelMode(mode),
		Domains: slices.Clone(s.Domains),
		CIDRs:   slices.Clone(s.CIDRs),
		Apps:    slices.Clone(s.Apps),
	}
}

type desktopProxyHook struct {
	mgr    *platform.ProxyManager
	notice func(string)
}

func (h *desktopProxyHook) Apply(_ context.Context, httpAddr, socksAddr string) error {
	target, err := platform.ManualProxyState(httpAddr, socksAddr, platform.DefaultProxyBypass)
	if err != nil {
		return err
	}
	return h.mgr.Apply(target)
}

func (h *desktopProxyHook) Restore(_ context.Context) error {
	err := h.mgr.Restore()
	if errors.Is(err, platform.ErrProxyConflict) {
		// User changed OS proxy settings externally while protoM was active;
		// ProxyManager preserved the user's newer choice and removed the journal.
		if h.notice != nil {
			h.notice("system proxy modified externally; preserved user settings")
		}
		return nil
	}
	return err
}

type desktopTunOptions struct {
	Name          string
	CIDR          string
	DNS           string
	MTU           int
	WintunPath    string
	HelperIPCPath string

	IPv6Policy     tunnel.IPv6Policy
	OpenTun        func(platform.TunConfig) (platform.TunDevice, error)
	Notice         func(string)
	BypassIPs      []netip.Addr
	AddrCache      *serverAddrCache
	KillSwitchHook core.KillSwitchHook
}

type desktopTunHook struct {
	opts desktopTunOptions
}

type desktopManagedTunSession struct {
	core.TunSession
	cancelWatch context.CancelFunc
	watchDone   chan struct{}
	addrCache   *serverAddrCache

	closeOnce sync.Once
	closeErr  error
}

func (s *desktopManagedTunSession) Close() error {
	s.closeOnce.Do(func() {
		if s.cancelWatch != nil {
			s.cancelWatch()
		}
		if s.watchDone != nil {
			<-s.watchDone
		}
		if s.addrCache != nil {
			s.addrCache.SetBypassDetailsUpdater(nil)
			s.addrCache.SetBypassUpdater(nil)
			s.addrCache.SetTunActive(false)
		}
		s.closeErr = s.TunSession.Close()

	})
	return s.closeErr
}

func buildTunConfig(opts desktopTunOptions) (platform.TunConfig, netip.Addr, error) {
	cfg := platform.DefaultTunConfig()
	if strings.TrimSpace(opts.Name) != "" {
		cfg.Name = strings.TrimSpace(opts.Name)
	}
	if strings.TrimSpace(opts.CIDR) != "" {
		cfg.IPv4CIDR = strings.TrimSpace(opts.CIDR)
	}
	if opts.MTU > 0 {
		cfg.MTU = opts.MTU
	}
	dnsStr := strings.TrimSpace(opts.DNS)
	if dnsStr == "" {
		dnsStr = platform.DefaultTunDNSIP
	}
	dnsAddr, err := netip.ParseAddr(dnsStr)
	if err != nil {
		return platform.TunConfig{}, netip.Addr{}, fmt.Errorf("invalid --tun-dns IP %q: %w", dnsStr, err)
	}
	cfg.DNSServers = []string{dnsAddr.String()}
	if opts.AddrCache != nil {
		cfg.BypassIPs = opts.AddrCache.BypassIPs()
		cfg.BypassEndpoints = opts.AddrCache.BypassEndpoints()
	} else {
		cfg.BypassIPs = opts.BypassIPs
	}

	if dllPath, rerr := platform.ResolveWintunDLLPath(opts.WintunPath); rerr == nil {
		cfg.WintunDLLDir = dllPath
	} else if trimmed := strings.TrimSpace(opts.WintunPath); trimmed != "" {
		cfg.WintunDLLDir = trimmed
	}
	return cfg, dnsAddr, nil
}

type countingTunDevice struct {
	platform.TunDevice
	onPayload func(tx, rx int64)
}

func (d *countingTunDevice) ReadPacket(buf []byte) (int, error) {
	n, err := d.TunDevice.ReadPacket(buf)
	if n > 0 && d.onPayload != nil {
		d.onPayload(int64(n), 0)
	}
	return n, err
}

func (d *countingTunDevice) WritePacket(pkt []byte) (int, error) {
	n, err := d.TunDevice.WritePacket(pkt)
	if n > 0 && d.onPayload != nil {
		d.onPayload(0, int64(n))
	}
	return n, err
}

type observingTunDialer struct {
	bal   *balance.Balancer
	onErr func(error)
}

func (d *observingTunDialer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	st, err := d.bal.Open(a, first)
	if err != nil && d.onErr != nil {
		d.onErr(err)
	}
	return st, err
}

func (d *observingTunDialer) DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	dg, err := d.bal.DialUDP(recv)
	if err != nil && d.onErr != nil {
		d.onErr(err)
	}
	return dg, err
}

func routerHasDirectRules(r *core.Router) bool {
	if r == nil {
		return false
	}
	rc := r.Config()
	if rc.DefaultAction.Normalized() == core.RouteActionDirect {
		return true
	}
	for _, rr := range rc.Rules {
		if rr.IsEnabled() && rr.Action.Normalized() == core.RouteActionDirect {
			return true
		}
	}
	return false
}

func buildDesktopRoutingConfig(meta profiles.ProfileMeta, storeSets []profiles.RuleSet, splitCfg core.SplitTunnelConfig) *core.RoutingConfig {
	if !profiles.ShouldUseProfileRouter(meta) {
		return nil
	}
	rc := routingcompile.BuildDesktopCoreRoutingConfig(meta, splitCfg, storeSets)
	return &rc
}

func (h *desktopTunHook) Start(ctx context.Context, req core.TunStartRequest) (core.TunSession, error) {
	// 1. Validate unified routing & strict policy BEFORE touching OS routes/DNS.
	if err := tunnel.ValidateTunnelPolicyWithOptions(req.Config, req.Servers, tunnel.TunnelPolicyOptions{
		Router:            req.Router,
		SplitTunnel:       req.SplitTunnel,
		DisableDNSHijack:  !req.HijackDNS,
		AppSplitSupported: platform.PerAppSplitSupport().Supported,
	}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 2. Build and preflight TUN configuration BEFORE opening TUN or changing routes/DNS.
	tunCfg, dnsAddr, err := buildTunConfig(h.opts)
	if err != nil {
		return nil, err
	}
	bypassCIDRs, err := req.SplitTunnel.ExcludePrefixes()
	if err != nil {
		return nil, err
	}
	tunCfg.BypassCIDRs = bypassCIDRs
	tunCfg.AllowDirectBypass = req.SplitTunnel.Mode == core.SplitTunnelInclude ||
		(req.SplitTunnel.Mode == core.SplitTunnelExclude && len(req.SplitTunnel.Domains) > 0) ||
		routerHasDirectRules(req.Router)
	if err := tunCfg.Validate(); err != nil {
		return nil, err
	}

	useHelper := false
	helperEP := ""
	switch {
	case h.opts.OpenTun != nil:
	case strings.TrimSpace(h.opts.HelperIPCPath) != "":
		useHelper = true
		helperEP = strings.TrimSpace(h.opts.HelperIPCPath)
	default:
		if defaultEP, derr := resolveHelperEndpoint(""); derr == nil && isHelperAvailable(defaultEP) {
			useHelper = true
			helperEP = defaultEP
		}
	}
	if !useHelper {
		if err := platform.PreflightTun(tunCfg); err != nil {
			return nil, err
		}
	}

	var dev platform.TunDevice

	var hostIPs map[string][]string
	if h.opts.AddrCache != nil {
		hostIPs = h.opts.AddrCache.FreshHostIPMap()
	}
	helperOpts := helperTunOptions{KillSwitch: req.KillSwitch, HostIPs: hostIPs}
	switch {
	case h.opts.OpenTun != nil:
		dev, err = h.opts.OpenTun(tunCfg)
	case useHelper:
		dev, err = openTunViaHelperWithOptions(ctx, helperEP, tunCfg, helperOpts)
	default:
		dev, err = desktopshared.OpenStandaloneTun(tunCfg)
	}
	if err != nil {
		return nil, err
	}
	if h.opts.AddrCache != nil {
		h.opts.AddrCache.SetTunActive(true)
		var tunUpd func([]netip.Addr, []platform.BypassEndpoint, map[string][]string) error
		isHelperDev := false
		if updEp, ok := dev.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint, map[string][]string) error
		}); ok {
			isHelperDev = true
			tunUpd = updEp.UpdateBypassEndpoints
		} else if updEp2, ok := dev.(interface {
			UpdateBypassEndpoints([]netip.Addr, []platform.BypassEndpoint) error
		}); ok {
			tunUpd = func(ips []netip.Addr, endpoints []platform.BypassEndpoint, _ map[string][]string) error {
				return updEp2.UpdateBypassEndpoints(ips, endpoints)
			}
		} else if upd, ok := dev.(bypassRouteUpdater); ok {
			tunUpd = func(ips []netip.Addr, _ []platform.BypassEndpoint, _ map[string][]string) error {
				return upd.UpdateBypassIPs(ips)
			}
		}
		var ksUpd func([]netip.Addr) error
		if !isHelperDev {
			if upd, ok := h.opts.KillSwitchHook.(bypassRouteUpdater); ok {
				ksUpd = upd.UpdateBypassIPs
			}
		}
		if tunUpd != nil || ksUpd != nil {
			h.opts.AddrCache.SetBypassDetailsUpdater(func(ips []netip.Addr, endpoints []platform.BypassEndpoint, freshHostIPs map[string][]string) error {
				var firstErr error
				if tunUpd != nil {
					if err := tunUpd(ips, endpoints, freshHostIPs); err != nil {
						firstErr = err
					}
				}
				if ksUpd != nil {
					if err := ksUpd(ips); err != nil && firstErr == nil {
						firstErr = err
					}
				}
				return firstErr
			})
		}
	}

	wrappedDev := &countingTunDevice{
		TunDevice: dev,
		onPayload: req.OnPayload,
	}
	dialer := &observingTunDialer{
		bal:   req.Balancer,
		onErr: req.OnServerErr,
	}

	directTCP, directUDP := desktopshared.ResolveDirectDialers(dev, req.DirectDial, req.DirectUDP)

	st, err := tunnel.New(wrappedDev, dialer, tunnel.Config{
		MTU:                 dev.MTU(),
		BlockQUIC:           req.Config.QUICBlocked(),
		IPv6Policy:          h.opts.IPv6Policy,
		DNSAddr:             dnsAddr,
		UpstreamDNS:         "1.1.1.1:53",
		HijackDNS:           req.HijackDNS,
		SniffDomain:         true,
		SplitMatcher:        req.SplitMatcher,
		Router:              req.Router,
		Connections:         req.Connections,
		ProcessResolver:     req.ProcessResolver,
		OpenServer:          req.OpenServer,
		OpenBalanced:        req.OpenBalanced,
		DialUDPServer:       req.DialUDPServer,
		DialUDPBalanced:     req.DialUDPBalanced,
		ResolveStreamServer: req.ResolveStreamServer,
		LastUDPServer:       req.LastUDPServer,
		OnRouteError:        req.OnServerErr,
		DirectDial:          directTCP,
		DirectUDP:           directUDP,
		Notice:              h.opts.Notice,
		OnFatal:             req.OnFatal,
	})
	if err != nil {
		if h.opts.AddrCache != nil {
			h.opts.AddrCache.SetBypassDetailsUpdater(nil)
			h.opts.AddrCache.SetBypassUpdater(nil)
			h.opts.AddrCache.SetTunActive(false)
		}
		_ = dev.Close()

		return nil, err
	}

	watchCtx, watchCancel := context.WithCancel(context.Background())
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		if h.opts.AddrCache == nil {
			return
		}
		watchNetworkChanges(watchCtx, dev.Name(), 3*time.Second, func(rctx context.Context) {
			if rerr := h.opts.AddrCache.Refresh(rctx); rerr != nil && h.opts.Notice != nil {
				h.opts.Notice("network change bypass refresh failed: " + profiles.RedactError(rerr))
			}
		})
	}()
	return &desktopManagedTunSession{
		TunSession:  st,
		cancelWatch: watchCancel,
		watchDone:   watchDone,
		addrCache:   h.opts.AddrCache,
	}, nil
}

var (
	defaultRootKillSwitchStateDir = platform.DefaultRootKillSwitchStateDir
	recoverKillSwitchFn           = platform.RecoverIncompleteKillSwitch
)

func effectiveKillSwitchStateDir(stateDir string, memoryOnly bool) string {
	if memoryOnly {
		return ""
	}
	if rootKSDir := defaultRootKillSwitchStateDir(); rootKSDir != "" {
		return rootKSDir
	}
	return stateDir
}

func recoverKillSwitchForStateDir(stateDir string, memoryOnly bool) {
	// Root/elevated processes must never process a Kill Switch journal from a
	// user-controlled stateDir; only the canonical root directory is trusted.
	if rootKSDir := defaultRootKillSwitchStateDir(); rootKSDir != "" {
		_ = recoverKillSwitchFn(rootKSDir)
		return
	}
	if !memoryOnly && stateDir != "" {
		_ = recoverKillSwitchFn(stateDir)
	}
}

func (r *appRunner) selectKillSwitchHook(stateDir, helperIPC string, memoryOnly bool) core.KillSwitchHook {
	if r.killSwitchHook != nil {
		return r.killSwitchHook
	}
	if r.openTun == nil {
		if ep := strings.TrimSpace(helperIPC); ep != "" {
			return newHelperKillSwitchHook(ep)
		}
		if defaultEP, derr := resolveHelperEndpoint(""); derr == nil && isHelperAvailable(defaultEP) {
			return newHelperKillSwitchHook(defaultEP)
		}
	}
	return platform.NewKillSwitch(effectiveKillSwitchStateDir(stateDir, memoryOnly))
}

func (r *appRunner) cmdStart(ctx context.Context, args []string) int {
	fs := newFlagSet("start")
	profileID := fs.String("profile", "", "stored profile ID to start")
	filePath := fs.String("file", "", "path to link/JSON file to start directly (use '-' for stdin)")
	profileName := fs.String("name", "", "optional profile display name when starting via --file or stdin")
	modeStr := fs.String("mode", string(core.ModeLocal), "session mode: local | system-proxy | tun")
	stateDirFlag := fs.String("state-dir", "", "state directory")
	ipcPath := fs.String("ipc-path", "", "local IPC socket / named pipe path")
	helperIPC := fs.String("helper-ipc", "", "privileged TUN helper IPC socket / named pipe path (auto-detected when omitted)")
	wintunDLL := fs.String("wintun-dll", "", "trusted absolute directory or path to wintun.dll (Windows)")
	tunName := fs.String("tun-name", platform.DefaultTunName, "TUN interface name")
	tunCIDR := fs.String("tun-cidr", platform.DefaultTunIPv4CIDR, "TUN IPv4 CIDR")
	tunDNS := fs.String("tun-dns", platform.DefaultTunDNSIP, "virtual DNS IP inside TUN")
	tunMTU := fs.Int("tun-mtu", 0, "TUN interface MTU in bytes (576-65535; default from settings)")
	ipv6Str := fs.String("ipv6", string(tunnel.IPv6Block), "TUN IPv6 policy: block | tunnel")
	allowExternal := fs.Bool("allow-external", false, "allow non-loopback local proxy listen addresses")
	memoryOnly := fs.Bool("memory-only", false, "load profile in volatile in-memory storage (reads stdin when --file and --profile are omitted)")
	killSwitch := fs.Bool("kill-switch", false, "engage OS Kill Switch if VPN session drops unexpectedly")
	splitMode := fs.String("split-mode", "", "split-tunnel mode: disabled | exclude | include")
	splitDomains := fs.String("split-domain", "", "comma-separated split-tunnel domains")
	splitCIDRs := fs.String("split-cidr", "", "comma-separated split-tunnel CIDRs")

	if err := fs.Parse(args); err != nil {
		r.logf("error: start flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for start")
		return 2
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})
	if setFlags["tun-mtu"] {
		if _, err := settings.ValidateMTU(*tunMTU); err != nil {
			r.logf("error: invalid --tun-mtu %d (must be between %d and %d)", *tunMTU, settings.MinMTU, settings.MaxMTU)
			return 2
		}
	}

	// Determine state directory for crash-recovery journaling, settings, and profile loading.
	stateDir, stateErr := resolveStateDir(*stateDirFlag)
	if stateErr != nil {
		if !*memoryOnly {
			r.logf("error: %s", profiles.RedactError(stateErr))
			return 1
		}
		stateDir = filepath.Join(os.TempDir(), fmt.Sprintf("protom-state-%d", os.Getpid()))
	}

	// Load persisted settings defaults when not in --memory-only mode (never creates settings.json on read).
	var persisted settings.Settings
	if *memoryOnly {
		persisted = settings.Default()
	} else {
		stStore, err := settings.Open(stateDir, false)
		if err != nil {
			r.logf("error: load settings: %s", profiles.RedactError(err))
			return 1
		}
		persisted = stStore.Get()
	}

	effectiveMTU := persisted.EffectiveDesktopTunMTU()
	if setFlags["tun-mtu"] {
		effectiveMTU = *tunMTU
	}
	if _, err := settings.ValidateMTU(effectiveMTU); err != nil {
		r.logf("error: invalid TUN MTU in settings: %s", profiles.RedactError(err))
		return 1
	}

	pid := strings.TrimSpace(*profileID)
	fpath := strings.TrimSpace(*filePath)
	if pid != "" && fpath != "" {
		r.logf("error: start accepts either --profile ID or --file PATH, not both")
		return 2
	}
	if !*memoryOnly && pid == "" && fpath == "" && persisted.SelectedProfileID != "" {
		pid = persisted.SelectedProfileID
	}
	useDirectInput := fpath != "" || (pid == "" && *memoryOnly)
	if !useDirectInput && pid == "" {
		r.logf("error: start requires --profile ID or --file PATH (or --memory-only reading from stdin)")
		return 2
	}

	effectiveModeStr := strings.TrimSpace(*modeStr)
	if !setFlags["mode"] && !*memoryOnly && persisted.SelectedMode != "" {
		effectiveModeStr = persisted.SelectedMode
	}
	mode := core.Mode(effectiveModeStr)
	switch mode {
	case core.ModeLocal, core.ModeSystemProxy, core.ModeTUN:
	default:
		r.logf("error: invalid --mode %q (must be local, system-proxy, or tun)", effectiveModeStr)
		return 2
	}

	ipv6Policy := tunnel.IPv6Policy(strings.TrimSpace(*ipv6Str))
	switch ipv6Policy {
	case tunnel.IPv6Block, tunnel.IPv6Tunnel:
	default:
		r.logf("error: invalid --ipv6 %q (must be block or tunnel)", *ipv6Str)
		return 2
	}

	effectiveKillSwitch := *killSwitch
	if !setFlags["kill-switch"] && !*memoryOnly {
		effectiveKillSwitch = persisted.KillSwitch
	}

	splitSettings := settings.SplitTunnelSettings{Mode: settings.SplitTunnelDisabled}
	if !*memoryOnly {
		splitSettings = persisted.SplitTunnel.Clone()
	}
	if setFlags["split-mode"] {
		splitSettings.Mode = strings.TrimSpace(*splitMode)
	}
	if setFlags["split-domain"] {
		splitSettings.Domains = parseCSVList(*splitDomains)
	}
	if setFlags["split-cidr"] {
		splitSettings.CIDRs = parseCSVList(*splitCIDRs)
	}
	splitCfg := settingsToCoreSplitTunnel(splitSettings)
	if err := core.ValidateSplitTunnel(splitCfg); err != nil {
		r.logf("error: invalid split-tunnel config: %s", profiles.RedactError(err))
		return 2
	}

	proxyMgr, err := platform.NewProxyManager(stateDir, r.proxyDriver)
	if err != nil {
		r.logf("error: init proxy manager: %s", profiles.RedactError(err))
		return 1
	}
	// Recover any crashed prior session's OS proxy settings, Kill Switch routes,
	// or Linux resolv.conf backup safely on startup.
	if recErr := proxyMgr.RecoverStale(); recErr != nil &&
		!errors.Is(recErr, platform.ErrUnsupported) &&
		!errors.Is(recErr, platform.ErrProxyConflict) &&
		!errors.Is(recErr, platform.ErrProxyLocked) {
		r.logf("warning: stale system proxy recovery incomplete: %s", profiles.RedactError(recErr))
	}
	recoverKillSwitchForStateDir(stateDir, *memoryOnly)
	// Always recover any stale Linux /etc/resolv.conf backup or orphaned TUN
	// bypass routes BEFORE DNS resolution (addrCache.Prime) runs, even in
	// --memory-only mode. Both are flock-protected and safe no-ops while a live
	// VPN session holds the lock.
	_ = recoverPlatformTunBypassRoutes()
	_ = recoverPlatformResolvConf()

	var loaded *profiles.LoadedProfile
	var storeRuleSets []profiles.RuleSet
	if useDirectInput {
		raw, rerr := r.readProfileBytes(fpath)
		if rerr != nil {
			r.logf("error: read profile input: %s", profiles.RedactError(rerr))
			return 1
		}
		defer clear(raw)

		memStore, _, serr := r.openStore("", true)
		if serr != nil {
			r.logf("error: %s", profiles.RedactError(serr))
			return 1
		}
		impOpts := profiles.ImportOptions{
			Name:                *profileName,
			AllowExternalListen: *allowExternal,
			AllowEmptySOCKS5:    mode == core.ModeTUN,
		}
		meta, ierr := memStore.ImportAndSave(raw, impOpts, profiles.ModeDefaults{
			AllowExternalListen: *allowExternal,
			AllowEmptySOCKS5:    mode == core.ModeTUN,
		})
		if ierr != nil {
			var verr *profiles.ValidationError
			if errors.As(ierr, &verr) && verr.Code == profiles.CodeUnknownField {
				bres, berr := memStore.ImportBundle(raw, profiles.BundleImportOptions{
					ProfileName:         *profileName,
					AllowExternalListen: *allowExternal,
					AllowEmptySOCKS5:    mode == core.ModeTUN,
					ModeDefaults: profiles.ModeDefaults{
						AllowExternalListen: *allowExternal,
						AllowEmptySOCKS5:    mode == core.ModeTUN,
					},
				})
				if berr == nil && bres.PrimaryProfileID != "" {
					meta = bres.CreatedProfiles[0]
					ierr = nil
				}
			}
		}
		if ierr != nil {
			r.logf("error: load profile input: %s", profiles.RedactError(ierr))
			return 1
		}
		storeRuleSets = memStore.ListRuleSets()
		loaded, err = memStore.Load(meta.ID)
		if err != nil {
			r.logf("error: load profile: %s", profiles.RedactError(err))
			return 1
		}
	} else {
		store, _, serr := r.openStore(*stateDirFlag, *memoryOnly)
		if serr != nil {
			r.logf("error: %s", profiles.RedactError(serr))
			return 1
		}
		storeRuleSets = store.ListRuleSets()
		loaded, err = store.Load(pid)
		if err != nil {
			if *memoryOnly && errors.Is(err, profiles.ErrProfileNotFound) {
				r.logf("error: load profile: %s (in --memory-only mode each process starts with an empty store; pass --file PATH or pipe profile via stdin)", profiles.RedactError(err))
				return 1
			}
			r.logf("error: load profile: %s", profiles.RedactError(err))
			return 1
		}
	}
	extraSecrets := collectProfileSecrets(loaded.Config)
	routingCfg := buildDesktopRoutingConfig(loaded.Meta, storeRuleSets, splitCfg)

	engine := core.NewEngine()
	sigCtx, sigStop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer sigStop()

	runCtx, runCancel := context.WithCancel(sigCtx)
	defer runCancel()

	var (
		lifeMu        sync.Mutex
		stopRequested bool
		engineStarted bool
		startupOnce   sync.Once
		startupDone   = make(chan struct{})
		stopOnce      sync.Once
		stopErr       error
		exitOnce      sync.Once
		exitCh        = make(chan struct{})
	)
	finishStartup := func(started bool) {
		startupOnce.Do(func() {
			lifeMu.Lock()
			engineStarted = started
			lifeMu.Unlock()
			close(startupDone)
		})
	}
	triggerExit := func() {
		exitOnce.Do(func() { close(exitCh) })
	}
	stopEngine := func() error {
		lifeMu.Lock()
		started := engineStarted
		lifeMu.Unlock()
		if !started {
			return nil
		}
		stopOnce.Do(func() {
			sctx, cancel := context.WithTimeout(context.Background(), stopTimeoutDefault)
			defer cancel()
			stopErr = engine.Stop(sctx)
		})
		return stopErr
	}

	// Bind local control IPC BEFORE mutating OS proxy/routes so duplicate owners fail fast.
	ipcSrv, err := platform.NewIPCServer(*ipcPath, func(reqCtx context.Context, _ platform.IPCPeer, req platform.IPCRequest) (any, error) {
		switch req.Op {
		case platform.IPCOpPing:
			return map[string]any{"pong": true, "pid": os.Getpid()}, nil
		case platform.IPCOpStatus:
			return redactSnapshot(engine.Snapshot(), extraSecrets...), nil
		case platform.IPCOpStop:
			lifeMu.Lock()
			stopRequested = true
			lifeMu.Unlock()
			runCancel()
			select {
			case <-startupDone:
			case <-reqCtx.Done():
				return nil, reqCtx.Err()
			}
			err := stopEngine()
			// Schedule exit slightly after handler returns so IPCServer writes the
			// clean JSON acknowledgement before closing the socket.
			time.AfterFunc(5*time.Millisecond, triggerExit)
			if err != nil {
				return nil, errors.New(profiles.SanitizeWithSecrets(err.Error(), extraSecrets...))
			}
			return map[string]any{"stopped": true}, nil
		default:
			return nil, platform.ErrIPCUnknownOp
		}
	})
	if err != nil {
		r.logf("error: bind local control IPC: %s", profiles.RedactError(err))
		return 1
	}
	defer ipcSrv.Close()
	// Ensure any waiting IPCOpStop handler unblocks and finishes sending its JSON
	// response BEFORE ipcSrv.Close() tears down the socket.
	defer func() {
		finishStartup(false)
		lifeMu.Lock()
		stoppedViaIPC := stopRequested
		lifeMu.Unlock()
		if stoppedViaIPC {
			select {
			case <-exitCh:
			case <-time.After(2 * time.Second):
			}
		}
	}()

	ipcServeErr := make(chan error, 1)
	go func() {
		ipcServeErr <- ipcSrv.Serve()
	}()

	notice := func(msg string) {
		r.logf("notice: %s", profiles.SanitizeWithSecrets(msg, extraSecrets...))
	}

	if mode != core.ModeTUN && r.openTun == nil && r.killSwitchHook == nil {
		if ep, herr := resolveHelperEndpoint(*helperIPC); herr == nil && isHelperAvailable(ep) {
			if active, kerr := callHelperKillSwitchStatus(ep); kerr == nil && active {
				r.logf("error: start session: Kill Switch is active from a previous TUN session; reconnect in TUN mode or disengage Kill Switch first")
				return 1
			}
		}
	}

	if mode == core.ModeTUN && r.openTun == nil {
		ep, err := desktopshared.EnsureTunHelper(runCtx, *helperIPC)
		if err != nil {
			r.logf("error: prepare TUN helper: %s", profiles.RedactError(err))
			return 1
		}
		*helperIPC = ep
	}
	var ksHook core.KillSwitchHook
	if effectiveKillSwitch {
		ksHook = r.selectKillSwitchHook(stateDir, *helperIPC, *memoryOnly)
	}

	var hooks core.SocketHooks
	var tunHook core.TunHook
	var addrCache *serverAddrCache
	if mode == core.ModeTUN {
		// Pre-resolve node and via addresses BEFORE switching routes/DNS so service
		// sockets bypass TUN and never loop into tunnel DNS. Verify at least one
		// working server/relay chain resolved before disengaging Kill Switch or
		// touching OS routes.
		addrCache = newServerAddrCache(loaded.Servers, r.resolveHost)
		addrCache.SetFallbackLookup(desktopshared.BuildFallbackHostLookup(stateDir, *memoryOnly, *helperIPC))
		if _, err := addrCache.PrimeAndValidate(runCtx); err != nil {
			r.logf("error: start session: %s", profiles.SanitizeWithSecrets(err.Error(), extraSecrets...))
			return 1
		}
		if !*memoryOnly && stateDir != "" {
			if fresh := addrCache.FreshHostIPMap(); len(fresh) > 0 {
				_ = desktopshared.SavePersistedHostCache(stateDir, fresh, desktopshared.DefaultHostCacheTTL, time.Now().UTC())
			}
		}
		hooks.ResolveIP = addrCache.Resolve
		hooks.ResolveIPs = addrCache.ResolveAll
		hooks.OnServerUDPPorts = addrCache.RecordServerUDPPorts
		tunHook = &desktopTunHook{
			opts: desktopTunOptions{
				Name:          *tunName,
				CIDR:          *tunCIDR,
				DNS:           *tunDNS,
				MTU:           effectiveMTU,
				WintunPath:    *wintunDLL,
				HelperIPCPath: *helperIPC,

				IPv6Policy:     ipv6Policy,
				OpenTun:        r.openTun,
				Notice:         notice,
				AddrCache:      addrCache,
				KillSwitchHook: ksHook,
			},
		}
	}

	if runCtx.Err() != nil {
		r.logf("session start cancelled before launch")
		return 0
	}

	startReq := core.StartRequest{
		Mode:                mode,
		ProfileID:           loaded.Meta.ID,
		ProfileName:         loaded.Meta.Name,
		Config:              loaded.Config,
		SkipLocalListeners:  mode == core.ModeTUN,
		AllowExternalListen: *allowExternal || loaded.Meta.ModeDefaults.AllowExternalListen,
		Hooks:               hooks,
		SystemProxy:         &desktopProxyHook{mgr: proxyMgr, notice: notice},
		TunHook:             tunHook,
		Notice:              notice,
		SplitTunnel:         splitCfg,
		Routing:             routingCfg,
		KillSwitch:          effectiveKillSwitch,
		KillSwitchHook:      ksHook,
	}

	sid, err := engine.Start(runCtx, startReq)
	if err != nil {
		r.logf("error: start session: %s", profiles.SanitizeWithSecrets(err.Error(), extraSecrets...))
		return 1
	}
	finishStartup(true)

	lifeMu.Lock()
	alreadyStopped := stopRequested
	lifeMu.Unlock()
	if alreadyStopped {
		finalErr := stopEngine()
		finalSnap := redactSnapshot(engine.Snapshot(), extraSecrets...)
		if finalErr != nil {
			r.logf("session %d stopped with error (state=%s): %s",
				sid, finalSnap.State, profiles.SanitizeWithSecrets(finalErr.Error(), extraSecrets...))
			return 1
		}
		r.logf("session %d stopped cleanly (state=%s)", sid, finalSnap.State)
		return 0
	}

	// Monitor host sleep/wake transitions while session is active so transport
	// pools reset and bypass routes refresh immediately after laptop suspend.
	sleepCtx, sleepCancel := context.WithCancel(context.Background())
	var sleepWG sync.WaitGroup
	watchSleep := r.watchSleepFn
	if watchSleep == nil {
		watchSleep = platform.WatchSleepResume
	}
	sleepWG.Add(1)
	go func() {
		defer sleepWG.Done()
		watchSleep(sleepCtx, func() {
			if sleepCtx.Err() != nil {
				return
			}
			engine.OnNetworkOrPowerChange()
			if addrCache != nil {
				rctx, cancel := context.WithTimeout(sleepCtx, 5*time.Second)
				if rerr := addrCache.Refresh(rctx); rerr != nil {
					notice("power resume bypass refresh failed: " + profiles.RedactError(rerr))
				}
				cancel()
			}
		})
	}()

	snap := redactSnapshot(engine.Snapshot(), extraSecrets...)
	r.logf("session %d running (mode=%s socks5=%s http=%s ipc=%s)",
		sid, snap.Mode, snap.SOCKS5Addr, snap.HTTPAddr, ipcSrv.Endpoint())
	if r.onIPCReady != nil {
		r.onIPCReady(ipcSrv.Endpoint())
	}

	select {
	case <-sigCtx.Done():
	case <-exitCh:
	case serr := <-ipcServeErr:
		if serr != nil {
			r.logf("error: control IPC server: %s", profiles.RedactError(serr))
		}
	}

	sleepCancel()
	sleepWG.Wait()

	finalErr := stopEngine()
	finalSnap := redactSnapshot(engine.Snapshot(), extraSecrets...)
	if finalErr != nil {
		r.logf("session %d stopped with error (state=%s): %s",
			sid, finalSnap.State, profiles.SanitizeWithSecrets(finalErr.Error(), extraSecrets...))
		return 1
	}
	r.logf("session %d stopped cleanly (state=%s)", sid, finalSnap.State)
	return 0
}

func (r *appRunner) cmdStatus(ctx context.Context, args []string) int {
	fs := newFlagSet("status")
	ipcPath := fs.String("ipc-path", "", "local IPC socket / named pipe path")
	if err := fs.Parse(args); err != nil {
		r.logf("error: status flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for status")
		return 2
	}

	cctx, cancel := context.WithTimeout(ctx, ipcCallTimeout)
	defer cancel()

	resp, err := platform.CallIPC(cctx, *ipcPath, platform.IPCRequest{
		ID: "status",
		Op: platform.IPCOpStatus,
	})
	if err != nil {
		r.logf("error: IPC status: %s", profiles.RedactError(err))
		return 1
	}
	if !resp.OK {
		r.logf("error: IPC status rejected: %s", profiles.SanitizeText(resp.Error))
		return 1
	}

	var snap core.Snapshot
	if err := json.Unmarshal(resp.Result, &snap); err != nil {
		_, _ = fmt.Fprintln(r.stdout, prettyCompactJSON(resp.Result))
		return 0
	}
	if err := r.writeJSON(redactSnapshot(snap)); err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}
	return 0
}

func (r *appRunner) cmdStop(ctx context.Context, args []string) int {
	fs := newFlagSet("stop")
	ipcPath := fs.String("ipc-path", "", "local IPC socket / named pipe path")
	if err := fs.Parse(args); err != nil {
		r.logf("error: stop flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for stop")
		return 2
	}

	cctx, cancel := context.WithTimeout(ctx, ipcCallTimeout)
	defer cancel()

	resp, err := platform.CallIPC(cctx, *ipcPath, platform.IPCRequest{
		ID: "stop",
		Op: platform.IPCOpStop,
	})
	if err != nil {
		r.logf("error: IPC stop: %s", profiles.RedactError(err))
		return 1
	}
	if !resp.OK {
		r.logf("error: IPC stop failed: %s", profiles.SanitizeText(resp.Error))
		return 1
	}
	if len(resp.Result) > 0 {
		_, _ = fmt.Fprintln(r.stdout, prettyCompactJSON(resp.Result))
	} else {
		_ = r.writeJSON(map[string]any{"stopped": true})
	}
	return 0
}

func (r *appRunner) cmdProbe(ctx context.Context, args []string) int {
	fs := newFlagSet("probe")
	profileID := fs.String("profile", "", "stored profile ID")
	serverIdx := fs.Int("server", 0, "0-based server index")
	timeout := fs.Duration("timeout", 10*time.Second, "probe timeout")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "load profile from volatile in-memory store")

	if err := fs.Parse(args); err != nil {
		r.logf("error: probe flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for probe")
		return 2
	}
	if strings.TrimSpace(*profileID) == "" {
		r.logf("error: probe requires --profile ID")
		return 2
	}

	store, _, err := r.openStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}
	loaded, err := store.Load(strings.TrimSpace(*profileID))
	if err != nil {
		r.logf("error: load profile: %s", profiles.RedactError(err))
		return 1
	}
	extraSecrets := collectProfileSecrets(loaded.Config)

	pctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	res, err := core.Probe(pctx, loaded.Config, *serverIdx, core.SocketHooks{})
	res.ServerName = profiles.SanitizeWithSecrets(res.ServerName, extraSecrets...)
	res.Error = profiles.SanitizeWithSecrets(res.Error, extraSecrets...)
	_ = r.writeJSON(res)
	if err != nil || !res.Reachable {
		return 1
	}
	return 0
}

func (r *appRunner) cmdDiagnose(ctx context.Context, args []string) int {
	fs := newFlagSet("diagnose")
	profileID := fs.String("profile", "", "stored profile ID")
	serverIdx := fs.Int("server", 0, "0-based server index")
	stateDir := fs.String("state-dir", "", "state directory")
	memoryOnly := fs.Bool("memory-only", false, "load profile from volatile in-memory store")

	if err := fs.Parse(args); err != nil {
		r.logf("error: diagnose flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for diagnose")
		return 2
	}
	if strings.TrimSpace(*profileID) == "" {
		r.logf("error: diagnose requires --profile ID")
		return 2
	}

	store, _, err := r.openStore(*stateDir, *memoryOnly)
	if err != nil {
		r.logf("error: %s", profiles.RedactError(err))
		return 1
	}
	loaded, err := store.Load(strings.TrimSpace(*profileID))
	if err != nil {
		r.logf("error: load profile: %s", profiles.RedactError(err))
		return 1
	}
	extraSecrets := collectProfileSecrets(loaded.Config)

	sigCtx, sigStop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer sigStop()

	res, err := core.Diagnose(sigCtx, loaded.Config, *serverIdx, core.SocketHooks{}, nil)
	res.ServerName = profiles.SanitizeWithSecrets(res.ServerName, extraSecrets...)
	res.Report = profiles.SanitizeWithSecrets(res.Report, extraSecrets...)
	res.Error = profiles.SanitizeWithSecrets(res.Error, extraSecrets...)
	if strings.TrimSpace(res.Report) != "" {
		_, _ = fmt.Fprintln(r.stdout, strings.TrimRight(res.Report, "\n"))
	} else {
		_ = r.writeJSON(res)
	}
	if err != nil || !res.Connected {
		return 1
	}
	return 0
}

// The session control socket dies with the client. Recovery must address
// the independent helper directly, without starting a new session.
func (r *appRunner) cmdHelperKillSwitch(args []string) int {
	if len(args) == 0 || (args[0] != "status" && args[0] != "disengage") {
		r.logf("usage: protom-desktop kill-switch status|disengage [--helper-ipc PATH]")
		return 2
	}
	fs := newFlagSet("kill-switch")
	path := fs.String("helper-ipc", "", "helper socket or named pipe")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		r.logf("invalid kill-switch flags")
		return 2
	}
	ep, err := resolveHelperEndpoint(*path)
	if err == nil && args[0] == "disengage" {
		err = callHelperKillSwitch(ep, "disengage", nil)
	}
	var active bool
	if err == nil {
		active, err = callHelperKillSwitchStatus(ep)
	}
	if err == nil {
		err = r.writeJSON(helperKillSwitchStatus{Active: active})
	}
	if err != nil {
		r.logf("error: kill-switch: %s", profiles.RedactError(err))
		return 1
	}
	if args[0] == "disengage" && active {
		return 1
	}
	return 0
}

func (r *appRunner) cmdHelper(ctx context.Context, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return r.cmdHelperInstall(args[1:])
		case "uninstall", "revoke":
			return r.cmdHelperUninstall(args[1:])
		case "status":
			return r.cmdHelperInstallStatus(args[1:])
		}
	}
	fs := newFlagSet("helper")
	ipcPath := fs.String("ipc-path", "", "local IPC socket / named pipe path for TUN helper")
	allowUID := fs.Int("allow-uid", -1, "optional unprivileged Unix UID permitted to connect to the helper")
	stateDirFlag := fs.String("state-dir", "", "optional state directory for helper Kill Switch recovery journal")
	if err := fs.Parse(args); err != nil {
		r.logf("error: helper flags: %s", profiles.RedactError(err))
		return 2
	}
	if fs.NArg() > 0 {
		r.logf("error: unexpected positional arguments for helper")
		return 2
	}

	endpoint := strings.TrimSpace(*ipcPath)
	if endpoint == "" {
		var err error
		if *allowUID >= 0 {
			endpoint, err = platform.DefaultHelperIPCEndpointForUID(*allowUID)
		} else {
			endpoint, err = platform.DefaultHelperIPCEndpointForUID(os.Geteuid())
		}
		if err != nil {
			r.logf("error: resolve helper IPC path: %s", profiles.RedactError(err))
			return 1
		}
	}

	ksStateDir := strings.TrimSpace(*stateDirFlag)
	// Never trust a user-supplied --state-dir for a root/elevated Kill Switch
	// journal; always use the canonical root-owned journal directory.
	if rootKSDir := defaultRootKillSwitchStateDir(); rootKSDir != "" {
		ksStateDir = rootKSDir
	}

	var ks desktopshared.KillSwitchController = r.helperKillSwitch
	if ks == nil {
		if r.openTun != nil {
			ks = platform.NewKillSwitchWithoutFirewall(ksStateDir)
		} else {
			realKS := platform.NewKillSwitch(ksStateDir)
			if ksStateDir != "" {
				if adopted, rerr := realKS.AdoptOrRecover(); rerr != nil {
					r.logf("warn: adopt/recover Kill Switch state: %s", profiles.RedactError(rerr))
				} else if adopted {
					r.logf("info: adopted active Kill Switch protection")
				}
			}
			ks = realKS
		}
	} else if ksStateDir != "" {
		if rerr := recoverKillSwitchFn(ksStateDir); rerr != nil {
			r.logf("warn: recover Kill Switch state: %s", profiles.RedactError(rerr))
		}
	}

	if rerr := recoverPlatformTunBypassRoutes(); rerr != nil {
		r.logf("warn: recover TUN bypass routes: %s", profiles.RedactError(rerr))
	}
	if rerr := recoverPlatformResolvConf(); rerr != nil {
		r.logf("warn: recover /etc/resolv.conf: %s", profiles.RedactError(rerr))
	}

	state := desktopshared.NewTunHelper(r.tunOpener(), ks, r.logf)
	defer state.Shutdown()

	var srvOpts platform.IPCServerOptions
	if *allowUID >= 0 {
		uid := *allowUID
		srvOpts.AllowedUID = &uid
	}
	srv, err := platform.NewIPCServerWithOptions(endpoint, state.Handle, srvOpts)
	if err != nil {
		r.logf("error: bind helper IPC: %s", profiles.RedactError(err))
		return 1
	}
	defer srv.Close()

	r.logf("tun helper listening on %s", srv.Endpoint())
	if r.onIPCReady != nil {
		r.onIPCReady(srv.Endpoint())
	}

	sigCtx, sigStop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer sigStop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve()
	}()

	select {
	case <-sigCtx.Done():
		return 0
	case err := <-errCh:
		if err != nil {
			r.logf("error: helper IPC serve: %s", profiles.RedactError(err))
			return 1
		}
		return 0
	}
}
