//go:build linux && !android

package platform

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type fakeLinuxKSNet struct {
	mu          sync.Mutex
	defaultV4   string
	defaultV6   string
	defaultV6Er error
	routesV4    map[string]string
	routesV6    map[string]string
	commands    []string
	failOn      func(cmd string) error
}

func newFakeLinuxKSNet() *fakeLinuxKSNet {
	return &fakeLinuxKSNet{
		defaultV4: "default via 192.168.1.1 dev eth0 proto dhcp metric 100\n",
		defaultV6: "default via fe80::1 dev eth0 proto ra metric 100\n",
		routesV4:  make(map[string]string),
		routesV6:  make(map[string]string),
	}
}

func (f *fakeLinuxKSNet) backend() *linuxKillSwitchBackend {
	return &linuxKillSwitchBackend{
		ops: linuxKillSwitchOps{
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
					key := args[3]
					if (args[3] == "blackhole" || args[3] == "unreachable") && len(args) >= 5 {
						key = args[3] + " " + args[4]
					}
					if _, exists := tbl[key]; exists {
						return "", errors.New("RTNETLINK answers: File exists")
					}
					tbl[key] = strings.Join(args[3:], " ")
					return "", nil
				case name == "ip" && len(args) >= 4 && args[1] == "route" && args[2] == "del":
					tbl := f.routesV4
					if args[0] == "-6" {
						tbl = f.routesV6
					}
					key := args[3]
					if (args[3] == "blackhole" || args[3] == "unreachable") && len(args) >= 5 {
						key = args[3] + " " + args[4]
					}
					if _, exists := tbl[key]; !exists {
						return "", errors.New("RTNETLINK answers: No such process")
					}
					delete(tbl, key)
					return "", nil
				}
				return "", nil
			},
		},
	}
}

func TestLinuxKillSwitch_EngageUpdateDisengageIdempotent(t *testing.T) {
	net := newFakeLinuxKSNet()
	// Pre-existing foreign host route must never be overwritten or deleted.
	net.routesV4["198.51.100.5/32"] = "198.51.100.5 via 10.0.0.1 dev wg0"

	stateDir := t.TempDir()
	ks := newKillSwitchWithBackend(stateDir, net.backend())

	if ks.Active() {
		t.Fatal("expected inactive initially")
	}
	// Idempotent disengage before engage.
	if err := ks.Disengage(); err != nil {
		t.Fatalf("Disengage when inactive: %v", err)
	}

	err := ks.Engage([]netip.Addr{
		netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("198.51.100.5"), // foreign
		netip.MustParseAddr("127.0.0.1"),    // loopback ignored
		netip.MustParseAddr("2001:db8::10"),
	})
	if err != nil {
		t.Fatalf("Engage: %v", err)
	}
	if !ks.Active() {
		t.Fatal("expected Active() == true")
	}
	for _, want := range []string{"203.0.113.10/32", "blackhole 0.0.0.0/1", "blackhole 128.0.0.0/1"} {
		if _, ok := net.routesV4[want]; !ok {
			t.Fatalf("missing IPv4 route %q; table=%v", want, net.routesV4)
		}
	}
	for _, want := range []string{"2001:db8::10/128", "blackhole ::/1", "blackhole 8000::/1"} {
		if _, ok := net.routesV6[want]; !ok {
			t.Fatalf("missing IPv6 route %q; table=%v", want, net.routesV6)
		}
	}
	// Journal file must exist with 0600 permissions.
	jPath := filepath.Join(stateDir, killSwitchJournalFilename)
	fi, err := os.Stat(jPath)
	if err != nil {
		t.Fatalf("stat journal: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode = %o, want 0600", fi.Mode().Perm())
	}

	// Idempotent second Engage updates bypass IPs cleanly without duplicating block routes.
	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.20")}); err != nil {
		t.Fatalf("second Engage: %v", err)
	}
	if _, ok := net.routesV4["203.0.113.10/32"]; ok {
		t.Fatal("stale bypass 203.0.113.10/32 was not removed")
	}
	if _, ok := net.routesV4["203.0.113.20/32"]; !ok {
		t.Fatal("new bypass 203.0.113.20/32 was not added")
	}

	// Network change + UpdateBypassIPs.
	net.mu.Lock()
	net.defaultV4 = "default via 10.20.0.1 dev wlan0 proto dhcp metric 50\n"
	net.mu.Unlock()

	if err := ks.UpdateBypassIPs([]netip.Addr{
		netip.MustParseAddr("203.0.113.20"),
		netip.MustParseAddr("203.0.113.99"),
	}); err != nil {
		t.Fatalf("UpdateBypassIPs: %v", err)
	}
	if !strings.Contains(net.routesV4["203.0.113.20/32"], "10.20.0.1") {
		t.Fatalf("203.0.113.20/32 not moved to new gateway: %q", net.routesV4["203.0.113.20/32"])
	}
	if !strings.Contains(net.routesV4["203.0.113.99/32"], "10.20.0.1") {
		t.Fatalf("203.0.113.99/32 not installed: %q", net.routesV4["203.0.113.99/32"])
	}

	// Disengage removes ONLY owned routes, preserves foreign route, removes journal.
	if err := ks.Disengage(); err != nil {
		t.Fatalf("Disengage: %v", err)
	}
	if ks.Active() {
		t.Fatal("expected Active() == false after Disengage")
	}
	if len(net.routesV4) != 1 || net.routesV4["198.51.100.5/32"] != "198.51.100.5 via 10.0.0.1 dev wg0" {
		t.Fatalf("unexpected remaining IPv4 routes after Disengage: %v", net.routesV4)
	}
	if len(net.routesV6) != 0 {
		t.Fatalf("IPv6 routes leaked after Disengage: %v", net.routesV6)
	}
	if _, err := os.Stat(jPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal not removed on Disengage: %v", err)
	}
	// Second Disengage is a no-op.
	if err := ks.Disengage(); err != nil {
		t.Fatalf("second Disengage: %v", err)
	}
}

