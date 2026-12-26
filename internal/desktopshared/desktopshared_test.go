package desktopshared

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/platform"
)

func TestServerAddrCachePrimeResolveAndRefreshOrdering(t *testing.T) {
	servers := []config.Link{
		{
			Server: "edge.example.com:443",
			Via:    []string{"198.51.100.7:443"},
		},
	}

	var phase atomic.Int32
	resolver := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "edge.example.com" {
			return nil, errors.New("unexpected host")
		}
		if phase.Load() == 0 {
			return []netip.Addr{
				netip.MustParseAddr("2001:db8::1"),
				netip.MustParseAddr("203.0.113.10"),
			}, nil
		}
		return []netip.Addr{netip.MustParseAddr("203.0.113.20")}, nil
	}

	cache := NewServerAddrCache(servers, resolver)
	bypass := cache.Prime(context.Background())
	if len(bypass) != 3 {
		t.Fatalf("expected 3 bypass IPs (v4+v6+via), got %v", bypass)
	}

	// IPv4 preferred over IPv6.
	ip, err := cache.Resolve(context.Background(), "edge.example.com:443")
	if err != nil || ip.String() != "203.0.113.10" {
		t.Fatalf("expected IPv4 203.0.113.10, got %v err=%v", ip, err)
	}

	// While TUN active, uncached hosts must fail instead of recursing into DNS.
	cache.SetTunActive(true)
	if _, err := cache.Resolve(context.Background(), "uncached.example.com"); err == nil {
		t.Fatalf("expected error resolving uncached host while TUN active")
	}

	// Verify Refresh calls updater with new IPs BEFORE exposing them in Resolve.
	var updates [][]netip.Addr
	var resolvedDuringSecondUpdate string
	cache.SetBypassUpdater(func(ips []netip.Addr) error {
		updates = append(updates, ips)
		if len(updates) == 2 {
			cur, _ := cache.Resolve(context.Background(), "edge.example.com")
			resolvedDuringSecondUpdate = cur.String()
		}
		return nil
	})

	phase.Store(1)
	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if len(updates) != 2 {
		t.Fatalf("expected 2 bypass updates (existing + updated), got %d", len(updates))
	}
	if resolvedDuringSecondUpdate != "203.0.113.10" {
		t.Fatalf("expected old IP during bypass update before swap, got %q", resolvedDuringSecondUpdate)
	}
	after, err := cache.Resolve(context.Background(), "edge.example.com")
	if err != nil || after.String() != "203.0.113.20" {
		t.Fatalf("expected updated IP 203.0.113.20, got %v err=%v", after, err)
	}
}

func TestResolveHelperEndpointAndUnavailableProbe(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexistent.sock")
	ep, err := ResolveHelperEndpoint(" " + missing + " ")
	if err != nil || ep != missing {
		t.Fatalf("ResolveHelperEndpoint got (%q, %v), want (%q, nil)", ep, err, missing)
	}
	if IsHelperAvailable(missing) {
		t.Fatalf("expected unavailable helper at %s", missing)
	}
}

