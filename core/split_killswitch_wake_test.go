package core_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM/apis/testkit"
	"github.com/dracula-q/protoM-client/core"
)

func TestSplitMatcher_ValidationAndRules(t *testing.T) {
	// Valid configs.
	for _, cfg := range []core.SplitTunnelConfig{
		{},
		{Mode: core.SplitTunnelDisabled},
		{Mode: "  EXCLUDE ", Domains: []string{"example.com", ".sub.test", "*.wild.test", "localhost."}, CIDRs: []string{"10.0.0.0/8", "192.168.1.5", "2001:db8::/32", "2001:db8::1"}, Apps: []string{"com.bank.app"}},
		{Mode: core.SplitTunnelInclude, Domains: []string{"vpn.example"}, CIDRs: []string{"::ffff:192.0.2.1"}},
	} {
		m, err := core.NewSplitMatcher(cfg)
		if err != nil {
			t.Fatalf("expected valid config %+v, got error: %v", cfg, err)
		}
		if err := m.Validate(); err != nil {
			t.Fatalf("matcher.Validate failed: %v", err)
		}
	}

	// Invalid configs.
	invalid := []core.SplitTunnelConfig{
		{Mode: "bogus"},
		{Mode: core.SplitTunnelExclude, Domains: []string{"http://example.com"}},
		{Mode: core.SplitTunnelExclude, Domains: []string{"example.com:443"}},
		{Mode: core.SplitTunnelExclude, Domains: []string{"a.*.example.com"}},
		{Mode: core.SplitTunnelExclude, Domains: []string{"*."}},
		{Mode: core.SplitTunnelExclude, Domains: []string{"."}},
		{Mode: core.SplitTunnelExclude, Domains: []string{"-bad.example.com"}},
		{Mode: core.SplitTunnelExclude, CIDRs: []string{"not-an-ip"}},
		{Mode: core.SplitTunnelExclude, CIDRs: []string{"10.0.0.0/33"}},
	}
	for _, cfg := range invalid {
		if err := core.ValidateSplitTunnel(cfg); err == nil {
			t.Fatalf("expected validation error for %+v", cfg)
		}
		if _, err := core.NewSplitMatcher(cfg); err == nil {
			t.Fatalf("expected NewSplitMatcher error for %+v", cfg)
		}
	}

	// Exclude mode behavior.
	excl, err := core.NewSplitMatcher(core.SplitTunnelConfig{
		Mode:    core.SplitTunnelExclude,
		Domains: []string{"example.com", ".dot.test", "*.wild.test"},
		CIDRs:   []string{"10.0.0.0/8", "198.51.100.7", "fd00::/8"},
		Apps:    []string{"org.example.direct"},
	})
	if err != nil {
		t.Fatalf("NewSplitMatcher exclude: %v", err)
	}
	if len(excl.Config().Apps) != 1 || excl.Config().Apps[0] != "org.example.direct" {
		t.Fatalf("Apps not preserved: %+v", excl.Config().Apps)
	}
	casesExcl := []struct {
		host string
		ip   string
		want bool
	}{
		{"example.com", "", true},
		{"EXAMPLE.COM.", "", true},
		{"sub.example.com", "", true},
		{"a.b.example.com", "", true},
		{"notexample.com", "", false},
		{"example.com.evil.com", "", false},
		{"dot.test", "", true},
		{"sub.dot.test", "", true},
		{"notdot.test", "", false},
		{"sub.wild.test", "", true},
		{"a.b.wild.test", "", true},
		{"wild.test", "", false},
		{"", "10.1.2.3", true},
		{"10.9.8.7", "", true},
		{"", "198.51.100.7", true},
		{"198.51.100.8", "", false},
		{"", "fd12::1", true},
		{"[fd12::2]", "", true},
		{"", "203.0.113.1", false},
	}
	for _, tc := range casesExcl {
		var ip netip.Addr
		if tc.ip != "" {
			ip = netip.MustParseAddr(tc.ip)
		}
		if got := excl.ShouldDirect(tc.host, ip); got != tc.want {
			t.Errorf("exclude ShouldDirect(%q, %q) = %v, want %v", tc.host, tc.ip, got, tc.want)
		}
	}

	// DNS-learned IP caching in exclude mode.
	resolvedIP := netip.MustParseAddr("203.0.113.55")
	if excl.ShouldDirect("", resolvedIP) {
		t.Fatalf("expected uncached IP to use VPN before RecordDNS")
	}
	excl.RecordDNS("api.example.com", []netip.Addr{resolvedIP}, 2*time.Minute)
	if !excl.ShouldDirect("", resolvedIP) {
		t.Fatalf("expected DNS-learned excluded IP to route direct")
	}
	// Non-matching domain should NOT be recorded.
	otherIP := netip.MustParseAddr("203.0.113.66")
	excl.RecordDNS("other.invalid", []netip.Addr{otherIP}, 2*time.Minute)
	if excl.ShouldDirect("", otherIP) {
		t.Fatalf("expected non-matching domain IP not to be cached")
	}

	// Include mode behavior (ONLY matching domains/CIDRs use VPN; everything else goes direct).
	incl, err := core.NewSplitMatcher(core.SplitTunnelConfig{
		Mode:    core.SplitTunnelInclude,
		Domains: []string{"vpn.example"},
		CIDRs:   []string{"198.51.100.0/24"},
	})
	if err != nil {
		t.Fatalf("NewSplitMatcher include: %v", err)
	}
	if incl.ShouldDirect("vpn.example", netip.Addr{}) {
		t.Fatalf("include mode: vpn.example should use VPN (ShouldDirect=false)")
	}
	if incl.ShouldDirect("sub.vpn.example", netip.Addr{}) {
		t.Fatalf("include mode: sub.vpn.example should use VPN (ShouldDirect=false)")
	}
	if !incl.ShouldDirect("direct.example", netip.Addr{}) {
		t.Fatalf("include mode: direct.example should go direct (ShouldDirect=true)")
	}
	if incl.ShouldDirect("", netip.MustParseAddr("198.51.100.42")) {
		t.Fatalf("include mode: included CIDR should use VPN (ShouldDirect=false)")
	}
	if !incl.ShouldDirect("", netip.MustParseAddr("203.0.113.42")) {
		t.Fatalf("include mode: non-included IP should go direct (ShouldDirect=true)")
	}
	incl.RecordDNS("sub.vpn.example", []netip.Addr{netip.MustParseAddr("203.0.113.42")}, time.Minute)
	if incl.ShouldDirect("", netip.MustParseAddr("203.0.113.42")) {
		t.Fatalf("include mode: DNS-learned included IP should use VPN (ShouldDirect=false)")
	}

	// Concurrent safety under -race.
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ip := netip.AddrFrom4([4]byte{203, 0, 113, byte(id + 1)})
			for i := 0; i < 100; i++ {
				excl.RecordDNS("sub.example.com", []netip.Addr{ip}, time.Minute)
				_ = excl.ShouldDirect("", ip)
				_ = excl.ShouldDirect("sub.example.com", netip.Addr{})
			}
		}(g)
	}
	wg.Wait()
}

