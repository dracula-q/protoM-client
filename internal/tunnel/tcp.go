package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/core"
)

type activeTCP struct {
	mu      sync.Mutex
	aborted bool
	ep      tcpip.Endpoint
	conn    *gonet.TCPConn
	stream  *mux.Stream
	direct  net.Conn
	isDNS   bool
	once    sync.Once
}

func (a *activeTCP) setDirect(c net.Conn) bool {
	a.mu.Lock()
	if a.aborted {
		a.mu.Unlock()
		_ = c.Close()
		return false
	}
	a.direct = c
	a.mu.Unlock()
	return true
}

func (a *activeTCP) setStream(s *mux.Stream) bool {
	a.mu.Lock()
	if a.aborted {
		a.mu.Unlock()
		s.Reset()
		return false
	}
	a.stream = s
	a.mu.Unlock()
	return true
}

func (a *activeTCP) abort() {
	a.once.Do(func() {
		a.mu.Lock()
		a.aborted = true
		s := a.stream
		d := a.direct
		ep := a.ep
		conn := a.conn
		a.mu.Unlock()

		if s != nil {
			s.Reset()
		}
		if d != nil {
			_ = d.Close()
		}
		if ep != nil {
			ep.Abort()
		}
		if conn != nil {
			_ = conn.Close()
		}
	})
}

func (st *Stack) registerTCP(a *activeTCP) bool {
	st.tcpMu.Lock()
	defer st.tcpMu.Unlock()
	if st.ctx.Err() != nil {
		return false
	}
	st.activeTCPs[a] = struct{}{}
	st.activeTCP.Add(1)
	return true
}

func (st *Stack) unregisterTCP(a *activeTCP) {
	st.tcpMu.Lock()
	if _, ok := st.activeTCPs[a]; ok {
		delete(st.activeTCPs, a)
		st.activeTCP.Add(-1)
	}
	st.tcpMu.Unlock()
}

func (st *Stack) abortAllTCP() {
	st.tcpMu.Lock()
	list := make([]*activeTCP, 0, len(st.activeTCPs))
	for a := range st.activeTCPs {
		list = append(list, a)
	}
	st.activeTCPs = make(map[*activeTCP]struct{})
	st.activeTCP.Store(0)
	st.tcpMu.Unlock()

	for _, a := range list {
		a.abort()
	}
}

