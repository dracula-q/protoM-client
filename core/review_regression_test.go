package core_test

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/tunnel"
)

func TestReviewSnapshotConcurrentStartStop(t *testing.T) {
	c, err := config.LoadClient("../configs/client.example.json")
	if err != nil {
		t.Fatal(err)
	}
	c.SOCKS5 = "127.0.0.1:0"

	for iter := 0; iter < 15; iter++ {
		e := core.NewEngine()
		ctx := context.Background()
		done := make(chan error, 1)
		go func() {
			_, err := e.Start(ctx, core.StartRequest{Mode: core.ModeLocal, Config: c})
			done <- err
		}()

		var stopSnap atomic.Bool
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for !stopSnap.Load() {
					snap := e.Snapshot()
					if snap.State == core.StateStarting {
						if snap.SOCKS5Addr != "" || !snap.StartedAt.IsZero() {
							t.Errorf("inconsistent starting snapshot: socks=%q startedAt=%v", snap.SOCKS5Addr, snap.StartedAt)
							return
						}
					}
					if snap.State == core.StateRunning {
						if snap.SOCKS5Addr == "" || snap.StartedAt.IsZero() {
							t.Errorf("inconsistent running snapshot: socks=%q startedAt=%v", snap.SOCKS5Addr, snap.StartedAt)
							return
						}
					}
				}
			}()
		}

		if err := <-done; err != nil {
			stopSnap.Store(true)
			wg.Wait()
			t.Fatalf("iter %d: Start: %v", iter, err)
		}
		if err := e.Stop(ctx); err != nil {
			stopSnap.Store(true)
			wg.Wait()
			t.Fatalf("iter %d: Stop: %v", iter, err)
		}
		stopSnap.Store(true)
		wg.Wait()
	}
}

func TestSnapshotConcurrentCanceledStart(t *testing.T) {
	c, err := config.LoadClient("../configs/client.example.json")
	if err != nil {
		t.Fatal(err)
	}
	c.SOCKS5 = "127.0.0.1:0"

	for iter := 0; iter < 10; iter++ {
		e := core.NewEngine()
		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = e.Start(ctx, core.StartRequest{Mode: core.ModeLocal, Config: c})
		}()

		var stopSnap atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stopSnap.Load() {
				snap := e.Snapshot()
				if snap.State == core.StateStarting && (snap.SOCKS5Addr != "" || !snap.StartedAt.IsZero()) {
					t.Errorf("inconsistent starting snapshot during cancel: %+v", snap)
					return
				}
			}
		}()

		cancel()
		<-done
		_ = e.Stop(context.Background())
		stopSnap.Store(true)
		wg.Wait()
	}
}

type mockTunDevice struct {
	eofCh     chan struct{}
	closeCh   chan struct{}
	eofOnce   sync.Once
	closeOnce sync.Once
	closed    atomic.Int32
}

func newMockTunDevice() *mockTunDevice {
	return &mockTunDevice{
		eofCh:   make(chan struct{}),
		closeCh: make(chan struct{}),
	}
}

func (d *mockTunDevice) triggerEOF() {
	d.eofOnce.Do(func() { close(d.eofCh) })
}

func (d *mockTunDevice) ReadPacket([]byte) (int, error) {
	select {
	case <-d.eofCh:
		return 0, io.EOF
	case <-d.closeCh:
		return 0, io.ErrClosedPipe
	}
}

func (d *mockTunDevice) WritePacket(pkt []byte) (int, error) {
	select {
	case <-d.eofCh:
		return 0, io.EOF
	case <-d.closeCh:
		return 0, io.ErrClosedPipe
	default:
		return len(pkt), nil
	}
}

func (d *mockTunDevice) MTU() int { return 1500 }

func (d *mockTunDevice) Close() error {
	d.closeOnce.Do(func() {
		d.closed.Add(1)
		close(d.closeCh)
	})
	return nil
}

type stackTunHook struct {
	dev        *mockTunDevice
	wireConfig bool
}

func (h *stackTunHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	cfg := tunnel.Config{
		MTU:        h.dev.MTU(),
		IPv6Policy: tunnel.IPv6Block,
		DNSAddr:    netip.MustParseAddr("198.18.0.2"),
	}
	if h.wireConfig {
		cfg.OnFatal = req.OnFatal
	}
	return tunnel.New(h.dev, req.Balancer, cfg)
}

