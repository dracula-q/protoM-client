//go:build linux && !android

package desktopshared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

const (
	HelperInstallCommand   = "_tun-helper-install"
	HelperUninstallCommand = "_tun-helper-uninstall"

	helperInstallLibDir     = "/usr/lib/protom"
	helperInstallBinaryName = "protom-tun-helper"
	helperInstallSystemdDir = "/etc/systemd/system"
	helperInstallRunDir     = "/run/protom"
	helperSocketUnitName    = "protom-tun-helper@.socket"
	helperServiceUnitName   = "protom-tun-helper@.service"
)

// Injectable install roots and privilege hooks for unprivileged unit tests.
var (
	helperLibDir       = helperInstallLibDir
	helperSystemdDir   = helperInstallSystemdDir
	helperRunDir       = helperInstallRunDir
	helperTrustOwner   = 0
	helperGeteuid      = os.Geteuid
	helperRunSystemctl = func(args ...string) error {
		path, err := exec.LookPath("systemctl")
		if err != nil {
			return err
		}
		cmd := exec.Command(path, args...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		return cmd.Run()
	}
	helperSystemdPresent = func() bool {
		st, err := os.Stat("/run/systemd/system")
		return err == nil && st.IsDir()
	}
	helperStartInstalled = startInstalledHelperProcess
)

type helperTrustRecord struct {
	SHA256 string
	UID    int
}

type helperTrustStatus struct {
	Installed   bool
	Trusted     bool
	NeedsUpdate bool
	Reason      string
	SocketPath  string
	BinaryPath  string
	Hash        string
	Systemd     bool
}

func init() {
	orig := helperCandidateProvider
	helperCandidateProvider = func() []string {
		uid := os.Geteuid()
		installed := helperInstalledSocketPath(uid)
		seen := map[string]bool{}
		var out []string
		add := func(p string) {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				return
			}
			seen[p] = true
			out = append(out, p)
		}
		add(installed)
		for _, ep := range orig() {
			add(ep)
		}
		return out
	}
}

func helperBinaryPath() string {
	return filepath.Join(helperLibDir, helperInstallBinaryName)
}

func helperTrustPath(uid int) string {
	return filepath.Join(helperLibDir, fmt.Sprintf("trust.%d", uid))
}

func helperInstalledSocketPath(uid int) string {
	return filepath.Join(helperRunDir, fmt.Sprintf("helper-%d.sock", uid))
}

func helperInstalledPIDPath(uid int) string {
	return filepath.Join(helperRunDir, fmt.Sprintf("helper-%d.pid", uid))
}

const helperAuthorizedExe = "/proc/self/exe"

// helperAuthorizedCopySource is the already-running authorized executable.
// The installer must open this kernel path and must not resolve it back into a
// user-writable location that can be swapped after Polkit authorization.
func helperAuthorizedCopySource() (string, error) {
	f, err := os.Open(helperAuthorizedExe)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("authorized executable is not a regular file")
	}
	return helperAuthorizedExe, nil
}

// HelperPkexecTarget is the user-side pkexec target. A sibling protom-desktop
// next to the GUI keeps GUI and CLI on the same helper binary.
func HelperPkexecTarget() (string, error) {
	return helperInstallSource()
}

func helperSocketUnitPath() string {
	return filepath.Join(helperSystemdDir, helperSocketUnitName)
}

func helperServiceUnitPath() string {
	return filepath.Join(helperSystemdDir, helperServiceUnitName)
}

type fileHashCacheEntry struct {
	dev   uint64
	ino   uint64
	size  int64
	mtime int64
	sum   string
}

var (
	fileHashCacheMu sync.Mutex
	fileHashCache   = map[string]fileHashCacheEntry{}
)

func fileIdentity(fi os.FileInfo) (fileHashCacheEntry, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fileHashCacheEntry{}, false
	}
	return fileHashCacheEntry{
		dev:   uint64(st.Dev),
		ino:   uint64(st.Ino),
		size:  fi.Size(),
		mtime: st.Mtim.Nano(),
	}, true
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	id, cacheable := fileIdentity(fi)
	if cacheable {
		fileHashCacheMu.Lock()
		if hit, ok := fileHashCache[path]; ok && hit.dev == id.dev && hit.ino == id.ino && hit.size == id.size && hit.mtime == id.mtime && hit.sum != "" {
			sum := hit.sum
			fileHashCacheMu.Unlock()
			return sum, nil
		}
		fileHashCacheMu.Unlock()
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if cacheable {
		id.sum = sum
		fileHashCacheMu.Lock()
		fileHashCache[path] = id
		fileHashCacheMu.Unlock()
	}
	return sum, nil
}

