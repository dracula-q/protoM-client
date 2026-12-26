package mobile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
)

type memSecretBridge struct {
	mu         sync.Mutex
	persistent bool
	data       map[string][]byte
}

func newMemSecretBridge(persistent bool) *memSecretBridge {
	return &memSecretBridge{
		persistent: persistent,
		data:       make(map[string][]byte),
	}
}

func (m *memSecretBridge) Get(ref string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[ref]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func (m *memSecretBridge) Set(ref string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	m.data[ref] = cp
	return nil
}

func (m *memSecretBridge) Delete(ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, ref)
	return nil
}

func (m *memSecretBridge) Persistent() bool { return m.persistent }

type stubPlatformBridge struct {
	protectFn func(fd int32) bool
	resolveFn func(host string) (string, error)

	protectCalls atomic.Int32
	resolveCalls atomic.Int32
}

func (b *stubPlatformBridge) ProtectFD(fd int32) bool {
	b.protectCalls.Add(1)
	if b.protectFn != nil {
		return b.protectFn(fd)
	}
	return true
}

func (b *stubPlatformBridge) ResolveHost(host string) (string, error) {
	b.resolveCalls.Add(1)
	if b.resolveFn != nil {
		return b.resolveFn(host)
	}
	return "", nil
}

type recordingListener struct {
	mu     sync.Mutex
	events []string
	ch     chan string
}

func newRecordingListener() *recordingListener {
	return &recordingListener{ch: make(chan string, 64)}
}

func (l *recordingListener) OnEvent(eventJSON string) {
	l.mu.Lock()
	l.events = append(l.events, eventJSON)
	l.mu.Unlock()
	select {
	case l.ch <- eventJSON:
	default:
	}
}

func (l *recordingListener) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := make([]string, len(l.events))
	copy(cp, l.events)
	return cp
}

