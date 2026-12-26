package desktopshared

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

const (
	helperProbeTimeout = 250 * time.Millisecond
	helperDownTimeout  = 5 * time.Second
	helperOpTimeout    = 5 * time.Second
)

// HelperTunUpParams defines the strict allowlisted JSON schema accepted by
// helper `tun.up`. Any unknown field (such as profile keys, links, or commands)
// is rejected immediately by the helper.
type HelperTunUpParams struct {
	Name              string                    `json:"name,omitempty"`
	MTU               int                       `json:"mtu,omitempty"`
	IPv4CIDR          string                    `json:"ipv4_cidr,omitempty"`
	IPv6CIDR          string                    `json:"ipv6_cidr,omitempty"`
	DNSServers        []string                  `json:"dns_servers,omitempty"`
	BypassIPs         []string                  `json:"bypass_ips,omitempty"`
	BypassEndpoints   []platform.BypassEndpoint `json:"bypass_endpoints,omitempty"`
	BypassCIDRs       []string                  `json:"bypass_cidrs,omitempty"`
	AllowDirectBypass bool                      `json:"allow_direct_bypass,omitempty"`
	HostIPs           map[string][]string       `json:"host_ips,omitempty"`
	KillSwitch        bool                      `json:"kill_switch,omitempty"`
	RouteDefault      *bool                     `json:"route_default,omitempty"`
	WintunDLLDir      string                    `json:"wintun_dll_dir,omitempty"`
	WintunSHA256      string                    `json:"wintun_sha256,omitempty"`
}

// HelperTunStatus is returned by helper `tun.up`, `tun.down`, and `tun.status`.
type HelperTunStatus struct {
	Active     bool   `json:"active"`
	Name       string `json:"name,omitempty"`
	MTU        int    `json:"mtu,omitempty"`
	IPv4CIDR   string `json:"ipv4_cidr,omitempty"`
	DataPipe   string `json:"data_pipe,omitempty"`
	PhysDev4   string `json:"phys_dev4,omitempty"`
	PhysDev6   string `json:"phys_dev6,omitempty"`
	PhysIfIdx4 int    `json:"phys_if_idx4,omitempty"`
	PhysIfIdx6 int    `json:"phys_if_idx6,omitempty"`
}

// HelperTunOptions carries optional per-session helper parameters beyond
// platform.TunConfig (such as arming helper-side Kill Switch on client crash
// and caching resolved server hostnames in the helper for post-crash reconnect).
type HelperTunOptions struct {
	KillSwitch bool
	HostIPs    map[string][]string
}

// HelperBypassUpdateParams is sent for helper `tun.update_bypass`.
type HelperBypassUpdateParams struct {
	BypassIPs       []string                  `json:"bypass_ips"`
	BypassEndpoints []platform.BypassEndpoint `json:"bypass_endpoints,omitempty"`
	HostIPs         map[string][]string       `json:"host_ips,omitempty"`
}

// HelperBypassUpdateResult is returned by helper `tun.update_bypass`.
type HelperBypassUpdateResult struct {
	Updated    bool   `json:"updated"`
	Count      int    `json:"count"`
	PhysDev4   string `json:"phys_dev4,omitempty"`
	PhysDev6   string `json:"phys_dev6,omitempty"`
	PhysIfIdx4 int    `json:"phys_if_idx4,omitempty"`
	PhysIfIdx6 int    `json:"phys_if_idx6,omitempty"`
}

// HelperKillSwitchParams is sent for helper `tun.kill_switch`.
type HelperKillSwitchParams struct {
	Action          string                    `json:"action"`
	BypassIPs       []string                  `json:"bypass_ips,omitempty"`
	BypassEndpoints []platform.BypassEndpoint `json:"bypass_endpoints,omitempty"`
}

// HelperKillSwitchStatus is returned by helper `tun.kill_switch`.
type HelperKillSwitchStatus struct {
	Active      bool                `json:"active"`
	CachedHosts map[string][]string `json:"cached_hosts,omitempty"`
}

// CloseRawFDs closes each raw OS file descriptor in fds (best-effort).
func CloseRawFDs(fds []int) {
	for _, fd := range fds {
		_ = platform.CloseFD(fd)
	}
}

// helperCandidateProvider is overridden in unit tests to simulate multi-path
// helper discovery without touching host runtime directories.
var helperCandidateProvider = func() []string {
	return platform.HelperIPCEndpointCandidates(os.Geteuid())
}