func statOwnerUID(path string) (os.FileInfo, int, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fi, -1, errors.New("stat uid unavailable")
	}
	return fi, int(st.Uid), nil
}

func protectedPathOK(path string, wantDir bool) error {
	fi, uid, err := statOwnerUID(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink", path)
	}
	if wantDir {
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", path)
		}
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if uid != helperTrustOwner {
		return fmt.Errorf("%s owner uid %d, want %d", path, uid, helperTrustOwner)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is group/world writable", path)
	}
	return nil
}

func parseTrustRecord(raw string, uid int) (helperTrustRecord, error) {
	rec := helperTrustRecord{UID: uid}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return rec, fmt.Errorf("invalid trust line %q", line)
		}
		switch strings.TrimSpace(key) {
		case "sha256":
			rec.SHA256 = strings.ToLower(strings.TrimSpace(val))
		case "uid":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return rec, err
			}
			rec.UID = n
		}
	}
	if len(rec.SHA256) != 64 {
		return rec, errors.New("trust record missing sha256")
	}
	if rec.UID != uid {
		return rec, fmt.Errorf("trust uid %d does not match %d", rec.UID, uid)
	}
	return rec, nil
}

func formatTrustRecord(rec helperTrustRecord) string {
	return fmt.Sprintf("# protoM TUN helper trust record\nsha256=%s\nuid=%d\n", rec.SHA256, rec.UID)
}

func helperSocketUnitContents() string {
	return fmt.Sprintf(`[Unit]
Description=protoM TUN helper socket for UID %%i
Documentation=file://%s

[Socket]
ListenStream=%s/helper-%%i.sock
SocketUser=%%i
SocketMode=0600
DirectoryMode=0755
Accept=no
RemoveOnStop=no

[Install]
WantedBy=sockets.target
`, helperBinaryPath(), helperRunDir)
}

func helperServiceUnitContents() string {
	return fmt.Sprintf(`[Unit]
Description=protoM privileged TUN helper for UID %%i
Requires=%s
After=%s

[Service]
Type=simple
ExecStart=%s %s --systemd --installed --allow-uid %%i
User=root
Restart=no
`, helperSocketUnitName, helperSocketUnitName, helperBinaryPath(), AutoHelperCommand)
}

func inspectHelperTrust(uid int, currentHash string) helperTrustStatus {
	st := helperTrustStatus{
		SocketPath: helperInstalledSocketPath(uid),
		BinaryPath: helperBinaryPath(),
		Systemd:    helperSystemdPresent(),
	}
	if uid <= 0 {
		st.Reason = "invalid uid"
		return st
	}
	if err := protectedPathOK(helperLibDir, true); err != nil {
		st.Reason = err.Error()
		return st
	}
	if err := protectedPathOK(helperBinaryPath(), false); err != nil {
		st.Reason = err.Error()
		return st
	}
	if err := protectedPathOK(helperTrustPath(uid), false); err != nil {
		st.Reason = err.Error()
		return st
	}
	raw, err := os.ReadFile(helperTrustPath(uid))
	if err != nil {
		st.Reason = err.Error()
		return st
	}
	rec, err := parseTrustRecord(string(raw), uid)
	if err != nil {
		st.Reason = err.Error()
		return st
	}
	sum, err := fileSHA256(helperBinaryPath())
	if err != nil {
		st.Reason = err.Error()
		return st
	}
	st.Installed = true
	st.Hash = sum
	if sum != rec.SHA256 {
		st.Reason = "installed helper hash does not match trust record"
		return st
	}
	if st.Systemd {
		if err := protectedPathOK(helperSocketUnitPath(), false); err != nil {
			st.Reason = err.Error()
			return st
		}
		if err := protectedPathOK(helperServiceUnitPath(), false); err != nil {
			st.Reason = err.Error()
			return st
		}
		sockUnit, err := os.ReadFile(helperSocketUnitPath())
		if err != nil {
			st.Reason = err.Error()
			return st
		}
		svcUnit, err := os.ReadFile(helperServiceUnitPath())
		if err != nil {
			st.Reason = err.Error()
			return st
		}
		if string(sockUnit) != helperSocketUnitContents() || string(svcUnit) != helperServiceUnitContents() {
			st.Reason = "systemd helper units were replaced"
			return st
		}
	}
	st.Trusted = true
	if currentHash != "" && currentHash != rec.SHA256 {
		st.NeedsUpdate = true
		st.Reason = "client helper binary changed"
	}
	return st
}