func (st *Stack) handleTCP(r *tcp.ForwarderRequest) {
	if !st.enterHandler() {
		r.Complete(true)
		return
	}
	defer st.wg.Done()

	id := r.ID()
	srcAddrPort := id.Remote
	dstAddrPort := id.Local

	// Enforce explicit IPv6 policy: never leak IPv6 outside TUN.
	if dstAddrPort.Addr().Is6() && st.cfg.IPv6Policy == IPv6Block {
		st.blockedIPv6.Add(1)
		r.Complete(true)
		return
	}

	var (
		dst   mux.Addr
		isDNS bool
	)
	if !st.isDNSBypassed(dstAddrPort.Addr()) {
		if up, ok := st.dns.match(dstAddrPort); ok {
			dst = up
			isDNS = true
			st.dnsQueriesTCP.Add(1)
		}
	}

	var app string
	if !isDNS {
		app = st.resolveProcess("tcp", srcAddrPort, dstAddrPort)
	}

	// Domain-sniffing path: when domain routing rules (or explicit SniffDomain)
	// are active on non-DNS TCP flows, accept the local endpoint, sniff TLS
	// ClientHello SNI or HTTP Host from initial bytes, then route and forward
	// initial bytes cleanly.
	if !isDNS && st.shouldSniffTCP(dstAddrPort) {
		st.handleTCPSniff(r, dstAddrPort, app)
		return
	}

	var dec core.RouteDecision
	if !isDNS {
		dec = st.resolveRoute("tcp", "", dstAddrPort.Addr(), dstAddrPort.Port(), app)
		if dec.Action == core.RouteActionBlock {
			st.blockedRules.Add(1)
			st.recordBlockedConn("tcp", st.displayDestination("", dstAddrPort.Addr()), dstAddrPort, app, dec)
			if dec.Conflict {
				st.reportRouteError(fmt.Errorf("tunnel: blocked ambiguous shared-IP TCP destination %s (%s: %s)", dstAddrPort.Addr().Unmap(), dec.Reason, dec.Rule))
			}
			r.Complete(true)
			return
		}
	}

	if !isDNS && dec.Action == core.RouteActionDirect {
		directConn, err := st.dialDirectTCP(st.ctx, dstAddrPort.String())
		if err != nil {
			r.Complete(true)
			return
		}
		var wq waiter.Queue
		ep, tcperr := r.CreateEndpoint(&wq)
		if tcperr != nil {
			_ = directConn.Close()
			r.Complete(true)
			return
		}
		r.Complete(false)

		conn := gonet.NewTCPConn(&wq, ep)
		active := &activeTCP{ep: ep, conn: conn, direct: directConn, isDNS: dstAddrPort.Port() == 53}
		if !st.registerTCP(active) {
			active.abort()
			return
		}
		st.directTCP.Add(1)
		connHandle := st.openTCPConnHandle("", dstAddrPort, "direct", dec.Rule, dec.Reason, app)
		defer func() {
			connHandle.Close()
			st.unregisterTCP(active)
			_ = directConn.Close()
			_ = conn.Close()
		}()
		st.bridgeDirectTCP(active, connHandle)
		return
	}

	if !isDNS {
		var err error
		dst, err = addrPortToMux(dstAddrPort)
		if err != nil {
			r.Complete(true)
			return
		}
	}

	targetServer, _ := dec.Action.TargetServer()
	routingHost := ""
	if !isDNS {
		routingHost = st.lookupRoutingDomain(dstAddrPort.Addr())
	}
	// Open the protoM stream once via the Dialer (no retries above Balancer!).
	// On dial failure or WaitReady failure, reject/RST immediately.
	stream, outbound, selReason, err := st.openStreamContext(st.ctx, dst, nil, targetServer, routingHost)
	if err != nil {
		r.Complete(true)
		return
	}
	if err := waitStreamReady(st.ctx, stream); err != nil {
		stream.Reset()
		r.Complete(true)
		return
	}

	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		stream.Reset()
		r.Complete(true)
		return
	}
	r.Complete(false)

	conn := gonet.NewTCPConn(&wq, ep)
	active := &activeTCP{ep: ep, conn: conn, stream: stream, isDNS: isDNS}
	if !st.registerTCP(active) {
		active.abort()
		return
	}
	reason := mergeRouteReason(dec.Reason, selReason)
	connHandle := st.openTCPConnHandle("", dstAddrPort, outbound, dec.Rule, reason, app)
	defer func() {
		connHandle.Close()
		st.unregisterTCP(active)
		_ = conn.Close()
	}()

	st.bridgeTCP(active, connHandle)
}

func (st *Stack) handleTCPSniff(r *tcp.ForwarderRequest, dstAddrPort netip.AddrPort, app string) {
	var wq waiter.Queue
	ep, tcperr := r.CreateEndpoint(&wq)
	if tcperr != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)

	conn := gonet.NewTCPConn(&wq, ep)
	active := &activeTCP{ep: ep, conn: conn}
	if !st.registerTCP(active) {
		active.abort()
		return
	}
	defer func() {
		st.unregisterTCP(active)
		_ = conn.Close()
	}()

	sniffedHost, first, rerr := sniffTCPInitial(conn, st.cfg.SniffTimeout)
	if rerr != nil && len(first) == 0 {
		active.abort()
		return
	}
	if sniffedHost != "" {
		st.sniffedDomains.Add(1)
	}

	dec := st.resolveRoute("tcp", sniffedHost, dstAddrPort.Addr(), dstAddrPort.Port(), app)
	if dec.Action == core.RouteActionBlock {
		st.blockedRules.Add(1)
		st.recordBlockedConn("tcp", st.displayDestination(sniffedHost, dstAddrPort.Addr()), dstAddrPort, app, dec)
		if dec.Conflict {
			st.reportRouteError(fmt.Errorf("tunnel: blocked ambiguous shared-IP TCP destination %s (%s: %s)", dstAddrPort.Addr().Unmap(), dec.Reason, dec.Rule))
		}
		active.abort()
		return
	}

	if dec.Action == core.RouteActionDirect {
		directConn, err := st.dialDirectTCP(st.ctx, dstAddrPort.String())
		if err != nil {
			active.abort()
			return
		}
		if !active.setDirect(directConn) {
			return
		}
		defer func() { _ = directConn.Close() }()
		st.directTCP.Add(1)

		connHandle := st.openTCPConnHandle(sniffedHost, dstAddrPort, "direct", dec.Rule, dec.Reason, app)
		defer connHandle.Close()

		if len(first) > 0 {
			if _, werr := directConn.Write(first); werr != nil {
				active.abort()
				return
			}
			connHandle.AddBytes(int64(len(first)), 0)
		}
		st.bridgeDirectTCP(active, connHandle)
		return
	}

	dst, err := addrPortToMux(dstAddrPort)
	if err != nil {
		active.abort()
		return
	}
	targetServer, _ := dec.Action.TargetServer()
	routingHost := sniffedHost
	if routingHost == "" {
		routingHost = st.lookupRoutingDomain(dstAddrPort.Addr())
	}
	stream, outbound, selReason, err := st.openStreamContext(st.ctx, dst, first, targetServer, routingHost)
	if err != nil {
		active.abort()
		return
	}
	if err := waitStreamReady(st.ctx, stream); err != nil {
		stream.Reset()
		active.abort()
		return
	}
	if !active.setStream(stream) {
		return
	}

	reason := mergeRouteReason(dec.Reason, selReason)
	connHandle := st.openTCPConnHandle(sniffedHost, dstAddrPort, outbound, dec.Rule, reason, app)
	defer connHandle.Close()
	if len(first) > 0 {
		connHandle.AddBytes(int64(len(first)), 0)
	}

	st.bridgeTCP(active, connHandle)
}

