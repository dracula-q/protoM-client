//go:build linux && !android

package platform

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxHelpers(t *testing.T) {
	// CAP_NET_ADMIN is bit 12 -> 0x1000.
	if !parseCapEffHasBit("Name:\ttest\nCapEff:\t0000000000001000\n", 12) {
		t.Fatal("expected CAP_NET_ADMIN bit 12 to be detected")
	}
	if parseCapEffHasBit("Name:\ttest\nCapEff:\t0000000000000000\n", 12) {
		t.Fatal("unexpected CAP_NET_ADMIN bit on zero CapEff")
	}

	r, err := parseLinuxDefaultRoute("default via 192.168.1.1 dev eth0 proto dhcp metric 100\n")
	if err != nil {
		t.Fatalf("parseLinuxDefaultRoute: %v", err)
	}
	if r.Gateway != "192.168.1.1" || r.Dev != "eth0" {
		t.Fatalf("parsed route = %+v, want via 192.168.1.1 dev eth0", r)
	}
}

func TestFDTunDevice_SingleOwnerCloseOnce(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatalf("unix.Pipe: %v", err)
	}
	wFile := os.NewFile(uintptr(fds[1]), "pipe-w")
	defer wFile.Close()

	closeCount := 0
	var mu sync.Mutex
	dev, err := newFDTunDevice(fds[0], "test-fd-tun", 1400, func() error {
		mu.Lock()
		closeCount++
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("newFDTunDevice: %v", err)
	}

	if _, err := wFile.Write([]byte("hello-packet")); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	buf := make([]byte, 64)
	n, err := dev.ReadPacket(buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if string(buf[:n]) != "hello-packet" {
		t.Fatalf("got %q, want %q", string(buf[:n]), "hello-packet")
	}

	// Concurrent Close calls must invoke cleanup/close exactly once.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = dev.Close()
		}()
	}
	wg.Wait()

	mu.Lock()
	gotCloseCount := closeCount
	mu.Unlock()
	if gotCloseCount != 1 {
		t.Fatalf("onClose called %d times, want 1", gotCloseCount)
	}
	if _, err := dev.ReadPacket(buf); err == nil {
		t.Fatal("ReadPacket after Close must fail")
	}
}

type fakeLinuxNet struct {
	mu                sync.Mutex
	defaultV4         string
	defaultV6         string
	defaultV6Er       error
	routesV4          map[string]string
	routesV6          map[string]string
	linkUp            bool
	dnsActive         bool
	resolvconfActive  bool
	resolvconfStdin   string
	commands          []string
	failOn            func(cmd string) error
	noResolvctl       bool
	resolvectlStopped bool
	hasResolvconf     bool
	resolvConfPath    string
	resolvBackupPath  string
}

func newFakeLinuxNet() *fakeLinuxNet {
	return &fakeLinuxNet{
		defaultV4: "default via 192.168.1.1 dev eth0 proto dhcp metric 100\n",
		defaultV6: "default via fe80::1 dev eth0 proto ra metric 100\n",
		routesV4:  make(map[string]string),
		routesV6:  make(map[string]string),
		// Default to non-existent unwritable paths so tests never touch host /etc/resolv.conf.
		resolvConfPath:   "/nonexistent-protom-test/resolv.conf",
		resolvBackupPath: "/nonexistent-protom-test/resolv.backup",
	}
}

func (f *fakeLinuxNet) ops() linuxTunOps {
	return linuxTunOps{
		resolvConfPath:   f.resolvConfPath,
		resolvBackupPath: f.resolvBackupPath,
		lookPath: func(file string) (string, error) {
			if file == "resolvectl" && f.noResolvctl {
				return "", errors.New("resolvectl not found")
			}
			if file == "resolvconf" && !f.hasResolvconf {
				return "", errors.New("resolvconf not found")
			}
			return "/usr/bin/" + file, nil
		},
		runWithStdin: func(stdin string, name string, args ...string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			cmdStr := name + " " + strings.Join(args, " ")
			f.commands = append(f.commands, cmdStr)
			if f.failOn != nil {
				if err := f.failOn(cmdStr); err != nil {
					return err
				}
			}
			if strings.HasSuffix(name, "resolvconf") && len(args) >= 2 && args[0] == "-a" {
				f.resolvconfActive = true
				f.resolvconfStdin = stdin
			}
			return nil
		},
		runOutput: func(name string, args ...string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			cmdStr := name + " " + strings.Join(args, " ")
			f.commands = append(f.commands, cmdStr)
			if f.failOn != nil {
				if err := f.failOn(cmdStr); err != nil {
					return "", err
				}
			}

			switch {
			case name == "ip" && len(args) >= 4 && args[0] == "-4" && args[1] == "route" && args[2] == "show" && args[3] == "default":
				return f.defaultV4, nil
			case name == "ip" && len(args) >= 4 && args[0] == "-6" && args[1] == "route" && args[2] == "show" && args[3] == "default":
				if f.defaultV6Er != nil {
					return "", f.defaultV6Er
				}
				return f.defaultV6, nil
			case name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact":
				tbl := f.routesV4
				if args[0] == "-6" {
					tbl = f.routesV6
				}
				if line, ok := tbl[args[4]]; ok {
					return line + "\n", nil
				}
				return "", nil
			case name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "add":
				tbl := f.routesV4
				if args[0] == "-6" {
					tbl = f.routesV6
				}
				if _, exists := tbl[args[3]]; exists {
					return "", errors.New("RTNETLINK answers: File exists")
				}
				tbl[args[3]] = strings.Join(args[3:], " ")
				return "", nil
			case name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "del":
				tbl := f.routesV4
				if args[0] == "-6" {
					tbl = f.routesV6
				}
				if _, exists := tbl[args[3]]; !exists {
					return "", errors.New("RTNETLINK answers: No such process")
				}
				delete(tbl, args[3])
				return "", nil
			case name == "ip" && len(args) >= 4 && args[0] == "link" && args[1] == "set":
				last := args[len(args)-1]
				if last == "up" {
					f.linkUp = true
				} else if last == "down" {
					f.linkUp = false
				}
				return "", nil
			case strings.HasSuffix(name, "resolvectl") && len(args) >= 1:
				switch args[0] {
				case "status":
					if f.resolvectlStopped {
						return "", errors.New("Failed to get global data: Unit dbus-org.freedesktop.resolve1.service not found.")
					}
					return "Global\n  Protocols: +LLMNR\n", nil
				case "dns", "domain":
					f.dnsActive = true
				case "revert":
					f.dnsActive = false
				}
				return "", nil
			case strings.HasSuffix(name, "resolvconf") && len(args) >= 2 && args[0] == "-d":
				f.resolvconfActive = false
				return "", nil
			}
			return "", nil
		},
	}
}

