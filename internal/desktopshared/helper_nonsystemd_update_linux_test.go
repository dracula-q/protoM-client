//go:build linux && !android

package desktopshared

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

func linuxFinalShortRunDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "lf-run")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	orig := helperRunDir
	helperRunDir = dir
	t.Cleanup(func() { helperRunDir = orig })
}

func linuxFinalProcAlive(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	if i := bytes.LastIndexByte(data, ')'); i >= 0 && i+2 < len(data) {
		switch data[i+2] {
		case 'Z', 'X':
			return false
		}
		return true
	}
	return false
}

func linuxFinalWaitDead(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !linuxFinalProcAlive(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !linuxFinalProcAlive(pid)
}

func TestLinuxFinalNonSystemdSleeper(t *testing.T) {
	if os.Getenv("PROTOM_LINUXFINAL_SLEEPER") != "1" {
		t.Skip("child-only sleeper")
	}
	if sock := os.Getenv("PROTOM_LINUXFINAL_SOCK"); sock != "" {
		uid := os.Geteuid()
		h := NewTunHelper(nil, nil, nil)
		srv, err := platform.NewIPCServerWithOptions(sock, h.Handle, platform.IPCServerOptions{AllowedUID: &uid})
		if err != nil {
			fmt.Fprintf(os.Stderr, "ipc %s: %v\n", sock, err)
			os.Exit(2)
		}
		go func() { _ = srv.Serve() }()
		defer srv.Close()
		defer h.Shutdown()
	}
	time.Sleep(60 * time.Second)
}

func linuxFinalStartInstalledSleeper(t *testing.T, uid int, serveSocket bool) *exec.Cmd {
	t.Helper()
	sock := ""
	if serveSocket {
		sock = helperInstalledSocketPath(uid)
		if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	child := exec.Command(helperBinaryPath(), "-test.run=^TestLinuxFinalNonSystemdSleeper$", "-test.timeout=90s")
	child.Env = append(os.Environ(), "PROTOM_LINUXFINAL_SLEEPER=1", "PROTOM_LINUXFINAL_SOCK="+sock)
	if err := child.Start(); err != nil {
		t.Fatalf("start installed sleeper: %v", err)
	}
	go func() { _ = child.Wait() }()
	t.Cleanup(func() {
		if child.Process != nil {
			_ = child.Process.Kill()
		}
	})
	if serveSocket {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if probeHelperEndpoint(sock) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !probeHelperEndpoint(sock) {
			t.Fatalf("sleeper did not serve %s", sock)
		}
	}
	if err := writeProtectedFile(helperInstalledPIDPath(uid), strconv.Itoa(child.Process.Pid)+"\n", 0o644); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", child.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSuffix(exe, " (deleted)") != helperBinaryPath() && exe != helperBinaryPath() {
		t.Fatalf("sleeper exe = %q, want %q", exe, helperBinaryPath())
	}
	return child
}

func TestNonSystemdUpdateStopsOldHelperAndStartsUpdated(t *testing.T) {
	withTempHelperPrefix(t)
	linuxFinalShortRunDir(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	origSystemd := helperSystemdPresent
	helperSystemdPresent = func() bool { return false }
	t.Cleanup(func() { helperSystemdPresent = origSystemd })

	startCalls := 0
	origStart := helperStartInstalled
	helperStartInstalled = func(string, int) error {
		startCalls++
		return nil
	}
	t.Cleanup(func() { helperStartInstalled = origStart })

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("first install: %v", err)
	}
	firstStarts := startCalls
	if firstStarts < 1 {
		t.Fatal("first non-systemd install did not start the helper")
	}

	child := linuxFinalStartInstalledSleeper(t, uid, true)
	oldHash, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("non-systemd update install: %v", err)
	}
	if !linuxFinalWaitDead(child.Process.Pid, 4*time.Second) {
		exeAfter, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", child.Process.Pid))
		t.Fatalf("old idle helper pid %d still running after non-systemd update; exe=%q", child.Process.Pid, exeAfter)
	}
	if startCalls != firstStarts+1 {
		t.Fatalf("updated helper start calls = %d, want %d", startCalls, firstStarts+1)
	}
	if probeHelperEndpoint(helperInstalledSocketPath(uid)) {
		t.Fatal("old helper socket still answered after the idle helper was stopped")
	}
	newHash, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	selfHash, err := fileSHA256("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	if newHash != selfHash {
		t.Fatalf("installed hash %s, want authorized executable %s (previous %s)", newHash, selfHash, oldHash)
	}
	st := inspectHelperTrust(uid, selfHash)
	if !st.Trusted || st.NeedsUpdate || st.Systemd {
		t.Fatalf("trust after non-systemd update = %+v, want trusted non-systemd helper", st)
	}
}