func probeHelperEndpoint(ep string) bool {
	if strings.TrimSpace(ep) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperProbeTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, ep, platform.IPCRequest{
		ID: "tun-probe",
		Op: platform.IPCOpTunStatus,
	})
	return err == nil && resp.OK
}

// ResolveHelperEndpoint returns explicit if non-empty, otherwise checks the
// platform's ordered helper IPC endpoint candidates for the current UID and
// returns the first live listening helper socket, or the primary UID endpoint
// if none is listening yet.
func ResolveHelperEndpoint(explicit string) (string, error) {
	if ep := strings.TrimSpace(explicit); ep != "" {
		return ep, nil
	}
	candidates := helperCandidateProvider()
	for _, ep := range candidates {
		if probeHelperEndpoint(ep) {
			return ep, nil
		}
	}
	for _, ep := range candidates {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			return trimmed, nil
		}
	}
	return platform.DefaultHelperIPCEndpointForUID(os.Geteuid())
}

// IsHelperAvailable probes the privileged TUN helper over local IPC. When
// explicit is empty, all platform candidate endpoints for the current UID are
// checked in priority order.
func IsHelperAvailable(explicit string) bool {
	if ep := strings.TrimSpace(explicit); ep != "" {
		return probeHelperEndpoint(ep)
	}
	for _, ep := range helperCandidateProvider() {
		if probeHelperEndpoint(ep) {
			return true
		}
	}
	return false
}

// CallHelperTunDown asks the privileged TUN helper to tear down the active TUN device.
func CallHelperTunDown(endpoint string) error {
	ctx, cancel := context.WithTimeout(context.Background(), helperDownTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, endpoint, platform.IPCRequest{
		ID: "tun-down",
		Op: platform.IPCOpTunDown,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("helper tun.down rejected: %s", profiles.SanitizeText(resp.Error))
	}
	return nil
}

// CallHelperUpdateBypass updates host bypass routes on the privileged TUN helper.
func CallHelperUpdateBypass(endpoint string, ips []netip.Addr) error {
	_, err := CallHelperUpdateBypassWithEndpoints(endpoint, ips, nil, nil)
	return err
}

// CallHelperUpdateBypassWithEndpoints updates host bypass routes/policy rules
// and returns the refreshed physical egress interface metadata.
func CallHelperUpdateBypassWithEndpoints(
	endpoint string,
	ips []netip.Addr,
	endpoints []platform.BypassEndpoint,
	hostIPs map[string][]string,
) (platform.PhysicalEgressInfo, error) {
	strs := make([]string, 0, len(ips))
	for _, ip := range ips {
		if ip.IsValid() {
			strs = append(strs, ip.Unmap().String())
		}
	}
	raw, err := json.Marshal(HelperBypassUpdateParams{
		BypassIPs:       strs,
		BypassEndpoints: endpoints,
		HostIPs:         hostIPs,
	})
	if err != nil {
		return platform.PhysicalEgressInfo{}, fmt.Errorf("encode helper tun.update_bypass: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperOpTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, endpoint, platform.IPCRequest{
		ID:     "tun-update-bypass",
		Op:     platform.IPCOpTunUpdateBypass,
		Params: raw,
	})
	if err != nil {
		return platform.PhysicalEgressInfo{}, fmt.Errorf("helper tun.update_bypass IPC failed: %w", err)
	}
	if !resp.OK {
		return platform.PhysicalEgressInfo{}, fmt.Errorf("helper tun.update_bypass rejected: %s", profiles.SanitizeText(resp.Error))
	}
	var res HelperBypassUpdateResult
	if len(resp.Result) > 0 {
		_ = json.Unmarshal(resp.Result, &res)
	}
	return platform.PhysicalEgressInfo{
		IPv4Dev:     strings.TrimSpace(res.PhysDev4),
		IPv6Dev:     strings.TrimSpace(res.PhysDev6),
		IPv4IfIndex: res.PhysIfIdx4,
		IPv6IfIndex: res.PhysIfIdx6,
	}, nil
}

// CallHelperKillSwitch invokes engage, disengage, or update_bypass on the
// privileged helper's Kill Switch controller.
func CallHelperKillSwitch(endpoint, action string, ips []netip.Addr) error {
	return CallHelperKillSwitchWithEndpoints(endpoint, action, ips, nil)
}

// CallHelperKillSwitchWithEndpoints is like CallHelperKillSwitch but also passes
// scoped VPN server endpoints so Linux nftables rules remain port-scoped.
func CallHelperKillSwitchWithEndpoints(endpoint, action string, ips []netip.Addr, endpoints []platform.BypassEndpoint) error {
	var strs []string
	if len(ips) > 0 {
		strs = make([]string, 0, len(ips))
		for _, ip := range ips {
			if ip.IsValid() {
				strs = append(strs, ip.Unmap().String())
			}
		}
	}
	raw, err := json.Marshal(HelperKillSwitchParams{
		Action:          action,
		BypassIPs:       strs,
		BypassEndpoints: endpoints,
	})
	if err != nil {
		return fmt.Errorf("encode helper tun.kill_switch: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperOpTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, endpoint, platform.IPCRequest{
		ID:     "tun-kill-switch",
		Op:     platform.IPCOpTunKillSwitch,
		Params: raw,
	})
	if err != nil {
		return fmt.Errorf("helper tun.kill_switch IPC failed: %w", err)
	}
	if !resp.OK {
		return fmt.Errorf("helper tun.kill_switch rejected: %s", profiles.SanitizeText(resp.Error))
	}
	return nil
}

// CallHelperKillSwitchStatus queries whether the privileged helper's Kill Switch
// is currently engaged.
func CallHelperKillSwitchStatus(endpoint string) (bool, error) {
	st, err := CallHelperKillSwitchStatusFull(endpoint)
	if err != nil {
		return false, err
	}
	return st.Active, nil
}

// CallHelperKillSwitchStatusFull queries the privileged helper's Kill Switch
// status and any non-expired cached server hostname -> IP resolutions.
func CallHelperKillSwitchStatusFull(endpoint string) (HelperKillSwitchStatus, error) {
	raw, err := json.Marshal(HelperKillSwitchParams{Action: "status"})
	if err != nil {
		return HelperKillSwitchStatus{}, fmt.Errorf("encode helper tun.kill_switch status: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperOpTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, endpoint, platform.IPCRequest{
		ID:     "tun-kill-switch-status",
		Op:     platform.IPCOpTunKillSwitch,
		Params: raw,
	})
	if err != nil {
		return HelperKillSwitchStatus{}, fmt.Errorf("helper tun.kill_switch status IPC failed: %w", err)
	}
	if !resp.OK {
		return HelperKillSwitchStatus{}, fmt.Errorf("helper tun.kill_switch status rejected: %s", profiles.SanitizeText(resp.Error))
	}
	var st HelperKillSwitchStatus
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &st); err != nil {
			return HelperKillSwitchStatus{}, fmt.Errorf("decode helper tun.kill_switch status: %w", err)
		}
	}
	return st, nil
}