func startLocalProtoMServer(t *testing.T) (*testkit.Server, *config.Client) {
	t.Helper()
	u, sec := randomKeys(t)
	srv, err := testkit.NewServer(testkit.ServerConfig{
		Users:         []testkit.User{u},
		DialectSecret: sec,
		Epoch:         "2026-12",
		Listen:        "127.0.0.1:0",
		AllowPrivate:  true,
		StrangerMin:   100 * time.Millisecond,
		StrangerMax:   200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })

	link := makeTestLink("srv-1", srv.Addr().String(), u.ID, u.PSK, sec)
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links:  []string{link.String()},
	}
	return srv, cfg
}

func TestEngine_SplitTunnelSOCKS5AndHTTP(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	directHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "via-direct")
	}))
	defer directHTTP.Close()
	directAddr := directHTTP.Listener.Addr().String()

	tunnelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "via-tunnel")
	}))
	defer tunnelHTTP.Close()
	tunnelAddr := tunnelHTTP.Listener.Addr().String()

	var directDials atomic.Int32
	eng := core.NewEngine()
	defer eng.Stop(context.Background())

	// Invalid split tunnel config must fail Start with invalid_split_tunnel.
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:        core.ModeLocal,
		Config:      cfg,
		SplitTunnel: core.SplitTunnelConfig{Mode: "invalid-mode"},
	}); err == nil {
		t.Fatal("expected invalid split tunnel mode to fail Start")
	} else {
		var ce *core.CodedError
		if !errors.As(err, &ce) || ce.Code != "invalid_split_tunnel" {
			t.Fatalf("expected CodedError invalid_split_tunnel, got %v", err)
		}
	}

	_, err := eng.Start(context.Background(), core.StartRequest{
		Mode:   core.ModeLocal,
		Config: cfg,
		SplitTunnel: core.SplitTunnelConfig{
			Mode:    core.SplitTunnelExclude,
			Domains: []string{"direct.local"},
		},
		Hooks: core.SocketHooks{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, _, _ := net.SplitHostPort(addr)
				if host == "direct.local" {
					directDials.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, directAddr)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
	})
	if err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}

	snap := eng.Snapshot()
	proxyURL, _ := url.Parse("http://" + snap.HTTPAddr)
	cli := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   3 * time.Second,
	}

	// Excluded domain -> direct dial (never enters protoM tunnel).
	resp, err := cli.Get("http://direct.local/check")
	if err != nil {
		t.Fatalf("GET direct.local: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "via-direct" {
		t.Fatalf("got %q, want via-direct", b)
	}
	if directDials.Load() != 1 {
		t.Fatalf("expected 1 direct dial, got %d", directDials.Load())
	}

	// Non-excluded IP -> goes through protoM tunnel.
	resp2, err := cli.Get("http://" + tunnelAddr + "/check")
	if err != nil {
		t.Fatalf("GET tunnel backend: %v", err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(b2) != "via-tunnel" {
		t.Fatalf("got %q, want via-tunnel", b2)
	}
	if directDials.Load() != 1 {
		t.Fatalf("non-excluded target unexpectedly used direct dial (%d)", directDials.Load())
	}
}

type spyKillSwitchHook struct {
	mu             sync.Mutex
	engageCalls    int
	disengageCalls int
	lastBypassIPs  []netip.Addr
	order          *[]string
	engageErr      error
	disengageErr   error
}

func (k *spyKillSwitchHook) Engage(bypassIPs []netip.Addr) error {
	k.mu.Lock()
	k.engageCalls++
	k.lastBypassIPs = append([]netip.Addr(nil), bypassIPs...)
	if k.order != nil {
		*k.order = append(*k.order, "ks.engage")
	}
	err := k.engageErr
	k.mu.Unlock()
	return err
}

func (k *spyKillSwitchHook) Disengage() error {
	k.mu.Lock()
	k.disengageCalls++
	if k.order != nil {
		*k.order = append(*k.order, "ks.disengage")
	}
	err := k.disengageErr
	k.mu.Unlock()
	return err
}

type orderedTunHook struct {
	mu      sync.Mutex
	onFatal func(error)
	order   *[]string
	fail    error
	lastReq core.TunStartRequest
}

type orderedTunSession struct {
	mu    *sync.Mutex
	order *[]string
}

func (s *orderedTunSession) Close() error {
	s.mu.Lock()
	if s.order != nil {
		*s.order = append(*s.order, "tun.close")
	}
	s.mu.Unlock()
	return nil
}

func (h *orderedTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	h.mu.Lock()
	h.lastReq = req
	h.onFatal = req.OnFatal
	if h.order != nil {
		*h.order = append(*h.order, "tun.start")
	}
	fail := h.fail
	h.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	return &orderedTunSession{mu: &h.mu, order: h.order}, nil
}

func (h *orderedTunHook) triggerFatal(err error) {
	h.mu.Lock()
	fn := h.onFatal
	h.mu.Unlock()
	if fn != nil {
		fn(err)
	}
}

func waitForSessionState(t *testing.T, ch <-chan core.Event, sid uint64, want core.State) core.Event {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.SessionID == sid && ev.State == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for session %d state %s", sid, want)
		}
	}
}

