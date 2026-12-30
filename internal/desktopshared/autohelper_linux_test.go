//go:build linux && !android

package desktopshared

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/internal/platform"
)

func TestParsePkexecUIDAndResolveConfig(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		wantID int
		wantOK bool
	}{
		{"1000", 1000, true},
		{" 1042 \n", 1042, true},
		{"", 0, false},
		{"0", 0, false},
		{"-1", 0, false},
		{"root", 0, false},
		{"1000abc", 0, false},
	} {
		got, ok := parsePkexecUID(tc.raw)
		if got != tc.wantID || ok != tc.wantOK {
			t.Errorf("parsePkexecUID(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.wantID, tc.wantOK)
		}
	}

	// Root launched via pkexec for UID 1000 -> AllowedUID=1000, targetUID=1000, 10m idle timeout.
	uid, opts, idleSec := resolveAutoHelperServerConfig(0, "1000")
	if uid != 1000 || opts.AllowedUID == nil || *opts.AllowedUID != 1000 || idleSec != autoHelperElevatedIdleSec {
		t.Fatalf("resolveAutoHelperServerConfig(0, 1000) = (%d, %+v, %d), want (1000, AllowedUID=1000, %d)",
			uid, opts, idleSec, autoHelperElevatedIdleSec)
	}

	// Root without PKEXEC_UID -> targetUID=0, no extra AllowedUID, short idle timeout.
	uid, opts, idleSec = resolveAutoHelperServerConfig(0, "")
	if uid != 0 || opts.AllowedUID != nil || idleSec != autoHelperDirectIdleSec {
		t.Fatalf("resolveAutoHelperServerConfig(0, '') = (%d, %+v, %d), want (0, nil, %d)",
			uid, opts, idleSec, autoHelperDirectIdleSec)
	}

	// Unprivileged process ignores PKEXEC_UID.
	uid, opts, idleSec = resolveAutoHelperServerConfig(1000, "1001")
	if uid != 1000 || opts.AllowedUID != nil || idleSec != autoHelperDirectIdleSec {
		t.Fatalf("resolveAutoHelperServerConfig(1000, 1001) = (%d, %+v, %d), want (1000, nil, %d)",
			uid, opts, idleSec, autoHelperDirectIdleSec)
	}
}