func TestLinuxTunSetup_NormalLifecycleAndIPv6(t *testing.T) {
	net := newFakeLinuxNet()
	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("2001:db8::10"),
	}

	ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}
	if !net.linkUp || !net.dnsActive {
		t.Fatalf("expected linkUp=%v dnsActive=%v to both be true", net.linkUp, net.dnsActive)
	}
	for _, wantV4 := range []string{"203.0.113.10/32", "0.0.0.0/1", "128.0.0.0/1"} {
		if _, ok := net.routesV4[wantV4]; !ok {
			t.Fatalf("missing IPv4 route %s; routesV4=%v", wantV4, net.routesV4)
		}
	}
	for _, wantV6 := range []string{"2001:db8::10/128", "::/1", "8000::/1"} {
		if _, ok := net.routesV6[wantV6]; !ok {
			t.Fatalf("missing IPv6 route %s; routesV6=%v", wantV6, net.routesV6)
		}
	}

	if err := ctrl.Close(); err != nil {
		t.Fatalf("ctrl.Close: %v", err)
	}
	if net.linkUp || net.dnsActive {
		t.Fatalf("expected linkUp=%v dnsActive=%v to both be false after Close", net.linkUp, net.dnsActive)
	}
	if len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("routes leaked after Close: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	// Idempotent second Close.
	if err := ctrl.Close(); err != nil {
		t.Fatalf("second ctrl.Close: %v", err)
	}
}

func TestLinuxTunSetupAppliesConfiguredMTU(t *testing.T) {
	net := newFakeLinuxNet()
	cfg := DefaultTunConfig()
	cfg.MTU = 1280
	ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}
	if err := ctrl.Close(); err != nil {
		t.Fatalf("ctrl.Close: %v", err)
	}
	want := "ip link set dev protom-tun mtu 1280 up"
	found := false
	for _, cmd := range net.commands {
		if cmd == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing command %q in %v", want, net.commands)
	}
}

func TestLinuxTunSetup_DNSFailureRollsBackEverything(t *testing.T) {
	for _, mode := range []string{"missing_resolvectl", "domain_fails"} {
		t.Run(mode, func(t *testing.T) {
			net := newFakeLinuxNet()
			if mode == "missing_resolvectl" {
				net.noResolvctl = true
			} else {
				net.failOn = func(cmd string) error {
					if strings.Contains(cmd, "resolvectl domain") {
						return errors.New("systemd-resolved not running")
					}
					return nil
				}
			}
			cfg := DefaultTunConfig()
			cfg.BypassIPs = []netip.Addr{
				netip.MustParseAddr("203.0.113.10"),
				netip.MustParseAddr("2001:db8::10"),
			}

			ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
			if err == nil {
				_ = ctrl.Close()
				t.Fatal("expected DNS failure to fail TUN setup")
			}
			if net.linkUp || net.dnsActive {
				t.Fatalf("expected rollback to clear linkUp=%v dnsActive=%v", net.linkUp, net.dnsActive)
			}
			if len(net.routesV4) != 0 || len(net.routesV6) != 0 {
				t.Fatalf("routes not rolled back on DNS failure: v4=%v v6=%v", net.routesV4, net.routesV6)
			}
		})
	}
}

func TestLinuxTunSetup_PreservesForeignBypassAndRefusesForeignSplitRoute(t *testing.T) {
	t.Run("preserves_foreign_32_and_128_routes", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.routesV4["203.0.113.10/32"] = "203.0.113.10 via 10.0.0.1 dev wg0 proto static"
		net.routesV6["2001:db8::10/128"] = "2001:db8::10 via fe80::99 dev eth1 proto static"

		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{
			netip.MustParseAddr("203.0.113.10"), // pre-existing foreign
			netip.MustParseAddr("203.0.113.20"), // new owned
			netip.MustParseAddr("2001:db8::10"), // pre-existing foreign
			netip.MustParseAddr("2001:db8::20"), // new owned
		}

		ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err != nil {
			t.Fatalf("setupLinuxTunNet: %v", err)
		}
		if net.routesV4["203.0.113.10/32"] != "203.0.113.10 via 10.0.0.1 dev wg0 proto static" {
			t.Fatalf("foreign /32 route was overwritten: %q", net.routesV4["203.0.113.10/32"])
		}
		if net.routesV6["2001:db8::10/128"] != "2001:db8::10 via fe80::99 dev eth1 proto static" {
			t.Fatalf("foreign /128 route was overwritten: %q", net.routesV6["2001:db8::10/128"])
		}
		if _, ok := net.routesV4["203.0.113.20/32"]; !ok {
			t.Fatal("expected new /32 bypass route to be installed")
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		// Foreign /32 and /128 routes must remain intact after teardown!
		if net.routesV4["203.0.113.10/32"] != "203.0.113.10 via 10.0.0.1 dev wg0 proto static" {
			t.Fatalf("foreign /32 route deleted or altered on Close: %v", net.routesV4)
		}
		if net.routesV6["2001:db8::10/128"] != "2001:db8::10 via fe80::99 dev eth1 proto static" {
			t.Fatalf("foreign /128 route deleted or altered on Close: %v", net.routesV6)
		}
		// Owned routes must be cleaned up.
		if _, ok := net.routesV4["203.0.113.20/32"]; ok {
			t.Fatal("owned /32 bypass route leaked after Close")
		}
		if _, ok := net.routesV4["0.0.0.0/1"]; ok {
			t.Fatal("0.0.0.0/1 leaked after Close")
		}
	})

	t.Run("refuses_foreign_ipv4_split_route_and_rolls_back", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.routesV4["128.0.0.0/1"] = "128.0.0.0/1 dev other-vpn"
		net.routesV4["203.0.113.10/32"] = "203.0.113.10 via 10.0.0.1 dev eth1"

		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{
			netip.MustParseAddr("203.0.113.10"), // foreign
			netip.MustParseAddr("203.0.113.20"), // owned
		}

		_, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if !errors.Is(err, ErrTunConflict) {
			t.Fatalf("expected ErrTunConflict on existing 128.0.0.0/1, got %v", err)
		}
		// 0.0.0.0/1 and owned 203.0.113.20/32 must be rolled back; foreign routes untouched!
		if _, ok := net.routesV4["0.0.0.0/1"]; ok {
			t.Fatal("0.0.0.0/1 was not rolled back")
		}
		if _, ok := net.routesV4["203.0.113.20/32"]; ok {
			t.Fatal("owned bypass route was not rolled back")
		}
		if net.routesV4["128.0.0.0/1"] != "128.0.0.0/1 dev other-vpn" {
			t.Fatalf("foreign 128.0.0.0/1 was clobbered: %v", net.routesV4)
		}
		if net.routesV4["203.0.113.10/32"] != "203.0.113.10 via 10.0.0.1 dev eth1" {
			t.Fatalf("foreign /32 was clobbered: %v", net.routesV4)
		}
		if net.linkUp {
			t.Fatal("link was not brought down on rollback")
		}
	})

	t.Run("refuses_foreign_ipv6_split_route_and_rolls_back", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.routesV6["8000::/1"] = "8000::/1 dev other-vpn"

		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.20")}

		_, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if !errors.Is(err, ErrTunConflict) {
			t.Fatalf("expected ErrTunConflict on existing 8000::/1, got %v", err)
		}
		if len(net.routesV4) != 0 {
			t.Fatalf("IPv4 routes not rolled back on IPv6 conflict: %v", net.routesV4)
		}
		if _, ok := net.routesV6["::/1"]; ok {
			t.Fatal("::/1 was not rolled back")
		}
		if net.routesV6["8000::/1"] != "8000::/1 dev other-vpn" {
			t.Fatalf("foreign 8000::/1 was clobbered: %v", net.routesV6)
		}
		if net.linkUp {
			t.Fatal("link was not brought down on rollback")
		}
	})
}

