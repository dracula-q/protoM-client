package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func startProtectionTestListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return ln, ln.Addr().String()
}

func TestSocketProtectionPolicySkipsOnlyWhenNoVpnActive(t *testing.T) {
	_, addr := startProtectionTestListener(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	rejectBridge := &stubPlatformBridge{
		protectFn: func(int32) bool { return false },
		resolveFn: func(string) (string, error) { return "127.0.0.1", nil },
	}
	required := false
	hooks := buildSocketHooksWithPolicy(rejectBridge, newSocketTracker(), func() bool { return required })

	// Diagnostics before VPN connect (idle, no interface): must dial without
	// calling VpnService.protect, which may reject when no VPN is established.
	conn, err := hooks.DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("idle diagnostic dial should succeed without protection: %v", err)
	}
	_ = conn.Close()
	if rejectBridge.protectCalls.Load() != 0 {
		t.Fatalf("idle diagnostics unexpectedly called ProtectFD %d times", rejectBridge.protectCalls.Load())
	}
	uc, err := hooks.ListenUDP(ctx, "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("idle UDP socket should succeed without protection: %v", err)
	}
	_ = uc.Close()
	if rejectBridge.protectCalls.Load() != 0 {
		t.Fatalf("idle UDP unexpectedly called ProtectFD %d times", rejectBridge.protectCalls.Load())
	}

	// State changes to active VPN: protection becomes mandatory and a reject
	// fails closed with no fallback to an unprotected socket.
	required = true
	if c, err := hooks.DialContext(ctx, "tcp", addr); err == nil {
		_ = c.Close()
		t.Fatal("active VPN dial must fail when ProtectFD rejects")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed, got %v", err)
	}
	if rejectBridge.protectCalls.Load() < 1 {
		t.Fatal("active VPN dial did not call ProtectFD")
	}
	if c, err := hooks.ListenUDP(ctx, "udp4", "127.0.0.1:0"); err == nil {
		_ = c.Close()
		t.Fatal("active VPN UDP socket must fail when ProtectFD rejects")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed for UDP, got %v", err)
	}

	// State returns to idle (for example VPN stopped mid-diagnostic): new
	// sockets use the current state again.
	required = false
	conn2, err := hooks.DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("dial after VPN stop should succeed: %v", err)
	}
	_ = conn2.Close()

	// Missing service/bridge while active must fail closed, while idle allows
	// diagnostics to run without a platform bridge.
	nilHooksIdle := buildSocketHooksWithPolicy(nil, nil, func() bool { return false })
	c3, err := nilHooksIdle.DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatalf("nil bridge idle dial should succeed: %v", err)
	}
	_ = c3.Close()
	nilHooksActive := buildSocketHooksWithPolicy(nil, nil, func() bool { return true })
	if c, err := nilHooksActive.DialContext(ctx, "tcp", addr); err == nil {
		_ = c.Close()
		t.Fatal("nil bridge with active VPN must reject unprotected sockets")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed for nil bridge active, got %v", err)
	}
}

func TestProtectFailureDoesNotFallBackToSecondResolvedIP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	bridge := &stubPlatformBridge{
		protectFn: func(int32) bool { return false },
		resolveFn: func(string) (string, error) { return "127.0.0.1,127.0.0.1", nil },
	}
	hooks := buildSocketHooksWithPolicy(bridge, newSocketTracker(), func() bool { return true })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, err := hooks.DialContext(ctx, "tcp", net.JoinHostPort("two-ips.invalid", port)); err == nil {
		_ = c.Close()
		t.Fatal("expected protection failure")
	} else if !errors.Is(err, errSocketProtectFailed) {
		t.Fatalf("expected errSocketProtectFailed, got %v", err)
	}
	if calls := bridge.protectCalls.Load(); calls != 1 {
		t.Fatalf("fallback occurred after mandatory protect failure: calls=%d", calls)
	}
}