func TestEngine_KillSwitchLifecycle(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	var order []string
	ks := &spyKillSwitchHook{order: &order}
	tun := &orderedTunHook{order: &order}

	eng := core.NewEngine()
	evCh, unsub := eng.Subscribe()
	defer unsub()

	// 1. Start in ModeTUN with KillSwitch enabled.
	sid1, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	})
	if err != nil {
		t.Fatalf("Start #1: %v", err)
	}
	if !tun.lastReq.HijackDNS {
		t.Fatalf("expected HijackDNS=true by default in ModeTUN")
	}
	if eng.Snapshot().KillSwitchActive {
		t.Fatalf("KillSwitchActive should be false while running")
	}

	// 2. Trigger unexpected fatal TUN EOF -> Kill Switch MUST engage BEFORE TUN close.
	tun.triggerFatal(io.EOF)
	ev := waitForSessionState(t, evCh, sid1, core.StateFailed)
	if !ev.KillSwitchActive {
		t.Fatalf("expected StateFailed event to have KillSwitchActive=true")
	}
	snap := eng.Snapshot()
	if !snap.KillSwitchActive {
		t.Fatalf("expected Snapshot.KillSwitchActive=true after fatal TUN error")
	}
	ks.mu.Lock()
	if ks.engageCalls != 1 || ks.disengageCalls != 0 {
		t.Fatalf("ks calls = engage:%d disengage:%d, want 1 and 0", ks.engageCalls, ks.disengageCalls)
	}
	if len(ks.lastBypassIPs) == 0 || ks.lastBypassIPs[0] != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("expected server bypass IP 127.0.0.1, got %v", ks.lastBypassIPs)
	}
	// Verify Engage happened before TUN Close.
	engageIdx, closeIdx := -1, -1
	for i, step := range order {
		if step == "ks.engage" && engageIdx < 0 {
			engageIdx = i
		}
		if step == "tun.close" && closeIdx < 0 {
			closeIdx = i
		}
	}
	ks.mu.Unlock()
	if engageIdx < 0 || closeIdx < 0 || engageIdx > closeIdx {
		t.Fatalf("expected ks.engage before tun.close, order=%v", order)
	}

	// 3. Starting a new session that FAILS while KillSwitch is enabled -> stays engaged!
	tun.mu.Lock()
	tun.fail = errors.New("tun unavailable")
	tun.mu.Unlock()
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	}); err == nil {
		t.Fatal("expected Start #2 to fail")
	}
	if !eng.Snapshot().KillSwitchActive {
		t.Fatalf("KillSwitchActive must stay true when Start fails with KillSwitch enabled")
	}
	ks.mu.Lock()
	if ks.disengageCalls != 0 {
		t.Fatalf("Disengage must not be called when Start fails with KillSwitch enabled, got %d", ks.disengageCalls)
	}
	ks.mu.Unlock()

	// 4. Starting a new session that SUCCEEDS -> disengages Kill Switch AFTER TUN starts!
	tun.mu.Lock()
	tun.fail = nil
	order = nil
	tun.mu.Unlock()
	sid3, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	})
	if err != nil {
		t.Fatalf("Start #3: %v", err)
	}
	evRun := waitForSessionState(t, evCh, sid3, core.StateRunning)
	if evRun.KillSwitchActive || eng.Snapshot().KillSwitchActive {
		t.Fatalf("expected KillSwitchActive=false once new session is running")
	}
	ks.mu.Lock()
	if ks.disengageCalls != 1 {
		t.Fatalf("expected Disengage called once on reconnect handoff, got %d", ks.disengageCalls)
	}
	// Verify tun.start preceded ks.disengage.
	if len(order) < 2 || order[0] != "tun.start" || order[1] != "ks.disengage" {
		t.Fatalf("expected tun.start before ks.disengage, got order=%v", order)
	}
	ks.mu.Unlock()

	// 5. Intentional Stop while running -> MUST NOT engage Kill Switch.
	if err := eng.Stop(context.Background()); err != nil {
		t.Fatalf("intentional Stop: %v", err)
	}
	if eng.Snapshot().KillSwitchActive {
		t.Fatalf("intentional Stop must leave KillSwitchActive=false")
	}
	ks.mu.Lock()
	if ks.engageCalls != 1 {
		t.Fatalf("intentional Stop must not engage Kill Switch, engageCalls=%d", ks.engageCalls)
	}
	ks.mu.Unlock()

	// 6. Trigger fatal error again and verify manual DisengageKillSwitch() works & is idempotent.
	sid4, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	})
	if err != nil {
		t.Fatalf("Start #4: %v", err)
	}
	tun.triggerFatal(io.EOF)
	waitForSessionState(t, evCh, sid4, core.StateFailed)
	if !eng.Snapshot().KillSwitchActive {
		t.Fatal("expected KillSwitchActive=true")
	}
	if err := eng.DisengageKillSwitch(); err != nil {
		t.Fatalf("DisengageKillSwitch: %v", err)
	}
	if eng.Snapshot().KillSwitchActive {
		t.Fatal("expected KillSwitchActive=false after DisengageKillSwitch")
	}
	// Idempotent second call.
	if err := eng.DisengageKillSwitch(); err != nil {
		t.Fatalf("second DisengageKillSwitch: %v", err)
	}

	// 7. Trigger fatal error once more and verify intentional Stop() from StateFailed disengages Kill Switch.
	sid5, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	})
	if err != nil {
		t.Fatalf("Start #5: %v", err)
	}
	tun.triggerFatal(io.EOF)
	waitForSessionState(t, evCh, sid5, core.StateFailed)
	if !eng.Snapshot().KillSwitchActive {
		t.Fatal("expected KillSwitchActive=true before Stop")
	}
	if err := eng.Stop(context.Background()); err != nil {
		t.Fatalf("Stop from StateFailed: %v", err)
	}
	snap = eng.Snapshot()
	if snap.State != core.StateIdle || snap.KillSwitchActive {
		t.Fatalf("expected Idle + KillSwitchActive=false after Stop, got state=%s ks=%v", snap.State, snap.KillSwitchActive)
	}
}

