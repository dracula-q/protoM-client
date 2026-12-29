//go:build linux && !android

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestIPCServer_TunUpFDPassingEndToEnd(t *testing.T) {
	if !SupportsIPCFDPassing() {
		t.Fatal("expected SupportsIPCFDPassing() == true on Linux")
	}

	// Simulate a kernel TUN device using a packet-preserving AF_UNIX SOCK_DGRAM pair.
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("unix.Socketpair: %v", err)
	}
	kernelFD := fds[1]
	t.Cleanup(func() { _ = unix.Close(kernelFD) })

	var (
		mu         sync.Mutex
		helperDev  TunDevice
		downCalled atomic.Int32
	)

	sockPath := filepath.Join(t.TempDir(), "helper.sock")
	srv, err := NewIPCServer(sockPath, func(ctx context.Context, peer IPCPeer, req IPCRequest) (any, error) {
		switch req.Op {
		case IPCOpTunUp:
			mu.Lock()
			defer mu.Unlock()
			if helperDev != nil {
				return nil, errors.New("already up")
			}
			dev, err := OpenTunFromFD(fds[0], "mock-tun0", 1400, nil)
			if err != nil {
				return nil, err
			}
			helperDev = dev
			provider, ok := dev.(TunFDProvider)
			if !ok {
				return nil, errors.New("device does not implement TunFDProvider")
			}
			dupFD, err := provider.DupFD()
			if err != nil {
				return nil, err
			}
			return IPCResultWithFD{
				Result: map[string]any{
					"active": true,
					"name":   dev.Name(),
					"mtu":    dev.MTU(),
				},
				FD:             dupFD,
				CloseAfterSend: true,
			}, nil

		case IPCOpTunDown:
			downCalled.Add(1)
			mu.Lock()
			dev := helperDev
			helperDev = nil
			mu.Unlock()
			if dev != nil {
				if err := dev.Close(); err != nil {
					return nil, err
				}
			}
			return map[string]any{"active": false}, nil

		case IPCOpPing:
			// Verify server refuses FD attachment on non-tun.up operations.
			pfd, err := unix.Dup(kernelFD)
			if err != nil {
				return nil, err
			}
			return IPCResultWithFD{
				Result:         map[string]string{"pong": "bad"},
				FD:             pfd,
				CloseAfterSend: true,
			}, nil
		default:
			return nil, ErrIPCUnknownOp
		}
	})
	if err != nil {
		t.Fatalf("NewIPCServer: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Non-tun.up FD passing must be rejected by the server.
	pingResp, pingFD, err := CallIPCWithFD(ctx, sockPath, IPCRequest{ID: "p1", Op: IPCOpPing})
	if err != nil {
		t.Fatalf("CallIPCWithFD ping: %v", err)
	}
	if pingResp.OK || pingFD >= 0 {
		t.Fatalf("expected ping FD attachment rejection, got resp=%+v fd=%d", pingResp, pingFD)
	}

	// 2. tun.up returns JSON metadata + live TUN fd over SCM_RIGHTS.
	resp, recvFD, err := CallIPCWithFD(ctx, sockPath, IPCRequest{ID: "u1", Op: IPCOpTunUp})
	if err != nil {
		t.Fatalf("CallIPCWithFD tun.up: %v", err)
	}
	if !resp.OK || recvFD < 0 {
		t.Fatalf("expected ok tun.up with valid fd, got resp=%+v fd=%d", resp, recvFD)
	}
	var meta struct {
		Active bool   `json:"active"`
		Name   string `json:"name"`
		MTU    int    `json:"mtu"`
	}
	if err := json.Unmarshal(resp.Result, &meta); err != nil {
		_ = unix.Close(recvFD)
		t.Fatalf("unmarshal tun.up result: %v", err)
	}
	if !meta.Active || meta.Name != "mock-tun0" || meta.MTU != 1400 {
		_ = unix.Close(recvFD)
		t.Fatalf("unexpected tun.up meta: %+v", meta)
	}

	// Wrap received fd as a client-side TunDevice that invokes tun.down on Close.
	clientDev, err := OpenTunFromFD(recvFD, meta.Name, meta.MTU, func() error {
		dctx, dcancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer dcancel()
		dresp, derr := CallIPC(dctx, sockPath, IPCRequest{ID: "d1", Op: IPCOpTunDown})
		if derr != nil {
			return derr
		}
		if !dresp.OK {
			return errors.New(dresp.Error)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("OpenTunFromFD: %v", err)
	}

	// 3. Verify kernel -> client packet delivery through passed FD.
	wantInbound := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef}
	if _, err := unix.Write(kernelFD, wantInbound); err != nil {
		t.Fatalf("write kernelFD: %v", err)
	}
	buf := make([]byte, 2048)
	n, err := clientDev.ReadPacket(buf)
	if err != nil {
		t.Fatalf("clientDev.ReadPacket: %v", err)
	}
	if string(buf[:n]) != string(wantInbound) {
		t.Fatalf("inbound packet mismatch: got %x, want %x", buf[:n], wantInbound)
	}

	// 4. Verify client -> kernel packet delivery through passed FD.
	wantOutbound := []byte{0x45, 0x00, 0x00, 0x18, 0xca, 0xfe, 0xba, 0xbe}
	if _, err := clientDev.WritePacket(wantOutbound); err != nil {
		t.Fatalf("clientDev.WritePacket: %v", err)
	}
	kn, err := unix.Read(kernelFD, buf)
	if err != nil {
		t.Fatalf("read kernelFD: %v", err)
	}
	if string(buf[:kn]) != string(wantOutbound) {
		t.Fatalf("outbound packet mismatch: got %x, want %x", buf[:kn], wantOutbound)
	}

	// 5. Close tears down helper via tun.down cleanly and exactly once.
	if err := clientDev.Close(); err != nil {
		t.Fatalf("clientDev.Close: %v", err)
	}
	if err := clientDev.Close(); err != nil {
		t.Fatalf("second clientDev.Close: %v", err)
	}
	if downCalled.Load() != 1 {
		t.Fatalf("tun.down called %d times, want 1", downCalled.Load())
	}
}

func TestIPCServer_MultiFDLeaseBindingAndCrashTeardown(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("unix.Socketpair: %v", err)
	}
	kernelFD := fds[1]
	t.Cleanup(func() { _ = unix.Close(kernelFD) })

	teardownCh := make(chan struct{}, 1)
	var (
		mu             sync.Mutex
		helperDev      TunDevice
		stopLeaseWatch func()
		bypassUpdated  atomic.Bool
		killSwitchSet  atomic.Bool
	)

	sockPath := filepath.Join(t.TempDir(), "lease-helper.sock")
	srv, err := NewIPCServer(sockPath, func(ctx context.Context, peer IPCPeer, req IPCRequest) (any, error) {
		switch req.Op {
		case IPCOpTunUp:
			mu.Lock()
			defer mu.Unlock()
			dev, err := OpenTunFromFD(fds[0], "lease-tun0", 1400, nil)
			if err != nil {
				return nil, err
			}
			helperDev = dev
			dupFD, err := dev.(TunFDProvider).DupFD()
			if err != nil {
				return nil, err
			}
			serverLease, clientLease, err := NewLeasePair()
			if err != nil {
				_ = CloseFD(dupFD)
				return nil, err
			}
			stopLeaseWatch = WatchLeaseEOF(serverLease, func() {
				mu.Lock()
				d := helperDev
				helperDev = nil
				mu.Unlock()
				if d != nil {
					_ = d.Close()
				}
				select {
				case teardownCh <- struct{}{}:
				default:
				}
			})
			return IPCResultWithFD{
				Result: map[string]any{
					"active": true,
					"name":   dev.Name(),
					"mtu":    dev.MTU(),
				},
				FDs:            []int{dupFD, clientLease},
				CloseAfterSend: true,
			}, nil

		case IPCOpTunUpdateBypass:
			bypassUpdated.Store(true)
			// Verify FD attachment is rejected on tun.update_bypass too.
			if len(req.Params) > 0 && string(req.Params) == `{"attach_fd":true}` {
				pfd, err := unix.Dup(kernelFD)
				if err != nil {
					return nil, err
				}
				return IPCResultWithFD{
					Result:         map[string]bool{"ok": true},
					FDs:            []int{pfd},
					CloseAfterSend: true,
				}, nil
			}
			return map[string]bool{"updated": true}, nil

		case IPCOpTunKillSwitch:
			killSwitchSet.Store(true)
			return map[string]bool{"engaged": true}, nil

		default:
			return nil, ErrIPCUnknownOp
		}
	})
	if err != nil {
		t.Fatalf("NewIPCServer: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		mu.Lock()
		if stopLeaseWatch != nil {
			stopLeaseWatch()
		}
		if helperDev != nil {
			_ = helperDev.Close()
		}
		mu.Unlock()
		_ = srv.Close()
		<-done
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. New ops work over IPC; FD passing on tun.update_bypass is rejected.
	resp, err := CallIPC(ctx, sockPath, IPCRequest{ID: "b1", Op: IPCOpTunUpdateBypass})
	if err != nil || !resp.OK || !bypassUpdated.Load() {
		t.Fatalf("tun.update_bypass failed: resp=%+v err=%v", resp, err)
	}
	badResp, badFDs, err := CallIPCWithFDs(ctx, sockPath, IPCRequest{
		ID:     "b2",
		Op:     IPCOpTunUpdateBypass,
		Params: json.RawMessage(`{"attach_fd":true}`),
	})
	if err != nil {
		t.Fatalf("CallIPCWithFDs tun.update_bypass: %v", err)
	}
	if badResp.OK || len(badFDs) != 0 {
		t.Fatalf("expected FD attachment rejection on tun.update_bypass, got resp=%+v fds=%v", badResp, badFDs)
	}
	ksResp, err := CallIPC(ctx, sockPath, IPCRequest{ID: "k1", Op: IPCOpTunKillSwitch})
	if err != nil || !ksResp.OK || !killSwitchSet.Load() {
		t.Fatalf("tun.kill_switch failed: resp=%+v err=%v", ksResp, err)
	}

	// 2. tun.up returns BOTH tunFD and leaseFD via CallIPCWithFDs.
	upResp, recvFDs, err := CallIPCWithFDs(ctx, sockPath, IPCRequest{ID: "u1", Op: IPCOpTunUp})
	if err != nil {
		t.Fatalf("CallIPCWithFDs tun.up: %v", err)
	}
	if !upResp.OK || len(recvFDs) != 2 {
		t.Fatalf("expected 2 FDs (tun + lease), got resp=%+v fds=%v", upResp, recvFDs)
	}

	clientDev, err := OpenTunFromFDWithLease(recvFDs[0], recvFDs[1], "lease-tun0", 1400, nil)
	if err != nil {
		t.Fatalf("OpenTunFromFDWithLease: %v", err)
	}

	// Confirm lease hasn't fired prematurely while client holds leaseFD.
	select {
	case <-teardownCh:
		t.Fatal("lease teardown fired while client was still alive")
	case <-time.After(50 * time.Millisecond):
	}

	// Simulate abrupt client exit / SIGKILL: closing clientDev closes leaseFD without calling tun.down.
	if err := clientDev.Close(); err != nil {
		t.Fatalf("clientDev.Close: %v", err)
	}

	select {
	case <-teardownCh:
	case <-time.After(2 * time.Second):
		t.Fatal("helper did not detect lease EOF and tear down TUN")
	}
}

func TestWatchLeaseEOF_StopSuppressesCallback(t *testing.T) {
	srvFD, cliFD, err := NewLeasePair()
	if err != nil {
		t.Fatalf("NewLeasePair: %v", err)
	}
	defer CloseFD(cliFD)

	var fired atomic.Bool
	stop := WatchLeaseEOF(srvFD, func() {
		fired.Store(true)
	})
	stop()
	stop() // idempotent
	_ = CloseFD(cliFD)
	time.Sleep(50 * time.Millisecond)
	if fired.Load() {
		t.Fatal("onClosed fired even though stop() was called first")
	}
}

func TestHelperIPCEndpointForUID_SudoVsGUIPathAgreement(t *testing.T) {
	myUID := os.Geteuid()
	if myUID == 0 {
		t.Skip("test checks non-root UID vs simulated sudo root")
	}

	t.Run("run_user_dir_agreement_when_xdg_unset_in_sudo_vs_set_in_gui", func(t *testing.T) {
		runBase := filepath.Join(t.TempDir(), "run-user")
		tmpBase := filepath.Join(t.TempDir(), "tmp")
		runUserUIDDir := filepath.Join(runBase, strconv.Itoa(myUID))
		if err := os.MkdirAll(runUserUIDDir, 0o700); err != nil {
			t.Fatalf("mkdir runUserUIDDir: %v", err)
		}
		if err := os.MkdirAll(tmpBase, 0o755); err != nil {
			t.Fatalf("mkdir tmpBase: %v", err)
		}

		// Simulate `sudo protom-desktop helper --allow-uid <myUID>`: euid=0, XDG_RUNTIME_DIR="".
		var chownedPath string
		var chownedUID int
		sudoEnv := unixIPCPathEnv{
			runUserBase: runBase,
			tmpDir:      tmpBase,
			xdgRuntime:  "",
			euid:        0,
			chown: func(path string, uid, gid int) error {
				chownedPath = path
				chownedUID = uid
				return nil
			},
		}
		sudoPath, err := defaultHelperIPCEndpointForUIDWith(myUID, sudoEnv)
		if err != nil {
			t.Fatalf("sudo defaultHelperIPCEndpointForUIDWith: %v", err)
		}

		// Simulate unprivileged GUI process running as myUID with XDG_RUNTIME_DIR set.
		guiEnv := unixIPCPathEnv{
			runUserBase: runBase,
			tmpDir:      tmpBase,
			xdgRuntime:  runUserUIDDir,
			euid:        myUID,
			chown:       os.Chown,
		}
		guiPath, err := defaultHelperIPCEndpointForUIDWith(myUID, guiEnv)
		if err != nil {
			t.Fatalf("gui defaultHelperIPCEndpointForUIDWith: %v", err)
		}

		wantPath := filepath.Join(runUserUIDDir, "protom", "helper.sock")
		if sudoPath != wantPath || guiPath != wantPath {
			t.Fatalf("path mismatch: sudo=%q gui=%q want=%q", sudoPath, guiPath, wantPath)
		}
		if chownedPath != filepath.Join(runUserUIDDir, "protom") || chownedUID != myUID {
			t.Fatalf("expected sudo to chown %q to uid %d, got path=%q uid=%d", filepath.Join(runUserUIDDir, "protom"), myUID, chownedPath, chownedUID)
		}
		fi, err := os.Lstat(filepath.Join(runUserUIDDir, "protom"))
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("protom dir perm = %v (err=%v), want 0700", fi.Mode().Perm(), err)
		}

		// Candidates must put the shared canonical path first for both GUI and sudo.
		cands := helperIPCEndpointCandidatesWith(myUID, guiEnv)
		if len(cands) < 2 || cands[0] != wantPath {
			t.Fatalf("candidates = %v, want first=%q", cands, wantPath)
		}
		wantFallback := filepath.Join(tmpBase, fmt.Sprintf("protom-%d", myUID), "helper.sock")
		if cands[1] != wantFallback {
			t.Fatalf("candidates[1] = %q, want %q", cands[1], wantFallback)
		}
	})

	t.Run("tmp_fallback_agreement_when_run_user_missing", func(t *testing.T) {
		runBase := filepath.Join(t.TempDir(), "missing-run-user")
		tmpBase := filepath.Join(t.TempDir(), "tmp")
		if err := os.MkdirAll(tmpBase, 0o755); err != nil {
			t.Fatalf("mkdir tmpBase: %v", err)
		}

		var chownedPath string
		var chownedUID int
		sudoEnv := unixIPCPathEnv{
			runUserBase: runBase,
			tmpDir:      tmpBase,
			xdgRuntime:  "",
			euid:        0,
			chown: func(path string, uid, gid int) error {
				chownedPath = path
				chownedUID = uid
				return nil
			},
		}
		sudoPath, err := defaultHelperIPCEndpointForUIDWith(myUID, sudoEnv)
		if err != nil {
			t.Fatalf("sudo fallback: %v", err)
		}

		guiEnv := unixIPCPathEnv{
			runUserBase: runBase,
			tmpDir:      tmpBase,
			xdgRuntime:  filepath.Join(t.TempDir(), "custom-xdg"),
			euid:        myUID,
			chown:       os.Chown,
		}
		guiPath, err := defaultHelperIPCEndpointForUIDWith(myUID, guiEnv)
		if err != nil {
			t.Fatalf("gui fallback: %v", err)
		}

		wantDir := filepath.Join(tmpBase, fmt.Sprintf("protom-%d", myUID))
		wantPath := filepath.Join(wantDir, "helper.sock")
		if sudoPath != wantPath || guiPath != wantPath {
			t.Fatalf("fallback path mismatch: sudo=%q gui=%q want=%q", sudoPath, guiPath, wantPath)
		}
		if chownedPath != wantDir || chownedUID != myUID {
			t.Fatalf("expected sudo to chown fallback %q to uid %d, got path=%q uid=%d", wantDir, myUID, chownedPath, chownedUID)
		}

		// Candidates for GUI include both /tmp/protom-<uid> AND custom XDG_RUNTIME_DIR.
		cands := helperIPCEndpointCandidatesWith(myUID, guiEnv)
		if len(cands) < 2 || cands[0] != wantPath {
			t.Fatalf("fallback candidates = %v, want first=%q", cands, wantPath)
		}
		wantXDG := filepath.Join(guiEnv.xdgRuntime, "protom", "helper.sock")
		foundXDG := false
		for _, c := range cands {
			if c == wantXDG {
				foundXDG = true
			}
		}
		if !foundXDG {
			t.Fatalf("expected XDG_RUNTIME_DIR candidate %q in %v", wantXDG, cands)
		}
	})

	t.Run("refuses_symlink_in_tmp_and_skips_symlink_run_user", func(t *testing.T) {
		base := t.TempDir()
		runBase := filepath.Join(base, "run-user")
		tmpBase := filepath.Join(base, "tmp")
		decoy := filepath.Join(base, "decoy")
		if err := os.MkdirAll(runBase, 0o755); err != nil {
			t.Fatalf("mkdir runBase: %v", err)
		}
		if err := os.MkdirAll(tmpBase, 0o755); err != nil {
			t.Fatalf("mkdir tmpBase: %v", err)
		}
		if err := os.MkdirAll(decoy, 0o700); err != nil {
			t.Fatalf("mkdir decoy: %v", err)
		}
		// /run/user/<uid> is a symlink -> must NOT be trusted, should fall back to /tmp/protom-<uid>.
		if err := os.Symlink(decoy, filepath.Join(runBase, strconv.Itoa(myUID))); err != nil {
			t.Fatalf("symlink runUser: %v", err)
		}
		env := unixIPCPathEnv{
			runUserBase: runBase,
			tmpDir:      tmpBase,
			euid:        myUID,
			chown:       os.Chown,
		}
		got, err := defaultHelperIPCEndpointForUIDWith(myUID, env)
		if err != nil {
			t.Fatalf("expected fallback when runUser is symlink, got err: %v", err)
		}
		wantFallback := filepath.Join(tmpBase, fmt.Sprintf("protom-%d", myUID), "helper.sock")
		if got != wantFallback {
			t.Fatalf("got %q, want fallback %q", got, wantFallback)
		}

		// Now make /tmp/protom-<uid> itself a symlink -> must refuse with error!
		_ = os.RemoveAll(filepath.Join(tmpBase, fmt.Sprintf("protom-%d", myUID)))
		if err := os.Symlink(decoy, filepath.Join(tmpBase, fmt.Sprintf("protom-%d", myUID))); err != nil {
			t.Fatalf("symlink tmp fallback: %v", err)
		}
		if _, err := defaultHelperIPCEndpointForUIDWith(myUID, env); err == nil {
			t.Fatal("expected error when /tmp/protom-<uid> is a symlink")
		}
	})

	t.Run("exported_env_agreement_with_and_without_xdg_runtime_dir", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		epUnset, err := DefaultHelperIPCEndpointForUID(myUID)
		if err != nil {
			t.Fatalf("DefaultHelperIPCEndpointForUID(unset XDG): %v", err)
		}
		t.Setenv("XDG_RUNTIME_DIR", filepath.Join("/run/user", strconv.Itoa(myUID)))
		epSet, err := DefaultHelperIPCEndpointForUID(myUID)
		if err != nil {
			t.Fatalf("DefaultHelperIPCEndpointForUID(set XDG): %v", err)
		}
		if epUnset != epSet {
			t.Fatalf("exported DefaultHelperIPCEndpointForUID disagreed: unset=%q set=%q", epUnset, epSet)
		}
		cands := HelperIPCEndpointCandidates(myUID)
		wantInstalled := InstalledHelperSocketPath(myUID)
		if len(cands) < 2 || cands[0] != wantInstalled {
			t.Fatalf("HelperIPCEndpointCandidates(%d) = %v, want first=%q", myUID, cands, wantInstalled)
		}
		foundDefault := false
		for _, c := range cands {
			if c == epSet {
				foundDefault = true
			}
		}
		if !foundDefault {
			t.Fatalf("HelperIPCEndpointCandidates(%d) = %v, want manual helper path %q", myUID, cands, epSet)
		}
	})

	t.Run("ensureAllowedSocketParentDir_rejects_symlink_and_ignores_unrelated_dir", func(t *testing.T) {
		base := t.TempDir()
		realDir := filepath.Join(base, "real")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatalf("mkdir real: %v", err)
		}
		symProtom := filepath.Join(base, "protom")
		if err := os.Symlink(realDir, symProtom); err != nil {
			t.Fatalf("symlink protom: %v", err)
		}
		if err := ensureAllowedSocketParentDir(symProtom, 1000, 0, nil); err == nil {
			t.Fatal("expected symlink parent dir to be rejected")
		}
		unrelated := filepath.Join(base, "unrelated")
		if err := os.MkdirAll(unrelated, 0o755); err != nil {
			t.Fatalf("mkdir unrelated: %v", err)
		}
		called := false
		if err := ensureAllowedSocketParentDir(unrelated, 1000, 0, func(string, int, int) error {
			called = true
			return nil
		}); err != nil {
			t.Fatalf("unrelated dir returned error: %v", err)
		}
		if called {
			t.Fatal("chown must not be called for unrelated directory names")
		}
	})

	t.Run("shared_run_protom_is_not_handed_to_one_user", func(t *testing.T) {
		base := t.TempDir()
		shared := filepath.Join(base, "run", "protom")
		if err := os.MkdirAll(shared, 0o700); err != nil {
			t.Fatalf("mkdir shared: %v", err)
		}
		called := false
		if err := ensureAllowedSocketParentDir(shared, 1000, 0, func(string, int, int) error {
			called = true
			return nil
		}); err != nil {
			t.Fatalf("shared dir: %v", err)
		}
		if called {
			t.Fatal("shared /run/protom must not be chowned to a single allowed UID")
		}
		fi, err := os.Lstat(shared)
		if err != nil {
			t.Fatalf("lstat shared: %v", err)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("shared dir perm = %o, want 0755", fi.Mode().Perm())
		}

		perUser := filepath.Join(base, "protom-1000")
		if err := os.MkdirAll(perUser, 0o755); err != nil {
			t.Fatalf("mkdir per-user: %v", err)
		}
		if isSharedMultiUserHelperDir(perUser) {
			t.Fatal("per-UID fallback directory must not be treated as the shared run dir")
		}
		userRuntime := filepath.Join(base, "run", "user", "1000", "protom")
		if isSharedMultiUserHelperDir(userRuntime) {
			t.Fatal("per-user runtime protom dir must not be treated as the shared run dir")
		}
		if !isSharedMultiUserHelperDir(shared) {
			t.Fatal(".../run/protom must be treated as the shared helper directory")
		}

		shortBase, err := os.MkdirTemp("", "pmrp")
		if err != nil {
			t.Fatalf("short temp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(shortBase) })
		bindDir := filepath.Join(shortBase, "run", "protom")
		if err := os.MkdirAll(bindDir, 0o755); err != nil {
			t.Fatalf("mkdir bind dir: %v", err)
		}
		if err := os.Chmod(bindDir, 0o755); err != nil {
			t.Fatalf("chmod bind dir: %v", err)
		}
		sock := filepath.Join(bindDir, "helper-1000.sock")
		uid := os.Geteuid()
		if uid <= 0 {
			return
		}
		ln, err := listenIPCWithOptions(sock, IPCServerOptions{AllowedUID: &uid})
		if err != nil {
			t.Fatalf("listen shared helper socket: %v", err)
		}
		defer ln.Close()
		fi, err = os.Lstat(bindDir)
		if err != nil {
			t.Fatalf("lstat shared after bind: %v", err)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("shared dir perm after bind = %o, want 0755", fi.Mode().Perm())
		}
	})

	t.Run("root_prefers_run_protom_over_tmp_and_resists_tmp_dos", func(t *testing.T) {
		base := t.TempDir()
		runBase := filepath.Join(base, "run")
		runUserBase := filepath.Join(base, "run-user")
		tmpBase := filepath.Join(base, "tmp")
		if err := os.MkdirAll(runBase, 0o755); err != nil {
			t.Fatalf("mkdir runBase: %v", err)
		}
		if err := os.MkdirAll(tmpBase, 0o755); err != nil {
			t.Fatalf("mkdir tmpBase: %v", err)
		}
		// Simulate unprivileged local attacker pre-creating /tmp/protom-0 (DoS attempt).
		attackerTmp := filepath.Join(tmpBase, "protom-0")
		if err := os.MkdirAll(attackerTmp, 0o700); err != nil {
			t.Fatalf("mkdir attackerTmp: %v", err)
		}
		env := unixIPCPathEnv{
			runBase:     runBase,
			runUserBase: runUserBase,
			tmpDir:      tmpBase,
			euid:        0,
			chown:       func(string, int, int) error { return nil },
			statUID: func(fi os.FileInfo) (int, bool) {
				if fi.Name() == "protom-0" {
					return 1000, true // attacker-owned
				}
				return 0, true // root-owned /run and /run/protom
			},
		}

		got, err := defaultHelperIPCEndpointForUIDWith(0, env)
		if err != nil {
			t.Fatalf("defaultHelperIPCEndpointForUIDWith(0): %v", err)
		}
		want := filepath.Join(runBase, "protom", "helper.sock")
		if got != want {
			t.Fatalf("root endpoint = %q, want %q", got, want)
		}
		fi, err := os.Lstat(filepath.Join(runBase, "protom"))
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("/run/protom perm = %v (err=%v), want 0700", fi.Mode().Perm(), err)
		}

		cands := helperIPCEndpointCandidatesWith(0, env)
		if len(cands) == 0 || cands[0] != want {
			t.Fatalf("root candidates = %v, want first=%q", cands, want)
		}
	})

	t.Run("acquireFileLock_refuses_symlink_nofollow", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "victim.txt")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		lockLink := filepath.Join(dir, "killswitch-recovery.json.lock")
		if err := os.Symlink(target, lockLink); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		l, err := acquireFileLock(lockLink)
		if err == nil {
			_ = l.Close()
			t.Fatal("acquireFileLock followed symlink; expected O_NOFOLLOW rejection")
		}
	})
}

