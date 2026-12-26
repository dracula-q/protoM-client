package tunnel

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
)

type noopDialer struct{}

func (noopDialer) Open(mux.Addr, []byte) (*mux.Stream, error) {
	return nil, errors.New("noop dialer")
}

func (noopDialer) DialUDP(func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
	return nil, errors.New("noop dialer")
}

type scriptedTunDevice struct {
	readCh   chan []byte
	readErr  chan error
	writeErr atomic.Pointer[error]
	closed   chan struct{}
	once     sync.Once
	mtu      int
}

func newScriptedTunDevice() *scriptedTunDevice {
	return &scriptedTunDevice{
		readCh:  make(chan []byte, 4),
		readErr: make(chan error, 1),
		closed:  make(chan struct{}),
		mtu:     1500,
	}
}

func (d *scriptedTunDevice) ReadPacket(buf []byte) (int, error) {
	select {
	case err := <-d.readErr:
		return 0, err
	case pkt := <-d.readCh:
		return copy(buf, pkt), nil
	case <-d.closed:
		return 0, os.ErrClosed
	}
}

func (d *scriptedTunDevice) WritePacket(pkt []byte) (int, error) {
	if ep := d.writeErr.Load(); ep != nil {
		return 0, *ep
	}
	select {
	case <-d.closed:
		return 0, os.ErrClosed
	default:
		return len(pkt), nil
	}
}

func (d *scriptedTunDevice) MTU() int { return d.mtu }

func (d *scriptedTunDevice) Close() error {
	d.once.Do(func() { close(d.closed) })
	return nil
}

func TestStackFatalReadEOFInvokesOnFatalAsyncWithoutDeadlock(t *testing.T) {
	dev := newScriptedTunDevice()

	fatalCh := make(chan error, 2)
	var st *Stack
	var stReady sync.WaitGroup
	stReady.Add(1)

	var err error
	st, err = New(dev, noopDialer{}, Config{
		MTU:        1500,
		IPv6Policy: IPv6Block,
		DNSAddr:    netip.MustParseAddr("198.18.0.2"),
		OnFatal: func(ferr error) {
			stReady.Wait()
			// Must be safe to call st.Close() synchronously inside OnFatal without deadlocking.
			_ = st.Close()
			fatalCh <- ferr
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	stReady.Done()

	dev.readErr <- io.EOF

	select {
	case ferr := <-fatalCh:
		if !errors.Is(ferr, io.EOF) {
			t.Fatalf("expected wrapped io.EOF, got %v", ferr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnFatal (possible deadlock)")
	}

	// Ensure OnFatal fires only once.
	select {
	case extra := <-fatalCh:
		t.Fatalf("unexpected duplicate OnFatal: %v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestStackNormalCloseDoesNotInvokeOnFatal(t *testing.T) {
	dev := newScriptedTunDevice()
	var called atomic.Int32

	st, err := New(dev, noopDialer{}, Config{
		MTU:        1500,
		IPv6Policy: IPv6Block,
		OnFatal: func(error) {
			called.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if n := called.Load(); n != 0 {
		t.Fatalf("expected OnFatal not to be called on normal Close, got %d", n)
	}
}

func TestStackSetOnFatalDeliversEarlyEOF(t *testing.T) {
	dev := newScriptedTunDevice()
	dev.readErr <- io.EOF

	st, err := New(dev, noopDialer{}, Config{
		MTU:        1500,
		IPv6Policy: IPv6Block,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer st.Close()

	// Wait briefly so readLoop observes EOF before SetOnFatal is attached.
	time.Sleep(25 * time.Millisecond)

	got := make(chan error, 1)
	st.SetOnFatal(func(ferr error) {
		_ = st.Close()
		got <- ferr
	})

	select {
	case ferr := <-got:
		if !errors.Is(ferr, io.EOF) {
			t.Fatalf("expected io.EOF from SetOnFatal, got %v", ferr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SetOnFatal early-EOF delivery")
	}
}

func TestIsFatalWriteErrClassification(t *testing.T) {
	if !isFatalWriteErr(io.EOF) {
		t.Fatal("io.EOF must be fatal")
	}
	if !isFatalWriteErr(os.ErrClosed) {
		t.Fatal("os.ErrClosed must be fatal")
	}
	if !isFatalWriteErr(io.ErrClosedPipe) {
		t.Fatal("io.ErrClosedPipe must be fatal")
	}
	if isFatalWriteErr(errors.New("temporary ring buffer full")) {
		t.Fatal("transient non-fatal write error must not be treated as fatal")
	}
}
