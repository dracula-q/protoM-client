package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
)

const maxStreamTunPacketBytes = 65535

// NewStreamTunDevice wraps any bidirectional byte stream (such as a Windows
// Named Pipe or a Unix socketpair) as a length-prefixed L3 TunDevice so a
// privileged helper can relay packets on platforms without OS FD passing.
// Framing is 4-byte big-endian uint32 packet length followed by raw IP bytes.
func NewStreamTunDevice(rwc io.ReadWriteCloser, name string, mtu int, onClose func() error) (TunDevice, error) {
	if rwc == nil {
		return nil, errors.New("platform: stream TUN requires a non-nil ReadWriteCloser")
	}
	if name == "" {
		name = DefaultTunName
	}
	if mtu < 576 || mtu > 65535 {
		return nil, fmt.Errorf("platform: invalid stream TUN MTU %d", mtu)
	}
	return &streamTunDevice{
		rwc:     rwc,
		name:    name,
		mtu:     mtu,
		onClose: onClose,
	}, nil
}

type streamTunDevice struct {
	rwc     io.ReadWriteCloser
	name    string
	mtu     int
	onClose func() error

	readMu    sync.Mutex
	writeMu   sync.Mutex
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func (d *streamTunDevice) ReadPacket(buf []byte) (int, error) {
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	d.readMu.Lock()
	defer d.readMu.Unlock()

	var hdr [4]byte
	if _, err := io.ReadFull(d.rwc, hdr[:]); err != nil {
		if d.closed.Load() {
			return 0, os.ErrClosed
		}
		return 0, err
	}
	pktLen := int(binary.BigEndian.Uint32(hdr[:]))
	if pktLen == 0 {
		return 0, nil
	}
	if pktLen > maxStreamTunPacketBytes {
		return 0, fmt.Errorf("platform: stream TUN packet length %d exceeds limit", pktLen)
	}
	if pktLen <= len(buf) {
		if _, err := io.ReadFull(d.rwc, buf[:pktLen]); err != nil {
			if d.closed.Load() {
				return 0, os.ErrClosed
			}
			return 0, err
		}
		return pktLen, nil
	}
	// Caller's buffer is smaller than packet: read into temp and copy prefix so
	// framing stays synchronized.
	tmp := make([]byte, pktLen)
	if _, err := io.ReadFull(d.rwc, tmp); err != nil {
		if d.closed.Load() {
			return 0, os.ErrClosed
		}
		return 0, err
	}
	return copy(buf, tmp), nil
}

func (d *streamTunDevice) WritePacket(pkt []byte) (int, error) {
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	if len(pkt) == 0 {
		return 0, nil
	}
	if len(pkt) > maxStreamTunPacketBytes {
		return 0, fmt.Errorf("platform: stream TUN packet length %d exceeds limit", len(pkt))
	}
	d.writeMu.Lock()
	defer d.writeMu.Unlock()

	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(pkt)))
	if err := writeAll(d.rwc, hdr[:]); err != nil {
		if d.closed.Load() {
			return 0, os.ErrClosed
		}
		return 0, err
	}
	if err := writeAll(d.rwc, pkt); err != nil {
		if d.closed.Load() {
			return 0, os.ErrClosed
		}
		return 0, err
	}
	return len(pkt), nil
}

func (d *streamTunDevice) MTU() int     { return d.mtu }
func (d *streamTunDevice) Name() string { return d.name }

func (d *streamTunDevice) Close() error {
	d.closeOnce.Do(func() {
		d.closed.Store(true)
		var errs []error
		if d.onClose != nil {
			if err := d.onClose(); err != nil {
				errs = append(errs, err)
			}
		}
		if err := d.rwc.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
		d.closeErr = errors.Join(errs...)
	})
	return d.closeErr
}

// BridgeTunToStream pumps L3 packets bidirectionally between a real TunDevice
// (e.g., Wintun inside a privileged Windows helper) and a length-prefixed
// stream connection consumed by NewStreamTunDevice on the unprivileged side.
// Returns when either side closes or encounters an I/O error. Both ends are
// closed before returning so neither pump goroutine can block indefinitely.
func BridgeTunToStream(dev TunDevice, rwc io.ReadWriteCloser) error {
	return bridgeTunToStreamOnDisconnect(dev, rwc, nil)
}

