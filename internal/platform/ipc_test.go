package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidateIPCOp(t *testing.T) {
	allowed := []string{
		IPCOpPing, IPCOpStatus, IPCOpStop,
		IPCOpTunUp, IPCOpTunDown, IPCOpTunStatus,
		IPCOpTunUpdateBypass, IPCOpTunKillSwitch,
	}
	for _, op := range allowed {
		if err := ValidateIPCOp(op); err != nil {
			t.Errorf("ValidateIPCOp(%q) unexpected error: %v", op, err)
		}
	}
	forbidden := []string{"", "exec", "shell", "run", "profile.import", "set_key", "tun.exec"}
	for _, op := range forbidden {
		if err := ValidateIPCOp(op); !errors.Is(err, ErrIPCUnknownOp) {
			t.Errorf("ValidateIPCOp(%q) = %v, want ErrIPCUnknownOp", op, err)
		}
	}
}

func TestIPCServer_UnixEndToEndAndAuth(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Unix socket IPC test runs on Linux")
	}

	sockPath := filepath.Join(t.TempDir(), "control.sock")
	var (
		peerMu   sync.Mutex
		lastPeer IPCPeer
	)
	srv, err := NewIPCServer(sockPath, func(ctx context.Context, peer IPCPeer, req IPCRequest) (any, error) {
		peerMu.Lock()
		lastPeer = peer
		peerMu.Unlock()
		switch req.Op {
		case IPCOpPing:
			return map[string]string{"pong": "ok"}, nil
		case IPCOpStatus:
			return map[string]any{"state": "running", "pid": peer.PID}, nil
		case IPCOpTunStatus:
			return map[string]any{"up": false}, nil
		default:
			return nil, errors.New("unhandled")
		}
	})
	if err != nil {
		t.Fatalf("NewIPCServer: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve() }()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})

	// Verify 0600 permissions on the Unix domain socket.
	fi, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %o, want 0600", fi.Mode().Perm())
	}

	// Valid RPC calls.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := CallIPC(ctx, sockPath, IPCRequest{ID: "1", Op: IPCOpPing})
	if err != nil {
		t.Fatalf("CallIPC ping: %v", err)
	}
	if !resp.OK || resp.ID != "1" {
		t.Fatalf("unexpected ping resp: %+v", resp)
	}
	peerMu.Lock()
	gotPeer := lastPeer
	peerMu.Unlock()
	if gotPeer.UID != os.Geteuid() || gotPeer.PID != os.Getpid() {
		t.Fatalf("SO_PEERCRED mismatch: got uid=%d pid=%d, want uid=%d pid=%d", gotPeer.UID, gotPeer.PID, os.Geteuid(), os.Getpid())
	}

	resp, err = CallIPC(ctx, sockPath, IPCRequest{ID: "2", Op: IPCOpTunStatus})
	if err != nil || !resp.OK {
		t.Fatalf("CallIPC tun.status: resp=%+v err=%v", resp, err)
	}

	// Client-side rejection of forbidden op.
	if _, err := CallIPC(ctx, sockPath, IPCRequest{ID: "3", Op: "shell"}); !errors.Is(err, ErrIPCUnknownOp) {
		t.Fatalf("CallIPC forbidden op err = %v, want ErrIPCUnknownOp", err)
	}

	// Server-side rejection of forbidden op sent directly over raw socket.
	rawConn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		t.Fatalf("raw dial: %v", err)
	}
	defer rawConn.Close()
	_, _ = rawConn.Write([]byte(`{"id":"bad","op":"exec","params":{"cmd":"id"}}` + "\n"))
	line, err := bufio.NewReader(rawConn).ReadString('\n')
	if err != nil {
		t.Fatalf("raw read: %v", err)
	}
	var badResp IPCResponse
	if err := json.Unmarshal([]byte(line), &badResp); err != nil {
		t.Fatalf("decode badResp: %v", err)
	}
	if badResp.OK || !strings.Contains(badResp.Error, "unknown or forbidden") {
		t.Fatalf("server failed to reject forbidden op: %+v", badResp)
	}

	// Clean shutdown unlinks the socket.
	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close: %v", err)
	}
	if _, err := os.Stat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket still exists after Close: %v", err)
	}
}