func TestLinuxTunSetup_IPv6ProtectionFailClosedAndDisabledHost(t *testing.T) {
	t.Run("active_ipv6_route_install_failure_fails_closed", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.failOn = func(cmd string) error {
			if cmd == "ip -6 route add 8000::/1 dev protom-tun" {
				return errors.New("RTNETLINK answers: Permission denied")
			}
			return nil
		}
		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.20")}

		_, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err == nil {
			t.Fatal("expected fail-closed error when IPv6 route installation fails on dual-stack host")
		}
		if len(net.routesV4) != 0 || len(net.routesV6) != 0 || net.linkUp {
			t.Fatalf("expected complete rollback on IPv6 failure: v4=%v v6=%v up=%v", net.routesV4, net.routesV6, net.linkUp)
		}
	})

	t.Run("ipv6_disabled_in_kernel_allows_ipv4_only_host", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.defaultV6Er = errors.New("RTNETLINK answers: Address family not supported by protocol")
		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.20")}

		ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err != nil {
			t.Fatalf("expected IPv4-only host with disabled IPv6 to succeed, got: %v", err)
		}
		defer ctrl.Close()
		if _, ok := net.routesV4["0.0.0.0/1"]; !ok {
			t.Fatal("missing IPv4 0.0.0.0/1 route")
		}
	})
}

func TestLinuxTunController_UpdateBypassIPsOnNetworkChange(t *testing.T) {
	net := newFakeLinuxNet()
	net.routesV4["198.51.100.5/32"] = "198.51.100.5 via 10.0.0.1 dev eth9" // foreign

	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("198.51.100.5"),
	}
	ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}
	defer ctrl.Close()

	// Simulate network change to wlan0 with new gateway and updated server IPs.
	net.mu.Lock()
	net.defaultV4 = "default via 10.20.0.1 dev wlan0 proto dhcp metric 50\n"
	net.mu.Unlock()

	err = ctrl.UpdateBypassIPs([]netip.Addr{
		netip.MustParseAddr("203.0.113.10"), // kept, should move to 10.20.0.1 wlan0
		netip.MustParseAddr("203.0.113.99"), // newly added
		netip.MustParseAddr("198.51.100.5"), // foreign, must stay untouched
	})
	if err != nil {
		t.Fatalf("UpdateBypassIPs: %v", err)
	}
	if !strings.Contains(net.routesV4["203.0.113.10/32"], "10.20.0.1") {
		t.Fatalf("203.0.113.10/32 not updated to new gateway: %q", net.routesV4["203.0.113.10/32"])
	}
	if !strings.Contains(net.routesV4["203.0.113.99/32"], "10.20.0.1") {
		t.Fatalf("203.0.113.99/32 not added: %q", net.routesV4["203.0.113.99/32"])
	}
	if net.routesV4["198.51.100.5/32"] != "198.51.100.5 via 10.0.0.1 dev eth9" {
		t.Fatalf("foreign route clobbered during bypass update: %q", net.routesV4["198.51.100.5/32"])
	}

	// Remove 203.0.113.10 on next update.
	if err := ctrl.UpdateBypassIPs([]netip.Addr{netip.MustParseAddr("203.0.113.99")}); err != nil {
		t.Fatalf("UpdateBypassIPs remove: %v", err)
	}
	if _, ok := net.routesV4["203.0.113.10/32"]; ok {
		t.Fatal("stale owned bypass route 203.0.113.10/32 was not deleted")
	}
	if net.routesV4["198.51.100.5/32"] != "198.51.100.5 via 10.0.0.1 dev eth9" {
		t.Fatalf("foreign route altered during removal: %q", net.routesV4["198.51.100.5/32"])
	}
}

func TestLinuxDNS_ThreeTierCascade(t *testing.T) {
	t.Run("tier2_resolvconf_when_systemd_resolved_disabled", func(t *testing.T) {
		// Simulates Arch Linux + NetworkManager where resolvectl binary exists
		// but systemd-resolved daemon is stopped, and openresolv is available.
		net := newFakeLinuxNet()
		net.resolvectlStopped = true
		net.hasResolvconf = true

		cfg := DefaultTunConfig()
		ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err != nil {
			t.Fatalf("setupLinuxTunNet with resolvconf fallback: %v", err)
		}
		if net.dnsActive {
			t.Fatal("resolvectl should NOT have been used when resolvectl status failed")
		}
		if !net.resolvconfActive {
			t.Fatal("expected resolvconf tier 2 to be active")
		}
		wantStdin := "# Generated by protoM\nnameserver 198.18.0.2\n"
		if net.resolvconfStdin != wantStdin {
			t.Fatalf("resolvconf stdin = %q, want %q", net.resolvconfStdin, wantStdin)
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		if net.resolvconfActive {
			t.Fatal("expected resolvconf -d to deactivate DNS on Close")
		}
	})

	t.Run("tier3_direct_resolv_conf_regular_file_backup_and_restore", func(t *testing.T) {
		// Simulates Arch Linux + NetworkManager + Niri: resolvectl daemon stopped,
		// no resolvconf, /etc/resolv.conf is a regular file generated by NetworkManager.
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		origContent := "# Generated by NetworkManager\nsearch lan\nnameserver 192.168.1.1\n"
		if err := os.WriteFile(confPath, []byte(origContent), 0o644); err != nil {
			t.Fatalf("write original resolv.conf: %v", err)
		}

		net := newFakeLinuxNet()
		net.resolvectlStopped = true
		net.hasResolvconf = false
		net.resolvConfPath = confPath
		net.resolvBackupPath = backupPath

		cfg := DefaultTunConfig()
		ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err != nil {
			t.Fatalf("setupLinuxTunNet direct resolv.conf: %v", err)
		}

		gotNew, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read replaced resolv.conf: %v", err)
		}
		wantNew := "# Generated by protoM\nnameserver 198.18.0.2\n"
		if string(gotNew) != wantNew {
			t.Fatalf("resolv.conf = %q, want %q", string(gotNew), wantNew)
		}
		if _, err := os.Stat(backupPath); err != nil {
			t.Fatalf("expected backup file %s to exist: %v", backupPath, err)
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		gotRestored, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read restored resolv.conf: %v", err)
		}
		if string(gotRestored) != origContent {
			t.Fatalf("restored resolv.conf = %q, want %q", string(gotRestored), origContent)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected backup file to be removed after Close, got err=%v", err)
		}
	})

	t.Run("tier3_direct_resolv_conf_preserves_symlink_and_target", func(t *testing.T) {
		dir := t.TempDir()
		targetPath := filepath.Join(dir, "nm-resolv.conf")
		targetContent := "# Generated by NetworkManager\nnameserver 10.0.0.1\n"
		if err := os.WriteFile(targetPath, []byte(targetContent), 0o644); err != nil {
			t.Fatalf("write symlink target: %v", err)
		}
		confPath := filepath.Join(dir, "resolv.conf")
		if err := os.Symlink(targetPath, confPath); err != nil {
			t.Fatalf("create resolv.conf symlink: %v", err)
		}
		backupPath := filepath.Join(dir, "protom-resolv.backup")

		net := newFakeLinuxNet()
		net.noResolvctl = true
		net.hasResolvconf = false
		net.resolvConfPath = confPath
		net.resolvBackupPath = backupPath

		cfg := DefaultTunConfig()
		ctrl, err := setupLinuxTunNet("protom-tun", cfg, net.ops())
		if err != nil {
			t.Fatalf("setupLinuxTunNet symlink resolv.conf: %v", err)
		}

		// Symlink target must NEVER be modified.
		gotTarget, err := os.ReadFile(targetPath)
		if err != nil {
			t.Fatalf("read symlink target: %v", err)
		}
		if string(gotTarget) != targetContent {
			t.Fatalf("symlink target was clobbered: got %q, want %q", string(gotTarget), targetContent)
		}
		// confPath itself should now be a regular file with protoM DNS.
		fi, err := os.Lstat(confPath)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("expected regular file at %s while active, lstat=%v err=%v", confPath, fi, err)
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		// Symlink must be atomically restored pointing to exact original target.
		fi, err = os.Lstat(confPath)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink restored at %s, lstat=%v err=%v", confPath, fi, err)
		}
		linkTarget, err := os.Readlink(confPath)
		if err != nil || linkTarget != targetPath {
			t.Fatalf("restored symlink target = %q (err=%v), want %q", linkTarget, err, targetPath)
		}
	})

	t.Run("tier3_crash_recovery_preserves_original_backup", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		origContent := "# Original ISP DNS\nnameserver 1.1.1.1\n"
		if err := os.WriteFile(confPath, []byte(origContent), 0o644); err != nil {
			t.Fatalf("write original resolv.conf: %v", err)
		}

		// First session applies direct resolv.conf and "crashes" (never calls Close).
		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("first applyDirectLinuxResolvConf: %v", err)
		}
		// Second session starts after crash: must NOT overwrite original backup with protoM content.
		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("second applyDirectLinuxResolvConf: %v", err)
		}
		// RecoverDirectLinuxResolvConf restores the true original content.
		if err := recoverDirectLinuxResolvConf(confPath, backupPath); err != nil {
			t.Fatalf("recoverDirectLinuxResolvConf: %v", err)
		}
		got, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read recovered resolv.conf: %v", err)
		}
		if string(got) != origContent {
			t.Fatalf("recovered resolv.conf = %q, want %q", string(got), origContent)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup file not removed after recovery: %v", err)
		}
	})

	t.Run("layers_cleanly_above_own_killswitch_blackhole_route", func(t *testing.T) {
		net := newFakeLinuxNet()
		net.routesV4["0.0.0.0/1"] = "blackhole 0.0.0.0/1 metric " + linuxKillSwitchRouteMetric
		net.routesV4["128.0.0.0/1"] = "blackhole 128.0.0.0/1 metric " + linuxKillSwitchRouteMetric
		// Note: fakeLinuxNet stores single entry per prefix, so delete blackhole in fake add
		// isn't needed if we just test isOwnKillSwitchRouteOutput directly.
		if !isOwnKillSwitchRouteOutput("blackhole 0.0.0.0/1 metric 4242\n") {
			t.Fatal("expected own killswitch blackhole route to be recognized")
		}
		if isOwnKillSwitchRouteOutput("128.0.0.0/1 dev other-vpn\n") {
			t.Fatal("foreign VPN route must not be mistaken for own killswitch")
		}
	})
}

