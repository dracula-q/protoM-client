// Package httpproxy provides a minimal local HTTP/HTTPS (CONNECT) proxy entry
// point that bridges application connections into protoM streams.
package httpproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	netx "github.com/dracula-q/protoM/apis/network"
	mux "github.com/dracula-q/protoM/apis/stream"
)

const (
	defaultMaxHeaderBytes = 64 << 10 // 64 KiB cap on HTTP request/response headers
	bufioDefaultSize      = 4096
)

var errHeaderTooLarge = errors.New("httpproxy: request headers too large")

// ConnTracker receives byte-count updates and close notification for one live connection.
type ConnTracker interface {
	AddBytes(tx, rx int64)
	Close()
}

// RouteDecision specifies how an HTTP proxy target should be handled.
type RouteDecision struct {
	Action string // "proxy" (default), "direct", "block", or "server"
	Server string // target server name when Action == "server"
	Rule   string // matched rule or rule-set label
	Reason string // human-readable reason (e.g. "rule:direct", "rule:server", "profile default")
}

// ConnMeta describes an opened or blocked HTTP proxy connection for live observability.
type ConnMeta struct {
	Network  string // "tcp"
	Host     string
	DestIP   string
	Port     uint16
	Outbound string // actual server name, "direct", or "block"
	Rule     string
	Reason   string
	App      string
}

// Config configures the local HTTP/HTTPS proxy.
type Config struct {
	Listen           string
	Dial             func(a mux.Addr, first []byte) (*mux.Stream, error)
	DialRoute        func(a mux.Addr, first []byte, decision RouteDecision) (st *mux.Stream, outbound string, reason string, err error)
	FirstDataWait    time.Duration
	HandshakeTimeout time.Duration
	MaxHeaderBytes   int // default 64 KiB
	Username         string
	Password         string
	// OnTraffic, if set, receives application payload byte deltas (tx, rx)
	// forwarded through this HTTP proxy server.
	OnTraffic func(tx, rx int64)
	// Route, if set, evaluates ordered routing rules (direct/proxy/server/block).
	// Supersedes ShouldBypass when non-nil.
	Route func(network string, addr mux.Addr) RouteDecision
	// RouteWithApp, if set, evaluates ordered routing rules with the resolved
	// local client process/application identifier. Supersedes Route when non-nil.
	RouteWithApp func(network string, addr mux.Addr, app string) RouteDecision
	// ProcessResolver, if set, resolves a local client socket (network, src, dst)
	// to the owning executable path or process name.
	ProcessResolver func(network string, src, dst netip.AddrPort) (string, bool)
	// ShouldBypass, if set, reports whether traffic to host (domain or IP
	// literal) should bypass the protoM tunnel and dial directly.
	ShouldBypass func(host string) bool
	// DirectDial, if set, dials bypassed TCP connections directly without the
	// protoM tunnel. If nil when ShouldBypass returns true, net.Dialer is used.
	DirectDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// OnConnOpen, if set, registers a live connection and returns a ConnTracker.
	OnConnOpen func(meta ConnMeta) ConnTracker
	// OnConnBlocked, if set, records a connection blocked by a routing rule.
	OnConnBlocked func(meta ConnMeta)
}

// Server is a local HTTP/HTTPS proxy listener.
type Server struct {
	cfg     Config
	ln      net.Listener
	closeCh chan struct{}

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

// New creates a new HTTP proxy server (call Listen before Serve).
func New(cfg Config) *Server {
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = 30 * time.Second
	}
	if cfg.MaxHeaderBytes <= 0 {
		cfg.MaxHeaderBytes = defaultMaxHeaderBytes
	}
	return &Server{
		cfg:     cfg,
		closeCh: make(chan struct{}),
		conns:   make(map[net.Conn]struct{}),
	}
}

// Listen binds the configured address.
func (s *Server) Listen() error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// Addr returns the bound address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Serve accepts local connections until Close.
func (s *Server) Serve() error {
	for {
		conn, err := netx.Accept(s.ln)
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			conn.Close()
			return nil
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		go func() {
			defer func() {
				s.mu.Lock()
				delete(s.conns, conn)
				s.mu.Unlock()
				conn.Close()
			}()
			s.serveConn(conn)
		}()
	}
}

// Close stops accepting and closes live local connections.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.closeCh)
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	if s.ln != nil {
		s.ln.Close()
	}
	for _, c := range conns {
		c.Close()
	}
	return nil
}

