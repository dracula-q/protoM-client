//go:build windows

package platform

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsTunSetup_GatewayGuardAndIPv6Protection(t *testing.T) {
	t.Run("gateway_detection_failure_aborts_before_split_routes", func(t *testing.T) {
		var cmds []string
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				cmds = append(cmds, cmd)
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "No routes\n", nil
				}
				return "", nil
			},
		}
		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.10")}

		_, err := setupWindowsTunNet(cfg, ops)
		if err == nil {
			t.Fatal("expected error when Windows default gateway is missing")
		}
		for _, c := range cmds {
			if strings.Contains(c, "0.0.0.0/1") || strings.Contains(c, "128.0.0.0/1") {
				t.Fatalf("installed /1 route despite gateway detection failure: %s", c)
			}
		}
		// DNS rollback must have been executed.
		rolledBackDNS := false
		for _, c := range cmds {
			if strings.Contains(c, "source=dhcp") {
				rolledBackDNS = true
			}
		}
		if !rolledBackDNS {
			t.Fatalf("expected DNS rollback on gateway failure; cmds=%v", cmds)
		}
	})

	t.Run("dual_stack_ipv6_routes_installed_and_rolled_back", func(t *testing.T) {
		var cmds []string
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				cmds = append(cmds, cmd)
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && strings.Contains(cmd, "ipv6 show route") {
					return "No       Manual    256  ::/0                       12  fe80::1\n", nil
				}
				return "", nil
			},
		}
		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{
			netip.MustParseAddr("203.0.113.10"),
			netip.MustParseAddr("2001:db8::10"),
		}
		ctrl, err := setupWindowsTunNet(cfg, ops)
		if err != nil {
			t.Fatalf("setupWindowsTunNet: %v", err)
		}
		wantSubstrs := []string{
			"route add 203.0.113.10 mask 255.255.255.255 192.168.1.1",
			"ipv4 add route 0.0.0.0/1",
			"ipv4 add route 128.0.0.0/1",
			"ipv6 add route 2001:db8::10/128 interface=12 nexthop=fe80::1",
			"ipv6 add route ::/1",
			"ipv6 add route 8000::/1",
		}
		joined := strings.Join(cmds, "\n")
		for _, sub := range wantSubstrs {
			if !strings.Contains(joined, sub) {
				t.Fatalf("expected command %q in:\n%s", sub, joined)
			}
		}
		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
	})

	t.Run("dual_stack_ipv6_route_failure_fails_closed", func(t *testing.T) {
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && strings.Contains(cmd, "ipv6 show route") {
					return "No       Manual    256  ::/0                       12  fe80::1\n", nil
				}
				if strings.Contains(cmd, "ipv6 add route 8000::/1") {
					return "", errors.New("access denied")
				}
				return "", nil
			},
		}
		cfg := DefaultTunConfig()
		if _, err := setupWindowsTunNet(cfg, ops); err == nil {
			t.Fatal("expected fail-closed error when IPv6 /1 route install fails on dual-stack Windows")
		}
	})
}

func TestWindowsTunSetupAppliesConfiguredMTU(t *testing.T) {
	var cmds []string
	ops := windowsTunOps{
		runOutput: func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			cmds = append(cmds, cmd)
			if name == "route" && len(args) >= 2 && args[0] == "print" {
				return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
			}
			if name == "netsh" && strings.Contains(cmd, "ipv6 show route") {
				return "No       Manual    256  ::/0                       12  fe80::1\n", nil
			}
			return "", nil
		},
	}
	cfg := DefaultTunConfig()
	cfg.MTU = 1280
	ctrl, err := setupWindowsTunNet(cfg, ops)
	if err != nil {
		t.Fatalf("setupWindowsTunNet: %v", err)
	}
	if err := ctrl.Close(); err != nil {
		t.Fatalf("ctrl.Close: %v", err)
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"netsh interface ipv4 set subinterface protom-tun mtu=1280 store=active",
		"netsh interface ipv6 set subinterface protom-tun mtu=1280 store=active",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing command %q in:\n%s", want, joined)
		}
	}
}

