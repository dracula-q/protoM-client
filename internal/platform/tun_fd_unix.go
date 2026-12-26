//go:build unix

package platform

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

// fdTunDevice wraps a raw Unix TUN file descriptor with strict single-owner
// sync.Once close semantics so the descriptor is closed exactly once (never
// leaked, never double-closed).
type fdTunDevice struct {
	name string
	mtu  int
	file *os.File

	closed    atomic.Bool
	peerLost  atomic.Bool
	closeOnce sync.Once
	closeErr  error
	onClose   func() error
}

func newFDTunDevice(fd int, name string, mtu int, onClose func() error) (*fdTunDevice, error) {
	if fd < 0 {
		return nil, fmt.Errorf("platform: invalid TUN file descriptor %d", fd)
	}
	if mtu < 576 || mtu > 65535 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("platform: invalid TUN MTU %d", mtu)
	}
	// Non-blocking mode lets Go's runtime netpoller manage Read/Write so Close()
	// immediately unblocks any blocked ReadPacket call without hanging.
	_ = unix.SetNonblock(fd, true)
	f := os.NewFile(uintptr(fd), name)
	if f == nil {
		_ = unix.Close(fd)
		return nil, errors.New("platform: failed to wrap TUN file descriptor")
	}
	return &fdTunDevice{
		name:    name,
		mtu:     mtu,
		file:    f,
		onClose: onClose,
	}, nil
}

// OpenTunFromFD takes single ownership of a Unix TUN/packet file descriptor
// (for example, one received from a privileged helper over SCM_RIGHTS) and
// wraps it as a TunDevice. If wrapping fails, fd is closed before returning
// the error. On Close(), onClose (if non-nil) and fd close run at most once.
func OpenTunFromFD(fd int, name string, mtu int, onClose func() error) (TunDevice, error) {
	if name == "" {
		name = DefaultTunName
	}
	return newFDTunDevice(fd, name, mtu, onClose)
}

// OpenTunFromFDWithLease is like OpenTunFromFD but also binds a client-side
// lifetime lease file descriptor (received alongside the TUN fd via SCM_RIGHTS)
// to the returned TunDevice. leaseFD stays open while the device is alive and
// is closed automatically on Close() (or if wrapping fails). If the client
// process crashes or is SIGKILLed, the kernel closes leaseFD immediately,
// delivering instant EOF to the helper's WatchLeaseEOF monitor. Conversely, if
// the helper exits or is SIGKILLed while the session is active, the client
// observes immediate EOF on leaseFD, closes the TUN descriptor, and fails the
// session with ErrHelperDisconnected without waiting for a polling timer.
func OpenTunFromFDWithLease(fd, leaseFD int, name string, mtu int, onClose func() error) (TunDevice, error) {
	if leaseFD < 0 {
		return OpenTunFromFD(fd, name, mtu, onClose)
	}
	if name == "" {
		name = DefaultTunName
	}
	dev, err := newFDTunDevice(fd, name, mtu, nil)
	if err != nil {
		_ = unix.Close(leaseFD)
		return nil, err
	}

	var stopLease func()
	var stopOnce sync.Once
	stopWatch := func() {
		stopOnce.Do(func() {
			if stopLease != nil {
				stopLease()
			}
		})
	}

	dev.onClose = func() error {
		var err error
		// Skip IPC tun.down when the helper already disconnected unexpectedly so
		// we do not stall on a dead socket or interfere with a restarted helper.
		if onClose != nil && !dev.peerLost.Load() {
			err = onClose()
		}
		stopWatch()
		return err
	}

	stopLease = WatchLeaseEOF(leaseFD, func() {
		if dev.closed.Load() {
			return
		}
		dev.peerLost.Store(true)
		dev.closed.Store(true)
		_ = dev.file.Close()
	})
	return dev, nil
}

// CloseFD closes an OS file descriptor when fd >= 0.
func CloseFD(fd int) error {
	if fd < 0 {
		return nil
	}
	return unix.Close(fd)
}

