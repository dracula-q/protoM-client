package desktopshared

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/dracula-q/protoM-client/internal/platform"
)

type failedRouteController struct{ attempts int }

func (c *failedRouteController) Engage([]netip.Addr) error {
	c.attempts++
	return errors.New("route add failed")
}
func (*failedRouteController) Active() bool                       { return false }
func (*failedRouteController) Disengage() error                   { return nil }
func (*failedRouteController) UpdateBypassIPs([]netip.Addr) error { return nil }

type retainedTestTun struct {
	egressStubTun
	dropped, closed bool
}

func (d *retainedTestTun) Close() error            { d.closed = true; return nil }
func (d *retainedTestTun) DropBypassRoutes() error { d.dropped = true; return nil }

func TestHelperRetainsDeviceWhenRoutesFail(t *testing.T) {
	for _, crash := range []bool{false, true} {
		ks := &failedRouteController{}
		d := &retainedTestTun{}
		h := NewTunHelper(nil, ks, t.Logf)
		h.dev = d
		h.sessionSeq = 4
		h.killSwitchEnabled = true
		if crash {
			_, keepOpen, err := h.tunCrashForSessionRetain(4)
			if err != nil {
				t.Fatal(err)
			}
			if !keepOpen {
				t.Fatalf("expected tunCrashForSessionRetain keepOpen=true when Kill Switch engage fails")
			}
		} else {
			if _, err := h.tunKillSwitch(json.RawMessage(`{"action":"engage"}`)); err != nil {
				t.Fatal(err)
			}
			if _, err := h.tunDown(); err != nil {
				t.Fatal(err)
			}
		}
		status, err := h.tunKillSwitch(json.RawMessage(`{"action":"status"}`))
		if err != nil || !status.(HelperKillSwitchStatus).Active || d.closed || !d.dropped || ks.attempts != 2 {
			t.Fatalf("crash=%v, status=%v err=%v device=%+v attempts=%d", crash, status, err, d, ks.attempts)
		}
		if _, err := h.tunKillSwitch(json.RawMessage(`{"action":"disengage"}`)); err != nil || !d.closed {
			t.Fatalf("release retained TUN: %v", err)
		}
		h.Close()
	}
}

// sharedHostRouteTable models the OS routing table ownership collision between
// TUN bypass routes and Kill Switch bypass routes: whichever component installs
// a /32 first owns it, the second skips it as a foreign route, and closing or
// disengaging deletes ONLY routes owned by that component.
type sharedHostRouteTable struct {
	mu     sync.Mutex
	owners map[netip.Addr]string
	events []string
}

func newSharedHostRouteTable() *sharedHostRouteTable {
	return &sharedHostRouteTable{owners: make(map[netip.Addr]string)}
}

func (rt *sharedHostRouteTable) installIfAbsent(owner string, ips []netip.Addr) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, ip := range ips {
		if _, exists := rt.owners[ip]; !exists {
			rt.owners[ip] = owner
		}
	}
}

func (rt *sharedHostRouteTable) removeOwned(owner string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for ip, cur := range rt.owners {
		if cur == owner {
			delete(rt.owners, ip)
		}
	}
}

func (rt *sharedHostRouteTable) ownerOf(ip netip.Addr) string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.owners[ip]
}

func (rt *sharedHostRouteTable) record(ev string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.events = append(rt.events, ev)
}

type routeTrackingTun struct {
	egressStubTun
	rt     *sharedHostRouteTable
	closed bool
}

func (d *routeTrackingTun) UpdateBypassIPs(ips []netip.Addr) error {
	d.rt.record("tun.update_bypass")
	d.rt.installIfAbsent("tun", ips)
	return nil
}

func (d *routeTrackingTun) Close() error {
	if !d.closed {
		d.closed = true
		d.rt.record("tun.close")
		d.rt.removeOwned("tun")
	}
	return nil
}

type routeTrackingKS struct {
	rt     *sharedHostRouteTable
	active bool
}

func (k *routeTrackingKS) Engage(ips []netip.Addr) error {
	k.rt.record("ks.engage")
	k.rt.installIfAbsent("ks", ips)
	k.active = true
	return nil
}

func (k *routeTrackingKS) UpdateBypassIPs(ips []netip.Addr) error {
	k.rt.record("ks.update_bypass")
	k.rt.installIfAbsent("ks", ips)
	return nil
}

