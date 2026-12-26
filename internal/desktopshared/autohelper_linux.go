//go:build linux && !android

package desktopshared

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

const (
	autoHelperDirectIdleSec   = 10
	autoHelperElevatedIdleSec = 600 // 10 minutes so user enters Polkit password once per session
	pkexecReadyTimeout        = 60 * time.Second
	pkexecPollInterval        = 50 * time.Millisecond
)

// Injectable hooks for deterministic unit testing without spawning real pkexec.
var (
	lookPathPkexec = func() (string, error) {
		return exec.LookPath("pkexec")
	}
	startPkexecHelper = func(pkexecPath, exe string) (*exec.Cmd, error) {
		cmd := exec.Command(pkexecPath, exe, AutoHelperCommand)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}
)

// CanAutoElevateTunHelper reports whether one-click automatic privilege
// elevation for the Linux TUN helper is available via Polkit (`pkexec`).
func CanAutoElevateTunHelper() bool {
	p, err := lookPathPkexec()
	return err == nil && strings.TrimSpace(p) != ""
}

// parsePkexecUID parses the Polkit PKEXEC_UID environment value into a valid
// non-root Unix UID. Returns (0, false) for empty, root, negative, or invalid values.
func parsePkexecUID(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	u, err := strconv.Atoi(s)
	if err != nil || u <= 0 {
		return 0, false
	}
	return u, true
}

func resolveAutoHelperServerConfig(euid int, pkexecUIDEnv string) (targetUID int, opts platform.IPCServerOptions, idleSec int) {
	targetUID = euid
	idleSec = autoHelperDirectIdleSec
	if euid == 0 {
		if u, ok := parsePkexecUID(pkexecUIDEnv); ok {
			targetUID = u
			allowed := u
			opts.AllowedUID = &allowed
			idleSec = autoHelperElevatedIdleSec
		}
	}
	return targetUID, opts, idleSec
}

func classifyPkexecExitError(err error) error {
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code == 126 || code == 127 {
			return fmt.Errorf("%w (pkexec exit %d)", ErrElevationCancelled, code)
		}
	}
	return fmt.Errorf("elevated TUN helper exited before becoming ready: %w", err)
}

// EnsureTunHelper ensures a privileged Linux TUN helper is listening and
// reachable. It prefers an already-running helper first; when already
// privileged it re-execs `/proc/self/exe _tun-helper` directly; otherwise when
// `pkexec` is available in a registered production binary it triggers a
// one-click Polkit elevation prompt (`pkexec <exe> _tun-helper`).
func EnsureTunHelper(ctx context.Context, explicit string) (string, error) {
	if ep := strings.TrimSpace(explicit); ep != "" {
		return ep, nil
	}
	if ep, err := ResolveHelperEndpoint(""); err == nil && IsHelperAvailable(ep) {
		return ep, nil
	}
	if !canAutoSpawnHelper() {
		return "", errors.New("TUN auto-helper is disabled in this binary or test process")
	}
	if privErr := platform.CheckLinuxTunPrivileges(); privErr != nil {
		if errors.Is(privErr, platform.ErrTunPermission) && CanAutoElevateTunHelper() {
			return elevateTunHelperWithPkexec(ctx)
		}
		return "", privErr
	}
	ep, err := platform.DefaultHelperIPCEndpointForUID(os.Geteuid())
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmd := exec.Command("/proc/self/exe", AutoHelperCommand)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start TUN helper: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timeout.C:
			return "", errors.New("timeout starting TUN helper")
		case err := <-done:
			// A concurrent client may have won the race to bind the socket.
			if IsHelperAvailable(ep) {
				return ep, nil
			}
			return "", fmt.Errorf("TUN helper exited before becoming ready: %v", err)
		case <-tick.C:
			if IsHelperAvailable(ep) {
				return ep, nil
			}
		}
	}
}