func TestLinuxTunSetup_BypassCIDRsAndPhysicalEgress(t *testing.T) {
	t.Run("install_dedup_preserve_foreign_update_and_close", func(t *testing.T) {
		fnet := newFakeLinuxNet()
		fnet.routesV4["192.168.1.0/24"] = "192.168.1.0/24 dev eth0 proto kernel scope link"

		ops := fnet.ops()
		ops.ifaceIndexByName = func(name string) int {
			switch name {
			case "eth0":
				return 3
			case "wlan0":
				return 7
			default:
				return 0
			}
		}

		cfg := DefaultTunConfig()
		cfg.BypassIPs = []netip.Addr{
			netip.MustParseAddr("203.0.113.10"),
			netip.MustParseAddr("2001:db8::10"),
		}
		cfg.BypassCIDRs = []netip.Prefix{
			netip.MustParsePrefix("10.20.30.5/24"),   // normalized to 10.20.30.0/24
			netip.MustParsePrefix("10.20.30.0/24"),   // duplicate
			netip.MustParsePrefix("203.0.113.10/32"), // overlaps BypassIPs
			netip.MustParsePrefix("192.168.1.0/24"),  // pre-existing foreign route
			netip.MustParsePrefix("127.0.0.0/8"),     // loopback -> skipped
			netip.MustParsePrefix("0.0.0.0/8"),       // unspecified -> skipped
			netip.MustParsePrefix("2001:db8:abcd::/48"),
			netip.MustParsePrefix("::1/128"), // loopback -> skipped
		}

		ctrl, err := setupLinuxTunNet("protom-tun", cfg, ops)
		if err != nil {
			t.Fatalf("setupLinuxTunNet: %v", err)
		}

		egress := ctrl.PhysicalEgress()
		if egress.IPv4Dev != "eth0" || egress.IPv4IfIndex != 3 || egress.IPv6Dev != "eth0" || egress.IPv6IfIndex != 3 {
			t.Fatalf("PhysicalEgress() = %+v, want eth0/3 for v4 and v6", egress)
		}

		// Verify CIDRs installed via eth0 gateway.
		if got, ok := fnet.routesV4["10.20.30.0/24"]; !ok || !strings.Contains(got, "192.168.1.1") {
			t.Fatalf("missing or wrong IPv4 BypassCIDR route: %q", got)
		}
		if got, ok := fnet.routesV6["2001:db8:abcd::/48"]; !ok || !strings.Contains(got, "fe80::1") {
			t.Fatalf("missing or wrong IPv6 BypassCIDR route: %q", got)
		}
		// Loopback/unspecified must NOT be installed.
		for _, bad := range []string{"127.0.0.0/8", "0.0.0.0/8"} {
			if _, ok := fnet.routesV4[bad]; ok {
				t.Fatalf("unexpected loopback/unspecified IPv4 route %s installed", bad)
			}
		}
		if _, ok := fnet.routesV6["::1/128"]; ok {
			t.Fatal("unexpected loopback IPv6 route ::1/128 installed")
		}
		// Foreign LAN route untouched.
		if fnet.routesV4["192.168.1.0/24"] != "192.168.1.0/24 dev eth0 proto kernel scope link" {
			t.Fatalf("foreign CIDR route clobbered: %q", fnet.routesV4["192.168.1.0/24"])
		}

		// UpdateBypassIPs on network switch (eth0 -> wlan0) must keep & move BypassCIDRs too!
		fnet.mu.Lock()
		fnet.defaultV4 = "default via 10.99.0.1 dev wlan0 proto dhcp metric 50\n"
		fnet.defaultV6 = "default via fe80::2 dev wlan0 proto ra metric 50\n"
		fnet.mu.Unlock()
		if err := ctrl.UpdateBypassIPs([]netip.Addr{netip.MustParseAddr("203.0.113.20")}); err != nil {
			t.Fatalf("UpdateBypassIPs: %v", err)
		}
		if got := ctrl.PhysicalEgress(); got.IPv4Dev != "wlan0" || got.IPv4IfIndex != 7 || got.IPv6Dev != "wlan0" || got.IPv6IfIndex != 7 {
			t.Fatalf("PhysicalEgress() after network change = %+v, want wlan0/7", got)
		}
		if got := fnet.routesV4["10.20.30.0/24"]; !strings.Contains(got, "10.99.0.1") || !strings.Contains(got, "wlan0") {
			t.Fatalf("IPv4 BypassCIDR not preserved/updated across UpdateBypassIPs: %q", got)
		}
		if got := fnet.routesV6["2001:db8:abcd::/48"]; !strings.Contains(got, "fe80::2") || !strings.Contains(got, "wlan0") {
			t.Fatalf("IPv6 BypassCIDR not preserved/updated across UpdateBypassIPs: %q", got)
		}

		if err := ctrl.Close(); err != nil {
			t.Fatalf("ctrl.Close: %v", err)
		}
		if _, ok := fnet.routesV4["10.20.30.0/24"]; ok {
			t.Fatal("owned IPv4 BypassCIDR route leaked after Close")
		}
		if _, ok := fnet.routesV6["2001:db8:abcd::/48"]; ok {
			t.Fatal("owned IPv6 BypassCIDR route leaked after Close")
		}
		// Foreign CIDR must remain untouched after Close.
		if fnet.routesV4["192.168.1.0/24"] != "192.168.1.0/24 dev eth0 proto kernel scope link" {
			t.Fatalf("foreign CIDR route deleted or altered on Close: %v", fnet.routesV4)
		}
	})

	t.Run("rollback_on_bypass_cidr_install_failure", func(t *testing.T) {
		fnet := newFakeLinuxNet()
		fnet.failOn = func(cmd string) error {
			if strings.Contains(cmd, "route add 2001:db8:abcd::/48") {
				return errors.New("RTNETLINK answers: Network is unreachable")
			}
			return nil
		}
		cfg := DefaultTunConfig()
		cfg.BypassCIDRs = []netip.Prefix{
			netip.MustParsePrefix("10.20.30.0/24"),
			netip.MustParsePrefix("2001:db8:abcd::/48"),
		}
		if _, err := setupLinuxTunNet("protom-tun", cfg, fnet.ops()); err == nil {
			t.Fatal("expected error when IPv6 BypassCIDR route install fails")
		}
		if len(fnet.routesV4) != 0 || len(fnet.routesV6) != 0 || fnet.linkUp {
			t.Fatalf("expected full rollback on BypassCIDR failure: v4=%v v6=%v up=%v", fnet.routesV4, fnet.routesV6, fnet.linkUp)
		}
	})
}

