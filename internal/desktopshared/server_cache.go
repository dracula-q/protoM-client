// Package desktopshared contains desktop runtime helpers shared between the
// CLI/helper binary (cmd/protom-desktop) and the native Gio GUI backend
// (internal/gui), including TUN server address caching and privileged helper IPC.
package desktopshared

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/platform"
)

// DefaultHostCacheTTL is the maximum age of saved server/relay hostname
// resolutions used as fallback when reconnecting while Kill Switch blocks DNS.
const DefaultHostCacheTTL = 24 * time.Hour

// BypassRouteUpdater aliases platform.BypassRouteUpdater for live TUN/Kill Switch route refreshes.
type BypassRouteUpdater = platform.BypassRouteUpdater

// ServerAddrCache caches pre-resolved protoM server and relay IPs for TUN mode
// so transport TCP and UDP dialing never recurse into TUN DNS or dial an IP
// that lacks a host bypass route. It supports refreshing resolutions and
// updating bypass routes when the host network changes.
type dynamicUDPPortRange struct {
	host string
	lo   uint16
	hi   uint16
}

type ServerAddrCache struct {
	mu                    sync.RWMutex
	servers               []config.Link
	hosts                 []string
	resolver              func(ctx context.Context, host string) ([]netip.Addr, error)
	fallbackLookup        func(host string) []netip.Addr
	byHost                map[string][]netip.Addr
	freshByHost           map[string][]netip.Addr
	bypassIPs             []netip.Addr
	dynamicUDPPorts       []dynamicUDPPortRange
	tunActive             bool
	onBypassUpdate        func([]netip.Addr) error
	onBypassDetailsUpdate func(ips []netip.Addr, endpoints []platform.BypassEndpoint, freshHostIPs map[string][]string) error
}

func defaultNetIPResolver(ctx context.Context, host string) ([]netip.Addr, error) {
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(rctx, "ip", host)
}

func normalizeCacheHost(hp string) string {
	hp = strings.TrimSpace(hp)
	if hp == "" {
		return ""
	}
	host := hp
	if h, _, err := net.SplitHostPort(hp); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	return strings.ToLower(host)
}

func extractServerHosts(servers []config.Link) []string {
	var hosts []string
	seen := make(map[string]bool)
	add := func(hp string) {
		h := normalizeCacheHost(hp)
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		hosts = append(hosts, h)
	}
	for _, s := range servers {
		add(s.Server)
		for _, v := range s.Via {
			add(v)
		}
	}
	return hosts
}

func orderAddrsPreferV4(addrs []netip.Addr) []netip.Addr {
	var v4, v6 []netip.Addr
	seen := make(map[netip.Addr]bool, len(addrs))
	for _, ip := range addrs {
		if !ip.IsValid() {
			continue
		}
		u := ip.Unmap()
		if seen[u] {
			continue
		}
		seen[u] = true
		if u.Is4() {
			v4 = append(v4, u)
		} else {
			v6 = append(v6, u)
		}
	}
	return append(v4, v6...)
}

// NewServerAddrCache creates a pre-resolved server/relay address cache for servers.
func NewServerAddrCache(servers []config.Link, resolver func(ctx context.Context, host string) ([]netip.Addr, error)) *ServerAddrCache {
	if resolver == nil {
		resolver = defaultNetIPResolver
	}
	return &ServerAddrCache{
		servers:     slices.Clone(servers),
		hosts:       extractServerHosts(servers),
		resolver:    resolver,
		byHost:      make(map[string][]netip.Addr),
		freshByHost: make(map[string][]netip.Addr),
	}
}

// SetFallbackLookup registers a TTL-bounded fallback address source (such as
// helper-cached or disk-cached server IPs) consulted by Prime when live system
// DNS is unavailable (for example, while Kill Switch is actively blocking).
func (c *ServerAddrCache) SetFallbackLookup(fn func(host string) []netip.Addr) {
	c.mu.Lock()
	c.fallbackLookup = fn
	c.mu.Unlock()
}

