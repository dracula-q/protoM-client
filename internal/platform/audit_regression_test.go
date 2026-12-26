//go:build linux && !android

package platform

import (
	"net/netip"
	"strings"
	"testing"
)

func TestParseLinuxDefaultRouteSkipsLinkdown(t *testing.T) {
	out := strings.Join([]string{
		"default via 192.168.1.1 dev eth0 proto dhcp metric 100 linkdown",
		"default via 10.20.0.1 dev wlan0 proto dhcp metric 600",
	}, "\n")
	r, err := parseLinuxDefaultRoute(out)
	if err != nil {
		t.Fatalf("parseLinuxDefaultRoute: %v", err)
	}
	if r.Dev != "wlan0" || r.Gateway != "10.20.0.1" {
		t.Fatalf("got %+v, want wlan0/10.20.0.1 (skipping linkdown eth0)", r)
	}

	// If every default route is linkdown, still fall back to the first one.
	onlyDown := "default via 192.168.1.1 dev eth0 proto dhcp metric 100 linkdown\n"
	r2, err := parseLinuxDefaultRoute(onlyDown)
	if err != nil || r2.Dev != "eth0" {
		t.Fatalf("fallback linkdown got %+v err=%v, want eth0", r2, err)
	}
}

func TestProjectEndpointsForIPsPreservesPortProtoScoping(t *testing.T) {
	orig := []BypassEndpoint{
		{IP: netip.MustParseAddr("203.0.113.10"), PortLow: 443, PortHigh: 443, Proto: "tcp"},
		{IP: netip.MustParseAddr("203.0.113.10"), PortLow: 443, PortHigh: 443, Proto: "udp"},
	}
	// Same IP: exact endpoints retained.
	same := projectEndpointsForIPs(orig, []netip.Addr{netip.MustParseAddr("203.0.113.10")})
	if len(same) != 2 || same[0].PortLow != 443 || same[1].Proto != "udp" {
		t.Fatalf("unexpected same-IP projection: %+v", same)
	}
	// Rotated to new IP: port/proto scoping carried over instead of widening to IP-wide.
	rot := projectEndpointsForIPs(orig, []netip.Addr{netip.MustParseAddr("198.51.100.7")})
	if len(rot) != 2 || rot[0].IP.String() != "198.51.100.7" || rot[0].PortLow != 443 || rot[0].Proto != "tcp" || rot[1].Proto != "udp" {
		t.Fatalf("unexpected rotated-IP projection: %+v", rot)
	}
}

func TestEscapeDesktopExecArgQuotesCR(t *testing.T) {
	got := escapeDesktopExecArg("foo\rbar")
	if got != `"foo\rbar"` {
		t.Fatalf("escapeDesktopExecArg(%q) = %q, want %q", "foo\rbar", got, `"foo\rbar"`)
	}
}

func TestKDEWriteUsesEmptyDBusStringAndDoubleDash(t *testing.T) {
	var dbusArg string
	var sawDashDash bool
	drv := &linuxProxyDriver{
		lookPath: func(name string) (string, error) {
			switch name {
			case "kwriteconfig6", "dbus-send":
				return "/usr/bin/" + name, nil
			default:
				return "", ErrUnsupported
			}
		},
		run: func(name string, args ...string) ([]byte, error) {
			if strings.HasSuffix(name, "kwriteconfig6") {
				if len(args) >= 8 && args[6] == "--" {
					sawDashDash = true
				}
			}
			if strings.HasSuffix(name, "dbus-send") && len(args) > 0 {
				dbusArg = args[len(args)-1]
			}
			return nil, nil
		},
		getenv: func(string) string { return "" },
	}
	tools := linuxProxyTools{
		kwrite:     "/usr/bin/kwriteconfig6",
		kioslaverc: "/tmp/kioslaverc",
		dbusSend:   "/usr/bin/dbus-send",
	}
	if err := drv.writeKDE(tools, ProxyState{Mode: ProxyModeManual, Enabled: true, Bypass: []string{"--weird-entry"}}); err != nil {
		t.Fatalf("writeKDE: %v", err)
	}
	if !sawDashDash {
		t.Fatal("expected kwriteconfig to pass '--' before value")
	}
	if dbusArg != "string:" {
		t.Fatalf("expected dbus-send arg 'string:', got %q", dbusArg)
	}
}
