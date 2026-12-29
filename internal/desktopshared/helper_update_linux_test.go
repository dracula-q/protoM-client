//go:build linux && !android

package desktopshared

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

type alwaysActiveKillSwitch struct{}

func (alwaysActiveKillSwitch) Engage([]netip.Addr) error          { return nil }
func (alwaysActiveKillSwitch) UpdateBypassIPs([]netip.Addr) error { return nil }
func (alwaysActiveKillSwitch) Disengage() error                   { return nil }
func (alwaysActiveKillSwitch) Active() bool                       { return true }

func startLiveHelperSocket(t *testing.T, uid int, ks KillSwitchController) (string, func()) {
	t.Helper()
	sock := helperInstalledSocketPath(uid)
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	h := NewTunHelper(nil, ks, nil)
	srv, err := platform.NewIPCServerWithOptions(sock, h.Handle, platform.IPCServerOptions{AllowedUID: &uid})
	if err != nil {
		t.Fatalf("NewIPCServerWithOptions: %v", err)
	}
	done := make(chan struct{}, 1)
	go func() { _ = srv.Serve(); done <- struct{}{} }()
	return sock, func() {
		_ = srv.Close()
		h.Shutdown()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
}

func installTrustedOldHelper(t *testing.T, uid int) string {
	t.Helper()
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	old := []byte("FIX-LINUX-2-OLD-HELPER-BINARY")
	if err := os.WriteFile(helperBinaryPath(), old, 0o755); err != nil {
		t.Fatal(err)
	}
	oldHash, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperTrustPath(uid), []byte(formatTrustRecord(helperTrustRecord{SHA256: oldHash, UID: uid})), 0o644); err != nil {
		t.Fatal(err)
	}
	_, currentHash, err := currentHelperSourceHash()
	if err != nil {
		t.Fatal(err)
	}
	st := inspectHelperTrust(uid, currentHash)
	if !st.Trusted || !st.NeedsUpdate {
		t.Fatalf("precondition: want Trusted&&NeedsUpdate, got %+v", st)
	}
	return currentHash
}

func TestNeedsUpdateWithLiveOldHelperRequestsOneRefresh(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	currentHash := installTrustedOldHelper(t, uid)
	_, stop := startLiveHelperSocket(t, uid, nil)
	defer stop()

	pkexecCalls := 0
	origStart, origLook := startPkexecHelper, lookPathPkexec
	t.Cleanup(func() { startPkexecHelper, lookPathPkexec = origStart, origLook })
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		pkexecCalls++
		if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
			return nil, err
		}
		cmd := exec.Command("/bin/sh", "-c", "exit 0")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ep, err := ensureUnprivilegedTunHelper(ctx)
	if err != nil {
		t.Fatalf("ensureUnprivilegedTunHelper: %v", err)
	}
	if ep != helperInstalledSocketPath(uid) {
		t.Fatalf("endpoint = %q, want installed helper socket", ep)
	}
	if pkexecCalls != 1 {
		t.Fatalf("pkexec calls = %d, want 1 refresh after binary change", pkexecCalls)
	}
	st := inspectHelperTrust(uid, currentHash)
	if !st.Trusted || st.NeedsUpdate {
		t.Fatalf("trust after refresh = %+v, want trusted without NeedsUpdate", st)
	}

	pkexecCalls = 0
	ep, err = ensureUnprivilegedTunHelper(ctx)
	if err != nil {
		t.Fatalf("second ensureUnprivilegedTunHelper: %v", err)
	}
	if pkexecCalls != 0 {
		t.Fatalf("unchanged helper asked for pkexec %d times", pkexecCalls)
	}
	if ep != helperInstalledSocketPath(uid) {
		t.Fatalf("second endpoint = %q", ep)
	}
}

func TestEnsureTunHelperDoesNotKeepStaleHelperWhenUpdatePending(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	installTrustedOldHelper(t, uid)
	sock, stop := startLiveHelperSocket(t, uid, nil)
	defer stop()

	ep, err := EnsureTunHelper(context.Background(), "")
	if err == nil && ep == sock {
		t.Fatal("EnsureTunHelper returned the stale helper while an update was pending")
	}
}

func TestNeedsUpdateKeepsLiveHelperDuringKillSwitch(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	installTrustedOldHelper(t, uid)
	sock, stop := startLiveHelperSocket(t, uid, alwaysActiveKillSwitch{})
	defer stop()

	pkexecCalls := 0
	origStart, origLook := startPkexecHelper, lookPathPkexec
	t.Cleanup(func() { startPkexecHelper, lookPathPkexec = origStart, origLook })
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		pkexecCalls++
		return nil, os.ErrPermission
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ep, err := ensureUnprivilegedTunHelper(ctx)
	if err != nil {
		t.Fatalf("ensureUnprivilegedTunHelper: %v", err)
	}
	if ep != sock {
		t.Fatalf("endpoint = %q, want live helper %q", ep, sock)
	}
	if pkexecCalls != 0 {
		t.Fatalf("pkexec calls = %d, want 0 while Kill Switch is active", pkexecCalls)
	}
}

