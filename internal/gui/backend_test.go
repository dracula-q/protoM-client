package gui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
	"github.com/dracula-q/protoM-client/internal/updater"
)

type persistentMemoryWrapper struct {
	profiles.SecretBackend
}

func (persistentMemoryWrapper) Persistent() bool { return true }

type switchableSecretBackend struct {
	mu          sync.Mutex
	unavailable bool
	failSet     bool
	keys        map[string][]byte
}

func newSwitchableSecretBackend(unavailable bool) *switchableSecretBackend {
	return &switchableSecretBackend{
		unavailable: unavailable,
		keys:        make(map[string][]byte),
	}
}

func (b *switchableSecretBackend) Name() string     { return "switchable-test" }
func (b *switchableSecretBackend) Persistent() bool { return true }

func (b *switchableSecretBackend) Get(ref string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unavailable {
		return nil, profiles.ErrSecretStoreUnavailable
	}
	v, ok := b.keys[ref]
	if !ok {
		return nil, profiles.ErrSecretNotFound
	}
	return slices.Clone(v), nil
}

func (b *switchableSecretBackend) Set(ref string, secret []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unavailable {
		return profiles.ErrSecretStoreUnavailable
	}
	if b.failSet {
		return errors.New("simulated keyring write failure")
	}
	b.keys[ref] = slices.Clone(secret)
	return nil
}

func (b *switchableSecretBackend) Delete(ref string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unavailable {
		return profiles.ErrSecretStoreUnavailable
	}
	delete(b.keys, ref)
	return nil
}