func TestLinuxKillSwitch_CrashRecoveryFromJournal(t *testing.T) {
	net := newFakeLinuxKSNet()
	stateDir := t.TempDir()

	// Process 1 engages Kill Switch and "crashes" without calling Disengage.
	ks1 := newKillSwitchWithBackend(stateDir, net.backend())
	if err := ks1.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.55")}); err != nil {
		t.Fatalf("ks1.Engage: %v", err)
	}
	if len(net.routesV4) != 3 || len(net.routesV6) != 2 {
		t.Fatalf("unexpected routes installed: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	// Simulate kernel releasing the file lock when Process 1 crashes (without Disengage).
	ks1.mu.Lock()
	if ks1.lock != nil {
		_ = ks1.lock.Close()
		ks1.lock = nil
	}
	ks1.mu.Unlock()

	// Process 2 starts fresh and calls Recover().
	ks2 := newKillSwitchWithBackend(stateDir, net.backend())
	if err := ks2.Recover(); err != nil {
		t.Fatalf("ks2.Recover: %v", err)
	}
	if len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("routes leaked after crash recovery: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	// Second Recover is a clean no-op.
	if err := ks2.Recover(); err != nil {
		t.Fatalf("second ks2.Recover: %v", err)
	}
}

func TestLinuxKillSwitch_PartialFailureRollsBack(t *testing.T) {
	net := newFakeLinuxKSNet()
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "blackhole 128.0.0.0/1") {
			return errors.New("RTNETLINK answers: Operation not permitted")
		}
		return nil
	}
	ks := newKillSwitchWithBackend(t.TempDir(), net.backend())
	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.10")}); err == nil {
		t.Fatal("expected Engage error on blackhole route failure")
	}
	if ks.Active() {
		t.Fatal("KillSwitch must remain inactive on failed Engage")
	}
	if len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("partial Engage did not roll back: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
}

func TestLinuxFallbackRoutesAndRetryRelease(t *testing.T) {
	net := newFakeLinuxKSNet()
	ks := newKillSwitchWithBackend(t.TempDir(), net.backend())
	if err := ks.EngageFallback(nil); err != nil {
		t.Fatal(err)
	}
	if len(net.routesV4) != 2 || len(net.routesV6) != 2 {
		t.Fatalf("missing fallback routes: %v %v", net.routesV4, net.routesV6)
	}
	for _, r := range ks.Routes() {
		if !r.Unreachable || !isOwnKillSwitchRouteOutput(strings.Join(linuxKillSwitchAddArgs(r)[3:], " ")) {
			t.Fatalf("bad route %+v", r)
		}
	}
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "del unreachable 128.0.0.0/1") {
			return errors.New("temporary error")
		}
		return nil
	}
	if err := ks.Disengage(); err == nil || !ks.Active() {
		t.Fatal("failed release must remain visible and retryable")
	}
	net.failOn = nil
	if err := ks.Disengage(); err != nil || ks.Active() || len(net.routesV4)+len(net.routesV6) != 0 {
		t.Fatalf("retry release: %v", err)
	}
}

