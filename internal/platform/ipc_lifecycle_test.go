package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestIPCServerCloseDuringConcurrentServeAndDial(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Unix socket IPC test runs on Linux")
	}
	for i := 0; i < 25; i++ {
		sock := filepath.Join(t.TempDir(), fmt.Sprintf("race-%d.sock", i))
		srv, err := NewIPCServer(sock, func(_ context.Context, _ IPCPeer, req IPCRequest) (any, error) {
			if req.Op == IPCOpPing {
				return map[string]bool{"pong": true}, nil
			}
			return nil, ErrIPCUnknownOp
		})
		if err != nil {
			t.Fatalf("iteration %d: NewIPCServer: %v", i, err)
		}
		done := make(chan error, 1)
		go func() { done <- srv.Serve() }()

		var dialers sync.WaitGroup
		for j := 0; j < 4; j++ {
			dialers.Add(1)
			go func() {
				defer dialers.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
				defer cancel()
				_, _ = CallIPC(ctx, sock, IPCRequest{ID: "r", Op: IPCOpPing})
			}()
		}

		if err := srv.Close(); err != nil {
			t.Fatalf("iteration %d: Close: %v", i, err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("iteration %d: Serve returned %v", i, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: Serve did not exit after Close", i)
		}
		dialers.Wait()
		if err := srv.Close(); err != nil {
			t.Fatalf("iteration %d: second Close: %v", i, err)
		}
		if err := srv.Serve(); err != nil {
			t.Fatalf("iteration %d: Serve after Close: %v", i, err)
		}
	}
}

func TestTunDataPipeServerCloseRacingAcceptedConnectionDoesNotHang(t *testing.T) {
	for i := 0; i < 30; i++ {
		dev := newMockBlockingTun()
		ln := &fakePipeListener{
			addr:   fmt.Sprintf(`\\.\pipe\protom-race-%d`, i),
			accept: make(chan ipcAccepted),
			closed: make(chan struct{}),
		}
		srv := startTunDataListener(context.Background(), ln, dev, func() bool { return false })
		serverConn, clientConn := net.Pipe()
		accepted := make(chan struct{})
		go func() {
			ln.accept <- ipcAccepted{conn: serverConn, peer: IPCPeer{PID: 46}}
			close(accepted)
		}()
		<-accepted

		closed := make(chan struct{})
		var closeErr error
		go func() {
			closeErr = srv.Close()
			close(closed)
		}()
		select {
		case <-closed:
			if closeErr != nil {
				t.Fatalf("iteration %d: Close: %v", i, closeErr)
			}
		case <-time.After(2 * time.Second):
			_ = clientConn.Close()
			_ = dev.Close()
			t.Fatalf("iteration %d: TunDataPipeServer.Close deadlocked during accepted-connection race", i)
		}
		_ = clientConn.Close()
		if err := srv.Close(); err != nil {
			t.Fatalf("iteration %d: repeated Close: %v", i, err)
		}
		if err := dev.Close(); !errors.Is(err, os.ErrClosed) && err != nil {
			t.Fatalf("iteration %d: dev.Close: %v", i, err)
		}
	}
}