// Prime resolves all configured server and relay hostnames before TUN routes
// and DNS are switched, populating the bypass IP list and host cache.
func (c *ServerAddrCache) Prime(ctx context.Context) []netip.Addr {
	c.mu.RLock()
	fallback := c.fallbackLookup
	c.mu.RUnlock()

	byHost := make(map[string][]netip.Addr, len(c.hosts))
	freshByHost := make(map[string][]netip.Addr, len(c.hosts))
	var bypass []netip.Addr
	seen := make(map[netip.Addr]bool)

	for _, host := range c.hosts {
		var resolved []netip.Addr
		fresh := false
		if ip, err := netip.ParseAddr(host); err == nil {
			resolved = []netip.Addr{ip.Unmap()}
		} else if addrs, err := c.resolver(ctx, host); err == nil {
			resolved = orderAddrsPreferV4(addrs)
			fresh = len(resolved) > 0
		}
		if len(resolved) == 0 && fallback != nil {
			resolved = orderAddrsPreferV4(fallback(host))
		}
		if len(resolved) == 0 {
			continue
		}
		byHost[host] = resolved
		if fresh {
			freshByHost[host] = resolved
		}
		for _, u := range resolved {
			if !seen[u] {
				seen[u] = true
				bypass = append(bypass, u)
			}
		}
	}

	c.mu.Lock()
	c.byHost = byHost
	c.freshByHost = freshByHost
	c.bypassIPs = bypass
	out := slices.Clone(bypass)
	c.mu.Unlock()
	return out
}

// PrimeAndValidate runs Prime and verifies that at least one configured server
// chain (including its mandatory Via relay entry when configured) resolved to
// at least one IP address. Callers must check this BEFORE switching TUN routes
// or disengaging an active Kill Switch.
func (c *ServerAddrCache) PrimeAndValidate(ctx context.Context) ([]netip.Addr, error) {
	bypass := c.Prime(ctx)
	if err := c.ValidateReachable(); err != nil {
		return nil, err
	}
	return bypass, nil
}

// ValidateReachable reports nil if at least one configured server link has a
// resolved dialable target (either its direct Server host, or at least one Via
// relay host when Via is configured).
func (c *ServerAddrCache) ValidateReachable() error {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if len(c.servers) == 0 {
		return nil
	}
	hasHost := func(hp string) bool {
		h := normalizeCacheHost(hp)
		if h == "" {
			return false
		}
		if _, err := netip.ParseAddr(h); err == nil {
			return true
		}
		return len(c.byHost[h]) > 0
	}

	var unresolved []string
	seenUnresolved := make(map[string]bool)
	addUnresolved := func(hp string) {
		h := normalizeCacheHost(hp)
		if h != "" && !seenUnresolved[h] {
			seenUnresolved[h] = true
			unresolved = append(unresolved, h)
		}
	}

	for _, srv := range c.servers {
		if len(srv.Via) > 0 {
			relayOK := false
			for _, via := range srv.Via {
				if hasHost(via) {
					relayOK = true
					break
				}
			}
			if relayOK {
				return nil
			}
			for _, via := range srv.Via {
				addUnresolved(via)
			}
		} else {
			if hasHost(srv.Server) {
				return nil
			}
			addUnresolved(srv.Server)
		}
	}
	sort.Strings(unresolved)
	if len(unresolved) == 0 {
		return fmt.Errorf("no dialable VPN server address resolved before TUN setup")
	}
	return fmt.Errorf("cannot resolve any VPN server address before TUN setup (%s)", strings.Join(unresolved, ", "))
}