func TestLinuxKillSwitchRecoverSkipsLiveLockedOwner(t *testing.T) {
	dir := t.TempDir()
	net := newFakeLinuxKSNet()
	owner := newKillSwitchWithBackend(dir, net.backend())
	if err := owner.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.10")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	defer owner.Disengage()

	// A second process calling Recover() on the same stateDir while owner holds
	// the lock MUST NOT remove the live Kill Switch routes or journal.
	second := newKillSwitchWithBackend(dir, net.backend())
	if err := second.Recover(); err != nil {
		t.Fatalf("second Recover: %v", err)
	}
	if len(net.routesV4) == 0 || len(net.routesV6) == 0 {
		t.Fatalf("Recover clobbered live Kill Switch routes: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	if _, err := os.Stat(filepath.Join(dir, killSwitchJournalFilename)); err != nil {
		t.Fatalf("Recover removed live Kill Switch journal: %v", err)
	}
}

func TestReadKillSwitchJournal_RejectsTamperedRoutes(t *testing.T) {
	badRoutes := []struct {
		name  string
		route KillSwitchRoute
	}{
		{"invalid_family", KillSwitchRoute{Family: "all", Kind: "block", Prefix: "0.0.0.0/1"}},
		{"invalid_kind", KillSwitchRoute{Family: "ipv4", Kind: "exec", Prefix: "0.0.0.0/1"}},
		{"invalid_prefix", KillSwitchRoute{Family: "ipv4", Kind: "block", Prefix: "-f"}},
		{"zero_prefix", KillSwitchRoute{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/0"}},
		{"family_prefix_mismatch", KillSwitchRoute{Family: "ipv4", Kind: "bypass", Prefix: "2001:db8::1/128"}},
		{"gateway_arg_injection", KillSwitchRoute{Family: "ipv4", Kind: "bypass", Prefix: "203.0.113.10/32", Gateway: "192.168.1.1 dev eth0"}},
		{"gateway_zone_injection", KillSwitchRoute{Family: "ipv6", Kind: "bypass", Prefix: "2001:db8::10/128", Gateway: "fe80::1%eth0"}},
		{"dev_leading_dash", KillSwitchRoute{Family: "ipv4", Kind: "bypass", Prefix: "203.0.113.10/32", Dev: "-eth0"}},
		{"dev_shell_chars", KillSwitchRoute{Family: "ipv4", Kind: "bypass", Prefix: "203.0.113.10/32", Dev: "eth0;id"}},
		{"dev_whitespace_only", KillSwitchRoute{Family: "ipv4", Kind: "bypass", Prefix: "203.0.113.10/32", Dev: "   "}},
		{"metric_non_digits", KillSwitchRoute{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1", Metric: "4242 table main"}},
		{"metric_negative", KillSwitchRoute{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1", Metric: "-1"}},
	}

	for _, tc := range badRoutes {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			jPath := filepath.Join(dir, killSwitchJournalFilename)
			if err := writeKillSwitchJournal(jPath, &KillSwitchJournal{
				Version: killSwitchJournalVersion,
				Routes:  []KillSwitchRoute{tc.route},
			}); err != nil {
				t.Fatalf("writeKillSwitchJournal: %v", err)
			}
			net := newFakeLinuxKSNet()
			ks := newKillSwitchWithBackend(dir, net.backend())
			if err := ks.Recover(); err == nil {
				t.Fatalf("expected tampered route %+v to be rejected", tc.route)
			}
			if len(net.commands) != 0 {
				t.Fatalf("Recover executed commands on tampered journal: %v", net.commands)
			}
		})
	}

	t.Run("symlink_journal_rejected", func(t *testing.T) {
		dir := t.TempDir()
		realPath := filepath.Join(dir, "real.json")
		if err := writeKillSwitchJournal(realPath, &KillSwitchJournal{
			Version: killSwitchJournalVersion,
			Routes:  []KillSwitchRoute{{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1", Metric: "4242"}},
		}); err != nil {
			t.Fatalf("writeKillSwitchJournal: %v", err)
		}
		jPath := filepath.Join(dir, killSwitchJournalFilename)
		if err := os.Symlink(realPath, jPath); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		net := newFakeLinuxKSNet()
		ks := newKillSwitchWithBackend(dir, net.backend())
		if err := ks.Recover(); err == nil {
			t.Fatal("expected symlink kill switch journal to be rejected")
		}
		if len(net.commands) != 0 {
			t.Fatalf("Recover executed commands on symlink journal: %v", net.commands)
		}
	})
}

func TestDefaultRootKillSwitchStateDir(t *testing.T) {
	got := DefaultRootKillSwitchStateDir()
	if os.Geteuid() == 0 {
		if got != "/run/protom" {
			t.Fatalf("DefaultRootKillSwitchStateDir() = %q as root, want /run/protom", got)
		}
	} else {
		if got != "" {
			t.Fatalf("DefaultRootKillSwitchStateDir() = %q as non-root, want empty", got)
		}
	}
}

func TestLinuxKillSwitch_PartialDisengageRestoresRemovedBlockRoutes(t *testing.T) {
	net := newFakeLinuxKSNet()
	stateDir := t.TempDir()
	ks := newKillSwitchWithBackend(stateDir, net.backend())

	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.10")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}

	// Simulate failure deleting 0.0.0.0/1 AFTER 8000::/1, ::/1, and 128.0.0.0/1
	// have already been deleted in reverse order.
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "route del blackhole 0.0.0.0/1") {
			return errors.New("RTNETLINK answers: Operation not permitted")
		}
		return nil
	}
	if err := ks.Disengage(); err == nil {
		t.Fatal("expected Disengage error when 0.0.0.0/1 deletion fails")
	}
	if !ks.Active() {
		t.Fatal("expected Active() == true when all removed block routes were restored")
	}
	for _, want := range []string{"203.0.113.10/32", "blackhole 0.0.0.0/1", "blackhole 128.0.0.0/1"} {
		if _, ok := net.routesV4[want]; !ok {
			t.Fatalf("missing IPv4 route %q after rollback; table=%v", want, net.routesV4)
		}
	}
	for _, want := range []string{"blackhole ::/1", "blackhole 8000::/1"} {
		if _, ok := net.routesV6[want]; !ok {
			t.Fatalf("missing IPv6 route %q after rollback; table=%v", want, net.routesV6)
		}
	}

	// Once transient error clears, retry Disengage cleans everything cleanly.
	net.failOn = nil
	if err := ks.Disengage(); err != nil {
		t.Fatalf("retry Disengage: %v", err)
	}
	if ks.Active() || len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("expected clean state after retry Disengage: active=%v v4=%v v6=%v", ks.Active(), net.routesV4, net.routesV6)
	}
}

func TestLinuxKillSwitch_PartialDisengageRestoreFailureDropsActiveAndTracksRemaining(t *testing.T) {
	net := newFakeLinuxKSNet()
	stateDir := t.TempDir()
	ks := newKillSwitchWithBackend(stateDir, net.backend())

	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.10")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}

	// Fail deleting 0.0.0.0/1 AND fail re-adding 128.0.0.0/1 during rollback.
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "route del blackhole 0.0.0.0/1") {
			return errors.New("del 0.0.0.0/1 failed")
		}
		if strings.Contains(cmd, "route add blackhole 128.0.0.0/1") {
			return errors.New("restore 128.0.0.0/1 failed")
		}
		return nil
	}
	if err := ks.Disengage(); err == nil {
		t.Fatal("expected Disengage error when deletion and restore fail")
	}
	if ks.Active() {
		t.Fatal("expected Active() == false when a block route could not be restored")
	}
	// 128.0.0.0/1 is gone, while 0.0.0.0/1, ::/1, 8000::/1, and bypass remain.
	if _, ok := net.routesV4["blackhole 128.0.0.0/1"]; ok {
		t.Fatalf("did not expect 128.0.0.0/1 in table: %v", net.routesV4)
	}
	for _, r := range ks.Routes() {
		if r.Prefix == "128.0.0.0/1" {
			t.Fatalf("ks.Routes() must not retain unrestored route 128.0.0.0/1: %+v", ks.Routes())
		}
	}
	jPath := filepath.Join(stateDir, killSwitchJournalFilename)
	j, err := readKillSwitchJournal(jPath)
	if err != nil {
		t.Fatalf("readKillSwitchJournal: %v", err)
	}
	if len(j.Routes) != 4 {
		t.Fatalf("expected 4 remaining routes in journal (bypass + 0.0.0.0/1 + ::/1 + 8000::/1), got %+v", j.Routes)
	}

	// Retry Disengage cleans up all remaining routes and deletes journal.
	net.failOn = nil
	if err := ks.Disengage(); err != nil {
		t.Fatalf("cleanup Disengage: %v", err)
	}
	if ks.Active() || len(ks.Routes()) != 0 || len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("leftover state after cleanup Disengage: active=%v routes=%+v v4=%v v6=%v", ks.Active(), ks.Routes(), net.routesV4, net.routesV6)
	}
	if _, err := os.Stat(jPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal deleted after cleanup Disengage, err=%v", err)
	}
}

func TestLinuxKillSwitch_RecoverPreservesFailedRoutesInJournal(t *testing.T) {
	net := newFakeLinuxKSNet()
	stateDir := t.TempDir()

	ks1 := newKillSwitchWithBackend(stateDir, net.backend())
	if err := ks1.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.55")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	ks1.mu.Lock()
	if ks1.lock != nil {
		_ = ks1.lock.Close()
		ks1.lock = nil
	}
	ks1.mu.Unlock()

	// Fail deleting the bypass route once while block routes succeed.
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "route del 203.0.113.55/32") {
			return errors.New("transient delete error")
		}
		return nil
	}
	ks2 := newKillSwitchWithBackend(stateDir, net.backend())
	if err := ks2.Recover(); err == nil {
		t.Fatal("expected Recover error on failed bypass route deletion")
	}

	jPath := filepath.Join(stateDir, killSwitchJournalFilename)
	j, err := readKillSwitchJournal(jPath)
	if err != nil {
		t.Fatalf("expected journal to remain with failed route: %v", err)
	}
	if len(j.Routes) != 1 || j.Routes[0].Prefix != "203.0.113.55/32" {
		t.Fatalf("expected ONLY 203.0.113.55/32 in journal, got %+v", j.Routes)
	}

	// Second Recover deletes the remaining route and removes the journal.
	net.failOn = nil
	if err := ks2.Recover(); err != nil {
		t.Fatalf("second Recover: %v", err)
	}
	if len(net.routesV4) != 0 || len(net.routesV6) != 0 {
		t.Fatalf("routes leaked after second Recover: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	if _, err := os.Stat(jPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal removed after clean Recover, err=%v", err)
	}
}