func TestEngine_OnNetworkOrPowerChange(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok-after-wake")
	}))
	defer backend.Close()

	eng := core.NewEngine()
	defer eng.Stop(context.Background())

	// Calling when idle must be a safe no-op.
	eng.OnNetworkOrPowerChange()

	evCh, unsub := eng.Subscribe()
	defer unsub()

	var notices atomic.Int32
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:   core.ModeLocal,
		Config: cfg,
		Notice: func(string) { notices.Add(1) },
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	snap := eng.Snapshot()
	proxyURL, _ := url.Parse("http://" + snap.HTTPAddr)
	cli := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   3 * time.Second,
	}

	// Prime the transport pool with one request.
	resp, err := cli.Get(backend.URL)
	if err != nil {
		t.Fatalf("initial GET: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	if eng.Snapshot().Counters.PoolConns == 0 {
		t.Fatalf("expected active pooled transport connection before wake")
	}

	// Drain earlier events before triggering wake.
drain:
	for {
		select {
		case <-evCh:
		default:
			break drain
		}
	}

	// Trigger power/network change recovery.
	eng.OnNetworkOrPowerChange()

	if eng.Snapshot().Counters.PoolConns != 0 {
		t.Fatalf("expected PoolConns == 0 immediately after OnNetworkOrPowerChange, got %d", eng.Snapshot().Counters.PoolConns)
	}
	if notices.Load() == 0 {
		t.Fatalf("expected Notice callback to be invoked on wake recovery")
	}

	select {
	case ev := <-evCh:
		if ev.State != core.StateRunning || ev.Notice == "" {
			t.Fatalf("expected running event with informative Notice, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for wake recovery event")
	}

	// Immediate subsequent request must dial fresh and succeed without hanging.
	resp2, err := cli.Get(backend.URL)
	if err != nil {
		t.Fatalf("GET after wake recovery: %v", err)
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(body) != "ok-after-wake" {
		t.Fatalf("got %q, want ok-after-wake", body)
	}

	// Concurrent stress test under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				eng.OnNetworkOrPowerChange()
			}
		}()
	}
	wg.Wait()
}

