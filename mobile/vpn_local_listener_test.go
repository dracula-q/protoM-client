//go:build unix

package mobile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func vpnListenerMakePipeFD(t *testing.T) (int, int) {
	t.Helper()
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
		t.Fatalf("pipe2: %v", err)
	}
	return fds[0], fds[1]
}

func vpnListenerCloseFD(fd int) {
	_ = unix.Close(fd)
}

func vpnListenerFDClosed(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return errors.Is(err, syscall.EBADF)
}

func vpnListenerIPv6LoopbackOK() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func vpnListenerReservePort(t *testing.T, requireIPv6Free bool) int {
	t.Helper()
	for attempt := 0; attempt < 50; attempt++ {
		ln4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserve IPv4 loopback port: %v", err)
		}
		port := ln4.Addr().(*net.TCPAddr).Port
		if requireIPv6Free {
			ln6, err6 := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port))
			if err6 != nil {
				_ = ln4.Close()
				continue
			}
			_ = ln6.Close()
		}
		_ = ln4.Close()
		return port
	}
	t.Fatal("failed to reserve a free loopback port")
	return 0
}

func vpnListenerAssertConnectRefused(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 400*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("unexpected TCP listener accepted connection on %s", addr)
	}
}

func vpnListenerAssertPortFree(t *testing.T, network, addr string) {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatalf("port %s (%s) is unexpectedly bound by the VPN session: %v", addr, network, err)
	}
	_ = ln.Close()
}

func vpnListenerAssertNoLocalProxy(t *testing.T, port int, checkIPv6 bool) {
	t.Helper()
	portText := strconv.Itoa(port)
	addr4 := net.JoinHostPort("127.0.0.1", portText)
	vpnListenerAssertConnectRefused(t, addr4)
	vpnListenerAssertPortFree(t, "tcp4", addr4)
	if checkIPv6 {
		addr6 := net.JoinHostPort("::1", portText)
		vpnListenerAssertConnectRefused(t, addr6)
		vpnListenerAssertPortFree(t, "tcp", addr6)
	}
	vpnListenerAssertConnectRefused(t, net.JoinHostPort("localhost", portText))
}

func vpnListenerAssertNoLocalAddresses(t *testing.T, ctrl *Controller) {
	t.Helper()
	snap := ctrl.engine.Snapshot()
	if snap.Mode != core.ModeTUN || snap.State != core.StateRunning {
		t.Fatalf("expected running TUN session, got %+v", snap)
	}
	if snap.SOCKS5Addr != "" || snap.HTTPAddr != "" {
		t.Fatalf("TUN session exposed local listeners: socks5=%q http=%q", snap.SOCKS5Addr, snap.HTTPAddr)
	}
	var mobileSnap mobileSnapshot
	if err := json.Unmarshal([]byte(ctrl.SnapshotJSON()), &mobileSnap); err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}
	if mobileSnap.State != "running" || mobileSnap.Mode != "tun" {
		t.Fatalf("expected running TUN snapshot, got %+v", mobileSnap)
	}
}

func vpnListenerAssertEntryAddressRedacted(t *testing.T, ctrl *Controller, pid, entryIP string, events []string) {
	t.Helper()
	outputs := map[string]string{
		"SnapshotJSON":       ctrl.SnapshotJSON(),
		"ListProfiles":       ctrl.ListProfiles(),
		"ListServersJSON":    ctrl.ListServersJSON(),
		"GetProfileDetail":   ctrl.GetProfileDetailJSON(pid),
		"GetLogsJSON":        ctrl.GetLogsJSON("", ""),
		"GetConnectionsJSON": ctrl.ConnectionsJSON(),
		"GetTrafficHistory":  ctrl.GetTrafficHistoryJSON(),
	}
	for name, raw := range outputs {
		if strings.Contains(raw, entryIP) {
			t.Fatalf("%s disclosed entry server address %q: %s", name, entryIP, raw)
		}
	}
	for i, eventJSON := range events {
		if strings.Contains(eventJSON, entryIP) {
			t.Fatalf("event[%d] disclosed entry server address %q: %s", i, entryIP, eventJSON)
		}
	}
}