func TestControllerProtectionRequiredTracksSessionAndKillSwitch(t *testing.T) {
	bridge := &stubPlatformBridge{}
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), bridge, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	if ctrl.vpnProtectionRequired() {
		t.Fatal("idle controller must not require VPN socket protection")
	}
	link, _, _, _ := makeTestLink(t, "127.0.0.1:4433", "protect-state")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %s", ctrl.ImportProfile("Home", []byte(link)))
	}
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	if !ctrl.vpnProtectionRequired() {
		t.Fatal("running VPN session must require socket protection")
	}
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if ctrl.vpnProtectionRequired() {
		t.Fatal("stopped VPN session must not require socket protection")
	}

	ctrl.ksHook.bridge = &blockingBridge{block: func() bool { return true }}
	if err := ctrl.ksHook.Engage(nil); err != nil {
		t.Fatalf("Engage kill switch: %v", err)
	}
	if !ctrl.vpnProtectionRequired() {
		t.Fatal("active Kill Switch blocking interface must require socket protection")
	}
	_ = ctrl.ksHook.Disengage()
	if ctrl.vpnProtectionRequired() {
		t.Fatal("disengaged Kill Switch must not require socket protection")
	}
}

func TestProbeAndDiagnoseBeforeVpnDoNotFailOnRejectedProtect(t *testing.T) {
	bridge := &stubPlatformBridge{protectFn: func(int32) bool { return false }}
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), bridge, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	link, _, _, _ := makeTestLink(t, "127.0.0.1:1", "pre-connect")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed")
	}

	probeRaw := ctrl.Probe(imp.Profile.ID, 0)
	if bridge.protectCalls.Load() != 0 {
		t.Fatalf("pre-connect probe called ProtectFD %d times", bridge.protectCalls.Load())
	}
	if strings.Contains(probeRaw, "protect rejected") {
		t.Fatalf("pre-connect probe failed on inactive protect: %s", probeRaw)
	}
	var probeRes struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal([]byte(probeRaw), &probeRes)
	if strings.Contains(strings.ToLower(probeRes.Error), "protect") {
		t.Fatalf("pre-connect probe error mentions protect: %s", probeRes.Error)
	}

	diagRaw := ctrl.Diagnose(imp.Profile.ID, 0)
	if bridge.protectCalls.Load() != 0 {
		t.Fatalf("pre-connect diagnose called ProtectFD %d times", bridge.protectCalls.Load())
	}
	if strings.Contains(diagRaw, "protect rejected") {
		t.Fatalf("pre-connect diagnose failed on inactive protect: %s", diagRaw)
	}
}

type recordingProgress struct {
	mu    sync.Mutex
	steps []string
}

func (r *recordingProgress) OnProgress(step, total int32, label string) {
	r.mu.Lock()
	r.steps = append(r.steps, label)
	r.mu.Unlock()
}

func (r *recordingProgress) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.steps...)
}

// TestDiagnoseWithProgressColdStartAndActiveProtection covers the exact Android
// gateway method (DiagnoseWithProgress, including a ProgressListener): on a
// cold controller with no VPN session it must not call VpnService.protect()
// (which can reject before any interface exists), while with an active VPN a
// rejected protect must fail closed without falling back to an unprotected socket.
func TestDiagnoseWithProgressColdStartAndActiveProtection(t *testing.T) {
	bridge := &stubPlatformBridge{protectFn: func(int32) bool { return false }}
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), bridge, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	link, _, _, _ := makeTestLink(t, "127.0.0.1:1", "cold-progress")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed: %s", ctrl.ImportProfile("Home", []byte(link)))
	}

	progress := &recordingProgress{}
	coldRaw := ctrl.DiagnoseWithProgress(imp.Profile.ID, 0, progress)
	if calls := bridge.protectCalls.Load(); calls != 0 {
		t.Fatalf("cold-start diagnose called ProtectFD %d times", calls)
	}
	if strings.Contains(strings.ToLower(coldRaw), "protect rejected") {
		t.Fatalf("cold-start diagnose failed on inactive protect: %s", coldRaw)
	}
	for _, label := range progress.snapshot() {
		if strings.Contains(strings.ToLower(label), "protect rejected") {
			t.Fatalf("cold-start progress leaked protect rejection: %q", label)
		}
	}

	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	defer func() { _ = ctrl.Stop() }()
	before := bridge.protectCalls.Load()
	activeRaw := ctrl.DiagnoseWithProgress(imp.Profile.ID, 0, nil)
	if !strings.Contains(activeRaw, "VpnService.protect rejected outbound socket") {
		t.Fatalf("active VPN diagnose must fail closed on rejected protect, got: %s", activeRaw)
	}
	if bridge.protectCalls.Load() <= before {
		t.Fatal("active VPN diagnose did not invoke ProtectFD")
	}
}