func (s *Server) checkAuth(req *http.Request) bool {
	if s.cfg.Username == "" {
		return true
	}
	hdr := strings.TrimSpace(req.Header.Get("Proxy-Authorization"))
	scheme, creds, ok := strings.Cut(hdr, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(creds))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(raw), ":")
	if !ok {
		return false
	}
	uOK := subtle.ConstantTimeCompare([]byte(user), []byte(s.cfg.Username)) == 1
	pOK := subtle.ConstantTimeCompare([]byte(pass), []byte(s.cfg.Password)) == 1
	return uOK && pOK
}

// headerLimitReader caps how many bytes http.ReadRequest may read while parsing
// headers. Once headers are parsed, limited is cleared so subsequent body or
// tunnel reads pass straight through without losing bytes buffered in bufio.Reader.
type headerLimitReader struct {
	r        io.Reader
	remain   int64
	limited  bool
	exceeded bool
}

func (h *headerLimitReader) Read(p []byte) (int, error) {
	if !h.limited {
		return h.r.Read(p)
	}
	if h.remain <= 0 {
		h.exceeded = true
		return 0, errHeaderTooLarge
	}
	if int64(len(p)) > h.remain {
		p = p[:h.remain]
	}
	n, err := h.r.Read(p)
	h.remain -= int64(n)
	return n, err
}

func (s *Server) serveConn(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	hlr := &headerLimitReader{
		r:       conn,
		remain:  int64(s.cfg.MaxHeaderBytes) + bufioDefaultSize,
		limited: true,
	}
	br := bufio.NewReaderSize(hlr, bufioDefaultSize)
	req, err := http.ReadRequest(br)
	if err != nil {
		if hlr.exceeded || errors.Is(err, errHeaderTooLarge) {
			io.WriteString(conn, "HTTP/1.1 431 Request Header Fields Too Large\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			if cw, ok := conn.(interface{ CloseWrite() error }); ok {
				cw.CloseWrite()
			}
			conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			io.CopyN(io.Discard, conn, 64<<10)
		}
		return
	}
	hlr.limited = false
	if !s.checkAuth(req) {
		io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"protoM\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	app := s.resolveConnApp(conn)
	if req.Method == http.MethodConnect {
		s.handleConnect(conn, br, req.Host, app)
		return
	}
	s.handleHTTP(conn, br, req, app)
}

func parseTarget(hostport string, defaultPort uint16) (mux.Addr, error) {
	host, portStr, err := net.SplitHostPort(hostport)
	var port uint16
	if err != nil {
		if defaultPort == 0 {
			return mux.Addr{}, mux.ErrBadAddr
		}
		host = strings.Trim(hostport, "[]")
		port = defaultPort
	} else {
		p, perr := strconv.Atoi(portStr)
		if perr != nil || p < 1 || p > 65535 {
			return mux.Addr{}, mux.ErrBadAddr
		}
		port = uint16(p)
	}
	if host == "" {
		return mux.Addr{}, mux.ErrBadAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return mux.Addr{ATYP: 1, Host: ip4.String(), Port: port}, nil
		}
		return mux.Addr{ATYP: 4, Host: ip.To16().String(), Port: port}, nil
	}
	if len(host) > 255 {
		return mux.Addr{}, mux.ErrBadAddr
	}
	return mux.Addr{ATYP: 3, Host: host, Port: port}, nil
}

const maxFirstData = 16 << 10

