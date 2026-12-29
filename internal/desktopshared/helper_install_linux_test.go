//go:build linux && !android

package desktopshared

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

// Linux limits filesystem Unix socket names to 107 bytes. t.TempDir embeds
// the entire test name, which leaves no space for sockets in nested build sandboxes.
func shortHelperTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ph")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	absolute, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return absolute
}

func withTempHelperPrefix(t *testing.T) {
	t.Helper()
	base := shortHelperTestDir(t)
	origLib, origSys, origRun := helperLibDir, helperSystemdDir, helperRunDir
	origOwner, origEUID := helperTrustOwner, helperGeteuid
	origSystemd, origSystemctl := helperSystemdPresent, helperRunSystemctl
	origStart := helperStartInstalled
	helperLibDir = filepath.Join(base, "usr", "lib", "protom")
	helperSystemdDir = filepath.Join(base, "etc", "systemd", "system")
	helperRunDir = filepath.Join(base, "run", "protom")
	helperTrustOwner = os.Geteuid()
	helperGeteuid = os.Geteuid
	helperSystemdPresent = func() bool { return true }
	helperRunSystemctl = func(args ...string) error { return nil }
	helperStartInstalled = func(string, int) error { return nil }
	t.Cleanup(func() {
		helperLibDir, helperSystemdDir, helperRunDir = origLib, origSys, origRun
		helperTrustOwner, helperGeteuid = origOwner, origEUID
		helperSystemdPresent, helperRunSystemctl = origSystemd, origSystemctl
		helperStartInstalled = origStart
	})
}

func TestHelperInstallTrustAndUnits(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}

	if err := RunHelperInstall([]string{"--allow-uid", "0"}); err == nil {
		t.Fatal("install accepted uid 0")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}

	src, hash, err := currentHelperSourceHash()
	if err != nil {
		t.Fatalf("currentHelperSourceHash: %v", err)
	}
	st := inspectHelperTrust(uid, hash)
	if !st.Trusted || st.NeedsUpdate {
		t.Fatalf("inspectHelperTrust after install = %+v, want trusted", st)
	}
	if _, err := os.Stat(helperBinaryPath()); err != nil {
		t.Fatalf("protected helper missing: %v", err)
	}
	sockUnit, err := os.ReadFile(helperSocketUnitPath())
	if err != nil {
		t.Fatalf("socket unit: %v", err)
	}
	svcUnit, err := os.ReadFile(helperServiceUnitPath())
	if err != nil {
		t.Fatalf("service unit: %v", err)
	}
	if string(sockUnit) != helperSocketUnitContents() || string(svcUnit) != helperServiceUnitContents() {
		t.Fatal("installed units do not match generated protected units")
	}
	if !containsAll(string(sockUnit), "SocketMode=0600", "ListenStream="+helperRunDir+"/helper-%i.sock") {
		t.Fatalf("socket unit missing narrow permissions:\n%s", sockUnit)
	}
	if !containsAll(string(svcUnit), helperBinaryPath(), "--systemd", "--allow-uid %i") {
		t.Fatalf("service unit does not start the protected helper:\n%s", svcUnit)
	}
	if src == helperBinaryPath() {
		t.Fatal("installer copied onto itself")
	}

	if err := os.Chmod(helperBinaryPath(), 0o777); err != nil {
		t.Fatal(err)
	}
	st = inspectHelperTrust(uid, hash)
	if st.Trusted {
		t.Fatal("world-writable helper remained trusted")
	}
	if err := os.Chmod(helperBinaryPath(), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(helperBinaryPath(), []byte("replaced"), 0o755); err != nil {
		t.Fatal(err)
	}
	st = inspectHelperTrust(uid, hash)
	if st.Trusted {
		t.Fatal("replaced helper remained trusted")
	}

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("reinstall after replacement: %v", err)
	}
	if err := os.WriteFile(helperSocketUnitPath(), []byte("[Socket]\nListenStream=/tmp/evil.sock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st = inspectHelperTrust(uid, hash)
	if st.Trusted {
		t.Fatal("tampered systemd unit remained trusted")
	}

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("reinstall after unit tamper: %v", err)
	}
	if err := RunHelperUninstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperUninstall: %v", err)
	}
	st = inspectHelperTrust(uid, hash)
	if st.Trusted || st.Installed {
		t.Fatalf("trust remained after uninstall: %+v", st)
	}
}