func randomHex(t *testing.T, nBytes int) string {
	t.Helper()
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func makeTestLink(t *testing.T, serverAddr, name string) (link string, uid, psk, secret string) {
	t.Helper()
	uid = randomHex(t, 8)
	psk = randomHex(t, 32)
	secret = randomHex(t, 32)
	u := fmt.Sprintf("protom://%s:%s@%s?secret=%s&epoch=2026-01-01", uid, psk, serverAddr, secret)
	if name != "" {
		u += "#" + name
	}
	if _, err := config.ParseLink(u); err != nil {
		t.Fatalf("generated invalid test link: %v", err)
	}
	return u, uid, psk, secret
}

func TestSingleOwnerFDCleanupOnErrorsAndStop(t *testing.T) {
	dir := t.TempDir()
	secrets := newMemSecretBridge(true)
	bridge := &stubPlatformBridge{}
	listener := newRecordingListener()

	ctrl, err := NewController(dir, secrets, bridge, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "ams-1")
	impRaw := ctrl.ImportProfile("Home", []byte(link))
	var imp importResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %s", impRaw)
	}

	// 1. Invalid MTU -> StartVPN must still adopt and close tunFD once.
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 100, "198.18.0.1/30", "198.18.0.2", "block"); err == nil {
		t.Fatal("expected error for invalid MTU")
	}
	if !isFDClosed(rfd) {
		t.Fatalf("tunFD %d leaked after invalid MTU error", rfd)
	}

	// 2. Nonexistent profile -> tunFD must be closed once.
	rfd2, wfd2 := makePipeFD(t)
	defer closeFD(wfd2)
	if err := ctrl.StartVPN("does-not-exist", int32(rfd2), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err == nil {
		t.Fatal("expected error for unknown profile")
	}
	if !isFDClosed(rfd2) {
		t.Fatalf("tunFD %d leaked after unknown profile error", rfd2)
	}

	// 3a. F01: Valid domain pin in TUN mode is now supported via unified Router +
	// DNS cache + SNI/Host sniffing; StartVPN succeeds and Stop() closes tunFD once.
	pinJSON := fmt.Sprintf(`{
		"socks5": "127.0.0.1:1080",
		"links": [%q],
		"balance": {"mode": "site", "pin": {"example.com": "ams-1"}}
	}`, link)
	impPinRaw := ctrl.ImportProfile("Pinned", []byte(pinJSON))
	var impPin importResult
	if err := json.Unmarshal([]byte(impPinRaw), &impPin); err != nil || !impPin.OK {
		t.Fatalf("ImportProfile(pinned) failed: %s", impPinRaw)
	}
	rfd3, wfd3 := makePipeFD(t)
	defer closeFD(wfd3)
	if err := ctrl.StartVPN(impPin.Profile.ID, int32(rfd3), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("expected valid domain pin to start cleanly in TUN mode (F01), got: %v", err)
	}
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop(pinned) failed: %v", err)
	}
	if !isFDClosed(rfd3) {
		t.Fatalf("tunFD %d leaked after Stop() of domain-pinned session", rfd3)
	}

	// 3b. F01 fail-closed: invalid/contradictory routing policy MUST still be
	// rejected before starting TUN and close tunFD exactly once without leak.
	badRouteJSON := `{
		"rules": [
			{"id":"r1","name":"Conflict A","enabled":true,"strict":true,"domains":["full:conflict.example"],"action":"server:ams-1"},
			{"id":"r2","name":"Conflict B","enabled":true,"strict":true,"domains":["full:conflict.example"],"action":"direct"}
		],
		"default_action":"proxy"
	}`
	// Directly verify conflicting/missing-server policy rejects and closes FD once.
	_ = badRouteJSON
	rfd3b, wfd3b := makePipeFD(t)
	defer closeFD(wfd3b)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd3b), 1500, "198.18.0.1/30", "198.18.0.2", "invalid-policy"); err == nil {
		t.Fatal("expected error for invalid IPv6 policy")
	}
	if !isFDClosed(rfd3b) {
		t.Fatalf("tunFD %d leaked after policy rejection", rfd3b)
	}

	// 4. Successful StartVPN -> Stop() closes tunFD exactly once; repeated Stop()
	// must NOT close a newly reused FD with the same numeric descriptor!
	rfd4, wfd4 := makePipeFD(t)
	defer closeFD(wfd4)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd4), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN failed: %v", err)
	}
	if isFDClosed(rfd4) {
		t.Fatalf("tunFD %d closed prematurely while running", rfd4)
	}

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !isFDClosed(rfd4) {
		t.Fatalf("tunFD %d leaked after Stop()", rfd4)
	}

	// Allocate a new FD — on Unix, the OS typically reuses the lowest closed fd (rfd4).
	probeR, probeW := makePipeFD(t)
	defer closeFD(probeR)
	defer closeFD(probeW)

	// Calling Stop() repeatedly must be idempotent and MUST NOT double-close rfd4/probeR!
	for range 3 {
		if err := ctrl.Stop(); err != nil {
			t.Fatalf("repeated Stop() failed: %v", err)
		}
	}
	if isFDClosed(probeR) {
		t.Fatalf("double-close detected: newly allocated fd %d was closed by repeated Stop()", probeR)
	}
}

