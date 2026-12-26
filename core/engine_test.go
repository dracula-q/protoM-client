package core_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
)

func makeTestLink(name, server string, uid [8]byte, psk, sec [32]byte) config.Link {
	return config.Link{
		Name:          name,
		Server:        server,
		Epoch:         "2026-12",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}
}

func randomKeys(t *testing.T) (testkit.User, [32]byte) {
	t.Helper()
	var u testkit.User
	var sec [32]byte
	if _, err := rand.Read(u.ID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(u.PSK[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(sec[:]); err != nil {
		t.Fatal(err)
	}
	return u, sec
}

func reservePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

type spyProxyHook struct {
	mu           sync.Mutex
	applyCalled  int
	restoreCalls int
	lastHTTP     string
	lastSOCKS    string
	applyFn      func(ctx context.Context, httpAddr, socksAddr string) error
	restoreFn    func(ctx context.Context) error
}

func (s *spyProxyHook) Apply(ctx context.Context, httpAddr, socksAddr string) error {
	s.mu.Lock()
	s.applyCalled++
	s.lastHTTP = httpAddr
	s.lastSOCKS = socksAddr
	fn := s.applyFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, httpAddr, socksAddr)
	}
	return nil
}

func (s *spyProxyHook) Restore(ctx context.Context) error {
	s.mu.Lock()
	s.restoreCalls++
	fn := s.restoreFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

type spyTunSession struct {
	closed   atomic.Int32
	closeErr error
}

func (s *spyTunSession) Close() error {
	s.closed.Add(1)
	return s.closeErr
}

type spyTunHook struct {
	started atomic.Int32
	sess    *spyTunSession
	err     error
}

func (h *spyTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	h.started.Add(1)
	if h.err != nil {
		return nil, h.err
	}
	if req.Balancer == nil || len(req.Servers) == 0 {
		return nil, errors.New("missing balancer or servers")
	}
	if req.OnPayload != nil {
		req.OnPayload(128, 256)
	}
	if h.sess == nil {
		h.sess = &spyTunSession{}
	}
	return h.sess, nil
}

func TestFileVsMemoryConfigEquivalence(t *testing.T) {
	u1, sec1 := randomKeys(t)
	u2, sec2 := randomKeys(t)
	l1 := config.Link{
		Name:          "alpha",
		Server:        "198.51.100.1:443",
		PortLow:       20000,
		PortHigh:      20020,
		Epoch:         "2026-12",
		UserID:        u1.ID,
		PSK:           u1.PSK,
		DialectSecret: sec1,
		Via:           []string{"198.51.100.50:443"},
		EpochDays:     14,
		NoShield:      true,
	}
	l2 := config.Link{
		Name:          "beta",
		Server:        "203.0.113.2:8443",
		Epoch:         "2026-12",
		UserID:        u2.ID,
		PSK:           u2.PSK,
		DialectSecret: sec2,
	}

	raw := []byte(`{
		"socks5": "127.0.0.1:1080",
		"http": "127.0.0.1:8080",
		"socks5_auth": {"username": "dev", "password": "secret-pass-value"},
		"links": ["` + l1.String() + `", "` + l2.String() + `"],
		"balance": {"mode": "site", "active": 2, "failover": false, "pin": {"example.org": "alpha"}},
		"block_quic": false,
		"disable_udp": true,
		"idle_reap_sec": 75,
		"idle_junk_sec": 25,
		"rotation": {"bytes": 524288, "sec": 300, "streams": 16, "hold_ms": 15, "grace_sec": 10}
	}`)

	cfgPath := filepath.Join(t.TempDir(), "client.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	fileCfg, err := config.LoadClient(cfgPath)
	if err != nil {
		t.Fatalf("LoadClient: %v", err)
	}
	memImp, err := profiles.ImportRaw(raw, profiles.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportRaw: %v", err)
	}
	valRes := core.Validate(raw, core.ValidateOptions{})
	if !valRes.Valid || valRes.Summary.ServerCount != 2 || !valRes.Summary.HasAuth {
		t.Fatalf("core.Validate unexpected result: %+v", valRes)
	}

	if !reflect.DeepEqual(fileCfg, memImp.Config) {
		t.Fatalf("file vs memory config mismatch:\nfile=%+v\nmem =%+v", fileCfg, memImp.Config)
	}

	fileServers, err := fileCfg.Servers()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fileServers, memImp.Servers) {
		t.Fatalf("servers mismatch:\nfile=%+v\nmem =%+v", fileServers, memImp.Servers)
	}

	for i := range fileServers {
		fc := core.BuildClientConfig(fileServers[i], fileCfg, core.SocketHooks{}, nil)
		mc := core.BuildClientConfig(memImp.Servers[i], memImp.Config, core.SocketHooks{}, nil)
		if !reflect.DeepEqual(fc, mc) {
			t.Fatalf("BuildClientConfig[%d] mismatch:\nfile=%+v\nmem =%+v", i, fc, mc)
		}
	}
}

func TestPortConflictRollback(t *testing.T) {
	u, sec := randomKeys(t)
	link := makeTestLink("s1", "127.0.0.1:443", u.ID, u.PSK, sec)

	// Occupy HTTP port so HTTP listener bind will fail AFTER SOCKS5 listener binds.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	socksAddr := reservePort(t)
	cfg := &config.Client{
		SOCKS5: socksAddr,
		HTTP:   occupied.Addr().String(),
		Links:  []string{link.String()},
	}

	proxySpy := &spyProxyHook{}
	eng := core.NewEngine()
	_, err = eng.Start(context.Background(), core.StartRequest{
		Mode:        core.ModeSystemProxy,
		Config:      cfg,
		SystemProxy: proxySpy,
	})
	if err == nil {
		t.Fatalf("expected Start to fail on HTTP port conflict")
	}

	if snap := eng.Snapshot(); snap.State != core.StateFailed {
		t.Fatalf("state = %q, want failed", snap.State)
	}

	// SystemProxyHook must NEVER have been applied.
	proxySpy.mu.Lock()
	applied := proxySpy.applyCalled
	proxySpy.mu.Unlock()
	if applied != 0 {
		t.Fatalf("SystemProxy.Apply was called %d times, want 0", applied)
	}

	// SOCKS5 port must have been released immediately by rollback.
	rebind, err := net.Listen("tcp", socksAddr)
	if err != nil {
		t.Fatalf("SOCKS5 port %s was NOT released after HTTP conflict rollback: %v", socksAddr, err)
	}
	rebind.Close()
}

func TestCancelDuringStartAndStopDuringStart(t *testing.T) {
	u, sec := randomKeys(t)
	link := makeTestLink("s1", "127.0.0.1:443", u.ID, u.PSK, sec)

	// (a) Cancel Start's context while blocked in SystemProxy.Apply.
	t.Run("context cancel", func(t *testing.T) {
		socksAddr := reservePort(t)
		httpAddr := reservePort(t)
		entered := make(chan struct{})
		proxySpy := &spyProxyHook{
			applyFn: func(ctx context.Context, _, _ string) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			},
		}
		eng := core.NewEngine()
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := eng.Start(ctx, core.StartRequest{
				Mode:        core.ModeSystemProxy,
				Config:      &config.Client{SOCKS5: socksAddr, HTTP: httpAddr, Links: []string{link.String()}},
				SystemProxy: proxySpy,
			})
			errCh <- err
		}()
		<-entered
		cancel()
		err := <-errCh
		if err == nil {
			t.Fatalf("expected Start to fail on cancel")
		}
		if snap := eng.Snapshot(); snap.State != core.StateFailed {
			t.Fatalf("state = %q, want failed", snap.State)
		}
		for _, addr := range []string{socksAddr, httpAddr} {
			ln, lerr := net.Listen("tcp", addr)
			if lerr != nil {
				t.Fatalf("port %s still held after canceled Start: %v", addr, lerr)
			}
			ln.Close()
		}
	})

	// (b) Call Stop() concurrently while Start is blocked in SystemProxy.Apply.
	t.Run("stop during starting", func(t *testing.T) {
		socksAddr := reservePort(t)
		httpAddr := reservePort(t)
		entered := make(chan struct{})
		proxySpy := &spyProxyHook{
			applyFn: func(ctx context.Context, _, _ string) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			},
		}
		eng := core.NewEngine()
		startDone := make(chan error, 1)
		go func() {
			_, err := eng.Start(context.Background(), core.StartRequest{
				Mode:        core.ModeSystemProxy,
				Config:      &config.Client{SOCKS5: socksAddr, HTTP: httpAddr, Links: []string{link.String()}},
				SystemProxy: proxySpy,
			})
			startDone <- err
		}()
		<-entered

		// Concurrent second Start must return ErrBusy.
		if _, err := eng.Start(context.Background(), core.StartRequest{
			Mode:   core.ModeLocal,
			Config: &config.Client{SOCKS5: "127.0.0.1:0", Links: []string{link.String()}},
		}); !errors.Is(err, core.ErrBusy) {
			t.Fatalf("concurrent Start while starting = %v, want ErrBusy", err)
		}

		if err := eng.Stop(context.Background()); err != nil {
			t.Fatalf("Stop during starting failed: %v", err)
		}
		if err := <-startDone; err == nil {
			t.Fatalf("expected Start to abort when Stop intervened")
		}
		if snap := eng.Snapshot(); snap.State != core.StateIdle {
			t.Fatalf("state = %q, want idle", snap.State)
		}
		for _, addr := range []string{socksAddr, httpAddr} {
			ln, lerr := net.Listen("tcp", addr)
			if lerr != nil {
				t.Fatalf("port %s still held after Stop during Start: %v", addr, lerr)
			}
			ln.Close()
		}
	})
}