func TestResolveAutoHelperLaunchFlags(t *testing.T) {
	uid := os.Geteuid()
	if uid <= 0 {
		t.Skip("test requires a non-root uid")
	}
	withTempHelperPrefix(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	if _, err := resolveAutoHelperLaunch([]string{"--allow-uid", strconv.Itoa(uid + 1)}, uid, ""); err == nil || !strings.Contains(err.Error(), "different user") {
		t.Fatalf("foreign --allow-uid without root = %v, want refusal", err)
	}

	launch, err := resolveAutoHelperLaunch([]string{"--installed", "--allow-uid", strconv.Itoa(uid)}, 0, strconv.Itoa(uid))
	if err != nil {
		t.Fatalf("installed non-systemd launch: %v", err)
	}
	if launch.endpoint != helperInstalledSocketPath(uid) {
		t.Fatalf("installed endpoint = %q, want %q", launch.endpoint, helperInstalledSocketPath(uid))
	}
	if launch.useSystemd {
		t.Fatal("non-systemd installed launch reported useSystemd")
	}
	if launch.idleLimitSec != 0 {
		t.Fatalf("non-systemd installed idle = %d, want 0", launch.idleLimitSec)
	}
	if launch.opts.AllowedUID == nil || *launch.opts.AllowedUID != uid {
		t.Fatalf("AllowedUID = %v, want %d", launch.opts.AllowedUID, uid)
	}

	launch, err = resolveAutoHelperLaunch([]string{"--systemd", "--installed", "--allow-uid", strconv.Itoa(uid)}, 0, strconv.Itoa(uid))
	if err != nil {
		t.Fatalf("systemd installed launch: %v", err)
	}
	if !launch.useSystemd {
		t.Fatal("systemd flag was not preserved")
	}
	if launch.endpoint != helperInstalledSocketPath(uid) {
		t.Fatalf("systemd endpoint = %q, want %q", launch.endpoint, helperInstalledSocketPath(uid))
	}
	if launch.idleLimitSec != autoHelperElevatedIdleSec {
		t.Fatalf("systemd idle = %d, want %d", launch.idleLimitSec, autoHelperElevatedIdleSec)
	}
}

func TestCanAutoElevateTunHelper(t *testing.T) {
	orig := lookPathPkexec
	t.Cleanup(func() { lookPathPkexec = orig })

	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	if !CanAutoElevateTunHelper() {
		t.Fatal("CanAutoElevateTunHelper() = false when pkexec found, want true")
	}

	lookPathPkexec = func() (string, error) { return "", exec.ErrNotFound }
	if CanAutoElevateTunHelper() {
		t.Fatal("CanAutoElevateTunHelper() = true when pkexec missing, want false")
	}
}

func TestElevateTunHelperWithPkexec_CancelledAndReady(t *testing.T) {
	origLook := lookPathPkexec
	origStart := startPkexecHelper
	origCands := helperCandidateProvider
	// The installed socket is tried before discovered candidates. Isolate both:
	// a real helper may already be running (or socket-activated) on this host.
	origRun := helperRunDir
	helperRunDir = shortHelperTestDir(t)
	t.Cleanup(func() {
		helperRunDir = origRun
		lookPathPkexec = origLook
		startPkexecHelper = origStart
		helperCandidateProvider = origCands
	})

	lookPathPkexec = func() (string, error) { return "/usr/bin/pkexec", nil }
	// Point candidate discovery at an empty temp dir so no real host helper interferes.
	emptySock := filepath.Join(t.TempDir(), "none.sock")
	helperCandidateProvider = func() []string { return []string{emptySock} }

	for _, code := range []string{"126", "127"} {
		t.Run("exit_"+code+"_is_ErrElevationCancelled", func(t *testing.T) {
			startPkexecHelper = func(_, _ string) (*exec.Cmd, error) {
				cmd := exec.Command("/bin/sh", "-c", "exit "+code)
				if err := cmd.Start(); err != nil {
					return nil, err
				}
				return cmd, nil
			}
			_, err := elevateTunHelperWithPkexec(context.Background())
			if !errors.Is(err, ErrElevationCancelled) {
				t.Fatalf("elevateTunHelperWithPkexec exit %s = %v, want errors.Is(_, ErrElevationCancelled)", code, err)
			}
		})
	}

	t.Run("exit_1_not_cancelled", func(t *testing.T) {
		startPkexecHelper = func(_, _ string) (*exec.Cmd, error) {
			cmd := exec.Command("/bin/sh", "-c", "exit 1")
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			return cmd, nil
		}
		_, err := elevateTunHelperWithPkexec(context.Background())
		if err == nil || errors.Is(err, ErrElevationCancelled) {
			t.Fatalf("elevateTunHelperWithPkexec exit 1 = %v, want non-cancelled error", err)
		}
	})

	t.Run("context_cancel_kills_pending_prompt", func(t *testing.T) {
		startPkexecHelper = func(_, _ string) (*exec.Cmd, error) {
			cmd := exec.Command("/bin/sh", "-c", "sleep 30")
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			return cmd, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		_, err := elevateTunHelperWithPkexec(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("elevateTunHelperWithPkexec timeout = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("becomes_ready_with_AllowedUID_socket", func(t *testing.T) {
		sockDir := shortHelperTestDir(t)
		sockPath := filepath.Join(sockDir, "helper.sock")
		helperCandidateProvider = func() []string { return []string{sockPath} }

		myUID := os.Geteuid()
		h := NewTunHelper(nil, nil, nil)
		defer h.Shutdown()
		srv, err := platform.NewIPCServerWithOptions(sockPath, h.Handle, platform.IPCServerOptions{
			AllowedUID: &myUID,
		})
		if err != nil {
			t.Fatalf("NewIPCServerWithOptions: %v", err)
		}
		defer srv.Close()

		startPkexecHelper = func(_, _ string) (*exec.Cmd, error) {
			go func() { _ = srv.Serve() }()
			cmd := exec.Command("/bin/sh", "-c", "exit 0")
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			return cmd, nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		ep, err := elevateTunHelperWithPkexec(ctx)
		if err != nil {
			t.Fatalf("elevateTunHelperWithPkexec ready failed: %v", err)
		}
		if ep != sockPath {
			t.Fatalf("elevateTunHelperWithPkexec endpoint = %q, want %q", ep, sockPath)
		}
	})
}