func TestStopInstalledHelperMatchesDeletedExeLink(t *testing.T) {
	withTempHelperPrefix(t)
	linuxFinalShortRunDir(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("RunHelperInstall: %v", err)
	}
	child := linuxFinalStartInstalledSleeper(t, uid, false)
	saved, err := os.ReadFile(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(helperBinaryPath()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(helperBinaryPath(), saved, 0o755) })
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", child.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(exe, " (deleted)") {
		t.Fatalf("exe link after unlink = %q, want deleted suffix", exe)
	}
	if !helperInstalledExeMatches(exe) {
		t.Fatalf("deleted exe link %q was not recognized as the installed helper", exe)
	}
	if err := stopInstalledHelperIfIdle(uid); err != nil {
		t.Fatalf("stopInstalledHelperIfIdle: %v", err)
	}
	if !linuxFinalWaitDead(child.Process.Pid, 4*time.Second) {
		t.Fatal("helper with deleted exe link was not stopped")
	}
}

func TestSystemdUpdateStillUsesTryRestart(t *testing.T) {
	withTempHelperPrefix(t)
	linuxFinalShortRunDir(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	var systemctlCalls []string
	origSystemctl := helperRunSystemctl
	helperRunSystemctl = func(args ...string) error {
		systemctlCalls = append(systemctlCalls, strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { helperRunSystemctl = origSystemctl })

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("first install: %v", err)
	}
	child := linuxFinalStartInstalledSleeper(t, uid, false)
	systemctlCalls = nil
	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("systemd update install: %v", err)
	}
	if !linuxFinalProcAlive(child.Process.Pid) {
		t.Fatal("systemd update stopped the helper through the non-systemd pid path")
	}
	joined := strings.Join(systemctlCalls, "\n")
	wantRestart := fmt.Sprintf("try-restart protom-tun-helper@%d.service", uid)
	if !strings.Contains(joined, wantRestart) {
		t.Fatalf("systemd update did not try-restart the helper service:\n%s", joined)
	}
	if !strings.Contains(joined, "enable --now protom-tun-helper@"+strconv.Itoa(uid)+".socket") {
		t.Fatalf("systemd update did not enable the helper socket:\n%s", joined)
	}
}

func TestNonSystemdUpdateRefusesActiveKillSwitch(t *testing.T) {
	withTempHelperPrefix(t)
	linuxFinalShortRunDir(t)
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	origSystemd := helperSystemdPresent
	helperSystemdPresent = func() bool { return false }
	t.Cleanup(func() { helperSystemdPresent = origSystemd })

	if err := RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)}); err != nil {
		t.Fatalf("first install: %v", err)
	}
	binBefore, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	_, stop := startLiveHelperSocket(t, uid, alwaysActiveKillSwitch{})
	defer stop()
	child := linuxFinalStartInstalledSleeper(t, uid, false)

	_ = RunHelperInstall([]string{"--allow-uid", strconv.Itoa(uid)})
	if !linuxFinalProcAlive(child.Process.Pid) {
		t.Fatal("active Kill Switch helper was stopped during update")
	}
	binAfter, err := fileSHA256(helperBinaryPath())
	if err != nil {
		t.Fatal(err)
	}
	if binAfter != binBefore {
		t.Fatal("protected helper binary changed while Kill Switch was active")
	}
}