func TestStartVPNTUNDoesNotOpenLocalSOCKSOrHTTPListeners(t *testing.T) {
	ipv6OK := vpnListenerIPv6LoopbackOK()
	listener := newRecordingListener()
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	// 1. Bare link import through the Android import path carries the default
	// SOCKS5 listen address in the profile, but Android VPN mode must still
	// start no local listener.
	const defaultEntryIP = "203.0.113.77"
	defaultLink := makeValidTestLink(t, "DefaultEntry", defaultEntryIP+":443")
	defaultImpRaw := ctrl.ImportWithModeJSON("Default Entry", []byte(defaultLink), "single_profile", false)
	var defaultImp mobileMultiImportResult
	if err := json.Unmarshal([]byte(defaultImpRaw), &defaultImp); err != nil || !defaultImp.OK || len(defaultImp.Profiles) != 1 {
		t.Fatalf("ImportWithModeJSON(default): %s (err=%v)", defaultImpRaw, err)
	}
	defaultProfileID := defaultImp.Profiles[0].ID
	ctrl.storeMu.RLock()
	defaultLoaded, loadErr := ctrl.store.Load(defaultProfileID)
	ctrl.storeMu.RUnlock()
	if loadErr != nil {
		t.Fatalf("Load(default profile): %v", loadErr)
	}
	if defaultLoaded.Config.SOCKS5 != profiles.DefaultSOCKS5Listen {
		t.Fatalf("bare link profile SOCKS5 = %q, want default %q", defaultLoaded.Config.SOCKS5, profiles.DefaultSOCKS5Listen)
	}
	defaultPortBindableBefore := func() bool {
		ln, lerr := net.Listen("tcp4", profiles.DefaultSOCKS5Listen)
		if lerr != nil {
			return false
		}
		_ = ln.Close()
		return true
	}()
	rfdDefault, wfdDefault := vpnListenerMakePipeFD(t)
	defer vpnListenerCloseFD(wfdDefault)
	if err := ctrl.StartVPN(defaultProfileID, int32(rfdDefault), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN(default profile with %s): %v", profiles.DefaultSOCKS5Listen, err)
	}
	vpnListenerAssertNoLocalAddresses(t, ctrl)
	if defaultPortBindableBefore {
		vpnListenerAssertNoLocalProxy(t, 1080, false)
	}
	vpnListenerAssertEntryAddressRedacted(t, ctrl, defaultProfileID, defaultEntryIP, listener.all())
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop(default): %v", err)
	}
	if !vpnListenerFDClosed(rfdDefault) {
		t.Fatalf("tunFD %d leaked after Stop(default)", rfdDefault)
	}

	// 2. Explicit IPv4 profile with custom SOCKS5/HTTP ports from imported JSON.
	requireV6 := ipv6OK
	profileASocksPort := vpnListenerReservePort(t, requireV6)
	profileAHTTPPort := vpnListenerReservePort(t, requireV6)
	const profileAEntryIP = "203.0.113.78"
	profileALink := makeValidTestLink(t, "ProfileAEntry", profileAEntryIP+":443")
	profileAJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:%d","http":"127.0.0.1:%d","links":[%q]}`, profileASocksPort, profileAHTTPPort, profileALink)
	profileAImpRaw := ctrl.ImportProfile("Profile A", []byte(profileAJSON))
	var profileAImp importResult
	if err := json.Unmarshal([]byte(profileAImpRaw), &profileAImp); err != nil || !profileAImp.OK || profileAImp.Profile == nil {
		t.Fatalf("ImportProfile(A): %s (err=%v)", profileAImpRaw, err)
	}
	ctrl.storeMu.RLock()
	profileALoaded, err := ctrl.store.Load(profileAImp.Profile.ID)
	ctrl.storeMu.RUnlock()
	if err != nil {
		t.Fatalf("Load(A): %v", err)
	}
	if profileALoaded.Config.SOCKS5 != fmt.Sprintf("127.0.0.1:%d", profileASocksPort) ||
		profileALoaded.Config.HTTP != fmt.Sprintf("127.0.0.1:%d", profileAHTTPPort) {
		t.Fatalf("profile A listener config not preserved: socks5=%q http=%q", profileALoaded.Config.SOCKS5, profileALoaded.Config.HTTP)
	}
	rfdA, wfdA := vpnListenerMakePipeFD(t)
	defer vpnListenerCloseFD(wfdA)
	if err := ctrl.StartVPN(profileAImp.Profile.ID, int32(rfdA), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN(A): %v", err)
	}
	vpnListenerAssertNoLocalAddresses(t, ctrl)
	vpnListenerAssertNoLocalProxy(t, profileASocksPort, requireV6)
	vpnListenerAssertNoLocalProxy(t, profileAHTTPPort, requireV6)
	vpnListenerAssertEntryAddressRedacted(t, ctrl, profileAImp.Profile.ID, profileAEntryIP, listener.all())
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop(A): %v", err)
	}
	if !vpnListenerFDClosed(rfdA) {
		t.Fatalf("tunFD %d leaked after Stop(A)", rfdA)
	}

	// 3. Profile switch: select and start a second imported profile with its own
	// SOCKS5/HTTP ports; no old or new local listener may appear.
	profileBSocksPort := vpnListenerReservePort(t, requireV6)
	profileBHTTPPort := vpnListenerReservePort(t, requireV6)
	const profileBEntryIP = "203.0.113.79"
	profileBLink := makeValidTestLink(t, "ProfileBEntry", profileBEntryIP+":443")
	profileBJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:%d","http":"127.0.0.1:%d","links":[%q]}`, profileBSocksPort, profileBHTTPPort, profileBLink)
	profileBImpRaw := ctrl.ImportProfile("Profile B", []byte(profileBJSON))
	var profileBImp importResult
	if err := json.Unmarshal([]byte(profileBImpRaw), &profileBImp); err != nil || !profileBImp.OK || profileBImp.Profile == nil {
		t.Fatalf("ImportProfile(B): %s (err=%v)", profileBImpRaw, err)
	}
	if err := ctrl.SetSelectedProfile(profileBImp.Profile.ID); err != nil {
		t.Fatalf("SetSelectedProfile(B): %v", err)
	}
	rfdB, wfdB := vpnListenerMakePipeFD(t)
	defer vpnListenerCloseFD(wfdB)
	if err := ctrl.StartVPN(profileBImp.Profile.ID, int32(rfdB), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN(B): %v", err)
	}
	vpnListenerAssertNoLocalAddresses(t, ctrl)
	vpnListenerAssertNoLocalProxy(t, profileASocksPort, requireV6)
	vpnListenerAssertNoLocalProxy(t, profileAHTTPPort, requireV6)
	vpnListenerAssertNoLocalProxy(t, profileBSocksPort, requireV6)
	vpnListenerAssertNoLocalProxy(t, profileBHTTPPort, requireV6)
	vpnListenerAssertEntryAddressRedacted(t, ctrl, profileBImp.Profile.ID, profileBEntryIP, listener.all())
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop(B): %v", err)
	}
	if !vpnListenerFDClosed(rfdB) {
		t.Fatalf("tunFD %d leaked after Stop(B)", rfdB)
	}

	// 4. IPv6 loopback profile: configured [::1] SOCKS5/HTTP ports must not be bound.
	if ipv6OK {
		profileV6SocksPort := vpnListenerReservePort(t, true)
		profileV6HTTPPort := vpnListenerReservePort(t, true)
		const profileV6EntryIP = "203.0.113.80"
		profileV6Link := makeValidTestLink(t, "ProfileV6Entry", profileV6EntryIP+":443")
		profileV6JSON := fmt.Sprintf(`{"socks5":"[::1]:%d","http":"[::1]:%d","links":[%q]}`, profileV6SocksPort, profileV6HTTPPort, profileV6Link)
		profileV6ImpRaw := ctrl.ImportProfile("Profile V6", []byte(profileV6JSON))
		var profileV6Imp importResult
		if err := json.Unmarshal([]byte(profileV6ImpRaw), &profileV6Imp); err != nil || !profileV6Imp.OK || profileV6Imp.Profile == nil {
			t.Fatalf("ImportProfile(V6): %s (err=%v)", profileV6ImpRaw, err)
		}
		rfdV6, wfdV6 := vpnListenerMakePipeFD(t)
		defer vpnListenerCloseFD(wfdV6)
		if err := ctrl.StartVPN(profileV6Imp.Profile.ID, int32(rfdV6), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
			t.Fatalf("StartVPN(V6): %v", err)
		}
		vpnListenerAssertNoLocalAddresses(t, ctrl)
		vpnListenerAssertNoLocalProxy(t, profileV6SocksPort, true)
		vpnListenerAssertNoLocalProxy(t, profileV6HTTPPort, true)
		vpnListenerAssertEntryAddressRedacted(t, ctrl, profileV6Imp.Profile.ID, profileV6EntryIP, listener.all())
		if err := ctrl.Stop(); err != nil {
			t.Fatalf("Stop(V6): %v", err)
		}
		if !vpnListenerFDClosed(rfdV6) {
			t.Fatalf("tunFD %d leaked after Stop(V6)", rfdV6)
		}
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(listener.all()) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	for i, eventJSON := range listener.all() {
		if strings.Contains(eventJSON, defaultEntryIP) {
			t.Fatalf("event[%d] disclosed entry server address: %s", i, eventJSON)
		}
	}
}