func TestTunFatalEOFTeardownAndEvents(t *testing.T) {
	for _, wireConfig := range []bool{true, false} {
		name := "viaSetOnFatal"
		if wireConfig {
			name = "viaConfigOnFatal"
		}
		t.Run(name, func(t *testing.T) {
			u, sec := randomKeys(t)
			cfg := &config.Client{
				Links: []string{makeTestLink("node", "127.0.0.1:1", u.ID, u.PSK, sec).String()},
			}

			eng := core.NewEngine()
			evCh, unsub := eng.Subscribe()
			defer unsub()

			dev := newMockTunDevice()
			sid, err := eng.Start(context.Background(), core.StartRequest{
				Mode:               core.ModeTUN,
				ProfileID:          "p-tun",
				ProfileName:        "TUN Profile",
				Config:             cfg,
				SkipLocalListeners: true,
				TunHook:            &stackTunHook{dev: dev, wireConfig: wireConfig},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			if snap := eng.Snapshot(); snap.State != core.StateRunning {
				t.Fatalf("expected running, got %s", snap.State)
			}

			// Simulate unexpected TUN device EOF.
			dev.triggerEOF()

			// Wait for StateFailed event without deadlock.
			deadline := time.After(3 * time.Second)
			var sawFailed bool
			var failEv core.Event
			for !sawFailed {
				select {
				case ev := <-evCh:
					if ev.SessionID == sid && ev.State == core.StateFailed {
						sawFailed = true
						failEv = ev
					}
				case <-deadline:
					t.Fatalf("timed out waiting for StateFailed event; current snapshot=%+v", eng.Snapshot())
				}
			}
			if failEv.Error == "" {
				t.Fatalf("expected non-empty error in StateFailed event: %+v", failEv)
			}

			snap := eng.Snapshot()
			if snap.State != core.StateFailed {
				t.Fatalf("expected snapshot state failed, got %s", snap.State)
			}
			if snap.LastError == "" {
				t.Fatalf("expected non-empty LastError after TUN EOF")
			}
			if dev.closed.Load() != 1 {
				t.Fatalf("expected TUN device to be closed once on fatal teardown, got %d", dev.closed.Load())
			}

			// Subsequent Stop must succeed cleanly and transition to idle.
			if err := eng.Stop(context.Background()); err != nil {
				t.Fatalf("Stop after fatal TUN EOF: %v", err)
			}
			if snap := eng.Snapshot(); snap.State != core.StateIdle {
				t.Fatalf("expected idle after Stop, got %s", snap.State)
			}

			// Engine must accept a fresh Start after fatal teardown.
			dev2 := newMockTunDevice()
			sid2, err := eng.Start(context.Background(), core.StartRequest{
				Mode:               core.ModeTUN,
				ProfileID:          "p-tun-2",
				Config:             cfg,
				SkipLocalListeners: true,
				TunHook:            &stackTunHook{dev: dev2, wireConfig: wireConfig},
			})
			if err != nil {
				t.Fatalf("second Start after fatal teardown: %v", err)
			}
			if sid2 <= sid {
				t.Fatalf("expected increasing session ID: sid1=%d sid2=%d", sid, sid2)
			}
			if err := eng.Stop(context.Background()); err != nil {
				t.Fatalf("second Stop: %v", err)
			}
			if snap := eng.Snapshot(); snap.State != core.StateIdle {
				t.Fatalf("expected idle after normal Stop, got %s", snap.State)
			}
		})
	}
}

func TestTunFatalEOFDuringStartAndConcurrentStop(t *testing.T) {
	u, sec := randomKeys(t)
	cfg := &config.Client{
		Links: []string{makeTestLink("node", "127.0.0.1:1", u.ID, u.PSK, sec).String()},
	}

	// Case 1: TUN device already at EOF before Start finishes.
	t.Run("earlyEOF", func(t *testing.T) {
		eng := core.NewEngine()
		dev := newMockTunDevice()
		dev.triggerEOF()

		_, err := eng.Start(context.Background(), core.StartRequest{
			Mode:               core.ModeTUN,
			Config:             cfg,
			SkipLocalListeners: true,
			TunHook:            &stackTunHook{dev: dev, wireConfig: false},
		})
		// Either Start failed immediately during startup, or it committed and
		// fatal teardown transitions it to StateFailed immediately after.
		if err == nil {
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if eng.Snapshot().State == core.StateFailed {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		if snap := eng.Snapshot(); snap.State != core.StateFailed {
			t.Fatalf("expected StateFailed after early TUN EOF, got %s (startErr=%v)", snap.State, err)
		}
		if err := eng.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})

	// Case 2: Concurrent Stop racing with unexpected TUN EOF must not deadlock or race.
	t.Run("concurrentStopAndEOF", func(t *testing.T) {
		for i := 0; i < 10; i++ {
			eng := core.NewEngine()
			dev := newMockTunDevice()
			_, err := eng.Start(context.Background(), core.StartRequest{
				Mode:               core.ModeTUN,
				Config:             cfg,
				SkipLocalListeners: true,
				TunHook:            &stackTunHook{dev: dev, wireConfig: true},
			})
			if err != nil {
				t.Fatalf("iter %d: Start: %v", i, err)
			}
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				dev.triggerEOF()
			}()
			go func() {
				defer wg.Done()
				_ = eng.Stop(context.Background())
			}()
			wg.Wait()

			if err := eng.Stop(context.Background()); err != nil {
				t.Fatalf("iter %d: final Stop: %v", i, err)
			}
			if st := eng.Snapshot().State; st != core.StateIdle {
				t.Fatalf("iter %d: expected idle after final Stop, got %s", i, st)
			}
		}
	})

	// Case 3: Custom TunHook invoking req.OnFatal synchronously must not deadlock.
	t.Run("syncOnFatalCallback", func(t *testing.T) {
		eng := core.NewEngine()
		var onFatalFn func(error)
		closed := make(chan struct{})
		hook := &customFatalHook{
			onStart: func(req core.TunStartRequest) core.TunSession {
				onFatalFn = req.OnFatal
				return &chanCloseTunSession{closed: closed}
			},
		}
		_, err := eng.Start(context.Background(), core.StartRequest{
			Mode:               core.ModeTUN,
			Config:             cfg,
			SkipLocalListeners: true,
			TunHook:            hook,
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		onFatalFn(errors.New("simulated device vanished"))
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for custom TunSession.Close after OnFatal")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if eng.Snapshot().State == core.StateFailed {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if st := eng.Snapshot().State; st != core.StateFailed {
			t.Fatalf("expected StateFailed, got %s", st)
		}
	})
}

type customFatalHook struct {
	onStart func(req core.TunStartRequest) core.TunSession
}

func (h *customFatalHook) Start(_ context.Context, req core.TunStartRequest) (core.TunSession, error) {
	return h.onStart(req), nil
}

type chanCloseTunSession struct {
	once   sync.Once
	closed chan struct{}
}

func (s *chanCloseTunSession) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}