func (k *routeTrackingKS) Disengage() error {
	k.rt.record("ks.disengage")
	k.rt.removeOwned("ks")
	k.active = false
	return nil
}

func (k *routeTrackingKS) Active() bool { return k.active }

func TestHelperBypassRouteHandoffBothDirections(t *testing.T) {
	serverIP := netip.MustParseAddr("203.0.113.10")
	rt := newSharedHostRouteTable()
	ks := &routeTrackingKS{rt: rt}

	opener := func(cfg platform.TunConfig) (platform.TunDevice, error) {
		rt.record("tun.open")
		rt.installIfAbsent("tun", cfg.BypassIPs)
		return &routeTrackingTun{rt: rt}, nil
	}

	h := NewTunHelper(opener, ks, t.Logf)
	defer h.Close()

	upParams, err := json.Marshal(HelperTunUpParams{
		Name:       "pmhandoff0",
		MTU:        1400,
		IPv4CIDR:   "198.18.248.1/30",
		DNSServers: []string{"198.18.248.2"},
		BypassIPs:  []string{serverIP.String()},
		KillSwitch: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Open TUN: TUN owns server bypass route.
	if _, err := h.tunUp(upParams); err != nil {
		t.Fatalf("initial tunUp: %v", err)
	}
	if got := rt.ownerOf(serverIP); got != "tun" {
		t.Fatalf("after initial tunUp: ownerOf(%s) = %q, want tun", serverIP, got)
	}

	// 2. Direction A (TUN -> Crash -> KillSwitch):
	//    ks.Engage runs before tun.close (sees foreign tun route), tun.close deletes
	//    tun's copy, then helper MUST immediately call ks.UpdateBypassIPs so KS owns it!
	rt.events = nil
	_, keepOpen, err := h.tunCrashForSessionRetain(h.sessionSeq)
	if err != nil {
		t.Fatalf("tunCrashForSessionRetain: %v", err)
	}
	if keepOpen {
		t.Fatalf("expected keepOpen=false when Kill Switch engage succeeds")
	}
	if !ks.Active() {
		t.Fatalf("expected Kill Switch active after crash")
	}
	if got := rt.ownerOf(serverIP); got != "ks" {
		t.Fatalf("Direction A lost server bypass route: ownerOf(%s) = %q, want ks (events=%v)", serverIP, got, rt.events)
	}
	wantDirA := []string{"ks.engage", "tun.close", "ks.update_bypass"}
	if !slices.Equal(rt.events, wantDirA) {
		t.Fatalf("Direction A events = %v, want %v", rt.events, wantDirA)
	}

	// 3. Direction B (KillSwitch -> Reconnect -> TUN):
	//    tun.open sees foreign ks route, ks.Disengage deletes ks's copy, then
	//    helper MUST immediately call dev.UpdateBypassIPs BEFORE tun.up returns!
	rt.events = nil
	if _, err := h.tunUp(upParams); err != nil {
		t.Fatalf("reconnect tunUp: %v", err)
	}
	if ks.Active() {
		t.Fatalf("expected Kill Switch disengaged after reconnect tunUp")
	}
	if got := rt.ownerOf(serverIP); got != "tun" {
		t.Fatalf("Direction B lost server bypass route: ownerOf(%s) = %q, want tun (events=%v)", serverIP, got, rt.events)
	}
	wantDirB := []string{"tun.open", "ks.disengage", "tun.update_bypass"}
	if !slices.Equal(rt.events, wantDirB) {
		t.Fatalf("Direction B events = %v, want %v", rt.events, wantDirB)
	}
}

func TestEnsureTunHelperRefusesUnderGoTest(t *testing.T) {
	origProvider := helperCandidateProvider
	deadSock := filepath.Join(t.TempDir(), "no-helper.sock")
	helperCandidateProvider = func() []string { return []string{deadSock} }
	t.Cleanup(func() {
		helperCandidateProvider = origProvider
		autoHelperRegistered.Store(false)
	})

	// Even if a test calls RegisterAutoHelper(), EnsureTunHelper MUST refuse to
	// spawn a child process under `go test` to prevent recursive test fork bombs.
	RegisterAutoHelper()
	if canAutoSpawnHelper() {
		t.Fatalf("expected canAutoSpawnHelper() == false under go test")
	}
	if ep, err := EnsureTunHelper(context.Background(), ""); err == nil || ep != "" {
		t.Fatalf("EnsureTunHelper under go test = (%q, %v), want empty endpoint and refusal error", ep, err)
	}
}

type reconnectTestTun struct {
	egressStubTun
	rt            *sharedHostRouteTable
	failUpdateErr error
	dropped       bool
	closed        bool
}

func (d *reconnectTestTun) UpdateBypassIPs(ips []netip.Addr) error {
	d.rt.record("tun.update_bypass")
	if d.failUpdateErr != nil {
		return d.failUpdateErr
	}
	d.rt.installIfAbsent("tun", ips)
	return nil
}

func (d *reconnectTestTun) DropBypassRoutes() error {
	d.dropped = true
	d.rt.record("tun.drop_bypass")
	d.rt.removeOwned("tun")
	return nil
}

func (d *reconnectTestTun) Close() error {
	if !d.closed {
		d.closed = true
		d.rt.record("tun.close")
		d.rt.removeOwned("tun")
	}
	return nil
}

type programmableKS struct {
	rt               *sharedHostRouteTable
	active           bool
	leftoverRoutes   []platform.KillSwitchRoute
	engageErr        error
	disengageErr     error
	disengageDropAct bool // when true, failed Disengage sets active=false (unrestorable)
	lastEngageIPs    []netip.Addr
}

func (k *programmableKS) Engage(ips []netip.Addr) error {
	k.rt.record("ks.engage")
	k.lastEngageIPs = slices.Clone(ips)
	if k.engageErr != nil {
		return k.engageErr
	}
	k.rt.installIfAbsent("ks", ips)
	k.active = true
	return nil
}

func (k *programmableKS) UpdateBypassIPs(ips []netip.Addr) error {
	k.rt.record("ks.update_bypass")
	k.rt.installIfAbsent("ks", ips)
	return nil
}

func (k *programmableKS) Disengage() error {
	k.rt.record("ks.disengage")
	if k.disengageErr != nil {
		if k.disengageDropAct {
			k.active = false
		}
		return k.disengageErr
	}
	k.rt.removeOwned("ks")
	k.active = false
	k.leftoverRoutes = nil
	return nil
}

func (k *programmableKS) Active() bool { return k.active }

func (k *programmableKS) Routes() []platform.KillSwitchRoute {
	return slices.Clone(k.leftoverRoutes)
}

func TestHelperCrashPreservesServerBypassAcrossFailedReconnect(t *testing.T) {
	serverIP := netip.MustParseAddr("203.0.113.10")
	rt := newSharedHostRouteTable()
	ks := &programmableKS{rt: rt}

	var failNextUpdate bool
	var lastDev *reconnectTestTun
	opener := func(cfg platform.TunConfig) (platform.TunDevice, error) {
		rt.record("tun.open")
		rt.installIfAbsent("tun", cfg.BypassIPs)
		d := &reconnectTestTun{rt: rt}
		if failNextUpdate {
			d.failUpdateErr = errors.New("route add bypass failed")
		}
		lastDev = d
		return d, nil
	}

	h := NewTunHelper(opener, ks, t.Logf)
	defer h.Close()

	upParams, err := json.Marshal(HelperTunUpParams{
		Name:       "pmreconn0",
		MTU:        1400,
		IPv4CIDR:   "198.18.248.1/30",
		DNSServers: []string{"198.18.248.2"},
		BypassIPs:  []string{serverIP.String()},
		KillSwitch: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Initial connect + crash -> Kill Switch engaged with serverIP bypass.
	if _, err := h.tunUp(upParams); err != nil {
		t.Fatalf("initial tunUp: %v", err)
	}
	if _, keepOpen, err := h.tunCrashForSessionRetain(h.sessionSeq); err != nil || keepOpen {
		t.Fatalf("crash: keepOpen=%v err=%v", keepOpen, err)
	}
	if got := rt.ownerOf(serverIP); got != "ks" {
		t.Fatalf("after crash: ownerOf(%s) = %q, want ks", serverIP, got)
	}

	// 2. Reconnect fails during TUN bypass reinstall -> Kill Switch MUST be
	//    re-engaged WITH serverIP (not empty bypass list!), and dev closed.
	failNextUpdate = true
	if _, err := h.tunUp(upParams); err == nil {
		t.Fatal("expected tunUp to fail when UpdateBypassIPs fails")
	}
	if !lastDev.closed {
		t.Fatal("expected TUN closed when Kill Switch re-engage succeeded")
	}
	if !ks.Active() {
		t.Fatal("expected Kill Switch active after failed reconnect rollback")
	}
	if !slices.Equal(ks.lastEngageIPs, []netip.Addr{serverIP}) {
		t.Fatalf("re-engaged Kill Switch bypass IPs = %v, want [%s]", ks.lastEngageIPs, serverIP)
	}
	if got := rt.ownerOf(serverIP); got != "ks" {
		t.Fatalf("after failed reconnect: ownerOf(%s) = %q, want ks", serverIP, got)
	}

	// 3. Second failed reconnect must STILL preserve serverIP.
	if _, err := h.tunUp(upParams); err == nil {
		t.Fatal("expected second tunUp to fail")
	}
	if !slices.Equal(ks.lastEngageIPs, []netip.Addr{serverIP}) {
		t.Fatalf("second re-engaged Kill Switch bypass IPs = %v, want [%s]", ks.lastEngageIPs, serverIP)
	}
}

func TestHelperRetainsTunWhenReconnectRollbackOrDisengageFails(t *testing.T) {
	serverIP := netip.MustParseAddr("203.0.113.10")
	upParams, err := json.Marshal(HelperTunUpParams{
		Name:       "pmretain0",
		MTU:        1400,
		IPv4CIDR:   "198.18.248.1/30",
		DNSServers: []string{"198.18.248.2"},
		BypassIPs:  []string{serverIP.String()},
		KillSwitch: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("reengage_fails_after_bypass_reinstall_error", func(t *testing.T) {
		rt := newSharedHostRouteTable()
		ks := &programmableKS{rt: rt}
		var lastDev *reconnectTestTun
		var failUpdate bool
		h := NewTunHelper(func(cfg platform.TunConfig) (platform.TunDevice, error) {
			d := &reconnectTestTun{rt: rt}
			if failUpdate {
				d.failUpdateErr = errors.New("bypass route failed")
			}
			lastDev = d
			return d, nil
		}, ks, t.Logf)
		defer h.Close()

		if _, err := h.tunUp(upParams); err != nil {
			t.Fatalf("initial tunUp: %v", err)
		}
		if _, _, err := h.tunCrashForSessionRetain(h.sessionSeq); err != nil {
			t.Fatalf("crash: %v", err)
		}

		failUpdate = true
		ks.engageErr = errors.New("blackhole add failed")
		if _, err := h.tunUp(upParams); err == nil {
			t.Fatal("expected tunUp error")
		}
		if lastDev.closed || !lastDev.dropped {
			t.Fatalf("expected failed TUN retained with bypass dropped, got closed=%v dropped=%v", lastDev.closed, lastDev.dropped)
		}
		st, err := h.tunKillSwitch(json.RawMessage(`{"action":"status"}`))
		if err != nil || !st.(HelperKillSwitchStatus).Active {
			t.Fatalf("expected kill switch status Active=true while TUN retained, got %+v err=%v", st, err)
		}
		// Another tun.up must be blocked until explicit release.
		if _, err := h.tunUp(upParams); err == nil {
			t.Fatal("expected tun.up refused while emergency TUN is retained")
		}
		// Explicit disengage releases retained TUN cleanly.
		st, err = h.tunKillSwitch(json.RawMessage(`{"action":"disengage"}`))
		if err != nil || st.(HelperKillSwitchStatus).Active || !lastDev.closed {
			t.Fatalf("explicit release failed: st=%+v err=%v closed=%v", st, err, lastDev.closed)
		}
	})

	t.Run("partial_disengage_cannot_restore_block_retains_tun", func(t *testing.T) {
		rt := newSharedHostRouteTable()
		ks := &programmableKS{rt: rt}
		var lastDev *reconnectTestTun
		h := NewTunHelper(func(cfg platform.TunConfig) (platform.TunDevice, error) {
			d := &reconnectTestTun{rt: rt}
			lastDev = d
			return d, nil
		}, ks, t.Logf)
		defer h.Close()

		if _, err := h.tunUp(upParams); err != nil {
			t.Fatalf("initial tunUp: %v", err)
		}
		if _, _, err := h.tunCrashForSessionRetain(h.sessionSeq); err != nil {
			t.Fatalf("crash: %v", err)
		}

		// Simulate Disengage failing AND leaving Kill Switch inactive with leftover route.
		ks.disengageErr = errors.New("remove 0.0.0.0/1 failed; restore 128.0.0.0/1 failed")
		ks.disengageDropAct = true
		ks.leftoverRoutes = []platform.KillSwitchRoute{{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1"}}

		if _, err := h.tunUp(upParams); err == nil {
			t.Fatal("expected tunUp error on broken disengage")
		}
		if lastDev.closed || !lastDev.dropped {
			t.Fatalf("expected TUN retained when Disengage broke Kill Switch: closed=%v dropped=%v", lastDev.closed, lastDev.dropped)
		}
		st, err := h.tunKillSwitch(json.RawMessage(`{"action":"status"}`))
		if err != nil || !st.(HelperKillSwitchStatus).Active {
			t.Fatalf("expected status Active=true via retained TUN, got %+v err=%v", st, err)
		}

		// Explicit disengage cleans up leftover KS routes AND closes retained TUN.
		ks.disengageErr = nil
		st, err = h.tunKillSwitch(json.RawMessage(`{"action":"disengage"}`))
		if err != nil || st.(HelperKillSwitchStatus).Active || !lastDev.closed || len(ks.Routes()) != 0 {
			t.Fatalf("explicit release failed: st=%+v err=%v closed=%v routes=%+v", st, err, lastDev.closed, ks.Routes())
		}
	})

	if platform.SupportsIPCFDPassing() {
		t.Run("fd_provider_branch_retains_tun_when_reengage_fails", func(t *testing.T) {
			rt := newSharedHostRouteTable()
			ks := &programmableKS{rt: rt}
			var lastDev *fdReconnectTestTun
			var failUpdate bool
			h := NewTunHelper(func(cfg platform.TunConfig) (platform.TunDevice, error) {
				d := &fdReconnectTestTun{reconnectTestTun: reconnectTestTun{rt: rt}}
				if failUpdate {
					d.failUpdateErr = errors.New("bypass route failed")
				}
				lastDev = d
				return d, nil
			}, ks, t.Logf)
			defer h.Close()

			res, err := h.tunUp(upParams)
			if err != nil {
				t.Fatalf("initial tunUp: %v", err)
			}
			withFD, ok := res.(platform.IPCResultWithFD)
			if !ok {
				t.Fatalf("expected IPCResultWithFD, got %T", res)
			}
			for _, fd := range withFD.FDs {
				_ = platform.CloseFD(fd)
			}
			if _, _, err := h.tunCrashForSessionRetain(h.sessionSeq); err != nil {
				t.Fatalf("crash: %v", err)
			}

			failUpdate = true
			ks.engageErr = errors.New("blackhole add failed")
			if _, err := h.tunUp(upParams); err == nil {
				t.Fatal("expected tunUp error on FD provider branch")
			}
			if lastDev.closed || !lastDev.dropped {
				t.Fatalf("expected FD-backed TUN retained with bypass dropped, got closed=%v dropped=%v", lastDev.closed, lastDev.dropped)
			}
			st, err := h.tunKillSwitch(json.RawMessage(`{"action":"status"}`))
			if err != nil || !st.(HelperKillSwitchStatus).Active {
				t.Fatalf("expected status Active=true on FD provider branch, got %+v err=%v", st, err)
			}
			st, err = h.tunKillSwitch(json.RawMessage(`{"action":"disengage"}`))
			if err != nil || st.(HelperKillSwitchStatus).Active || !lastDev.closed {
				t.Fatalf("explicit release failed on FD provider branch: st=%+v err=%v closed=%v", st, err, lastDev.closed)
			}
		})
	}
}

type fdReconnectTestTun struct {
	reconnectTestTun
}

func (d *fdReconnectTestTun) DupFD() (int, error) {
	a, b, err := platform.NewLeasePair()
	if err != nil {
		return -1, err
	}
	_ = platform.CloseFD(b)
	return a, nil
}
