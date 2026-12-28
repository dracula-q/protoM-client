//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	config "github.com/dracula-q/protoM/apis/profile"
)

type bypassTrackingFDDevice struct {
	platform.TunDevice
	mu      sync.Mutex
	updates [][]netip.Addr
}

func (d *bypassTrackingFDDevice) DupFD() (int, error) {
	if p, ok := d.TunDevice.(platform.TunFDProvider); ok {
		return p.DupFD()
	}
	return -1, platform.ErrUnsupported
}

func (d *bypassTrackingFDDevice) UpdateBypassIPs(ips []netip.Addr) error {
	d.mu.Lock()
	d.updates = append(d.updates, slices.Clone(ips))
	d.mu.Unlock()
	return nil
}

func (d *bypassTrackingFDDevice) getUpdates() [][]netip.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([][]netip.Addr, len(d.updates))
	for i, u := range d.updates {
		out[i] = slices.Clone(u)
	}
	return out
}

type mockHelperKillSwitch struct {
	mu          sync.Mutex
	active      bool
	engageCalls int
	disengCalls int
	bypassIPs   []netip.Addr
}

func (m *mockHelperKillSwitch) Engage(ips []netip.Addr) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = true
	m.engageCalls++
	m.bypassIPs = slices.Clone(ips)
	return nil
}

func (m *mockHelperKillSwitch) UpdateBypassIPs(ips []netip.Addr) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bypassIPs = slices.Clone(ips)
	return nil
}

func (m *mockHelperKillSwitch) Disengage() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = false
	m.disengCalls++
	return nil
}

func (m *mockHelperKillSwitch) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

func TestPrivilegedHelperTunDataPathPacketIOAndTeardown(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-hlpfd-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	peerFile := os.NewFile(uintptr(pair[1]), "tun-wire-peer")
	defer peerFile.Close()

	var closeMu sync.Mutex
	helperDevClosed := false
	var trackedDev atomic.Pointer[bypassTrackingFDDevice]

	ready := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var outBuf, errBuf syncBuffer
	runner := &appRunner{
		stdin:      strings.NewReader(""),
		stdout:     &outBuf,
		stderr:     &errBuf,
		onIPCReady: func(ep string) { ready <- ep },
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			base, err := platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, func() error {
				closeMu.Lock()
				helperDevClosed = true
				closeMu.Unlock()
				return nil
			})
			if err != nil {
				return nil, err
			}
			td := &bypassTrackingFDDevice{TunDevice: base}
			trackedDev.Store(td)
			return td, nil
		},
	}

	done := make(chan int, 1)
	go func() {
		done <- runner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-ready

	cfg := platform.DefaultTunConfig()
	cfg.Name = "pmfdtest0"
	cfg.MTU = 1280
	cfg.IPv4CIDR = "198.18.242.1/30"
	cfg.DNSServers = []string{"198.18.242.2"}

	dev, err := openTunViaHelper(context.Background(), hlpSock, cfg)
	if err != nil {
		t.Fatalf("openTunViaHelper: %v", err)
	}
	if dev.Name() != "pmfdtest0" || dev.MTU() != 1280 {
		t.Fatalf("unexpected helper device metadata: name=%q mtu=%d, want mtu=1280", dev.Name(), dev.MTU())
	}

	// Verify dynamic bypass route update over IPC (tun.update_bypass).
	upd, ok := dev.(platform.BypassRouteUpdater)
	if !ok {
		t.Fatalf("expected helper TunDevice to implement BypassRouteUpdater")
	}
	newIPs := []netip.Addr{netip.MustParseAddr("198.51.100.77"), netip.MustParseAddr("203.0.113.88")}
	if err := upd.UpdateBypassIPs(newIPs); err != nil {
		t.Fatalf("UpdateBypassIPs via helper IPC: %v", err)
	}
	gotUpdates := trackedDev.Load().getUpdates()
	if len(gotUpdates) != 1 || !slices.Equal(gotUpdates[0], newIPs) {
		t.Fatalf("helper bypass updates = %v, want [%v]", gotUpdates, newIPs)
	}

	// Verify TX packet written by unprivileged client arrives on the kernel/wire end.
	txPkt := []byte("protom-helper-tx-l3-packet-payload")
	n, err := dev.WritePacket(txPkt)
	if err != nil || n != len(txPkt) {
		t.Fatalf("WritePacket = (%d, %v), want (%d, nil)", n, err, len(txPkt))
	}
	_ = peerFile.SetReadDeadline(time.Now().Add(2 * time.Second))
	gotTx := make([]byte, 256)
	rn, err := peerFile.Read(gotTx)
	if err != nil {
		t.Fatalf("peer read TX packet: %v", err)
	}
	if !bytes.Equal(gotTx[:rn], txPkt) {
		t.Fatalf("TX packet mismatch: got %q, want %q", gotTx[:rn], txPkt)
	}

	// Verify RX packet injected into the kernel/wire end is read by unprivileged client.
	rxPkt := []byte("protom-helper-rx-l3-packet-payload")
	if _, err := peerFile.Write(rxPkt); err != nil {
		t.Fatalf("peer write RX packet: %v", err)
	}
	gotRx := make([]byte, 256)
	rn, err = dev.ReadPacket(gotRx)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if !bytes.Equal(gotRx[:rn], rxPkt) {
		t.Fatalf("RX packet mismatch: got %q, want %q", gotRx[:rn], rxPkt)
	}

	// Close client device -> must trigger tun.down cleanly on the helper.
	if err := dev.Close(); err != nil {
		t.Fatalf("dev.Close(): %v", err)
	}

	closeMu.Lock()
	wasClosed := helperDevClosed
	closeMu.Unlock()
	if !wasClosed {
		t.Fatalf("expected helper TUN device to be closed via tun.down")
	}

	stResp, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
	if err != nil || !stResp.OK {
		t.Fatalf("tun.status after close: err=%v resp=%+v", err, stResp)
	}
	var st helperTunStatus
	if err := json.Unmarshal(stResp.Result, &st); err != nil {
		t.Fatal(err)
	}
	if st.Active {
		t.Fatalf("expected helper tun.status Active=false after close, got %+v", st)
	}

	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("helper exit = %d, want 0 (stderr=%s)", code, errBuf.String())
	}
}