func TestSplitTunnelExcludePrefixesAndTunStartKillSwitch(t *testing.T) {
	cfg := core.SplitTunnelConfig{
		Mode:  core.SplitTunnelExclude,
		CIDRs: []string{"10.0.0.0/8", "192.168.1.50", "10.0.0.1/8", "2001:db8::1", "[2001:db8::1]", "fd00::/8"},
	}
	pfxs, err := cfg.ExcludePrefixes()
	if err != nil {
		t.Fatalf("ExcludePrefixes: %v", err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("192.168.1.50/32"),
		netip.MustParsePrefix("2001:db8::1/128"),
		netip.MustParsePrefix("fd00::/8"),
	}
	if len(pfxs) != len(want) {
		t.Fatalf("ExcludePrefixes = %v, want %v", pfxs, want)
	}
	for i := range want {
		if pfxs[i] != want[i] {
			t.Fatalf("ExcludePrefixes[%d] = %v, want %v", i, pfxs[i], want[i])
		}
	}

	// Include and disabled modes must NOT emit exclude bypass prefixes.
	for _, mode := range []core.SplitTunnelMode{core.SplitTunnelDisabled, core.SplitTunnelInclude} {
		out, err := (core.SplitTunnelConfig{Mode: mode, CIDRs: []string{"10.0.0.0/8"}}).ExcludePrefixes()
		if err != nil || len(out) != 0 {
			t.Fatalf("mode %q ExcludePrefixes = (%v, %v), want (nil, nil)", mode, out, err)
		}
	}

	// Verify Engine.Start propagates KillSwitch into TunStartRequest.
	_, cliCfg := startLocalProtoMServer(t)
	eng := core.NewEngine()
	defer eng.Stop(context.Background())

	var gotTunKS bool
	hook := &captureTunHook{
		onStart: func(req core.TunStartRequest) {
			gotTunKS = req.KillSwitch
		},
	}
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cliCfg,
		SkipLocalListeners: true,
		TunHook:            hook,
		KillSwitch:         true,
	}); err != nil {
		t.Fatalf("Start TUN: %v", err)
	}
	if !gotTunKS {
		t.Fatalf("expected TunStartRequest.KillSwitch=true")
	}
}