func buildHostIPMapFor(byHost map[string][]netip.Addr) map[string][]string {
	out := make(map[string][]string, len(byHost))
	for host, addrs := range byHost {
		if _, err := netip.ParseAddr(host); err == nil {
			continue
		}
		if len(addrs) == 0 {
			continue
		}
		strs := make([]string, 0, len(addrs))
		for _, a := range addrs {
			if a.IsValid() {
				strs = append(strs, a.Unmap().String())
			}
		}
		if len(strs) > 0 {
			out[host] = strs
		}
	}
	return out
}

// HostIPMap returns a snapshot of resolved non-literal hostnames to IP strings
// (including entries populated from TTL-bounded fallback caches).
func (c *ServerAddrCache) HostIPMap() map[string][]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return buildHostIPMapFor(c.byHost)
}

// FreshHostIPMap returns ONLY non-literal hostnames freshly resolved via live
// DNS (excluding entries loaded from disk/helper fallback caches) so offline
// reconnects never extend stale cache TTLs indefinitely.
func (c *ServerAddrCache) FreshHostIPMap() map[string][]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return buildHostIPMapFor(c.freshByHost)
}

// SetTunActive marks whether host DNS/routes are currently directed into TUN.
// While active, Resolve refuses uncached system DNS lookups to avoid recursion.
func (c *ServerAddrCache) SetTunActive(active bool) {
	c.mu.Lock()
	c.tunActive = active
	c.mu.Unlock()
}

// SetBypassUpdater registers the callback used to push updated bypass routes
// to the live TUN device or privileged helper.
func (c *ServerAddrCache) SetBypassUpdater(fn func([]netip.Addr) error) {
	c.mu.Lock()
	c.onBypassUpdate = fn
	c.mu.Unlock()
}

// SetBypassDetailsUpdater registers a callback that receives the exact new
// bypass IPs, scoped server endpoints, and freshly resolved host->IP map BEFORE
// Refresh exposes new IPs to ResolveAll.
func (c *ServerAddrCache) SetBypassDetailsUpdater(fn func(ips []netip.Addr, endpoints []platform.BypassEndpoint, freshHostIPs map[string][]string) error) {
	c.mu.Lock()
	c.onBypassDetailsUpdate = fn
	c.mu.Unlock()
}

func buildBypassEndpointsFor(servers []config.Link, byHost map[string][]netip.Addr, dynUDP []dynamicUDPPortRange) []platform.BypassEndpoint {
	var out []platform.BypassEndpoint
	seen := make(map[platform.BypassEndpoint]bool)
	addHost := func(hostPort string, extraLow, extraHigh int, proto string) {
		host := normalizeCacheHost(hostPort)
		if host == "" {
			return
		}
		var port uint16
		if _, pStr, err := net.SplitHostPort(strings.TrimSpace(hostPort)); err == nil {
			if pNum, perr := strconv.Atoi(pStr); perr == nil && pNum > 0 && pNum <= 65535 {
				port = uint16(pNum)
			} else if pNum, perr := net.LookupPort("tcp", pStr); perr == nil && pNum > 0 && pNum <= 65535 {
				port = uint16(pNum)
			}
		}
		var ips []netip.Addr
		if ip, err := netip.ParseAddr(host); err == nil {
			ips = []netip.Addr{ip.Unmap()}
		} else {
			ips = byHost[host]
		}
		for _, ip := range ips {
			u := ip.Unmap()
			if !u.IsValid() || u.IsLoopback() || u.IsUnspecified() {
				continue
			}
			if port > 0 {
				ep := platform.BypassEndpoint{IP: u, PortLow: port, PortHigh: port, Proto: proto}
				if !seen[ep] {
					seen[ep] = true
					out = append(out, ep)
				}
			}
			if extraLow > 0 && extraHigh >= extraLow && extraHigh <= 65535 {
				ep := platform.BypassEndpoint{
					IP:       u,
					PortLow:  uint16(extraLow),
					PortHigh: uint16(extraHigh),
					Proto:    proto,
				}
				if !seen[ep] {
					seen[ep] = true
					out = append(out, ep)
				}
			}
			if port == 0 && !(extraLow > 0 && extraHigh >= extraLow) {
				ep := platform.BypassEndpoint{IP: u, Proto: proto}
				if !seen[ep] {
					seen[ep] = true
					out = append(out, ep)
				}
			}
		}
	}

	for _, srv := range servers {
		if len(srv.Via) > 0 {
			for _, via := range srv.Via {
				addHost(via, 0, 0, "tcp")
			}
			// Direct UDP (when enabled) still targets the exit server host/port.
			addHost(srv.Server, srv.PortLow, srv.PortHigh, "udp")
		} else {
			addHost(srv.Server, srv.PortLow, srv.PortHigh, "")
		}
	}
	for _, r := range dynUDP {
		if r.host == "" || r.lo == 0 {
			continue
		}
		hi := r.hi
		if hi < r.lo {
			hi = r.lo
		}
		var ips []netip.Addr
		if ip, err := netip.ParseAddr(r.host); err == nil {
			ips = []netip.Addr{ip.Unmap()}
		} else {
			ips = byHost[r.host]
		}
		for _, ip := range ips {
			u := ip.Unmap()
			if !u.IsValid() || u.IsLoopback() || u.IsUnspecified() {
				continue
			}
			ep := platform.BypassEndpoint{
				IP:       u,
				PortLow:  r.lo,
				PortHigh: hi,
				Proto:    "udp",
			}
			if !seen[ep] {
				seen[ep] = true
				out = append(out, ep)
			}
		}
	}
	return out
}

