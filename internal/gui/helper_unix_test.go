//go:build unix

package gui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/platform"
	"github.com/dracula-q/protoM-client/internal/settings"
	config "github.com/dracula-q/protoM/apis/profile"
)

type mockGUIHelperServer struct {
	mu            sync.Mutex
	dev           platform.TunDevice
	active        bool
	downCnt       int
	stopLease     func()
	bypassUpdates [][]netip.Addr
	lastUpParams  helperTunUpParams
	egress        platform.PhysicalEgressInfo
	ksActive      bool
	ksBypass      []netip.Addr
}

func startMockGUIHelper(t *testing.T, opener func(name string, mtu int) (platform.TunDevice, error)) (string, *mockGUIHelperServer) {
	t.Helper()
	ipcDir, err := os.MkdirTemp("", "pm-guihlp-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ipcDir) })
	sock := filepath.Join(ipcDir, "helper.sock")

	st := &mockGUIHelperServer{}
	teardown := func() {
		st.mu.Lock()
		dev := st.dev
		stopLease := st.stopLease
		st.dev = nil
		st.active = false
		st.stopLease = nil
		if dev != nil {
			st.downCnt++
		}
		st.mu.Unlock()
		if stopLease != nil {
			stopLease()
		}
		if dev != nil {
			_ = dev.Close()
		}
	}

	srv, err := platform.NewIPCServer(sock, func(_ context.Context, _ platform.IPCPeer, req platform.IPCRequest) (any, error) {
		switch req.Op {
		case platform.IPCOpTunUp:
			var p helperTunUpParams
			if len(req.Params) > 0 {
				if err := json.Unmarshal(req.Params, &p); err != nil {
					return nil, err
				}
			}
			if p.Name == "" {
				p.Name = platform.DefaultTunName
			}
			if p.MTU == 0 {
				p.MTU = platform.DefaultTunMTU
			}
			st.mu.Lock()
			if st.active {
				st.mu.Unlock()
				return nil, errors.New("already active")
			}
			dev, err := opener(p.Name, p.MTU)
			if err != nil {
				st.mu.Unlock()
				return nil, err
			}
			fdProv, ok := dev.(platform.TunFDProvider)
			if !ok {
				st.mu.Unlock()
				_ = dev.Close()
				return nil, errors.New("mock device missing TunFDProvider")
			}
			dupFD, err := fdProv.DupFD()
			if err != nil {
				st.mu.Unlock()
				_ = dev.Close()
				return nil, err
			}
			srvLease, cliLease, err := platform.NewLeasePair()
			if err != nil {
				st.mu.Unlock()
				_ = platform.CloseFD(dupFD)
				_ = dev.Close()
				return nil, err
			}
			st.dev = dev
			st.active = true
			st.lastUpParams = p
			st.stopLease = platform.WatchLeaseEOF(srvLease, teardown)
			eg := st.egress
			fds := []int{dupFD, cliLease}
			if runtime.GOOS == "linux" && p.KillSwitch && (p.AllowDirectBypass || len(p.BypassCIDRs) > 0) {
				fd, stop, err := platform.StartDirectMarker()
				if err != nil {
					st.mu.Unlock()
					return nil, err
				}
				t.Cleanup(stop)
				fds = append(fds, fd)
			}
			st.mu.Unlock()
			return platform.IPCResultWithFD{
				Result: helperTunStatus{
					Active:     true,
					Name:       dev.Name(),
					MTU:        dev.MTU(),
					IPv4CIDR:   p.IPv4CIDR,
					PhysDev4:   eg.IPv4Dev,
					PhysDev6:   eg.IPv6Dev,
					PhysIfIdx4: eg.IPv4IfIndex,
					PhysIfIdx6: eg.IPv6IfIndex,
				},
				FDs:            fds,
				CloseAfterSend: true,
			}, nil
		case platform.IPCOpTunDown:
			teardown()
			return helperTunStatus{Active: false}, nil
		case platform.IPCOpTunStatus:
			st.mu.Lock()
			defer st.mu.Unlock()
			if !st.active || st.dev == nil {
				return helperTunStatus{Active: false}, nil
			}
			return helperTunStatus{Active: true, Name: st.dev.Name(), MTU: st.dev.MTU()}, nil
		case platform.IPCOpTunUpdateBypass:
			var p helperBypassUpdateParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return nil, err
			}
			ips := make([]netip.Addr, 0, len(p.BypassIPs))
			for _, s := range p.BypassIPs {
				ip, err := netip.ParseAddr(s)
				if err != nil {
					return nil, err
				}
				ips = append(ips, ip)
			}
			st.mu.Lock()
			st.bypassUpdates = append(st.bypassUpdates, ips)
			st.mu.Unlock()
			return map[string]any{"updated": true}, nil
		case platform.IPCOpTunKillSwitch:
			var p helperKillSwitchParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return nil, err
			}
			ips := make([]netip.Addr, 0, len(p.BypassIPs))
			for _, s := range p.BypassIPs {
				ip, err := netip.ParseAddr(s)
				if err != nil {
					return nil, err
				}
				ips = append(ips, ip)
			}
			st.mu.Lock()
			switch p.Action {
			case "engage":
				st.ksActive = true
				st.ksBypass = ips
			case "disengage":
				st.ksActive = false
			case "update_bypass":
				st.ksBypass = ips
			}
			act := st.ksActive
			st.mu.Unlock()
			return helperKillSwitchStatus{Active: act}, nil
		default:
			return nil, platform.ErrIPCUnknownOp
		}
	})
	if err != nil {
		t.Fatalf("NewIPCServer: %v", err)
	}
	go srv.Serve()
	t.Cleanup(func() { _ = srv.Close() })
	return sock, st
}

