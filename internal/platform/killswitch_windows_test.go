//go:build windows

package platform

import (
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
)

func TestWindowsKillSwitch_EngageUpdateDisengage(t *testing.T) {
	var (
		mu       sync.Mutex
		commands []string
	)
	backend := &windowsKillSwitchBackend{
		ops: windowsKillSwitchOps{
			runOutput: func(name string, args ...string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				cmd := name + " " + strings.Join(args, " ")
				commands = append(commands, cmd)
				if name == "route" && len(args) >= 1 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && len(args) >= 3 && args[2] == "show" {
					return "No       Manual    256  ::/0                        12  fe80::1\n", nil
				}
				return "", nil
			},
		},
	}

	ks := newKillSwitchWithBackend(t.TempDir(), backend)
	if err := ks.Engage([]netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("2001:db8::10"),
	}); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	if !ks.Active() {
		t.Fatal("expected Active() == true")
	}
	if err := ks.UpdateBypassIPs([]netip.Addr{netip.MustParseAddr("203.0.113.20")}); err != nil {
		t.Fatalf("UpdateBypassIPs: %v", err)
	}
	if err := ks.Disengage(); err != nil {
		t.Fatalf("Disengage: %v", err)
	}
	if ks.Active() {
		t.Fatal("expected Active() == false after Disengage")
	}
}

func TestWindowsKillSwitch_EngageIgnoresExistingBypassAndUpdateTakesOwnership(t *testing.T) {
	var (
		mu       sync.Mutex
		v4Routes = map[string]bool{
			"203.0.113.10": true, // Simulate TUN already owning <serverIP>/32 before dev.Close()
		}
		v6Routes = map[string]bool{
			"2001:db8::10/128": true, // Simulate TUN already owning <serverIP>/128 before dev.Close()
		}
		commands []string
	)
	backend := &windowsKillSwitchBackend{
		ops: windowsKillSwitchOps{
			runOutput: func(name string, args ...string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				cmd := name + " " + strings.Join(args, " ")
				commands = append(commands, cmd)
				if name == "route" && len(args) >= 1 && args[0] == "print" {
					return "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.50     25\n", nil
				}
				if name == "netsh" && len(args) >= 3 && args[2] == "show" {
					return "No       Manual    256  ::/0                        12  fe80::1\n", nil
				}
				if name == "route" && len(args) >= 2 && args[0] == "add" {
					if v4Routes[args[1]] {
						return "", errors.New("route add: The route addition failed: The object already exists.")
					}
					v4Routes[args[1]] = true
					return "", nil
				}
				if name == "route" && len(args) >= 2 && args[0] == "delete" {
					if !v4Routes[args[1]] {
						return "", errors.New("route delete: The route deletion failed: Element not found.")
					}
					delete(v4Routes, args[1])
					return "", nil
				}
				if name == "netsh" && len(args) >= 5 && args[2] == "add" && args[3] == "route" {
					if v6Routes[args[4]] {
						return "", errors.New("netsh: The object already exists.")
					}
					v6Routes[args[4]] = true
					return "", nil
				}
				if name == "netsh" && len(args) >= 5 && args[2] == "delete" && args[3] == "route" {
					if !v6Routes[args[4]] {
						return "", errors.New("netsh: Element not found.")
					}
					delete(v6Routes, args[4])
					return "", nil
				}
				return "", nil
			},
		},
	}

	bypass := []netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("2001:db8::10"),
	}
	ks := newKillSwitchWithBackend(t.TempDir(), backend)

	// 1. Engage BEFORE dev.Close() must succeed despite existing TUN bypass routes.
	if err := ks.Engage(bypass); err != nil {
		t.Fatalf("Engage while TUN owns bypass routes failed: %v", err)
	}
	if !ks.Active() {
		t.Fatal("expected KillSwitch Active() == true")
	}
	for _, r := range ks.Routes() {
		if r.Kind == "bypass" {
			t.Fatalf("Engage must not claim ownership of pre-existing bypass route %+v", r)
		}
	}

	// 2. Simulate dev.Close() deleting TUN's copies of bypass routes.
	mu.Lock()
	delete(v4Routes, "203.0.113.10")
	delete(v6Routes, "2001:db8::10/128")
	mu.Unlock()

	// 3. UpdateBypassIPs now cleanly installs and owns both bypass routes.
	if err := ks.UpdateBypassIPs(bypass); err != nil {
		t.Fatalf("UpdateBypassIPs after dev.Close: %v", err)
	}
	mu.Lock()
	hasV4 := v4Routes["203.0.113.10"]
	hasV6 := v6Routes["2001:db8::10/128"]
	mu.Unlock()
	if !hasV4 || !hasV6 {
		t.Fatalf("expected KillSwitch to own reinstalled bypass routes: v4=%v v6=%v", hasV4, hasV6)
	}

	// 4. Disengage cleans up both bypass and block routes cleanly.
	if err := ks.Disengage(); err != nil {
		t.Fatalf("Disengage: %v", err)
	}
	mu.Lock()
	remV4, remV6 := len(v4Routes), len(v6Routes)
	mu.Unlock()
	if remV4 != 0 || remV6 != 0 {
		t.Fatalf("leaked routes after Disengage: v4=%v v6=%v", v4Routes, v6Routes)
	}
}