func (s *Server) handleConnect(conn net.Conn, br *bufio.Reader, target string, app string) {
	addr, err := parseTarget(target, 0)
	if err != nil {
		io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	dec := s.evalRoute("tcp", addr, app)
	if dec.Action == "block" {
		s.recordBlocked("tcp", addr, app, dec)
		io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	if dec.Action == "direct" {
		direct, err := s.dialDirect(addr)
		if err != nil {
			writeHTTPError(conn, err)
			return
		}
		if !s.trackConn(direct) {
			direct.Close()
			return
		}
		defer s.untrackAndClose(direct)

		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		destIP := addrDestIP(addr)
		if destIP == "" {
			destIP = remoteConnIP(direct)
		}
		reason := dec.Reason
		if reason == "" {
			reason = "bypass"
		}
		tracker := s.openConn(ConnMeta{
			Network:  "tcp",
			Host:     addr.Host,
			DestIP:   destIP,
			Port:     addr.Port,
			Outbound: "direct",
			Rule:     dec.Rule,
			Reason:   reason,
			App:      app,
		})
		if tracker != nil {
			defer tracker.Close()
		}
		conn.SetDeadline(time.Time{})
		netx.Bridge(conn, br, s.wrapTunnelStream(&directStream{conn: direct, dying: s.closeCh}, tracker), nil)
		return
	}
	if s.cfg.FirstDataWait > 0 {
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		buf := make([]byte, maxFirstData)
		conn.SetReadDeadline(time.Now().Add(s.cfg.FirstDataWait))
		n, rerr := br.Read(buf)
		if rerr != nil && n == 0 {
			var ne net.Error
			if !errors.As(rerr, &ne) || !ne.Timeout() {
				return
			}
		}
		conn.SetDeadline(time.Time{})
		st, outbound, reason, err := s.dialRoute(addr, buf[:n], dec)
		if err != nil {
			return
		}
		if err := st.WaitReady(); err != nil {
			st.Reset()
			logConnectError(err)
			return
		}
		tracker := s.openConn(ConnMeta{
			Network:  "tcp",
			Host:     addr.Host,
			DestIP:   addrDestIP(addr),
			Port:     addr.Port,
			Outbound: outbound,
			Rule:     dec.Rule,
			Reason:   reason,
			App:      app,
		})
		if tracker != nil {
			defer tracker.Close()
		}
		if n > 0 {
			if s.cfg.OnTraffic != nil {
				s.cfg.OnTraffic(int64(n), 0)
			}
			if tracker != nil {
				tracker.AddBytes(int64(n), 0)
			}
		}
		netx.Bridge(conn, br, s.wrapStream(st, tracker), nil)
		return
	}
	st, outbound, reason, err := s.dialRoute(addr, nil, dec)
	if err != nil {
		writeHTTPError(conn, err)
		return
	}
	if err := st.WaitReady(); err != nil {
		st.Reset()
		logConnectError(err)
		writeHTTPError(conn, err)
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		st.Reset()
		return
	}
	tracker := s.openConn(ConnMeta{
		Network:  "tcp",
		Host:     addr.Host,
		DestIP:   addrDestIP(addr),
		Port:     addr.Port,
		Outbound: outbound,
		Rule:     dec.Rule,
		Reason:   reason,
		App:      app,
	})
	if tracker != nil {
		defer tracker.Close()
	}
	conn.SetDeadline(time.Time{})
	netx.Bridge(conn, br, s.wrapStream(st, tracker), nil)
}

func (s *Server) wrapStream(st *mux.Stream, tracker ConnTracker) netx.TunnelStream {
	return s.wrapTunnelStream(st, tracker)
}

func (s *Server) wrapTunnelStream(st netx.TunnelStream, tracker ConnTracker) netx.TunnelStream {
	if s.cfg.OnTraffic == nil && tracker == nil {
		return st
	}
	return &netx.CountingStream{
		TunnelStream: st,
		OnTraffic: func(tx, rx int64) {
			if s.cfg.OnTraffic != nil {
				s.cfg.OnTraffic(tx, rx)
			}
			if tracker != nil {
				tracker.AddBytes(tx, rx)
			}
		},
	}
}

func (s *Server) resolveConnApp(conn net.Conn) string {
	if s.cfg.ProcessResolver == nil || conn == nil {
		return ""
	}
	src, okS := netAddrToAddrPort(conn.RemoteAddr())
	dst, okD := netAddrToAddrPort(conn.LocalAddr())
	if !okS || !okD {
		return ""
	}
	app, ok := s.cfg.ProcessResolver("tcp", src, dst)
	if !ok || app == "" {
		return "unknown"
	}
	return app
}

func netAddrToAddrPort(a net.Addr) (netip.AddrPort, bool) {
	if tcpAddr, ok := a.(*net.TCPAddr); ok && tcpAddr != nil {
		ap := tcpAddr.AddrPort()
		return ap, ap.IsValid()
	}
	if a == nil {
		return netip.AddrPort{}, false
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.AddrPort{}, false
	}
	return ap, true
}

func (s *Server) evalRoute(network string, addr mux.Addr, app string) RouteDecision {
	if s.cfg.RouteWithApp != nil {
		dec := s.cfg.RouteWithApp(network, addr, app)
		if dec.Action == "" {
			dec.Action = "proxy"
		}
		return dec
	}
	if s.cfg.Route != nil {
		dec := s.cfg.Route(network, addr)
		if dec.Action == "" {
			dec.Action = "proxy"
		}
		return dec
	}
	if s.shouldBypass(addr.Host) {
		return RouteDecision{Action: "direct", Reason: "bypass"}
	}
	return RouteDecision{Action: "proxy", Reason: "profile default"}
}

func (s *Server) dialRoute(addr mux.Addr, first []byte, dec RouteDecision) (*mux.Stream, string, string, error) {
	if s.cfg.DialRoute != nil {
		st, outbound, reason, err := s.cfg.DialRoute(addr, first, dec)
		if err != nil {
			return nil, "", "", err
		}
		if outbound == "" {
			outbound = "proxy"
		}
		if reason == "" {
			reason = dec.Reason
		}
		return st, outbound, reason, nil
	}
	if dec.Action == "server" {
		return nil, "", "", errors.New("httpproxy: server routing rule requires DialRoute")
	}
	st, err := s.cfg.Dial(addr, first)
	if err != nil {
		return nil, "", "", err
	}
	reason := dec.Reason
	if reason == "" {
		reason = "profile default"
	}
	return st, "proxy", reason, nil
}

func (s *Server) openConn(meta ConnMeta) ConnTracker {
	if s.cfg.OnConnOpen == nil {
		return nil
	}
	return s.cfg.OnConnOpen(meta)
}

func (s *Server) recordBlocked(network string, addr mux.Addr, app string, dec RouteDecision) {
	if s.cfg.OnConnBlocked == nil {
		return
	}
	reason := dec.Reason
	if reason == "" {
		reason = "rule:block"
	}
	s.cfg.OnConnBlocked(ConnMeta{
		Network:  network,
		Host:     addr.Host,
		DestIP:   addrDestIP(addr),
		Port:     addr.Port,
		Outbound: "block",
		Rule:     dec.Rule,
		Reason:   reason,
		App:      app,
	})
}

func addrDestIP(addr mux.Addr) string {
	if addr.ATYP == 1 || addr.ATYP == 4 {
		return addr.Host
	}
	if ip := net.ParseIP(addr.Host); ip != nil {
		return ip.String()
	}
	return ""
}

func remoteConnIP(c net.Conn) string {
	if c == nil || c.RemoteAddr() == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return ""
	}
	return host
}

func (s *Server) shouldBypass(host string) bool {
	return s.cfg.ShouldBypass != nil && host != "" && s.cfg.ShouldBypass(host)
}

func (s *Server) dialDirect(addr mux.Addr) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.HandshakeTimeout)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-s.closeCh:
			cancel()
		case <-done:
		}
	}()
	target := net.JoinHostPort(addr.Host, strconv.Itoa(int(addr.Port)))
	if s.cfg.DirectDial != nil {
		return s.cfg.DirectDial(ctx, "tcp", target)
	}
	d := net.Dialer{Timeout: s.cfg.HandshakeTimeout}
	return d.DialContext(ctx, "tcp", target)
}

