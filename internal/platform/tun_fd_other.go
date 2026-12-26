//go:build !unix

package platform

// OpenTunFromFD is only supported on Unix systems with OS file-descriptor TUN
// devices and SCM_RIGHTS FD passing.
func OpenTunFromFD(fd int, name string, mtu int, onClose func() error) (TunDevice, error) {
	return nil, ErrUnsupported
}

// OpenTunFromFDWithLease is only supported on Unix systems.
func OpenTunFromFDWithLease(fd, leaseFD int, name string, mtu int, onClose func() error) (TunDevice, error) {
	return nil, ErrUnsupported
}

// CloseFD is a no-op on non-Unix systems.
func CloseFD(fd int) error {
	return nil
}

// NewLeasePair is only supported on Unix systems with AF_UNIX socketpairs.
func NewLeasePair() (serverEnd, clientEnd int, err error) {
	return -1, -1, ErrUnsupported
}

// WatchLeaseEOF is a no-op stub on non-Unix systems.
func WatchLeaseEOF(serverFD int, onClosed func()) (stop func()) {
	return func() {}
}
