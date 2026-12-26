//go:build unix && !android

package mobile

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"

	"github.com/dracula-q/protoM-client/internal/platform"
)

// hostFDTunDevice mirrors platform.AdoptTunFD single-owner sync.Once close
// semantics on non-Android Unix hosts so unit tests can exercise real OS file
// descriptors (pipes/socketpairs) with -race.
type hostFDTunDevice struct {
	name      string
	mtu       int
	file      *os.File
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

func adoptTunFD(fd int, mtu int) (platform.TunDevice, error) {
	if fd < 0 {
		return nil, fmt.Errorf("mobile: invalid TUN file descriptor %d", fd)
	}
	if mtu < 576 || mtu > 65535 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("mobile: invalid TUN MTU %d", mtu)
	}
	_ = unix.SetNonblock(fd, true)
	f := os.NewFile(uintptr(fd), "android-tun")
	if f == nil {
		_ = unix.Close(fd)
		return nil, errors.New("mobile: failed to wrap TUN file descriptor")
	}
	return &hostFDTunDevice{
		name: "android-tun",
		mtu:  mtu,
		file: f,
	}, nil
}

func (d *hostFDTunDevice) ReadPacket(buf []byte) (int, error) {
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	return d.file.Read(buf)
}

func (d *hostFDTunDevice) WritePacket(pkt []byte) (int, error) {
	if d.closed.Load() {
		return 0, os.ErrClosed
	}
	return d.file.Write(pkt)
}

func (d *hostFDTunDevice) MTU() int     { return d.mtu }
func (d *hostFDTunDevice) Name() string { return d.name }

func (d *hostFDTunDevice) Close() error {
	d.closeOnce.Do(func() {
		d.closed.Store(true)
		if err := d.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			d.closeErr = err
		}
	})
	return d.closeErr
}