func (s *Server) trackConn(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrackAndClose(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	_ = c.Close()
}

type directStream struct {
	conn      net.Conn
	dying     <-chan struct{}
	halfClose bool
}

func (d *directStream) Read(p []byte) (int, error)  { return d.conn.Read(p) }
func (d *directStream) Write(p []byte) (int, error) { return d.conn.Write(p) }
func (d *directStream) Close() error {
	if cw, ok := d.conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	if d.halfClose {
		return nil
	}
	return d.conn.Close()
}
func (d *directStream) Reset()                     { _ = d.conn.Close() }
func (d *directStream) ConnDying() <-chan struct{} { return d.dying }

var baseSkipRequestHeaders = map[string]bool{
	"Host":                true,
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Proxy-Connection":    true,
	"Te":                  true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Content-Length":      true,
}

func requestSkipHeaders(h http.Header) (skip map[string]bool, hasUpgradeToken bool) {
	conns := h["Connection"]
	if len(conns) == 0 {
		return baseSkipRequestHeaders, false
	}
	skip = make(map[string]bool, len(baseSkipRequestHeaders)+len(conns)*2)
	for k, v := range baseSkipRequestHeaders {
		skip[k] = v
	}
	for _, v := range conns {
		for _, tok := range strings.Split(v, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			if strings.EqualFold(tok, "upgrade") {
				hasUpgradeToken = true
			}
			skip[http.CanonicalHeaderKey(tok)] = true
		}
	}
	return skip, hasUpgradeToken
}

func (s *Server) handleHTTP(conn net.Conn, br *bufio.Reader, req *http.Request, app string) {
	host := req.URL.Host
	if host == "" {
		host = req.Host
	}
	addr, err := parseTarget(host, 80)
	if err != nil {
		io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	dec := s.evalRoute("tcp", addr, app)
	if dec.Action == "block" {
		s.recordBlocked("tcp", addr, app, dec)
		io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	var (
		wst     netx.TunnelStream
		tracker ConnTracker
	)
	if dec.Action == "direct" {
		direct, derr := s.dialDirect(addr)
		if derr != nil {
			writeHTTPError(conn, derr)
			return
		}
		if !s.trackConn(direct) {
			direct.Close()
			return
		}
		defer s.untrackAndClose(direct)
		destIP := addrDestIP(addr)
		if destIP == "" {
			destIP = remoteConnIP(direct)
		}
		reason := dec.Reason
		if reason == "" {
			reason = "bypass"
		}
		tracker = s.openConn(ConnMeta{
			Network:  "tcp",
			Host:     addr.Host,
			DestIP:   destIP,
			Port:     addr.Port,
			Outbound: "direct",
			Rule:     dec.Rule,
			Reason:   reason,
			App:      app,
		})
		if tracker != nil {
			defer tracker.Close()
		}
		wst = s.wrapTunnelStream(&directStream{conn: direct, dying: s.closeCh, halfClose: true}, tracker)
	} else {
		st, outbound, reason, err := s.dialRoute(addr, nil, dec)
		if err != nil {
			writeHTTPError(conn, err)
			return
		}
		if err := st.WaitReady(); err != nil {
			st.Reset()
			logConnectError(err)
			writeHTTPError(conn, err)
			return
		}
		tracker = s.openConn(ConnMeta{
			Network:  "tcp",
			Host:     addr.Host,
			DestIP:   addrDestIP(addr),
			Port:     addr.Port,
			Outbound: outbound,
			Rule:     dec.Rule,
			Reason:   reason,
			App:      app,
		})
		if tracker != nil {
			defer tracker.Close()
		}
		wst = s.wrapStream(st, tracker)
	}
	conn.SetDeadline(time.Time{})

	// Build origin-form request headers and flush them immediately before
	// reading req.Body, so Expect: 100-continue, Upgrade, and early 413/417
	// rejections never deadlock.
	reqURI := req.URL.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	hostHdr := req.Host
	if hostHdr == "" {
		hostHdr = host
	}
	chunked := len(req.TransferEncoding) > 0 && strings.EqualFold(req.TransferEncoding[0], "chunked")
	skip, hasUpgradeTok := requestSkipHeaders(req.Header)
	upgradeProto := strings.TrimSpace(req.Header.Get("Upgrade"))
	isUpgrade := hasUpgradeTok && upgradeProto != ""

	var hdrBuf bytes.Buffer
	fmt.Fprintf(&hdrBuf, "%s %s HTTP/1.1\r\n", req.Method, reqURI)
	fmt.Fprintf(&hdrBuf, "Host: %s\r\n", hostHdr)
	if isUpgrade {
		hdrBuf.WriteString("Connection: Upgrade\r\n")
		fmt.Fprintf(&hdrBuf, "Upgrade: %s\r\n", upgradeProto)
	} else {
		hdrBuf.WriteString("Connection: close\r\n")
	}
	if chunked {
		hdrBuf.WriteString("Transfer-Encoding: chunked\r\n")
	} else if req.ContentLength > 0 || (req.ContentLength == 0 && (req.Method == http.MethodPost || req.Method == http.MethodPut || req.Method == http.MethodPatch)) {
		fmt.Fprintf(&hdrBuf, "Content-Length: %d\r\n", req.ContentLength)
	}
	req.Header.WriteSubset(&hdrBuf, skip)
	hdrBuf.WriteString("\r\n")

	if _, err := wst.Write(hdrBuf.Bytes()); err != nil {
		wst.Reset()
		return
	}
	if isUpgrade {
		s.handleUpgrade(conn, br, wst, req)
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// Response pump: forwards interim 100 Continue, early 413/417 errors, and
	// final responses concurrently while the request body is being streamed.
	go func() {
		defer wg.Done()
		if _, err := io.Copy(conn, wst); err != nil {
			conn.Close()
			return
		}
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
		// If the origin rejected early (e.g. 413/417 without reading the body),
		// bound how long the request pump waits for the client to stop sending.
		conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	}()

	// Request body pump.
	go func() {
		defer wg.Done()
		var werr error
		switch {
		case chunked:
			cw := httputil.NewChunkedWriter(wst)
			if _, werr = io.Copy(cw, req.Body); werr == nil {
				werr = cw.Close()
			}
			if werr == nil {
				var tr bytes.Buffer
				if len(req.Trailer) > 0 {
					req.Trailer.Write(&tr)
				}
				tr.WriteString("\r\n")
				_, werr = wst.Write(tr.Bytes())
			}
		case req.ContentLength > 0:
			_, werr = io.CopyN(wst, req.Body, req.ContentLength)
		}
		req.Body.Close()
		if werr != nil {
			// If the origin already finished its response and we timed out
			// waiting for client body bytes, keep the response clean.
			var ne net.Error
			if errors.As(werr, &ne) && ne.Timeout() {
				wst.Close()
				return
			}
			wst.Reset()
			return
		}
		wst.Close()
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-wst.ConnDying():
		conn.Close()
		<-done
	}
}

func (s *Server) handleUpgrade(conn net.Conn, br *bufio.Reader, st netx.TunnelStream, req *http.Request) {
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-st.ConnDying():
			conn.Close()
		case <-s.closeCh:
			st.Reset()
			conn.Close()
		}
	}()
	defer close(done)

	chunked := len(req.TransferEncoding) > 0 && strings.EqualFold(req.TransferEncoding[len(req.TransferEncoding)-1], "chunked")
	switch {
	case chunked:
		cw := httputil.NewChunkedWriter(st)
		_, err := io.Copy(cw, req.Body)
		if cerr := cw.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			var tr bytes.Buffer
			for k, vals := range req.Trailer {
				for _, v := range vals {
					tr.WriteString(k)
					tr.WriteString(": ")
					tr.WriteString(v)
					tr.WriteString("\r\n")
				}
			}
			tr.WriteString("\r\n")
			_, err = st.Write(tr.Bytes())
		}
		req.Body.Close()
		if err != nil {
			st.Reset()
			return
		}
	case req.ContentLength > 0:
		if _, err := io.CopyN(st, req.Body, req.ContentLength); err != nil {
			req.Body.Close()
			st.Reset()
			return
		}
		req.Body.Close()
	}
	sr := bufio.NewReader(st)
	for {
		status, head, err := readHTTPResponseHead(sr, s.cfg.MaxHeaderBytes)
		if err != nil {
			st.Reset()
			return
		}
		if _, err := conn.Write(head); err != nil {
			st.Reset()
			return
		}
		if status == http.StatusContinue {
			continue
		}
		if status == http.StatusSwitchingProtocols {
			netx.Bridge(conn, br, st, sr)
			return
		}
		// Origin refused upgrade: forward any remaining response body and close.
		if _, err := io.Copy(conn, sr); err != nil {
			st.Reset()
			return
		}
		if cw, ok := conn.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		}
		st.Close()
		return
	}
}