func TestLinuxPhysicalDirectDialer_SO_BINDTODEVICE(t *testing.T) {
	egress := PhysicalEgressInfo{
		IPv4Dev: "pm-no-such-v4",
		IPv6Dev: "pm-no-such-v6",
	}
	directTCP, directUDP := NewPhysicalDirectDialer(egress)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Non-loopback IPv4 TCP dial with network="tcp" must select IPv4Dev and fail
	// specifically in SO_BINDTODEVICE(pm-no-such-v4).
	if conn, err := directTCP(ctx, "tcp", "198.51.100.1:443"); err == nil {
		_ = conn.Close()
		t.Fatal("expected SO_BINDTODEVICE error for nonexistent IPv4Dev")
	} else if !strings.Contains(err.Error(), "pm-no-such-v4") {
		t.Fatalf("expected error referencing IPv4Dev pm-no-such-v4, got: %v", err)
	}

	// Non-loopback IPv6 TCP dial with network="tcp" must select IPv6Dev.
	if conn, err := directTCP(ctx, "tcp", "[2001:db8::1]:443"); err == nil {
		_ = conn.Close()
		t.Fatal("expected SO_BINDTODEVICE error for nonexistent IPv6Dev")
	} else if !strings.Contains(err.Error(), "pm-no-such-v6") {
		t.Fatalf("expected error referencing IPv6Dev pm-no-such-v6, got: %v", err)
	}

	// UDP4 must select IPv4Dev.
	if uc, err := directUDP(ctx, "udp4", ""); err == nil {
		_ = uc.Close()
		t.Fatal("expected SO_BINDTODEVICE error for udp4 on nonexistent IPv4Dev")
	} else if !strings.Contains(err.Error(), "pm-no-such-v4") {
		t.Fatalf("expected udp4 error referencing pm-no-such-v4, got: %v", err)
	}

	// UDP6 must select IPv6Dev.
	if uc, err := directUDP(ctx, "udp6", ""); err == nil {
		_ = uc.Close()
		t.Fatal("expected SO_BINDTODEVICE error for udp6 on nonexistent IPv6Dev")
	} else if !strings.Contains(err.Error(), "pm-no-such-v6") {
		t.Fatalf("expected udp6 error referencing pm-no-such-v6, got: %v", err)
	}
}