func TestLinuxKillSwitch_RejectsNonBlockingRouteCollisionOnEEXIST(t *testing.T) {
	net := newFakeLinuxKSNet()
	// Simulate a non-blackhole direct route at metric 4242 appearing before Engage.
	net.routesV4["128.0.0.0/1"] = "128.0.0.0/1 via 192.0.2.2 dev cli0 metric 4242"
	net.failOn = func(cmd string) error {
		if strings.Contains(cmd, "route add blackhole 128.0.0.0/1") {
			return errors.New("RTNETLINK answers: File exists")
		}
		return nil
	}

	ks := newKillSwitchWithBackend(t.TempDir(), net.backend())
	err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.2")})
	if err == nil || !errors.Is(err, ErrTunConflict) {
		t.Fatalf("expected ErrTunConflict on non-blocking route collision, got %v", err)
	}
	if ks.Active() {
		t.Fatal("KillSwitch must NOT report Active() after non-blocking route collision")
	}
	if _, ok := net.routesV4["blackhole 0.0.0.0/1"]; ok {
		t.Fatal("partial blackhole 0.0.0.0/1 was not rolled back")
	}
}

func TestLinuxKillSwitch_PreservesForeignBlackholeOnDisengage(t *testing.T) {
	net := newFakeLinuxKSNet()
	// Pre-existing foreign blackhole route at the same prefix & metric.
	net.routesV4["blackhole 128.0.0.0/1"] = "blackhole 128.0.0.0/1 metric 4242"
	// Make `ip -4 route show exact 128.0.0.0/1` return the foreign blackhole.
	net.routesV4["128.0.0.0/1"] = "blackhole 128.0.0.0/1 metric 4242"

	ks := newKillSwitchWithBackend(t.TempDir(), net.backend())
	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.2")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	if !ks.Active() {
		t.Fatal("expected Active() == true")
	}
	for _, r := range ks.Routes() {
		if r.Prefix == "128.0.0.0/1" {
			t.Fatalf("KillSwitch wrongly claimed ownership of foreign blackhole route: %+v", r)
		}
	}
	if err := ks.Disengage(); err != nil {
		t.Fatalf("Disengage: %v", err)
	}
	if _, ok := net.routesV4["blackhole 128.0.0.0/1"]; !ok {
		t.Fatal("Disengage deleted pre-existing foreign blackhole 128.0.0.0/1 metric 4242!")
	}
	if _, ok := net.routesV4["blackhole 0.0.0.0/1"]; ok {
		t.Fatal("owned blackhole 0.0.0.0/1 was not removed on Disengage")
	}
}

func TestLinuxKillSwitch_AdoptOrRecoverAndNftScopedRules(t *testing.T) {
	// 1. Verify nft ruleset scopes server bypass to exact proto/port and drops excludes on engage.
	ep := []BypassEndpoint{
		{IP: netip.MustParseAddr("203.0.113.2"), PortLow: 18443, PortHigh: 18443, Proto: ""},
		{IP: netip.MustParseAddr("203.0.113.1"), PortLow: 18443, PortHigh: 18443, Proto: "tcp"},
	}
	armedScript, err := buildLinuxNftRuleset("protom-tun", ep, nil, []netip.Prefix{netip.MustParsePrefix("203.0.113.9/32")}, "")
	if err != nil {
		t.Fatalf("buildLinuxNftRuleset armed: %v", err)
	}
	for _, want := range []string{
		`policy drop;`,
		`oifname "lo" accept`,
		`oifname "protom-tun" accept`,
		`ip daddr 203.0.113.2 tcp dport 18443 accept`,
		`ip daddr 203.0.113.2 udp dport 18443 accept`,
		`ip daddr 203.0.113.1 tcp dport 18443 accept`,
	} {
		if !strings.Contains(armedScript, want) {
			t.Fatalf("armed nft ruleset missing %q:\n%s", want, armedScript)
		}
	}
	if strings.Contains(armedScript, "203.0.113.9") || strings.Contains(armedScript, "ip daddr 203.0.113.2 accept") || strings.Contains(armedScript, "18080") {
		t.Fatalf("armed nft ruleset over-broadly allowed entire server IP:\n%s", armedScript)
	}

	activeScript, err := buildLinuxNftRuleset("", ep, nil, []netip.Prefix{netip.MustParsePrefix("203.0.113.9/32")}, "cli0")
	if err != nil {
		t.Fatalf("buildLinuxNftRuleset active: %v", err)
	}
	if strings.Contains(activeScript, "protom-tun") || strings.Contains(activeScript, "203.0.113.9") || strings.Contains(activeScript, "cli0") {
		t.Fatalf("active Kill Switch nft ruleset leaked TUN/exclude/direct rules:\n%s", activeScript)
	}

	// 2. Verify AdoptOrRecover preserves active block across helper restart.
	net := newFakeLinuxKSNet()
	var nftActive bool
	var lastNftScript string
	tunUp := false
	mkBackend := func() *linuxKillSwitchBackend {
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = true
		b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
		b.ops.checkTunUp = func(string) bool { return tunUp }
		b.ops.runWithStdin = func(stdin string, name string, args ...string) error {
			lastNftScript = stdin
			nftActive = true
			return nil
		}
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if strings.HasSuffix(name, "nft") {
				if len(args) >= 1 && args[0] == "delete" {
					nftActive = false
					return "", nil
				}
				if len(args) >= 1 && args[0] == "list" {
					if nftActive {
						return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
					}
					return "", errors.New("No such file or directory")
				}
			}
			// Ensure exact lookup finds installed blackhole routes too.
			if name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact" {
				out, err := baseRun(name, args...)
				if out == "" {
					net.mu.Lock()
					tbl := net.routesV4
					if args[0] == "-6" {
						tbl = net.routesV6
					}
					if line, ok := tbl["blackhole "+args[4]]; ok {
						out = line + "\n"
					}
					net.mu.Unlock()
				}
				return out, err
			}
			return baseRun(name, args...)
		}
		return b
	}

	stateDir := t.TempDir()
	ks1 := newKillSwitchWithBackend(stateDir, mkBackend())
	if err := ks1.ArmForTun("protom-tun", ep, []netip.Addr{netip.MustParseAddr("203.0.113.2")}, nil, ""); err != nil {
		t.Fatalf("ArmForTun: %v", err)
	}
	if !nftActive || !strings.Contains(lastNftScript, `oifname "protom-tun" accept`) {
		t.Fatalf("expected armed nft table with protom-tun; active=%v script=%s", nftActive, lastNftScript)
	}
	// Simulate helper SIGKILL while armed AND client subsequently closing TUN (tunUp=false).
	ks1.ReleaseLockForShutdown()

	ks2 := newKillSwitchWithBackend(stateDir, mkBackend())
	adopted, err := ks2.AdoptOrRecover()
	if err != nil || !adopted || !ks2.Active() {
		t.Fatalf("AdoptOrRecover on armed+dead TUN: adopted=%v active=%v err=%v", adopted, ks2.Active(), err)
	}
	if strings.Contains(lastNftScript, "protom-tun") {
		t.Fatalf("promoted active Kill Switch still allowed protom-tun:\n%s", lastNftScript)
	}

	// Simulate second helper SIGTERM/restart while active: ks3 MUST adopt active block!
	ks2.ReleaseLockForShutdown()
	if err := RecoverIncompleteKillSwitch(stateDir); err != nil {
		t.Fatalf("RecoverIncompleteKillSwitch: %v", err)
	}
	ks3 := newKillSwitchWithBackend(stateDir, mkBackend())
	adopted3, err := ks3.AdoptOrRecover()
	if err != nil || !adopted3 || !ks3.Active() || !nftActive {
		t.Fatalf("AdoptOrRecover on active KS: adopted=%v active=%v nft=%v err=%v", adopted3, ks3.Active(), nftActive, err)
	}

	// Explicit Disengage clears routes, nft table, and journal.
	if err := ks3.Disengage(); err != nil {
		t.Fatalf("Disengage: %v", err)
	}
	if ks3.Active() || nftActive {
		t.Fatalf("expected inactive and nft removed after Disengage: active=%v nft=%v", ks3.Active(), nftActive)
	}
}