func TestProbeWhileVpnActiveRejectsWhenProtectFails(t *testing.T) {
	bridge := &stubPlatformBridge{protectFn: func(int32) bool { return false }}
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), bridge, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	link, _, _, _ := makeTestLink(t, "127.0.0.1:1", "active")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed")
	}
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(imp.Profile.ID, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN: %v", err)
	}
	defer func() { _ = ctrl.Stop() }()

	raw := ctrl.Probe(imp.Profile.ID, 0)
	if !strings.Contains(raw, "VpnService.protect rejected outbound socket") {
		t.Fatalf("active VPN probe must fail closed on rejected protect, got: %s", raw)
	}
	if bridge.protectCalls.Load() < 1 {
		t.Fatal("active VPN probe did not invoke ProtectFD")
	}
}

func TestDiagnoseCancelDuringConnectReturnsCancelledPromptly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	hold := make(chan struct{})
	defer close(hold)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case accepted <- struct{}{}:
		default:
		}
		<-hold
		_ = c.Close()
	}()

	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()
	link, _, _, _ := makeTestLink(t, ln.Addr().String(), "cancel")
	var imp importResult
	if err := json.Unmarshal([]byte(ctrl.ImportProfile("Home", []byte(link))), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile failed")
	}

	resultCh := make(chan string, 1)
	go func() {
		resultCh <- ctrl.DiagnoseWithProgress(imp.Profile.ID, 0, nil)
	}()
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		ctrl.CancelDiagnose()
		t.Fatal("diagnostic never connected to local listener")
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	ctrl.CancelDiagnose()
	var raw string
	select {
	case raw = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled diagnostics did not return promptly")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancel took too long: %v", elapsed)
	}
	var res struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal([]byte(raw), &res)
	if !strings.Contains(strings.ToLower(res.Error), "cancel") {
		t.Fatalf("expected cancellation error, got: %s", raw)
	}
}

func TestDiagnoseProgressTrackerStagesAndRuneSafety(t *testing.T) {
	type emission struct {
		step, total int32
		label       string
	}
	var got []emission
	tr := newDiagnoseProgressTracker()
	lines := []string{
		"== ams-1",
		"connect: ok in 84ms",
		"  The server answers nothing on any failure.",
		"download 16 KiB: ok, 1.0 MiB/s",
		"download 64 KiB: ok, 2.0 MiB/s",
		"download 256 KiB: ok, 3.0 MiB/s",
		"download 1.0 MiB: ok, 4.0 MiB/s",
		"download 4.0 MiB: ok, 5.0 MiB/s",
		"download 16.0 MiB: ok, 6.0 MiB/s",
		"upload 64 KiB: ok, 2.0 MiB/s",
		"upload 1.0 MiB: ok, 2.5 MiB/s",
		"udp: ok, 20 of 20 answered, 12ms round trip",
		"udp sizes: supported",
		"udp size 256 B: upload 10/10, download 10/10",
	}
	for _, line := range lines {
		tr.observe(line, func(step, total int32, label string) {
			got = append(got, emission{step, total, label})
		})
	}
	if len(got) != 12 { // header + indented explanation ignored
		t.Fatalf("expected 12 progress emissions, got %d: %+v", len(got), got)
	}
	wantSteps := []int32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 10, 10}
	for i, want := range wantSteps {
		if got[i].step != want || got[i].total != diagnoseTotalStages {
			t.Fatalf("emission %d = %d/%d, want %d/%d", i, got[i].step, got[i].total, want, diagnoseTotalStages)
		}
	}
	if !strings.HasPrefix(got[0].label, "connect: ok") {
		t.Fatalf("unexpected connect label: %q", got[0].label)
	}
	if !strings.HasPrefix(got[len(got)-1].label, "udp size 256 B") {
		t.Fatalf("UDP detail should update current label: %q", got[len(got)-1].label)
	}

	// Rune-safe truncation preserves valid UTF-8 at the limit.
	long := strings.Repeat("Ж", 150)
	clean := truncateRunes(strings.TrimSpace(long), diagnoseLabelMaxRunes)
	if !utf8.ValidString(clean) || len([]rune(clean)) != diagnoseLabelMaxRunes {
		t.Fatalf("truncateRunes invalid: valid=%t runes=%d", utf8.ValidString(clean), len([]rune(clean)))
	}
}
