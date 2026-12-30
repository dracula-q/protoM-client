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
	autoHelperElevatedIdleSec = 600 // idle helper may exit; systemd socket activation restarts it without a new password
	pkexecReadyTimeout        = 60 * time.Second
	pkexecPollInterval        = 50 * time.Millisecond
)

// Injectable hooks for deterministic unit testing without spawning real pkexec.
var (
	lookPathPkexec = func() (string, error) {
		return exec.LookPath("pkexec")
	}
	startPkexecHelper = func(pkexecPath, exe string) (*exec.Cmd, error) {
		cmd := exec.Command(pkexecPath, exe, HelperInstallCommand, "--allow-uid", strconv.Itoa(os.Geteuid()))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = &helperStderr{}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd, nil
	}
	startPkexecInstalledHelper = func(pkexecPath, helperPath string, uid int) (*exec.Cmd, error) {
		cmd := exec.Command(pkexecPath, helperPath, AutoHelperCommand, "--installed", "--allow-uid", strconv.Itoa(uid))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = &helperStderr{}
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
// reachable. It prefers an already-running helper first; when a protected
// helper is already trusted it starts that helper without a new password
// (systemd socket activation, or a persistent helper without systemd).
// Administrator authorization is requested only to install or refresh the
// protected helper, or when trust/privileges were lost.
func helperNeedsRefreshBeforeUse() bool {
	uid := os.Geteuid()
	if uid <= 0 {
		return false
	}
	_, currentHash, _ := currentHelperSourceHash()
	st := inspectHelperTrust(uid, currentHash)
	return st.Trusted && st.NeedsUpdate && !helperSessionActive(uid)
}

func EnsureTunHelper(ctx context.Context, explicit string) (string, error) {
	if ep := strings.TrimSpace(explicit); ep != "" {
		return ep, nil
	}
	// A live socket must not hide a pending helper update. Probe discovery can
	// also socket-activate the previous binary, so refresh is decided first.
	if !helperNeedsRefreshBeforeUse() {
		if ep, err := ResolveHelperEndpoint(""); err == nil && IsHelperAvailable(ep) {
			return ep, nil
		}
	}
	if !canAutoSpawnHelper() {
		return "", errors.New("TUN auto-helper is disabled in this binary or test process")
	}
	if privErr := platform.CheckLinuxTunPrivileges(); privErr != nil {
		if errors.Is(privErr, platform.ErrTunPermission) {
			return ensureUnprivilegedTunHelper(ctx)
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

func ensureUnprivilegedTunHelper(ctx context.Context) (string, error) {
	uid := os.Geteuid()
	_, currentHash, _ := currentHelperSourceHash()
	st := inspectHelperTrust(uid, currentHash)
	if st.Trusted && st.NeedsUpdate {
		// Keep the live helper only while a TUN session or Kill Switch is active.
		if helperSessionActive(uid) {
			if live, lerr := ResolveHelperEndpoint(""); lerr == nil && IsHelperAvailable(live) {
				return live, nil
			}
		}
	} else if st.Trusted {
		if ep, err := activateTrustedHelper(ctx, uid, st); err == nil {
			return ep, nil
		} else if !st.Systemd && CanAutoElevateTunHelper() {
			return elevateInstalledHelperStart(ctx, uid)
		} else if st.Systemd && CanAutoElevateTunHelper() {
			// Units can remain while the previously enabled socket no longer answers.
			return elevateTunHelperWithPkexec(ctx)
		} else if err != nil {
			return "", err
		}
	}
	if !CanAutoElevateTunHelper() {
		return "", platform.ErrTunPermission
	}
	return elevateTunHelperWithPkexec(ctx)
}

func activateTrustedHelper(ctx context.Context, uid int, st helperTrustStatus) (string, error) {
	ep := st.SocketPath
	if ep == "" {
		ep = helperInstalledSocketPath(uid)
	}
	if probeHelperEndpoint(ep) {
		return ep, nil
	}
	if st.Systemd {
		// Connecting starts the socket-activated helper; wait for tun.status.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if probeHelperEndpoint(ep) {
				return ep, nil
			}
			time.Sleep(pkexecPollInterval)
		}
		return "", errors.New("timeout waiting for systemd-activated TUN helper")
	}
	if waitForHelperEndpoint(ep, 2*time.Second) {
		return ep, nil
	}
	return "", errors.New("installed TUN helper is not running")
}

func elevateInstalledHelperStart(ctx context.Context, uid int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	pkexecPath, err := lookPathPkexec()
	if err != nil || strings.TrimSpace(pkexecPath) == "" {
		return "", platform.ErrTunPermission
	}
	ep := helperInstalledSocketPath(uid)
	cmd, err := startPkexecInstalledHelper(pkexecPath, helperBinaryPath(), uid)
	if err != nil {
		return "", fmt.Errorf("start installed TUN helper: %w", err)
	}
	return waitPkexecHelperReady(ctx, cmd, ep, false)
}

func elevateTunHelperWithPkexec(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	pkexecPath, err := lookPathPkexec()
	if err != nil || strings.TrimSpace(pkexecPath) == "" {
		return "", platform.ErrTunPermission
	}
	exe, err := helperInstallSource()
	if err != nil {
		return "", fmt.Errorf("resolve executable path for TUN helper: %w", err)
	}
	// One-time install copies a root-owned helper and enables on-demand start.
	// Later launches talk to that helper and do not elevate the GUI binary.
	ep := helperInstalledSocketPath(os.Geteuid())
	// The install target is a concrete path. Resolving a second default here
	// would create an unused socket directory; discovery already runs if needed.
	cmd, err := startPkexecHelper(pkexecPath, exe)
	if err != nil {
		return "", fmt.Errorf("start pkexec TUN helper install: %w", err)
	}
	return waitPkexecHelperReady(ctx, cmd, ep, true)
}

func waitForHelperAfterPkexec(ctx context.Context, ep string) (string, error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if IsHelperAvailable(ep) {
			return ep, nil
		}
		if resolved, rerr := ResolveHelperEndpoint(""); rerr == nil && resolved != "" && IsHelperAvailable(resolved) {
			return resolved, nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("TUN helper did not become ready after administrator authorization")
		}
		time.Sleep(pkexecPollInterval)
	}
}

func waitPkexecHelperReady(ctx context.Context, cmd *exec.Cmd, ep string, requireExit bool) (string, error) {
	if cmd == nil {
		return "", errors.New("pkexec helper command is nil")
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
			if err != nil {
				// A live stale helper must not turn a denied or failed install into success.
				cause := classifyPkexecExitError(err)
				if d, ok := cmd.Stderr.(*helperStderr); ok && !errors.Is(cause, ErrElevationCancelled) {
					if reason := d.reason(); reason != "" {
						return "", fmt.Errorf("%w: %s", cause, reason)
					}
				}
				return "", cause
			}
			if requireExit {
				return waitForHelperAfterPkexec(ctx, ep)
			}
			if readyEP, ok := checkReady(); ok {
				return readyEP, nil
			}
			return "", errors.New("elevated TUN helper exited before becoming ready")
		case <-tick.C:
			if requireExit {
				// Install must finish, including a refusal, before any socket is trusted.
				continue
			}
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

type autoHelperLaunch struct {
	targetUID    int
	opts         platform.IPCServerOptions
	idleLimitSec int
	endpoint     string
	useSystemd   bool
}

func resolveAutoHelperLaunch(args []string, euid int, pkexecUID string) (autoHelperLaunch, error) {
	targetUID, ipcOpts, idleLimitSec := resolveAutoHelperServerConfig(euid, pkexecUID)
	if helperHasAllowUID(args) {
		uid, err := parseAllowUIDFlag(args)
		if err != nil {
			return autoHelperLaunch{}, err
		}
		if euid != 0 && uid != euid {
			return autoHelperLaunch{}, errors.New("refusing --allow-uid for a different user without root")
		}
		targetUID = uid
		allowed := uid
		ipcOpts.AllowedUID = &allowed
		idleLimitSec = autoHelperElevatedIdleSec
	}
	installed := helperHasFlag(args, "--installed")
	useSystemd := helperHasFlag(args, "--systemd")
	var ep string
	if installed && targetUID > 0 {
		ep = helperInstalledSocketPath(targetUID)
		if !useSystemd {
			if err := os.MkdirAll(filepath.Dir(ep), 0o755); err != nil {
				return autoHelperLaunch{}, err
			}
			idleLimitSec = 0 // keep the installed helper for this boot without systemd
		}
	} else {
		var err error
		ep, err = platform.DefaultHelperIPCEndpointForUID(targetUID)
		if err != nil {
			return autoHelperLaunch{}, err
		}
	}
	return autoHelperLaunch{
		targetUID:    targetUID,
		opts:         ipcOpts,
		idleLimitSec: idleLimitSec,
		endpoint:     ep,
		useSystemd:   useSystemd,
	}, nil
}

func RunAutoHelper() error {
	args := []string{}
	if len(os.Args) > 2 {
		args = os.Args[2:]
	}
	if err := platform.CheckLinuxTunPrivileges(); err != nil {
		return err
	}
	launch, err := resolveAutoHelperLaunch(args, os.Geteuid(), os.Getenv("PKEXEC_UID"))
	if err != nil {
		return err
	}
	ipcOpts := launch.opts
	idleLimitSec := launch.idleLimitSec
	useSystemd := launch.useSystemd
	ep := launch.endpoint
	if helperHasFlag(args, "--installed") && launch.targetUID > 0 {
		if err := writeInstalledHelperPID(launch.targetUID); err != nil {
			return err
		}
		defer os.Remove(helperInstalledPIDPath(launch.targetUID))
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
	var srv *platform.IPCServer
	if useSystemd {
		srv, err = platform.NewIPCServerFromInherited(ep, h.Handle, ipcOpts)
		platform.UnsetSystemdListenEnv()
	} else {
		srv, err = platform.NewIPCServerWithOptions(ep, h.Handle, ipcOpts)
	}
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
			closing := idleLimitSec > 0 && idle >= idleLimitSec
			h.closingServer = closing
			h.mu.Unlock()
			if closing {
				return nil
			}
		}
	}
}