func bridgeTunToStreamOnDisconnect(dev TunDevice, rwc io.ReadWriteCloser, onDisconnect func() bool) error {
	if dev == nil || rwc == nil {
		return errors.New("platform: BridgeTunToStream requires non-nil dev and stream")
	}
	peer, err := NewStreamTunDevice(rwc, dev.Name(), dev.MTU(), nil)
	if err != nil {
		return err
	}

	errCh := make(chan error, 2)
	sendErr := func(e error) {
		select {
		case errCh <- e:
		default:
		}
	}
	var (
		tunWg    sync.WaitGroup
		streamWg sync.WaitGroup
	)
	tunWg.Add(1)
	streamWg.Add(1)

	// TUN -> stream
	go func() {
		defer tunWg.Done()
		buf := make([]byte, max(dev.MTU()+128, 4096))
		for {
			n, rerr := dev.ReadPacket(buf)
			if rerr != nil {
				sendErr(rerr)
				return
			}
			if n == 0 {
				continue
			}
			if _, werr := peer.WritePacket(buf[:n]); werr != nil {
				sendErr(werr)
				return
			}
		}
	}()

	// stream -> TUN
	go func() {
		defer streamWg.Done()
		buf := make([]byte, max(dev.MTU()+128, 4096))
		for {
			n, rerr := peer.ReadPacket(buf)
			if rerr != nil {
				sendErr(rerr)
				return
			}
			if n == 0 {
				continue
			}
			if _, werr := dev.WritePacket(buf[:n]); werr != nil {
				sendErr(werr)
				return
			}
		}
	}()

	firstErr := <-errCh
	_ = peer.Close()
	keepOpen := false
	if onDisconnect != nil {
		keepOpen = onDisconnect()
	}
	if !keepOpen {
		_ = dev.Close()
		tunWg.Wait()
	}
	streamWg.Wait()
	return firstErr
}

// TunDataPipeServer manages a single-session authenticated packet data pipe
// bridging a helper-owned TunDevice to an unprivileged client stream.
type TunDataPipeServer struct {
	pipeName string
	ln       ipcListener
	done     chan struct{}

	mu         sync.Mutex
	closed     bool
	activeConn net.Conn
	err        error
	suppressed atomic.Bool
	keepDevice atomic.Bool
	closeOnce  sync.Once
}

func startTunDataListener(ctx context.Context, ln ipcListener, dev TunDevice, onClientDisconnect func() (keepDeviceOpen bool)) *TunDataPipeServer {
	s := &TunDataPipeServer{
		pipeName: ln.Addr(),
		ln:       ln,
		done:     make(chan struct{}),
	}
	var (
		fireOnce       sync.Once
		disconnectKeep atomic.Bool
	)
	triggerDisconnect := func() bool {
		if s.suppressed.Load() {
			return s.keepDevice.Load()
		}
		if onClientDisconnect != nil {
			fireOnce.Do(func() {
				if onClientDisconnect() {
					disconnectKeep.Store(true)
				}
			})
		}
		return disconnectKeep.Load() || s.keepDevice.Load()
	}

	go func() {
		defer close(s.done)
		stopCtx := context.AfterFunc(ctx, func() {
			_ = ln.Close()
			s.mu.Lock()
			c := s.activeConn
			s.mu.Unlock()
			if c != nil {
				_ = c.Close()
			}
		})
		defer stopCtx()

		var accepted ipcAccepted
		for {
			a, err := ln.AcceptPeer()
			if err != nil {
				if errors.Is(err, ErrIPCUnauthorized) {
					continue
				}
				_ = ln.Close()
				s.mu.Lock()
				s.err = err
				s.mu.Unlock()
				if ctx.Err() != nil {
					s.mu.Lock()
					s.err = ctx.Err()
					s.mu.Unlock()
				}
				_ = triggerDisconnect()
				return
			}
			accepted = a
			break
		}

		// Single client owns this TUN session; close listener immediately so no
		// second client can attach to the same pipe.
		_ = ln.Close()

		s.mu.Lock()
		if s.closed {
			// Explicit Close won the race against connection registration.
			_ = accepted.conn.Close()
			s.mu.Unlock()
			return
		}
		s.activeConn = accepted.conn
		s.mu.Unlock()

		if ctx.Err() != nil {
			_ = accepted.conn.Close()
			s.mu.Lock()
			s.err = ctx.Err()
			s.mu.Unlock()
			_ = triggerDisconnect()
			return
		}

		berr := bridgeTunToStreamOnDisconnect(dev, accepted.conn, triggerDisconnect)
		_ = accepted.conn.Close()

		s.mu.Lock()
		if ctx.Err() != nil {
			s.err = ctx.Err()
		} else {
			s.err = berr
		}
		s.mu.Unlock()
	}()

	return s
}

// PipeName returns the bound data-channel pipe endpoint.
func (s *TunDataPipeServer) PipeName() string { return s.pipeName }

// Done is closed once the client disconnects, the server is closed, or ctx ends.
func (s *TunDataPipeServer) Done() <-chan struct{} { return s.done }

// Err returns the terminal error after Done() is closed.
func (s *TunDataPipeServer) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close shuts down the data-channel listener and active client stream without
// triggering onClientDisconnect (used during explicit tun.down teardown).
func (s *TunDataPipeServer) Close() error {
	s.closeOnce.Do(func() {
		s.suppressed.Store(true)
		_ = s.ln.Close()
		s.mu.Lock()
		s.closed = true
		c := s.activeConn
		s.mu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	})
	<-s.done
	return nil
}

// CloseKeepDevice shuts down the data-channel listener and active client stream
// without triggering onClientDisconnect and without closing the underlying
// TunDevice (used during graceful tun.down when retaining TUN as an emergency block).
func (s *TunDataPipeServer) CloseKeepDevice() error {
	s.keepDevice.Store(true)
	return s.Close()
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}