func TestRestoreErrorAndTunModeAndBusy(t *testing.T) {
	u, sec := randomKeys(t)
	link := makeTestLink("s1", "127.0.0.1:443", u.ID, u.PSK, sec)

	// SystemProxy restore failure returns structured RestoreError yet still closes listeners.
	proxySpy := &spyProxyHook{
		restoreFn: func(context.Context) error {
			return errors.New("gsettings permission denied")
		},
	}
	eng := core.NewEngine()
	evCh, unsub := eng.Subscribe()
	defer unsub()

	sid1, err := eng.Start(context.Background(), core.StartRequest{
		Mode:        core.ModeSystemProxy,
		Config:      &config.Client{SOCKS5: "127.0.0.1:0", HTTP: "127.0.0.1:0", Links: []string{link.String()}},
		SystemProxy: proxySpy,
	})
	if err != nil {
		t.Fatalf("Start system-proxy: %v", err)
	}
	snap := eng.Snapshot()
	if snap.HTTPAddr == "" || snap.SOCKS5Addr == "" {
		t.Fatalf("expected bound addresses, got socks5=%q http=%q", snap.SOCKS5Addr, snap.HTTPAddr)
	}
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:   core.ModeLocal,
		Config: &config.Client{SOCKS5: "127.0.0.1:0", Links: []string{link.String()}},
	}); !errors.Is(err, core.ErrBusy) {
		t.Fatalf("second Start while running = %v, want ErrBusy", err)
	}

	stopErr := eng.Stop(context.Background())
	var re *core.RestoreError
	if !errors.As(stopErr, &re) || !re.RecoveryPending || re.Component != "system-proxy" {
		t.Fatalf("Stop error = %v, want RestoreError(system-proxy, RecoveryPending=true)", stopErr)
	}
	// Idempotent second Stop returns nil.
	if err := eng.Stop(context.Background()); err != nil {
		t.Fatalf("idempotent Stop returned error: %v", err)
	}

	// TUN mode skipping local listeners.
	tunSpy := &spyTunHook{}
	sid2, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             &config.Client{Links: []string{link.String()}},
		SkipLocalListeners: true,
		TunHook:            tunSpy,
	})
	if err != nil {
		t.Fatalf("Start TUN: %v", err)
	}
	if sid2 <= sid1 {
		t.Fatalf("SessionID did not increase monotonically: sid1=%d sid2=%d", sid1, sid2)
	}
	tsnap := eng.Snapshot()
	if tsnap.SOCKS5Addr != "" || tsnap.HTTPAddr != "" {
		t.Fatalf("expected no local listeners in TUN skip mode, got socks=%q http=%q", tsnap.SOCKS5Addr, tsnap.HTTPAddr)
	}
	if tsnap.Counters.PayloadTxBytes != 128 || tsnap.Counters.PayloadRxBytes != 256 {
		t.Fatalf("expected TUN payload counters (128, 256), got (%d, %d)", tsnap.Counters.PayloadTxBytes, tsnap.Counters.PayloadRxBytes)
	}
	if err := eng.Stop(context.Background()); err != nil {
		t.Fatalf("Stop TUN: %v", err)
	}
	if tunSpy.sess.closed.Load() != 1 {
		t.Fatalf("expected TunSession.Close called once, got %d", tunSpy.sess.closed.Load())
	}

	// Verify events carry Version=1 and monotonic SessionIDs.
	var prevSID uint64
	evCount := 0
	for {
		select {
		case ev := <-evCh:
			evCount++
			if ev.Version != core.EventVersion {
				t.Fatalf("event version = %d, want %d", ev.Version, core.EventVersion)
			}
			if ev.SessionID < prevSID {
				t.Fatalf("non-monotonic event session ID: %d < %d", ev.SessionID, prevSID)
			}
			prevSID = ev.SessionID
		default:
			goto doneEvents
		}
	}
