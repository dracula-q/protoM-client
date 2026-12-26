package socks5

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"errors"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM/apis/testkit"
	"sync/atomic"
	"syscall"
)

// fullStack brings up: echo backend <- protoM server <- client pool <-
// SOCKS5 entry, and returns the SOCKS5 address.
func fullStack(t *testing.T) string {
	t.Helper()
	return fullStackWith(t, nil)
}

// fullStackWith is fullStack with the entry's config adjusted by mut.
func fullStackWith(t *testing.T, mut func(*Config)) string {
	t.Helper()
	user := testUser(t)
	var secret [32]byte
	rand.Read(secret[:])

	srv, err := testkit.NewServer(testkit.ServerConfig{
		AllowPrivate:  true,
		Users:         []testkit.User{user},
		DialectSecret: secret,
		Epoch:         "socks-test",
		Listen:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })

	echo := startEcho(t)

	cli := testkit.NewClient(testkit.ClientConfig{
		Server:        srv.Addr().String(),
		User:          user,
		DialectSecret: secret,
		Epoch:         "socks-test",
	})
	t.Cleanup(cli.Close)

	cfg := Config{
		Listen: "127.0.0.1:0",
		Dial:   cli.DialWith,
	}
	if mut != nil {
		mut(&cfg)
	}
	entry := New(cfg)
	if err := entry.Listen(); err != nil {
		t.Fatal(err)
	}
	go entry.Serve()
	t.Cleanup(func() { entry.Close() })

	t.Logf("stack: socks=%v echo=%v", entry.Addr(), echo)
	return entry.Addr().String()
}

func testUser(t *testing.T) testkit.User {
	t.Helper()
	var u testkit.User
	if _, err := rand.Read(u.ID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(u.PSK[:]); err != nil {
		t.Fatal(err)
	}
	return u
}

func startEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				io.Copy(c, c)
				c.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

// socksConnect performs a SOCKS5 CONNECT handshake and returns the
// established raw connection.
func socksConnect(t *testing.T, socksAddr, target string, atyp byte) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", socksAddr)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	greeting := make([]byte, 2)
	if _, err := io.ReadFull(c, greeting); err != nil {
		t.Fatal(err)
	}
	if greeting[0] != 5 || greeting[1] != 0 {
		t.Fatalf("bad method negotiation: %x", greeting)
	}

	var req []byte
	host, portStr, _ := net.SplitHostPort(target)
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	switch atyp {
	case 1:
		ip := net.ParseIP(host).To4()
		req = append([]byte{5, 1, 0, 1}, ip...)
	case 3:
		req = append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
	case 4:
		ip := net.ParseIP(host).To16()
		req = append([]byte{5, 1, 0, 4}, ip...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0 {
		t.Fatalf("connect failed with reply code %#x", resp[1])
	}
	c.SetDeadline(time.Time{})
	return c
}

func TestSOCKS5EchoIPv4(t *testing.T) {
	socks := fullStack(t)
	echo := lastEcho(t, socks)
	c := socksConnect(t, socks, echo, 1)
	defer c.Close()

	msg := []byte("browser traffic through protoM")
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("mismatch: %q", got)
	}
}

func TestSOCKS5EchoDomainRemoteDNS(t *testing.T) {
	socks := fullStack(t)
	echo := lastEcho(t, socks)
	_, port, _ := net.SplitHostPort(echo)
	c := socksConnect(t, socks, net.JoinHostPort("localhost", port), 3)
	defer c.Close()

	if _, err := c.Write([]byte("remote dns")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("remote dns"))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "remote dns" {
		t.Fatalf("mismatch: %q", got)
	}
}

func TestSOCKS5HalfClose(t *testing.T) {
	socks := fullStack(t)
	echo := lastEcho(t, socks)
	c := socksConnect(t, socks, echo, 1)
	defer c.Close()

	if _, err := c.Write([]byte("half-close me")); err != nil {
		t.Fatal(err)
	}
	// Half-close the local side: the echo target must see EOF and
	// close, which comes back as EOF to us.
	if tc, ok := c.(*net.TCPConn); ok {
		if err := tc.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Fatal("expected a TCP connection")
	}

	got, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "half-close me" {
		t.Fatalf("echo mismatch: %q", got)
	}
}

func TestSOCKS5Refused(t *testing.T) {
	socks := fullStack(t)
	// Reserve then close a port: connects are refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	c, err := net.Dial("tcp", socks)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, make([]byte, 2))
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	ip := net.ParseIP(host).To4()
	req := append([]byte{5, 1, 0, 1}, ip...)
	req = append(req, byte(port>>8), byte(port))
	c.Write(req)
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0x05 {
		t.Fatalf("expected reply 0x05 (refused), got %#x", resp[1])
	}
}

func TestSOCKS5UnsupportedCommand(t *testing.T) {
	socks := fullStack(t)
	c, err := net.Dial("tcp", socks)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, make([]byte, 2))
	// BIND (0x02) to 127.0.0.1:80.
	req := []byte{5, 2, 0, 1, 127, 0, 0, 1, 0, 80}
	c.Write(req)
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0x07 {
		t.Fatalf("expected 0x07 command not supported, got %#x", resp[1])
	}
}

