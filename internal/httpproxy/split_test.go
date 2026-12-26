package httpproxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
)

func TestHTTPProxy_SplitTunnelDirectHTTPAndConnect(t *testing.T) {
	// Local direct HTTP backend.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "direct-http-ok:"+r.URL.Path)
	}))
	defer backend.Close()
	backendAddr := backend.Listener.Addr().String()

	// Local direct TCP echo server for CONNECT.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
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

	var tunnelCalls, directCalls atomic.Int32
	var trafficTx, trafficRx atomic.Int64

	srv := New(Config{
		Listen:        "127.0.0.1:0",
		FirstDataWait: 50 * time.Millisecond,
		Dial: func(a mux.Addr, first []byte) (*mux.Stream, error) {
			tunnelCalls.Add(1)
			return nil, mux.ErrRefused
		},
		ShouldBypass: func(host string) bool {
			return host == "direct.local" || host == "echo.local"
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			directCalls.Add(1)
			host, _, _ := net.SplitHostPort(addr)
			if host == "echo.local" {
				return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
			}
			return (&net.Dialer{}).DialContext(ctx, network, backendAddr)
		},
		OnTraffic: func(tx, rx int64) {
			trafficTx.Add(tx)
			trafficRx.Add(rx)
		},
	})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer srv.Close()
	go func() { _ = srv.Serve() }()

	// 1. Plain HTTP GET to bypassed domain must go via DirectDial.
	proxyURL, _ := url.Parse("http://" + srv.Addr().String())
	httpCli := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   3 * time.Second,
	}
	resp, err := httpCli.Get("http://direct.local/hello")
	if err != nil {
		t.Fatalf("direct HTTP GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "direct-http-ok:/hello" {
		t.Fatalf("unexpected direct HTTP response: status=%d body=%q", resp.StatusCode, body)
	}
	if directCalls.Load() != 1 || tunnelCalls.Load() != 0 {
		t.Fatalf("directCalls=%d tunnelCalls=%d, want 1 and 0", directCalls.Load(), tunnelCalls.Load())
	}

	// 2. HTTPS CONNECT to bypassed domain must go via DirectDial.
	conn, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT echo.local:443 HTTP/1.1\r\nHost: echo.local:443\r\n\r\n")
	br := bufio.NewReader(conn)
	cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", cResp.StatusCode)
	}
	_, _ = conn.Write([]byte("connect-direct"))
	buf := make([]byte, len("connect-direct"))
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("read CONNECT echo: %v", err)
	}
	if string(buf) != "connect-direct" {
		t.Fatalf("got %q, want connect-direct", buf)
	}
	if directCalls.Load() != 2 || tunnelCalls.Load() != 0 {
		t.Fatalf("directCalls=%d tunnelCalls=%d, want 2 and 0", directCalls.Load(), tunnelCalls.Load())
	}
	if trafficTx.Load() == 0 || trafficRx.Load() == 0 {
		t.Fatalf("expected OnTraffic counters > 0, got tx=%d rx=%d", trafficTx.Load(), trafficRx.Load())
	}

	// 3. Non-bypassed domain must hit tunnel Dial, not DirectDial.
	resp2, err := httpCli.Get("http://tunneled.example/test")
	if err == nil {
		resp2.Body.Close()
		if resp2.StatusCode == http.StatusOK {
			t.Fatalf("expected tunneled request to fail with fake Dial, got 200")
		}
	}
	if tunnelCalls.Load() != 1 || directCalls.Load() != 2 {
		t.Fatalf("tunnelCalls=%d directCalls=%d, want 1 and 2", tunnelCalls.Load(), directCalls.Load())
	}
}
