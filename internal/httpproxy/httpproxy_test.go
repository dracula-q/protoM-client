package httpproxy

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
)

func newMuxDial(t *testing.T) func(mux.Addr, []byte) (*mux.Stream, error) {
	t.Helper()
	return testkit.LoopbackDial(t)
}

func TestHTTPProxyConnectPlainAndAuth(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("Proxy-Authorization leaked to origin")
		}
		fmt.Fprint(w, "hello-from-origin")
	}))
	defer backend.Close()

	srv := New(Config{
		Listen:   "127.0.0.1:0",
		Username: "bob",
		Password: "pw",
		Dial:     newMuxDial(t),
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Without auth -> 407.
	proxyURL, _ := url.Parse("http://" + srv.Addr().String())
	noAuthClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	resp, err := noAuthClient.Get(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusProxyAuthRequired {
		t.Fatalf("no-auth status = %d, want 407", resp.StatusCode)
	}

	// 2. Plain HTTP GET with valid Basic auth.
	authProxyURL, _ := url.Parse("http://bob:pw@" + srv.Addr().String())
	authClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(authProxyURL)}}
	resp, err = authClient.Get(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello-from-origin" {
		t.Fatalf("HTTP GET = %d %q", resp.StatusCode, body)
	}

	// 3. Raw CONNECT tunnel with auth to a TCP echo server.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		c, err := echoLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.Copy(c, c)
	}()

	conn, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	cred := base64.StdEncoding.EncodeToString([]byte("bob:pw"))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n",
		echoLn.Addr().String(), echoLn.Addr().String(), cred)
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil || !strings.Contains(line, "200") {
		t.Fatalf("CONNECT status = %q, %v", line, err)
	}
	for {
		h, err := br.ReadString('\n')
		if err != nil || h == "\r\n" {
			break
		}
	}
	conn.Write([]byte("tunnel-ok"))
	got := make([]byte, 9)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "tunnel-ok" {
		t.Fatalf("CONNECT echo = %q, %v", got, err)
	}
}

// Regression for BUG-07: Expect: 100-continue uploads (including large bodies,
// chunked bodies, and immediate 413/417 rejections) must not deadlock.
func TestHTTPProxyExpect100Continue(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reject413":
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			io.WriteString(w, "too big")
			return
		case "/reject417":
			w.WriteHeader(http.StatusExpectationFailed)
			io.WriteString(w, "expectation failed")
			return
		default:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			fmt.Fprintf(w, "got=%d", len(body))
		}
	}))
	defer origin.Close()

	srv := New(Config{Listen: "127.0.0.1:0", Dial: newMuxDial(t)})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	proxyURL, _ := url.Parse("http://" + srv.Addr().String())
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:                 http.ProxyURL(proxyURL),
			ExpectContinueTimeout: 2 * time.Second,
		},
	}

	// 1. Large POST with Expect: 100-continue succeeds promptly.
	payload := bytes.Repeat([]byte("A"), 256<<10)
	req, _ := http.NewRequest(http.MethodPost, origin.URL+"/upload", bytes.NewReader(payload))
	req.Header.Set("Expect", "100-continue")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("100-continue POST failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != fmt.Sprintf("got=%d", len(payload)) {
		t.Fatalf("100-continue POST = %d %q", resp.StatusCode, body)
	}

	// 2. Immediate 413 and 417 rejections return promptly without hanging.
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/reject413", http.StatusRequestEntityTooLarge},
		{"/reject417", http.StatusExpectationFailed},
	} {
		req, _ := http.NewRequest(http.MethodPost, origin.URL+tc.path, bytes.NewReader(payload))
		req.Header.Set("Expect", "100-continue")
		start := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s failed: %v", tc.path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s status = %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("%s took %v, expected immediate rejection", tc.path, time.Since(start))
		}
	}

	// 3. Chunked POST with Expect: 100-continue.
	pr, pw := io.Pipe()
	go func() {
		pw.Write(bytes.Repeat([]byte("B"), 64<<10))
		pw.Close()
	}()
	creq, _ := http.NewRequest(http.MethodPost, origin.URL+"/chunked", pr)
	creq.Header.Set("Expect", "100-continue")
	cresp, err := client.Do(creq)
	if err != nil {
		t.Fatalf("chunked 100-continue POST failed: %v", err)
	}
	cbody, _ := io.ReadAll(cresp.Body)
	cresp.Body.Close()
	if cresp.StatusCode != 200 || string(cbody) != fmt.Sprintf("got=%d", 64<<10) {
		t.Fatalf("chunked 100-continue POST = %d %q", cresp.StatusCode, cbody)
	}
}