func TestDeniedPkexecWithLiveOldSocketIsNotSuccess(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	_, stop := startLiveHelperSocket(t, uid, nil)
	defer stop()

	origStart, origLook := startPkexecHelper, lookPathPkexec
	t.Cleanup(func() { startPkexecHelper, lookPathPkexec = origStart, origLook })
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		cmd := exec.Command("/bin/sh", "-c", "exit 126")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ep, err := elevateTunHelperWithPkexec(ctx)
	if err == nil {
		t.Fatalf("denied install returned success with endpoint %q", ep)
	}
	if !errors.Is(err, ErrElevationCancelled) {
		t.Fatalf("denied install error = %v, want ErrElevationCancelled", err)
	}
}

func TestTrustedSystemdDeadSocketFallsBackToPkexec(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	_, currentHash, err := currentHelperSourceHash()
	if err != nil {
		t.Fatal(err)
	}
	st := inspectHelperTrust(uid, currentHash)
	if !st.Trusted || st.NeedsUpdate || !st.Systemd {
		t.Fatalf("precondition: want Trusted&&!NeedsUpdate&&Systemd, got %+v", st)
	}

	pkexecCalls := 0
	origStart, origLook := startPkexecHelper, lookPathPkexec
	t.Cleanup(func() { startPkexecHelper, lookPathPkexec = origStart, origLook })
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		pkexecCalls++
		return nil, os.ErrPermission
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = ensureUnprivilegedTunHelper(ctx)
	if err == nil {
		t.Fatal("dead systemd socket unexpectedly succeeded")
	}
	if pkexecCalls != 1 {
		t.Fatalf("pkexec calls = %d, want 1 fallback after dead socket", pkexecCalls)
	}
}

func TestHelperInstallCopiesAuthorizedExecutableAfterPathSwap(t *testing.T) {
	if os.Getenv("PROTOM_FIX_LINUX_2_CHILD") == "1" {
		t.Skip("child re-invocation happens via TestHelperInstallAuthorizedCopyChild")
	}
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	dir := t.TempDir()
	child := filepath.Join(dir, "protom-desktop")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(child, data, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(child, "-test.run=^TestHelperInstallAuthorizedCopyChild$", "-test.v=true")
	cmd.Env = append(os.Environ(), "PROTOM_FIX_LINUX_2_CHILD=1")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("child run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "AUTHORIZED-COPY-OK") {
		t.Fatalf("authorized copy was not confirmed:\n%s", out.String())
	}
}

func TestHelperInstallAuthorizedCopyChild(t *testing.T) {
	if os.Getenv("PROTOM_FIX_LINUX_2_CHILD") != "1" {
		t.Skip("parent-driven child only")
	}
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(exe) != "protom-desktop" {
		t.Fatalf("child must run as protom-desktop, got %q", exe)
	}
	selfBefore, err := fileSHA256("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe, exe+".orig"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("ATTACKER-SWAPPED-CONTENT"), 0o755); err != nil {
		t.Fatal(err)
	}
	swappedHash, err := fileSHA256(exe)
	if err != nil {
		t.Fatal(err)
	}
	if swappedHash == selfBefore {
		t.Fatal("path swap did not change the user-writable file")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	installedHash, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	selfAfter, err := fileSHA256("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	if selfAfter != selfBefore {
		t.Fatal("/proc/self/exe content changed across the swap")
	}
	if installedHash != selfBefore {
		t.Fatalf("installed hash %s, want authorized executable %s", installedHash, selfBefore)
	}
	if installedHash == swappedHash {
		t.Fatal("installer copied the swapped user-writable file")
	}
	fmt.Println("AUTHORIZED-COPY-OK")
}

func TestHelperInstallCopiesProcSelfExe(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	selfHash, err := fileSHA256("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	installedHash, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	if installedHash != selfHash {
		t.Fatalf("installed helper hash %s, want /proc/self/exe %s", installedHash, selfHash)
	}
}

func TestExplicitHelperEndpointStillPreserved(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "manual.sock")
	ep, err := EnsureTunHelper(context.Background(), " "+explicit+" ")
	if err != nil {
		t.Fatalf("EnsureTunHelper explicit: %v", err)
	}
	if ep != explicit {
		t.Fatalf("explicit endpoint %q was replaced with %q", explicit, ep)
	}
}

func TestWaitPkexecClassifiesRealChildExit(t *testing.T) {
	for _, tc := range []struct{ line, exit, want string }{
		{"error: unknown subcommand _tun-helper-install", "2", "installer subcommand is missing"},
		{"fatal error: sensitive-data", "2", "crashed before startup"},
		{"unrecognized sensitive-data", "2", "exit status 2"},
		{"error: unknown subcommand _tun-helper-install", "126", "126"},
	} {
		cmd := exec.Command("sh", "-c", `printf '%s\n' "$1" >&2; exit "$2"`, "test-child", tc.line, tc.exit)
		cmd.Stderr = &helperStderr{}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := waitPkexecHelperReady(ctx, cmd, filepath.Join(t.TempDir(), "unused.sock"), true)
		cancel()
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "sensitive-data") {
			t.Fatalf("child exit %s: %v; want %q without raw child output", tc.exit, err, tc.want)
		}
		if errors.Is(err, ErrElevationCancelled) != (tc.exit == "126") {
			t.Fatalf("cancel classification for %s: %v", tc.exit, err)
		}
	}
}