func TestKillSwitchArmForTunPartialDeleteRollbackAndUnicastCollision(t *testing.T) {
	// Case A: Partial failure deleting 0.0.0.0/1 during ArmForTun must STOP and
	// restore already-deleted block routes (128.0.0.0/1, ::/1, 8000::/1) AND
	// restore strict nft firewall without protom-tun.
	net := newFakeLinuxNet()
	var (
		mu             sync.Mutex
		lastNftScript  string
		failDel0       bool
		failRestore128 bool
	)
	baseOps := net.ops()
	mkBackend := func() *linuxKillSwitchBackend {
		return &linuxKillSwitchBackend{
			ops: linuxKillSwitchOps{
				lookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
				runWithStdin: func(stdin, name string, args ...string) error {
					mu.Lock()
					lastNftScript = stdin
					mu.Unlock()
					return nil
				},
				runOutput: func(name string, args ...string) (string, error) {
					cmd := name + " " + strings.Join(args, " ")
					mu.Lock()
					fd0 := failDel0
					fr128 := failRestore128
					mu.Unlock()
					if fd0 && strings.Contains(cmd, "-4 route del blackhole 0.0.0.0/1") {
						return "", errors.New("injected del 0.0.0.0/1 failure")
					}
					if fr128 && strings.Contains(cmd, "-4 route add blackhole 128.0.0.0/1") {
						return "", errors.New("injected restore 128.0.0.0/1 failure")
					}
					if name == "nft" {
						return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
					}
					if name == "ip" && len(args) >= 6 && args[1] == "route" && args[2] == "add" && args[3] == "blackhole" {
						net.mu.Lock()
						tbl := net.routesV4
						if args[0] == "-6" {
							tbl = net.routesV6
						}
						key := "blackhole " + args[4]
						if _, ok := tbl[key]; ok {
							net.mu.Unlock()
							return "", errors.New("RTNETLINK answers: File exists")
						}
						if _, ok := tbl[args[4]]; ok {
							net.mu.Unlock()
							return "", errors.New("RTNETLINK answers: File exists")
						}
						tbl[key] = strings.Join(args[3:], " ")
						net.mu.Unlock()
						return "", nil
					}
					if name == "ip" && len(args) >= 6 && args[1] == "route" && args[2] == "del" && args[3] == "blackhole" {
						net.mu.Lock()
						tbl := net.routesV4
						if args[0] == "-6" {
							tbl = net.routesV6
						}
						key := "blackhole " + args[4]
						if _, ok := tbl[key]; !ok {
							net.mu.Unlock()
							return "", errors.New("RTNETLINK answers: No such process")
						}
						delete(tbl, key)
						net.mu.Unlock()
						return "", nil
					}
					if name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact" {
						net.mu.Lock()
						tbl := net.routesV4
						if args[0] == "-6" {
							tbl = net.routesV6
						}
						out := ""
						if line, ok := tbl[args[4]]; ok {
							out += line + "\n"
						}
						if line, ok := tbl["blackhole "+args[4]]; ok {
							out += line + "\n"
						}
						net.mu.Unlock()
						return out, nil
					}
					return baseOps.runOutput(name, args...)
				},
				enableFirewall: true,
			},
		}
	}

	b := mkBackend()
	ks := newKillSwitchWithBackend(t.TempDir(), b)
	ep := []BypassEndpoint{{IP: netip.MustParseAddr("203.0.113.2"), PortLow: 18443, PortHigh: 18443}}
	if err := ks.EngageWithEndpoints([]netip.Addr{netip.MustParseAddr("203.0.113.2")}, ep); err != nil {
		t.Fatalf("EngageWithEndpoints: %v", err)
	}

	// Case A: del 0.0.0.0/1 fails, restores succeed -> all 4 blackholes must be present and Active()==true!
	mu.Lock()
	failDel0 = true
	mu.Unlock()
	if err := ks.ArmForTun("protom-tun", ep, []netip.Addr{netip.MustParseAddr("203.0.113.2")}, nil, ""); err == nil {
		t.Fatal("expected ArmForTun error on injected del failure")
	}
	if !ks.Active() {
		t.Fatal("expected ks.Active()==true when all removed block routes were restored")
	}
	net.mu.Lock()
	_, has0 := net.routesV4["blackhole 0.0.0.0/1"]
	_, has128 := net.routesV4["blackhole 128.0.0.0/1"]
	_, hasV6Lo := net.routesV6["blackhole ::/1"]
	_, hasV6Hi := net.routesV6["blackhole 8000::/1"]
	net.mu.Unlock()
	if !has0 || !has128 || !hasV6Lo || !hasV6Hi {
		t.Fatalf("ArmForTun rollback lost block routes: v4=%v v6=%v", net.routesV4, net.routesV6)
	}
	mu.Lock()
	if strings.Contains(lastNftScript, "protom-tun") {
		mu.Unlock()
		t.Fatalf("ArmForTun rollback failed to revert nft to strict mode:\n%s", lastNftScript)
	}
	// Case B: del 0.0.0.0/1 fails AND restore 128.0.0.0/1 fails -> Active() MUST become false so helper retains TUN!
	failRestore128 = true
	mu.Unlock()
	if err := ks.ArmForTun("protom-tun", ep, []netip.Addr{netip.MustParseAddr("203.0.113.2")}, nil, ""); err == nil {
		t.Fatal("expected ArmForTun error on partial rollback failure")
	}
	if ks.Active() {
		t.Fatal("expected ks.Active()==false when block-route restore failed (so helper retains TUN)")
	}

	// Case C: addRoute on a block route must reject EEXIST against a foreign unicast route!
	net.mu.Lock()
	delete(net.routesV4, "blackhole 128.0.0.0/1")
	net.routesV4["128.0.0.0/1"] = "128.0.0.0/1 via 192.0.2.2 dev cli0 metric 4242"
	net.mu.Unlock()
	mu.Lock()
	failRestore128 = false
	mu.Unlock()
	err := b.addRoute(KillSwitchRoute{Family: "ipv4", Kind: "block", Prefix: "128.0.0.0/1", Metric: linuxKillSwitchRouteMetric})
	if !errors.Is(err, ErrTunConflict) {
		t.Fatalf("addRoute against unicast collision = %v, want ErrTunConflict", err)
	}
}