// NewLeasePair creates an AF_UNIX SOCK_STREAM close-on-exec socket pair for
// binding a privileged TUN helper session to an unprivileged client's process
// lifetime. The helper retains serverEnd and passes clientEnd to the client via
// SCM_RIGHTS (with CloseAfterSend: true). If the client exits or is SIGKILLed,
// the kernel immediately closes clientEnd and WatchLeaseEOF observes EOF on
// serverEnd.
func NewLeasePair() (serverEnd, clientEnd int, err error) {
	syscall.ForkLock.RLock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.CloseOnExec(fds[0])
		unix.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return -1, -1, fmt.Errorf("platform: create lease socketpair: %w", err)
	}
	return fds[0], fds[1], nil
}

// WatchLeaseEOF takes ownership of serverFD (from NewLeasePair) and monitors it
// in a background goroutine. As soon as the peer end closes (normal close,
// crash, or SIGKILL), serverFD is closed and onClosed is invoked at most once.
//
// Calling the returned stop function cancels monitoring, closes serverFD, and
// suppresses onClosed (safe to call multiple times or from inside onClosed).
func WatchLeaseEOF(serverFD int, onClosed func()) (stop func()) {
	if serverFD < 0 {
		return func() {}
	}
	_ = unix.SetNonblock(serverFD, true)
	f := os.NewFile(uintptr(serverFD), "protom-lease")
	if f == nil {
		_ = unix.Close(serverFD)
		return func() {}
	}

	var (
		stopped   atomic.Bool
		closeOnce sync.Once
		fireOnce  sync.Once
	)
	closeFile := func() {
		closeOnce.Do(func() {
			_ = f.Close()
		})
	}

	go func() {
		defer closeFile()
		var buf [64]byte
		for {
			_, err := f.Read(buf[:])
			if err != nil {
				if errors.Is(err, io.EOF) || !stopped.Load() {
					if !stopped.Load() && onClosed != nil {
						fireOnce.Do(onClosed)
					}
				}
				return
			}
		}
	}()

	return func() {
		stopped.Store(true)
		closeFile()
	}
}

func (d *fdTunDevice) ReadPacket(buf []byte) (int, error) {
	if d.peerLost.Load() {
		return 0, ErrHelperDisconnected
	}
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	n, err := d.file.Read(buf)
	if err != nil && d.peerLost.Load() {
		return 0, ErrHelperDisconnected
	}
	return n, err
}

func (d *fdTunDevice) WritePacket(pkt []byte) (int, error) {
	if d.peerLost.Load() {
		return 0, ErrHelperDisconnected
	}
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	n, err := d.file.Write(pkt)
	if err != nil && d.peerLost.Load() {
		return 0, ErrHelperDisconnected
	}
	return n, err
}

func (d *fdTunDevice) MTU() int     { return d.mtu }
func (d *fdTunDevice) Name() string { return d.name }

// DupFD returns a newly duplicated (F_DUPFD_CLOEXEC) file descriptor referring
// to the same underlying kernel TUN/file description, safe for passing over
// Unix IPC SCM_RIGHTS. Caller owns the returned descriptor.
func (d *fdTunDevice) DupFD() (int, error) {
	if d.closed.Load() {
		return -1, os.ErrClosed
	}
	raw, err := d.file.SyscallConn()
	if err != nil {
		return -1, err
	}
	dupFD := -1
	var dupErr error
	if cerr := raw.Control(func(fd uintptr) {
		dupFD, dupErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	}); cerr != nil {
		return -1, cerr
	}
	if dupErr != nil {
		return -1, dupErr
	}
	return dupFD, nil
}

func (d *fdTunDevice) Close() error {
	d.closeOnce.Do(func() {
		d.closed.Store(true)
		var errs []error
		if d.onClose != nil {
			if err := d.onClose(); err != nil {
				errs = append(errs, err)
			}
		}
		if err := d.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
		d.closeErr = errors.Join(errs...)
	})
	return d.closeErr
}