func (st *Stack) openTCPConnHandle(sniffedHost string, dst netip.AddrPort, outbound, rule, reason, app string) *core.ConnectionHandle {
	if st == nil || st.conns == nil {
		return nil
	}
	return st.conns.Open(core.ConnectionRecord{
		Network:     "tcp",
		Destination: st.displayDestination(sniffedHost, dst.Addr()),
		DestIP:      dst.Addr().Unmap().String(),
		DestPort:    dst.Port(),
		Outbound:    outbound,
		Rule:        rule,
		Reason:      reason,
		App:         app,
	})
}

func mergeRouteReason(ruleReason, selReason string) string {
	if selReason == "pin" {
		return "pin"
	}
	if ruleReason != "" && ruleReason != "profile default" {
		return ruleReason
	}
	if selReason != "" {
		return selReason
	}
	return "profile default"
}

func (st *Stack) lookupRoutingDomain(ip netip.Addr) string {
	dom, _ := st.lookupUnambiguousDomain(ip)
	return dom
}

func (st *Stack) openStreamContext(ctx context.Context, dst mux.Addr, first []byte, targetServer string, routingHost string) (*mux.Stream, string, string, error) {
	if ctx.Err() != nil {
		return nil, "", "", ctx.Err()
	}
	type openResult struct {
		st       *mux.Stream
		outbound string
		reason   string
		err      error
	}
	ch := make(chan openResult, 1)
	go func() {
		if targetServer != "" {
			if st.cfg.OpenServer == nil {
				err := fmt.Errorf("%w: server %q required by routing rule but OpenServer is not configured", core.ErrPinnedServerUnavailable, targetServer)
				st.reportRouteError(err)
				ch <- openResult{err: err}
				return
			}
			s, name, err := st.cfg.OpenServer(targetServer, dst, first)
			if err != nil {
				st.reportRouteError(err)
				ch <- openResult{err: err}
				return
			}
			if name == "" {
				name = targetServer
			}
			ch <- openResult{st: s, outbound: name, reason: "rule:server"}
			return
		}
		if routingHost != "" && st.cfg.OpenBalanced != nil {
			s, name, r, err := st.cfg.OpenBalanced(dst, routingHost, first)
			if err != nil {
				ch <- openResult{err: err}
				return
			}
			if name == "" {
				name = "proxy"
			}
			if r == "" {
				r = "profile default"
			}
			ch <- openResult{st: s, outbound: name, reason: r}
			return
		}
		s, err := st.dialer.Open(dst, first)
		if err != nil {
			ch <- openResult{err: err}
			return
		}
		outbound := "proxy"
		reason := "profile default"
		if st.cfg.ResolveStreamServer != nil {
			host := routingHost
			if host == "" {
				host = dst.Host
			}
			name, r := st.cfg.ResolveStreamServer(s, host)
			if name != "" {
				outbound = name
			}
			if r != "" {
				reason = r
			}
		}
		ch <- openResult{st: s, outbound: outbound, reason: reason}
	}()
	select {
	case res := <-ch:
		return res.st, res.outbound, res.reason, res.err
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.st != nil {
				res.st.Reset()
			}
		}()
		return nil, "", "", ctx.Err()
	}
}