func vpnListenerStartSentinel(t *testing.T, banner string) (net.Listener, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sentinel: %v", err)
	}
	var hits atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			_, _ = conn.Write([]byte(banner))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln, &hits
}

func TestStartVPNTUNLeavesProfileProxyPortsOwnedByOtherListeners(t *testing.T) {
	const sentinelSocksBanner = "SENTINEL-SOCKS-PORT\n"
	const sentinelHTTPBanner = "SENTINEL-HTTP-PORT\n"
	socksSentinel, socksHits := vpnListenerStartSentinel(t, sentinelSocksBanner)
	httpSentinel, httpHits := vpnListenerStartSentinel(t, sentinelHTTPBanner)

	const entryIP = "203.0.113.81"
	link := makeValidTestLink(t, "SentinelEntry", entryIP+":443")
	rawJSON := fmt.Sprintf(`{"socks5":%q,"http":%q,"links":[%q]}`, socksSentinel.Addr().String(), httpSentinel.Addr().String(), link)
	listener := newRecordingListener()
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	impRaw := ctrl.ImportProfile("Sentinel", []byte(rawJSON))
	var imp importResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile(sentinel): %s (err=%v)", impRaw, err)
	}

	rfd, wfd := vpnListenerMakePipeFD(t)
	defer vpnListenerCloseFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN must skip local listeners even when profile proxy ports are occupied: %v", err)
	}
	vpnListenerAssertNoLocalAddresses(t, ctrl)

	probeSentinel := func(ln net.Listener, banner string, hits *atomic.Int32) {
		t.Helper()
		conn, derr := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if derr != nil {
			t.Fatalf("configured port %s no longer reaches pre-existing service: %v", ln.Addr(), derr)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		got, rerr := io.ReadAll(conn)
		_ = conn.Close()
		if rerr != nil {
			t.Fatalf("read from sentinel %s: %v", ln.Addr(), rerr)
		}
		if string(got) != banner {
			t.Fatalf("port %s answered %q, want sentinel %q (SOCKS5/HTTP listener was not started there)", ln.Addr(), string(got), banner)
		}
		if hits.Load() != 1 {
			t.Fatalf("sentinel %s hits = %d, want 1", ln.Addr(), hits.Load())
		}
	}
	probeSentinel(socksSentinel, sentinelSocksBanner, socksHits)
	probeSentinel(httpSentinel, sentinelHTTPBanner, httpHits)
	vpnListenerAssertEntryAddressRedacted(t, ctrl, imp.Profile.ID, entryIP, listener.all())

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !vpnListenerFDClosed(rfd) {
		t.Fatalf("tunFD %d leaked after Stop", rfd)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(listener.all()) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	for i, eventJSON := range listener.all() {
		if strings.Contains(eventJSON, entryIP) {
			t.Fatalf("event[%d] disclosed entry server address: %s", i, eventJSON)
		}
	}
}