func TestStreamTunDevice_BidirectionalPacketsAndClose(t *testing.T) {
	c1, c2 := net.Pipe()
	onCloseCalled := 0
	devA, err := NewStreamTunDevice(c1, "stream-tun", 1400, func() error {
		onCloseCalled++
		return nil
	})
	if err != nil {
		t.Fatalf("NewStreamTunDevice A: %v", err)
	}
	devB, err := NewStreamTunDevice(c2, "stream-tun", 1400, nil)
	if err != nil {
		t.Fatalf("NewStreamTunDevice B: %v", err)
	}
	defer devB.Close()

	want := []byte{0x45, 0x00, 0x00, 0x14, 0x01, 0x02, 0x03, 0x04}
	errCh := make(chan error, 1)
	go func() {
		_, werr := devA.WritePacket(want)
		errCh <- werr
	}()

	buf := make([]byte, 2048)
	n, err := devB.ReadPacket(buf)
	if err != nil {
		t.Fatalf("devB.ReadPacket: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("devA.WritePacket: %v", err)
	}
	if string(buf[:n]) != string(want) {
		t.Fatalf("stream packet mismatch: got %x, want %x", buf[:n], want)
	}

	if err := devA.Close(); err != nil {
		t.Fatalf("devA.Close: %v", err)
	}
	if err := devA.Close(); err != nil {
		t.Fatalf("second devA.Close: %v", err)
	}
	if onCloseCalled != 1 {
		t.Fatalf("onCloseCalled = %d, want 1", onCloseCalled)
	}
}

type mockBlockingTun struct {
	name   string
	mtu    int
	inCh   chan []byte
	outCh  chan []byte
	closed chan struct{}
	once   sync.Once
}

func newMockBlockingTun() *mockBlockingTun {
	return &mockBlockingTun{
		name:   "mock-wintun",
		mtu:    1400,
		inCh:   make(chan []byte, 4),
		outCh:  make(chan []byte, 4),
		closed: make(chan struct{}),
	}
}

func (m *mockBlockingTun) ReadPacket(buf []byte) (int, error) {
	select {
	case pkt := <-m.inCh:
		return copy(buf, pkt), nil
	case <-m.closed:
		return 0, os.ErrClosed
	}
}

func (m *mockBlockingTun) WritePacket(pkt []byte) (int, error) {
	cp := append([]byte(nil), pkt...)
	select {
	case m.outCh <- cp:
		return len(pkt), nil
	case <-m.closed:
		return 0, os.ErrClosed
	}
}

func (m *mockBlockingTun) MTU() int     { return m.mtu }
func (m *mockBlockingTun) Name() string { return m.name }
func (m *mockBlockingTun) Close() error {
	m.once.Do(func() { close(m.closed) })
	return nil
}

type fakePipeListener struct {
	addr   string
	accept chan ipcAccepted
	closed chan struct{}
	once   sync.Once
}

func (l *fakePipeListener) AcceptPeer() (ipcAccepted, error) {
	select {
	case a := <-l.accept:
		return a, nil
	case <-l.closed:
		return ipcAccepted{}, net.ErrClosed
	}
}
func (l *fakePipeListener) Addr() string { return l.addr }
func (l *fakePipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func TestTunDataPipeServer_RelayAndClientCrashTriggersDisconnect(t *testing.T) {
	dev := newMockBlockingTun()
	ln := &fakePipeListener{
		addr:   `\\.\pipe\protom-test-data`,
		accept: make(chan ipcAccepted, 1),
		closed: make(chan struct{}),
	}

	disconnected := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := startTunDataListener(ctx, ln, dev, func() bool {
		select {
		case disconnected <- struct{}{}:
		default:
		}
		_ = dev.Close()
		return false
	})

	serverConn, clientConn := net.Pipe()
	ln.accept <- ipcAccepted{conn: serverConn, peer: IPCPeer{PID: 42}}

	clientDev, err := NewStreamTunDevice(clientConn, "mock-wintun", 1400, nil)
	if err != nil {
		t.Fatalf("NewStreamTunDevice: %v", err)
	}

	// Bidirectional packet test: client -> helper TUN.
	outPkt := []byte{0x45, 0x00, 0x00, 0x14, 0xaa, 0xbb, 0xcc, 0xdd}
	if _, err := clientDev.WritePacket(outPkt); err != nil {
		t.Fatalf("clientDev.WritePacket: %v", err)
	}
	select {
	case got := <-dev.outCh:
		if string(got) != string(outPkt) {
			t.Fatalf("helper TUN got %x, want %x", got, outPkt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for packet at helper TUN")
	}

	// Helper TUN -> client.
	inPkt := []byte{0x45, 0x00, 0x00, 0x18, 0x11, 0x22, 0x33, 0x44}
	dev.inCh <- inPkt
	buf := make([]byte, 2048)
	n, err := clientDev.ReadPacket(buf)
	if err != nil {
		t.Fatalf("clientDev.ReadPacket: %v", err)
	}
	if string(buf[:n]) != string(inPkt) {
		t.Fatalf("client got %x, want %x", buf[:n], inPkt)
	}

	// Simulate abrupt client crash by closing raw clientConn while dev.ReadPacket is blocked.
	_ = clientConn.Close()

	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("onClientDisconnect did not fire on client pipe EOF")
	}
	select {
	case <-srv.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("TunDataPipeServer did not exit cleanly after client disconnect")
	}
}

func TestTunDataPipeServer_KeepDeviceOpenOnCrashRetain(t *testing.T) {
	dev := newMockBlockingTun()
	ln := &fakePipeListener{
		addr:   `\\.\pipe\protom-test-retain`,
		accept: make(chan ipcAccepted, 1),
		closed: make(chan struct{}),
	}

	disconnected := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := startTunDataListener(ctx, ln, dev, func() bool {
		select {
		case disconnected <- struct{}{}:
		default:
		}
		return true // Retain TUN device open as emergency traffic block.
	})

	serverConn, clientConn := net.Pipe()
	ln.accept <- ipcAccepted{conn: serverConn, peer: IPCPeer{PID: 43}}

	clientDev, err := NewStreamTunDevice(clientConn, "mock-wintun", 1400, nil)
	if err != nil {
		t.Fatalf("NewStreamTunDevice: %v", err)
	}

	// Verify connection is active by passing one packet.
	outPkt := []byte{0x45, 0x00, 0x00, 0x14, 0x01, 0x02, 0x03, 0x04}
	if _, err := clientDev.WritePacket(outPkt); err != nil {
		t.Fatalf("clientDev.WritePacket: %v", err)
	}
	select {
	case <-dev.outCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for packet at helper TUN")
	}

	// Simulate abrupt client crash while dev.ReadPacket is still blocked.
	_ = clientConn.Close()

	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("onClientDisconnect did not fire")
	}
	select {
	case <-srv.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("TunDataPipeServer deadlocked waiting on retained dev.ReadPacket")
	}

	// Critical regression check: dev MUST still be open (emergency block intact).
	select {
	case <-dev.closed:
		t.Fatal("bridgeTunToStreamOnDisconnect closed retained TunDevice!")
	default:
	}

	// Closing dev later (when user disengages Kill Switch) cleanly unblocks the pump goroutine.
	if err := dev.Close(); err != nil {
		t.Fatalf("late dev.Close: %v", err)
	}
}

func TestTunDataPipeServer_CloseKeepDevicePreservesDevice(t *testing.T) {
	dev := newMockBlockingTun()
	ln := &fakePipeListener{
		addr:   `\\.\pipe\protom-test-close-keep`,
		accept: make(chan ipcAccepted, 1),
		closed: make(chan struct{}),
	}

	var disconnectFired bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := startTunDataListener(ctx, ln, dev, func() bool {
		disconnectFired = true
		return false
	})

	serverConn, clientConn := net.Pipe()
	ln.accept <- ipcAccepted{conn: serverConn, peer: IPCPeer{PID: 44}}

	clientDev, err := NewStreamTunDevice(clientConn, "mock-wintun", 1400, nil)
	if err != nil {
		t.Fatalf("NewStreamTunDevice: %v", err)
	}
	defer clientDev.Close()

	outPkt := []byte{0x45, 0x00, 0x00, 0x14, 0xde, 0xad, 0xbe, 0xef}
	if _, err := clientDev.WritePacket(outPkt); err != nil {
		t.Fatalf("clientDev.WritePacket: %v", err)
	}
	select {
	case <-dev.outCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for packet at helper TUN")
	}

	// Graceful tun.down with retainOnDown == true: close pipe server WITHOUT closing dev.
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.CloseKeepDevice()
	}()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("CloseKeepDevice: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CloseKeepDevice deadlocked waiting on retained dev.ReadPacket")
	}

	if disconnectFired {
		t.Fatal("CloseKeepDevice must not trigger onClientDisconnect")
	}
	select {
	case <-dev.closed:
		t.Fatal("CloseKeepDevice closed retained TunDevice!")
	default:
	}

	// Clean up retained device.
	if err := dev.Close(); err != nil {
		t.Fatalf("dev.Close: %v", err)
	}
}