func TestGUIHelperTunDataPathPacketIOAndSessionLifecycle(t *testing.T) {
	t.Run("direct packet IO, bypass update, kill switch, and teardown via openTunViaHelper", func(t *testing.T) {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		peerFile := os.NewFile(uintptr(pair[1]), "gui-wire-peer")
		defer peerFile.Close()

		sock, hst := startMockGUIHelper(t, func(name string, mtu int) (platform.TunDevice, error) {
			return platform.OpenTunFromFD(pair[0], name, mtu, nil)
		})

		if !isHelperAvailable(sock) {
			t.Fatalf("expected mock helper at %s to be detected as available", sock)
		}

		cfg := platform.DefaultTunConfig()
		cfg.Name = "pmguihlp0"
		cfg.IPv4CIDR = "198.18.244.1/30"
		cfg.DNSServers = []string{"198.18.244.2"}

		dev, err := openTunViaHelper(context.Background(), sock, cfg)
		if err != nil {
			t.Fatalf("openTunViaHelper: %v", err)
		}

		upd, ok := dev.(platform.BypassRouteUpdater)
		if !ok {
			t.Fatalf("expected GUI helper TunDevice to implement BypassRouteUpdater")
		}
		newBypass := []netip.Addr{netip.MustParseAddr("198.51.100.55")}
		if err := upd.UpdateBypassIPs(newBypass); err != nil {
			t.Fatalf("UpdateBypassIPs: %v", err)
		}
		hst.mu.Lock()
		gotUpdates := slices.Clone(hst.bypassUpdates)
		hst.mu.Unlock()
		if len(gotUpdates) != 1 || !slices.Equal(gotUpdates[0], newBypass) {
			t.Fatalf("helper bypassUpdates = %v, want [%v]", gotUpdates, newBypass)
		}

		ks := newHelperKillSwitchHook(sock)
		if err := ks.Engage(newBypass); err != nil {
			t.Fatalf("helper KillSwitch Engage: %v", err)
		}
		hst.mu.Lock()
		ksActive := hst.ksActive
		hst.mu.Unlock()
		if !ksActive {
			t.Fatalf("expected helper kill switch active")
		}
		if err := ks.Disengage(); err != nil {
			t.Fatalf("helper KillSwitch Disengage: %v", err)
		}

		tx := []byte("gui-helper-tx-packet")
		if _, err := dev.WritePacket(tx); err != nil {
			t.Fatalf("WritePacket: %v", err)
		}
		_ = peerFile.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 256)
		n, err := peerFile.Read(buf)
		if err != nil || !bytes.Equal(buf[:n], tx) {
			t.Fatalf("peer read TX = (%q, %v), want %q", buf[:n], err, tx)
		}

		rx := []byte("gui-helper-rx-packet")
		if _, err := peerFile.Write(rx); err != nil {
			t.Fatalf("peer write RX: %v", err)
		}
		n, err = dev.ReadPacket(buf)
		if err != nil || !bytes.Equal(buf[:n], rx) {
			t.Fatalf("ReadPacket RX = (%q, %v), want %q", buf[:n], err, rx)
		}

		if err := dev.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		hst.mu.Lock()
		active, downs := hst.active, hst.downCnt
		hst.mu.Unlock()
		if active || downs != 1 {
			t.Fatalf("after Close: active=%v downCnt=%d, want false, 1", active, downs)
		}
	})

	t.Run("LiveBackend StartSession TUN via HelperIPCPath and RefreshNetwork", func(t *testing.T) {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		peerFile := os.NewFile(uintptr(pair[1]), "gui-backend-peer")
		defer peerFile.Close()

		sock, hst := startMockGUIHelper(t, func(name string, mtu int) (platform.TunDevice, error) {
			return platform.OpenTunFromFD(pair[0], name, mtu, nil)
		})

		var uid [8]byte
		var psk, sec [32]byte
		l1 := config.Link{
			Name:          "hlp-edge",
			Server:        "hlp-edge.example.test:443",
			Epoch:         time.Now().UTC().Format("2006-01"),
			UserID:        uid,
			PSK:           psk,
			DialectSecret: sec,
		}
		raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)

		var ipMu sync.Mutex
		curIP := netip.MustParseAddr("198.51.100.10")

		// OpenTun is nil -> LiveBackend MUST connect via HelperIPCPath!
		lb, err := NewLiveBackend(LiveBackendOptions{
			MemoryOnly:    true,
			HelperIPCPath: sock,
			TunName:       "pmguihlp1",
			TunCIDR:       "198.18.245.1/30",
			TunDNS:        "198.18.245.2",
			ResolveHost: func(_ context.Context, host string) ([]netip.Addr, error) {
				ipMu.Lock()
				defer ipMu.Unlock()
				return []netip.Addr{curIP}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer lb.Close()

		ps, err := lb.ImportProfile("HelperProfile", raw, false, true)
		if err != nil {
			t.Fatal(err)
		}
		const wantMTU = 1280
		if _, err := lb.UpdateSettings(func(s *settings.Settings) error {
			s.DesktopTunMTU = wantMTU
			return nil
		}); err != nil {
			t.Fatalf("UpdateSettings MTU: %v", err)
		}
		if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeTUN); err != nil {
			t.Fatalf("StartSession TUN via helper: %v", err)
		}

		hst.mu.Lock()
		activeDuring := hst.active
		activeDev := hst.dev
		lastParams := hst.lastUpParams
		hst.mu.Unlock()
		if !activeDuring {
			t.Fatalf("expected helper TUN to be active during LiveBackend TUN session")
		}
		devMTU := 0
		if activeDev != nil {
			devMTU = activeDev.MTU()
		}
		if lastParams.MTU != wantMTU || devMTU != wantMTU {
			t.Fatalf("helper tun.up MTU = %d, device MTU = %d, want %d", lastParams.MTU, devMTU, wantMTU)
		}
		if snap := lb.Snapshot(); snap.State != core.StateRunning || snap.Mode != core.ModeTUN {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}

		// RefreshNetwork must push updated bypass IP to helper over IPC!
		ipMu.Lock()
		curIP = netip.MustParseAddr("198.51.100.88")
		ipMu.Unlock()
		if err := lb.RefreshNetwork(context.Background()); err != nil {
			t.Fatalf("RefreshNetwork: %v", err)
		}
		hst.mu.Lock()
		updates := slices.Clone(hst.bypassUpdates)
		hst.mu.Unlock()
		if len(updates) == 0 || !slices.Contains(updates[len(updates)-1], netip.MustParseAddr("198.51.100.88")) {
			t.Fatalf("expected RefreshNetwork to push new bypass IP over helper IPC, got %v", updates)
		}

		if err := lb.StopSession(context.Background()); err != nil {
			t.Fatalf("StopSession: %v", err)
		}
		hst.mu.Lock()
		activeAfter, downs := hst.active, hst.downCnt
		hst.mu.Unlock()
		if activeAfter || downs != 1 {
			t.Fatalf("expected helper torn down after StopSession: active=%v downs=%d", activeAfter, downs)
		}
	})

	t.Run("openTunViaHelperWithOptions transmits KillSwitch, BypassCIDRs, and returns PhysicalEgress", func(t *testing.T) {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		peerFile := os.NewFile(uintptr(pair[1]), "gui-egress-peer")
		defer peerFile.Close()

		sock, hst := startMockGUIHelper(t, func(name string, mtu int) (platform.TunDevice, error) {
			return platform.OpenTunFromFD(pair[0], name, mtu, nil)
		})
		wantEg := platform.PhysicalEgressInfo{
			IPv4Dev:     "wlan0",
			IPv6Dev:     "wlan0",
			IPv4IfIndex: 5,
			IPv6IfIndex: 5,
		}
		hst.mu.Lock()
		hst.egress = wantEg
		hst.mu.Unlock()

		cfg := platform.DefaultTunConfig()
		cfg.Name = "pmguihlp2"
		cfg.IPv4CIDR = "198.18.255.1/30"
		cfg.DNSServers = []string{"198.18.255.2"}
		cfg.BypassCIDRs = []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}

		dev, err := openTunViaHelperWithOptions(context.Background(), sock, cfg, helperTunOptions{KillSwitch: true})
		if err != nil {
			t.Fatalf("openTunViaHelperWithOptions: %v", err)
		}
		defer dev.Close()

		prov, ok := dev.(platform.PhysicalEgressProvider)
		if !ok {
			t.Fatalf("expected GUI helper TunDevice to implement platform.PhysicalEgressProvider")
		}
		got := prov.PhysicalEgress()
		if runtime.GOOS == "linux" && got.Marker == nil {
			t.Fatal("no direct marker")
		}
		got.Marker = nil
		if got != wantEg {
			t.Fatalf("PhysicalEgress = %+v, want %+v", got, wantEg)
		}
		hst.mu.Lock()
		upParams := hst.lastUpParams
		hst.mu.Unlock()
		if !upParams.KillSwitch {
			t.Fatalf("expected helper tun.up KillSwitch=true")
		}
		if !slices.Equal(upParams.BypassCIDRs, []string{"10.20.0.0/16"}) {
			t.Fatalf("helper tun.up BypassCIDRs = %v, want [10.20.0.0/16]", upParams.BypassCIDRs)
		}
	})
}