func helperInstallSource() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
		exe = resolved
	}
	sibling := filepath.Join(filepath.Dir(exe), "protom-desktop")
	if fi, err := os.Lstat(sibling); err == nil && fi.Mode().IsRegular() {
		if resolved, rerr := filepath.EvalSymlinks(sibling); rerr == nil && resolved != "" {
			return resolved, nil
		}
		return sibling, nil
	}
	return exe, nil
}

func currentHelperSourceHash() (string, string, error) {
	src, err := helperInstallSource()
	if err != nil {
		return "", "", err
	}
	sum, err := fileSHA256(src)
	return src, sum, err
}

func LinuxTunHelperUsable() bool {
	uid := helperGeteuid()
	_, hash, err := currentHelperSourceHash()
	if err != nil {
		hash = ""
	}
	st := inspectHelperTrust(uid, hash)
	if st.Trusted {
		return true
	}
	return CanAutoElevateTunHelper()
}

func parseAllowUIDFlag(args []string) (int, error) {
	uid := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--allow-uid" && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil {
				return 0, fmt.Errorf("invalid --allow-uid")
			}
			uid = n
			i++
		case strings.HasPrefix(a, "--allow-uid="):
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--allow-uid="))
			if err != nil {
				return 0, fmt.Errorf("invalid --allow-uid")
			}
			uid = n
		}
	}
	if uid <= 0 {
		return 0, errors.New("--allow-uid must be a positive user id")
	}
	return uid, nil
}

func helperHasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

func helperHasAllowUID(args []string) bool {
	for _, a := range args {
		if a == "--allow-uid" || strings.HasPrefix(a, "--allow-uid=") {
			return true
		}
	}
	return false
}

func ensureProtectedDir(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("refusing unsafe directory %s", dir)
	}
	if helperGeteuid() == 0 {
		if err := os.Chown(dir, 0, 0); err != nil && helperTrustOwner == 0 {
			return err
		}
	}
	return os.Chmod(dir, mode)
}