func TestResolveHelperEndpointAutoDiscoveryAcrossCandidates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket candidate discovery test")
	}
	dir, err := os.MkdirTemp("", "pm-hlpcand-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	dead1 := filepath.Join(dir, "dead1.sock")
	live2 := filepath.Join(dir, "live2.sock")
	dead3 := filepath.Join(dir, "dead3.sock")

	srv, err := platform.NewIPCServer(live2, func(_ context.Context, _ platform.IPCPeer, req platform.IPCRequest) (any, error) {
		if req.Op == platform.IPCOpTunStatus {
			return HelperTunStatus{Active: false}, nil
		}
		return nil, platform.ErrIPCUnknownOp
	})
	if err != nil {
		t.Fatalf("NewIPCServer: %v", err)
	}
	go srv.Serve()

	origProvider := helperCandidateProvider
	t.Cleanup(func() {
		helperCandidateProvider = origProvider
		_ = srv.Close()
	})
	helperCandidateProvider = func() []string {
		return []string{dead1, live2, dead3}
	}

	// Auto-discovery must skip non-listening dead1 and pick live2.
	ep, err := ResolveHelperEndpoint("")
	if err != nil || ep != live2 {
		t.Fatalf("ResolveHelperEndpoint(\"\") = (%q, %v), want (%q, nil)", ep, err, live2)
	}
	if !IsHelperAvailable("") {
		t.Fatalf("expected IsHelperAvailable(\"\") == true when candidate #2 is live")
	}

	// Explicit endpoint overrides candidate discovery.
	epExp, err := ResolveHelperEndpoint(dead3)
	if err != nil || epExp != dead3 {
		t.Fatalf("ResolveHelperEndpoint(dead3) = (%q, %v), want (%q, nil)", epExp, err, dead3)
	}
	if IsHelperAvailable(dead3) {
		t.Fatalf("expected IsHelperAvailable(dead3) == false")
	}

	// Once live2 stops, IsHelperAvailable returns false and ResolveHelperEndpoint falls back to primary candidate dead1.
	_ = srv.Close()
	if IsHelperAvailable("") {
		t.Fatalf("expected IsHelperAvailable(\"\") == false after helper shutdown")
	}
	epFallback, err := ResolveHelperEndpoint("")
	if err != nil || epFallback != dead1 {
		t.Fatalf("ResolveHelperEndpoint(\"\") fallback = (%q, %v), want (%q, nil)", epFallback, err, dead1)
	}
}

type egressStubTun struct {
	egress platform.PhysicalEgressInfo
}

func (e egressStubTun) ReadPacket([]byte) (int, error)              { return 0, nil }
func (e egressStubTun) WritePacket([]byte) (int, error)             { return 0, nil }
func (e egressStubTun) MTU() int                                    { return 1400 }
func (e egressStubTun) Name() string                                { return "stub0" }
func (e egressStubTun) Close() error                                { return nil }
func (e egressStubTun) PhysicalEgress() platform.PhysicalEgressInfo { return e.egress }

func TestResolveDirectDialersPreservesOverridesAndBuildsPhysicalDialers(t *testing.T) {
	dev := egressStubTun{egress: platform.PhysicalEgressInfo{IPv4Dev: "lo", IPv4IfIndex: 1}}

	// Without overrides, returns non-nil physical direct dialers.
	dTCP, dUDP := ResolveDirectDialers(dev, nil, nil)
	if dTCP == nil || dUDP == nil {
		t.Fatalf("expected non-nil physical direct dialers, got tcp=%v udp=%v", dTCP != nil, dUDP != nil)
	}

	// With explicit test overrides, preserves them exactly.
	var tcpCalled, udpCalled atomic.Bool
	ovTCP := func(_ context.Context, _, _ string) (net.Conn, error) {
		tcpCalled.Store(true)
		return nil, errors.New("override tcp")
	}
	ovUDP := func(_ context.Context, _, _ string) (*net.UDPConn, error) {
		udpCalled.Store(true)
		return nil, errors.New("override udp")
	}
	gotTCP, gotUDP := ResolveDirectDialers(dev, ovTCP, ovUDP)
	_, _ = gotTCP(context.Background(), "tcp", "127.0.0.1:1")
	_, _ = gotUDP(context.Background(), "udp4", "")
	if !tcpCalled.Load() || !udpCalled.Load() {
		t.Fatalf("expected overrides to be preserved: tcp=%v udp=%v", tcpCalled.Load(), udpCalled.Load())
	}
}

type shutdownStubKS struct {
	mu          sync.Mutex
	active      bool
	engageCalls int
	disengCalls int
	released    bool
}

func (k *shutdownStubKS) Engage([]netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.engageCalls++
	k.active = true
	return nil
}
func (k *shutdownStubKS) UpdateBypassIPs([]netip.Addr) error { return nil }
func (k *shutdownStubKS) Disengage() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.disengCalls++
	k.active = false
	return nil
}
func (k *shutdownStubKS) Active() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.active
}
func (k *shutdownStubKS) ReleaseLockForShutdown() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.released = true
}

