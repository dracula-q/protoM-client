package desktopshared

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/platform"
)

type fakeAuditKS struct {
	active bool
}

func (f *fakeAuditKS) Engage([]netip.Addr) error          { f.active = true; return nil }
func (f *fakeAuditKS) UpdateBypassIPs([]netip.Addr) error { return nil }
func (f *fakeAuditKS) Disengage() error                   { f.active = false; return nil }
func (f *fakeAuditKS) Active() bool                       { return f.active }

func TestHelperRejectsClientSuppliedWintunParams(t *testing.T) {
	h := NewTunHelper(nil, nil, nil)

	for _, tc := range []struct {
		name string
		req  HelperTunUpParams
	}{
		{
			name: "wintun_dll_dir",
			req: HelperTunUpParams{
				Name:         "pm0",
				IPv4CIDR:     "10.10.0.2/30",
				WintunDLLDir: "/tmp/evil",
			},
		},
		{
			name: "wintun_sha256",
			req: HelperTunUpParams{
				Name:         "pm0",
				IPv4CIDR:     "10.10.0.2/30",
				WintunSHA256: "deadbeef",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			_, err = h.Handle(context.Background(), platform.IPCPeer{}, platform.IPCRequest{
				Op:     platform.IPCOpTunUp,
				Params: raw,
			})
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "wintun") {
				t.Fatalf("expected client-supplied wintun parameter rejection, got: %v", err)
			}
		})
	}
}

func TestParseHelperBypassCIDRAndEndpointsValidation(t *testing.T) {
	if _, err := parseHelperBypassCIDR("::ffff:1.2.3.4/64"); err == nil {
		t.Fatal("expected IPv4-mapped IPv6 CIDR with prefix < /96 to be rejected")
	}
	if p, err := parseHelperBypassCIDR("::ffff:192.0.2.1/120"); err != nil || p.Bits() != 24 {
		t.Fatalf("expected ::ffff:192.0.2.1/120 -> IPv4 /24, got (%v, %v)", p, err)
	}

	_, err := parseHelperBypassEndpoints([]platform.BypassEndpoint{
		{IP: netip.MustParseAddr("198.51.100.1"), Proto: "icmp", PortLow: 443, PortHigh: 443},
	})
	if err == nil {
		t.Fatal("expected invalid endpoint proto 'icmp' to be rejected")
	}
}

func TestHelperKillSwitchEngageRejectedWhileClosing(t *testing.T) {
	ks := &fakeAuditKS{}
	h := NewTunHelper(nil, ks, nil)
	h.mu.Lock()
	h.closingServer = true
	h.mu.Unlock()

	raw, err := json.Marshal(HelperKillSwitchParams{
		Action:    "engage",
		BypassIPs: []string{"198.51.100.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Handle(context.Background(), platform.IPCPeer{}, platform.IPCRequest{
		Op:     platform.IPCOpTunKillSwitch,
		Params: raw,
	})
	if err == nil {
		t.Fatal("expected killswitch engage to fail while helper is shutting down")
	}
	if ks.Active() {
		t.Fatal("kill switch must not be engaged while helper is closing")
	}
}

func TestServerAddrCacheRefreshPushesFreshHostMapWhenBypassIPsUnchanged(t *testing.T) {
	addr := netip.MustParseAddr("198.51.100.42")
	cache := NewServerAddrCache(
		[]config.Link{{Server: "vpn.example:443"}},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "vpn.example" {
				return []netip.Addr{addr}, nil
			}
			return nil, nil
		},
	)
	if _, err := cache.PrimeAndValidate(context.Background()); err != nil {
		t.Fatalf("PrimeAndValidate failed: %v", err)
	}

	var pushedFresh map[string][]string
	cache.SetBypassDetailsUpdater(func(ips []netip.Addr, eps []platform.BypassEndpoint, fresh map[string][]string) error {
		pushedFresh = fresh
		return nil
	})

	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if got := pushedFresh["vpn.example"]; len(got) != 1 || got[0] != "198.51.100.42" {
		t.Fatalf("expected fresh host map to be pushed even when bypass IPs unchanged, got %v", pushedFresh)
	}
}

func TestServerAddrCacheRecordServerUDPPortsTriggersImmediateBypassUpdate(t *testing.T) {
	addr := netip.MustParseAddr("198.51.100.42")
	cache := NewServerAddrCache(
		[]config.Link{{Server: "vpn.example:2000", PortLow: 2000, PortHigh: 2100}},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "vpn.example" {
				return []netip.Addr{addr}, nil
			}
			return nil, nil
		},
	)
	if _, err := cache.PrimeAndValidate(context.Background()); err != nil {
		t.Fatalf("PrimeAndValidate failed: %v", err)
	}
	cache.SetTunActive(true)

	var calls int
	var lastEndpoints []platform.BypassEndpoint
	cache.SetBypassDetailsUpdater(func(ips []netip.Addr, eps []platform.BypassEndpoint, fresh map[string][]string) error {
		calls++
		lastEndpoints = eps
		return nil
	})

	// 1. Dynamic UDP port learned for cached hostname -> immediate updater push.
	cache.RecordServerUDPPorts("vpn.example", 8443, 8443)
	if calls != 1 {
		t.Fatalf("expected 1 synchronous bypass update, got %d", calls)
	}
	wantSingle := platform.BypassEndpoint{IP: addr, PortLow: 8443, PortHigh: 8443, Proto: "udp"}
	foundSingle := false
	for _, ep := range lastEndpoints {
		if ep == wantSingle {
			foundSingle = true
			break
		}
	}
	if !foundSingle {
		t.Fatalf("expected dynamic UDP bypass endpoint %+v in %+v", wantSingle, lastEndpoints)
	}

	// 2. Duplicate call is idempotent (no redundant updater IPC).
	cache.RecordServerUDPPorts("vpn.example", 8443, 8443)
	if calls != 1 {
		t.Fatalf("duplicate RecordServerUDPPorts should not re-trigger updater, calls=%d", calls)
	}

	// 3. Dynamic UDP port range learned by IP literal -> emits range endpoint & persists across Refresh.
	cache.RecordServerUDPPorts("198.51.100.42", 30000, 30100)
	if calls != 2 {
		t.Fatalf("expected 2nd synchronous bypass update for new range, got %d", calls)
	}
	wantRange := platform.BypassEndpoint{IP: addr, PortLow: 30000, PortHigh: 30100, Proto: "udp"}
	foundRange := false
	for _, ep := range cache.BypassEndpoints() {
		if ep == wantRange {
			foundRange = true
			break
		}
	}
	if !foundRange {
		t.Fatalf("expected dynamic UDP range endpoint %+v in BypassEndpoints=%+v", wantRange, cache.BypassEndpoints())
	}

	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	foundAfterRefresh := false
	for _, ep := range lastEndpoints {
		if ep == wantRange {
			foundAfterRefresh = true
			break
		}
	}
	if !foundAfterRefresh {
		t.Fatalf("expected dynamic UDP range endpoint %+v to persist across Refresh, got %+v", wantRange, lastEndpoints)
	}
}