type captureTunHook struct {
	onStart func(core.TunStartRequest)
}

func (h *captureTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	if h.onStart != nil {
		h.onStart(req)
	}
	return nopTunSession{}, nil
}

type nopTunSession struct{}

func (nopTunSession) Close() error { return nil }

type handoffKSHook struct {
	mu          sync.Mutex
	order       *[]string
	updateCalls [][]netip.Addr
}

func (k *handoffKSHook) Engage(bypassIPs []netip.Addr) error {
	k.mu.Lock()
	*k.order = append(*k.order, "ks.engage")
	k.mu.Unlock()
	return nil
}

func (k *handoffKSHook) Disengage() error {
	k.mu.Lock()
	*k.order = append(*k.order, "ks.disengage")
	k.mu.Unlock()
	return nil
}

func (k *handoffKSHook) UpdateBypassIPs(ips []netip.Addr) error {
	k.mu.Lock()
	*k.order = append(*k.order, "ks.update_bypass")
	k.updateCalls = append(k.updateCalls, append([]netip.Addr(nil), ips...))
	k.mu.Unlock()
	return nil
}

type handoffTunSession struct {
	mu           *sync.Mutex
	order        *[]string
	updateCalls  *[][]netip.Addr
	blockClose   chan struct{}
	closeEntered chan struct{}
}

func (s *handoffTunSession) Close() error {
	if s.closeEntered != nil {
		select {
		case s.closeEntered <- struct{}{}:
		default:
		}
	}
	if s.blockClose != nil {
		<-s.blockClose
	}
	s.mu.Lock()
	*s.order = append(*s.order, "tun.close")
	s.mu.Unlock()
	return nil
}

func (s *handoffTunSession) UpdateBypassIPs(ips []netip.Addr) error {
	s.mu.Lock()
	*s.order = append(*s.order, "tun.update_bypass")
	*s.updateCalls = append(*s.updateCalls, append([]netip.Addr(nil), ips...))
	s.mu.Unlock()
	return nil
}

type handoffTunHook struct {
	mu           sync.Mutex
	onFatal      func(error)
	order        *[]string
	updateCalls  [][]netip.Addr
	blockClose   chan struct{}
	closeEntered chan struct{}
}

func (h *handoffTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	h.mu.Lock()
	h.onFatal = req.OnFatal
	*h.order = append(*h.order, "tun.start")
	bc := h.blockClose
	ce := h.closeEntered
	h.mu.Unlock()
	return &handoffTunSession{
		mu:           &h.mu,
		order:        h.order,
		updateCalls:  &h.updateCalls,
		blockClose:   bc,
		closeEntered: ce,
	}, nil
}