doneEvents:
	if evCount < 4 {
		t.Fatalf("expected lifecycle events, got %d", evCount)
	}
}

func Test100StartStopCyclesNoLeaks(t *testing.T) {
	u, sec := randomKeys(t)
	link := makeTestLink("cycle-srv", "127.0.0.1:443", u.ID, u.PSK, sec)
	socksAddr := reservePort(t)
	httpAddr := reservePort(t)
	cfg := &config.Client{
		SOCKS5: socksAddr,
		HTTP:   httpAddr,
		Links:  []string{link.String()},
	}

	eng := core.NewEngine()
	var baseGoroutines int

	for i := 1; i <= 100; i++ {
		sid, err := eng.Start(context.Background(), core.StartRequest{
			Mode:   core.ModeLocal,
			Config: cfg,
		})
		if err != nil {
			t.Fatalf("cycle %d Start failed: %v", i, err)
		}
		if sid != uint64(i) {
			t.Fatalf("cycle %d: SessionID = %d, want %d", i, sid, i)
		}
		if err := eng.Stop(context.Background()); err != nil {
			t.Fatalf("cycle %d Stop failed: %v", i, err)
		}
		if i == 5 {
			runtime.GC()
			time.Sleep(30 * time.Millisecond)
			baseGoroutines = runtime.NumGoroutine()
		}
	}

	// Give transport maintain goroutines a brief moment to finish exiting.
	deadline := time.Now().Add(2 * time.Second)
	var afterGoroutines int
	for {
		runtime.GC()
		afterGoroutines = runtime.NumGoroutine()
		if afterGoroutines <= baseGoroutines+5 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if afterGoroutines > baseGoroutines+5 {
		t.Fatalf("goroutine leak across 100 Start/Stop cycles: baseline=%d after=%d", baseGoroutines, afterGoroutines)
	}

	// Both fixed ports must be cleanly released.
	for _, addr := range []string{socksAddr, httpAddr} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatalf("listener leaked on %s after 100 cycles: %v", addr, err)
		}
		ln.Close()
	}
}