func TestEnsureUnprivilegedUsesTrustedHelperWithoutPkexec(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}

	sock := helperInstalledSocketPath(uid)
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	h := NewTunHelper(nil, nil, nil)
	defer h.Shutdown()
	srv, err := platform.NewIPCServerWithOptions(sock, h.Handle, platform.IPCServerOptions{AllowedUID: &uid})
	if err != nil {
		t.Fatalf("NewIPCServerWithOptions: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Serve() }()

	pkexecCalls := 0
	origStart := startPkexecHelper
	origLook := lookPathPkexec
	t.Cleanup(func() {
		startPkexecHelper = origStart
		lookPathPkexec = origLook
	})
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		pkexecCalls++
		return nil, os.ErrPermission
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ep, err := ensureUnprivilegedTunHelper(ctx)
	if err != nil {
		t.Fatalf("ensureUnprivilegedTunHelper: %v", err)
	}
	if ep != sock {
		t.Fatalf("endpoint = %q, want %q", ep, sock)
	}
	if pkexecCalls != 0 {
		t.Fatalf("pkexec was called %d times for a trusted helper", pkexecCalls)
	}
}

func TestEnsureUnprivilegedReauthsWhenTrustLost(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := os.MkdirAll(helperLibDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperBinaryPath(), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	origStart := startPkexecHelper
	origLook := lookPathPkexec
	origCands := helperCandidateProvider
	t.Cleanup(func() {
		startPkexecHelper = origStart
		lookPathPkexec = origLook
		helperCandidateProvider = origCands
	})
	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	helperCandidateProvider = func() []string { return []string{filepath.Join(t.TempDir(), "none.sock")} }
	called := 0
	startPkexecHelper = func(string, string) (*exec.Cmd, error) {
		called++
		cmd := exec.Command("/bin/sh", "-c", "exit 126")
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}
	_, err := ensureUnprivilegedTunHelper(context.Background())
	if err == nil {
		t.Fatal("expected elevation error after trust loss")
	}
	if called != 1 {
		t.Fatalf("pkexec calls = %d, want 1 after trust loss", called)
	}
}

func TestProtectedPathRejectsSymlink(t *testing.T) {
	withTempHelperPrefix(t)
	if err := os.MkdirAll(helperLibDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "real")
	if err := os.WriteFile(target, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, helperBinaryPath()); err != nil {
		t.Fatal(err)
	}
	if err := protectedPathOK(helperBinaryPath(), false); err == nil {
		t.Fatal("symlink helper path was accepted")
	}
}

func TestHelperInstallRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("test requires a non-root uid")
	}
	origOwner, origEUID := helperTrustOwner, helperGeteuid
	helperTrustOwner = 0
	helperGeteuid = os.Geteuid
	t.Cleanup(func() {
		helperTrustOwner, helperGeteuid = origOwner, origEUID
	})
	uid := strconv.Itoa(os.Geteuid())
	if err := RunHelperInstall([]string{"--allow-uid", uid}); err == nil || !strings.Contains(err.Error(), "requires root") {
		t.Fatalf("RunHelperInstall without root = %v, want requires root", err)
	}
	if err := RunHelperUninstall([]string{"--allow-uid", uid}); err == nil || !strings.Contains(err.Error(), "requires root") {
		t.Fatalf("RunHelperUninstall without root = %v, want requires root", err)
	}
}

func TestHelperInstallRejectsMismatchedPkexecUID(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	t.Setenv("PKEXEC_UID", "1")
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err == nil || !strings.Contains(err.Error(), "PKEXEC_UID") {
		t.Fatalf("RunHelperInstall mismatched PKEXEC_UID = %v", err)
	}
}

func TestFileSHA256CacheInvalidatesOnReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper.bin")
	if err := os.WriteFile(path, []byte("helper-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	first, err := fileSHA256(path)
	if err != nil {
		t.Fatalf("fileSHA256: %v", err)
	}
	again, err := fileSHA256(path)
	if err != nil {
		t.Fatalf("cached fileSHA256: %v", err)
	}
	if first != again {
		t.Fatalf("cached hash %q != %q", again, first)
	}
	if err := os.WriteFile(path, []byte("helper-v2-replaced"), 0o755); err != nil {
		t.Fatal(err)
	}
	replaced, err := fileSHA256(path)
	if err != nil {
		t.Fatalf("fileSHA256 after replace: %v", err)
	}
	if replaced == first {
		t.Fatal("hash cache stayed stale after the helper binary was replaced")
	}
}

func TestInstallUsesUniqueTempNames(t *testing.T) {
	withTempHelperPrefix(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	sharedTmp := helperBinaryPath() + ".tmp"
	if _, err := os.Lstat(sharedTmp); err == nil {
		t.Fatalf("shared temporary name %s was left behind", sharedTmp)
	}
	matches, err := filepath.Glob(filepath.Join(helperLibDir, "*.tmp.*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary install files remained: %v", matches)
	}
}

func TestParseAllowUIDFlag(t *testing.T) {
	uid, err := parseAllowUIDFlag([]string{"--allow-uid", "1000"})
	if err != nil || uid != 1000 {
		t.Fatalf("parseAllowUIDFlag = (%d, %v)", uid, err)
	}
	if _, err := parseAllowUIDFlag([]string{"--allow-uid", "0"}); err == nil {
		t.Fatal("uid 0 accepted")
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}