func TestEngine_KillSwitchBypassHandoffBothDirections(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	var order []string
	ks := &handoffKSHook{order: &order}
	tun := &handoffTunHook{order: &order}

	eng := core.NewEngine()
	evCh, unsub := eng.Subscribe()
	defer unsub()

	// 1. Start session #1 with KillSwitch enabled.
	sid1, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	})
	if err != nil {
		t.Fatalf("Start #1: %v", err)
	}

	// 2. Direction A: fatal TUN error -> ks.engage -> tun.close -> ks.update_bypass.
	tun.mu.Lock()
	fatalFn := tun.onFatal
	tun.mu.Unlock()
	fatalFn(io.EOF)
	waitForSessionState(t, evCh, sid1, core.StateFailed)

	ks.mu.Lock()
	if len(ks.updateCalls) != 1 || len(ks.updateCalls[0]) == 0 {
		t.Fatalf("expected ks.UpdateBypassIPs after tun.close, got %v", ks.updateCalls)
	}
	wantDirA := []string{"tun.start", "ks.engage", "tun.close", "ks.update_bypass"}
	if len(order) != len(wantDirA) {
		t.Fatalf("Direction A order = %v, want %v", order, wantDirA)
	}
	for i := range wantDirA {
		if order[i] != wantDirA[i] {
			t.Fatalf("Direction A order = %v, want %v", order, wantDirA)
		}
	}
	ks.mu.Unlock()

	// 3. Direction B: reconnect while KillSwitch active -> tun.start -> ks.disengage -> tun.update_bypass.
	order = nil
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	}); err != nil {
		t.Fatalf("Start #2: %v", err)
	}
	defer eng.Stop(context.Background())

	tun.mu.Lock()
	if len(tun.updateCalls) != 1 || len(tun.updateCalls[0]) == 0 {
		t.Fatalf("expected tun.UpdateBypassIPs after ks.disengage, got %v", tun.updateCalls)
	}
	wantDirB := []string{"tun.start", "ks.disengage", "tun.update_bypass"}
	if len(order) != len(wantDirB) {
		t.Fatalf("Direction B order = %v, want %v", order, wantDirB)
	}
	for i := range wantDirB {
		if order[i] != wantDirB[i] {
			t.Fatalf("Direction B order = %v, want %v", order, wantDirB)
		}
	}
	tun.mu.Unlock()
}

func TestEngine_ConcurrentStopDuringFatalErrorDisengagesKillSwitch(t *testing.T) {
	_, cfg := startLocalProtoMServer(t)

	var order []string
	ks := &handoffKSHook{order: &order}
	blockClose := make(chan struct{})
	closeEntered := make(chan struct{}, 1)
	tun := &handoffTunHook{
		order:        &order,
		blockClose:   blockClose,
		closeEntered: closeEntered,
	}

	eng := core.NewEngine()
	if _, err := eng.Start(context.Background(), core.StartRequest{
		Mode:               core.ModeTUN,
		Config:             cfg,
		SkipLocalListeners: true,
		TunHook:            tun,
		KillSwitch:         true,
		KillSwitchHook:     ks,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Trigger fatal TUN error; handleFatalSessionError moves engine to StateStopping
	// and blocks inside tun.close.
	tun.mu.Lock()
	fatalFn := tun.onFatal
	tun.mu.Unlock()
	fatalFn(io.EOF)

	select {
	case <-closeEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for handleFatalSessionError to enter tun.close")
	}

	// Call Stop() concurrently while engine is in StateStopping.
	stopErrCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		stopErrCh <- eng.Stop(ctx)
	}()

	// Give Stop() a moment to park on <-sess.stopDone, then release tun.close.
	time.Sleep(30 * time.Millisecond)
	close(blockClose)

	select {
	case err := <-stopErrCh:
		if err != nil {
			t.Fatalf("concurrent Stop returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent Stop timed out")
	}

	snap := eng.Snapshot()
	if snap.State != core.StateIdle {
		t.Fatalf("Snapshot.State = %s after concurrent Stop, want StateIdle", snap.State)
	}
	if snap.KillSwitchActive {
		t.Fatal("Snapshot.KillSwitchActive = true after concurrent Stop; Kill Switch was not disengaged!")
	}
}
