//go:build windows

package platform

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/user"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SupportsIPCFDPassing reports whether local IPC supports passing OS file
// descriptors out-of-band (Unix SCM_RIGHTS). Windows Named Pipes do not pass
// Unix file descriptors.
func SupportsIPCFDPassing() bool { return false }

func closeIPCFD(int) {}

func writeJSONLineWithFDs(net.Conn, any, []int) error { return ErrUnsupported }

func readLineBoundedWithFDs(conn net.Conn, limit int) ([]byte, []int, error) {
	line, err := readLineBounded(bufio.NewReaderSize(conn, 4096), limit)
	return line, nil, err
}

// StartTunDataPipe binds an authenticated Windows Named Pipe at pipeName (with
// the same current-user/LocalSystem SDDL and client-SID verification as
// IPCServer) and starts pumping L3 packets between dev and the first connected
// client in the background. When the client disconnects or crashes (pipe EOF),
// onClientDisconnect is invoked at most once so the helper can engage Kill Switch
// and tear down Wintun, routes, and DNS immediately. If onClientDisconnect
// returns keepDeviceOpen == true, only the data pipe is closed and dev remains
// open (e.g. as an emergency traffic block).
func StartTunDataPipe(ctx context.Context, pipeName string, dev TunDevice, onClientDisconnect func() (keepDeviceOpen bool)) (*TunDataPipeServer, error) {
	if dev == nil {
		return nil, errors.New("platform: StartTunDataPipe requires non-nil TunDevice")
	}
	if strings.TrimSpace(pipeName) == "" {
		var err error
		pipeName, err = DefaultIPCEndpoint("tun-data")
		if err != nil {
			return nil, err
		}
	}
	ln, err := listenIPCWithOptions(pipeName, IPCServerOptions{})
	if err != nil {
		return nil, err
	}
	return startTunDataListener(ctx, ln, dev, onClientDisconnect), nil
}

// ServeTunDataPipe binds an authenticated Windows Named Pipe at pipeName, waits
// for the client to connect, bridges L3 packets to dev via BridgeTunToStream,
// and blocks until the client disconnects/crashes or ctx is cancelled.
func ServeTunDataPipe(ctx context.Context, pipeName string, dev TunDevice, onClientDisconnect func() (keepDeviceOpen bool)) error {
	srv, err := StartTunDataPipe(ctx, pipeName, dev, onClientDisconnect)
	if err != nil {
		return err
	}
	<-srv.Done()
	return srv.Err()
}

// DialTunDataPipe connects to an authenticated Windows helper TUN data Named
// Pipe and wraps it as a length-prefixed L3 TunDevice.
func DialTunDataPipe(ctx context.Context, pipeName, name string, mtu int, onClose func() error) (TunDevice, error) {
	if strings.TrimSpace(pipeName) == "" {
		return nil, errors.New("platform: DialTunDataPipe requires a non-empty pipe name")
	}
	conn, err := dialIPC(ctx, pipeName)
	if err != nil {
		return nil, err
	}
	dev, err := NewStreamTunDevice(conn, name, mtu, onClose)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return dev, nil
}

const (
	pipeRejectRemoteClients = 0x00000008
	pipeBufferSize          = 64 << 10
)

var (
	modAdvapi32               = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonateNamedPipe  = modAdvapi32.NewProc("ImpersonateNamedPipeClient")
	procRevertToSelf          = modAdvapi32.NewProc("RevertToSelf")
	procGetNamedPipeClientPid = modKernel32.NewProc("GetNamedPipeClientProcessId")
	procGetNamedPipeServerPid = modKernel32.NewProc("GetNamedPipeServerProcessId")
	procWaitNamedPipeW        = modKernel32.NewProc("WaitNamedPipeW")
	procDisconnectNamedPipe   = modKernel32.NewProc("DisconnectNamedPipe")
	procCancelIoEx            = modKernel32.NewProc("CancelIoEx")
)

// DefaultIPCEndpoint returns a per-user Windows Named Pipe path:
// \\.\pipe\protom-desktop-<user> (or with an explicit suffix for helpers).
func DefaultIPCEndpoint(name string) (string, error) {
	u, err := user.Current()
	userPart := "user"
	if err == nil && u != nil {
		raw := u.Username
		if idx := strings.LastIndexAny(raw, `\/`); idx >= 0 {
			raw = raw[idx+1:]
		}
		if s := sanitizeIPCName(raw); s != "" {
			userPart = s
		}
	}
	safe := sanitizeIPCName(name)
	if safe == "" || safe == "control" {
		return `\\.\pipe\protom-desktop-` + userPart, nil
	}
	return fmt.Sprintf(`\\.\pipe\protom-desktop-%s-%s`, safe, userPart), nil
}