func TestLinuxDirectResolvConf_OwnershipCheckOnRestoreAndRecovery(t *testing.T) {
	t.Run("normal_connect_and_disconnect_restores_original", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		orig := "# Generated by NetworkManager\nnameserver 192.168.1.1\n"
		if err := os.WriteFile(confPath, []byte(orig), 0o644); err != nil {
			t.Fatalf("write orig: %v", err)
		}

		written := "# Generated by protoM\nnameserver 198.18.0.2\n"
		if err := applyDirectLinuxResolvConf(confPath, backupPath, written); err != nil {
			t.Fatalf("applyDirectLinuxResolvConf: %v", err)
		}
		b, err := readLinuxResolvBackup(backupPath)
		if err != nil {
			t.Fatalf("readLinuxResolvBackup: %v", err)
		}
		if b.WrittenContent != written {
			t.Fatalf("backup WrittenContent = %q, want %q", b.WrittenContent, written)
		}

		if err := restoreDirectLinuxResolvConf(confPath, backupPath); err != nil {
			t.Fatalf("restoreDirectLinuxResolvConf: %v", err)
		}
		got, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read restored resolv.conf: %v", err)
		}
		if string(got) != orig {
			t.Fatalf("restored = %q, want %q", string(got), orig)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup file not removed after normal restore: %v", err)
		}
	})

	t.Run("external_networkmanager_change_preserved_on_disconnect", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		orig := "# Generated by NetworkManager\nnameserver 192.168.1.1\n"
		if err := os.WriteFile(confPath, []byte(orig), 0o644); err != nil {
			t.Fatalf("write orig: %v", err)
		}

		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("applyDirectLinuxResolvConf: %v", err)
		}

		// Simulate NetworkManager updating /etc/resolv.conf on Wi-Fi switch during active TUN.
		nmNew := "# Generated by NetworkManager\nnameserver 10.50.0.1\n"
		if err := os.WriteFile(confPath, []byte(nmNew), 0o644); err != nil {
			t.Fatalf("simulate NM overwrite: %v", err)
		}

		if err := restoreDirectLinuxResolvConf(confPath, backupPath); err != nil {
			t.Fatalf("restoreDirectLinuxResolvConf: %v", err)
		}
		got, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read resolv.conf: %v", err)
		}
		if string(got) != nmNew {
			t.Fatalf("external NetworkManager resolv.conf was clobbered: got %q, want %q", string(got), nmNew)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale backup file was not removed: %v", err)
		}
	})

	t.Run("modified_content_mismatch_preserved_on_disconnect", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		orig := "# Original\nnameserver 1.1.1.1\n"
		if err := os.WriteFile(confPath, []byte(orig), 0o644); err != nil {
			t.Fatalf("write orig: %v", err)
		}

		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("applyDirectLinuxResolvConf: %v", err)
		}
		// External edit that happens to retain the header comment but changed nameserver.
		edited := "# Generated by protoM\nnameserver 9.9.9.9\n"
		if err := os.WriteFile(confPath, []byte(edited), 0o644); err != nil {
			t.Fatalf("write edited: %v", err)
		}

		if err := restoreDirectLinuxResolvConf(confPath, backupPath); err != nil {
			t.Fatalf("restoreDirectLinuxResolvConf: %v", err)
		}
		got, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read resolv.conf: %v", err)
		}
		if string(got) != edited {
			t.Fatalf("externally modified resolv.conf was clobbered: got %q, want %q", string(got), edited)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale backup file was not removed: %v", err)
		}
	})

	t.Run("external_symlink_replacement_preserved_on_disconnect", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		orig := "# Original regular file\nnameserver 192.168.1.1\n"
		if err := os.WriteFile(confPath, []byte(orig), 0o644); err != nil {
			t.Fatalf("write orig: %v", err)
		}

		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("applyDirectLinuxResolvConf: %v", err)
		}

		// Simulate systemd-resolved or NM replacing /etc/resolv.conf with a symlink.
		newTarget := filepath.Join(dir, "stub-resolv.conf")
		if err := os.WriteFile(newTarget, []byte("nameserver 127.0.0.53\n"), 0o644); err != nil {
			t.Fatalf("write new target: %v", err)
		}
		if err := atomicReplaceSymlink(confPath, newTarget); err != nil {
			t.Fatalf("atomicReplaceSymlink: %v", err)
		}

		if err := restoreDirectLinuxResolvConf(confPath, backupPath); err != nil {
			t.Fatalf("restoreDirectLinuxResolvConf: %v", err)
		}
		fi, err := os.Lstat(confPath)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("external symlink was overwritten: lstat=%v err=%v", fi, err)
		}
		gotTarget, err := os.Readlink(confPath)
		if err != nil || gotTarget != newTarget {
			t.Fatalf("symlink target = %q (err=%v), want %q", gotTarget, err, newTarget)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale backup file was not removed: %v", err)
		}
	})

	t.Run("crash_recovery_restores_original_when_protom_file_present", func(t *testing.T) {
		dir := t.TempDir()
		confPath := filepath.Join(dir, "resolv.conf")
		backupPath := filepath.Join(dir, "protom-resolv.backup")
		orig := "# Original ISP DNS\nnameserver 1.1.1.1\n"
		if err := os.WriteFile(confPath, []byte(orig), 0o644); err != nil {
			t.Fatalf("write orig: %v", err)
		}

		if err := applyDirectLinuxResolvConf(confPath, backupPath, "# Generated by protoM\nnameserver 198.18.0.2\n"); err != nil {
			t.Fatalf("applyDirectLinuxResolvConf: %v", err)
		}
		if err := RecoverLinuxResolvConfAt(confPath, backupPath); err != nil {
			t.Fatalf("RecoverLinuxResolvConfAt: %v", err)
		}
		got, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatalf("read recovered resolv.conf: %v", err)
		}
		if string(got) != orig {
			t.Fatalf("recovered = %q, want %q", string(got), orig)
		}
		if _, err := os.Stat(backupPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup file not removed after recovery: %v", err)
		}
	})
}

func TestActiveDirectDNSCannotBeRecoveredOrOverwritten(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "resolv.conf")
	backup := filepath.Join(dir, "backup")
	const original = "nameserver 192.0.2.2\n"
	if err := os.WriteFile(conf, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	ops := linuxTunOps{resolvConfPath: conf, resolvBackupPath: backup, lookPath: func(string) (string, error) { return "", os.ErrNotExist }}
	restore, err := configureLinuxDNS("test", []string{"198.18.0.2"}, ops)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if err := recoverDirectLinuxResolvConf(conf, backup); err != nil {
		t.Fatal(err)
	}
	if _, err := configureLinuxDNS("second", []string{"192.0.2.8"}, ops); !errors.Is(err, ErrTunConflict) {
		t.Fatalf("second writer: %v", err)
	}
	if got, err := os.ReadFile(conf); err != nil || !strings.Contains(string(got), "198.18.0.2") {
		t.Fatalf("active DNS lost: %q, %v", got, err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(conf); err != nil || string(got) != original {
		t.Fatalf("restore: %q, %v", got, err)
	}
}

func TestLinuxTunBypassJournalCrashRecoveryAndLiveLock(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "protom-tun-bypass.json")
	confPath := filepath.Join(dir, "resolv.conf")
	backupPath := filepath.Join(dir, "resolv.backup")
	if err := os.WriteFile(confPath, []byte("nameserver 1.1.1.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var deleted []string
	ops := linuxTunOps{
		runOutput: func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch {
			case cmd == "ip -4 route show default":
				return "default via 192.0.2.1 dev eth0\n", nil
			case cmd == "ip -6 route show default":
				return "", nil
			case strings.Contains(cmd, "route show exact"):
				return "", nil
			case strings.Contains(cmd, "route del"):
				deleted = append(deleted, cmd)
				return "", nil
			default:
				return "", nil
			}
		},
		lookPath:          func(string) (string, error) { return "", os.ErrNotExist },
		resolvConfPath:    confPath,
		resolvBackupPath:  backupPath,
		bypassJournalPath: journalPath,
	}

	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("198.51.100.10")}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.1/32")}
	ctrl, err := setupLinuxTunNet("protom0", cfg, ops)
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}

	// While ctrl is live, Recover must NOT delete its bypass routes.
	if err := recoverLinuxTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover while live: %v", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("recover deleted routes of a live TUN: %v", deleted)
	}

	// Simulate abrupt helper crash: release flock without calling ctrl.Close().
	ctrl.mu.Lock()
	_ = ctrl.bypassLock.Close()
	ctrl.bypassLock = nil
	ctrl.mu.Unlock()

	if err := recoverLinuxTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover after crash: %v", err)
	}
	joined := strings.Join(deleted, "\n")
	if !strings.Contains(joined, "203.0.113.1/32") || !strings.Contains(joined, "198.51.100.10/32") {
		t.Fatalf("expected orphaned bypass routes deleted after crash, got:\n%s", joined)
	}
	if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale bypass journal removed after recovery, err=%v", err)
	}
	_ = ctrl.Close()
}