func TestEndToEndRealServerSOCKS5HTTPProbeDiagnoseCountersAndRedaction(t *testing.T) {
	// Unique canaries embedded in credentials & auth password.
	canaryIDHex := "0123456789abcdef"
	canaryPSKHex := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	canarySecHex := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	canaryAuthPass := "CANARY_ENGINE_PASS_774411"

	uidBytes, _ := hex.DecodeString(canaryIDHex)
	pskBytes, _ := hex.DecodeString(canaryPSKHex)
	secBytes, _ := hex.DecodeString(canarySecHex)
	user := testkit.User{ID: [8]byte(uidBytes), PSK: [32]byte(pskBytes)}
	var secret [32]byte
	copy(secret[:], secBytes)

	// Start a real local protoM server with TCP + UDP enabled.
	srv, err := testkit.NewServer(testkit.ServerConfig{
		Users:         []testkit.User{user},
		DialectSecret: secret,
		Epoch:         "2026-12",
		Listen:        "127.0.0.1:0",
		UDPListen:     "127.0.0.1:0",
		AllowPrivate:  true,
		StrangerMin:   100 * time.Millisecond,
		StrangerMax:   200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("srv.Listen: %v", err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })

	// Start local TCP echo backend.
	tcpEchoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcpEchoLn.Close() })
	go func() {
		for {
			c, err := tcpEchoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Start local HTTP target backend.
	httpBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "hello-from-protom-e2e-"+r.URL.Path)
	}))
	t.Cleanup(httpBackend.Close)

	// Start local UDP echo backend.
	udpEcho, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udpEcho.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := udpEcho.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = udpEcho.WriteToUDP(buf[:n], from)
		}
	}()

	link := makeTestLink("local-srv", srv.Addr().String(), user.ID, user.PSK, secret)
	linkStr := link.String()
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		SOCKS5Auth: &config.SOCKS5Auth{
			Username: "testuser",
			Password: canaryAuthPass,
		},
		Links: []string{linkStr},
	}

	eng := core.NewEngine()
	evCh, unsub := eng.Subscribe()
	defer unsub()

	_, err = eng.Start(context.Background(), core.StartRequest{
		Mode:        core.ModeLocal,
		ProfileID:   "prof-e2e",
		ProfileName: "E2E Profile",
		Config:      cfg,
	})
	if err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() {
		if err := eng.Stop(context.Background()); err != nil {
			t.Fatalf("Engine.Stop: %v", err)
		}
	}()

	// Before any traffic or probe, server state MUST be unknown!
	snap0 := eng.Snapshot()
	if snap0.State != core.StateRunning || snap0.ServerState != core.ServerUnknown {
		t.Fatalf("initial snapshot state=%q server=%q, want running/unknown", snap0.State, snap0.ServerState)
	}

	// 1. Probe -> Reachable and ServerState becomes ok.
	probeRes, err := eng.Probe(context.Background(), nil, 0, core.SocketHooks{})
	if err != nil || !probeRes.Reachable {
		t.Fatalf("Probe failed: res=%+v err=%v", probeRes, err)
	}
	if snap := eng.Snapshot(); snap.ServerState != core.ServerOK {
		t.Fatalf("after Probe ServerState = %q, want ok", snap.ServerState)
	}

	// 2. SOCKS5 CONNECT with RFC 1929 auth through real protoM server.
	payload1 := bytes.Repeat([]byte("SOCKS5-PAYLOAD-1234567890"), 200) // 5000 bytes
	got1, err := socks5EchoWithAuth(snap0.SOCKS5Addr, "testuser", canaryAuthPass, tcpEchoLn.Addr().String(), payload1)
	if err != nil {
		t.Fatalf("SOCKS5 CONNECT failed: %v", err)
	}
	if !bytes.Equal(got1, payload1) {
		t.Fatalf("SOCKS5 echo mismatch: got %d bytes, want %d", len(got1), len(payload1))
	}

	// Transport TX/RX accounting is updated by the mux I/O goroutines when the
	// frames leave/arrive, so the final TX frame can still be in flight when
	// the echo returns. Observe the converged snapshot with a finite deadline.
	snap1 := eng.Snapshot()
	waitForCondition(3*time.Second, func() bool {
		snap1 = eng.Snapshot()
		c := snap1.Counters
		return c.PayloadTxBytes >= int64(len(payload1)) &&
			c.PayloadRxBytes >= int64(len(payload1)) &&
			c.TransportTxBytes >= c.PayloadTxBytes &&
			c.TransportRxBytes >= c.PayloadRxBytes
	})
	if snap1.Counters.PayloadTxBytes < int64(len(payload1)) || snap1.Counters.PayloadRxBytes < int64(len(payload1)) {
		t.Fatalf("SOCKS5 payload counters too low: tx=%d rx=%d want>=%d", snap1.Counters.PayloadTxBytes, snap1.Counters.PayloadRxBytes, len(payload1))
	}
	if snap1.Counters.TransportTxBytes < snap1.Counters.PayloadTxBytes || snap1.Counters.TransportRxBytes < snap1.Counters.PayloadRxBytes {
		t.Fatalf("transport counters should cover payload: transport=(%d,%d) payload=(%d,%d)",
			snap1.Counters.TransportTxBytes, snap1.Counters.TransportRxBytes,
			snap1.Counters.PayloadTxBytes, snap1.Counters.PayloadRxBytes)
	}

	// 3. HTTP CONNECT with Proxy-Authorization through real protoM server.
	payload2 := bytes.Repeat([]byte("HTTP-CONNECT-DATA-"), 150) // 2700 bytes
	got2, err := httpConnectEchoWithAuth(snap0.HTTPAddr, "testuser", canaryAuthPass, tcpEchoLn.Addr().String(), payload2)
	if err != nil {
		t.Fatalf("HTTP CONNECT failed: %v", err)
	}
	if !bytes.Equal(got2, payload2) {
		t.Fatalf("HTTP CONNECT echo mismatch")
	}

	// 4. Plain HTTP proxy request with Proxy-Authorization through real protoM server.
	proxyURL, _ := url.Parse("http://testuser:" + canaryAuthPass + "@" + snap0.HTTPAddr)
	httpCli := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}
	resp, err := httpCli.Get(httpBackend.URL + "/check")
	if err != nil {
		t.Fatalf("HTTP GET via proxy failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	httpCli.CloseIdleConnections()
	if resp.StatusCode != 200 || string(body) != "hello-from-protom-e2e-/check" {
		t.Fatalf("unexpected HTTP proxy response: status=%d body=%q", resp.StatusCode, string(body))
	}

	snap2 := eng.Snapshot()
	waitForCondition(3*time.Second, func() bool {
		snap2 = eng.Snapshot()
		return snap2.Counters.PayloadTxBytes > snap1.Counters.PayloadTxBytes &&
			snap2.Counters.PayloadRxBytes > snap1.Counters.PayloadRxBytes &&
			snap2.Counters.TransportTxBytes > snap1.Counters.TransportTxBytes &&
			snap2.Counters.TransportRxBytes > snap1.Counters.TransportRxBytes
	})
	if snap2.Counters.PayloadTxBytes <= snap1.Counters.PayloadTxBytes || snap2.Counters.PayloadRxBytes <= snap1.Counters.PayloadRxBytes {
		t.Fatalf("payload counters did not increase monotonically: snap1=(%d,%d) snap2=(%d,%d)",
			snap1.Counters.PayloadTxBytes, snap1.Counters.PayloadRxBytes,
			snap2.Counters.PayloadTxBytes, snap2.Counters.PayloadRxBytes)
	}
	if snap2.Counters.TransportTxBytes <= snap1.Counters.TransportTxBytes || snap2.Counters.TransportRxBytes <= snap1.Counters.TransportRxBytes {
		t.Fatalf("transport counters did not increase monotonically: snap1=(%d,%d) snap2=(%d,%d)",
			snap1.Counters.TransportTxBytes, snap1.Counters.TransportRxBytes,
			snap2.Counters.TransportTxBytes, snap2.Counters.TransportRxBytes)
	}

	// 5. SOCKS5 UDP ASSOCIATE through real protoM server -> verifies DirectUDP counters!
	udpMsg := []byte("protom-direct-udp-echo-test")
	udpGot, err := socks5UDPEchoWithAuth(snap0.SOCKS5Addr, "testuser", canaryAuthPass, udpEcho.LocalAddr().(*net.UDPAddr), udpMsg)
	if err != nil {
		t.Fatalf("SOCKS5 UDP ASSOCIATE failed: %v", err)
	}
	if !bytes.Equal(udpGot, udpMsg) {
		t.Fatalf("UDP echo mismatch: got %q, want %q", udpGot, udpMsg)
	}
	snap3 := eng.Snapshot()
	waitForCondition(3*time.Second, func() bool {
		snap3 = eng.Snapshot()
		return snap3.Counters.DirectUDPTxBytes > 0 && snap3.Counters.DirectUDPRxBytes > 0
	})
	if snap3.Counters.DirectUDPTxBytes <= 0 || snap3.Counters.DirectUDPRxBytes <= 0 {
		t.Fatalf("expected direct UDP counters > 0, got tx=%d rx=%d", snap3.Counters.DirectUDPTxBytes, snap3.Counters.DirectUDPRxBytes)
	}
	// Monotonicity check: counters stay >= snap3 after the UDP association has closed.
	time.Sleep(20 * time.Millisecond)
	snap3After := eng.Snapshot()
	if snap3After.Counters.DirectUDPTxBytes < snap3.Counters.DirectUDPTxBytes || snap3After.Counters.DirectUDPRxBytes < snap3.Counters.DirectUDPRxBytes {
		t.Fatalf("direct UDP counters regressed after association close: before=(%d,%d) after=(%d,%d)",
			snap3.Counters.DirectUDPTxBytes, snap3.Counters.DirectUDPRxBytes,
			snap3After.Counters.DirectUDPTxBytes, snap3After.Counters.DirectUDPRxBytes)
	}

	// 6. On-demand Diagnose (cancelable; run quickly with real local server).
	diagCtx, diagCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer diagCancel()
	var progLines []string
	var progMu sync.Mutex
	diagRes, err := eng.Diagnose(diagCtx, nil, 0, core.SocketHooks{}, func(line string) {
		progMu.Lock()
		progLines = append(progLines, line)
		progMu.Unlock()
	})
	if err != nil {
		t.Fatalf("Diagnose failed: %v", err)
	}
	if !diagRes.Connected || !diagRes.UDPDirect || diagRes.Report == "" {
		t.Fatalf("unexpected DiagnoseResult: %+v", diagRes)
	}
	if len(progLines) == 0 {
		t.Fatalf("expected Diagnose progress lines")
	}

	// 7. Canary secret redaction across Snapshot, Events, Diagnose report, and progress lines!
	canaries := []string{canaryIDHex, canaryPSKHex, canarySecHex, canaryAuthPass, linkStr}
	checkNoCanary := func(where, text string) {
		t.Helper()
		for _, c := range canaries {
			if strings.Contains(text, c) {
				t.Fatalf("SECRET LEAK in %s: canary %q found in %q", where, c, text)
			}
		}
	}

	snapJSON, _ := json.Marshal(eng.Snapshot())
	checkNoCanary("Snapshot JSON", string(snapJSON))
	checkNoCanary("Diagnose Report", diagRes.Report)
	for _, l := range progLines {
		checkNoCanary("Diagnose Progress", l)
	}
	for {
		select {
		case ev := <-evCh:
			evJSON, _ := json.Marshal(ev)
			checkNoCanary("Event JSON", string(evJSON))
		default:
			goto doneCanary
		}
	}
doneCanary:
}

func socks5HandshakeAuth(conn net.Conn, user, pass string) error {
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	var sel [2]byte
	if _, err := io.ReadFull(conn, sel[:]); err != nil {
		return err
	}
	if sel[0] != 5 || sel[1] != 2 {
		return fmt.Errorf("unexpected method reply: %v", sel)
	}
	authReq := append([]byte{1, byte(len(user))}, []byte(user)...)
	authReq = append(authReq, byte(len(pass)))
	authReq = append(authReq, []byte(pass)...)
	if _, err := conn.Write(authReq); err != nil {
		return err
	}
	var authRep [2]byte
	if _, err := io.ReadFull(conn, authRep[:]); err != nil {
		return err
	}
	if authRep[1] != 0 {
		return fmt.Errorf("socks5 auth rejected: %v", authRep)
	}
	return nil
}

func socks5EchoWithAuth(proxyAddr, user, pass, targetAddr string, payload []byte) ([]byte, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := socks5HandshakeAuth(conn, user, pass); err != nil {
		return nil, err
	}
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, err
	}
	ip4 := net.ParseIP(host).To4()
	var port uint16
	fmt.Sscanf(portStr, "%d", &port)
	req := []byte{5, 1, 0, 1, ip4[0], ip4[1], ip4[2], ip4[3], byte(port >> 8), byte(port)}
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	var rep [10]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		return nil, err
	}
	if rep[1] != 0 {
		return nil, fmt.Errorf("socks5 connect failed: %d", rep[1])
	}
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	return io.ReadAll(conn)
}

