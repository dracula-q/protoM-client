package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// Fixed control IPC operations. Arbitrary shell execution or secret/profile-key
// operations are intentionally prohibited.
const (
	IPCOpPing            = "ping"
	IPCOpStatus          = "status"
	IPCOpStop            = "stop"
	IPCOpTunUp           = "tun.up"
	IPCOpTunDown         = "tun.down"
	IPCOpTunStatus       = "tun.status"
	IPCOpTunUpdateBypass = "tun.update_bypass"
	IPCOpTunKillSwitch   = "tun.kill_switch"
)

const (
	ipcMaxMessageBytes = 64 << 10 // 64 KiB cap per JSON-RPC line
	ipcDefaultTimeout  = 10 * time.Second
	ipcMaxPassFDs      = 8
)

// IPC sentinel errors.
var (
	ErrIPCUnknownOp     = errors.New("platform: unknown or forbidden IPC operation")
	ErrIPCUnauthorized  = errors.New("platform: IPC peer failed credential verification")
	ErrIPCMessageTooBig = errors.New("platform: IPC message exceeds maximum size")
)

// ValidateIPCOp enforces the strict fixed allowlist of control operations.
func ValidateIPCOp(op string) error {
	switch op {
	case IPCOpPing, IPCOpStatus, IPCOpStop,
		IPCOpTunUp, IPCOpTunDown, IPCOpTunStatus,
		IPCOpTunUpdateBypass, IPCOpTunKillSwitch:
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrIPCUnknownOp, op)
	}
}

// IPCRequest is one line-delimited JSON RPC request over local IPC.
type IPCRequest struct {
	ID     string          `json:"id,omitempty"`
	Op     string          `json:"op"`
	Params json.RawMessage `json:"params,omitempty"`
}