func TestParseWindowsDefaultRouteV6(t *testing.T) {
	sample := `
Publish  Type      Met  Prefix                    Idx  Gateway/Interface Name
-------  --------  ---  ------------------------  ---  ------------------------
No       Manual    256  ::/0                       12  fe80::1
`
	r, ok := parseWindowsDefaultRouteV6(sample)
	if !ok {
		t.Fatal("expected IPv6 default route to be parsed")
	}
	if r.InterfaceIdx != "12" || r.Gateway != "fe80::1" {
		t.Fatalf("parsed = %+v, want idx=12 gw=fe80::1", r)
	}
}

func TestWindowsTunSetup_BypassCIDRsAndPhysicalEgress(t *testing.T) {
	t.Run("bypass_cidrs_install_egress_update_and_close", func(t *testing.T) {
		var cmds []string
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				cmds = append(cmds, cmd)
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && strings.Contains(cmd, "ipv6 show route") {
					return "No       Manual    256  ::/0                       12  fe80::1\n", nil
				}
				return "", nil
			},
			findIfaceByIP: func(ip netip.Addr) (string, int) {
				if ip == netip.MustParseAddr("192.168.1.50") {
					return "Wi-Fi", 9
				}
				return "", 0
			},
			ifaceNameByIdx: func(idx int) string {
				if idx == 12 {
					return "Ethernet"
				}
				return ""
			},
		}

		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.10")}
		cfg.BypassCIDRs = []netip.Prefix{
			netip.MustParsePrefix("10.20.30.5/24"),
			netip.MustParsePrefix("10.20.30.0/24"), // duplicate
			netip.MustParsePrefix("127.0.0.0/8"),   // loopback skipped
			netip.MustParsePrefix("0.0.0.0/8"),     // unspecified skipped
			netip.MustParsePrefix("2001:db8:abcd::/48"),
			netip.MustParsePrefix("::1/128"), // loopback skipped
		}

		ctrl, err := setupWindowsTunNet(cfg, ops)
		if err != nil {
			t.Fatalf("setupWindowsTunNet: %v", err)
		}
		egress := ctrl.PhysicalEgress()
		if egress.IPv4IfIndex != 9 || egress.IPv4Dev != "Wi-Fi" || egress.IPv6IfIndex != 12 || egress.IPv6Dev != "Ethernet" {
			t.Fatalf("PhysicalEgress() = %+v, want v4=(Wi-Fi,9) v6=(Ethernet,12)", egress)
		}

		joined := strings.Join(cmds, "\n")
		for _, want := range []string{
			"route add 203.0.113.10 mask 255.255.255.255 192.168.1.1 metric 1",
			"route add 10.20.30.0 mask 255.255.255.0 192.168.1.1 metric 1",
			"netsh interface ipv6 add route 2001:db8:abcd::/48 interface=12 nexthop=fe80::1 metric=1 store=active",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("missing expected command %q in:\n%s", want, joined)
			}
		}
		if strings.Contains(joined, "127.0.0.0") || strings.Contains(joined, "::1/128") {
			t.Fatalf("unexpected loopback bypass route installed in:\n%s", joined)
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		joinedAfter := strings.Join(cmds, "\n")
		for _, wantDel := range []string{
			"route delete 10.20.30.0 mask 255.255.255.0 192.168.1.1",
			"netsh interface ipv6 delete route 2001:db8:abcd::/48 interface=12 nexthop=fe80::1 store=active",
		} {
			if !strings.Contains(joinedAfter, wantDel) {
				t.Fatalf("missing expected teardown command %q in:\n%s", wantDel, joinedAfter)
			}
		}
	})

	t.Run("bypass_cidr_failure_rolls_back", func(t *testing.T) {
		var cmds []string
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				cmds = append(cmds, cmd)
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if strings.Contains(cmd, "route add 10.20.30.0") {
					return "", errors.New("route failed")
				}
				return "", nil
			},
		}
		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.10")}
		cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("10.20.30.0/24")}

		if _, err := setupWindowsTunNet(cfg, ops); err == nil {
			t.Fatal("expected error when BypassCIDR route add fails")
		}
		joined := strings.Join(cmds, "\n")
		if !strings.Contains(joined, "route delete 203.0.113.10 mask 255.255.255.255 192.168.1.1") {
			t.Fatalf("expected rollback of previously installed IPv4 bypass route; cmds=\n%s", joined)
		}
	})

	t.Run("ipv4_ifindex_fallback_from_netsh", func(t *testing.T) {
		ops := windowsTunOps{
			runOutput: func(name string, args ...string) (string, error) {
				cmd := name + " " + strings.Join(args, " ")
				if name == "route" && len(args) >= 2 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && strings.Contains(cmd, "ipv4 show route") {
					return "No       Manual    256  0.0.0.0/0                  14  192.168.1.1\n", nil
				}
				return "", nil
			},
			findIfaceByIP:  func(netip.Addr) (string, int) { return "", 0 },
			ifaceNameByIdx: func(idx int) string { return "LAN" },
		}
		ctrl, err := setupWindowsTunNet(DefaultTunConfig(), ops)
		if err != nil {
			t.Fatalf("setupWindowsTunNet: %v", err)
		}
		defer ctrl.Close()
		if got := ctrl.PhysicalEgress(); got.IPv4IfIndex != 14 || got.IPv4Dev != "LAN" {
			t.Fatalf("PhysicalEgress() = %+v, want IPv4IfIndex=14 IPv4Dev=LAN", got)
		}
	})
}