func TestKillSwitchArmForTunOnlyAllowsMarkedDirectSockets(t *testing.T) {
	var (
		mu       sync.Mutex
		cmds     []string
		nftRules string
	)
	b := &linuxKillSwitchBackend{
		ops: linuxKillSwitchOps{
			lookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
			runWithStdin: func(stdin, name string, args ...string) error {
				mu.Lock()
				nftRules = stdin
				mu.Unlock()
				return nil
			},
			runOutput: func(name string, args ...string) (string, error) {
				mu.Lock()
				cmds = append(cmds, name+" "+strings.Join(args, " "))
				mu.Unlock()
				return "", nil
			},
			enableFirewall: true,
		},
	}
	ks := newKillSwitchWithBackend(t.TempDir(), b)
	ep := []BypassEndpoint{{IP: netip.MustParseAddr("203.0.113.2"), PortLow: 18443, PortHigh: 18443}}
	if err := ks.ArmForTun("protom-tun", ep, nil, nil, "eth0,eth1"); err != nil {
		t.Fatalf("ArmForTun: %v", err)
	}
	mu.Lock()
	rulesCopy := nftRules
	cmdsCopy := slices.Clone(cmds)
	mu.Unlock()
	for _, dev := range []string{"eth0", "eth1"} {
		if !strings.Contains(rulesCopy, `meta mark 0x504d4449 oifname "`+dev+`" accept`) || strings.Contains(rulesCopy, "\n\t\toifname \""+dev+"\" accept") {
			t.Fatalf("unscoped direct device access: %s", rulesCopy)
		}
	}
	for _, cmd := range cmdsCopy {
		if strings.Contains(cmd, "route replace") {
			t.Fatal("overwriting foreign route", cmd)
		}
	}
	if err := ks.Disarm(); err != nil {
		t.Fatal(err)
	}
}

