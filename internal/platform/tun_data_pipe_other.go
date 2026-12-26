//go:build !windows

package platform

import "context"

// StartTunDataPipe is only implemented on Windows (Named Pipe data channel).
// Unix systems pass TUN file descriptors directly via SCM_RIGHTS.
func StartTunDataPipe(ctx context.Context, pipeName string, dev TunDevice, onClientDisconnect func() (keepDeviceOpen bool)) (*TunDataPipeServer, error) {
	return nil, ErrUnsupported
}

// ServeTunDataPipe is only implemented on Windows (Named Pipe data channel).
func ServeTunDataPipe(ctx context.Context, pipeName string, dev TunDevice, onClientDisconnect func() (keepDeviceOpen bool)) error {
	return ErrUnsupported
}

// DialTunDataPipe is only implemented on Windows (Named Pipe data channel).
func DialTunDataPipe(ctx context.Context, pipeName, name string, mtu int, onClose func() error) (TunDevice, error) {
	return nil, ErrUnsupported
}