func httpConnectEchoWithAuth(proxyAddr, user, pass, targetAddr string, payload []byte) ([]byte, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	cred := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", targetAddr, targetAddr, cred)
	if _, err := io.WriteString(conn, req); err != nil {
		return nil, err
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.Contains(statusLine, "200") {
		return nil, fmt.Errorf("CONNECT status: %s", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	return io.ReadAll(br)
}

func socks5UDPEchoWithAuth(proxyAddr, user, pass string, target *net.UDPAddr, msg []byte) ([]byte, error) {
	ctrl, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer ctrl.Close()
	ctrl.SetDeadline(time.Now().Add(5 * time.Second))
	if err := socks5HandshakeAuth(ctrl, user, pass); err != nil {
		return nil, err
	}
	// CMD 0x03 = UDP ASSOCIATE.
	if _, err := ctrl.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return nil, err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(ctrl, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[1] != 0 || hdr[3] != 1 {
		return nil, fmt.Errorf("unexpected UDP associate reply: %v", hdr)
	}
	var addrPort [6]byte
	if _, err := io.ReadFull(ctrl, addrPort[:]); err != nil {
		return nil, err
	}
	relayAddr := &net.UDPAddr{
		IP:   net.IP(addrPort[:4]),
		Port: int(addrPort[4])<<8 | int(addrPort[5]),
	}
	uconn, err := net.DialUDP("udp", nil, relayAddr)
	if err != nil {
		return nil, err
	}
	defer uconn.Close()
	uconn.SetDeadline(time.Now().Add(5 * time.Second))

	dstIP := target.IP.To4()
	pkt := []byte{0, 0, 0, 1, dstIP[0], dstIP[1], dstIP[2], dstIP[3], byte(target.Port >> 8), byte(target.Port)}
	pkt = append(pkt, msg...)
	if _, err := uconn.Write(pkt); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := uconn.Read(buf)
	if err != nil {
		return nil, err
	}
	if n < 10 {
		return nil, fmt.Errorf("short UDP reply: %d", n)
	}
	return append([]byte(nil), buf[10:n]...), nil
}