func elevateTunHelperWithPkexec(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	pkexecPath, err := lookPathPkexec()
	if err != nil || strings.TrimSpace(pkexecPath) == "" {
		return "", platform.ErrTunPermission
	}
	exe, err := filepath.EvalSymlinks("/proc/self/exe")
	if err != nil || strings.TrimSpace(exe) == "" {
		exe, err = os.Executable()
		if err != nil {
			return "", fmt.Errorf("resolve executable path for TUN helper: %w", err)
		}
	}
	// RunAutoHelper under pkexec reads PKEXEC_UID (= our current euid) and binds
	// the canonical per-UID socket (e.g. /run/user/<uid>/protom/helper.sock)
	// with AllowedUID=<uid> and 0600 permissions owned by <uid>.
	ep, err := platform.DefaultHelperIPCEndpointForUID(os.Geteuid())
	if err != nil {
		return "", err
	}
	cmd, err := startPkexecHelper(pkexecPath, exe)
	if err != nil {
		return "", fmt.Errorf("start pkexec TUN helper: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	checkReady := func() (string, bool) {
		if IsHelperAvailable(ep) {
			return ep, true
		}
		if resolved, rerr := ResolveHelperEndpoint(""); rerr == nil && resolved != "" && resolved != ep && IsHelperAvailable(resolved) {
			return resolved, true
		}
		return "", false
	}

	tick := time.NewTicker(pkexecPollInterval)
	defer tick.Stop()
	timeout := time.NewTimer(pkexecReadyTimeout)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return "", ctx.Err()
		case <-timeout.C:
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return "", errors.New("timeout waiting for administrator authorization to start TUN helper")
		case err := <-done:
			if readyEP, ok := checkReady(); ok {
				return readyEP, nil
			}
			return "", classifyPkexecExitError(err)
		case <-tick.C:
			if readyEP, ok := checkReady(); ok {
				return readyEP, nil
			}
		}
	}
}

// No route changes are permitted in the Linux client process, even if the
// helper goes away between discovery and tun.up.
func OpenStandaloneTun(platform.TunConfig) (platform.TunDevice, error) {
	return nil, errors.New("Linux TUN requires a running protoM helper")
}

func RunAutoHelper() error {
	if err := platform.CheckLinuxTunPrivileges(); err != nil {
		return err
	}
	targetUID, ipcOpts, idleLimitSec := resolveAutoHelperServerConfig(os.Geteuid(), os.Getenv("PKEXEC_UID"))
	ep, err := platform.DefaultHelperIPCEndpointForUID(targetUID)
	if err != nil {
		return err
	}
	ksDir := platform.DefaultRootKillSwitchStateDir()
	if ksDir == "" {
		ksDir = filepath.Dir(ep)
	}
	ks := platform.NewKillSwitch(ksDir)
	if adopted, rerr := ks.AdoptOrRecover(); rerr != nil {
		log.Printf("warn: adopt/recover Kill Switch state: %v", rerr)
	} else if adopted {
		log.Printf("info: adopted active Kill Switch protection from %s", ksDir)
	}
	if rerr := platform.RecoverPlatformTunBypassRoutes(); rerr != nil {
		log.Printf("warn: recover TUN bypass routes: %v", rerr)
	}
	if rerr := platform.RecoverLinuxResolvConf(); rerr != nil {
		log.Printf("warn: recover /etc/resolv.conf: %v", rerr)
	}
	h := NewTunHelper(platform.OpenTun, ks, log.Printf)
	defer h.Shutdown()
	srv, err := platform.NewIPCServerWithOptions(ep, h.Handle, ipcOpts)
	if err != nil {
		return err
	}
	defer srv.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	// Keep the socket available across restarts while the kill switch is active.
	// Stop an unused privileged process after an idle grace period.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	idle := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-done:
			return err
		case <-tick.C:
			h.mu.Lock()
			if h.dev != nil || h.closing != nil || h.retained != nil || h.killSwitch.Active() {
				idle = 0
			} else {
				idle++
			}
			h.closingServer = idle >= idleLimitSec
			h.mu.Unlock()
			if idle >= idleLimitSec {
				return nil
			}
		}
	}
}