func TestAdoptOrRecoverActiveFailurePaths(t *testing.T) {
	ep := []BypassEndpoint{{IP: netip.MustParseAddr("203.0.113.2"), PortLow: 18443, PortHigh: 18443, Proto: "tcp"}}
	persistedRoutes := []KillSwitchRoute{
		{Family: "ipv4", Kind: "bypass", Prefix: "203.0.113.2/32", Gateway: "192.0.2.2", Dev: "eth0"},
		{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1", Metric: linuxKillSwitchRouteMetric},
		{Family: "ipv4", Kind: "block", Prefix: "128.0.0.0/1", Metric: linuxKillSwitchRouteMetric},
	}

	writeActiveJournal := func(t *testing.T, stateDir string, withFirewall bool) string {
		t.Helper()
		jPath := filepath.Join(stateDir, killSwitchJournalFilename)
		j := &KillSwitchJournal{
			Version:         killSwitchJournalVersion,
			State:           KillSwitchStateActive,
			Routes:          persistedRoutes,
			Firewall:        withFirewall,
			BypassEndpoints: ep,
		}
		if err := writeKillSwitchJournal(jPath, j); err != nil {
			t.Fatalf("writeKillSwitchJournal: %v", err)
		}
		return jPath
	}

	// Case A: applyFirewall succeeds, restoring one persisted block route fails.
	// AdoptOrRecover MUST report adopted=true, keep ks.Active()==true (strict
	// firewall is actively blocking traffic), and allow clean Disengage().
	t.Run("firewall_active_block_route_restore_fails", func(t *testing.T) {
		stateDir := t.TempDir()
		writeActiveJournal(t, stateDir, true)

		net := newFakeLinuxKSNet()
		// Pre-populate only 0.0.0.0/1; 128.0.0.0/1 is missing and add will fail.
		net.routesV4["blackhole 0.0.0.0/1"] = "blackhole 0.0.0.0/1 metric 4242"
		nftActive := false
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = true
		b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
		b.ops.runWithStdin = func(stdin, name string, args ...string) error {
			nftActive = true
			return nil
		}
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if strings.HasSuffix(name, "nft") {
				if len(args) >= 1 && args[0] == "delete" {
					nftActive = false
					return "", nil
				}
				if len(args) >= 1 && args[0] == "list" && nftActive {
					return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
				}
				return "", errors.New("No such file or directory")
			}
			cmd := name + " " + strings.Join(args, " ")
			if strings.Contains(cmd, "-4 route add blackhole 128.0.0.0/1") {
				return "", errors.New("injected restore failure for 128.0.0.0/1")
			}
			if name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact" {
				net.mu.Lock()
				line := net.routesV4["blackhole "+args[4]]
				net.mu.Unlock()
				if line != "" {
					return line + "\n", nil
				}
				return "", nil
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected error when restoring 128.0.0.0/1 fails")
		}
		if !adopted || !ks.Active() || !nftActive {
			t.Fatalf("expected adopted=true, ks.Active()=true, nftActive=true when firewall is active; got adopted=%v active=%v nft=%v",
				adopted, ks.Active(), nftActive)
		}
		ips, eps := ks.BypassState()
		if len(ips) != 1 || len(eps) != 1 {
			t.Fatalf("expected bypass state populated, got ips=%v eps=%+v", ips, eps)
		}
		if err := ks.Disengage(); err != nil {
			t.Fatalf("Disengage after partial route adoption: %v", err)
		}
		if ks.Active() || nftActive {
			t.Fatalf("expected inactive and nft removed after Disengage, got active=%v nft=%v", ks.Active(), nftActive)
		}
	})

	// Case B: applyFirewall fails when NO pre-existing nft table is active ->
	// must NOT leak k.lock and must NOT leave k.routes / bypass metadata populated.
	t.Run("apply_firewall_fails_cleans_up_lock_and_state", func(t *testing.T) {
		stateDir := t.TempDir()
		jPath := writeActiveJournal(t, stateDir, true)

		net := newFakeLinuxKSNet()
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = true
		b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
		b.ops.runWithStdin = func(stdin, name string, args ...string) error {
			return errors.New("injected nft apply failure")
		}
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if strings.HasSuffix(name, "nft") {
				return "", errors.New("No such file or directory")
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected error when applyFirewall fails")
		}
		if adopted || ks.Active() || ks.HasFirewallOrRoutes() {
			t.Fatalf("expected adopted=false, active=false, hasState=false; got adopted=%v active=%v hasState=%v",
				adopted, ks.Active(), ks.HasFirewallOrRoutes())
		}
		if ips, eps := ks.BypassState(); len(ips) != 0 || len(eps) != 0 {
			t.Fatalf("expected empty bypass state on applyFirewall failure, got ips=%v eps=%+v", ips, eps)
		}
		if len(ks.Routes()) != 0 {
			t.Fatalf("expected empty routes on applyFirewall failure, got %+v", ks.Routes())
		}
		// Verify journal lock was closed by acquiring it directly.
		lock, lerr := acquireFileLock(jPath + ".lock")
		if lerr != nil {
			t.Fatalf("journal lock was leaked after applyFirewall failure: %v", lerr)
		}
		_ = lock.Close()
	})

	// Case B2: applyFirewall fails WHILE pre-existing nft table is still active
	// in the kernel -> MUST adopt as active=true so status/disengage stay truthful.
	t.Run("apply_firewall_fails_with_preexisting_active_firewall", func(t *testing.T) {
		stateDir := t.TempDir()
		jPath := writeActiveJournal(t, stateDir, true)

		net := newFakeLinuxKSNet()
		net.routesV4["blackhole 0.0.0.0/1"] = "blackhole 0.0.0.0/1 metric 4242"
		net.routesV4["blackhole 128.0.0.0/1"] = "blackhole 128.0.0.0/1 metric 4242"
		nftActive := true
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = true
		b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
		b.ops.runWithStdin = func(stdin, name string, args ...string) error {
			return errors.New("injected nft refresh failure")
		}
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if strings.HasSuffix(name, "nft") {
				if len(args) >= 1 && args[0] == "delete" {
					nftActive = false
					return "", nil
				}
				if len(args) >= 1 && args[0] == "list" && nftActive {
					return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
				}
				return "", errors.New("No such file or directory")
			}
			if name == "ip" && len(args) >= 5 && args[1] == "route" && args[2] == "show" && args[3] == "exact" {
				net.mu.Lock()
				line := net.routesV4["blackhole "+args[4]]
				net.mu.Unlock()
				if line != "" {
					return line + "\n", nil
				}
				return "", nil
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected refresh error when applyFirewall fails")
		}
		if !adopted || !ks.Active() || !ks.HasFirewallOrRoutes() || !nftActive {
			t.Fatalf("expected adopted=true, active=true, hasState=true, nftActive=true; got adopted=%v active=%v hasState=%v nft=%v",
				adopted, ks.Active(), ks.HasFirewallOrRoutes(), nftActive)
		}
		if err := ks.Disengage(); err != nil {
			t.Fatalf("Disengage after adopting pre-existing active firewall: %v", err)
		}
		if ks.Active() || ks.HasFirewallOrRoutes() || nftActive {
			t.Fatalf("expected fully disengaged after Disengage, got active=%v hasState=%v nft=%v",
				ks.Active(), ks.HasFirewallOrRoutes(), nftActive)
		}
		lock, lerr := acquireFileLock(jPath + ".lock")
		if lerr != nil {
			t.Fatalf("journal lock still held after Disengage: %v", lerr)
		}
		_ = lock.Close()
	})

	// Case C: No firewall backend and partial block route restore fails after
	// installing 0.0.0.0/1 -> MUST report active=false (incomplete blocking)
	// while retaining route ownership so Disengage() removes the installed route
	// instead of stranding it in the OS table.
	t.Run("no_firewall_partial_block_route_restore_tracks_installed_routes", func(t *testing.T) {
		stateDir := t.TempDir()
		jPath := writeActiveJournal(t, stateDir, false)

		net := newFakeLinuxKSNet()
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = false
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			cmd := name + " " + strings.Join(args, " ")
			if strings.Contains(cmd, "-4 route add blackhole 128.0.0.0/1") {
				return "", errors.New("injected restore failure")
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected error when block route restore fails without firewall")
		}
		if adopted || ks.Active() {
			t.Fatalf("expected adopted=false, active=false; got adopted=%v active=%v", adopted, ks.Active())
		}
		if !ks.HasFirewallOrRoutes() || len(ks.Routes()) == 0 {
			t.Fatalf("expected HasFirewallOrRoutes=true to track partially installed routes, got routes=%+v", ks.Routes())
		}
		// Disengage must clean up the partially installed blackhole 0.0.0.0/1 route and release the lock.
		if err := ks.Disengage(); err != nil {
			t.Fatalf("Disengage after partial non-firewall adoption: %v", err)
		}
		net.mu.Lock()
		_, leftOver := net.routesV4["blackhole 0.0.0.0/1"]
		net.mu.Unlock()
		if leftOver {
			t.Fatal("blackhole 0.0.0.0/1 was orphaned in OS routing table after Disengage")
		}
		if ks.HasFirewallOrRoutes() {
			t.Fatalf("expected HasFirewallOrRoutes=false after Disengage, got routes=%+v", ks.Routes())
		}
		lock, lerr := acquireFileLock(jPath + ".lock")
		if lerr != nil {
			t.Fatalf("journal lock was leaked after Disengage: %v", lerr)
		}
		_ = lock.Close()
	})

	// Case C2: No firewall backend and ALL persisted routes fail to restore ->
	// must release lock immediately and leave ks completely clean.
	t.Run("no_firewall_all_routes_fail_cleans_up", func(t *testing.T) {
		stateDir := t.TempDir()
		jPath := filepath.Join(stateDir, killSwitchJournalFilename)
		j := &KillSwitchJournal{
			Version: killSwitchJournalVersion,
			State:   KillSwitchStateActive,
			Routes: []KillSwitchRoute{
				{Family: "ipv4", Kind: "block", Prefix: "0.0.0.0/1", Metric: linuxKillSwitchRouteMetric},
				{Family: "ipv4", Kind: "block", Prefix: "128.0.0.0/1", Metric: linuxKillSwitchRouteMetric},
			},
			Firewall: false,
		}
		if err := writeKillSwitchJournal(jPath, j); err != nil {
			t.Fatalf("writeKillSwitchJournal: %v", err)
		}

		net := newFakeLinuxKSNet()
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = false
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if name == "ip" && len(args) >= 3 && args[2] == "add" {
				return "", errors.New("injected add failure")
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected error when all block routes fail to restore")
		}
		if adopted || ks.Active() || ks.HasFirewallOrRoutes() {
			t.Fatalf("expected adopted=false, active=false, hasState=false; got adopted=%v active=%v hasState=%v",
				adopted, ks.Active(), ks.HasFirewallOrRoutes())
		}
		lock, lerr := acquireFileLock(jPath + ".lock")
		if lerr != nil {
			t.Fatalf("journal lock was leaked when all routes failed: %v", lerr)
		}
		_ = lock.Close()
	})

	// Case D: Armed journal with dead TUN and pre-existing active nft firewall
	// where applyFirewall fails during promotion -> MUST adopt as active=true
	// so traffic blocked by the armed nft table is tracked and disengageable.
	t.Run("armed_dead_tun_apply_firewall_fails_with_preexisting_firewall", func(t *testing.T) {
		stateDir := t.TempDir()
		jPath := filepath.Join(stateDir, killSwitchJournalFilename)
		j := &KillSwitchJournal{
			Version:         killSwitchJournalVersion,
			State:           KillSwitchStateArmed,
			TunName:         "protom-dead0",
			Firewall:        true,
			BypassEndpoints: ep,
		}
		if err := writeKillSwitchJournal(jPath, j); err != nil {
			t.Fatalf("writeKillSwitchJournal: %v", err)
		}

		net := newFakeLinuxKSNet()
		nftActive := true
		b := net.backend()
		baseRun := b.ops.runOutput
		b.ops.enableFirewall = true
		b.ops.checkTunUp = func(string) bool { return false }
		b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
		b.ops.runWithStdin = func(stdin, name string, args ...string) error {
			return errors.New("injected nft promote failure")
		}
		b.ops.runOutput = func(name string, args ...string) (string, error) {
			if strings.HasSuffix(name, "nft") {
				if len(args) >= 1 && args[0] == "delete" {
					nftActive = false
					return "", nil
				}
				if len(args) >= 1 && args[0] == "list" && nftActive {
					return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
				}
				return "", errors.New("No such file or directory")
			}
			return baseRun(name, args...)
		}

		ks := newKillSwitchWithBackend(stateDir, b)
		adopted, err := ks.AdoptOrRecover()
		if err == nil {
			t.Fatal("expected error when applyFirewall fails during armed->active promotion")
		}
		if !adopted || !ks.Active() || !ks.HasFirewallOrRoutes() || !nftActive {
			t.Fatalf("expected adopted=true, active=true, hasState=true, nftActive=true; got adopted=%v active=%v hasState=%v nft=%v",
				adopted, ks.Active(), ks.HasFirewallOrRoutes(), nftActive)
		}
		if err := ks.Disengage(); err != nil {
			t.Fatalf("Disengage after failed armed->active promotion with pre-existing firewall: %v", err)
		}
		if ks.Active() || ks.HasFirewallOrRoutes() || nftActive {
			t.Fatalf("expected clean disengage, got active=%v hasState=%v nft=%v",
				ks.Active(), ks.HasFirewallOrRoutes(), nftActive)
		}
		lock, lerr := acquireFileLock(jPath + ".lock")
		if lerr != nil {
			t.Fatalf("journal lock still held after Disengage: %v", lerr)
		}
		_ = lock.Close()
	})
}