// HelperTunDevice wraps a platform.TunDevice opened through the privileged
// helper, forwards live bypass route updates over helper IPC, and exposes the
// physical egress interface metadata reported by the helper.
type HelperTunDevice struct {
	platform.TunDevice
	endpoint string
	egressMu sync.RWMutex
	egress   platform.PhysicalEgressInfo
}

func (d *HelperTunDevice) Close() error {
	if marker := d.PhysicalEgress().Marker; marker != nil {
		_ = marker.Close()
	}
	return d.TunDevice.Close()
}

// UpdateBypassIPs pushes updated bypass IPs to the helper and refreshes
// cached physical egress metadata.
func (d *HelperTunDevice) UpdateBypassIPs(ips []netip.Addr) error {
	return d.UpdateBypassEndpoints(ips, nil, nil)
}

// UpdateBypassEndpoints pushes updated bypass IPs, scoped server endpoints,
// and hostname mappings to the helper and refreshes cached physical egress info.
func (d *HelperTunDevice) UpdateBypassEndpoints(ips []netip.Addr, endpoints []platform.BypassEndpoint, hostIPs map[string][]string) error {
	eg, err := CallHelperUpdateBypassWithEndpoints(d.endpoint, ips, endpoints, hostIPs)
	if err != nil {
		return err
	}
	if eg.IPv4Dev != "" || eg.IPv6Dev != "" || eg.IPv4IfIndex != 0 || eg.IPv6IfIndex != 0 {
		d.egressMu.Lock()
		eg.Marker = d.egress.Marker
		d.egress = eg
		d.egressMu.Unlock()
	}
	return nil
}