func TestHelperLeaseEOFAndSIGKILLImmediatelyTearsDownTun(t *testing.T) {
	t.Run("closing lease FD without tun.down triggers immediate teardown", func(t *testing.T) {
		ipcDir, err := os.MkdirTemp("", "pm-lease-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(ipcDir)
		hlpSock := filepath.Join(ipcDir, "helper.sock")

		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(pair[1])

		closedCh := make(chan struct{}, 1)
		ready := make(chan string, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var outBuf, errBuf syncBuffer
		runner := &appRunner{
			stdin:      strings.NewReader(""),
			stdout:     &outBuf,
			stderr:     &errBuf,
			onIPCReady: func(ep string) { ready <- ep },
			openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
				return platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, func() error {
					select {
					case closedCh <- struct{}{}:
					default:
					}
					return nil
				})
			},
		}

		done := make(chan int, 1)
		go func() {
			done <- runner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
		}()
		<-ready

		params, _ := json.Marshal(helperTunUpParams{
			Name:       "pmlease0",
			MTU:        1400,
			IPv4CIDR:   "198.18.248.1/30",
			DNSServers: []string{"198.18.248.2"},
		})
		resp, fds, err := platform.CallIPCWithFDs(context.Background(), hlpSock, platform.IPCRequest{
			ID:     "up-lease",
			Op:     platform.IPCOpTunUp,
			Params: params,
		})
		if err != nil || !resp.OK {
			closeRawFDs(fds)
			t.Fatalf("tun.up failed: err=%v resp=%+v", err, resp)
		}
		if len(fds) != 2 {
			closeRawFDs(fds)
			t.Fatalf("expected 2 FDs (tunFD + leaseFD), got %d", len(fds))
		}
		defer platform.CloseFD(fds[0])

		// Simulate client death by closing ONLY the lease FD (no tun.down IPC!).
		_ = platform.CloseFD(fds[1])

		select {
		case <-closedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("helper did NOT tear down TUN immediately after lease FD closed")
		}

		stResp, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
		if err != nil || !stResp.OK {
			t.Fatalf("tun.status: err=%v resp=%+v", err, stResp)
		}
		var st helperTunStatus
		_ = json.Unmarshal(stResp.Result, &st)
		if st.Active {
			t.Fatalf("expected helper inactive after lease EOF, got %+v", st)
		}

		cancel()
		<-done
	})

	t.Run("SIGKILL on child client process immediately tears down helper TUN", func(t *testing.T) {
		ipcDir, err := os.MkdirTemp("", "pm-sigkill-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(ipcDir)
		hlpSock := filepath.Join(ipcDir, "helper.sock")

		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(pair[1])

		closedCh := make(chan struct{}, 1)
		ready := make(chan string, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var outBuf, errBuf syncBuffer
		runner := &appRunner{
			stdin:      strings.NewReader(""),
			stdout:     &outBuf,
			stderr:     &errBuf,
			onIPCReady: func(ep string) { ready <- ep },
			openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
				return platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, func() error {
					select {
					case closedCh <- struct{}{}:
					default:
					}
					return nil
				})
			},
		}

		done := make(chan int, 1)
		go func() {
			done <- runner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
		}()
		<-ready

		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLeaseChildProcess$")
		cmd.Env = append(os.Environ(), "PROTOM_TEST_HELPER_SOCK="+hlpSock)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var childStderr bytes.Buffer
		cmd.Stderr = &childStderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child client: %v", err)
		}

		lineCh := make(chan string, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			if sc.Scan() {
				lineCh <- sc.Text()
			} else {
				lineCh <- ""
			}
		}()

		select {
		case line := <-lineCh:
			if line != "LEASE_READY" {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("unexpected child output %q (stderr=%s)", line, childStderr.String())
			}
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("timed out waiting for child client lease (stderr=%s)", childStderr.String())
		}

		// Verify helper is currently active before SIGKILL.
		stBefore, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
		if err != nil || !stBefore.OK {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("tun.status before SIGKILL: err=%v resp=%+v", err, stBefore)
		}
		var hstBefore helperTunStatus
		_ = json.Unmarshal(stBefore.Result, &hstBefore)
		if !hstBefore.Active {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("expected helper active while child holds lease")
		}

		// Hard-kill the client with SIGKILL (no chance to run defer or send tun.down).
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("SIGKILL child: %v", err)
		}
		_ = cmd.Wait()

		select {
		case <-closedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("helper failed to tear down TUN immediately after client SIGKILL")
		}

		stAfter, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
		if err != nil || !stAfter.OK {
			t.Fatalf("tun.status after SIGKILL: err=%v resp=%+v", err, stAfter)
		}
		var hstAfter helperTunStatus
		_ = json.Unmarshal(stAfter.Result, &hstAfter)
		if hstAfter.Active {
			t.Fatalf("expected helper inactive after client SIGKILL, got %+v", hstAfter)
		}

		cancel()
		<-done
	})
}

