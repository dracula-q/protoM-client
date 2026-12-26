package httpproxy

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

type spyHTTPTracker struct {
	tx     atomic.Int64
	rx     atomic.Int64
	closed atomic.Bool
}

func (s *spyHTTPTracker) AddBytes(tx, rx int64) {
	s.tx.Add(tx)
	s.rx.Add(rx)
}

func (s *spyHTTPTracker) Close() {
	s.closed.Store(true)
}

func TestHTTPProxy_RouteBlockAndConnTrackerDirect(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				buf := make([]byte, 64)
				n, rerr := cn.Read(buf)
				if rerr == nil && n > 0 {
					_, _ = cn.Write(append([]byte("ok:"), buf[:n]...))
				}
			}(c)
		}
	}()
	echoAddr := echoLn.Addr().String()

	var (
		mu      sync.Mutex
		opened  []ConnMeta
		blocked []ConnMeta
		tr      = &spyHTTPTracker{}
	)

	srv := New(Config{
		Listen: "127.0.0.1:0",
		Route: func(network string, addr mux.Addr) RouteDecision {
			if addr.Host == "blocked.test" {
				return RouteDecision{Action: "block", Rule: "Block Ads", Reason: "rule:block"}
			}
			return RouteDecision{Action: "direct", Rule: "Direct Rule", Reason: "rule:direct"}
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			mu.Lock()
			opened = append(opened, meta)
			mu.Unlock()
			return tr
		},
		OnConnBlocked: func(meta ConnMeta) {
			mu.Lock()
			blocked = append(blocked, meta)
			mu.Unlock()
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Blocked CONNECT -> 403 Forbidden.
	c1, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c1, "CONNECT blocked.test:443 HTTP/1.1\r\nHost: blocked.test:443\r\n\r\n")
	resp1, err := http.ReadResponse(bufio.NewReader(c1), nil)
	c1.Close()
	if err != nil || resp1.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked CONNECT, got resp=%v err=%v", resp1, err)
	}

	// 2. Direct CONNECT -> 200 and live byte counting + Close.
	c2, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c2, "CONNECT "+echoAddr+" HTTP/1.1\r\nHost: "+echoAddr+"\r\n\r\n")
	br := bufio.NewReader(c2)
	line, err := br.ReadString('\n')
	if err != nil || !strings.Contains(line, "200") {
		c2.Close()
		t.Fatalf("expected 200 CONNECT, got %q err=%v", line, err)
	}
	_, _ = br.ReadString('\n') // blank line
	_, _ = io.WriteString(c2, "hello")
	got := make([]byte, len("ok:hello"))
	if _, err := io.ReadFull(br, got); err != nil {
		c2.Close()
		t.Fatal(err)
	}
	c2.Close()
	if string(got) != "ok:hello" {
		t.Fatalf("got %q, want ok:hello", got)
	}

	deadline := time.Now().Add(time.Second)
	for !tr.closed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !tr.closed.Load() || tr.tx.Load() < 5 || tr.rx.Load() < 8 {
		t.Fatalf("tracker state: closed=%t tx=%d rx=%d", tr.closed.Load(), tr.tx.Load(), tr.rx.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(blocked) != 1 || blocked[0].Outbound != "block" {
		t.Fatalf("unexpected blocked records: %+v", blocked)
	}
	if len(opened) != 1 || opened[0].Outbound != "direct" || opened[0].Rule != "Direct Rule" {
		t.Fatalf("unexpected opened records: %+v", opened)
	}
}

func TestHTTPProxy_ProcessResolverAndRouteWithApp(t *testing.T) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				_, _ = io.Copy(cn, cn)
			}(c)
		}
	}()
	echoAddr := echoLn.Addr().String()

	var (
		mu      sync.Mutex
		opened  []ConnMeta
		blocked []ConnMeta
		curApp  = "/usr/bin/firefox"
	)

	srv := New(Config{
		Listen: "127.0.0.1:0",
		ProcessResolver: func(network string, src, dst netip.AddrPort) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			return curApp, true
		},
		RouteWithApp: func(network string, addr mux.Addr, app string) RouteDecision {
			if app == "/usr/bin/blocked-app" {
				return RouteDecision{Action: "block", Rule: "Block App", Reason: "rule:block"}
			}
			return RouteDecision{Action: "direct", Rule: "Allow App", Reason: "rule:direct"}
		},
		OnConnOpen: func(meta ConnMeta) ConnTracker {
			mu.Lock()
			opened = append(opened, meta)
			mu.Unlock()
			return &spyHTTPTracker{}
		},
		OnConnBlocked: func(meta ConnMeta) {
			mu.Lock()
			blocked = append(blocked, meta)
			mu.Unlock()
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Direct allowed app
	c1, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c1, "CONNECT "+echoAddr+" HTTP/1.1\r\nHost: "+echoAddr+"\r\n\r\n")
	br := bufio.NewReader(c1)
	line, err := br.ReadString('\n')
	if err != nil || !strings.Contains(line, "200") {
		c1.Close()
		t.Fatalf("expected 200 CONNECT, got %q err=%v", line, err)
	}
	_, _ = br.ReadString('\n')
	_, _ = io.WriteString(c1, "ping")
	got := make([]byte, 4)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "ping" {
		c1.Close()
		t.Fatalf("echo failed: %q %v", string(got), err)
	}
	c1.Close()

	// 2. Blocked app
	mu.Lock()
	curApp = "/usr/bin/blocked-app"
	mu.Unlock()
	c2, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c2, "CONNECT "+echoAddr+" HTTP/1.1\r\nHost: "+echoAddr+"\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c2), nil)
	c2.Close()
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked app, got resp=%v err=%v", resp, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 1 || opened[0].App != "/usr/bin/firefox" {
		t.Fatalf("expected opened[0].App=/usr/bin/firefox, got %+v", opened)
	}
	if len(blocked) != 1 || blocked[0].App != "/usr/bin/blocked-app" {
		t.Fatalf("expected blocked[0].App=/usr/bin/blocked-app, got %+v", blocked)
	}
}