// DefaultHelperIPCEndpointForUID returns the default Windows Named Pipe path
// for the privileged helper. UID selection is Unix-specific.
func DefaultHelperIPCEndpointForUID(int) (string, error) {
	return DefaultIPCEndpoint("helper")
}

// HelperIPCEndpointCandidates returns the ordered list of helper IPC endpoints
// to probe on Windows.
func HelperIPCEndpointCandidates(int) []string {
	ep, err := DefaultIPCEndpoint("helper")
	if err != nil || ep == "" {
		return nil
	}
	return []string{ep}
}

type windowsIPCListener struct {
	path       string
	sd         *windows.SECURITY_DESCRIPTOR
	currentSID *windows.SID
	firstDone  bool
	closeEvent windows.Handle
	mu         sync.Mutex
	closed     bool
	curHandle  windows.Handle
	ioWG       sync.WaitGroup
}

func listenIPC(endpoint string) (ipcListener, error) {
	return listenIPCWithOptions(endpoint, IPCServerOptions{})
}

func listenInheritedIPC(string, IPCServerOptions) (ipcListener, error) {
	return nil, ErrUnsupported
}

// InstalledHelperSocketPath is Linux-specific.
func InstalledHelperSocketPath(int) string { return "" }

func listenIPCWithOptions(endpoint string, _ IPCServerOptions) (ipcListener, error) {
	if !strings.HasPrefix(endpoint, `\\.\pipe\`) {
		return nil, fmt.Errorf("platform: Windows IPC endpoint must start with \\\\.\\pipe\\ (got %q)", endpoint)
	}
	sid, err := currentUserSID()
	if err != nil {
		return nil, fmt.Errorf("platform: query current user SID: %w", err)
	}
	// Allow strictly the current user SID (both Medium-integrity GUI and High-integrity
	// UAC-elevated helper), BUILTIN\Administrators, and LocalSystem, with a Medium
	// Mandatory Integrity Label so a Medium-integrity desktop client can connect to a
	// High-integrity UAC-elevated helper while Low/AppContainer sandboxes stay blocked.
	sddl := fmt.Sprintf("D:(A;;GA;;;%s)(A;;GA;;;BA)(A;;GA;;;SY)S:(ML;;NW;;;ME)", sid.String())
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("platform: build pipe SDDL: %w", err)
	}
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("platform: create pipe close event: %w", err)
	}
	l := &windowsIPCListener{
		path:       endpoint,
		sd:         sd,
		currentSID: sid,
		closeEvent: closeEv,
	}
	// Pre-create the first instance with FILE_FLAG_FIRST_PIPE_INSTANCE so two
	// servers cannot collide on the same pipe name.
	h, err := l.createPipeInstance(true)
	if err != nil {
		_ = windows.CloseHandle(closeEv)
		return nil, err
	}
	l.firstDone = true
	l.curHandle = h
	return l, nil
}

func (l *windowsIPCListener) createPipeInstance(first bool) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(l.path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | pipeRejectRemoteClients)
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: l.sd,
	}
	h, err := windows.CreateNamedPipe(
		namePtr,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		pipeBufferSize,
		pipeBufferSize,
		0,
		&sa,
	)
	if err != nil {
		return windows.InvalidHandle, fmt.Errorf("platform: CreateNamedPipe %s: %w", l.path, err)
	}
	return h, nil
}

func (l *windowsIPCListener) Addr() string { return l.path }

func cancelAndWaitOverlapped(h windows.Handle, ol *windows.Overlapped) {
	r1, _, callErr := procCancelIoEx.Call(uintptr(h), uintptr(unsafe.Pointer(ol)))
	if r1 != 0 || !errors.Is(callErr, windows.ERROR_NOT_FOUND) {
		var ignored uint32
		_ = windows.GetOverlappedResult(h, ol, &ignored, true)
	}
}

func (l *windowsIPCListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	cur := l.curHandle
	l.curHandle = windows.InvalidHandle
	l.mu.Unlock()

	_ = windows.SetEvent(l.closeEvent)
	if cur != 0 && cur != windows.InvalidHandle {
		_, _, _ = procCancelIoEx.Call(uintptr(cur), 0)
	}
	l.ioWG.Wait()
	if cur != 0 && cur != windows.InvalidHandle {
		_ = windows.CloseHandle(cur)
	}
	return windows.CloseHandle(l.closeEvent)
}

func (l *windowsIPCListener) AcceptPeer() (ipcAccepted, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return ipcAccepted{}, net.ErrClosed
	}
	l.ioWG.Add(1)
	h := l.curHandle
	l.curHandle = windows.InvalidHandle
	l.mu.Unlock()
	defer l.ioWG.Done()

	var err error
	if h == 0 || h == windows.InvalidHandle {
		h, err = l.createPipeInstance(false)
		if err != nil {
			return ipcAccepted{}, err
		}
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = windows.CloseHandle(h)
		return ipcAccepted{}, net.ErrClosed
	}
	l.curHandle = h
	l.mu.Unlock()

	if err := l.waitConnect(h); err != nil {
		l.mu.Lock()
		owned := false
		if l.curHandle == h {
			l.curHandle = windows.InvalidHandle
			owned = true
		}
		l.mu.Unlock()
		if owned {
			_ = windows.CloseHandle(h)
		}
		return ipcAccepted{}, err
	}

	l.mu.Lock()
	if l.curHandle == h {
		l.curHandle = windows.InvalidHandle
	}
	l.mu.Unlock()

	pid, err := verifyPipeClient(h, l.currentSID)
	if err != nil {
		_, _, _ = procDisconnectNamedPipe.Call(uintptr(h))
		_ = windows.CloseHandle(h)
		return ipcAccepted{}, err
	}

	conn, err := newWinPipeConn(h, l.path, true)
	if err != nil {
		_, _, _ = procDisconnectNamedPipe.Call(uintptr(h))
		_ = windows.CloseHandle(h)
		return ipcAccepted{}, err
	}
	return ipcAccepted{
		conn: conn,
		peer: IPCPeer{PID: int(pid)},
	}, nil
}

func (l *windowsIPCListener) waitConnect(h windows.Handle) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)

	ol := windows.Overlapped{HEvent: ev}
	err = windows.ConnectNamedPipe(h, &ol)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}

	handles := []windows.Handle{ev, l.closeEvent}
	res, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if werr != nil {
		cancelAndWaitOverlapped(h, &ol)
		return werr
	}
	if res == windows.WAIT_OBJECT_0+1 {
		cancelAndWaitOverlapped(h, &ol)
		return net.ErrClosed
	}
	var transferred uint32
	if err := windows.GetOverlappedResult(h, &ol, &transferred, false); err != nil {
		return err
	}
	return nil
}

func currentUserSID() (*windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid.Copy()
}

func verifyPipeServerOwner(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("%w: GetSecurityInfo: %v", ErrIPCUnauthorized, err)
	}
	ownerSID, _, err := sd.Owner()
	if err != nil || ownerSID == nil {
		return fmt.Errorf("%w: query pipe owner SID: %v", ErrIPCUnauthorized, err)
	}
	if me, merr := currentUserSID(); merr == nil && ownerSID.Equals(me) {
		return nil
	}
	if sysSID, serr := windows.CreateWellKnownSid(windows.WinLocalSystemSid); serr == nil && ownerSID.Equals(sysSID) {
		return nil
	}
	if admSID, aerr := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid); aerr == nil && ownerSID.Equals(admSID) {
		return nil
	}
	return fmt.Errorf("%w: pipe server owner SID is not current user, SYSTEM, or Administrators", ErrIPCUnauthorized)
}

func verifyPipeClient(h windows.Handle, expectedSID *windows.SID) (uint32, error) {
	var pid uint32
	r1, _, callErr := procGetNamedPipeClientPid.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, fmt.Errorf("%w: GetNamedPipeClientProcessId: %v", ErrIPCUnauthorized, callErr)
	}

	// Pin goroutine to a single OS thread across ImpersonateNamedPipeClient ->
	// OpenThreadToken -> RevertToSelf so the thread impersonation token cannot
	// migrate across OS threads.
	runtime.LockOSThread()
	reverted := false
	defer func() {
		if reverted {
			runtime.UnlockOSThread()
		}
		// If RevertToSelf failed, intentionally leave the thread locked so the
		// Go runtime discards the tainted OS thread instead of reusing it.
	}()

	r1, _, callErr = procImpersonateNamedPipe.Call(uintptr(h))
	if r1 == 0 {
		reverted = true
		return 0, fmt.Errorf("%w: ImpersonateNamedPipeClient: %v", ErrIPCUnauthorized, callErr)
	}
	defer func() {
		if rr, _, _ := procRevertToSelf.Call(); rr != 0 {
			reverted = true
		}
	}()

	var threadTok windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &threadTok); err != nil {
		return 0, fmt.Errorf("%w: OpenThreadToken: %v", ErrIPCUnauthorized, err)
	}
	defer threadTok.Close()

	tu, err := threadTok.GetTokenUser()
	if err != nil {
		return 0, fmt.Errorf("%w: GetTokenUser: %v", ErrIPCUnauthorized, err)
	}
	if !tu.User.Sid.Equals(expectedSID) {
		return 0, fmt.Errorf("%w: client SID does not match current user SID", ErrIPCUnauthorized)
	}
	return pid, nil
}

func dialIPC(ctx context.Context, endpoint string) (net.Conn, error) {
	namePtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(ipcDefaultTimeout)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION,
			0,
		)
		if err == nil {
			var serverPID uint32
			r1, _, callErr := procGetNamedPipeServerPid.Call(uintptr(h), uintptr(unsafe.Pointer(&serverPID)))
			if r1 == 0 || serverPID == 0 {
				_ = windows.CloseHandle(h)
				return nil, fmt.Errorf("%w: GetNamedPipeServerProcessId: %v", ErrIPCUnauthorized, callErr)
			}
			if verr := verifyPipeServerOwner(h); verr != nil {
				_ = windows.CloseHandle(h)
				return nil, verr
			}
			conn, cerr := newWinPipeConn(h, endpoint, false)
			if cerr != nil {
				_ = windows.CloseHandle(h)
				return nil, cerr
			}
			return conn, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
			return nil, fmt.Errorf("platform: connect pipe %s: %w", endpoint, err)
		}
		waitMs := uint32(min(max(time.Until(deadline).Milliseconds(), 1), 200))
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(waitMs))
	}
}

type winPipeAddr string

func (a winPipeAddr) Network() string { return "pipe" }
func (a winPipeAddr) String() string  { return string(a) }

type winPipeConn struct {
	h          windows.Handle
	path       string
	isServer   bool
	closeEvent windows.Handle

	mu            sync.Mutex
	closed        bool
	readDeadline  time.Time
	writeDeadline time.Time
	ioWG          sync.WaitGroup
}

func newWinPipeConn(h windows.Handle, path string, isServer bool) (*winPipeConn, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	return &winPipeConn{
		h:          h,
		path:       path,
		isServer:   isServer,
		closeEvent: ev,
	}, nil
}

func (c *winPipeConn) Read(p []byte) (int, error) {
	return c.doOverlapped(p, true)
}

func (c *winPipeConn) Write(p []byte) (int, error) {
	return c.doOverlapped(p, false)
}

func (c *winPipeConn) doOverlapped(p []byte, isRead bool) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	c.ioWG.Add(1)
	deadline := c.writeDeadline
	if isRead {
		deadline = c.readDeadline
	}
	c.mu.Unlock()
	defer c.ioWG.Done()

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	ol := windows.Overlapped{HEvent: ev}
	var done uint32
	if isRead {
		err = windows.ReadFile(c.h, p, &done, &ol)
	} else {
		err = windows.WriteFile(c.h, p, &done, &ol)
	}
	if err == nil {
		return int(done), nil
	}
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		if isRead {
			return 0, io.EOF
		}
		return 0, io.ErrClosedPipe
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}

	timeoutMs := uint32(windows.INFINITE)
	if !deadline.IsZero() {
		rem := time.Until(deadline)
		if rem <= 0 {
			cancelAndWaitOverlapped(c.h, &ol)
			return 0, osTimeoutError{}
		}
		timeoutMs = uint32(rem.Milliseconds())
	}

	handles := []windows.Handle{ev, c.closeEvent}
	res, werr := windows.WaitForMultipleObjects(handles, false, timeoutMs)
	if werr != nil {
		cancelAndWaitOverlapped(c.h, &ol)
		return 0, werr
	}
	switch res {
	case windows.WAIT_OBJECT_0:
		if err := windows.GetOverlappedResult(c.h, &ol, &done, false); err != nil {
			if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
				if isRead {
					return int(done), io.EOF
				}
				return int(done), io.ErrClosedPipe
			}
			return int(done), err
		}
		return int(done), nil
	case windows.WAIT_OBJECT_0 + 1:
		cancelAndWaitOverlapped(c.h, &ol)
		return 0, net.ErrClosed
	case uint32(windows.WAIT_TIMEOUT):
		cancelAndWaitOverlapped(c.h, &ol)
		return 0, osTimeoutError{}
	default:
		cancelAndWaitOverlapped(c.h, &ol)
		return 0, errors.New("platform: unexpected pipe wait result")
	}
}

func (c *winPipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	_ = windows.SetEvent(c.closeEvent)
	_, _, _ = procCancelIoEx.Call(uintptr(c.h), 0)
	c.ioWG.Wait()
	if c.isServer {
		_, _, _ = procDisconnectNamedPipe.Call(uintptr(c.h))
	}
	err := windows.CloseHandle(c.h)
	_ = windows.CloseHandle(c.closeEvent)
	return err
}

func (c *winPipeConn) LocalAddr() net.Addr  { return winPipeAddr(c.path) }
func (c *winPipeConn) RemoteAddr() net.Addr { return winPipeAddr(c.path) }

func (c *winPipeConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

type osTimeoutError struct{}

func (osTimeoutError) Error() string   { return "i/o timeout" }
func (osTimeoutError) Timeout() bool   { return true }
func (osTimeoutError) Temporary() bool { return true }
