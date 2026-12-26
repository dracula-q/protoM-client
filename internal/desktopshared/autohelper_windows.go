//go:build windows

package desktopshared

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dracula-q/protoM-client/internal/platform"
)

const (
	autoHelperWindowsIdleSec = 600 // 10 minutes so user confirms UAC once per session
	uacReadyTimeout          = 45 * time.Second
	uacPollInterval          = 50 * time.Millisecond
)

// CanAutoElevateTunHelper reports whether one-click automatic privilege
// elevation for the Windows TUN helper is available via UAC (`runas`).
func CanAutoElevateTunHelper() bool { return true }

var shellExecuteRunAs = func(exe, args string) error {
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	argsPtr, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verbPtr, exePtr, argsPtr, nil, windows.SW_HIDE); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return fmt.Errorf("%w: %v", ErrElevationCancelled, err)
		}
		return fmt.Errorf("elevate TUN helper via UAC: %w", err)
	}
	return nil
}

// EnsureTunHelper ensures an elevated Windows TUN helper is listening on the
// authenticated Named Pipe. It prefers an already-running helper first; when
// already elevated it re-execs directly; otherwise in a registered production
// binary it triggers a one-click UAC (`runas`) elevation prompt.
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
	if privErr := platform.CheckWindowsTunPrivileges(); privErr != nil {
		return elevateTunHelperWithUAC(ctx)
	}
	ep, err := platform.DefaultHelperIPCEndpointForUID(0)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable path for TUN helper: %w", err)
	}
	cmd := exec.Command(exe, AutoHelperCommand)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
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
			// A concurrent client may have won the race to bind the named pipe.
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

func elevateTunHelperWithUAC(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ep, err := platform.DefaultHelperIPCEndpointForUID(0)
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable path for TUN helper: %w", err)
	}
	elevDone := make(chan error, 1)
	go func() { elevDone <- shellExecuteRunAs(exe, AutoHelperCommand) }()
	tick := time.NewTicker(uacPollInterval)
	defer tick.Stop()
	timeout := time.NewTimer(uacReadyTimeout)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timeout.C:
			return "", errors.New("timeout waiting for administrator authorization to start TUN helper")
		case err := <-elevDone:
			elevDone = nil
			if err != nil {
				if IsHelperAvailable(ep) {
					return ep, nil
				}
				return "", err
			}
			if IsHelperAvailable(ep) {
				return ep, nil
			}
		case <-tick.C:
			if IsHelperAvailable(ep) {
				return ep, nil
			}
		}
	}
}

// No route changes are permitted in the Windows client process, even if the
// helper goes away between discovery and tun.up.
func OpenStandaloneTun(platform.TunConfig) (platform.TunDevice, error) {
	return nil, errors.New("Windows TUN requires a running protoM helper")
}

func RunAutoHelper() error {
	if err := platform.CheckWindowsTunPrivileges(); err != nil {
		return err
	}
	ep, err := platform.DefaultHelperIPCEndpointForUID(0)
	if err != nil {
		return err
	}
	ksDir := platform.DefaultRootKillSwitchStateDir()
	if ksDir == "" {
		return errors.New("refusing to start elevated TUN helper without a protected Kill Switch state directory")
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
	h := NewTunHelper(platform.OpenTun, ks, log.Printf)
	defer h.Shutdown()
	srv, err := platform.NewIPCServer(ep, h.Handle)
	if err != nil {
		return err
	}
	defer srv.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	// Keep the pipe available across restarts while the kill switch is active.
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
			h.closingServer = idle >= autoHelperWindowsIdleSec
			h.mu.Unlock()
			if idle >= autoHelperWindowsIdleSec {
				return nil
			}
		}
	}
}