// Regression for BUG-08: HTTP CONNECT to an unreachable destination must NOT
// return 200 Connection Established; it must report 502 Bad Gateway.
func TestHTTPProxyConnectUnreachableReturns502(t *testing.T) {
	// Grab an unused local port and close it immediately so dials get ECONNREFUSED.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	ln.Close()

	srv := New(Config{Listen: "127.0.0.1:0", Dial: newMuxDial(t)})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", deadAddr, deadAddr)
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if !strings.Contains(line, "502") {
		t.Fatalf("CONNECT to refused target returned %q, want 502 Bad Gateway", line)
	}
}

func TestHTTPProxyStripsHopByHopHeaders(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, forbidden := range []string{"Keep-Alive", "X-Custom-Hop", "X-Another", "Proxy-Connection", "Proxy-Authorization"} {
			if v := r.Header.Get(forbidden); v != "" {
				http.Error(w, "leaked "+forbidden+": "+v, 500)
				return
			}
		}
		if got := r.Header.Get("X-End-To-End"); got != "preserved" {
			http.Error(w, "missing X-End-To-End: "+got, 500)
			return
		}
		io.WriteString(w, "clean")
	}))
	defer origin.Close()

	srv := New(Config{Listen: "127.0.0.1:0", Dial: newMuxDial(t)})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))

	u, _ := url.Parse(origin.URL)
	fmt.Fprintf(conn, "GET %s/test HTTP/1.1\r\nHost: %s\r\nConnection: keep-alive, X-Custom-Hop, X-Another\r\nKeep-Alive: timeout=5\r\nX-Custom-Hop: secret\r\nX-Another: leak\r\nProxy-Connection: keep-alive\r\nX-End-To-End: preserved\r\n\r\n",
		origin.URL, u.Host)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "clean" {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
}

func TestHTTPProxyHeaderSizeLimit(t *testing.T) {
	srv := New(Config{Listen: "127.0.0.1:0", Dial: newMuxDial(t), MaxHeaderBytes: 4096})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))

	var req bytes.Buffer
	req.WriteString("GET http://127.0.0.1:80/ HTTP/1.1\r\nHost: 127.0.0.1:80\r\n")
	for i := range 200 {
		fmt.Fprintf(&req, "X-Filler-%d: %s\r\n", i, strings.Repeat("x", 64))
	}
	req.WriteString("\r\n")
	conn.Write(req.Bytes())

	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read 431 response: %v", err)
	}
	if !strings.Contains(line, "431") {
		t.Fatalf("oversized headers returned %q, want 431", line)
	}
}

func TestHTTPProxyUpgradeWebSocket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				if req.URL.Path == "/refuse" {
					io.WriteString(c, "HTTP/1.1 426 Upgrade Required\r\nContent-Length: 4\r\nConnection: close\r\n\r\nnope")
					return
				}
				if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") ||
					!strings.Contains(strings.ToLower(req.Header.Get("Connection")), "upgrade") ||
					req.Header.Get("X-Strip-Me") != "" {
					io.WriteString(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
					return
				}
				io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
				io.Copy(c, br)
			}(c)
		}
	}()

	srv := New(Config{Listen: "127.0.0.1:0", Dial: newMuxDial(t)})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	// 1. Successful 101 Switching Protocols + bidirectional echo.
	conn, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	host := ln.Addr().String()
	fmt.Fprintf(conn, "GET http://%s/ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade, X-Strip-Me\r\nUpgrade: websocket\r\nX-Strip-Me: gone\r\n\r\n", host, host)

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("Upgrade status = %q, %v", statusLine, err)
	}
	for {
		h, err := br.ReadString('\n')
		if err != nil || h == "\r\n" {
			break
		}
	}
	for _, msg := range []string{"frame-1", "frame-2"} {
		if _, err := io.WriteString(conn, msg); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(br, got); err != nil || string(got) != msg {
			t.Fatalf("upgraded echo = %q, %v", got, err)
		}
	}

	// 2. Non-101 refusal forwards cleanly and closes.
	c2, err := net.DialTimeout("tcp", srv.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	c2.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c2, "GET http://%s/refuse HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", host, host)
	resp, err := http.ReadResponse(bufio.NewReader(c2), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 426 || string(body) != "nope" {
		t.Fatalf("refused upgrade = %d %q, want 426 nope", resp.StatusCode, body)
	}
}