func openUniqueInstallTemp(dst string, mode os.FileMode) (*os.File, string, error) {
	for i := 0; i < 16; i++ {
		tmp := fmt.Sprintf("%s.tmp.%d.%d.%d", dst, os.Getpid(), time.Now().UnixNano(), i)
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
		if err == nil {
			return f, tmp, nil
		}
		if !os.IsExist(err) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("could not allocate temporary install file for %s", dst)
}

func atomicInstallFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("source %s is not a regular file", src)
	}
	out, tmp, err := openUniqueInstallTemp(dst, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if helperGeteuid() == 0 {
		if err := os.Chown(tmp, 0, 0); err != nil && helperTrustOwner == 0 {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeProtectedFile(path, contents string, mode os.FileMode) error {
	f, tmp, err := openUniqueInstallTemp(path, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write([]byte(contents)); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if helperGeteuid() == 0 {
		if err := os.Chown(tmp, 0, 0); err != nil && helperTrustOwner == 0 {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func helperTunActive(endpoint string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), helperOpTimeout)
	defer cancel()
	resp, err := platform.CallIPC(ctx, endpoint, platform.IPCRequest{
		ID: "tun-status",
		Op: platform.IPCOpTunStatus,
	})
	if err != nil || !resp.OK {
		return false
	}
	var st HelperTunStatus
	if err := json.Unmarshal(resp.Result, &st); err != nil {
		return false
	}
	return st.Active
}

func helperKillSwitchActive(endpoint string) bool {
	active, err := CallHelperKillSwitchStatus(endpoint)
	return err == nil && active
}

func helperEndpointBusy(endpoint string) bool {
	return helperTunActive(endpoint) || helperKillSwitchActive(endpoint)
}

func helperSessionActive(uid int) bool {
	ep := helperInstalledSocketPath(uid)
	if probeHelperEndpoint(ep) {
		return helperEndpointBusy(ep)
	}
	if resolved, err := ResolveHelperEndpoint(""); err == nil && IsHelperAvailable(resolved) {
		return helperEndpointBusy(resolved)
	}
	return false
}

func writeInstalledHelperPID(uid int) error {
	if uid <= 0 {
		return errors.New("invalid helper uid")
	}
	if err := os.MkdirAll(helperRunDir, 0o755); err != nil {
		return err
	}
	return writeProtectedFile(helperInstalledPIDPath(uid), strconv.Itoa(os.Getpid())+"\n", 0o644)
}

func stopInstalledHelperIfIdle(uid int) error {
	if helperSessionActive(uid) {
		return errors.New("refusing to replace the TUN helper while a session is active")
	}
	raw, err := os.ReadFile(helperInstalledPIDPath(uid))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		_ = os.Remove(helperInstalledPIDPath(uid))
		return nil
	}
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		_ = os.Remove(helperInstalledPIDPath(uid))
		return nil
	}
	if !helperInstalledExeMatches(exe) {
		return nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	_ = proc.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			_ = os.Remove(helperInstalledPIDPath(uid))
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = proc.Kill()
	_ = os.Remove(helperInstalledPIDPath(uid))
	return nil
}

// helperInstalledExeMatches reports whether a /proc/<pid>/exe link belongs to
// the protected helper. After the binary is replaced, Linux appends " (deleted)"
// to the old inode's link; that suffix must not hide the still-running helper.
func helperInstalledExeMatches(exe string) bool {
	exe = strings.TrimSuffix(exe, " (deleted)")
	want := helperBinaryPath()
	if resolved, rerr := filepath.EvalSymlinks(want); rerr == nil && resolved != "" {
		want = resolved
	}
	got := exe
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil && resolved != "" {
		got = resolved
	}
	return got == want || exe == helperBinaryPath() || exe == want
}

func waitForHelperEndpointDown(ep string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !probeHelperEndpoint(ep) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !probeHelperEndpoint(ep)
}

func restartProtectedHelper(uid int) error {
	if helperSessionActive(uid) {
		return errors.New("refusing to replace the TUN helper while a session is active")
	}
	if helperSystemdPresent() {
		svc := fmt.Sprintf("protom-tun-helper@%d.service", uid)
		_ = helperRunSystemctl("try-restart", svc)
		return nil
	}
	return stopInstalledHelperIfIdle(uid)
}

func waitForHelperEndpoint(ep string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if probeHelperEndpoint(ep) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return probeHelperEndpoint(ep)
}

func startInstalledHelperProcess(binary string, uid int) error {
	cmd := exec.Command(binary, AutoHelperCommand, "--installed", "--allow-uid", strconv.Itoa(uid))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func installSystemdUnits(uid int) error {
	if err := ensureProtectedDir(helperSystemdDir, 0o755); err != nil {
		return err
	}
	if err := writeProtectedFile(helperSocketUnitPath(), helperSocketUnitContents(), 0o644); err != nil {
		return err
	}
	if err := writeProtectedFile(helperServiceUnitPath(), helperServiceUnitContents(), 0o644); err != nil {
		return err
	}
	if err := helperRunSystemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	unit := fmt.Sprintf("protom-tun-helper@%d.socket", uid)
	if err := helperRunSystemctl("enable", "--now", unit); err != nil {
		return fmt.Errorf("enable %s: %w", unit, err)
	}
	// If an older helper is still running, restart it onto the replaced binary.
	_ = helperRunSystemctl("try-restart", fmt.Sprintf("protom-tun-helper@%d.service", uid))
	return nil
}

func uninstallSystemdUnits(uid int) error {
	sock := fmt.Sprintf("protom-tun-helper@%d.socket", uid)
	svc := fmt.Sprintf("protom-tun-helper@%d.service", uid)
	_ = helperRunSystemctl("disable", "--now", sock)
	_ = helperRunSystemctl("stop", svc)
	return nil
}

func remainingTrustUIDs(except int) []int {
	entries, err := os.ReadDir(helperLibDir)
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "trust.") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, "trust."))
		if err != nil || n == except {
			continue
		}
		out = append(out, n)
	}
	return out
}

// RunHelperInstall copies the current helper binary into the protected root
// location, records trust for uid, and enables on-demand start. Must run as root.
func RunHelperInstall(args []string) error {
	if helperGeteuid() != 0 && helperTrustOwner == 0 {
		return errors.New("TUN helper install requires root")
	}
	uid, err := parseAllowUIDFlag(args)
	if err != nil {
		return err
	}
	if pk := strings.TrimSpace(os.Getenv("PKEXEC_UID")); pk != "" {
		got, ok := parsePkexecUID(pk)
		if !ok || got != uid {
			return errors.New("PKEXEC_UID does not match --allow-uid")
		}
	}
	if helperSessionActive(uid) {
		// Keep the live TUN session; refresh trust files only after it ends.
		st := inspectHelperTrust(uid, "")
		if st.Trusted && !st.NeedsUpdate {
			return nil
		}
		if st.Installed {
			return errors.New("refusing to replace the TUN helper while a session is active")
		}
	}
	src, err := helperAuthorizedCopySource()
	if err != nil {
		return err
	}
	if err := ensureProtectedDir(helperLibDir, 0o755); err != nil {
		return err
	}
	// Without systemd the installed helper stays up for the boot. Stop it
	// before replacing the protected binary so /proc/<pid>/exe still matches.
	if !helperSystemdPresent() {
		if err := ensureProtectedDir(helperRunDir, 0o755); err != nil {
			return err
		}
		if err := stopInstalledHelperIfIdle(uid); err != nil {
			return err
		}
	}
	if err := atomicInstallFile(src, helperBinaryPath(), 0o755); err != nil {
		return err
	}
	sum, err := fileSHA256(helperBinaryPath())
	if err != nil {
		return err
	}
	if err := writeProtectedFile(helperTrustPath(uid), formatTrustRecord(helperTrustRecord{SHA256: sum, UID: uid}), 0o644); err != nil {
		return err
	}
	if helperSystemdPresent() {
		if err := ensureProtectedDir(helperRunDir, 0o755); err != nil {
			return err
		}
		return installSystemdUnits(uid)
	}
	if err := ensureProtectedDir(helperRunDir, 0o755); err != nil {
		return err
	}
	if err := restartProtectedHelper(uid); err != nil {
		return err
	}
	_ = waitForHelperEndpointDown(helperInstalledSocketPath(uid), 2*time.Second)
	return helperStartInstalled(helperBinaryPath(), uid)
}

// RunHelperUninstall removes this UID's helper authorization and, when no other
// UID remains, the protected helper binary and systemd units.
func RunHelperUninstall(args []string) error {
	if helperGeteuid() != 0 && helperTrustOwner == 0 {
		return errors.New("TUN helper uninstall requires root")
	}
	uid, err := parseAllowUIDFlag(args)
	if err != nil {
		return err
	}
	if pk := strings.TrimSpace(os.Getenv("PKEXEC_UID")); pk != "" {
		got, ok := parsePkexecUID(pk)
		if !ok || got != uid {
			return errors.New("PKEXEC_UID does not match --allow-uid")
		}
	}
	if helperSessionActive(uid) {
		return errors.New("refusing to remove the TUN helper while a session is active")
	}
	if helperSystemdPresent() {
		_ = uninstallSystemdUnits(uid)
	}
	_ = os.Remove(helperTrustPath(uid))
	_ = os.Remove(helperInstalledSocketPath(uid))
	_ = os.Remove(helperInstalledPIDPath(uid))
	if len(remainingTrustUIDs(uid)) == 0 {
		_ = os.Remove(helperBinaryPath())
		_ = os.Remove(helperSocketUnitPath())
		_ = os.Remove(helperServiceUnitPath())
		if helperSystemdPresent() {
			_ = helperRunSystemctl("daemon-reload")
		}
	}
	return nil
}

func runHelperAdminCommand(cmd string, args []string) error {
	switch cmd {
	case HelperInstallCommand:
		return RunHelperInstall(args)
	case HelperUninstallCommand:
		return RunHelperUninstall(args)
	default:
		return platform.ErrUnsupported
	}
}

// HelperInstallStatus returns a short human-readable trust summary for uid.
func HelperInstallStatus(uid int) string {
	_, hash, _ := currentHelperSourceHash()
	st := inspectHelperTrust(uid, hash)
	switch {
	case st.Trusted && st.NeedsUpdate:
		return "installed; client binary changed, update requires administrator authorization"
	case st.Trusted && st.Systemd:
		return "installed; systemd socket activation, no password on later launches"
	case st.Trusted:
		return "installed; persistent helper without systemd"
	case st.Installed:
		return "present but trust lost: " + st.Reason
	default:
		return "not installed"
	}
}