func waitStreamReady(ctx context.Context, s *mux.Stream) error {
	done := make(chan error, 1)
	go func() {
		done <- s.WaitReady()
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.Reset()
		<-done
		return ctx.Err()
	}
}

func (st *Stack) bridgeTCP(a *activeTCP, connHandle *core.ConnectionHandle) {
	up, down := st.dnsWriters(a.isDNS, a.stream, a.conn)
	if connHandle != nil {
		up = &connCountingWriter{w: up, add: func(n int64) { connHandle.AddBytes(n, 0) }}
		down = &connCountingWriter{w: down, add: func(n int64) { connHandle.AddBytes(0, n) }}
	}
	var wg sync.WaitGroup
	wg.Add(2)

	// stream -> local TCPConn
	go func() {
		defer wg.Done()
		buf := make([]byte, defaultTCPCopyBufSize)
		if _, err := io.CopyBuffer(down, a.stream, buf); err != nil {
			a.ep.Abort()
			_ = a.conn.Close()
			return
		}
		_ = a.conn.CloseWrite()
	}()

	// local TCPConn -> stream
	go func() {
		defer wg.Done()
		buf := make([]byte, defaultTCPCopyBufSize)
		if _, err := io.CopyBuffer(up, a.conn, buf); err != nil {
			a.stream.Reset()
			return
		}
		_ = a.stream.Close()
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-st.ctx.Done():
		a.abort()
		<-done
	case <-a.stream.ConnDying():
		// Close local read side gracefully without sending RST; if the stream
		// actually died before peer FIN, the stream->local copier will observe
		// the error and call ep.Abort() itself.
		_ = a.conn.CloseRead()
		<-done
	}
}

func (st *Stack) bridgeDirectTCP(a *activeTCP, connHandle *core.ConnectionHandle) {
	up, down := st.dnsWriters(a.isDNS, a.direct, a.conn)
	if connHandle != nil {
		up = &connCountingWriter{w: up, add: func(n int64) { connHandle.AddBytes(n, 0) }}
		down = &connCountingWriter{w: down, add: func(n int64) { connHandle.AddBytes(0, n) }}
	}
	var wg sync.WaitGroup
	wg.Add(2)

	// direct -> local TCPConn
	go func() {
		defer wg.Done()
		buf := make([]byte, defaultTCPCopyBufSize)
		if _, err := io.CopyBuffer(down, a.direct, buf); err != nil {
			a.ep.Abort()
			_ = a.conn.Close()
			return
		}
		_ = a.conn.CloseWrite()
	}()

	// local TCPConn -> direct
	go func() {
		defer wg.Done()
		buf := make([]byte, defaultTCPCopyBufSize)
		if _, err := io.CopyBuffer(up, a.conn, buf); err != nil {
			_ = a.direct.Close()
			return
		}
		if cw, ok := a.direct.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-st.ctx.Done():
		a.abort()
		<-done
	}
}

type connCountingWriter struct {
	w   io.Writer
	add func(int64)
}

func (cw *connCountingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	if n > 0 && cw.add != nil {
		cw.add(int64(n))
	}
	return n, err
}

func (st *Stack) dnsWriters(isDNS bool, up, down io.Writer) (io.Writer, io.Writer) {
	if !isDNS || !st.needsDNSSniff() {
		return up, down
	}
	q := new(dnsQueries)
	return &dnsSniffWriter{up, routeinfo.DNSStream{OnMsg: q.sent}},
		&dnsSniffWriter{down, routeinfo.DNSStream{OnMsg: func(msg []byte) { q.receive(st, msg) }}}
}

// dnsSniffWriter feeds TCP DNS response bytes to routeinfo.DNSStream BEFORE writing
// them to the local TUN socket so resolved IPs are cached in SplitMatcher/Router
// before the application receives the DNS reply.
type dnsSniffWriter struct {
	w       io.Writer
	sniffer routeinfo.DNSStream
}

func (d *dnsSniffWriter) Write(p []byte) (int, error) {
	d.sniffer.Feed(p)
	return d.w.Write(p)
}