func TestGUIRecoversHelperBlockAfterRestart(t *testing.T) {
	sock, st := startMockGUIHelper(t, nil)
	st.mu.Lock()
	st.ksActive = true
	st.mu.Unlock()
	open := func() *LiveBackend {
		b, err := NewLiveBackend(LiveBackendOptions{StateDir: t.TempDir(), MemoryOnly: true, HelperIPCPath: sock})
		if err != nil {
			t.Fatal(err)
		}
		if !b.Snapshot().KillSwitchActive {
			t.Fatalf("expected KillSwitchActive=true immediately after NewLiveBackend")
		}
		return b
	}
	// Merely opening and closing a new GUI must never remove the previous block.
	first := open()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	b := open()
	defer b.Close()
	if err := b.DisengageKillSwitch(); err != nil {
		t.Fatal(err)
	}
	active, err := callHelperKillSwitchStatus(sock)
	if err != nil || active || b.Snapshot().KillSwitchActive {
		t.Fatalf("after release helper=%v gui=%v err=%v", active, b.Snapshot().KillSwitchActive, err)
	}
}

func TestGUIHelperKillSwitchBlocksLocalModeAndStopDisengages(t *testing.T) {
	sock, st := startMockGUIHelper(t, nil)
	st.mu.Lock()
	st.ksActive = true
	st.mu.Unlock()

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:      t.TempDir(),
		MemoryOnly:    true,
		HelperIPCPath: sock,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	var uid [8]byte
	var psk, sec [32]byte
	l1 := config.Link{
		Name:          "local-ks-node",
		Server:        "127.0.0.1:443",
		Epoch:         time.Now().UTC().Format("2006-01"),
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
	raw := []byte(`{"socks5":"127.0.0.1:0","links":["` + l1.String() + `"]}`)
	ps, err := lb.ImportProfile("LocalKS", raw, false, true)
	if err != nil {
		t.Fatal(err)
	}

	// ModeLocal and ModeSystemProxy MUST be refused while surviving helper Kill Switch is active.
	for _, mode := range []core.Mode{core.ModeLocal, core.ModeSystemProxy} {
		if _, err := lb.StartSession(context.Background(), ps.ID, mode); err == nil || !strings.Contains(err.Error(), "Kill Switch is active") {
			t.Fatalf("StartSession(%s) while helper Kill Switch active = %v, want Kill Switch active error", mode, err)
		}
		if snap := lb.Snapshot(); snap.State != core.StateIdle || !snap.KillSwitchActive {
			t.Fatalf("after refused %s start: snapshot = %+v, want StateIdle + KillSwitchActive=true", mode, snap)
		}
	}

	// StopSession while idle (such as window close / quit / restart) MUST NOT
	// silently disengage an inherited surviving helper Kill Switch.
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession with surviving helper KS: %v", err)
	}
	if !lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=true preserved after idle StopSession")
	}
	st.mu.Lock()
	stillActive := st.ksActive
	st.mu.Unlock()
	if !stillActive {
		t.Fatalf("expected helper ksActive=true preserved after idle StopSession")
	}

	// Explicit DisengageKillSwitch releases the surviving helper block cleanly.
	if err := lb.DisengageKillSwitch(); err != nil {
		t.Fatalf("DisengageKillSwitch: %v", err)
	}
	if lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=false after DisengageKillSwitch")
	}
	st.mu.Lock()
	stillActive = st.ksActive
	st.mu.Unlock()
	if stillActive {
		t.Fatalf("expected helper ksActive=false after DisengageKillSwitch")
	}

	// Now ModeLocal can start cleanly.
	if _, err := lb.StartSession(context.Background(), ps.ID, core.ModeLocal); err != nil {
		t.Fatalf("StartSession(ModeLocal) after disengage: %v", err)
	}
	if err := lb.StopSession(context.Background()); err != nil {
		t.Fatalf("StopSession cleanup: %v", err)
	}
}

