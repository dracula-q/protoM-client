package platform

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTunConfig_Validate(t *testing.T) {
	cfg := DefaultTunConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultTunConfig().Validate(): %v", err)
	}

	badCases := []struct {
		name string
		mut  func(*TunConfig)
	}{
		{"too long name", func(c *TunConfig) { c.Name = "this-name-is-way-too-long" }},
		{"bad char in name", func(c *TunConfig) { c.Name = "tun;rm" }},
		{"mtu too low", func(c *TunConfig) { c.MTU = 100 }},
		{"bad ipv4 cidr", func(c *TunConfig) { c.IPv4CIDR = "not-a-cidr" }},
		{"ipv6 in ipv4 field", func(c *TunConfig) { c.IPv4CIDR = "fd00::1/64" }},
		{"bad dns", func(c *TunConfig) { c.DNSServers = []string{"not-an-ip"} }},
		{"invalid bypass ip", func(c *TunConfig) { c.BypassIPs = []netip.Addr{{}} }},
		{"invalid bypass cidr", func(c *TunConfig) { c.BypassCIDRs = []netip.Prefix{{}} }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultTunConfig()
			tc.mut(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	// Valid BypassCIDRs should pass validation.
	validCfg := DefaultTunConfig()
	validCfg.BypassCIDRs = []netip.Prefix{
		netip.MustParsePrefix("10.20.0.0/16"),
		netip.MustParsePrefix("2001:db8:cafe::/48"),
	}
	if err := validCfg.Validate(); err != nil {
		t.Fatalf("valid BypassCIDRs rejected: %v", err)
	}
}

func TestNormalizeBypassPrefix(t *testing.T) {
	good := []struct {
		in   string
		want string
	}{
		{"10.20.30.40/24", "10.20.30.0/24"},
		{"203.0.113.7/32", "203.0.113.7/32"},
		{"2001:db8:1::42/48", "2001:db8:1::/48"},
		{"::ffff:198.51.100.5/120", "198.51.100.0/24"},
	}
	for _, tc := range good {
		got, ok := normalizeBypassPrefix(netip.MustParsePrefix(tc.in))
		if !ok || got.String() != tc.want {
			t.Fatalf("normalizeBypassPrefix(%q) = (%v, %v), want (%s, true)", tc.in, got, ok, tc.want)
		}
	}

	skip := []string{
		"0.0.0.0/0",
		"0.0.0.0/1",
		"128.0.0.0/1",
		"0.0.0.0/8",
		"127.0.0.0/8",
		"127.0.0.1/32",
		"::/0",
		"::/1",
		"8000::/1",
		"::1/128",
	}
	for _, s := range skip {
		if got, ok := normalizeBypassPrefix(netip.MustParsePrefix(s)); ok {
			t.Fatalf("normalizeBypassPrefix(%q) = %v, want skipped", s, got)
		}
	}
	if _, ok := normalizeBypassPrefix(netip.Prefix{}); ok {
		t.Fatal("expected invalid prefix to be skipped")
	}
}

func TestPhysicalDirectDialer_SelectionHelpers(t *testing.T) {
	egress := PhysicalEgressInfo{
		IPv4Dev:     "wlan0",
		IPv6Dev:     "eth0",
		IPv4IfIndex: 7,
		IPv6IfIndex: 12,
	}

	cases := []struct {
		network string
		addr    string
		wantDev string
		wantIdx int
		wantV6  bool
	}{
		{"tcp4", "1.1.1.1:443", "wlan0", 7, false},
		{"tcp6", "[2606:4700:4700::1111]:443", "eth0", 12, true},
		{"tcp", "198.51.100.5:443", "wlan0", 7, false},
		{"tcp", "[2001:db8::5]:443", "eth0", 12, true},
		{"udp4", "", "wlan0", 7, false},
		{"udp6", "", "eth0", 12, true},
		{"udp", "198.51.100.5:53", "wlan0", 7, false},
		{"udp", "[2001:db8::5]:53", "eth0", 12, true},
		// Loopback targets must never be forced out a physical NIC.
		{"tcp", "127.0.0.1:8080", "", 0, false},
		{"tcp4", "127.0.0.1:8080", "", 0, false},
		{"tcp6", "[::1]:8080", "", 0, false},
		{"udp", "127.0.0.1:5353", "", 0, false},
	}
	for _, tc := range cases {
		gotDev := selectPhysicalDev(egress, tc.network, tc.addr)
		if gotDev != tc.wantDev {
			t.Errorf("selectPhysicalDev(%q, %q) = %q, want %q", tc.network, tc.addr, gotDev, tc.wantDev)
		}
		gotIdx, gotV6 := selectPhysicalIfIndex(egress, tc.network, tc.addr)
		if gotIdx != tc.wantIdx || gotV6 != tc.wantV6 {
			t.Errorf("selectPhysicalIfIndex(%q, %q) = (%d, %v), want (%d, %v)", tc.network, tc.addr, gotIdx, gotV6, tc.wantIdx, tc.wantV6)
		}
	}

	// Real loopback round-trip via NewPhysicalDirectDialer must succeed even when
	// egress names a non-existent physical NIC.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()
	go func() {
		c, aerr := ln.Accept()
		if aerr == nil {
			_ = c.Close()
		}
	}()

	directTCP, directUDP := NewPhysicalDirectDialer(PhysicalEgressInfo{
		IPv4Dev:     "nonexistent-nic0",
		IPv4IfIndex: 99999,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := directTCP(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("directTCP loopback dial failed: %v", err)
	}
	_ = conn.Close()

	// Loopback UDP listen must also bypass non-existent physical NIC binding.
	loopUC, err := directUDP(ctx, "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("directUDP loopback listen failed: %v", err)
	}
	_ = loopUC.Close()

	// Empty egress directUDP opens a normal UDP socket cleanly.
	_, emptyUDP := NewPhysicalDirectDialer(PhysicalEgressInfo{})
	uc, err := emptyUDP(ctx, "udp4", "")
	if err != nil {
		t.Fatalf("directUDP empty egress failed: %v", err)
	}
	_ = uc.Close()
}

func TestPreflightTun_NameAndSubnetCollisions(t *testing.T) {
	baseCfg := DefaultTunConfig()
	baseCfg.Name = "protom-tun"
	baseCfg.IPv4CIDR = "198.18.0.1/30"

	// 1. Clean host -> passes.
	probeClean := tunPreflightProbe{
		goos:        "linux",
		sysfsExists: func(string) bool { return false },
		listInterface: func() ([]netInterfaceInfo, error) {
			return []netInterfaceInfo{
				{Name: "lo", Up: true, Running: true, Loopback: true, Prefixes: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}},
				{Name: "eth0", Up: true, Running: true, Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.50/24")}},
				{Name: "docker0", Up: true, Running: true, Prefixes: []netip.Prefix{netip.MustParsePrefix("172.17.0.1/16")}},
			}, nil
		},
	}
	if err := preflightTunWith(baseCfg, probeClean); err != nil {
		t.Fatalf("clean preflight failed: %v", err)
	}

	// 2. Linux sysfs existing interface -> ErrTunConflict.
	probeSysfs := probeClean
	probeSysfs.sysfsExists = func(name string) bool { return name == "protom-tun" }
	if err := preflightTunWith(baseCfg, probeSysfs); !errors.Is(err, ErrTunConflict) {
		t.Fatalf("linux sysfs conflict err = %v, want ErrTunConflict", err)
	}

	// 3. Docker/LAN subnet overlap -> ErrTunConflict.
	dockerCfg := baseCfg
	dockerCfg.IPv4CIDR = "172.17.5.1/24"
	if err := preflightTunWith(dockerCfg, probeClean); !errors.Is(err, ErrTunConflict) {
		t.Fatalf("docker subnet collision err = %v, want ErrTunConflict", err)
	}

	// 4. Windows: down leftover adapter after crash is allowed, UP+RUNNING adapter is rejected.
	winDownProbe := tunPreflightProbe{
		goos:        "windows",
		sysfsExists: func(string) bool { return false },
		listInterface: func() ([]netInterfaceInfo, error) {
			return []netInterfaceInfo{
				{Name: "protom-tun", Up: false, Running: false},
			}, nil
		},
	}
	if err := preflightTunWith(baseCfg, winDownProbe); err != nil {
		t.Fatalf("windows down leftover adapter should be allowed, got: %v", err)
	}

	winUpProbe := tunPreflightProbe{
		goos:        "windows",
		sysfsExists: func(string) bool { return false },
		listInterface: func() ([]netInterfaceInfo, error) {
			return []netInterfaceInfo{
				{Name: "protom-tun 2", Up: true, Running: true},
			}, nil
		},
	}
	if err := preflightTunWith(baseCfg, winUpProbe); !errors.Is(err, ErrTunConflict) {
		t.Fatalf("windows live adapter conflict err = %v, want ErrTunConflict", err)
	}
}

func TestResolveWintunDLLPath(t *testing.T) {
	dir := t.TempDir()
	dllPath := filepath.Join(dir, "wintun.dll")
	if err := os.WriteFile(dllPath, []byte("MZ"), 0o600); err != nil {
		t.Fatalf("write fake wintun.dll: %v", err)
	}

	// 1. Explicit directory containing wintun.dll.
	got, err := resolveWintunDLLPathWith(dir, nil)
	if err != nil {
		t.Fatalf("resolveWintunDLLPathWith(dir): %v", err)
	}
	if got != dllPath {
		t.Fatalf("got %q, want %q", got, dllPath)
	}

	// 2. Explicit full path to wintun.dll.
	got, err = resolveWintunDLLPathWith(dllPath, nil)
	if err != nil {
		t.Fatalf("resolveWintunDLLPathWith(dllPath): %v", err)
	}
	if got != dllPath {
		t.Fatalf("got %q, want %q", got, dllPath)
	}

	// 3. Empty explicit falls back to directory of os.Executable().
	fakeExe := filepath.Join(dir, "protom-desktop.exe")
	got, err = resolveWintunDLLPathWith("", func() (string, error) { return fakeExe, nil })
	if err != nil {
		t.Fatalf("resolveWintunDLLPathWith(empty): %v", err)
	}
	if got != dllPath {
		t.Fatalf("got %q, want %q", got, dllPath)
	}

	// 4. Missing file next to exe returns ErrWintunMissing (never searches PATH).
	emptyDir := t.TempDir()
	_, err = resolveWintunDLLPathWith("", func() (string, error) {
		return filepath.Join(emptyDir, "protom-desktop.exe"), nil
	})
	if !errors.Is(err, ErrWintunMissing) {
		t.Fatalf("missing exe-dir wintun err = %v, want ErrWintunMissing", err)
	}

	// 5. Missing explicit directory returns ErrWintunMissing.
	_, err = resolveWintunDLLPathWith(emptyDir, nil)
	if !errors.Is(err, ErrWintunMissing) {
		t.Fatalf("missing explicit dir err = %v, want ErrWintunMissing", err)
	}

	// 6. Explicit non-DLL regular file returns ErrWintunInvalid.
	otherFile := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(otherFile, []byte("hi"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}
	_, err = resolveWintunDLLPathWith(otherFile, nil)
	if !errors.Is(err, ErrWintunInvalid) {
		t.Fatalf("non-dll file err = %v, want ErrWintunInvalid", err)
	}
}