func TestSOCKS5BadGreeting(t *testing.T) {
	socks := fullStack(t)
	c, err := net.Dial("tcp", socks)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	// SOCKS4 greeting: the server must close without a reply.
	c.Write([]byte{4, 1, 0, 80, 127, 0, 0, 1})
	_, err = c.Read(make([]byte, 16))
	if err == nil {
		t.Fatal("expected close on non-SOCKS5 greeting")
	}
}

// lastEcho is a helper returning a fresh echo address recorded by
// fullStack via the test log (kept simple: parse from the log line is
// fragile, so instead we just spin a dedicated echo for each test).
func lastEcho(t *testing.T, socks string) string {
	t.Helper()
	return startEcho(t)
}

type fakeAssoc struct {
	sent   chan mux.Addr
	recv   func(mux.Addr, []byte)
	closed chan struct{}
}

func (f *fakeAssoc) Send(dst mux.Addr, p []byte) error {
	f.sent <- dst
	f.recv(dst, p) // echo
	return nil
}
func (f *fakeAssoc) Close() error { close(f.closed); return nil }

func TestUDPAssociate(t *testing.T) {
	assoc := &fakeAssoc{sent: make(chan mux.Addr, 8), closed: make(chan struct{})}
	srv := New(Config{
		Listen: "127.0.0.1:0",
		UDP: func(recv func(mux.Addr, []byte)) (Association, error) {
			assoc.recv = recv
			return assoc, nil
		},
		DropUDP: func(a mux.Addr) bool { return a.Port == 443 },
	})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, make([]byte, 2))
	c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0 {
		t.Fatalf("reply %#x", resp[1])
	}
	relay := &net.UDPAddr{IP: net.IP(resp[4:8]), Port: int(resp[8])<<8 | int(resp[9])}
	u, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()

	send := func(a mux.Addr, frag byte, body string) {
		b, err := packUDP(a, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		b[2] = frag
		u.Write(b)
	}
	dns := mux.Addr{ATYP: 1, Host: "8.8.8.8", Port: 53}
	// QUIC and fragments are dropped before anything else is seen.
	send(mux.Addr{ATYP: 3, Host: "quic.example", Port: 443}, 0, "quic")
	send(dns, 1, "fragment")
	send(dns, 0, "query")

	select {
	case got := <-assoc.sent:
		if got != dns {
			t.Fatalf("sent to %+v: the filters let something through", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("datagram not relayed")
	}
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 512)
	n, err := u.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	src, body, err := unpackUDP(buf[:n])
	if err != nil || src != dns || string(body) != "query" {
		t.Fatalf("reply %+v %q %v", src, body, err)
	}

	// RFC 1928: closing the TCP connection ends the association.
	c.Close()
	select {
	case <-assoc.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("association survived its control connection")
	}
}

func TestUDPAssociateRefusedWithoutHandler(t *testing.T) {
	srv := New(Config{Listen: "127.0.0.1:0"})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, make([]byte, 2))
	c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0x07 {
		t.Fatalf("reply %#x, want command not supported", resp[1])
	}
}