func TestGUIHelperKillSwitchUnwedgesWhenHelperDies(t *testing.T) {
	ipcDir, err := os.MkdirTemp("", "pm-guiwedge-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(ipcDir) })
	sock := filepath.Join(ipcDir, "helper.sock")

	srv, err := platform.NewIPCServer(sock, func(_ context.Context, _ platform.IPCPeer, req platform.IPCRequest) (any, error) {
		switch req.Op {
		case platform.IPCOpTunStatus:
			return helperTunStatus{Active: false}, nil
		case platform.IPCOpTunKillSwitch:
			return helperKillSwitchStatus{Active: true}, nil
		default:
			return nil, platform.ErrIPCUnknownOp
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()

	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:      t.TempDir(),
		MemoryOnly:    true,
		HelperIPCPath: sock,
	})
	if err != nil {
		_ = srv.Close()
		t.Fatal(err)
	}
	defer lb.Close()

	if !lb.Snapshot().KillSwitchActive {
		_ = srv.Close()
		t.Fatalf("expected KillSwitchActive=true while helper reports active")
	}

	// Kill the helper externally so its socket disappears / refuses connections.
	_ = srv.Close()

	// DisengageKillSwitch must detect the gone helper, clear b.helperKS, and not wedge.
	if err := lb.DisengageKillSwitch(); err != nil {
		t.Fatalf("DisengageKillSwitch after helper exit: %v", err)
	}
	if lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=false after DisengageKillSwitch on dead helper")
	}

	// Re-arm helperKS manually and verify refreshHelperKillSwitch also unwedges cleanly.
	lb.helperKS.Store(newHelperKillSwitchHook(sock))
	if !lb.refreshHelperKillSwitch() {
		t.Fatalf("expected refreshHelperKillSwitch() to report state change when dead helper cleared")
	}
	if lb.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=false after refreshHelperKillSwitch on dead helper")
	}
}