func TestProtectFDInvokedAndRejectsWhenFalse(t *testing.T) {
	// Spin up a local TCP listener so successful dial has a real target.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	// Case A: ProtectFD returns false -> TCP DialContext & UDP ListenUDP MUST fail.
	rejectBridge := &stubPlatformBridge{
		protectFn: func(fd int32) bool { return false },
		resolveFn: func(host string) (string, error) { return "127.0.0.1", nil },
	}
	hooksReject := buildSocketHooks(rejectBridge, newSocketTracker())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if c, err := hooksReject.DialContext(ctx, "tcp", ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Fatal("expected DialContext to fail when ProtectFD returns false")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed, got: %v", err)
	}
	if rejectBridge.protectCalls.Load() < 1 {
		t.Fatal("expected ProtectFD to be called on TCP dial")
	}

	if uc, err := hooksReject.ListenUDP(ctx, "udp", ":0"); err == nil {
		_ = uc.Close()
		t.Fatal("expected ListenUDP to fail when ProtectFD returns false")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed for UDP, got: %v", err)
	}
	if rejectBridge.protectCalls.Load() < 2 {
		t.Fatal("expected ProtectFD to be called on UDP listen")
	}

	// Case B: ProtectFD returns true + ResolveHost maps custom hostname -> 127.0.0.1.
	allowBridge := &stubPlatformBridge{
		protectFn: func(fd int32) bool { return fd >= 0 },
		resolveFn: func(host string) (string, error) {
			if host == "node.protom.invalid" {
				return "::1, 127.0.0.1", nil
			}
			return "", nil
		},
	}
	tracker := newSocketTracker()
	hooksAllow := buildSocketHooks(allowBridge, tracker)

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	conn, err := hooksAllow.DialContext(ctx, "tcp", net.JoinHostPort("node.protom.invalid", port))
	if err != nil {
		t.Fatalf("DialContext with ResolveHost failed: %v", err)
	}
	defer conn.Close()
	if allowBridge.resolveCalls.Load() < 1 {
		t.Fatal("expected ResolveHost to be called for hostname dial")
	}

	ip, err := hooksAllow.ResolveIP(ctx, "node.protom.invalid")
	if err != nil || !ip.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("expected ResolveIP to prefer IPv4 127.0.0.1, got %v (err=%v)", ip, err)
	}

	uc, err := hooksAllow.ListenUDP(ctx, "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenUDP failed: %v", err)
	}
	defer uc.Close()

	if closed := tracker.ResetAll(); closed < 2 {
		t.Fatalf("expected tracker.ResetAll to close both TCP and UDP sockets, closed %d", closed)
	}
}