func TestWindowsIPv4UnicastIfEncoding(t *testing.T) {
	v := ipv4UnicastIfValue(12)
	var raw [4]byte
	binary.NativeEndian.PutUint32(raw[:], uint32(v))
	if got := binary.BigEndian.Uint32(raw[:]); got != 12 {
		t.Fatalf("network byte order encoding of 12 decoded as %d, want 12", got)
	}
}

func TestWindowsTunBypassJournal_CrashRecoveryAndLiveLockProtection(t *testing.T) {
	journalPath := filepath.Join(t.TempDir(), "protom-tun-bypass.json")
	var deleted []string
	ops := windowsTunOps{
		bypassJournalPath: journalPath,
		runOutput: func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			if name == "route" && len(args) >= 1 && args[0] == "print" {
				return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
			}
			if name == "netsh" && strings.Contains(cmd, "ipv6 show route") {
				return "No       Manual    256  ::/0                       12  fe80::1\n", nil
			}
			if strings.Contains(cmd, "delete") {
				deleted = append(deleted, cmd)
			}
			return "", nil
		},
	}

	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("2001:db8::10"),
	}
	cfg.BypassCIDRs = []netip.Prefix{
		netip.MustParsePrefix("10.20.30.0/24"),
	}
	ctrl, err := setupWindowsTunNet(cfg, ops)
	if err != nil {
		t.Fatalf("setupWindowsTunNet: %v", err)
	}

	// Journal must exist immediately after setup.
	if _, err := os.Stat(journalPath); err != nil {
		t.Fatalf("expected bypass journal on disk: %v", err)
	}

	// While ctrl holds the LockFileEx guard, recovery must be a safe no-op.
	if err := recoverWindowsTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover while live: %v", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("recover clobbered live Windows TUN routes: %v", deleted)
	}

	// Simulate abrupt helper crash: release file lock without calling ctrl.Close().
	ctrl.mu.Lock()
	if ctrl.bypassLock != nil {
		_ = ctrl.bypassLock.Close()
		ctrl.bypassLock = nil
	}
	ctrl.mu.Unlock()

	if err := recoverWindowsTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover after crash: %v", err)
	}
	joined := strings.Join(deleted, "\n")
	for _, want := range []string{
		"route delete 203.0.113.10 mask 255.255.255.255 192.168.1.1",
		"route delete 10.20.30.0 mask 255.255.255.0 192.168.1.1",
		"netsh interface ipv6 delete route 2001:db8::10/128 interface=12 nexthop=fe80::1 store=active",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing crash-recovery delete %q in:\n%s", want, joined)
		}
	}
	if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal removed after recovery, err=%v", err)
	}
	_ = ctrl.Close()
}