// RecordServerUDPPorts registers a dynamically negotiated server UDP port range
// (learned from BindUDP over TCP when server udp_listen differs from TCP link
// ports). If the range is new and TUN is active with a bypassDetailsUpdater,
// the updater is invoked synchronously so OS policy routing and Kill Switch
// exempt the UDP range BEFORE the first outer UDP packet is transmitted.
func (c *ServerAddrCache) RecordServerUDPPorts(host string, lo, hi uint16) {
	if c == nil || lo == 0 {
		return
	}
	if hi < lo {
		hi = lo
	}
	key := normalizeCacheHost(host)
	if key == "" {
		return
	}

	c.mu.Lock()
	entry := dynamicUDPPortRange{host: key, lo: lo, hi: hi}
	for _, existing := range c.dynamicUDPPorts {
		if existing == entry {
			c.mu.Unlock()
			return
		}
	}
	c.dynamicUDPPorts = append(c.dynamicUDPPorts, entry)
	if ip, err := netip.ParseAddr(key); err == nil {
		u := ip.Unmap()
		if u.IsValid() && !u.IsLoopback() && !u.IsUnspecified() && !slices.Contains(c.bypassIPs, u) {
			c.bypassIPs = append(c.bypassIPs, u)
		}
	}
	tunActive := c.tunActive
	detailsUpdater := c.onBypassDetailsUpdate
	var ips []netip.Addr
	var endpoints []platform.BypassEndpoint
	var fresh map[string][]string
	if tunActive && detailsUpdater != nil {
		ips = slices.Clone(c.bypassIPs)
		endpoints = buildBypassEndpointsFor(c.servers, c.byHost, c.dynamicUDPPorts)
		fresh = buildHostIPMapFor(c.freshByHost)
	}
	c.mu.Unlock()

	if tunActive && detailsUpdater != nil && len(endpoints) > 0 {
		_ = detailsUpdater(ips, endpoints, fresh)
	}
}

// BypassEndpoints returns scoped (IP, proto, portLow..portHigh) bypass rules
// for every resolved server and Via relay in the cache so Linux policy routing
// and nftables only exempt actual VPN service ports instead of all ports on the
// server IP.
func (c *ServerAddrCache) BypassEndpoints() []platform.BypassEndpoint {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return buildBypassEndpointsFor(c.servers, c.byHost, c.dynamicUDPPorts)
}