func TestLinuxTunSetup_SyncsBypassJournalBeforeDNS(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "protom-tun-bypass.json")
	confPath := filepath.Join(dir, "resolv.conf")
	backupPath := filepath.Join(dir, "resolv.backup")
	if err := os.WriteFile(confPath, []byte("nameserver 1.1.1.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var journalContentAtDNS string
	var dnsSawJournal bool
	ops := linuxTunOps{
		runOutput: func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			if name == "/usr/bin/resolvectl" && len(args) >= 1 && args[0] == "status" {
				// Inspect bypass journal BEFORE configureLinuxDNS finishes!
				raw, rerr := os.ReadFile(journalPath)
				if rerr == nil {
					dnsSawJournal = true
					journalContentAtDNS = string(raw)
				}
				return "Global\n", nil
			}
			switch {
			case cmd == "ip -4 route show default":
				return "default via 192.0.2.1 dev eth0\n", nil
			case cmd == "ip -6 route show default":
				return "default via fe80::1 dev eth0\n", nil
			case strings.Contains(cmd, "route show exact"):
				return "", nil
			default:
				return "", nil
			}
		},
		lookPath: func(file string) (string, error) {
			if file == "resolvectl" {
				return "/usr/bin/resolvectl", nil
			}
			return "", os.ErrNotExist
		},
		resolvConfPath:    confPath,
		resolvBackupPath:  backupPath,
		bypassJournalPath: journalPath,
	}

	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{
		netip.MustParseAddr("198.51.100.10"),
		netip.MustParseAddr("2001:db8::10"),
	}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}

	ctrl, err := setupLinuxTunNet("protom0", cfg, ops)
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}
	defer ctrl.Close()

	if !dnsSawJournal {
		t.Fatal("bypass journal was NOT written before configureLinuxDNS started")
	}
	for _, want := range []string{"198.51.100.10/32", "203.0.113.0/24", "2001:db8::10/128"} {
		if !strings.Contains(journalContentAtDNS, want) {
			t.Fatalf("bypass journal at DNS time missing %q:\n%s", want, journalContentAtDNS)
		}
	}
}

func TestLinuxTunBypassJournalPreservesFailedDeletesAcrossCloseUpdateAndReconnect(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "protom-tun-bypass.json")
	confPath := filepath.Join(dir, "resolv.conf")
	backupPath := filepath.Join(dir, "resolv.backup")
	if err := os.WriteFile(confPath, []byte("nameserver 1.1.1.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	routes := make(map[string]bool)
	var failDel map[string]bool
	ops := linuxTunOps{
		runOutput: func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			switch {
			case cmd == "ip -4 route show default":
				return "default via 192.0.2.1 dev eth0\n", nil
			case cmd == "ip -6 route show default":
				return "", nil
			case name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact":
				if routes[args[4]] {
					return args[4] + " via 192.0.2.1 dev eth0\n", nil
				}
				return "", nil
			case name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "add":
				routes[args[3]] = true
				return "", nil
			case name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "del":
				if failDel[args[3]] {
					return "", errors.New("simulated transient delete failure")
				}
				if !routes[args[3]] {
					return "", errors.New("RTNETLINK answers: No such process")
				}
				delete(routes, args[3])
				return "", nil
			default:
				return "", nil
			}
		},
		lookPath:          func(string) (string, error) { return "", os.ErrNotExist },
		resolvConfPath:    confPath,
		resolvBackupPath:  backupPath,
		bypassJournalPath: journalPath,
	}

	// 1. Setup TUN with server bypass + stale exclusion 203.0.113.1/32.
	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("198.51.100.10"), netip.MustParseAddr("198.51.100.20")}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.1/32")}
	ctrl, err := setupLinuxTunNet("protom0", cfg, ops)
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}

	// 2. UpdateBypassIPs fails to delete stale 198.51.100.20/32 -> must keep it in ownedBypass & journal.
	failDel = map[string]bool{"198.51.100.20/32": true}
	if err := ctrl.UpdateBypassIPs([]netip.Addr{netip.MustParseAddr("198.51.100.10")}); err == nil {
		t.Fatal("expected UpdateBypassIPs error when stale route deletion fails")
	}
	rawAfterUpdate, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal after failed UpdateBypassIPs: %v", err)
	}
	if !strings.Contains(string(rawAfterUpdate), "198.51.100.20/32") {
		t.Fatalf("journal lost failed stale bypass route 198.51.100.20/32:\n%s", rawAfterUpdate)
	}

	// 3. Close fails to delete exclusion 203.0.113.1/32 while 198.51.100.10/32 & .20/32 succeed.
	failDel = map[string]bool{"203.0.113.1/32": true}
	if err := ctrl.Close(); err == nil {
		t.Fatal("expected Close error when 203.0.113.1/32 deletion fails")
	}
	rawAfterClose, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("expected journal to remain after partial Close failure: %v", err)
	}
	if strings.Contains(string(rawAfterClose), "198.51.100.10/32") || strings.Contains(string(rawAfterClose), "198.51.100.20/32") {
		t.Fatalf("successfully deleted routes should be removed from journal:\n%s", rawAfterClose)
	}
	if !strings.Contains(string(rawAfterClose), "203.0.113.1/32") {
		t.Fatalf("failed route 203.0.113.1/32 must remain in journal:\n%s", rawAfterClose)
	}

	// 4. Starting a new TUN while previous exclusion still fails recovery MUST fail
	//    and MUST NOT erase the journal.
	cfgNoExcl := DefaultTunConfig()
	cfgNoExcl.BypassIPs = []netip.Addr{netip.MustParseAddr("198.51.100.10")}
	if _, err := setupLinuxTunNet("protom0", cfgNoExcl, ops); err == nil {
		t.Fatal("expected setupLinuxTunNet to fail when previous session bypass recovery fails")
	}
	if _, err := os.Stat(journalPath); err != nil {
		t.Fatalf("journal must remain intact after failed pre-start recovery: %v", err)
	}

	// 5. Once deletion succeeds, reconnect removes stale 203.0.113.1/32 and starts cleanly.
	failDel = nil
	ctrl2, err := setupLinuxTunNet("protom0", cfgNoExcl, ops)
	if err != nil {
		t.Fatalf("reconnect setupLinuxTunNet: %v", err)
	}
	if routes["203.0.113.1/32"] {
		t.Fatal("stale exclusion 203.0.113.1/32 survived reconnect!")
	}
	if err := ctrl2.Close(); err != nil {
		t.Fatalf("ctrl2.Close: %v", err)
	}
	if len(routes) != 0 {
		t.Fatalf("routes leaked after final Close: %v", routes)
	}
	if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal deleted after clean Close, err=%v", err)
	}
}

func TestLinuxTunSetup_FailsWhenBypassJournalUnavailableOrUnwritable(t *testing.T) {
	// 1. Lock path is a directory (exact ksnojournal.sh scenario) -> MUST fail immediately.
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "protom-tun-bypass.json")
	if err := os.Mkdir(journalPath+".lock", 0o700); err != nil {
		t.Fatalf("mkdir lock dir: %v", err)
	}
	net := newFakeLinuxNet()
	ops := net.ops()
	ops.bypassJournalPath = journalPath

	cfg := DefaultTunConfig()
	cfg.DNSServers = nil
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.2")}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.1/32")}
	if _, err := setupLinuxTunNet("protom0", cfg, ops); err == nil {
		t.Fatal("expected setupLinuxTunNet to fail when bypass journal lock cannot be opened")
	}
	if len(net.routesV4) != 0 {
		t.Fatalf("routes were installed despite unavailable bypass journal: %v", net.routesV4)
	}

	// 2. Journal path itself is a directory (replace/write fails) -> MUST roll back routes!
	dir2 := t.TempDir()
	journalPath2 := filepath.Join(dir2, "protom-tun-bypass.json")
	if err := os.Mkdir(journalPath2, 0o700); err != nil {
		t.Fatalf("mkdir journal dir: %v", err)
	}
	net2 := newFakeLinuxNet()
	ops2 := net2.ops()
	ops2.bypassJournalPath = journalPath2
	if _, err := setupLinuxTunNet("protom0", cfg, ops2); err == nil {
		t.Fatal("expected setupLinuxTunNet to fail when bypass journal cannot be written/replaced")
	}
	if len(net2.routesV4) != 0 {
		t.Fatalf("routes leaked after failed bypass journal write: %v", net2.routesV4)
	}
}