func readHTTPResponseHead(r *bufio.Reader, maxBytes int) (status int, raw []byte, err error) {
	var buf bytes.Buffer
	first := true
	for {
		var line []byte
		for {
			frag, rerr := r.ReadSlice('\n')
			if buf.Len()+len(frag) > maxBytes {
				return 0, nil, errHeaderTooLarge
			}
			buf.Write(frag)
			line = append(line, frag...)
			if rerr == bufio.ErrBufferFull {
				continue
			}
			if rerr != nil {
				return 0, nil, rerr
			}
			break
		}
		if first {
			first = false
			fields := strings.Fields(string(line))
			if len(fields) < 2 {
				return 0, nil, errors.New("httpproxy: malformed status line")
			}
			code, perr := strconv.Atoi(fields[1])
			if perr != nil || code < 100 || code > 999 {
				return 0, nil, errors.New("httpproxy: invalid status code")
			}
			status = code
		}
		if bytes.Equal(line, []byte("\r\n")) || bytes.Equal(line, []byte("\n")) {
			return status, buf.Bytes(), nil
		}
	}
}

func writeHTTPError(conn net.Conn, err error) {
	status := "502 Bad Gateway"
	var ne net.Error
	switch {
	case errors.Is(err, mux.ErrBadAddr):
		status = "400 Bad Request"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		status = "504 Gateway Timeout"
	}
	fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", status)
}

func logConnectError(err error) {
	switch {
	case errors.Is(err, mux.ErrRefused):
		log.Print("HTTP proxy: connection refused")
	case errors.Is(err, mux.ErrUnreachable):
		log.Print("HTTP proxy: host unreachable")
	default:
		log.Printf("HTTP proxy: %v", fmt.Errorf("connection failed"))
	}
}