// BypassIPs returns a copy of the currently cached bypass IP list.
func (c *ServerAddrCache) BypassIPs() []netip.Addr {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Clone(c.bypassIPs)
}

// Resolve returns the primary cached IP for host. While TUN is active, it never
// falls back to system DNS for uncached hosts (preventing DNS recursion and
// dialing IPs without bypass routes).
func (c *ServerAddrCache) Resolve(ctx context.Context, host string) (net.IP, error) {
	ips, err := c.ResolveAll(ctx, host)
	if err != nil {
		return nil, err
	}
	return ips[0], nil
}

// ResolveAll returns all cached IPs (ordered IPv4-then-IPv6) for host so the
// transport dialer can fail over across multiple A/AAAA records without
// re-querying system DNS while TUN is active.
func (c *ServerAddrCache) ResolveAll(ctx context.Context, host string) ([]net.IP, error) {
	key := normalizeCacheHost(host)
	if key == "" {
		return nil, fmt.Errorf("empty server host")
	}
	if ip, err := netip.ParseAddr(key); err == nil {
		u := ip.Unmap()
		return []net.IP{net.IP(slices.Clone(u.AsSlice()))}, nil
	}

	c.mu.RLock()
	ips := slices.Clone(c.byHost[key])
	tunActive := c.tunActive
	c.mu.RUnlock()

	if len(ips) > 0 {
		out := make([]net.IP, len(ips))
		for i, a := range ips {
			out[i] = net.IP(slices.Clone(a.AsSlice()))
		}
		return out, nil
	}
	if tunActive {
		return nil, fmt.Errorf("server host %q is not in pre-resolved TUN bypass cache", key)
	}

	addrs, err := c.resolver(ctx, key)
	if err != nil {
		return nil, err
	}
	ordered := orderAddrsPreferV4(addrs)
	if len(ordered) == 0 {
		return nil, fmt.Errorf("no IP addresses found for %q", key)
	}

	c.mu.Lock()
	c.byHost[key] = ordered
	c.freshByHost[key] = ordered
	seen := make(map[netip.Addr]bool, len(c.bypassIPs))
	for _, existing := range c.bypassIPs {
		seen[existing] = true
	}
	for _, u := range ordered {
		if !seen[u] {
			seen[u] = true
			c.bypassIPs = append(c.bypassIPs, u)
		}
	}
	c.mu.Unlock()
	out := make([]net.IP, len(ordered))
	for i, a := range ordered {
		out[i] = net.IP(slices.Clone(a.AsSlice()))
	}
	return out, nil
}