// TestHelperLeaseChildProcess is invoked as a subprocess by
// TestHelperLeaseEOFAndSIGKILLImmediatelyTearsDownTun to prove OS SIGKILL teardown.
func TestHelperLeaseChildProcess(t *testing.T) {
	sock := os.Getenv("PROTOM_TEST_HELPER_SOCK")
	if sock == "" {
		return
	}
	cfg := platform.DefaultTunConfig()
	cfg.Name = "pmsigkill0"
	cfg.IPv4CIDR = "198.18.249.1/30"
	cfg.DNSServers = []string{"198.18.249.2"}
	dev, err := openTunViaHelper(context.Background(), sock, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "child openTunViaHelper failed: %v\n", err)
		os.Exit(1)
	}
	defer dev.Close()
	fmt.Println("LEASE_READY")
	time.Sleep(30 * time.Second)
}

func TestPrivilegedHelperKillSwitchIPC(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-hlpks-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")

	ks := &mockHelperKillSwitch{}
	ready := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var outBuf, errBuf syncBuffer
	runner := &appRunner{
		stdin:            strings.NewReader(""),
		stdout:           &outBuf,
		stderr:           &errBuf,
		onIPCReady:       func(ep string) { ready <- ep },
		helperKillSwitch: ks,
	}
	done := make(chan int, 1)
	go func() {
		done <- runner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-ready

	hook := newHelperKillSwitchHook(hlpSock)
	ip1 := []netip.Addr{netip.MustParseAddr("198.51.100.1")}
	if err := hook.Engage(ip1); err != nil {
		t.Fatalf("Engage via helper: %v", err)
	}
	if !ks.Active() {
		t.Fatalf("expected helper kill switch active after Engage")
	}

	ip2 := []netip.Addr{netip.MustParseAddr("203.0.113.2")}
	if err := hook.UpdateBypassIPs(ip2); err != nil {
		t.Fatalf("UpdateBypassIPs via helper: %v", err)
	}
	ks.mu.Lock()
	gotBypass := slices.Clone(ks.bypassIPs)
	ks.mu.Unlock()
	if !slices.Equal(gotBypass, ip2) {
		t.Fatalf("kill switch bypass = %v, want %v", gotBypass, ip2)
	}

	if err := hook.Disengage(); err != nil {
		t.Fatalf("Disengage via helper: %v", err)
	}
	if ks.Active() {
		t.Fatalf("expected helper kill switch inactive after Disengage")
	}

	// Reject unknown fields or bad action.
	badResp, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{
		Op:     platform.IPCOpTunKillSwitch,
		Params: json.RawMessage(`{"action":"invalid"}`),
	})
	if err != nil || badResp.OK {
		t.Fatalf("expected invalid kill_switch action rejection, got err=%v resp=%+v", err, badResp)
	}

	cancel()
	<-done
}