func TestTunHelperShutdownPreservesKillSwitchProtection(t *testing.T) {
	// Case 1: Active TUN with KillSwitch=true -> Shutdown MUST engage KS and NOT disengage!
	ks := &shutdownStubKS{}
	h := NewTunHelper(func(cfg platform.TunConfig) (platform.TunDevice, error) {
		return egressStubTun{egress: platform.PhysicalEgressInfo{IPv4Dev: "eth0", IPv4IfIndex: 2}}, nil
	}, ks, nil)

	routeDef := false
	rawUp, _ := json.Marshal(HelperTunUpParams{
		Name:         "test-ks0",
		IPv4CIDR:     "198.18.250.1/30",
		DNSServers:   []string{"198.18.250.2"},
		BypassIPs:    []string{"203.0.113.2"},
		KillSwitch:   true,
		RouteDefault: &routeDef,
		HostIPs:      map[string][]string{"vpn.example.test": {"203.0.113.2"}},
	})
	if _, err := h.tunUp(rawUp); err != nil {
		t.Fatalf("tunUp: %v", err)
	}
	h.Shutdown()
	if !ks.Active() || ks.engageCalls != 1 || ks.disengCalls != 0 || !ks.released {
		t.Fatalf("Shutdown on active KS TUN failed: active=%v engage=%d disengage=%d released=%v",
			ks.Active(), ks.engageCalls, ks.disengCalls, ks.released)
	}

	// Case 2: Already active Kill Switch -> Shutdown MUST NOT disengage!
	ks2 := &shutdownStubKS{active: true}
	h2 := NewTunHelper(nil, ks2, nil)
	h2.Shutdown()
	if !ks2.Active() || ks2.disengCalls != 0 || !ks2.released {
		t.Fatalf("Shutdown on active KS disengaged it: active=%v disengage=%d released=%v",
			ks2.Active(), ks2.disengCalls, ks2.released)
	}
}

func TestServerAddrCachePrimeAndValidateFallbackTTLAndResolveAll(t *testing.T) {
	// 1. Unresolved server fails PrimeAndValidate.
	failResolver := func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("dns blocked")
	}
	servers := []config.Link{{Server: "vpn.example.test:18443"}}
	c := NewServerAddrCache(servers, failResolver)
	if _, err := c.PrimeAndValidate(context.Background()); err == nil {
		t.Fatal("expected PrimeAndValidate error when no server resolves")
	}

	// 2. Persisted TTL cache allows reconnect when live DNS is blocked, and expires past TTL.
	dir := t.TempDir()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	if err := SavePersistedHostCache(dir, map[string][]string{
		"vpn.example.test": {"203.0.113.2", "2001:db8::2"},
	}, 1*time.Hour, now); err != nil {
		t.Fatalf("SavePersistedHostCache: %v", err)
	}
	fresh := LoadPersistedHostCache(dir, now.Add(30*time.Minute))
	if len(fresh["vpn.example.test"]) != 2 {
		t.Fatalf("expected 2 cached IPs within TTL, got %v", fresh)
	}
	expired := LoadPersistedHostCache(dir, now.Add(2*time.Hour))
	if len(expired["vpn.example.test"]) != 0 {
		t.Fatalf("expected expired cache entry to be dropped, got %v", expired)
	}

	c.SetFallbackLookup(func(host string) []netip.Addr { return fresh[host] })
	bypass, err := c.PrimeAndValidate(context.Background())
	if err != nil {
		t.Fatalf("PrimeAndValidate with valid fallback cache failed: %v", err)
	}
	if len(bypass) != 2 {
		t.Fatalf("expected 2 bypass IPs, got %v", bypass)
	}
	c.SetTunActive(true)
	all, err := c.ResolveAll(context.Background(), "vpn.example.test")
	if err != nil || len(all) != 2 || all[0].String() != "203.0.113.2" || all[1].String() != "2001:db8::2" {
		t.Fatalf("ResolveAll = %v (err=%v), want [203.0.113.2 2001:db8::2]", all, err)
	}
	eps := c.BypassEndpoints()
	if len(eps) != 2 || eps[0].PortLow != 18443 || eps[0].PortHigh != 18443 {
		t.Fatalf("BypassEndpoints = %+v, want 2 endpoints on port 18443", eps)
	}

	// 3. Mandatory Via relay chain requires at least one resolved relay.
	relayOnly := NewServerAddrCache([]config.Link{{
		Server: "203.0.113.2:18443",
		Via:    []string{"missing-relay.example.test:443"},
	}}, failResolver)
	if _, err := relayOnly.PrimeAndValidate(context.Background()); err == nil {
		t.Fatal("expected PrimeAndValidate to fail when mandatory Via relay cannot resolve")
	}

	// 4. Fallback-only Prime must NOT populate FreshHostIPMap (prevents infinite TTL extension).
	if gotFresh := c.FreshHostIPMap(); len(gotFresh) != 0 {
		t.Fatalf("expected FreshHostIPMap to be empty after fallback-only Prime, got %v", gotFresh)
	}
}