// Refresh re-applies existing bypass routes (for a new physical gateway) and
// re-resolves server hostnames. Any newly resolved IPs are installed into OS
// bypass routes BEFORE updating the in-memory lookup cache so dialing never
// targets an IP without a bypass route.
func (c *ServerAddrCache) Refresh(ctx context.Context) error {
	c.mu.RLock()
	prevBypass := slices.Clone(c.bypassIPs)
	prevByHost := make(map[string][]netip.Addr, len(c.byHost))
	for k, v := range c.byHost {
		prevByHost[k] = slices.Clone(v)
	}
	servers := slices.Clone(c.servers)
	dynUDP := slices.Clone(c.dynamicUDPPorts)
	updater := c.onBypassUpdate
	detailsUpdater := c.onBypassDetailsUpdate
	hosts := slices.Clone(c.hosts)
	c.mu.RUnlock()

	pushUpdate := func(ips []netip.Addr, byHost map[string][]netip.Addr, freshByHost map[string][]netip.Addr) error {
		if detailsUpdater != nil {
			return detailsUpdater(ips, buildBypassEndpointsFor(servers, byHost, dynUDP), buildHostIPMapFor(freshByHost))
		}
		if updater != nil {
			return updater(ips)
		}
		return nil
	}

	// Step 1: Re-apply existing bypass routes immediately so traffic to known
	// server IPs survives a gateway/interface switch before re-resolution.
	if len(prevBypass) > 0 {
		if err := pushUpdate(prevBypass, prevByHost, nil); err != nil {
			return fmt.Errorf("refresh existing bypass routes: %w", err)
		}
	}

	// Step 2: Re-resolve configured server/relay hostnames, retaining prior
	// addresses for any host whose lookup transiently fails.
	nextByHost := make(map[string][]netip.Addr, len(hosts))
	nextFreshByHost := make(map[string][]netip.Addr, len(hosts))
	var nextBypass []netip.Addr
	seen := make(map[netip.Addr]bool)

	for _, host := range hosts {
		var resolved []netip.Addr
		fresh := false
		if ip, err := netip.ParseAddr(host); err == nil {
			resolved = []netip.Addr{ip.Unmap()}
		} else if addrs, err := c.resolver(ctx, host); err == nil {
			resolved = orderAddrsPreferV4(addrs)
			fresh = len(resolved) > 0
		}
		if len(resolved) == 0 {
			resolved = prevByHost[host]
		}
		if len(resolved) == 0 {
			continue
		}
		nextByHost[host] = resolved
		if fresh {
			nextFreshByHost[host] = resolved
		}
		for _, u := range resolved {
			if !seen[u] {
				seen[u] = true
				nextBypass = append(nextBypass, u)
			}
		}
	}

	// Step 3: If the bypass set changed, was previously empty, or fresh DNS
	// answers arrived (so helper host-cache TTL stays fresh across >24h
	// sessions), push the updated bypass routes/endpoints/host-cache BEFORE
	// exposing new IPs to Resolve().
	if len(nextBypass) > 0 && (!slices.Equal(prevBypass, nextBypass) || (detailsUpdater != nil && len(nextFreshByHost) > 0)) {
		if err := pushUpdate(nextBypass, nextByHost, nextFreshByHost); err != nil {
			return fmt.Errorf("update bypass routes: %w", err)
		}
	}

	c.mu.Lock()
	c.byHost = nextByHost
	if len(nextFreshByHost) > 0 {
		for k, v := range nextFreshByHost {
			c.freshByHost[k] = v
		}
	}
	c.bypassIPs = nextBypass
	c.mu.Unlock()
	return nil
}

type persistedHostCacheEntry struct {
	IPs       []string  `json:"ips"`
	ExpiresAt time.Time `json:"expires_at"`
}

const hostCacheFileName = "server_dns_cache.json"

// LoadPersistedHostCache reads non-expired server hostname -> IP mappings from
// stateDir/server_dns_cache.json. Missing or unreadable files return an empty map.
func LoadPersistedHostCache(stateDir string, now time.Time) map[string][]netip.Addr {
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, hostCacheFileName))
	if err != nil {
		return nil
	}
	var entries map[string]persistedHostCacheEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	out := make(map[string][]netip.Addr, len(entries))
	for host, e := range entries {
		if !e.ExpiresAt.After(now) {
			continue
		}
		var addrs []netip.Addr
		for _, s := range e.IPs {
			if ip, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
				addrs = append(addrs, ip.Unmap())
			}
		}
		if ordered := orderAddrsPreferV4(addrs); len(ordered) > 0 {
			out[normalizeCacheHost(host)] = ordered
		}
	}
	return out
}