func TestLiveBackendMemoryOnlyDoesNotPersist(t *testing.T) {
	dir := t.TempDir()
	b, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:    true,
		StateDir:      dir,
		SecretBackend: persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if !b.InMemoryOnly() {
		t.Fatalf("expected InMemoryOnly() == true when MemoryOnly option is set")
	}

	raw, err := os.ReadFile("../../configs/client.example.json")
	if err != nil {
		t.Fatal(err)
	}
	ps, err := b.ImportProfile("test", raw, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if ps.ID == "" {
		t.Fatalf("expected non-empty profile ID")
	}
	if got := b.ListProfiles(); len(got) != 1 || got[0].ID != ps.ID {
		t.Fatalf("unexpected profiles list: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles.json")); err == nil {
		t.Fatalf("memory-only mode saved profiles.json")
	} else if !os.IsNotExist(err) {
		t.Fatalf("unexpected stat error for profiles.json: %v", err)
	}
	if _, err := b.UpdateSettings(func(s *settings.Settings) error {
		s.Language = settings.LangRU
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); err == nil {
		t.Fatalf("memory-only mode saved settings.json")
	} else if !os.IsNotExist(err) {
		t.Fatalf("unexpected stat error for settings.json: %v", err)
	}
}

func TestRetrySecureStorageMigrationPreservesIDsAndRollsBackOnError(t *testing.T) {
	raw, err := os.ReadFile("../../configs/client.example.json")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("successful migration preserves IDs and UI selection", func(t *testing.T) {
		dir := t.TempDir()
		sb := newSwitchableSecretBackend(true)
		b, err := NewLiveBackend(LiveBackendOptions{
			StateDir:      dir,
			SecretBackend: sb,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()

		// Without forceMemory, import prompts.
		if _, err := b.ImportProfile("Alpha", raw, false, false); !errors.Is(err, ErrStorageUnavailablePrompt) {
			t.Fatalf("expected ErrStorageUnavailablePrompt, got %v", err)
		}
		// User consents to memory-only fallback and imports two profiles.
		p1, err := b.ImportProfile("Alpha", raw, false, true)
		if err != nil {
			t.Fatalf("import Alpha: %v", err)
		}
		p2, err := b.ImportProfile("Beta", raw, false, true)
		if err != nil {
			t.Fatalf("import Beta: %v", err)
		}
		if !b.InMemoryOnly() || !b.SecureStorageUnavailable() {
			t.Fatalf("expected in-memory mode before retry")
		}

		// Simulate UI having selected Beta before RetrySecureStorage.
		ui, err := NewUI(b, nil)
		if err != nil {
			t.Fatalf("NewUI: %v", err)
		}
		ui.activeProfileID = p2.ID

		// Keyring becomes available.
		sb.mu.Lock()
		sb.unavailable = false
		sb.mu.Unlock()

		if err := b.RetrySecureStorage(); err != nil {
			t.Fatalf("RetrySecureStorage failed: %v", err)
		}
		if b.InMemoryOnly() || b.SecureStorageUnavailable() {
			t.Fatalf("expected persistent secure storage after successful retry")
		}

		// Verify profile IDs are preserved and persisted on disk.
		listed := b.ListProfiles()
		if len(listed) != 2 {
			t.Fatalf("expected 2 migrated profiles, got %d", len(listed))
		}
		ids := map[string]string{}
		for _, p := range listed {
			ids[p.ID] = p.Name
		}
		if ids[p1.ID] != "Alpha" || ids[p2.ID] != "Beta" {
			t.Fatalf("profile IDs were not preserved: got %+v, want %s=Alpha and %s=Beta", ids, p1.ID, p2.ID)
		}

		// UI RefreshProfiles keeps Beta selected because IDs matched.
		ui.RefreshProfiles()
		if ui.activeProfileID != p2.ID {
			t.Fatalf("activeProfileID = %q, want %q", ui.activeProfileID, p2.ID)
		}

		// Verify a freshly opened backend on the same StateDir sees both profiles with exact IDs.
		b2, err := NewLiveBackend(LiveBackendOptions{
			StateDir:      dir,
			SecretBackend: sb,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer b2.Close()
		reloaded := b2.ListProfiles()
		if len(reloaded) != 2 {
			t.Fatalf("reloaded backend has %d profiles, want 2", len(reloaded))
		}
	})

	t.Run("failed migration returns error and keeps original in-memory store intact", func(t *testing.T) {
		dir := t.TempDir()
		sb := newSwitchableSecretBackend(true)
		b, err := NewLiveBackend(LiveBackendOptions{
			StateDir:      dir,
			SecretBackend: sb,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()

		p1, err := b.ImportProfile("Volatile", raw, false, true)
		if err != nil {
			t.Fatalf("import Volatile: %v", err)
		}

		// Backend is reachable for OpenStore (no existing profiles.json) but fails Set() during MigrateFrom.
		sb.mu.Lock()
		sb.unavailable = false
		sb.failSet = true
		sb.mu.Unlock()

		if err := b.RetrySecureStorage(); err == nil {
			t.Fatalf("expected RetrySecureStorage to propagate migration error")
		}
		if !b.InMemoryOnly() || !b.SecureStorageUnavailable() {
			t.Fatalf("expected backend to remain in-memory after failed migration")
		}

		// Original store and profile must still be intact and usable (e.g., rename/list).
		got := b.ListProfiles()
		if len(got) != 1 || got[0].ID != p1.ID || got[0].Name != "Volatile" {
			t.Fatalf("original in-memory profile lost after failed migration: %+v", got)
		}
		renamed, err := b.RenameProfile(p1.ID, "StillAccessible")
		if err != nil || renamed.Name != "StillAccessible" {
			t.Fatalf("original store not usable after failed migration: %+v err=%v", renamed, err)
		}
	})
}

type bypassTrackingTun struct {
	name     string
	mtu      int
	closed   chan struct{}
	once     sync.Once
	mu       sync.Mutex
	updates  [][]netip.Addr
	failNext bool
}

func newBypassTrackingTun(name string, mtu int) *bypassTrackingTun {
	return &bypassTrackingTun{name: name, mtu: mtu, closed: make(chan struct{})}
}

func (d *bypassTrackingTun) ReadPacket([]byte) (int, error) {
	<-d.closed
	return 0, os.ErrClosed
}

func (d *bypassTrackingTun) WritePacket(p []byte) (int, error) {
	select {
	case <-d.closed:
		return 0, os.ErrClosed
	default:
		return len(p), nil
	}
}

func (d *bypassTrackingTun) MTU() int     { return d.mtu }
func (d *bypassTrackingTun) Name() string { return d.name }
func (d *bypassTrackingTun) Close() error {
	d.once.Do(func() { close(d.closed) })
	return nil
}

func (d *bypassTrackingTun) UpdateBypassIPs(ips []netip.Addr) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failNext {
		d.failNext = false
		return errors.New("simulated bypass route update failure")
	}
	d.updates = append(d.updates, slices.Clone(ips))
	return nil
}

func (d *bypassTrackingTun) getUpdates() [][]netip.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([][]netip.Addr, len(d.updates))
	for i, u := range d.updates {
		out[i] = slices.Clone(u)
	}
	return out
}

func TestServerAddrCacheRefreshAndNoDNSRecursion(t *testing.T) {
	servers := []config.Link{
		{
			Server: "node1.example.test:443",
			Via:    []string{"relay1.example.test:443"},
		},
	}

	var mu sync.Mutex
	dnsRecords := map[string][]netip.Addr{
		"node1.example.test":  {netip.MustParseAddr("198.51.100.10")},
		"relay1.example.test": {netip.MustParseAddr("203.0.113.20")},
	}
	var lookupCalls atomic.Int32
	resolver := func(_ context.Context, host string) ([]netip.Addr, error) {
		lookupCalls.Add(1)
		mu.Lock()
		defer mu.Unlock()
		if ips, ok := dnsRecords[host]; ok {
			return slices.Clone(ips), nil
		}
		return nil, errors.New("nxdomain")
	}

	cache := newServerAddrCache(servers, resolver)
	bypass := cache.Prime(context.Background())
	if len(bypass) != 2 {
		t.Fatalf("expected 2 primed bypass IPs, got %v", bypass)
	}

	// Activate TUN mode: cached hosts resolve without calling DNS, uncached hosts MUST NOT recurse into DNS.
	cache.SetTunActive(true)
	callsBefore := lookupCalls.Load()

	ip, err := cache.Resolve(context.Background(), "node1.example.test")
	if err != nil || ip.String() != "198.51.100.10" {
		t.Fatalf("Resolve(node1) = %v, %v", ip, err)
	}
	if _, err := cache.Resolve(context.Background(), "uncached.example.test"); err == nil {
		t.Fatalf("expected error for uncached host while TUN is active")
	}
	if lookupCalls.Load() != callsBefore {
		t.Fatalf("Resolve triggered %d DNS lookups while TUN was active (recursion risk)", lookupCalls.Load()-callsBefore)
	}

	// Simulate network change where node1 moves to a new IP.
	var updatedBatches [][]netip.Addr
	var failUpdate bool
	cache.SetBypassUpdater(func(ips []netip.Addr) error {
		if failUpdate {
			return errors.New("route update failed")
		}
		updatedBatches = append(updatedBatches, slices.Clone(ips))
		return nil
	})

	mu.Lock()
	dnsRecords["node1.example.test"] = []netip.Addr{netip.MustParseAddr("198.51.100.99")}
	mu.Unlock()

	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if len(updatedBatches) != 2 {
		t.Fatalf("expected 2 bypass updates (existing gateway refresh + new IP update), got %d: %v", len(updatedBatches), updatedBatches)
	}
	if !slices.Contains(updatedBatches[1], netip.MustParseAddr("198.51.100.99")) {
		t.Fatalf("updated bypass IPs missing new IP: %v", updatedBatches[1])
	}
	ip2, err := cache.Resolve(context.Background(), "node1.example.test")
	if err != nil || ip2.String() != "198.51.100.99" {
		t.Fatalf("Resolve after refresh = %v, %v", ip2, err)
	}

	// If bypass route update fails, cache MUST retain the previous IP instead of exposing an un-bypassed IP.
	mu.Lock()
	dnsRecords["node1.example.test"] = []netip.Addr{netip.MustParseAddr("198.51.100.200")}
	mu.Unlock()
	failUpdate = true
	if err := cache.Refresh(context.Background()); err == nil {
		t.Fatalf("expected Refresh to fail when bypass route updater fails")
	}
	ip3, err := cache.Resolve(context.Background(), "node1.example.test")
	if err != nil || ip3.String() != "198.51.100.99" {
		t.Fatalf("cache should retain old bypassed IP on update error, got %v (%v)", ip3, err)
	}
}

func TestLiveBackendTunRefreshNetworkUpdatesBypassRoutes(t *testing.T) {
	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "edge",
		Server:        "edge.example.test:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

	var mu sync.Mutex
	curIP := netip.MustParseAddr("198.51.100.42")
	var openCfg platform.TunConfig
	tunDev := newBypassTrackingTun("pmtest-gui0", 1400)

	lb, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly: true,
		TunName:    "pmtest-gui0",
		TunCIDR:    "198.18.241.1/30",
		TunDNS:     "198.18.241.2",
		ResolveHost: func(_ context.Context, host string) ([]netip.Addr, error) {
			mu.Lock()
			defer mu.Unlock()
			if host == "edge.example.test" {
				return []netip.Addr{curIP}, nil
			}
			return nil, errors.New("unknown host")
		},
		OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			openCfg = cfg
			return tunDev, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	ps, err := lb.ImportProfile("Edge", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
		t.Fatalf("StartSession TUN: %v", err)
	}
	if !slices.Contains(openCfg.BypassIPs, netip.MustParseAddr("198.51.100.42")) {
		t.Fatalf("initial TunConfig.BypassIPs missing primed IP: %v", openCfg.BypassIPs)
	}

	// Simulate network change updating edge.example.test IP.
	mu.Lock()
	curIP = netip.MustParseAddr("198.51.100.84")
	mu.Unlock()

	if err := lb.RefreshNetwork(context.Background()); err != nil {
		t.Fatalf("RefreshNetwork: %v", err)
	}
	updates := tunDev.getUpdates()
	if len(updates) == 0 || !slices.Contains(updates[len(updates)-1], netip.MustParseAddr("198.51.100.84")) {
		t.Fatalf("expected TUN device bypass update with new IP, got %v", updates)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
}

func TestUnifiedWintunDLLPathPassedToTunConfig(t *testing.T) {
	dllDir := t.TempDir()
	dllPath := filepath.Join(dllDir, "wintun.dll")
	if err := os.WriteFile(dllPath, []byte("MZdummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantPath, err := platform.ResolveWintunDLLPath(dllDir)
	if err != nil {
		t.Fatalf("ResolveWintunDLLPath: %v", err)
	}

	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "win-edge",
		Server:        "198.51.100.10:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

	var gotCfg platform.TunConfig
	lb, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:   true,
		WintunDLLDir: dllDir,
		TunName:      "pmwintun0",
		TunCIDR:      "198.18.246.1/30",
		TunDNS:       "198.18.246.2",
		OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			gotCfg = cfg
			return newBypassTrackingTun(cfg.Name, cfg.MTU), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	ps, err := lb.ImportProfile("WinProfile", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if gotCfg.WintunDLLDir != wantPath {
		t.Fatalf("TunConfig.WintunDLLDir = %q, want %q", gotCfg.WintunDLLDir, wantPath)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
}

type slowProxyDriver struct {
	delay  time.Duration
	calls  atomic.Int32
	supErr error
}

func (d *slowProxyDriver) Supported() error {
	d.calls.Add(1)
	time.Sleep(d.delay)
	return d.supErr
}
func (d *slowProxyDriver) ReadState() (platform.ProxyState, error) { return platform.ProxyState{}, nil }
func (d *slowProxyDriver) WriteState(platform.ProxyState) error    { return nil }

func TestLiveBackendCheckModeIsAsyncAndNonBlocking(t *testing.T) {
	drv := &slowProxyDriver{
		delay:  120 * time.Millisecond,
		supErr: platform.ErrUnsupported,
	}
	updatedCh := make(chan struct{}, 8)

	lb, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:   true,
		ProxyDriver:  drv,
		ModeCacheTTL: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()
	lb.SetOnAsyncUpdate(func() {
		select {
		case updatedCh <- struct{}{}:
		default:
		}
	})

	// CheckMode MUST return immediately without blocking on slowProxyDriver!
	start := time.Now()
	_ = lb.CheckMode(core.ModeSystemProxy)
	if elapsed := time.Since(start); elapsed > 40*time.Millisecond {
		t.Fatalf("CheckMode blocked render thread for %v (want < 40ms)", elapsed)
	}

	// Wait for background probe to complete and populate cache.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		av := lb.CheckMode(core.ModeSystemProxy)
		if !av.Available {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	av := lb.CheckMode(core.ModeSystemProxy)
	if av.Available {
		t.Fatalf("expected cached ModeSystemProxy to report Available=false after async refresh")
	}

	// Subsequent calls within TTL must hit cache without calling Supported() again.
	callsAfterWarm := drv.calls.Load()
	for i := 0; i < 10; i++ {
		if got := lb.CheckMode(core.ModeSystemProxy); got.Available {
			t.Fatalf("expected cached false, got %+v", got)
		}
	}
	if drv.calls.Load() != callsAfterWarm {
		t.Fatalf("CheckMode triggered extra driver calls within TTL: before=%d after=%d", callsAfterWarm, drv.calls.Load())
	}
}

type mockKillSwitchHook struct {
	mu          sync.Mutex
	active      bool
	engageCount int
	disengCount int
	bypass      []netip.Addr
}

func (m *mockKillSwitchHook) Engage(ips []netip.Addr) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = true
	m.engageCount++
	m.bypass = slices.Clone(ips)
	return nil
}

func (m *mockKillSwitchHook) Disengage() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = false
	m.disengCount++
	return nil
}

func (m *mockKillSwitchHook) UpdateBypassIPs(ips []netip.Addr) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bypass = slices.Clone(ips)
	return nil
}

func TestLiveBackendSleepResumeSettingsSplitTunnelAndKillSwitch(t *testing.T) {
	dir := t.TempDir()
	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "wake-edge",
		Server:        "wake.example.test:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

	var ipMu sync.Mutex
	curIP := netip.MustParseAddr("198.51.100.11")
	tunDev := newBypassTrackingTun("pmwake0", 1400)
	ksHook := &mockKillSwitchHook{}
	wakeCh := make(chan struct{}, 1)
	var autostartCalled bool
	var autostartEnabled bool

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
		TunName:                "pmwake0",
		TunCIDR:                "198.18.247.1/30",
		TunDNS:                 "198.18.247.2",
		KillSwitchHook:         ksHook,
		SetAutostartFn: func(_ platform.AutostartOptions, enabled bool) error {
			autostartCalled = true
			autostartEnabled = enabled
			return nil
		},
		WatchSleepFn: func(ctx context.Context, onResume func()) {
			select {
			case <-ctx.Done():
				return
			case <-wakeCh:
				onResume()
				<-ctx.Done()
			}
		},
		ResolveHost: func(_ context.Context, host string) ([]netip.Addr, error) {
			ipMu.Lock()
			defer ipMu.Unlock()
			return []netip.Addr{curIP}, nil
		},
		OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			return tunDev, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	if err := lb.SetAutostart(true); err != nil {
		t.Fatalf("SetAutostart: %v", err)
	}
	if !autostartCalled || !autostartEnabled || !lb.GetSettings().Autostart {
		t.Fatalf("autostart not persisted/applied")
	}

	if err := lb.SetSplitTunnel(settings.SplitTunnelSettings{
		Mode:    settings.SplitTunnelExclude,
		Domains: []string{"*.local"},
		CIDRs:   []string{"10.0.0.0/8"},
	}); err != nil {
		t.Fatalf("SetSplitTunnel: %v", err)
	}
	if _, err := lb.UpdateSettings(func(s *settings.Settings) error {
		s.KillSwitch = true
		s.Language = settings.LangRU
		return nil
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	ps, err := lb.ImportProfile("WakeProfile", raw, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
		t.Fatalf("StartSession TUN: %v", err)
	}

	// Simulate sleep/wake with changed IP -> bypass routes must refresh!
	ipMu.Lock()
	curIP = netip.MustParseAddr("198.51.100.77")
	ipMu.Unlock()
	wakeCh <- struct{}{}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		updates := tunDev.getUpdates()
		if len(updates) > 0 && slices.Contains(updates[len(updates)-1], netip.MustParseAddr("198.51.100.77")) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	updates := tunDev.getUpdates()
	if len(updates) == 0 || !slices.Contains(updates[len(updates)-1], netip.MustParseAddr("198.51.100.77")) {
		t.Fatalf("expected sleep resume to refresh bypass routes with 198.51.100.77, got %v", updates)
	}

	// Simulate unexpected TUN device death -> Kill Switch must engage!
	_ = tunDev.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if lb.Snapshot().KillSwitchActive {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=true after unexpected TUN failure")
	}

	if err := lb.DisengageKillSwitch(); err != nil {
		t.Fatalf("DisengageKillSwitch: %v", err)
	}
	if lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=false after DisengageKillSwitch")
	}
}

func TestLiveBackendSubscriptionsAndUpdater(t *testing.T) {
	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "sub-edge-1",
		Server:        "198.51.100.31:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	subBody := base64.StdEncoding.EncodeToString([]byte(l1.String() + "\n"))

	newBin := []byte("protom-gui-v9.9.9")
	sum := sha256.Sum256(newBin)
	assetName := fmt.Sprintf("protom-gui-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sub":
			w.Header().Set("Profile-Title", "GUI Feed")
			_, _ = w.Write([]byte(subBody))
		case "/release":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v9.9.9",
				"body":     "New GUI release",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/bin/" + assetName, "size": len(newBin)},
					{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/SHA256SUMS", "size": 128},
				},
			})
		case "/bin/" + assetName:
			_, _ = w.Write(newBin)
		case "/SHA256SUMS":
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	fakeExe := filepath.Join(t.TempDir(), "protom-gui")
	if err := os.WriteFile(fakeExe, []byte("old-gui"), 0o755); err != nil {
		t.Fatal(err)
	}

	checker := updater.NewChecker("test/repo", srv.URL+"/release", srv.Client())
	checker.AssetKind = "gui"

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		SubscriptionFetcher:    subscriptions.NewFetcher(srv.Client()),
		UpdateChecker:          checker,
		CurrentVersion:         "v1.0.0",
		ExecutablePath:         fakeExe,
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	// Subscriptions lifecycle
	meta, res, err := lb.AddSubscription("Feed1", srv.URL+"/sub", true, 12)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	if res.Added != 1 || meta.ID == "" {
		t.Fatalf("unexpected AddSubscription result: meta=%+v res=%+v", meta, res)
	}
	if subs := lb.ListSubscriptions(); len(subs) != 1 || subs[0].ID != meta.ID {
		t.Fatalf("ListSubscriptions = %+v", subs)
	}
	profs := lb.ListProfiles()
	if len(profs) != 1 || profs[0].SubscriptionID != meta.ID {
		t.Fatalf("expected 1 profile linked to subscription %s, got %+v", meta.ID, profs)
	}

	if _, err := lb.UpdateSubscription(meta.ID); err != nil {
		t.Fatalf("UpdateSubscription: %v", err)
	}
	if err := lb.UpdateAllSubscriptions(); err != nil {
		t.Fatalf("UpdateAllSubscriptions: %v", err)
	}
	if err := lb.RemoveSubscription(meta.ID, true); err != nil {
		t.Fatalf("RemoveSubscription: %v", err)
	}
	if len(lb.ListSubscriptions()) != 0 || len(lb.ListProfiles()) != 0 {
		t.Fatalf("expected 0 subs and 0 profiles after RemoveSubscription(deleteProfiles=true)")
	}

	// Updater lifecycle
	info, err := lb.CheckForUpdate(context.Background())
	if err != nil {
		t.Fatalf("CheckForUpdate: %v", err)
	}
	if !info.UpdateAvailable || info.Version != "v9.9.9" {
		t.Fatalf("unexpected release info: %+v", info)
	}
	if latest := lb.LatestUpdate(); latest == nil || latest.Version != "v9.9.9" {
		t.Fatalf("LatestUpdate = %+v, want v9.9.9", latest)
	}

	appliedPath, err := lb.DownloadAndApplyUpdate(context.Background(), info, nil)
	if err != nil {
		t.Fatalf("DownloadAndApplyUpdate: %v", err)
	}
	if appliedPath != fakeExe {
		t.Fatalf("appliedPath = %q, want %q", appliedPath, fakeExe)
	}
	got, err := os.ReadFile(fakeExe)
	if err != nil || string(got) != string(newBin) {
		t.Fatalf("applied binary = %q (%v), want %q", got, err, newBin)
	}
}

func TestLiveBackendTelemetryLogsAndBundleExport(t *testing.T) {
	var uid [8]byte
	var psk, sec [32]byte
	for i := range uid {
		uid[i] = byte(i + 1)
	}
	for i := range psk {
		psk[i] = byte(0xA0 + i)
		sec[i] = byte(0x50 + i)
	}
	link := config.Link{
		Name:          "edge-telemetry",
		Server:        "198.51.100.44:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + link.String() + `"]}`)

	dir := t.TempDir()
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               dir,
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
		SampleInterval:         25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	var asyncTicks atomic.Int32
	lb.SetOnAsyncUpdate(func() {
		asyncTicks.Add(1)
	})

	ps, err := lb.ImportProfile("TelemetryProfile", raw, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeLocal); err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	// Wait for throughput sampler ticks while session is running.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(lb.TrafficHistory()) >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if hist := lb.TrafficHistory(); len(hist) < 2 {
		t.Fatalf("expected >= 2 throughput samples while running, got %d", len(hist))
	}
	if asyncTicks.Load() == 0 {
		t.Fatalf("expected onAsyncUpdate callbacks from throughput/log activity")
	}

	// Verify filtered logs and ClearLogs.
	logs := lb.Logs("info", "TelemetryProfile")
	if len(logs) == 0 {
		t.Fatalf("expected session start log matching TelemetryProfile, got %+v", lb.Logs("", ""))
	}

	// Export diagnostic bundle with sensitive inputs; confirm strict redaction and 0600 file.
	secretDiag := "diag link=" + link.String() + " sub=https://u:pw@host.test/sub/supersecret99"
	path, content, err := lb.ExportDiagnosticBundle(secretDiag)
	if err != nil {
		t.Fatalf("ExportDiagnosticBundle: %v", err)
	}
	if path == "" {
		t.Fatalf("expected non-empty bundle file path in persistent mode")
	}
	for _, forbidden := range []string{hex.EncodeToString(psk[:]), hex.EncodeToString(sec[:]), "supersecret99", "198.51.100.44:443"} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("secret %q leaked into exported bundle", forbidden)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat bundle file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 bundle file perms, got %o", info.Mode().Perm())
	}

	lb.ClearLogs()
	if got := lb.Logs("", ""); len(got) != 0 {
		t.Fatalf("expected 0 logs after ClearLogs, got %d", len(got))
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession: %v", err)
	}

	// Verify MemoryOnly mode never writes bundle files to disk.
	memDir := t.TempDir()
	memBackend, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               memDir,
		MemoryOnly:             true,
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer memBackend.Close()

	memPath, memContent, err := memBackend.ExportDiagnosticBundle(secretDiag)
	if err != nil {
		t.Fatalf("MemoryOnly ExportDiagnosticBundle: %v", err)
	}
	if memPath != "" {
		t.Fatalf("expected empty path in MemoryOnly mode, got %q", memPath)
	}
	if !strings.Contains(memContent, `"memory_only": true`) {
		t.Fatalf("expected memory_only=true in exported JSON, got:\n%s", memContent)
	}
	if _, err := os.Stat(filepath.Join(memDir, "exports")); !os.IsNotExist(err) {
		t.Fatalf("expected no exports directory created in MemoryOnly mode")
	}
}

func TestLiveBackendSplitTunnelBypassCIDRsWiredToTunConfig(t *testing.T) {
	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "split-edge",
		Server:        "198.51.100.12:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

	var cfgMu sync.Mutex
	var gotCfg platform.TunConfig

	lb, err := NewLiveBackend(LiveBackendOptions{
		MemoryOnly:             true,
		DisableAutoUpdateCheck: true,
		TunName:                "pmguisplit0",
		TunCIDR:                "198.18.254.1/30",
		TunDNS:                 "198.18.254.2",
		OpenTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			cfgMu.Lock()
			gotCfg = cfg
			cfgMu.Unlock()
			return newBypassTrackingTun(cfg.Name, cfg.MTU), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	if err := lb.SetSplitTunnel(settings.SplitTunnelSettings{
		Mode:    settings.SplitTunnelExclude,
		Domains: []string{"direct.local"},
		CIDRs:   []string{"10.0.0.0/8", "192.168.10.25", "fd00::/8"},
	}); err != nil {
		t.Fatalf("SetSplitTunnel exclude: %v", err)
	}

	ps, err := lb.ImportProfile("SplitGUI", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
		t.Fatalf("StartSession TUN exclude: %v", err)
	}
	cfgMu.Lock()
	gotExclude := slices.Clone(gotCfg.BypassCIDRs)
	cfgMu.Unlock()

	wantExclude := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("192.168.10.25/32"),
		netip.MustParsePrefix("fd00::/8"),
	}
	if !slices.Equal(gotExclude, wantExclude) {
		t.Fatalf("LiveBackend exclude BypassCIDRs = %v, want %v", gotExclude, wantExclude)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession: %v", err)
	}

	// Include mode must NOT install exclude BypassCIDRs on OS TUN.
	if err := lb.SetSplitTunnel(settings.SplitTunnelSettings{
		Mode:  settings.SplitTunnelInclude,
		CIDRs: []string{"10.0.0.0/8"},
	}); err != nil {
		t.Fatalf("SetSplitTunnel include: %v", err)
	}
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
		t.Fatalf("StartSession TUN include: %v", err)
	}
	cfgMu.Lock()
	gotInclude := slices.Clone(gotCfg.BypassCIDRs)
	cfgMu.Unlock()
	if len(gotInclude) != 0 {
		t.Fatalf("LiveBackend include BypassCIDRs = %v, want empty", gotInclude)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession include: %v", err)
	}
}

func TestGUIRootProcessNeverRecoversKillSwitchFromUserStateDir(t *testing.T) {
	origRootDir := defaultRootKillSwitchStateDir
	origRecover := recoverKillSwitchFn
	t.Cleanup(func() {
		defaultRootKillSwitchStateDir = origRootDir
		recoverKillSwitchFn = origRecover
	})

	userDir := t.TempDir()
	rootDir := filepath.Join(t.TempDir(), "root-ks")
	var recovered []string
	defaultRootKillSwitchStateDir = func() string { return rootDir }
	recoverKillSwitchFn = func(dir string) error {
		recovered = append(recovered, dir)
		return nil
	}

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               userDir,
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	lb.recoverAfterHelperGone()

	if len(recovered) != 2 {
		t.Fatalf("expected 2 recovery calls (startup + helper gone), got %v", recovered)
	}
	for _, dir := range recovered {
		if dir == userDir {
			t.Fatalf("root GUI must NEVER recover Kill Switch from user stateDir %q (calls=%v)", userDir, recovered)
		}
		if dir != rootDir {
			t.Fatalf("unexpected recovery dir %q, want %q", dir, rootDir)
		}
	}
}

func TestRemoveSubscriptionPreventsLateSyncResurrectionAndReportsBusy(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	ready := make(chan struct{})
	done := make(chan error, 1)

	l := config.Link{Name: "sub-node", Server: "198.51.100.31:443", Epoch: time.Now().UTC().Format("2006-01")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 2 {
			close(ready)
			<-gate
		}
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(l.String() + "\n"))))
	}))
	defer srv.Close()

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:               t.TempDir(),
		SecretBackend:          persistentMemoryWrapper{profiles.NewMemorySecretBackend()},
		SubscriptionFetcher:    subscriptions.NewFetcher(srv.Client()),
		DisableAutoUpdateCheck: true,
	})
	if err != nil {
		t.Fatalf("NewLiveBackend: %v", err)
	}
	defer lb.Close()

	sub, _, err := lb.AddSubscription("feed", srv.URL, false, 12)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}

	go func() {
		_, uerr := lb.UpdateSubscription(sub.ID)
		done <- uerr
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		close(gate)
		t.Fatal("timed out waiting for in-flight subscription fetch")
	}

	// Second concurrent UpdateSubscription must report busy (ErrSyncInProgress), not fake nil success.
	if _, serr := lb.UpdateSubscription(sub.ID); !errors.Is(serr, subscriptions.ErrSyncInProgress) {
		close(gate)
		t.Fatalf("concurrent UpdateSubscription err = %v, want ErrSyncInProgress", serr)
	}

	if err := lb.RemoveSubscription(sub.ID, true); err != nil {
		close(gate)
		t.Fatalf("RemoveSubscription: %v", err)
	}
	close(gate)
	<-done

	if len(lb.ListSubscriptions()) != 0 || len(lb.ListProfiles()) != 0 {
		t.Fatalf("late sync resurrected removed subscription/profile: subs=%d profiles=%d",
			len(lb.ListSubscriptions()), len(lb.ListProfiles()))
	}
}