func TestServerAddrCacheRefreshPushesNewEndpointsBeforeCommit(t *testing.T) {
	curIP := netip.MustParseAddr("203.0.113.2")
	resolver := func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{curIP}, nil
	}
	c := NewServerAddrCache([]config.Link{{Server: "vpn.example.test:18443"}}, resolver)
	if _, err := c.PrimeAndValidate(context.Background()); err != nil {
		t.Fatalf("PrimeAndValidate: %v", err)
	}
	c.SetTunActive(true)
	if fresh := c.FreshHostIPMap(); len(fresh["vpn.example.test"]) != 1 || fresh["vpn.example.test"][0] != "203.0.113.2" {
		t.Fatalf("expected FreshHostIPMap after live DNS Prime, got %v", fresh)
	}

	// Switch DNS to new IP and verify Refresh pushes NEW endpoints & hostIPs
	// BEFORE ResolveAll switches to the new IP.
	curIP = netip.MustParseAddr("203.0.113.9")
	var pushedNewEndpoint bool
	c.SetBypassDetailsUpdater(func(ips []netip.Addr, endpoints []platform.BypassEndpoint, freshHostIPs map[string][]string) error {
		if len(ips) == 1 && ips[0] == netip.MustParseAddr("203.0.113.9") {
			// Verify ResolveAll STILL returns the old IP until updater returns!
			resolvedNow, err := c.ResolveAll(context.Background(), "vpn.example.test")
			if err != nil || len(resolvedNow) != 1 || resolvedNow[0].String() != "203.0.113.2" {
				t.Errorf("expected old IP during updater before commit, got %v (err=%v)", resolvedNow, err)
			}
			if len(endpoints) != 1 || endpoints[0].IP != netip.MustParseAddr("203.0.113.9") || endpoints[0].PortLow != 18443 {
				t.Errorf("expected NEW endpoint 203.0.113.9:18443 in updater, got %+v", endpoints)
			}
			if got := freshHostIPs["vpn.example.test"]; len(got) != 1 || got[0] != "203.0.113.9" {
				t.Errorf("expected NEW freshHostIPs in updater, got %v", freshHostIPs)
			}
			pushedNewEndpoint = true
		}
		return nil
	})
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !pushedNewEndpoint {
		t.Fatal("Refresh did not push updated endpoints to details updater")
	}
	after, err := c.ResolveAll(context.Background(), "vpn.example.test")
	if err != nil || len(after) != 1 || after[0].String() != "203.0.113.9" {
		t.Fatalf("expected ResolveAll to switch to 203.0.113.9 after Refresh, got %v (err=%v)", after, err)
	}
}

type adoptedBypassStubKS struct {
	shutdownStubKS
	ips []netip.Addr
	eps []platform.BypassEndpoint
}

func (k *adoptedBypassStubKS) BypassState() ([]netip.Addr, []platform.BypassEndpoint) {
	return k.ips, k.eps
}