func TestCLIStartTunViaPrivilegedHelperIPC(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-clihlp-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")
	ctlSock := filepath.Join(ipcDir, "ctl.sock")

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	peerFile := os.NewFile(uintptr(pair[1]), "cli-tun-peer")
	defer peerFile.Close()

	var tracked atomic.Pointer[bypassTrackingFDDevice]
	hlpReady := make(chan string, 1)
	hlpCtx, hlpCancel := context.WithCancel(context.Background())
	defer hlpCancel()

	var hlpOut, hlpErr syncBuffer
	hlpRunner := &appRunner{
		stdin:      strings.NewReader(""),
		stdout:     &hlpOut,
		stderr:     &hlpErr,
		onIPCReady: func(ep string) { hlpReady <- ep },
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			base, err := platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, nil)
			if err != nil {
				return nil, err
			}
			td := &bypassTrackingFDDevice{TunDevice: base}
			tracked.Store(td)
			return td, nil
		},
	}
	hlpDone := make(chan int, 1)
	go func() {
		hlpDone <- hlpRunner.run(hlpCtx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-hlpReady

	_, _, _, _, user, sec := makeCanaryCredentials()
	link := config.Link{
		Name:          "hlp-node",
		Server:        "hlp.example.test:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	cfgJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:0","links":[%q]}`, link.String())

	var ipMu sync.Mutex
	curIP := netip.MustParseAddr("203.0.113.10")
	wakeCh := make(chan struct{}, 1)
	var wakeFired atomic.Int32

	startReady := make(chan string, 1)
	var startOut, startErr syncBuffer
	startCtx, startCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer startCancel()

	// Note: openTun is intentionally nil so CLI MUST go through --helper-ipc!
	startRunner := &appRunner{
		stdin:      strings.NewReader(cfgJSON),
		stdout:     &startOut,
		stderr:     &startErr,
		onIPCReady: func(ep string) { startReady <- ep },
		resolveHost: func(_ context.Context, host string) ([]netip.Addr, error) {
			ipMu.Lock()
			defer ipMu.Unlock()
			return []netip.Addr{curIP}, nil
		},
		watchSleepFn: func(wctx context.Context, onResume func()) {
			select {
			case <-wctx.Done():
				return
			case <-wakeCh:
				onResume()
				wakeFired.Add(1)
				<-wctx.Done()
			}
		},
	}
	startDone := make(chan int, 1)
	go func() {
		startDone <- startRunner.run(startCtx, []string{
			"start",
			"--memory-only",
			"--mode", "tun",
			"--helper-ipc", hlpSock,
			"--tun-name", "pmclihlp0",
			"--tun-cidr", "198.18.243.1/30",
			"--tun-dns", "198.18.243.2",
			"--ipc-path", ctlSock,
		})
	}()

	select {
	case <-startReady:
	case code := <-startDone:
		t.Fatalf("start exited prematurely (%d): %s", code, startErr.String())
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for start IPC ready: %s", startErr.String())
	}

	// Verify session is running in TUN mode and helper reports active.
	st := execCLI(context.Background(), nil, "", "status", "--ipc-path", ctlSock)
	if st.code != 0 {
		t.Fatalf("status failed (%d): %s", st.code, st.stderr)
	}
	var snap core.Snapshot
	if err := json.Unmarshal([]byte(st.stdout), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.State != core.StateRunning || snap.Mode != core.ModeTUN {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Simulate sleep/wake with changed server IP -> helper MUST receive tun.update_bypass!
	ipMu.Lock()
	curIP = netip.MustParseAddr("203.0.113.99")
	ipMu.Unlock()
	wakeCh <- struct{}{}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if wakeFired.Load() > 0 {
			if td := tracked.Load(); td != nil {
				updates := td.getUpdates()
				if len(updates) > 0 && slices.Contains(updates[len(updates)-1], netip.MustParseAddr("203.0.113.99")) {
					break
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	updates := tracked.Load().getUpdates()
	if len(updates) == 0 || !slices.Contains(updates[len(updates)-1], netip.MustParseAddr("203.0.113.99")) {
		t.Fatalf("expected sleep/wake recovery to push updated bypass IP via helper IPC, got %v", updates)
	}

	hlpStResp, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
	if err != nil || !hlpStResp.OK {
		t.Fatalf("helper tun.status: err=%v resp=%+v", err, hlpStResp)
	}
	var hst helperTunStatus
	_ = json.Unmarshal(hlpStResp.Result, &hst)
	if !hst.Active || hst.Name != "pmclihlp0" {
		t.Fatalf("expected active helper TUN pmclihlp0, got %+v", hst)
	}

	// Stop session -> helper must tear down TUN via tun.down.
	stopRes := execCLI(context.Background(), nil, "", "stop", "--ipc-path", ctlSock)
	if stopRes.code != 0 {
		t.Fatalf("stop failed (%d): %s", stopRes.code, stopRes.stderr)
	}
	if code := <-startDone; code != 0 {
		t.Fatalf("start exit = %d, want 0 (stderr=%s)", code, startErr.String())
	}

	hlpStAfter, err := platform.CallIPC(context.Background(), hlpSock, platform.IPCRequest{Op: platform.IPCOpTunStatus})
	if err != nil || !hlpStAfter.OK {
		t.Fatalf("helper tun.status after stop: err=%v resp=%+v", err, hlpStAfter)
	}
	var hstAfter helperTunStatus
	_ = json.Unmarshal(hlpStAfter.Result, &hstAfter)
	if hstAfter.Active {
		t.Fatalf("expected helper TUN inactive after stop, got %+v", hstAfter)
	}

	hlpCancel()
	if code := <-hlpDone; code != 0 {
		t.Fatalf("helper exit = %d, want 0", code)
	}
}

type orderedKillSwitch struct {
	mu          sync.Mutex
	active      bool
	engageCalls int
	disengCalls int
	bypassIPs   []netip.Addr
	events      *[]string
	eventsMu    *sync.Mutex
}

func (m *orderedKillSwitch) record(ev string) {
	if m.events != nil && m.eventsMu != nil {
		m.eventsMu.Lock()
		*m.events = append(*m.events, ev)
		m.eventsMu.Unlock()
	}
}

func (m *orderedKillSwitch) Engage(ips []netip.Addr) error {
	m.mu.Lock()
	m.active = true
	m.engageCalls++
	m.bypassIPs = slices.Clone(ips)
	m.mu.Unlock()
	m.record("ks.engage")
	return nil
}

func (m *orderedKillSwitch) UpdateBypassIPs(ips []netip.Addr) error {
	m.mu.Lock()
	m.bypassIPs = slices.Clone(ips)
	m.mu.Unlock()
	return nil
}

func (m *orderedKillSwitch) Disengage() error {
	m.mu.Lock()
	m.active = false
	m.disengCalls++
	m.mu.Unlock()
	m.record("ks.disengage")
	return nil
}

func (m *orderedKillSwitch) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

type egressTrackingFDDevice struct {
	platform.TunDevice
	egress platform.PhysicalEgressInfo
}

func (d *egressTrackingFDDevice) DupFD() (int, error) {
	if p, ok := d.TunDevice.(platform.TunFDProvider); ok {
		return p.DupFD()
	}
	return -1, platform.ErrUnsupported
}

func (d *egressTrackingFDDevice) PhysicalEgress() platform.PhysicalEgressInfo {
	return d.egress
}

// TestHelperKillSwitchSIGKILLOrderingAndLifecycle proves end-to-end under real
// OS SIGKILL that:
//  1. On client SIGKILL with KillSwitch=true, helper calls killSwitch.Engage
//     STRICTLY BEFORE dev.Close() (zero leak window) and keeps Kill Switch active.
//  2. On normal graceful Close()/tun.down with KillSwitch=true, killSwitch.Engage
//     is NOT called.
//  3. Reconnecting via tun.up disengages Kill Switch ONLY AFTER the new TUN opens,
//     and explicit tun.kill_switch(disengage) also clears Kill Switch cleanly.
func TestHelperKillSwitchSIGKILLOrderingAndLifecycle(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-hlpkssig-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")

	var eventsMu sync.Mutex
	var events []string
	recordEvent := func(ev string) {
		eventsMu.Lock()
		events = append(events, ev)
		eventsMu.Unlock()
	}
	resetEvents := func() {
		eventsMu.Lock()
		events = nil
		eventsMu.Unlock()
	}
	getEvents := func() []string {
		eventsMu.Lock()
		defer eventsMu.Unlock()
		return slices.Clone(events)
	}

	ks := &orderedKillSwitch{events: &events, eventsMu: &eventsMu}
	closedCh := make(chan struct{}, 8)
	ready := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var outBuf, errBuf syncBuffer
	var openPeers []*os.File
	var peersMu sync.Mutex
	t.Cleanup(func() {
		peersMu.Lock()
		for _, f := range openPeers {
			_ = f.Close()
		}
		peersMu.Unlock()
	})

	runner := &appRunner{
		stdin:            strings.NewReader(""),
		stdout:           &outBuf,
		stderr:           &errBuf,
		onIPCReady:       func(ep string) { ready <- ep },
		helperKillSwitch: ks,
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			pair, perr := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
			if perr != nil {
				return nil, perr
			}
			peersMu.Lock()
			openPeers = append(openPeers, os.NewFile(uintptr(pair[1]), "ks-peer"))
			peersMu.Unlock()
			recordEvent("tun.open")
			return platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, func() error {
				recordEvent("tun.close")
				select {
				case closedCh <- struct{}{}:
				default:
				}
				return nil
			})
		},
	}

	done := make(chan int, 1)
	go func() {
		done <- runner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-ready

	spawnAndKillChild := func(t *testing.T) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperKillSwitchChildProcess$")
		cmd.Env = append(os.Environ(), "PROTOM_TEST_KS_HELPER_SOCK="+hlpSock)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var childStderr bytes.Buffer
		cmd.Stderr = &childStderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		lineCh := make(chan string, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			if sc.Scan() {
				lineCh <- sc.Text()
			} else {
				lineCh <- ""
			}
		}()
		select {
		case line := <-lineCh:
			if line != "KS_LEASE_READY" {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("unexpected child output %q (stderr=%s)", line, childStderr.String())
			}
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("timed out waiting for child lease (stderr=%s)", childStderr.String())
		}

		// Hard SIGKILL: child cannot run defer or send tun.down.
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("SIGKILL child: %v", err)
		}
		_ = cmd.Wait()

		select {
		case <-closedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("helper failed to close TUN after client SIGKILL")
		}
	}

	// 1. Real SIGKILL with KillSwitch=true -> ks.Engage MUST run STRICTLY BEFORE tun.close!
	resetEvents()
	spawnAndKillChild(t)

	ev := getEvents()
	wantOrder := []string{"tun.open", "ks.engage", "tun.close"}
	if !slices.Equal(ev, wantOrder) {
		t.Fatalf("SIGKILL event ordering = %v, want %v (Kill Switch MUST engage before TUN closes)", ev, wantOrder)
	}
	active, err := callHelperKillSwitchStatus(hlpSock)
	if err != nil || !active {
		t.Fatalf("tun.kill_switch status after SIGKILL = (%v, %v), want (true, nil)", active, err)
	}
	ks.mu.Lock()
	gotBypass := slices.Clone(ks.bypassIPs)
	ks.mu.Unlock()
	if !slices.Contains(gotBypass, netip.MustParseAddr("198.51.100.42")) {
		t.Fatalf("Kill Switch engaged without session bypass IP: got %v", gotBypass)
	}

	// 2. Reconnect (tun.up) while Kill Switch is engaged -> new TUN opens FIRST, THEN Kill Switch disengages!
	resetEvents()
	cfg := platform.DefaultTunConfig()
	cfg.Name = "pmksreconn0"
	cfg.IPv4CIDR = "198.18.250.1/30"
	cfg.DNSServers = []string{"198.18.250.2"}
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("198.51.100.42")}
	dev, err := openTunViaHelperWithOptions(context.Background(), hlpSock, cfg, helperTunOptions{KillSwitch: true})
	if err != nil {
		t.Fatalf("reconnect openTunViaHelperWithOptions: %v", err)
	}
	reconnEv := getEvents()
	wantReconn := []string{"tun.open", "ks.disengage"}
	if !slices.Equal(reconnEv, wantReconn) {
		_ = dev.Close()
		t.Fatalf("reconnect event ordering = %v, want %v (Kill Switch MUST disengage only AFTER new TUN is up)", reconnEv, wantReconn)
	}
	active, err = callHelperKillSwitchStatus(hlpSock)
	if err != nil || active {
		_ = dev.Close()
		t.Fatalf("tun.kill_switch status after reconnect = (%v, %v), want (false, nil)", active, err)
	}

	// 3. Normal graceful Close() (triggers tun.down before closing lease FD) with KillSwitch=true
	//    MUST NOT engage Kill Switch!
	resetEvents()
	if err := dev.Close(); err != nil {
		t.Fatalf("graceful dev.Close(): %v", err)
	}
	select {
	case <-closedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for graceful tun.close")
	}
	graceEv := getEvents()
	if !slices.Equal(graceEv, []string{"tun.close"}) {
		t.Fatalf("graceful disconnect events = %v, want [tun.close] (must NOT engage Kill Switch)", graceEv)
	}
	active, err = callHelperKillSwitchStatus(hlpSock)
	if err != nil || active {
		t.Fatalf("tun.kill_switch status after graceful tun.down = (%v, %v), want (false, nil)", active, err)
	}

	// 4. Crash again and verify explicit tun.kill_switch(disengage) clears Kill Switch cleanly.
	resetEvents()
	spawnAndKillChild(t)
	active, err = callHelperKillSwitchStatus(hlpSock)
	if err != nil || !active {
		t.Fatalf("expected Kill Switch active after second SIGKILL: (%v, %v)", active, err)
	}
	if err := callHelperKillSwitch(hlpSock, "disengage", nil); err != nil {
		t.Fatalf("explicit disengage: %v", err)
	}
	active, err = callHelperKillSwitchStatus(hlpSock)
	if err != nil || active {
		t.Fatalf("expected Kill Switch inactive after explicit disengage: (%v, %v)", active, err)
	}

	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("helper exit = %d, want 0 (stderr=%s)", code, errBuf.String())
	}
}

// TestHelperKillSwitchChildProcess is invoked as a subprocess by
// TestHelperKillSwitchSIGKILLOrderingAndLifecycle.
func TestHelperKillSwitchChildProcess(t *testing.T) {
	sock := os.Getenv("PROTOM_TEST_KS_HELPER_SOCK")
	if sock == "" {
		return
	}
	cfg := platform.DefaultTunConfig()
	cfg.Name = "pmkssig0"
	cfg.IPv4CIDR = "198.18.251.1/30"
	cfg.DNSServers = []string{"198.18.251.2"}
	cfg.BypassIPs = []netip.Addr{netip.MustParseAddr("198.51.100.42")}
	dev, err := openTunViaHelperWithOptions(context.Background(), sock, cfg, helperTunOptions{KillSwitch: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "child openTunViaHelperWithOptions failed: %v\n", err)
		os.Exit(1)
	}
	defer dev.Close()
	fmt.Println("KS_LEASE_READY")
	time.Sleep(30 * time.Second)
}

func TestHelperAndDesktopTunSplitBypassCIDRsAndPhysicalEgress(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-split-egress-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	peerFile := os.NewFile(uintptr(pair[1]), "split-egress-peer")
	defer peerFile.Close()

	wantEgress := platform.PhysicalEgressInfo{
		IPv4Dev:     "eth0",
		IPv6Dev:     "eth0",
		IPv4IfIndex: 7,
		IPv6IfIndex: 7,
	}
	var gotCfgMu sync.Mutex
	var gotCfg platform.TunConfig

	ready := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var outBuf, errBuf syncBuffer
	hlpRunner := &appRunner{
		stdin:      strings.NewReader(""),
		stdout:     &outBuf,
		stderr:     &errBuf,
		onIPCReady: func(ep string) { ready <- ep },
		openTun: func(cfg platform.TunConfig) (platform.TunDevice, error) {
			gotCfgMu.Lock()
			gotCfg = cfg
			gotCfgMu.Unlock()
			base, err := platform.OpenTunFromFD(pair[0], cfg.Name, cfg.MTU, nil)
			if err != nil {
				return nil, err
			}
			return &egressTrackingFDDevice{TunDevice: base, egress: wantEgress}, nil
		},
	}
	done := make(chan int, 1)
	go func() {
		done <- hlpRunner.run(ctx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-ready

	// Verify openTunViaHelperWithOptions sends BypassCIDRs and surfaces PhysicalEgressInfo.
	cfg := platform.DefaultTunConfig()
	cfg.Name = "pmsplit0"
	cfg.IPv4CIDR = "198.18.252.1/30"
	cfg.DNSServers = []string{"198.18.252.2"}
	cfg.BypassCIDRs = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("192.168.50.10/32"),
	}
	dev, err := openTunViaHelperWithOptions(context.Background(), hlpSock, cfg, helperTunOptions{KillSwitch: true})
	if err != nil {
		t.Fatalf("openTunViaHelperWithOptions: %v", err)
	}
	prov, ok := dev.(platform.PhysicalEgressProvider)
	if !ok {
		_ = dev.Close()
		t.Fatalf("expected HelperTunDevice to implement platform.PhysicalEgressProvider")
	}
	gotEg := prov.PhysicalEgress()
	if runtime.GOOS == "linux" && gotEg.Marker == nil {
		t.Fatal("no direct marker")
	}
	gotEg.Marker = nil
	if gotEg != wantEgress {
		_ = dev.Close()
		t.Fatalf("HelperTunDevice.PhysicalEgress() = %+v, want %+v", gotEg, wantEgress)
	}
	gotCfgMu.Lock()
	gotBypassCIDRs := slices.Clone(gotCfg.BypassCIDRs)
	gotCfgMu.Unlock()
	if runtime.GOOS == "linux" {
		if len(gotBypassCIDRs) > 0 || !gotCfg.AllowDirectBypass {
			t.Fatal("unscoped split CIDR under Kill Switch")
		}
	} else if !slices.Equal(gotBypassCIDRs, cfg.BypassCIDRs) {
		_ = dev.Close()
		t.Fatalf("helper TunConfig.BypassCIDRs = %v, want %v", gotBypassCIDRs, cfg.BypassCIDRs)
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("dev.Close(): %v", err)
	}

	// Verify desktopTunHook.Start extracts excluded CIDRs + single IPs into TunConfig.BypassCIDRs.
	var directCfg platform.TunConfig
	pair2, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair2[1])

	hook := &desktopTunHook{
		opts: desktopTunOptions{
			Name: "pmsplit1",
			CIDR: "198.18.253.1/30",
			DNS:  "198.18.253.2",
			OpenTun: func(c platform.TunConfig) (platform.TunDevice, error) {
				directCfg = c
				base, err := platform.OpenTunFromFD(pair2[0], c.Name, c.MTU, nil)
				if err != nil {
					return nil, err
				}
				return &egressTrackingFDDevice{TunDevice: base, egress: wantEgress}, nil
			},
		},
	}
	_, _, _, _, user, sec := makeCanaryCredentials()
	link := config.Link{
		Name:          "split-node",
		Server:        "198.51.100.10:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	cliCfg := &config.Client{Links: []string{link.String()}}
	rt, err := core.BuildRuntime(cliCfg, core.RuntimeOptions{AllowEmptySOCKS5: true})
	if err != nil {
		t.Fatalf("BuildRuntime: %v", err)
	}
	defer rt.Close()

	splitCfg := core.SplitTunnelConfig{
		Mode:  core.SplitTunnelExclude,
		CIDRs: []string{"172.16.0.0/12", "203.0.113.55"},
	}
	matcher, err := core.NewSplitMatcher(splitCfg)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := hook.Start(context.Background(), core.TunStartRequest{
		Config:       cliCfg,
		Servers:      rt.Servers,
		Balancer:     rt.Balancer,
		SplitTunnel:  splitCfg,
		SplitMatcher: matcher,
		HijackDNS:    true,
	})
	if err != nil {
		t.Fatalf("desktopTunHook.Start: %v", err)
	}
	_ = ts.Close()

	wantCIDRs := []netip.Prefix{
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("203.0.113.55/32"),
	}
	if !slices.Equal(directCfg.BypassCIDRs, wantCIDRs) {
		t.Fatalf("desktopTunHook TunConfig.BypassCIDRs = %v, want %v", directCfg.BypassCIDRs, wantCIDRs)
	}

	cancel()
	<-done
}

func TestCLIStartLocalRefusedWhileHelperKillSwitchActive(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-cliksblk-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(ipcDir)
	hlpSock := filepath.Join(ipcDir, "helper.sock")

	var eventsMu sync.Mutex
	var events []string
	ks := &orderedKillSwitch{events: &events, eventsMu: &eventsMu}
	ks.active = true

	ready := make(chan string, 1)
	hCtx, hCancel := context.WithCancel(context.Background())
	defer hCancel()
	var hOut, hErr syncBuffer
	hlpRunner := &appRunner{
		stdin:            strings.NewReader(""),
		stdout:           &hOut,
		stderr:           &hErr,
		onIPCReady:       func(ep string) { ready <- ep },
		helperKillSwitch: ks,
	}
	hDone := make(chan int, 1)
	go func() {
		hDone <- hlpRunner.run(hCtx, []string{"helper", "--ipc-path", hlpSock})
	}()
	<-ready

	_, _, _, _, user, sec := makeCanaryCredentials()
	link := config.Link{
		Name:          "cli-ks-local",
		Server:        "127.0.0.1:443",
		Epoch:         currentEpoch(),
		UserID:        user.ID,
		PSK:           user.PSK,
		DialectSecret: sec,
	}
	cfgJSON := `{"socks5":"127.0.0.1:0","links":["` + link.String() + `"]}`

	var outBuf, errBuf syncBuffer
	cliRunner := &appRunner{
		stdin:  strings.NewReader(cfgJSON),
		stdout: &outBuf,
		stderr: &errBuf,
	}
	ctlSock := filepath.Join(ipcDir, "ctl.sock")
	code := cliRunner.run(context.Background(), []string{
		"start",
		"--memory-only",
		"--mode", "local",
		"--helper-ipc", hlpSock,
		"--ipc-path", ctlSock,
	})
	if code != 1 {
		t.Fatalf("expected start --mode local while helper Kill Switch active to exit 1, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Kill Switch is active") {
		t.Fatalf("expected Kill Switch active error in stderr, got: %s", errBuf.String())
	}

	hCancel()
	<-hDone
}
