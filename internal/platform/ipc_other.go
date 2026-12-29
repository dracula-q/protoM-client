//go:build (!linux || android) && !windows

package platform

import (
	"bufio"
	"context"
	"net"
)

// SupportsIPCFDPassing reports whether local IPC supports passing OS file
// descriptors out-of-band.
func SupportsIPCFDPassing() bool { return false }

func closeIPCFD(int) {}

func writeJSONLineWithFDs(net.Conn, any, []int) error { return ErrUnsupported }

func readLineBoundedWithFDs(conn net.Conn, limit int) ([]byte, []int, error) {
	line, err := readLineBounded(bufio.NewReaderSize(conn, 4096), limit)
	return line, nil, err
}

// DefaultIPCEndpoint returns ErrUnsupported on platforms without local control IPC.
func DefaultIPCEndpoint(string) (string, error) {
	return "", ErrUnsupported
}

// DefaultHelperIPCEndpointForUID returns ErrUnsupported on platforms without local control IPC.
func DefaultHelperIPCEndpointForUID(int) (string, error) {
	return DefaultIPCEndpoint("helper")
}

// HelperIPCEndpointCandidates returns nil on platforms without local control IPC.
func HelperIPCEndpointCandidates(int) []string {
	ep, err := DefaultIPCEndpoint("helper")
	if err != nil || ep == "" {
		return nil
	}
	return []string{ep}
}

func listenIPC(string) (ipcListener, error) {
	return nil, ErrUnsupported
}

func listenIPCWithOptions(string, IPCServerOptions) (ipcListener, error) {
	return nil, ErrUnsupported
}

func listenInheritedIPC(string, IPCServerOptions) (ipcListener, error) {
	return nil, ErrUnsupported
}

// InstalledHelperSocketPath is Linux-specific.
func InstalledHelperSocketPath(int) string { return "" }

func dialIPC(context.Context, string) (net.Conn, error) {
	return nil, ErrUnsupported
}