func TestNewTunHelperSeedsBypassFromAdoptedKillSwitch(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.7")
	ep := platform.BypassEndpoint{IP: ip, PortLow: 18443, PortHigh: 18443, Proto: "tcp"}
	ks := &adoptedBypassStubKS{
		shutdownStubKS: shutdownStubKS{active: true},
		ips:            []netip.Addr{ip},
		eps:            []platform.BypassEndpoint{ep},
	}
	h := NewTunHelper(nil, ks, nil)
	if len(h.ksEngageBypass) != 1 || h.ksEngageBypass[0] != ip {
		t.Fatalf("expected ksEngageBypass seeded from adopted KS, got %v", h.ksEngageBypass)
	}
	if len(h.ksEngageEndpoints) != 1 || h.ksEngageEndpoints[0] != ep {
		t.Fatalf("expected ksEngageEndpoints seeded from adopted KS, got %+v", h.ksEngageEndpoints)
	}
}

type failingDisengageStubKS struct {
	shutdownStubKS
	disengageErr    error
	activeAfterFail bool
}

func (k *failingDisengageStubKS) Disengage() error {
	k.disengCalls++
	if k.disengageErr != nil {
		k.active = k.activeAfterFail
		return k.disengageErr
	}
	k.active = false
	return nil
}

func TestReleaseLockedClearsEngageEndpoints(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.7")
	ep := platform.BypassEndpoint{IP: ip, PortLow: 18443, PortHigh: 18443, Proto: "tcp"}

	// Case 1: Clean disengage clears both ksEngageBypass and ksEngageEndpoints.
	ks1 := &failingDisengageStubKS{shutdownStubKS: shutdownStubKS{active: true}}
	h1 := NewTunHelper(nil, ks1, nil)
	h1.ksEngageBypass = []netip.Addr{ip}
	h1.ksEngageEndpoints = []platform.BypassEndpoint{ep}
	if err := h1.releaseLocked(); err != nil {
		t.Fatalf("releaseLocked (clean): %v", err)
	}
	if h1.ksEngageBypass != nil || h1.ksEngageEndpoints != nil {
		t.Fatalf("expected bypass & endpoints nil after clean release, got bypass=%v endpoints=%+v", h1.ksEngageBypass, h1.ksEngageEndpoints)
	}

	// Case 2: Failed disengage where Kill Switch is no longer active clears both.
	ks2 := &failingDisengageStubKS{
		shutdownStubKS:  shutdownStubKS{active: true},
		disengageErr:    errors.New("partial disengage"),
		activeAfterFail: false,
	}
	h2 := NewTunHelper(nil, ks2, nil)
	h2.ksEngageBypass = []netip.Addr{ip}
	h2.ksEngageEndpoints = []platform.BypassEndpoint{ep}
	if err := h2.releaseLocked(); err == nil {
		t.Fatal("expected error from failing Disengage")
	}
	if h2.ksEngageBypass != nil || h2.ksEngageEndpoints != nil {
		t.Fatalf("expected bypass & endpoints nil after inactive failed release, got bypass=%v endpoints=%+v", h2.ksEngageBypass, h2.ksEngageEndpoints)
	}

	// Case 3: Failed disengage where Kill Switch remains active preserves both.
	ks3 := &failingDisengageStubKS{
		shutdownStubKS:  shutdownStubKS{active: true},
		disengageErr:    errors.New("still active"),
		activeAfterFail: true,
	}
	h3 := NewTunHelper(nil, ks3, nil)
	h3.ksEngageBypass = []netip.Addr{ip}
	h3.ksEngageEndpoints = []platform.BypassEndpoint{ep}
	if err := h3.releaseLocked(); err == nil {
		t.Fatal("expected error from failing Disengage")
	}
	if len(h3.ksEngageBypass) != 1 || len(h3.ksEngageEndpoints) != 1 {
		t.Fatalf("expected bypass & endpoints preserved while still active, got bypass=%v endpoints=%+v", h3.ksEngageBypass, h3.ksEngageEndpoints)
	}
}