type failingListener struct {
	net.Listener
	fail atomic.Int64
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.fail.Add(-1) >= 0 {
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

func TestServeSurvivesAcceptErrors(t *testing.T) {
	srv := New(Config{Listen: "127.0.0.1:0"})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	fl := &failingListener{Listener: srv.ln}
	fl.fail.Store(3)
	srv.ln = fl
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	select {
	case err := <-done:
		t.Fatalf("Serve gave up on a temporary error: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

// When the exit resets a stream, the local application must learn at once, even
// if it is only waiting to read.
func TestStreamResetClosesLocalConn(t *testing.T) {
	var user testkit.User
	rand.Read(user.ID[:])
	rand.Read(user.PSK[:])
	var secret [32]byte
	rand.Read(secret[:])
	tsrv, err := testkit.NewServer(testkit.ServerConfig{AllowPrivate: true,
		Users: []testkit.User{user}, DialectSecret: secret, Epoch: "e", Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := tsrv.Listen(); err != nil {
		t.Fatal(err)
	}
	go tsrv.Serve()
	defer tsrv.Close()
	cli := testkit.NewClient(testkit.ClientConfig{Server: tsrv.Addr().String(), User: user, DialectSecret: secret, Epoch: "e"})
	defer cli.Close()

	var last atomic.Pointer[mux.Stream]
	srv := New(Config{Listen: "127.0.0.1:0", Dial: func(a mux.Addr, first []byte) (*mux.Stream, error) {
		st, err := cli.DialWith(a, first)
		if err == nil {
			last.Store(st)
		}
		return st, err
	}})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		c, err := target.Accept()
		if err == nil {
			defer c.Close()
			io.Copy(io.Discard, c)
		}
	}()
	c := socksConnect(t, srv.Addr().String(), target.Addr().String(), 1)
	defer c.Close()
	last.Load().Reset()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err = c.Read(make([]byte, 8))
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("the local application hangs after its stream was reset")
	}
}

// optimisticStack is a full stack whose entry answers CONNECT at once, and
// which records the first data each dial carried.
func optimisticStack(t *testing.T) (string, *atomic.Pointer[[]byte]) {
	var first atomic.Pointer[[]byte]
	socks := fullStackWith(t, func(c *Config) {
		c.FirstDataWait = 50 * time.Millisecond
		dial := c.Dial
		c.Dial = func(a mux.Addr, b []byte) (*mux.Stream, error) {
			got := append([]byte(nil), b...)
			first.Store(&got)
			return dial(a, b)
		}
	})
	return socks, &first
}

// The application's first data, sent right after the request, rides with the
// dial, and the session then works as usual.
func TestOptimisticConnectCarriesFirstData(t *testing.T) {
	socks, first := optimisticStack(t)
	c := socksConnect(t, socks, startEcho(t), 1)
	defer c.Close()
	c.Write([]byte("client hello"))
	c.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len("client hello"))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if fd := first.Load(); fd == nil || string(*fd) != "client hello" {
		t.Fatalf("the dial carried %v, want the first data", fd)
	}
	c.Write([]byte("more"))
	if _, err := io.ReadFull(c, got[:4]); err != nil || string(got[:4]) != "more" {
		t.Fatalf("later data: %q, %v", got[:4], err)
	}
}

// A protocol where the server speaks first still connects, after the wait.
func TestOptimisticConnectServerFirst(t *testing.T) {
	socks, first := optimisticStack(t)
	c := socksConnect(t, socks, startEcho(t), 1)
	defer c.Close()
	time.Sleep(150 * time.Millisecond) // the application waits for the server
	if fd := first.Load(); fd == nil || len(*fd) != 0 {
		t.Fatalf("the dial carried %v, want nothing", fd)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("late"))
	got := make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "late" {
		t.Fatalf("echo: %q, %v", got, err)
	}
}

// Success was reported before the dial, so a refused target closes the
// connection instead.
func TestOptimisticConnectRefusedCloses(t *testing.T) {
	socks, _ := optimisticStack(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	c := socksConnect(t, socks, addr, 1)
	defer c.Close()
	c.Write([]byte("hello"))
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 16)); err == nil {
		t.Fatalf("read %d bytes from a refused target", n)
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the connection to a refused target stayed open")
	}
}
