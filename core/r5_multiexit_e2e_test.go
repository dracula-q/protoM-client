package core_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
)

func startNamedProtoMExit(t *testing.T, name string) (string, func()) {
	t.Helper()
	rawLink, srv := startTestProtoMServer(t)
	link, err := config.ParseLink(rawLink)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	link.Name = name
	return link.String(), func() { _ = srv.Close() }
}

func openHTTPConnect(t *testing.T, proxyAddr, targetAddr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy %s: %v", proxyAddr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		t.Fatalf("write CONNECT: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		t.Fatalf("read CONNECT response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		t.Fatalf("CONNECT %s status = %d, want 200", targetAddr, resp.StatusCode)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn
}

func tryHTTPConnectStatus(proxyAddr, targetAddr string) (int, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// TestR5_ThreeControlledExitsLiveReloadStrictFailClosedAndTwoAppsSameTarget verifies:
//   - 3 controlled local protoM exits (Exit-A, Exit-B, Exit-C) with active=0 (all exits active)
//   - Live atomic ReloadRouting: existing open TCP stream stays on Exit-A while NEW stream moves to Exit-B
//   - Strict fail-closed when pinned Exit-B goes down even with failover=true (never leaks to Exit-A/C/Direct!)
//   - Two different app paths targeting the SAME echo server route to distinct exits (Exit-A vs Exit-C),
//     and unknown process owner fails closed!
func TestR5_ThreeControlledExitsLiveReloadStrictFailClosedAndTwoAppsSameTarget(t *testing.T) {
	linkA, _ := startNamedProtoMExit(t, "Exit-A")
	linkB, stopB := startNamedProtoMExit(t, "Exit-B")
	linkC, _ := startNamedProtoMExit(t, "Exit-C")

	echoAddr, _ := startEchoTCPServer(t)
	echoTarget := echoAddr.String()

	failoverTrue := true
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links:  []string{linkA, linkB, linkC},
		Balance: config.Balance{
			Mode:     "site",
			Active:   0, // R5: active=0 means all 3 exits
			Failover: &failoverTrue,
		},
	}

	var mu sync.Mutex
	currentApp := "/opt/a/client"
	returnUnknown := false
	procResolver := func(network string, src, dst netip.AddrPort) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		if returnUnknown {
			return "", false
		}
		return currentApp, true
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Initial policy: app /opt/a/client -> Exit-A, app /opt/c/client -> Exit-C (both strict).
	initRouting := &core.RoutingConfig{
		DefaultAction: core.RouteActionProxy,
		Rules: []core.RouteRule{
			{
				ID:     "pin-a",
				Name:   "App A -> Exit-A",
				Apps:   []string{"/opt/a/client"},
				Action: core.ServerAction("Exit-A"),
				Strict: true,
			},
			{
				ID:     "pin-c",
				Name:   "App C -> Exit-C",
				Apps:   []string{"/opt/c/client"},
				Action: core.ServerAction("Exit-C"),
				Strict: true,
			},
		},
	}

	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:            core.ModeLocal,
		ProfileID:       "r5-multi-exit",
		ProfileName:     "Three Exits",
		Config:          cfg,
		Routing:         initRouting,
		ProcessResolver: procResolver,
	}); err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() { _ = eng.Stop(context.Background()) }()

	httpAddr := eng.Snapshot().HTTPAddr

	// 1. Open long-lived TCP stream #1 from /opt/a/client -> Exit-A.
	conn1 := openHTTPConnect(t, httpAddr, echoTarget)
	defer conn1.Close()
	if _, err := conn1.Write([]byte("ping-before-reload\n")); err != nil {
		t.Fatalf("conn1 write 1: %v", err)
	}
	r1 := bufio.NewReader(conn1)
	if line, err := r1.ReadString('\n'); err != nil || line != "ping-before-reload\n" {
		t.Fatalf("conn1 echo 1 = (%q, %v)", line, err)
	}

	// 2. While conn1 is OPEN, atomically reload policy so /opt/a/client now routes to Exit-B!
	reloadedRouting := &core.RoutingConfig{
		DefaultAction: core.RouteActionProxy,
		Rules: []core.RouteRule{
			{
				ID:     "pin-a-reloaded",
				Name:   "App A -> Exit-B",
				Apps:   []string{"/opt/a/client"},
				Action: core.ServerAction("Exit-B"),
				Strict: true,
			},
			{
				ID:     "pin-c",
				Name:   "App C -> Exit-C",
				Apps:   []string{"/opt/c/client"},
				Action: core.ServerAction("Exit-C"),
				Strict: true,
			},
		},
	}
	relRes, err := eng.ReloadRouting(reloadedRouting, core.SplitTunnelConfig{})
	if err != nil || !relRes.Applied || relRes.Status != core.RoutingStatusActive {
		t.Fatalf("ReloadRouting: (%+v, %v)", relRes, err)
	}

	// Verify existing stream #1 STILL flows cleanly on its original route (Exit-A)!
	if _, err := conn1.Write([]byte("ping-after-reload\n")); err != nil {
		t.Fatalf("conn1 write 2 after reload: %v", err)
	}
	if line, err := r1.ReadString('\n'); err != nil || line != "ping-after-reload\n" {
		t.Fatalf("conn1 echo 2 after reload = (%q, %v)", line, err)
	}

	// 3. Open NEW stream #2 from /opt/a/client -> MUST take Exit-B!
	conn2 := openHTTPConnect(t, httpAddr, echoTarget)
	if _, err := conn2.Write([]byte("via-exit-b\n")); err != nil {
		conn2.Close()
		t.Fatalf("conn2 write: %v", err)
	}
	if line, err := bufio.NewReader(conn2).ReadString('\n'); err != nil || line != "via-exit-b\n" {
		conn2.Close()
		t.Fatalf("conn2 echo = (%q, %v)", line, err)
	}
	conn2.Close()

	// 4. Open stream #3 from /opt/c/client to the EXACT SAME target -> MUST take Exit-C!
	mu.Lock()
	currentApp = "/opt/c/client"
	mu.Unlock()
	conn3 := openHTTPConnect(t, httpAddr, echoTarget)
	if _, err := conn3.Write([]byte("via-exit-c\n")); err != nil {
		conn3.Close()
		t.Fatalf("conn3 write: %v", err)
	}
	if line, err := bufio.NewReader(conn3).ReadString('\n'); err != nil || line != "via-exit-c\n" {
		conn3.Close()
		t.Fatalf("conn3 echo = (%q, %v)", line, err)
	}
	conn3.Close()

	// Verify ConnectionTracker recorded distinct exits Exit-A, Exit-B, and Exit-C for the same target!
	conns := eng.Connections()
	sawExit := map[string]bool{}
	for _, cr := range conns {
		sawExit[cr.Outbound] = true
	}
	for _, want := range []string{"Exit-A", "Exit-B", "Exit-C"} {
		if !sawExit[want] {
			t.Fatalf("expected ConnectionTracker to observe outbound %q across 3 exits, saw=%v", want, sawExit)
		}
	}

	// 5. Unknown process owner under strict app rules MUST fail closed (403 Forbidden, never silent direct/proxy)!
	mu.Lock()
	returnUnknown = true
	mu.Unlock()
	if st, err := tryHTTPConnectStatus(httpAddr, echoTarget); err == nil && st == http.StatusOK {
		t.Fatalf("R4 fail-closed violation: unknown process owner succeeded with HTTP 200 under strict app rules!")
	}

	// 6. Stop Exit-B and test strict pin for /opt/a/client -> MUST fail closed even with failover=true!
	stopB()
	mu.Lock()
	returnUnknown = false
	currentApp = "/opt/a/client"
	mu.Unlock()
	// Give listener teardown a brief tick so Exit-B refuses new connections.
	time.Sleep(50 * time.Millisecond)
	if st, err := tryHTTPConnectStatus(httpAddr, echoTarget); err == nil && st == http.StatusOK {
		t.Fatalf("R5 strict fail-closed violation: dead pinned Exit-B silently failed over and returned HTTP 200!")
	}
	// Verify Exit-C still works for /opt/c/client!
	mu.Lock()
	currentApp = "/opt/c/client"
	mu.Unlock()
	conn4 := openHTTPConnect(t, httpAddr, echoTarget)
	defer conn4.Close()
	if _, err := conn4.Write([]byte("exit-c-alive\n")); err != nil {
		t.Fatalf("conn4 write: %v", err)
	}
	if line, err := bufio.NewReader(conn4).ReadString('\n'); err != nil || !strings.HasPrefix(line, "exit-c-alive") {
		t.Fatalf("conn4 echo = (%q, %v)", line, err)
	}
}