// SavePersistedHostCache merges resolved hostIPs into stateDir/server_dns_cache.json
// with the given TTL, pruning expired entries and writing atomically.
func SavePersistedHostCache(stateDir string, hostIPs map[string][]string, ttl time.Duration, now time.Time) error {
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" || len(hostIPs) == 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = DefaultHostCacheTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	path := filepath.Join(stateDir, hostCacheFileName)
	existing := make(map[string]persistedHostCacheEntry)
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &existing)
	}
	merged := make(map[string]persistedHostCacheEntry, len(existing)+len(hostIPs))
	for host, e := range existing {
		if e.ExpiresAt.After(now) && len(e.IPs) > 0 {
			merged[normalizeCacheHost(host)] = e
		}
	}
	exp := now.Add(ttl)
	for host, ips := range hostIPs {
		norm := normalizeCacheHost(host)
		if norm == "" || len(ips) == 0 {
			continue
		}
		if _, err := netip.ParseAddr(norm); err == nil {
			continue
		}
		merged[norm] = persistedHostCacheEntry{
			IPs:       slices.Clone(ips),
			ExpiresAt: exp,
		}
	}
	if len(merged) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, ".dns-cache-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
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

// BuildFallbackHostLookup constructs a TTL-bounded fallback hostname lookup
// function used when live system DNS fails before TUN startup (for example,
// when reconnecting after Kill Switch has blocked external DNS resolvers).
// It consults both the privileged helper's in-memory TTL host cache (which
// works even in --memory-only mode) and, when persistent, stateDir's disk cache.
func BuildFallbackHostLookup(stateDir string, memoryOnly bool, helperEndpoint string) func(host string) []netip.Addr {
	var (
		once   sync.Once
		cached map[string][]netip.Addr
	)
	load := func() map[string][]netip.Addr {
		once.Do(func() {
			merged := make(map[string][]netip.Addr)
			if !memoryOnly && strings.TrimSpace(stateDir) != "" {
				for h, ips := range LoadPersistedHostCache(stateDir, time.Now().UTC()) {
					merged[h] = append(merged[h], ips...)
				}
			}
			ep := strings.TrimSpace(helperEndpoint)
			if ep == "" {
				if resolved, err := ResolveHelperEndpoint(""); err == nil {
					ep = resolved
				}
			}
			if ep != "" {
				if st, err := CallHelperKillSwitchStatusFull(ep); err == nil && len(st.CachedHosts) > 0 {
					for h, strs := range st.CachedHosts {
						norm := normalizeCacheHost(h)
						if norm == "" {
							continue
						}
						for _, s := range strs {
							if ip, perr := netip.ParseAddr(strings.TrimSpace(s)); perr == nil {
								merged[norm] = append(merged[norm], ip.Unmap())
							}
						}
					}
				}
			}
			for h, ips := range merged {
				merged[h] = orderAddrsPreferV4(ips)
			}
			cached = merged
		})
		return cached
	}
	return func(host string) []netip.Addr {
		m := load()
		return slices.Clone(m[normalizeCacheHost(host)])
	}
}

// ActiveNetworkFingerprint returns a deterministic snapshot string of active
// non-loopback network interfaces, addresses, and system default routes
// (IPv4 and IPv6), excluding excludeIfName.
func ActiveNetworkFingerprint(excludeIfName string) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var parts []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if excludeIfName != "" && strings.EqualFold(iface.Name, excludeIfName) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil || len(addrs) == 0 {
			continue
		}
		var aStrs []string
		for _, a := range addrs {
			aStrs = append(aStrs, a.String())
		}
		sort.Strings(aStrs)
		parts = append(parts, iface.Name+"="+strings.Join(aStrs, ","))
	}
	sort.Strings(parts)
	if routesFP := platform.DefaultRoutesFingerprint(excludeIfName); routesFP != "" {
		parts = append(parts, "routes="+routesFP)
	}
	return strings.Join(parts, ";")
}

// WatchNetworkChanges polls ActiveNetworkFingerprint and calls onChange
// whenever the active host network interface set or default gateway changes
// until ctx is cancelled.
func WatchNetworkChanges(ctx context.Context, excludeIfName string, interval time.Duration, onChange func(context.Context)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	last := ActiveNetworkFingerprint(excludeIfName)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cur := ActiveNetworkFingerprint(excludeIfName)
			if cur != "" && cur != last {
				last = cur
				if onChange != nil {
					onChange(ctx)
				}
			}
		}
	}
}