type memProxyDriver struct {
	mu    sync.Mutex
	state platform.ProxyState
}

func (d *memProxyDriver) Supported() error { return nil }
func (d *memProxyDriver) ReadState() (platform.ProxyState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state, nil
}
func (d *memProxyDriver) WriteState(st platform.ProxyState) error {
	d.mu.Lock()
	d.state = st
	d.mu.Unlock()
	return nil
}

func TestGUISecondProcessIgnoresErrProxyLocked(t *testing.T) {
	stateDir := t.TempDir()
	drv := &memProxyDriver{}
	mgr, err := platform.NewProxyManager(stateDir, drv)
	if err != nil {
		t.Fatal(err)
	}
	target, err := platform.ManualProxyState("127.0.0.1:8080", "127.0.0.1:1080", platform.DefaultProxyBypass)
	if err != nil {
		t.Fatal(err)
	}
	// Hold proxy-recovery.lock as an active first process in ModeSystemProxy.
	if err := mgr.Apply(target); err != nil {
		t.Fatalf("mgr.Apply: %v", err)
	}
	defer func() { _ = mgr.Restore() }()

	// A 2nd GUI starting on the same stateDir sees ErrProxyLocked and MUST NOT
	// set RestorePending=true (which would display a false red banner masking KS).
	lb, err := NewLiveBackend(LiveBackendOptions{
		StateDir:    stateDir,
		MemoryOnly:  true,
		ProxyDriver: drv,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()

	if lb.RestorePending() {
		t.Fatalf("expected RestorePending=false when another live session holds proxy-recovery.lock")
	}
}