// TestR5_DefaultRouteToSpecificServerWithAppAndDomainPinning verifies:
//   - App A -> Exit-A, Domain X -> Exit-A, and catch-all ("Остальное") -> Exit-B
//   - Router.Evaluate produces accurate actions + localized EN/RU explanations for each case
//   - Live multi-exit traffic routes App A through Exit-A and unmatched traffic through Exit-B
//   - Strict fail-closed when catch-all pinned Exit-B goes down (never leaks to Exit-A or Direct)
func TestR5_DefaultRouteToSpecificServerWithAppAndDomainPinning(t *testing.T) {
	linkA, _ := startNamedProtoMExit(t, "Exit-A")
	linkB, stopB := startNamedProtoMExit(t, "Exit-B")

	echoAddr, _ := startEchoTCPServer(t)
	echoTarget := echoAddr.String()

	failoverTrue := true
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links:  []string{linkA, linkB},
		Balance: config.Balance{
			Mode:     "site",
			Active:   0,
			Failover: &failoverTrue,
		},
	}

	routingCfg := &core.RoutingConfig{
		DefaultAction: core.ServerAction("Exit-B"),
		Rules: []core.RouteRule{
			{
				ID:     "app-a-to-exit-a",
				Name:   "App A -> Exit-A",
				Apps:   []string{"/opt/app-a/bin"},
				Action: core.ServerAction("Exit-A"),
				Strict: true,
			},
			{
				ID:             "domain-x-to-exit-a",
				Name:           "Domain X -> Exit-A",
				DomainSuffixes: []string{"domain-x.test"},
				Action:         core.ServerAction("Exit-A"),
				Strict:         true,
			},
		},
	}

	// 1. Verify Router.Evaluate decisions & localized explanations directly.
	router, err := core.NewRouter(*routingCfg, "Exit-A", "Exit-B")
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	if dec := router.Evaluate(core.RouteTarget{Host: "any.example", App: "/opt/app-a/bin"}); dec.Action != core.ServerAction("Exit-A") || !dec.Matched || dec.Outbound != "Exit-A" {
		t.Fatalf("app A decision = %+v, want matched Exit-A", dec)
	}
	if dec := router.Evaluate(core.RouteTarget{Host: "api.domain-x.test", App: "/opt/other/bin"}); dec.Action != core.ServerAction("Exit-A") || !dec.Matched || dec.Outbound != "Exit-A" {
		t.Fatalf("domain X decision = %+v, want matched Exit-A", dec)
	}
	defDec := router.Evaluate(core.RouteTarget{Host: "remaining.example", App: "/opt/other/bin"})
	if defDec.Action != core.ServerAction("Exit-B") || defDec.Matched || defDec.Outbound != "Exit-B" {
		t.Fatalf("default decision = %+v, want catch-all Exit-B", defDec)
	}
	if !strings.Contains(defDec.ExplanationEN, "catch-all") || !strings.Contains(defDec.ExplanationEN, "Exit-B") ||
		!strings.Contains(defDec.ExplanationRU, "Остальное") || !strings.Contains(defDec.ExplanationRU, "Exit-B") {
		t.Fatalf("unexpected default explanations: EN=%q RU=%q", defDec.ExplanationEN, defDec.ExplanationRU)
	}

	// 2. Live multi-exit traffic check via Engine.
	var mu sync.Mutex
	currentApp := "/opt/app-a/bin"
	procResolver := func(network string, src, dst netip.AddrPort) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return currentApp, true
	}

	eng := core.NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := eng.Start(ctx, core.StartRequest{
		Mode:            core.ModeLocal,
		ProfileID:       "default-server-e2e",
		ProfileName:     "Default Exit-B",
		Config:          cfg,
		Routing:         routingCfg,
		ProcessResolver: procResolver,
	}); err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() { _ = eng.Stop(context.Background()) }()

	httpAddr := eng.Snapshot().HTTPAddr

	// Stream from App A -> Exit-A.
	connA := openHTTPConnect(t, httpAddr, echoTarget)
	if _, err := connA.Write([]byte("app-a-via-exit-a\n")); err != nil {
		connA.Close()
		t.Fatalf("connA write: %v", err)
	}
	if line, err := bufio.NewReader(connA).ReadString('\n'); err != nil || line != "app-a-via-exit-a\n" {
		connA.Close()
		t.Fatalf("connA echo = (%q, %v)", line, err)
	}
	connA.Close()

	// Stream from unmatched app -> catch-all Exit-B.
	mu.Lock()
	currentApp = "/opt/other/bin"
	mu.Unlock()
	connB := openHTTPConnect(t, httpAddr, echoTarget)
	if _, err := connB.Write([]byte("default-via-exit-b\n")); err != nil {
		connB.Close()
		t.Fatalf("connB write: %v", err)
	}
	if line, err := bufio.NewReader(connB).ReadString('\n'); err != nil || line != "default-via-exit-b\n" {
		connB.Close()
		t.Fatalf("connB echo = (%q, %v)", line, err)
	}
	connB.Close()

	conns := eng.Connections()
	sawExit := map[string]bool{}
	for _, cr := range conns {
		sawExit[cr.Outbound] = true
	}
	if !sawExit["Exit-A"] || !sawExit["Exit-B"] {
		t.Fatalf("expected ConnectionTracker to observe both Exit-A and Exit-B, saw=%v", sawExit)
	}

	// 3. Stop Exit-B -> catch-all traffic pinned to Exit-B must fail closed (never leak to Exit-A).
	stopB()
	time.Sleep(50 * time.Millisecond)
	if st, err := tryHTTPConnectStatus(httpAddr, echoTarget); err == nil && st == http.StatusOK {
		t.Fatalf("catch-all server pin fail-closed violation: dead Exit-B returned HTTP 200")
	}
	// App A pinned to Exit-A must continue working!
	mu.Lock()
	currentApp = "/opt/app-a/bin"
	mu.Unlock()
	connA2 := openHTTPConnect(t, httpAddr, echoTarget)
	defer connA2.Close()
	if _, err := connA2.Write([]byte("exit-a-still-alive\n")); err != nil {
		t.Fatalf("connA2 write: %v", err)
	}
	if line, err := bufio.NewReader(connA2).ReadString('\n'); err != nil || line != "exit-a-still-alive\n" {
		t.Fatalf("connA2 echo = (%q, %v)", line, err)
	}
}