// IPCResponse is one line-delimited JSON RPC response over local IPC.
type IPCResponse struct {
	ID     string          `json:"id,omitempty"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// IPCPeer identifies the verified local caller of an IPC request.
type IPCPeer struct {
	PID int
	UID int
}

// IPCHandler processes one validated control IPC request and returns a JSON-
// serializable result (or error). A handler for IPCOpTunUp may wrap its JSON
// result in IPCResultWithFD to attach an OS file descriptor sent out-of-band
// over Unix SCM_RIGHTS.
type IPCHandler func(ctx context.Context, peer IPCPeer, req IPCRequest) (any, error)

// IPCResultWithFD wraps a JSON-serializable IPC handler result alongside one or
// more OS file descriptors to transmit out-of-band to the IPC caller (via Unix
// SCM_RIGHTS). FD passing is permitted only on IPCOpTunUp responses.
//
// Backward-compatible usage:
//   - Set FD (with FDs empty) to pass a single descriptor (e.g. tunFD).
//   - Set FDs (non-empty) to pass multiple descriptors in order (e.g. []int{tunFD, leaseFD});
//     when FDs is non-empty, FD is ignored so a zero-valued FD field never attaches stdin.
//
// When CloseAfterSend is true, IPCServer closes all attached descriptors after
// sending (or on error).
type IPCResultWithFD struct {
	Result         any
	FD             int
	FDs            []int
	CloseAfterSend bool
}

func (r IPCResultWithFD) attachedFDs() []int {
	if len(r.FDs) > 0 {
		out := make([]int, 0, len(r.FDs))
		for _, fd := range r.FDs {
			if fd >= 0 {
				out = append(out, fd)
			}
		}
		return out
	}
	if r.FD >= 0 {
		return []int{r.FD}
	}
	return nil
}

// IPCServerOptions configures optional access control parameters for IPCServer.
type IPCServerOptions struct {
	// AllowedUID, when non-nil on Unix, additionally permits connections from
	// this specific user ID (useful when a root-owned privileged helper serves
	// one specific unprivileged desktop user). When nil, only os.Geteuid() is
	// permitted.
	AllowedUID *int
}

// IPCServer serves line-delimited JSON RPC requests over a local-only IPC
// endpoint (Unix domain socket on Linux, Named Pipe on Windows). It never opens
// a TCP or UDP network port.
type IPCServer struct {
	endpoint string
	ln       ipcListener
	handler  IPCHandler

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	serveWG sync.WaitGroup

	closeOnce sync.Once
}

type ipcAccepted struct {
	conn net.Conn
	peer IPCPeer
}

type ipcListener interface {
	AcceptPeer() (ipcAccepted, error)
	Addr() string
	Close() error
}

// NewIPCServer binds a local-only control IPC listener at endpoint. If endpoint
// is empty, DefaultIPCEndpoint("control") is used.
func NewIPCServer(endpoint string, handler IPCHandler) (*IPCServer, error) {
	return NewIPCServerWithOptions(endpoint, handler, IPCServerOptions{})
}

// NewIPCServerWithOptions binds a local-only control IPC listener with explicit
// peer access options.
func NewIPCServerWithOptions(endpoint string, handler IPCHandler, opts IPCServerOptions) (*IPCServer, error) {
	if handler == nil {
		return nil, errors.New("platform: IPC handler is required")
	}
	if strings.TrimSpace(endpoint) == "" {
		var err error
		endpoint, err = DefaultIPCEndpoint("control")
		if err != nil {
			return nil, err
		}
	}
	ln, err := listenIPCWithOptions(endpoint, opts)
	if err != nil {
		return nil, err
	}
	return newIPCServerFromListener(ln, handler), nil
}

// NewIPCServerFromInherited adopts a listening Unix socket passed by systemd
// socket activation (LISTEN_FDS) without binding or unlinking the socket path.
func NewIPCServerFromInherited(endpoint string, handler IPCHandler, opts IPCServerOptions) (*IPCServer, error) {
	if handler == nil {
		return nil, errors.New("platform: IPC handler is required")
	}
	if strings.TrimSpace(endpoint) == "" {
		return nil, errors.New("platform: inherited IPC endpoint is required")
	}
	ln, err := listenInheritedIPC(endpoint, opts)
	if err != nil {
		return nil, err
	}
	return newIPCServerFromListener(ln, handler), nil
}

func newIPCServerFromListener(ln ipcListener, handler IPCHandler) *IPCServer {
	ctx, cancel := context.WithCancel(context.Background())
	return &IPCServer{
		endpoint: ln.Addr(),
		ln:       ln,
		handler:  handler,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Endpoint returns the bound local IPC path or named pipe path.
func (s *IPCServer) Endpoint() string { return s.endpoint }

// Serve accepts authenticated local peer connections until Close is called.
func (s *IPCServer) Serve() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.serveWG.Add(1)
	s.mu.Unlock()
	defer s.serveWG.Done()

	for {
		accepted, err := s.ln.AcceptPeer()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return nil
			default:
			}
			if errors.Is(err, ErrIPCUnauthorized) {
				continue
			}
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = accepted.conn.Close()
			return nil
		}
		s.wg.Add(1)
		s.mu.Unlock()
		go func(a ipcAccepted) {
			defer s.wg.Done()
			defer a.conn.Close()
			s.serveConn(a)
		}(accepted)
	}
}

// Close stops accepting new IPC clients and waits for active handlers to finish.
func (s *IPCServer) Close() error {
	var err error
	s.closeOnce.Do(func() {
		// Serialize with Serve's accept loop: after closed is set no new
		// connection goroutine may be added to wg, and serveWG must drain
		// before wg.Wait so WaitGroup Add/Wait never race.
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		s.cancel()
		err = s.ln.Close()
		s.serveWG.Wait()
		s.wg.Wait()
	})
	return err
}

func (s *IPCServer) serveConn(a ipcAccepted) {
	stop := context.AfterFunc(s.ctx, func() { _ = a.conn.Close() })
	defer stop()

	reader := bufio.NewReaderSize(io.LimitReader(a.conn, ipcMaxMessageBytes+1), 4096)
	_ = a.conn.SetDeadline(time.Now().Add(ipcDefaultTimeout))

	line, err := readLineBounded(reader, ipcMaxMessageBytes)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			_ = writeJSONLine(a.conn, IPCResponse{OK: false, Error: err.Error()})
		}
		return
	}

	var req IPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		_ = writeJSONLine(a.conn, IPCResponse{OK: false, Error: "invalid JSON request"})
		return
	}

	resp := IPCResponse{ID: req.ID}
	if err := ValidateIPCOp(req.Op); err != nil {
		resp.Error = err.Error()
		_ = writeJSONLine(a.conn, resp)
		return
	}

	res, err := s.handler(s.ctx, a.peer, req)
	if err != nil {
		resp.Error = err.Error()
		_ = writeJSONLine(a.conn, resp)
		return
	}

	var attachFDs []int
	closeAfterSend := false
	switch v := res.(type) {
	case IPCResultWithFD:
		res = v.Result
		attachFDs = v.attachedFDs()
		closeAfterSend = v.CloseAfterSend
	case *IPCResultWithFD:
		if v != nil {
			res = v.Result
			attachFDs = v.attachedFDs()
			closeAfterSend = v.CloseAfterSend
		}
	}
	if len(attachFDs) > 0 && closeAfterSend {
		defer closeIPCFDs(attachFDs)
	}
	if len(attachFDs) > 0 && req.Op != IPCOpTunUp {
		resp.Error = "platform: FD passing is only permitted for tun.up"
		_ = writeJSONLine(a.conn, resp)
		return
	}
	if len(attachFDs) > ipcMaxPassFDs {
		resp.Error = "platform: too many FDs attached to IPC response"
		_ = writeJSONLine(a.conn, resp)
		return
	}

	if res != nil {
		raw, merr := json.Marshal(res)
		if merr != nil {
			resp.Error = "marshal response failed"
			_ = writeJSONLine(a.conn, resp)
			return
		}
		resp.Result = raw
	}
	resp.OK = true
	if len(attachFDs) > 0 {
		if werr := writeJSONLineWithFDs(a.conn, resp, attachFDs); errors.Is(werr, ErrUnsupported) {
			resp.OK = false
			resp.Result = nil
			resp.Error = werr.Error()
			_ = writeJSONLine(a.conn, resp)
		}
		return
	}
	_ = writeJSONLine(a.conn, resp)
}

// CallIPC connects to the local IPC server at endpoint, sends req, and reads
// its single-line JSON response.
func CallIPC(ctx context.Context, endpoint string, req IPCRequest) (IPCResponse, error) {
	resp, fds, err := CallIPCWithFDs(ctx, endpoint, req)
	closeIPCFDs(fds)
	return resp, err
}

// CallIPCWithFD connects to the local IPC server at endpoint, sends req, and
// reads its JSON response along with a single optional OS file descriptor passed
// out-of-band (via Unix SCM_RIGHTS). If no file descriptor was attached (or on
// non-Unix platforms), fd is -1. Caller takes single ownership of fd when
// err == nil && fd >= 0. Use CallIPCWithFDs when multiple descriptors (e.g.
// TUN fd + client-lifetime lease fd) may be returned.
func CallIPCWithFD(ctx context.Context, endpoint string, req IPCRequest) (IPCResponse, int, error) {
	resp, fds, err := CallIPCWithFDs(ctx, endpoint, req)
	if err != nil {
		return IPCResponse{}, -1, err
	}
	switch len(fds) {
	case 0:
		return resp, -1, nil
	case 1:
		return resp, fds[0], nil
	default:
		closeIPCFDs(fds)
		return IPCResponse{}, -1, errors.New("platform: unexpected multiple FDs in IPC response")
	}
}

// CallIPCWithFDs connects to the local IPC server at endpoint, sends req, and
// reads its JSON response along with zero or more OS file descriptors passed
// out-of-band (via Unix SCM_RIGHTS). Caller takes single ownership of every
// returned descriptor when err == nil && len(fds) > 0.
func CallIPCWithFDs(ctx context.Context, endpoint string, req IPCRequest) (IPCResponse, []int, error) {
	if err := ValidateIPCOp(req.Op); err != nil {
		return IPCResponse{}, nil, err
	}
	if strings.TrimSpace(endpoint) == "" {
		var err error
		endpoint, err = DefaultIPCEndpoint("control")
		if err != nil {
			return IPCResponse{}, nil, err
		}
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ipcDefaultTimeout)
		defer cancel()
	}

	conn, err := dialIPC(ctx, endpoint)
	if err != nil {
		return IPCResponse{}, nil, err
	}
	defer conn.Close()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if err := writeJSONLine(conn, req); err != nil {
		return IPCResponse{}, nil, err
	}
	line, fds, err := readLineBoundedWithFDs(conn, ipcMaxMessageBytes)
	if err != nil {
		closeIPCFDs(fds)
		return IPCResponse{}, nil, err
	}
	var resp IPCResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		closeIPCFDs(fds)
		return IPCResponse{}, nil, fmt.Errorf("platform: decode IPC response: %w", err)
	}
	if !resp.OK && len(fds) > 0 {
		closeIPCFDs(fds)
		fds = nil
	}
	return resp, fds, nil
}

func closeIPCFDs(fds []int) {
	seen := make(map[int]struct{}, len(fds))
	for _, fd := range fds {
		if fd < 0 {
			continue
		}
		if _, dup := seen[fd]; dup {
			continue
		}
		seen[fd] = struct{}{}
		closeIPCFD(fd)
	}
}

func readLineBounded(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(buf)+len(frag) > limit {
			return nil, ErrIPCMessageTooBig
		}
		buf = append(buf, frag...)
		if !isPrefix {
			return buf, nil
		}
	}
}

func writeJSONLine(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

func sanitizeIPCName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "control"
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