// PhysicalEgress returns the latest physical egress interface metadata detected
// by the privileged helper.
func (d *HelperTunDevice) PhysicalEgress() platform.PhysicalEgressInfo {
	d.egressMu.RLock()
	defer d.egressMu.RUnlock()
	return d.egress
}

// ResolveDirectDialers builds dynamic physical-egress-bound direct TCP/UDP
// dialers for split-tunnel direct traffic from dev's PhysicalEgressProvider
// metadata, while preserving any explicitly injected test override dialers.
func ResolveDirectDialers(
	dev platform.TunDevice,
	overrideTCP func(ctx context.Context, network, addr string) (net.Conn, error),
	overrideUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error),
) (func(ctx context.Context, network, addr string) (net.Conn, error), func(ctx context.Context, network, addr string) (*net.UDPConn, error)) {
	directTCP := overrideTCP
	directUDP := overrideUDP
	if directTCP != nil && directUDP != nil {
		return directTCP, directUDP
	}
	var provider func() platform.PhysicalEgressInfo
	if prov, ok := dev.(platform.PhysicalEgressProvider); ok {
		provider = prov.PhysicalEgress
	}
	physTCP, physUDP := platform.NewDynamicPhysicalDirectDialer(provider)
	if directTCP == nil {
		directTCP = physTCP
	}
	if directUDP == nil {
		directUDP = physUDP
	}
	return directTCP, directUDP
}

// HelperKillSwitchHook implements core.KillSwitchHook and platform.BypassRouteUpdater
// by forwarding Kill Switch operations to the privileged TUN helper.
type HelperKillSwitchHook struct {
	endpoint string
}

// NewHelperKillSwitchHook creates a HelperKillSwitchHook targeting endpoint.
func NewHelperKillSwitchHook(endpoint string) *HelperKillSwitchHook {
	return &HelperKillSwitchHook{endpoint: endpoint}
}

// Engage activates Kill Switch blocking via the helper while allowing bypassIPs.
func (h *HelperKillSwitchHook) Engage(bypassIPs []netip.Addr) error {
	return CallHelperKillSwitch(h.endpoint, "engage", bypassIPs)
}

// Disengage removes Kill Switch blocking via the helper.
func (h *HelperKillSwitchHook) Disengage() error {
	return CallHelperKillSwitch(h.endpoint, "disengage", nil)
}

// UpdateBypassIPs refreshes the Kill Switch bypass IP set via the helper.
func (h *HelperKillSwitchHook) UpdateBypassIPs(bypassIPs []netip.Addr) error {
	return CallHelperKillSwitch(h.endpoint, "update_bypass", bypassIPs)
}

// OpenHelperTun connects to the privileged TUN helper over local IPC,
// requests tun.up, and wraps either the returned OS TUN + lease descriptors
// (Unix SCM_RIGHTS) or per-session Named Pipe data channel (Windows) so packet
// I/O runs in the unprivileged client and Close() or process crash/SIGKILL
// triggers immediate clean teardown on the helper.
func OpenHelperTun(ctx context.Context, endpoint string, cfg platform.TunConfig) (platform.TunDevice, error) {
	return OpenHelperTunWithOptions(ctx, endpoint, cfg, HelperTunOptions{})
}

