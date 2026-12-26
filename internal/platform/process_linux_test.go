//go:build linux && !android

package platform

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveSocketProcessLinux_RealTCPAndUDPSockets(t *testing.T) {
	myPID := os.Getpid()
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	resolvedExe, err := filepath.EvalSymlinks(exePath)
	if err == nil {
		exePath = resolvedExe
	}
	exeBase := filepath.Base(exePath)

	// 1. Real IPv4 loopback TCP socket owned by this test process.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen tcp4: %v", err)
	}
	defer ln.Close()

	acceptedCh := make(chan net.Conn, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr == nil {
			acceptedCh <- c
		}
	}()

	cli, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatalf("net.Dial tcp4: %v", err)
	}
	defer cli.Close()
	srvConn := <-acceptedCh
	defer srvConn.Close()

	srcTCP := cli.LocalAddr().(*net.TCPAddr).AddrPort()
	dstTCP := cli.RemoteAddr().(*net.TCPAddr).AddrPort()

	info, ok := ResolveSocketProcess("tcp", srcTCP, dstTCP)
	if !ok {
		t.Fatalf("ResolveSocketProcess(tcp, %s -> %s) returned false", srcTCP, dstTCP)
	}
	if info.PID != myPID {
		t.Fatalf("TCP PID = %d, want %d (info=%+v)", info.PID, myPID, info)
	}
	if info.Name != exeBase {
		t.Fatalf("TCP Name = %q, want %q (info=%+v)", info.Name, exeBase, info)
	}
	if info.Path != exePath {
		t.Fatalf("TCP Path = %q, want %q", info.Path, exePath)
	}
	if info.User == "" {
		t.Fatalf("expected non-empty User on Linux TCP ProcessInfo: %+v", info)
	}

	// Verify /proc/net/tcp fallback also resolves the exact same TCP socket.
	if ino, _, _, okProc := lookupSocketInodeProcNet("tcp", srcTCP, dstTCP); !okProc || ino == 0 {
		t.Fatalf("lookupSocketInodeProcNet(tcp, %s -> %s) failed", srcTCP, dstTCP)
	}

	// 2. Real IPv6 loopback TCP socket (if IPv6 loopback is enabled in environment).
	if ln6, err6 := net.Listen("tcp6", "[::1]:0"); err6 == nil {
		defer ln6.Close()
		acc6 := make(chan net.Conn, 1)
		go func() {
			if c, aerr := ln6.Accept(); aerr == nil {
				acc6 <- c
			}
		}()
		if cli6, derr := net.Dial("tcp6", ln6.Addr().String()); derr == nil {
			defer cli6.Close()
			s6 := <-acc6
			defer s6.Close()
			src6 := cli6.LocalAddr().(*net.TCPAddr).AddrPort()
			dst6 := cli6.RemoteAddr().(*net.TCPAddr).AddrPort()
			info6, ok6 := ResolveSocketProcess("tcp6", src6, dst6)
			if !ok6 || info6.PID != myPID || info6.Name != exeBase {
				t.Fatalf("ResolveSocketProcess(tcp6, %s -> %s) = (%+v, %v), want PID=%d Name=%q", src6, dst6, info6, ok6, myPID, exeBase)
			}
		}
	}

	// 3. Real IPv4 connected UDP socket.
	udpSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer udpSrv.Close()

	udpConn, err := net.DialUDP("udp4", nil, udpSrv.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("DialUDP: %v", err)
	}
	defer udpConn.Close()

	srcUDP := udpConn.LocalAddr().(*net.UDPAddr).AddrPort()
	dstUDP := udpConn.RemoteAddr().(*net.UDPAddr).AddrPort()
	infoUDP, okUDP := ResolveSocketProcess("udp", srcUDP, dstUDP)
	if !okUDP || infoUDP.PID != myPID || infoUDP.Name != exeBase {
		t.Fatalf("ResolveSocketProcess(udp connected, %s -> %s) = (%+v, %v), want PID=%d Name=%q", srcUDP, dstUDP, infoUDP, okUDP, myPID, exeBase)
	}

	// 4. Real unconnected bound UDP socket (127.0.0.1:port sending to arbitrary remote dst).
	udpUnconn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP unconnected: %v", err)
	}
	defer udpUnconn.Close()

	srcUnconn := udpUnconn.LocalAddr().(*net.UDPAddr).AddrPort()
	fakeDst := netip.MustParseAddrPort("198.51.100.10:53")
	infoUnconn, okUnconn := ResolveSocketProcess("udp", srcUnconn, fakeDst)
	if !okUnconn || infoUnconn.PID != myPID || infoUnconn.Name != exeBase {
		t.Fatalf("ResolveSocketProcess(udp unconnected, %s -> %s) = (%+v, %v), want PID=%d Name=%q", srcUnconn, fakeDst, infoUnconn, okUnconn, myPID, exeBase)
	}

	// Verify /proc/net/udp fallback also resolves the unconnected UDP socket.
	if ino, _, _, okProc := lookupSocketInodeProcNet("udp", srcUnconn, fakeDst); !okProc || ino == 0 {
		t.Fatalf("lookupSocketInodeProcNet(udp, %s -> %s) failed", srcUnconn, fakeDst)
	}
}