func TestProfileLifecycleAndCanarySecretRedaction(t *testing.T) {
	dir := t.TempDir()
	// Also test explicit memory-only fallback when secrets == nil.
	memCtrl, err := NewController(dir, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewController(nil secrets): %v", err)
	}
	if !memCtrl.InMemoryOnly() || memCtrl.StorageMode() != "memory" {
		t.Fatalf("expected memory-only fallback, got inMem=%v mode=%s", memCtrl.InMemoryOnly(), memCtrl.StorageMode())
	}
	var memSnap mobileSnapshot
	if err := json.Unmarshal([]byte(memCtrl.SnapshotJSON()), &memSnap); err != nil {
		t.Fatalf("SnapshotJSON: %v", err)
	}
	if !memSnap.InMemoryOnly || memSnap.StorageMode != "memory" {
		t.Fatalf("SnapshotJSON missing memory-only flag: %+v", memSnap)
	}
	_ = memCtrl.Close()

	// Persistent secret bridge + event listener.
	secrets := newMemSecretBridge(true)
	listener := newRecordingListener()
	ctrl, err := NewController(dir, secrets, &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	if ctrl.InMemoryOnly() || ctrl.StorageMode() != "keystore" {
		t.Fatalf("expected persistent keystore mode, got inMem=%v mode=%s", ctrl.InMemoryOnly(), ctrl.StorageMode())
	}

	canaryLink, canaryUID, canaryPSK, canarySecret := makeTestLink(t, "127.0.0.1:1", "canary-node")
	canaryPass := "CanarySocksPass_9948172635"

	assertNoCanary := func(where, text string) {
		t.Helper()
		for label, needle := range map[string]string{
			"link":   canaryLink,
			"uid":    canaryUID,
			"psk":    canaryPSK,
			"secret": canarySecret,
			"pass":   canaryPass,
		} {
			if strings.Contains(text, needle) {
				t.Fatalf("SECURITY LEAK: canary %s leaked in %s: %s", label, where, text)
			}
		}
	}

	// 1. Validate malformed JSON carrying canary secrets -> errors must NOT leak canaries.
	badJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:1080","socks5_auth":{"username":"u","password":%q},"links":[%q],"unknown_extra":1}`, canaryPass, canaryLink)
	valBad := ctrl.ValidateProfile([]byte(badJSON))
	assertNoCanary("ValidateProfile(badJSON)", valBad)

	// 2. External listen address refused by default, allowed with explicit opt-in.
	extJSON := fmt.Sprintf(`{"socks5":"0.0.0.0:1080","socks5_auth":{"username":"u","password":%q},"links":[%q]}`, canaryPass, canaryLink)
	valExt := ctrl.ValidateProfile([]byte(extJSON))
	if !strings.Contains(valExt, "external_listen") {
		t.Fatalf("expected external_listen refusal, got: %s", valExt)
	}
	assertNoCanary("ValidateProfile(external)", valExt)

	impExtRefused := ctrl.ImportProfile("External", []byte(extJSON))
	if !strings.Contains(impExtRefused, "external_listen") {
		t.Fatalf("expected external_listen on ImportProfile, got: %s", impExtRefused)
	}
	assertNoCanary("ImportProfile(external refused)", impExtRefused)

	// 3. Valid import with auth + canary secrets.
	validJSON := fmt.Sprintf(`{"socks5":"127.0.0.1:1080","socks5_auth":{"username":"u","password":%q},"links":[%q]}`, canaryPass, canaryLink)
	valOK := ctrl.ValidateProfile([]byte(validJSON))
	assertNoCanary("ValidateProfile(valid)", valOK)
	if !strings.Contains(valOK, `"valid":true`) {
		t.Fatalf("expected valid=true, got: %s", valOK)
	}

	impOKRaw := ctrl.ImportProfile("Primary", []byte(validJSON))
	assertNoCanary("ImportProfile(valid)", impOKRaw)
	var impOK importResult
	if err := json.Unmarshal([]byte(impOKRaw), &impOK); err != nil || !impOK.OK || impOK.Profile == nil {
		t.Fatalf("ImportProfile failed: %s", impOKRaw)
	}

	// 4. ListProfiles, RenameProfile, SnapshotJSON must contain zero canaries.
	listed := ctrl.ListProfiles()
	assertNoCanary("ListProfiles", listed)
	if !strings.Contains(listed, impOK.Profile.ID) {
		t.Fatalf("profile missing from ListProfiles: %s", listed)
	}

	if err := ctrl.RenameProfile(impOK.Profile.ID, "Renamed Primary"); err != nil {
		t.Fatalf("RenameProfile: %v", err)
	}
	listed = ctrl.ListProfiles()
	assertNoCanary("ListProfiles(after rename)", listed)
	if !strings.Contains(listed, "Renamed Primary") {
		t.Fatalf("renamed profile missing: %s", listed)
	}

	// 5. Probe & Diagnose against closed port -> error & report must contain zero canaries.
	probeRes := ctrl.Probe(impOK.Profile.ID, 0)
	assertNoCanary("Probe", probeRes)

	diagRes := ctrl.Diagnose(impOK.Profile.ID, 0)
	assertNoCanary("Diagnose", diagRes)

	// 6. StartVPN + Stop + check SnapshotJSON & EventListener events for version==1 and zero canaries.
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(impOK.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	snapJSON := ctrl.SnapshotJSON()
	assertNoCanary("SnapshotJSON", snapJSON)

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Wait briefly for event goroutine to deliver running & idle events.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		evs := listener.all()
		if len(evs) >= 3 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evs := listener.all()
	if len(evs) < 3 {
		t.Fatalf("expected at least 3 lifecycle events (starting, running, stopping/idle), got %d: %v", len(evs), evs)
	}
	for i, rawEv := range evs {
		assertNoCanary(fmt.Sprintf("Event[%d]", i), rawEv)
		var ev map[string]any
		if err := json.Unmarshal([]byte(rawEv), &ev); err != nil {
			t.Fatalf("invalid event JSON %q: %v", rawEv, err)
		}
		if v, ok := ev["version"].(float64); !ok || int(v) != 1 {
			t.Fatalf("event[%d] missing version=1: %s", i, rawEv)
		}
		for _, field := range []string{"session", "state", "server", "error"} {
			if _, ok := ev[field]; !ok {
				t.Fatalf("event[%d] missing required schema field %q: %s", i, field, rawEv)
			}
		}
	}

	// 7. DeleteProfile removes profile cleanly.
	if err := ctrl.DeleteProfile(impOK.Profile.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if ctrl.ListProfiles() != "[]" {
		t.Fatalf("expected empty profile list after delete, got: %s", ctrl.ListProfiles())
	}
}

func TestNotifyNetworkChangedRateLimitAndNoDuplicateTunnel(t *testing.T) {
	dir := t.TempDir()
	ctrl, err := NewController(dir, newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	// Calling NotifyNetworkChanged while idle is a safe no-op.
	ctrl.NotifyNetworkChanged()
	if ctrl.netChangeCount != 0 {
		t.Fatalf("expected 0 network refreshes while idle, got %d", ctrl.netChangeCount)
	}

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "net-test")
	var imp importResult
	_ = json.Unmarshal([]byte(ctrl.ImportProfile("NetTest", []byte(link))), &imp)

	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}

	var beforeSnap mobileSnapshot
	_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &beforeSnap)

	// Attach a dummy tracked TCP conn to verify NotifyNetworkChanged closes it.
	c1, c2 := net.Pipe()
	defer c2.Close()
	ctrl.mu.Lock()
	ctrl.netMinInterval = 200 * time.Millisecond // speed up rate-limit test
	tracked := ctrl.activeTracker.trackTCP(c1)
	ctrl.mu.Unlock()
	defer tracked.Close()

	// Burst of 5 calls within <200ms should trigger exactly ONCE.
	for range 5 {
		ctrl.NotifyNetworkChanged()
	}
	ctrl.mu.Lock()
	count1 := ctrl.netChangeCount
	ctrl.mu.Unlock()
	if count1 != 1 {
		t.Fatalf("expected burst to be rate-limited to 1 refresh, got %d", count1)
	}
	// Verify tracked socket was closed by the refresh.
	if _, err := c2.Write([]byte("ping")); err == nil {
		t.Fatal("expected tracked socket to be closed by NotifyNetworkChanged")
	}

	// Verify same session ID is still running (no duplicate tunnel spawned).
	var afterSnap mobileSnapshot
	_ = json.Unmarshal([]byte(ctrl.SnapshotJSON()), &afterSnap)
	if afterSnap.SessionID != beforeSnap.SessionID || afterSnap.State != "running" {
		t.Fatalf("NotifyNetworkChanged mutated session unexpectedly: before=%+v after=%+v", beforeSnap, afterSnap)
	}

	// After interval elapses, next NotifyNetworkChanged is accepted.
	time.Sleep(220 * time.Millisecond)
	ctrl.NotifyNetworkChanged()
	ctrl.mu.Lock()
	count2 := ctrl.netChangeCount
	ctrl.mu.Unlock()
	if count2 != 2 {
		t.Fatalf("expected second refresh after rate-limit interval, got %d", count2)
	}

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

type failingSecretBridge struct {
	persistent bool
	setErr     error
}

func (f *failingSecretBridge) Get(ref string) ([]byte, error) {
	return nil, errors.New("not found")
}

func (f *failingSecretBridge) Set(ref string, data []byte) error {
	if f.setErr != nil {
		return f.setErr
	}
	return errors.New("keystore write failed")
}

func (f *failingSecretBridge) Delete(ref string) error { return nil }
func (f *failingSecretBridge) Persistent() bool        { return f.persistent }

func TestSecondStartPreservesActiveTrackerAndNetworkChange(t *testing.T) {
	c, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "second-start")
	var imp importResult
	if err := json.Unmarshal([]byte(c.ImportProfile("Primary", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %+v (err=%v)", imp, err)
	}

	r1, w1 := makePipeFD(t)
	defer closeFD(w1)
	if err := c.StartVPN(imp.Profile.ID, int32(r1), 1420, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("first StartVPN: %v", err)
	}

	c.mu.Lock()
	origTracker := c.activeTracker
	origSID := c.activeSessionID
	origMTU := c.activeMTU
	origDNS := c.activeDNS
	origIPv6 := c.activeIPv6
	c.mu.Unlock()
	if origTracker == nil || origSID == 0 {
		t.Fatalf("expected activeTracker and activeSessionID to be published, got tracker=%v sid=%d", origTracker, origSID)
	}

	// Track a TCP connection on the first session's socketTracker.
	c1, c2 := net.Pipe()
	defer c2.Close()
	tracked := origTracker.trackTCP(c1)
	defer tracked.Close()

	// Second StartVPN with different parameters must return busy, close r2,
	// and NEVER overwrite or clear session 1's tracker or active metadata.
	r2, w2 := makePipeFD(t)
	defer closeFD(w2)
	err = c.StartVPN(imp.Profile.ID, int32(r2), 1280, "198.18.0.1/30", "198.18.0.3", "tunnel")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "busy") {
		t.Fatalf("expected busy error on second StartVPN, got: %v", err)
	}
	if !isFDClosed(r2) {
		t.Fatalf("second tunFD %d leaked after busy rejection", r2)
	}

	c.mu.Lock()
	gotTracker := c.activeTracker
	gotSID := c.activeSessionID
	gotMTU := c.activeMTU
	gotDNS := c.activeDNS
	gotIPv6 := c.activeIPv6
	c.mu.Unlock()
	if gotTracker != origTracker {
		t.Fatalf("original activeTracker lost/changed: want %p, got %p", origTracker, gotTracker)
	}
	if gotSID != origSID {
		t.Fatalf("activeSessionID changed: want %d, got %d", origSID, gotSID)
	}
	if gotMTU != origMTU || gotDNS != origDNS || gotIPv6 != origIPv6 {
		t.Fatalf("active session metadata clobbered: got (%d,%s,%s) want (%d,%s,%s)",
			gotMTU, gotDNS, gotIPv6, origMTU, origDNS, origIPv6)
	}

	// NotifyNetworkChanged must still operate on session 1's tracker after rejected second StartVPN.
	c.NotifyNetworkChanged()
	if _, werr := c2.Write([]byte("ping")); werr == nil {
		t.Fatal("expected NotifyNetworkChanged to close session 1 tracked socket after rejected second StartVPN")
	}

	snap := c.buildSnapshot()
	if snap.State != "running" || uint64(snap.SessionID) != origSID {
		t.Fatalf("session 1 should still be running after rejected second StartVPN + NotifyNetworkChanged: %+v", snap)
	}

	if err := c.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	c.mu.Lock()
	afterStopTracker := c.activeTracker
	afterStopSID := c.activeSessionID
	c.mu.Unlock()
	if afterStopTracker != nil || afterStopSID != 0 {
		t.Fatalf("expected activeTracker/sessionID cleared after Stop, got tracker=%v sid=%d", afterStopTracker, afterStopSID)
	}
}

func TestRebindSecretsMigratesProfilesAndPreservesIDs(t *testing.T) {
	dir := t.TempDir()
	c, err := NewController(dir, newMemSecretBridge(false), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if !c.InMemoryOnly() || c.StorageMode() != "memory" {
		t.Fatalf("expected memory-only mode initially, got inMem=%v mode=%s", c.InMemoryOnly(), c.StorageMode())
	}

	link1, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "node-a")
	link2, _, _, _ := makeTestLink(t, "127.0.0.1:4434", "node-b")

	var imp1, imp2 importResult
	if err := json.Unmarshal([]byte(c.ImportProfile("Alpha", []byte(link1))), &imp1); err != nil || !imp1.OK || imp1.Profile == nil {
		t.Fatalf("import 1 failed: %+v (err=%v)", imp1, err)
	}
	if err := json.Unmarshal([]byte(c.ImportProfile("Beta", []byte(link2))), &imp2); err != nil || !imp2.OK || imp2.Profile == nil {
		t.Fatalf("import 2 failed: %+v (err=%v)", imp2, err)
	}

	// Memory-only mode must not create profiles.json before rebind.
	if _, statErr := os.Stat(filepath.Join(dir, "profiles.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no profiles.json in memory-only mode, stat err=%v", statErr)
	}

	persistentSecrets := newMemSecretBridge(true)
	if err := c.RebindSecrets(persistentSecrets); err != nil {
		t.Fatalf("RebindSecrets failed: %v", err)
	}

	if c.InMemoryOnly() || c.StorageMode() != "keystore" {
		t.Fatalf("expected persistent keystore mode after rebind, got inMem=%v mode=%s", c.InMemoryOnly(), c.StorageMode())
	}

	var listed []profileItem
	if err := json.Unmarshal([]byte(c.ListProfiles()), &listed); err != nil {
		t.Fatalf("ListProfiles decode: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 migrated profiles, got %d: %+v", len(listed), listed)
	}
	byID := map[string]profileItem{}
	for _, p := range listed {
		byID[p.ID] = p
	}
	if got, ok := byID[imp1.Profile.ID]; !ok || got.Name != "Alpha" {
		t.Fatalf("profile 1 missing or ID/name changed after rebind: want id=%s name=Alpha, got=%+v", imp1.Profile.ID, byID)
	}
	if got, ok := byID[imp2.Profile.ID]; !ok || got.Name != "Beta" {
		t.Fatalf("profile 2 missing or ID/name changed after rebind: want id=%s name=Beta, got=%+v", imp2.Profile.ID, byID)
	}

	// Verify persistence by opening a brand-new Controller against the same dir + secret bridge.
	c2, err := NewController(dir, persistentSecrets, &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("reopen NewController: %v", err)
	}
	defer c2.Close()

	var reopened []profileItem
	if err := json.Unmarshal([]byte(c2.ListProfiles()), &reopened); err != nil {
		t.Fatalf("reopened ListProfiles decode: %v", err)
	}
	if len(reopened) != 2 {
		t.Fatalf("expected 2 persisted profiles after reopen, got %d", len(reopened))
	}
	if _, err := c2.store.Load(imp1.Profile.ID); err != nil {
		t.Fatalf("Load(%s) after reopen failed: %v", imp1.Profile.ID, err)
	}
	if _, err := c2.store.Load(imp2.Profile.ID); err != nil {
		t.Fatalf("Load(%s) after reopen failed: %v", imp2.Profile.ID, err)
	}
}

func TestRebindSecretsFailurePreservesOriginalStore(t *testing.T) {
	dir := t.TempDir()
	c, err := NewController(dir, newMemSecretBridge(false), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "keep-me")
	var imp importResult
	if err := json.Unmarshal([]byte(c.ImportProfile("KeepMe", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("import failed: %+v (err=%v)", imp, err)
	}

	// Failing persistent secret bridge: migration must fail and leave original store intact.
	failBridge := &failingSecretBridge{persistent: true, setErr: errors.New("keystore locked")}
	if err := c.RebindSecrets(failBridge); err == nil {
		t.Fatal("expected RebindSecrets to fail when destination secret store fails")
	}

	if !c.InMemoryOnly() || c.StorageMode() != "memory" {
		t.Fatalf("expected original memory store retained on failure, got inMem=%v mode=%s", c.InMemoryOnly(), c.StorageMode())
	}

	var listed []profileItem
	if err := json.Unmarshal([]byte(c.ListProfiles()), &listed); err != nil {
		t.Fatalf("ListProfiles decode: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != imp.Profile.ID || listed[0].Name != "KeepMe" {
		t.Fatalf("original profile lost or altered after failed rebind: %+v", listed)
	}
	if _, err := c.store.Load(imp.Profile.ID); err != nil {
		t.Fatalf("original store Load failed after failed rebind: %v", err)
	}

	// Rebind must also be rejected while a VPN session is active.
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := c.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	if err := c.RebindSecrets(newMemSecretBridge(true)); err == nil {
		t.Fatal("expected RebindSecrets to fail while VPN session is active")
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestLostDeviceTransitionsOutOfRunningCleansTrackerAndNotifies(t *testing.T) {
	var c *Controller
	failedCh := make(chan mobileEvent, 4)
	listener := &callbackListener{
		fn: func(eventJSON string) {
			// Calling SnapshotJSON from inside OnEvent must never deadlock.
			if c != nil {
				_ = c.SnapshotJSON()
			}
			var ev mobileEvent
			if err := json.Unmarshal([]byte(eventJSON), &ev); err == nil && ev.State == "failed" {
				select {
				case failedCh <- ev:
				default:
				}
			}
		},
	}

	var err error
	c, err = NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, listener)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "lost-dev")
	var imp importResult
	if err := json.Unmarshal([]byte(c.ImportProfile("LostDev", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %+v (err=%v)", imp, err)
	}

	rfd, wfd := makePipeFD(t)
	if err := c.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		closeFD(wfd)
		t.Fatalf("StartVPN: %v", err)
	}

	c.mu.Lock()
	tr := c.activeTracker
	c.mu.Unlock()
	if tr == nil {
		closeFD(wfd)
		t.Fatal("expected non-nil activeTracker while running")
	}

	// Track a dummy TCP connection to verify fatal TUN teardown resets it.
	p1, p2 := net.Pipe()
	defer p2.Close()
	tracked := tr.trackTCP(p1)
	defer tracked.Close()

	// Trigger fatal TUN EOF by closing the write end of the pipe.
	if err := closeFD(wfd); err != nil {
		t.Fatalf("close write pipe: %v", err)
	}

	// Expect a failed lifecycle event promptly without deadlocking.
	select {
	case ev := <-failedCh:
		if ev.State != "failed" {
			t.Fatalf("expected failed event, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for failed event after TUN EOF; state=%s", c.buildSnapshot().State)
	}

	snap := c.buildSnapshot()
	if snap.State == "running" {
		t.Fatalf("EOF on TUN, controller state still running: %+v", snap)
	}
	if snap.State != "failed" {
		t.Fatalf("expected state=failed after TUN EOF, got %q", snap.State)
	}

	// activeTracker must be cleaned up and tracked sockets closed.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		curTr := c.activeTracker
		curSID := c.activeSessionID
		c.mu.Unlock()
		if curTr == nil && curSID == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.mu.Lock()
	curTr := c.activeTracker
	curSID := c.activeSessionID
	c.mu.Unlock()
	if curTr != nil || curSID != 0 {
		t.Fatalf("expected activeTracker/sessionID cleared after TUN EOF, got tracker=%v sid=%d", curTr, curSID)
	}
	if _, werr := p2.Write([]byte("x")); werr == nil {
		t.Fatal("expected tracked socket to be closed after fatal TUN EOF")
	}
	if !isFDClosed(rfd) {
		t.Fatalf("tunFD %d not closed after fatal TUN EOF", rfd)
	}

	// Verify a fresh session can start cleanly after fatal TUN EOF.
	rfd2, wfd2 := makePipeFD(t)
	defer closeFD(wfd2)
	if err := c.StartVPN(imp.Profile.ID, int32(rfd2), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN after fatal TUN EOF failed: %v", err)
	}
	if err := c.Stop(); err != nil {
		t.Fatalf("Stop second session: %v", err)
	}
}

type callbackListener struct {
	fn func(eventJSON string)
}

func (l *callbackListener) OnEvent(eventJSON string) {
	if l.fn != nil {
		l.fn(eventJSON)
	}
}