// OpenHelperTunWithOptions is like OpenHelperTun but also transmits per-session
// helper options such as KillSwitch crash protection.
func OpenHelperTunWithOptions(ctx context.Context, endpoint string, cfg platform.TunConfig, opts HelperTunOptions) (platform.TunDevice, error) {
	bypass := make([]string, 0, len(cfg.BypassIPs))
	for _, ip := range cfg.BypassIPs {
		bypass = append(bypass, ip.String())
	}
	var bypassCIDRs []string
	if len(cfg.BypassCIDRs) > 0 {
		bypassCIDRs = make([]string, 0, len(cfg.BypassCIDRs))
		for _, pfx := range cfg.BypassCIDRs {
			if pfx.IsValid() {
				bypassCIDRs = append(bypassCIDRs, pfx.Masked().String())
			}
		}
	}
	routeDefault := cfg.RouteDefault
	rawParams, err := json.Marshal(HelperTunUpParams{
		Name:              cfg.Name,
		MTU:               cfg.MTU,
		IPv4CIDR:          cfg.IPv4CIDR,
		IPv6CIDR:          cfg.IPv6CIDR,
		DNSServers:        cfg.DNSServers,
		BypassIPs:         bypass,
		BypassEndpoints:   cfg.BypassEndpoints,
		BypassCIDRs:       bypassCIDRs,
		AllowDirectBypass: cfg.AllowDirectBypass,
		HostIPs:           opts.HostIPs,
		KillSwitch:        opts.KillSwitch,
		RouteDefault:      &routeDefault,
	})
	if err != nil {
		return nil, fmt.Errorf("encode helper tun.up parameters: %w", err)
	}

	resp, fds, err := platform.CallIPCWithFDs(ctx, endpoint, platform.IPCRequest{
		ID:     "tun-up",
		Op:     platform.IPCOpTunUp,
		Params: rawParams,
	})
	if err != nil {
		CloseRawFDs(fds)
		return nil, fmt.Errorf("helper tun.up IPC failed: %w", err)
	}
	if !resp.OK {
		CloseRawFDs(fds)
		return nil, fmt.Errorf("helper tun.up rejected: %s", profiles.SanitizeText(resp.Error))
	}

	var st HelperTunStatus
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &st); err != nil {
			CloseRawFDs(fds)
			_ = CallHelperTunDown(endpoint)
			return nil, fmt.Errorf("decode helper tun.up status: %w", err)
		}
	}

	name := strings.TrimSpace(st.Name)
	if name == "" {
		name = cfg.Name
	}
	mtu := st.MTU
	if mtu == 0 {
		mtu = cfg.MTU
	}
	egress := platform.PhysicalEgressInfo{
		IPv4Dev:     strings.TrimSpace(st.PhysDev4),
		IPv6Dev:     strings.TrimSpace(st.PhysDev6),
		IPv4IfIndex: st.PhysIfIdx4,
		IPv6IfIndex: st.PhysIfIdx6,
	}

	if len(fds) > 0 {
		tunFD := fds[0]
		leaseFD := -1
		if len(fds) >= 2 {
			leaseFD = fds[1]
		}
		if runtime.GOOS == "linux" && opts.KillSwitch && (cfg.AllowDirectBypass || len(bypassCIDRs) > 0) {
			if len(fds) != 3 {
				_ = CallHelperTunDown(endpoint)
				CloseRawFDs(fds)
				return nil, errors.New("helper lacks strict split socket support, update the helper")
			}
			marker, err := platform.OpenDirectMarker(fds[2])
			if err != nil {
				_ = CallHelperTunDown(endpoint)
				CloseRawFDs(fds[:2])
				return nil, fmt.Errorf("attach split socket channel: %w", err)
			}
			egress.Marker = marker
		} else if len(fds) > 2 {
			CloseRawFDs(fds[2:])
		}
		// OpenTunFromFDWithLease invokes onClose (explicit tun.down) strictly
		// BEFORE closing leaseFD, so graceful Close() triggers tun.down without
		// engaging Kill Switch, while SIGKILL closes leaseFD without tun.down.
		dev, err := platform.OpenTunFromFDWithLease(tunFD, leaseFD, name, mtu, func() error {
			return CallHelperTunDown(endpoint)
		})
		if err != nil {
			if egress.Marker != nil {
				_ = egress.Marker.Close()
			}
			_ = CallHelperTunDown(endpoint)
			return nil, fmt.Errorf("attach helper TUN descriptor: %w", err)
		}
		return &HelperTunDevice{TunDevice: dev, endpoint: endpoint, egress: egress}, nil
	}

	if pipeName := strings.TrimSpace(st.DataPipe); pipeName != "" {
		// DialTunDataPipe / streamTunDevice.Close invokes onClose (explicit
		// tun.down) strictly BEFORE closing the data pipe.
		dev, err := platform.DialTunDataPipe(ctx, pipeName, name, mtu, func() error {
			return CallHelperTunDown(endpoint)
		})
		if err != nil {
			_ = CallHelperTunDown(endpoint)
			return nil, fmt.Errorf("connect helper TUN data pipe: %w", err)
		}
		return &HelperTunDevice{TunDevice: dev, endpoint: endpoint, egress: egress}, nil
	}

	_ = CallHelperTunDown(endpoint)
	return nil, errors.New("helper tun.up did not provide a TUN data descriptor or data pipe")
}