func TestListInstalledDesktopAppsLinux_ValidAndDeduplicated(t *testing.T) {
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	exeBaseLower := strings.ToLower(filepath.Base(exePath))

	apps := ListInstalledDesktopApps()
	if len(apps) == 0 {
		t.Fatal("ListInstalledDesktopApps returned empty slice on Linux")
	}

	seen := make(map[string]bool, len(apps))
	sawSelf := false
	sawNonRunning := false
	for _, app := range apps {
		if app.ID == "" || app.Name == "" || app.Executable == "" {
			t.Fatalf("invalid DesktopAppInfo entry: %+v", app)
		}
		idKey := strings.ToLower(app.ID)
		if seen[idKey] {
			t.Fatalf("duplicate desktop app ID %q in ListInstalledDesktopApps", app.ID)
		}
		seen[idKey] = true
		if !app.Running {
			sawNonRunning = true
		} else if sawNonRunning {
			t.Fatalf("expected Running apps sorted before non-running apps, saw running %+v after non-running", app)
		}
		if strings.ToLower(app.Executable) == exeBaseLower && app.Running {
			sawSelf = true
		}
	}
	if !sawSelf {
		t.Fatalf("expected running test binary %q in ListInstalledDesktopApps()", exeBaseLower)
	}
}

func TestLinuxProcStartTimeAndClearProcessCache(t *testing.T) {
	selfPID := os.Getpid()
	st1, ok := readLinuxProcStartTime(selfPID)
	if !ok || st1 == 0 {
		t.Fatalf("readLinuxProcStartTime(%d) = (%d, %v), want non-zero true", selfPID, st1, ok)
	}
	// Poison PID cache with mismatched startTime to simulate PID reuse -> must invalidate & re-read!
	linuxProcMu.Lock()
	linuxPIDCache[selfPID] = cachedLinuxProc{
		info:      ProcessInfo{PID: selfPID, Name: "stale-recycled-proc", Path: "/tmp/stale"},
		startTime: st1 + 999999,
		expiry:    time.Now().Add(time.Minute),
	}
	linuxProcMu.Unlock()

	info, ok := getCachedOrReadLinuxProc(selfPID, 0, false, time.Now())
	if !ok || info.Name == "stale-recycled-proc" || info.Path == "/tmp/stale" {
		t.Fatalf("PID reuse guard failed! got stale cached info: %+v", info)
	}

	ClearProcessCache()
	linuxProcMu.Lock()
	nInode := len(linuxInodeCache)
	nPID := len(linuxPIDCache)
	linuxProcMu.Unlock()
	if nInode != 0 || nPID != 0 {
		t.Fatalf("ClearProcessCache did not clear caches: inode=%d pid=%d", nInode, nPID)
	}
}

func TestParseLinuxDesktopFile(t *testing.T) {
	dir := t.TempDir()

	validPath := filepath.Join(dir, "firefox.desktop")
	validContent := `[Desktop Entry]
Type=Application
Name=Mozilla Firefox
Exec=env MOZ_ENABLE_WAYLAND=1 "/usr/lib/firefox/firefox" %u
NoDisplay=false
`
	if err := os.WriteFile(validPath, []byte(validContent), 0o600); err != nil {
		t.Fatal(err)
	}
	app, ok := parseLinuxDesktopFile(validPath)
	if !ok {
		t.Fatal("expected valid .desktop entry to parse")
	}
	if app.Name != "Mozilla Firefox" || app.Executable != "firefox" || app.Path != "/usr/lib/firefox/firefox" || app.ID != "firefox" {
		t.Fatalf("unexpected parsed .desktop app: %+v", app)
	}

	hiddenPath := filepath.Join(dir, "hidden.desktop")
	hiddenContent := `[Desktop Entry]
Type=Application
Name=Hidden App
Exec=/usr/bin/hidden
NoDisplay=true
`
	if err := os.WriteFile(hiddenPath, []byte(hiddenContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseLinuxDesktopFile(hiddenPath); ok {
		t.Fatal("expected NoDisplay=true .desktop file to be skipped")
	}
}