func TestOpenTunFromFDWithLease_HelperDeathImmediatelyFailsReadPacket(t *testing.T) {
	tunPair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("socketpair tun: %v", err)
	}
	defer unix.Close(tunPair[1])

	serverLease, clientLease, err := NewLeasePair()
	if err != nil {
		unix.Close(tunPair[0])
		t.Fatalf("NewLeasePair: %v", err)
	}

	var onCloseCalled atomic.Bool
	dev, err := OpenTunFromFDWithLease(tunPair[0], clientLease, "lease-loss0", 1400, func() error {
		onCloseCalled.Store(true)
		return nil
	})
	if err != nil {
		unix.Close(serverLease)
		t.Fatalf("OpenTunFromFDWithLease: %v", err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 2048)
		_, rerr := dev.ReadPacket(buf)
		readErrCh <- rerr
	}()

	time.Sleep(30 * time.Millisecond)
	// Simulate helper SIGTERM/SIGKILL closing its end of the lease socketpair.
	_ = unix.Close(serverLease)

	select {
	case rerr := <-readErrCh:
		if !errors.Is(rerr, ErrHelperDisconnected) {
			t.Fatalf("ReadPacket error = %v, want ErrHelperDisconnected", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadPacket did not unblock promptly after helper lease EOF")
	}

	if err := dev.Close(); err != nil {
		t.Fatalf("dev.Close after peer loss: %v", err)
	}
	if onCloseCalled.Load() {
		t.Fatal("onClose (tun.down) must not be invoked after unexpected helper disconnect")
	}
}