func TestDisengageBlockRollbackFailureKeepsActiveWhileFirewallActive(t *testing.T) {
	stateDir := t.TempDir()
	net := newFakeLinuxKSNet()
	nftActive := false
	failDelAndReadd := false

	b := net.backend()
	baseRun := b.ops.runOutput
	b.ops.enableFirewall = true
	b.ops.lookPath = func(file string) (string, error) { return "/usr/bin/" + file, nil }
	b.ops.runWithStdin = func(stdin, name string, args ...string) error {
		nftActive = true
		return nil
	}
	b.ops.runOutput = func(name string, args ...string) (string, error) {
		if strings.HasSuffix(name, "nft") {
			if len(args) >= 1 && args[0] == "delete" {
				nftActive = false
				return "", nil
			}
			if len(args) >= 1 && args[0] == "list" && nftActive {
				return "table inet protom_killswitch { chain protom_owner_v1 { } chain output { policy drop; } }", nil
			}
			return "", errors.New("No such file or directory")
		}
		cmd := name + " " + strings.Join(args, " ")
		if failDelAndReadd {
			if strings.Contains(cmd, "route del blackhole 0.0.0.0/1") {
				return "", errors.New("injected del failure")
			}
			if strings.Contains(cmd, "route add blackhole 128.0.0.0/1") {
				return "", errors.New("injected rollback add failure")
			}
		}
		return baseRun(name, args...)
	}

	ks := newKillSwitchWithBackend(stateDir, b)
	if err := ks.Engage([]netip.Addr{netip.MustParseAddr("203.0.113.2")}); err != nil {
		t.Fatalf("Engage: %v", err)
	}
	if !ks.Active() || !nftActive {
		t.Fatalf("expected active with nft, got active=%v nft=%v", ks.Active(), nftActive)
	}

	failDelAndReadd = true
	if err := ks.Disengage(); err == nil {
		t.Fatal("expected Disengage error on injected del + rollback add failure")
	}
	// Strict nftables firewall was never removed, so Kill Switch MUST remain active.
	if !ks.Active() || !nftActive {
		t.Fatalf("expected active=true while nft firewall remains active, got active=%v nft=%v", ks.Active(), nftActive)
	}

	failDelAndReadd = false
	if err := ks.Disengage(); err != nil {
		t.Fatalf("retry Disengage: %v", err)
	}
	if ks.Active() || ks.HasFirewallOrRoutes() || nftActive {
		t.Fatalf("expected fully disengaged after retry, got active=%v hasState=%v nft=%v",
			ks.Active(), ks.HasFirewallOrRoutes(), nftActive)
	}
}