func TestLinuxTunSetup_PolicyRoutingScopedRulesAndLiveRecoveryGuard(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "bypass.json")

	var mu sync.Mutex
	rules := make(map[string]bool)
	tableRoutes := make(map[string]bool)
	tunAlive := false

	net := newFakeLinuxNet()
	ops := net.ops()
	ops.bypassJournalPath = journalPath
	ops.enablePolicyRouting = true
	ops.checkTunUp = func(name string) bool { return tunAlive && name == "protom0" }
	baseRun := ops.runOutput
	ops.runOutput = func(name string, args ...string) (string, error) {
		mu.Lock()
		if name == "ip" && len(args) >= 4 && args[1] == "rule" {
			key := args[0] + " " + strings.Join(args[3:], " ")
			if args[2] == "add" {
				rules[key] = true
				mu.Unlock()
				return "", nil
			}
			if args[2] == "del" {
				delete(rules, key)
				mu.Unlock()
				return "", nil
			}
		}
		if name == "ip" && len(args) >= 5 && args[1] == "route" && slices.Contains(args, "table") {
			key := args[0] + " " + strings.Join(args[3:], " ")
			if args[2] == "replace" {
				tableRoutes[key] = true
			} else if args[2] == "del" {
				delete(tableRoutes, key)
			} else if args[2] == "flush" {
				for k := range tableRoutes {
					if strings.HasPrefix(k, args[0]+" ") {
						delete(tableRoutes, k)
					}
				}
			}
			mu.Unlock()
			return "", nil
		}
		mu.Unlock()
		return baseRun(name, args...)
	}

	cfg := DefaultTunConfig()
	cfg.DNSServers = nil
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("203.0.113.2")}
	cfg.BypassEndpoints = []BypassEndpoint{
		{IP: netip.MustParseAddr("203.0.113.2"), PortLow: 18443, PortHigh: 18443},
	}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.1/32")}

	ctrl, err := setupLinuxTunNet("protom0", cfg, ops)
	if err != nil {
		t.Fatalf("setupLinuxTunNet policy routing: %v", err)
	}
	tunAlive = true

	mu.Lock()
	for _, want := range []string{
		"-4 pref 10110 to 203.0.113.2/32 ipproto tcp dport 18443 lookup main",
		"-4 pref 10110 to 203.0.113.2/32 ipproto udp dport 18443 lookup main",
		"-4 pref 10115 to 203.0.113.1/32 lookup main",
		"-4 pref 10120 from all lookup 51820",
		"-6 pref 10120 from all lookup 51820",
	} {
		if !rules[want] {
			mu.Unlock()
			t.Fatalf("missing expected policy rule %q; rules=%v", want, rules)
		}
	}
	if rules["-4 pref 10110 to 203.0.113.2/32 lookup main"] {
		mu.Unlock()
		t.Fatal("policy routing installed unscoped whole-IP bypass despite BypassEndpoints")
	}
	mu.Unlock()

	// Simulate helper crash (lock released) while TUN interface is STILL UP:
	// recovery MUST NOT tear down the live TUN's policy rules!
	ctrl.mu.Lock()
	if ctrl.bypassLock != nil {
		_ = ctrl.bypassLock.Close()
		ctrl.bypassLock = nil
	}
	ctrl.mu.Unlock()

	if err := recoverLinuxTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover while TUN live: %v", err)
	}
	mu.Lock()
	if len(rules) == 0 {
		mu.Unlock()
		t.Fatal("recovery tore down policy rules of a live TUN interface!")
	}
	mu.Unlock()

	// Once TUN interface is gone, recovery cleans up all orphaned rules and table routes.
	tunAlive = false
	if err := recoverLinuxTunBypassRoutes(journalPath, ops); err != nil {
		t.Fatalf("recover after TUN gone: %v", err)
	}
	mu.Lock()
	if len(rules) != 0 || len(tableRoutes) != 0 {
		mu.Unlock()
		t.Fatalf("orphaned policy rules/table leaked after recovery: rules=%v table=%v", rules, tableRoutes)
	}
	mu.Unlock()
}

func TestParseProcNetRouteDefaultRoutesFingerprint(t *testing.T) {
	v4GW1 := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"cli0\t00000000\t020200C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
		"protom-tun\t00000000\t00000000\t0001\t0\t0\t0\t00000080\t0\t0\t0\n"
	v4GW2 := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"cli0\t00000000\t030200C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
	fp1 := parseProcNetRouteV4(v4GW1, "protom-tun")
	fp2 := parseProcNetRouteV4(v4GW2, "protom-tun")
	if len(fp1) != 1 || len(fp2) != 1 || fp1[0] == fp2[0] {
		t.Fatalf("gateway switch not detected: fp1=%v fp2=%v", fp1, fp2)
	}

	v6GW1 := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 20010db8000100000000000000000002 00000400 00000001 00000000 00000003 cli0\n"
	v6GW2 := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 20010db8000100000000000000000003 00000400 00000001 00000000 00000003 cli0\n"
	fp6a := parseProcNetRouteV6(v6GW1, "protom-tun")
	fp6b := parseProcNetRouteV6(v6GW2, "protom-tun")
	if len(fp6a) != 1 || len(fp6b) != 1 || fp6a[0] == fp6b[0] {
		t.Fatalf("IPv6 gateway switch not detected: fp6a=%v fp6b=%v", fp6a, fp6b)
	}
}

func TestLinuxPolicyRoutingIPv6RulesInstalledWithoutDefaultRoute(t *testing.T) {
	net := newFakeLinuxNet()
	net.defaultV6 = "" // Directly connected IPv6 /64 segment with no IPv6 default route.
	var (
		mu    sync.Mutex
		rules = make(map[string]bool)
	)
	ops := net.ops()
	ops.enablePolicyRouting = true
	baseRun := ops.runOutput
	ops.runOutput = func(name string, args ...string) (string, error) {
		if name == "ip" && len(args) >= 4 && args[1] == "rule" {
			key := args[0] + " " + strings.Join(args[3:], " ")
			mu.Lock()
			if args[2] == "add" {
				rules[key] = true
			} else if args[2] == "del" {
				delete(rules, key)
			}
			mu.Unlock()
			return "", nil
		}
		if name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "replace" {
			return "", nil
		}
		return baseRun(name, args...)
	}

	cfg := DefaultTunConfig()
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("2001:db8:1::2")}
	cfg.BypassEndpoints = []BypassEndpoint{{IP: netip.MustParseAddr("2001:db8:1::2"), PortLow: 18443, PortHigh: 18443, Proto: "tcp"}}
	cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("2001:db8:1::10/128")}

	ctrl, err := setupLinuxTunNet("protom-tun", cfg, ops)
	if err != nil {
		t.Fatalf("setupLinuxTunNet: %v", err)
	}
	defer ctrl.Close()

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{
		"-6 pref 10110 to 2001:db8:1::2/128 ipproto tcp dport 18443 lookup main",
		"-6 pref 10115 to 2001:db8:1::10/128 lookup main",
		"-6 pref 10120 from all lookup 51820",
	} {
		if !rules[want] {
			t.Fatalf("missing IPv6 policy rule %q when policyTableV6 active without default v6 route; rules=%v", want, rules)
		}
	}
}
