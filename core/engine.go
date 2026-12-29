package core

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	netx "github.com/dracula-q/protoM/apis/network"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/httpproxy"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/socks5"
)

const (
	defaultSubscriberBuf = 32
	rollbackTimeout      = 5 * time.Second
)

type serverObs struct {
	state         ServerHealth
	latencyMs     int64
	lastLatencyAt time.Time
}

type session struct {
	id          uint64
	mode        Mode
	profileID   string
	profileName string
	startedAt   time.Time

	ctx    context.Context
	cancel context.CancelFunc

	startDone chan struct{}
	stopDone  chan struct{}

	// Published atomically under Engine.mu when transitioning StateStarting -> StateRunning.
	// Never written before commit and never mutated after commit (except routerPtr/policyRev on live reload).
	published      bool
	cfgSnapshot    config.Client
	runtime        *Runtime
	router         *Router
	routerPtr      atomic.Pointer[Router]
	policyRev      atomic.Uint64
	socksEntry     *socks5.Server
	httpEntry      *httpproxy.Server
	socksAddr      string
	httpAddr       string
	sysProxy       SystemProxyHook
	proxySet       bool
	tunSess        TunSession
	notice         func(string)
	killSwitch     bool
	killSwitchHook KillSwitchHook

	// fatalErr is protected by Engine.mu when a fatal device error arrives during StateStarting.
	fatalErr error

	wg sync.WaitGroup

	payloadTx atomic.Int64
	payloadRx atomic.Int64

	obsMu       sync.Mutex
	serverObs   []serverObs
	rollbackMu  sync.Mutex
	rollbackErr error
}

func (s *session) recordPayload(tx, rx int64) {
	if tx > 0 {
		s.payloadTx.Add(tx)
	}
	if rx > 0 {
		s.payloadRx.Add(rx)
	}
}

func (s *session) serverStateLocked() ServerHealth {
	if len(s.serverObs) == 0 {
		return ServerUnknown
	}
	var anyOK, anyFailed, anyKnown bool
	for _, o := range s.serverObs {
		switch o.state {
		case ServerOK:
			anyOK = true
			anyKnown = true
		case ServerFailed, ServerDegraded:
			anyFailed = true
			anyKnown = true
		}
	}
	if !anyKnown {
		return ServerUnknown
	}
	if anyOK && anyFailed {
		return ServerDegraded
	}
	if anyOK {
		return ServerOK
	}
	return ServerFailed
}

func (s *session) currentServerState() ServerHealth {
	s.obsMu.Lock()
	defer s.obsMu.Unlock()
	return s.serverStateLocked()
}

// Engine manages the serialized lifecycle of one protoM client session.
type Engine struct {
	mu               sync.Mutex
	state            State
	sessionID        uint64
	active           *session
	lastErr          string
	lastStopErr      error
	killSwitchActive bool
	killSwitchHook   KillSwitchHook
	ksDisengaging    bool
	ksDisengageDone  chan struct{}

	subNext uint64
	subs    map[uint64]chan Event

	conns *ConnectionTracker
}

// NewEngine creates an idle Engine with zero global state.
func NewEngine() *Engine {
	return &Engine{
		state: StateIdle,
		subs:  make(map[uint64]chan Event),
		conns: NewConnectionTracker(DefaultClosedConnectionsCap),
	}
}

func (e *Engine) ensureConnections() *ConnectionTracker {
	e.mu.Lock()
	if e.conns == nil {
		e.conns = NewConnectionTracker(DefaultClosedConnectionsCap)
	}
	ct := e.conns
	e.mu.Unlock()
	return ct
}

// ConnectionTracker returns the Engine's bounded live/closed connection registry.
func (e *Engine) ConnectionTracker() *ConnectionTracker {
	if e == nil {
		return nil
	}
	return e.ensureConnections()
}

// Connections returns a point-in-time snapshot of all active connections
// (newest first) followed by recently closed connections (newest first).
func (e *Engine) Connections() []ConnectionRecord {
	if e == nil {
		return []ConnectionRecord{}
	}
	return e.ensureConnections().Snapshot()
}

// ConnectionsSnapshot returns active/closed counts together with the ordered
// ConnectionRecord slice.
func (e *Engine) ConnectionsSnapshot() ConnectionsSnapshot {
	if e == nil {
		return ConnectionsSnapshot{Connections: []ConnectionRecord{}}
	}
	return e.ensureConnections().SnapshotWithStats()
}

// ClearConnections clears retained closed connections while keeping live active
// connections tracked.
func (e *Engine) ClearConnections() {
	if e == nil {
		return
	}
	e.ensureConnections().ClearClosed()
}

// Subscribe registers a non-blocking subscriber for versioned lifecycle and
// server-health events. The returned cancel function is idempotent.
func (e *Engine) Subscribe() (<-chan Event, func()) {
	e.mu.Lock()
	e.subNext++
	id := e.subNext
	ch := make(chan Event, defaultSubscriberBuf)
	e.subs[id] = ch
	e.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			e.mu.Lock()
			delete(e.subs, id)
			e.mu.Unlock()
		})
	}
	return ch, cancel
}

func (e *Engine) emitLocked(ev Event) {
	if ev.SessionID < e.sessionID {
		return // discard stale events from previous sessions
	}
	ev.Version = EventVersion
	ev.Error = profiles.SanitizeText(ev.Error)
	ev.Notice = profiles.SanitizeText(ev.Notice)
	ev.KillSwitchActive = e.killSwitchActive
	for _, ch := range e.subs {
		select {
		case ch <- ev:
		default:
			// Drop oldest queued event so subscribers never stall the engine.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

// Start transitions the Engine from idle/failed -> starting -> running.
// On any error or context cancellation, all partially acquired resources are
// rolled back in strict reverse order.
func (e *Engine) Start(ctx context.Context, req StartRequest) (uint64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	e.mu.Lock()
	if (e.state != StateIdle && e.state != StateFailed) || e.ksDisengaging {
		e.mu.Unlock()
		return 0, ErrBusy
	}
	e.sessionID++
	sid := e.sessionID
	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &session{
		id:             sid,
		mode:           req.Mode,
		profileID:      req.ProfileID,
		profileName:    profiles.SanitizeText(req.ProfileName),
		ctx:            sessCtx,
		cancel:         sessCancel,
		startDone:      make(chan struct{}),
		stopDone:       make(chan struct{}),
		notice:         req.Notice,
		killSwitch:     req.KillSwitch,
		killSwitchHook: req.KillSwitchHook,
	}
	e.state = StateStarting
	e.active = sess
	e.lastErr = ""
	e.emitLocked(Event{
		SessionID:   sid,
		State:       StateStarting,
		ServerState: ServerUnknown,
	})
	e.mu.Unlock()

	// Cancel session startup if caller's ctx is canceled during Start.
	// Once Start returns, stopLink detaches so caller's short-lived startup
	// context does not tear down the running session.
	stopLink := context.AfterFunc(ctx, sessCancel)
	defer stopLink()

	var rollbacks []func()
	addRollback := func(fn func()) {
		rollbacks = append(rollbacks, fn)
	}
	runRollbacks := func() {
		for i := len(rollbacks) - 1; i >= 0; i-- {
			rollbacks[i]()
		}
		sess.wg.Wait()
	}

	failStart := func(err error) (uint64, error) {
		sessCancel()
		runRollbacks()

		// Coordinate Kill Switch state on failed Start:
		// - If Kill Switch was already active and session KillSwitch is true, stay engaged.
		// - If Kill Switch was already active and session KillSwitch is false, disengage it.
		var disengageHook KillSwitchHook
		e.mu.Lock()
		if e.killSwitchActive && !sess.killSwitch && e.state != StateStopping {
			disengageHook = e.killSwitchHook
		}
		e.mu.Unlock()
		if disengageHook != nil {
			if derr := disengageHook.Disengage(); derr == nil {
				e.mu.Lock()
				if e.killSwitchHook == disengageHook {
					e.killSwitchActive = false
					e.killSwitchHook = nil
				}
				e.mu.Unlock()
			}
		}

		cleanErr := profiles.RedactError(err)
		e.mu.Lock()
		// If Stop() intervened during Start(), Stop() owns the transition to idle.
		if e.state == StateStopping && e.active == sess {
			close(sess.startDone)
			e.mu.Unlock()
			return 0, err
		}
		if e.active == sess {
			e.active = nil
		}
		e.state = StateFailed
		e.lastErr = cleanErr
		e.emitLocked(Event{
			SessionID:   sid,
			State:       StateFailed,
			ServerState: ServerUnknown,
			Error:       cleanErr,
		})
		close(sess.startDone)
		e.mu.Unlock()
		return 0, err
	}

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}
	if !isValidMode(req.Mode) {
		return failStart(ErrInvalidMode)
	}
	if req.Config == nil {
		return failStart(&CodedError{Code: "invalid_config", Message: "client config is required"})
	}
	if req.Mode == ModeSystemProxy && req.SystemProxy == nil {
		return failStart(fmt.Errorf("%w: SystemProxyHook is required for system-proxy mode", ErrMissingHook))
	}
	if req.Mode == ModeTUN && req.TunHook == nil {
		return failStart(fmt.Errorf("%w: TunHook is required for tun mode", ErrMissingHook))
	}

	splitMatcher, err := NewSplitMatcher(req.SplitTunnel)
	if err != nil {
		return failStart(&CodedError{Code: "invalid_split_tunnel", Message: profiles.RedactError(err), Err: err})
	}
	if req.Routing != nil {
		if err := req.Routing.Validate(); err != nil {
			return failStart(&CodedError{Code: "invalid_routing", Message: profiles.RedactError(err), Err: err})
		}
	}

	// Copy client config (and slices/maps) so per-session overrides never mutate the caller's struct.
	cfgCopy := *req.Config
	if len(req.Config.Links) > 0 {
		cfgCopy.Links = append([]string(nil), req.Config.Links...)
	}
	if len(req.Config.Balance.Pin) > 0 {
		pinCopy := make(map[string]string, len(req.Config.Balance.Pin))
		for k, v := range req.Config.Balance.Pin {
			pinCopy[k] = v
		}
		cfgCopy.Balance.Pin = pinCopy
	}
	if req.Config.Balance.Failover != nil {
		fv := *req.Config.Balance.Failover
		cfgCopy.Balance.Failover = &fv
	}
	if req.Routing != nil {
		if err := ApplyOutboundPolicy(&cfgCopy, req.Routing.Outbound); err != nil {
			return failStart(&CodedError{Code: "invalid_routing", Message: profiles.RedactError(err), Err: err})
		}
	}
	if req.HTTPAddr != "" {
		cfgCopy.HTTP = req.HTTPAddr
	}
	allowEmptySOCKS5 := req.Mode == ModeTUN || req.SkipLocalListeners
	if req.Mode == ModeSystemProxy && cfgCopy.HTTP == "" {
		cfgCopy.HTTP = "127.0.0.1:0"
	}

	if err := cfgCopy.ValidateWithOptions(!allowEmptySOCKS5); err != nil {
		return failStart(&CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err})
	}
	needSOCKS := !req.SkipLocalListeners && cfgCopy.SOCKS5 != ""
	needHTTP := (!req.SkipLocalListeners && cfgCopy.HTTP != "") || req.Mode == ModeSystemProxy
	if !req.AllowExternalListen {
		if needSOCKS && !netx.IsLoopbackListen(cfgCopy.SOCKS5) {
			return failStart(&CodedError{
				Code:    string(profiles.CodeExternalListen),
				Message: fmt.Sprintf("socks5 listen address %q is not loopback; explicit approval required", cfgCopy.SOCKS5),
			})
		}
		if needHTTP && cfgCopy.HTTP != "" && !netx.IsLoopbackListen(cfgCopy.HTTP) {
			return failStart(&CodedError{
				Code:    string(profiles.CodeExternalListen),
				Message: fmt.Sprintf("http listen address %q is not loopback; explicit approval required", cfgCopy.HTTP),
			})
		}
	}

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}

	// 1. Build balancer & transport clients.
	rt, err := BuildRuntime(&cfgCopy, RuntimeOptions{
		Hooks:             req.Hooks,
		Notice:            req.Notice,
		AllowEmptySOCKS5:  allowEmptySOCKS5,
		ConnectTimeout:    req.ConnectTimeout,
		SessionGeneration: sid,
		OnServerActivity: func(idx int, ok bool) {
			e.recordServerActivity(sid, idx, ok)
		},
	})
	if err != nil {
		return failStart(err)
	}
	sess.obsMu.Lock()
	sess.serverObs = make([]serverObs, len(rt.Servers))
	for i := range sess.serverObs {
		sess.serverObs[i].state = ServerUnknown
	}
	sess.obsMu.Unlock()
	addRollback(func() {
		rt.Close()
	})

	// Normalize legacy balance.pin, profile RoutingConfig, and SplitTunnel into
	// one unified Router with consistent precedence across all modes.
	normRouting, normServerNames, err := NormalizeRoutingConfig(&cfgCopy, rt.Servers, req.Routing, req.SplitTunnel)
	if err != nil {
		code := "invalid_routing"
		if req.Routing == nil && splitMatcher.Active() && len(cfgCopy.Balance.Pin) == 0 {
			code = "invalid_split_tunnel"
		}
		return failStart(&CodedError{Code: code, Message: profiles.RedactError(err), Err: err})
	}
	var router *Router
	if req.Routing != nil || splitMatcher.Active() || len(normRouting.Rules) > 0 || normRouting.DefaultAction != RouteActionProxy {
		router, err = NewRouter(normRouting, normServerNames...)
		if err != nil {
			return failStart(&CodedError{Code: "invalid_routing", Message: profiles.RedactError(err), Err: err})
		}
	}
	sess.cfgSnapshot = cfgCopy
	sess.router = router
	sess.routerPtr.Store(router)
	sess.policyRev.Store(1)

	conns := e.ensureConnections()
	addRollback(func() {
		conns.CloseAllActive()
	})

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}

	var (
		socksEntry *socks5.Server
		socksAddr  string
		httpEntry  *httpproxy.Server
		httpAddr   string
		sysProxy   SystemProxyHook
		proxySet   bool
		tunSess    TunSession
	)

	var authUser, authPass string
	if cfgCopy.SOCKS5Auth != nil {
		authUser, authPass = cfgCopy.SOCKS5Auth.Username, cfgCopy.SOCKS5Auth.Password
	}

	dial := func(a mux.Addr, first []byte) (*mux.Stream, error) {
		return rt.Balancer.Open(a, first)
	}

	var shouldBypass func(host string) bool
	if splitMatcher.Active() {
		shouldBypass = func(host string) bool {
			return splitMatcher.ShouldDirect(host, netip.Addr{})
		}
	}

	procResolver := req.ProcessResolver
	if procResolver == nil && (router.HasAppRules() || conns != nil) {
		procResolver = defaultProcessResolver()
	}

	evalRoute := func(network string, addr mux.Addr, app string) (action, server, rule, reason string) {
		curRouter := sess.routerPtr.Load()
		if curRouter != nil && curRouter.Active() {
			target := RouteTarget{
				Network: network,
				Host:    addr.Host,
				Port:    addr.Port,
				App:     app,
			}
			if app == "unknown" {
				target.App = ""
				target.AppUnknown = true
			}
			dec := curRouter.Evaluate(target)
			switch dec.Action {
			case RouteActionDirect:
				return "direct", "", dec.Rule, dec.Reason
			case RouteActionBlock:
				return "block", "", dec.Rule, dec.Reason
			case RouteActionProxy:
				return "proxy", "", dec.Rule, dec.Reason
			default:
				if srv, ok := dec.Action.TargetServer(); ok {
					return "server", srv, dec.Rule, dec.Reason
				}
				return "proxy", "", dec.Rule, dec.Reason
			}
		}
		if shouldBypass != nil && shouldBypass(addr.Host) {
			return "direct", "", "Split Tunnel", "bypass"
		}
		return "proxy", "", "", "profile default"
	}

	dialWithRoute := func(a mux.Addr, first []byte, action, server, routeReason string) (*mux.Stream, string, string, error) {
		if action == "server" && server != "" {
			st, name, err := rt.OpenToServer(server, a, first)
			if err != nil {
				return nil, "", "", err
			}
			r := routeReason
			if r == "" {
				r = "rule:server"
			}
			return st, name, r, nil
		}
		st, name, selReason, err := rt.OpenWithServer(a, first)
		if err != nil {
			return nil, "", "", err
		}
		r := selReason
		if r == "profile default" && routeReason != "" && routeReason != "profile default" {
			r = routeReason
		}
		return st, name, r, nil
	}

	// 2. Open SOCKS5 listener if configured and not skipped.
	if !req.SkipLocalListeners && cfgCopy.SOCKS5 != "" {
		socksCfg := socks5.Config{
			Listen:        cfgCopy.SOCKS5,
			FirstDataWait: 50 * time.Millisecond,
			Username:      authUser,
			Password:      authPass,
			Dial:          dial,
			DialRoute: func(a mux.Addr, first []byte, dec socks5.RouteDecision) (*mux.Stream, string, string, error) {
				return dialWithRoute(a, first, dec.Action, dec.Server, dec.Reason)
			},
			OnTraffic:       sess.recordPayload,
			ShouldBypass:    shouldBypass,
			ProcessResolver: procResolver,
			Route: func(network string, addr mux.Addr) socks5.RouteDecision {
				act, srv, rule, reason := evalRoute(network, addr, "")
				return socks5.RouteDecision{Action: act, Server: srv, Rule: rule, Reason: reason}
			},
			RouteWithApp: func(network string, addr mux.Addr, app string) socks5.RouteDecision {
				act, srv, rule, reason := evalRoute(network, addr, app)
				return socks5.RouteDecision{Action: act, Server: srv, Rule: rule, Reason: reason}
			},
			DirectDial: req.Hooks.DialContext,
			DirectUDP:  req.Hooks.ListenUDP,
			OnConnOpen: func(meta socks5.ConnMeta) socks5.ConnTracker {
				return conns.Open(ConnectionRecord{
					Network:     meta.Network,
					Destination: meta.Host,
					DestIP:      meta.DestIP,
					DestPort:    meta.Port,
					Outbound:    meta.Outbound,
					Rule:        meta.Rule,
					Reason:      meta.Reason,
					App:         meta.App,
				})
			},
			OnConnBlocked: func(meta socks5.ConnMeta) {
				conns.RecordBlocked(ConnectionRecord{
					Network:     meta.Network,
					Destination: meta.Host,
					DestIP:      meta.DestIP,
					DestPort:    meta.Port,
					Outbound:    "block",
					Rule:        meta.Rule,
					Reason:      meta.Reason,
					App:         meta.App,
				})
			},
			UDP: func(recv func(mux.Addr, []byte)) (socks5.Association, error) {
				wrappedRecv := func(src mux.Addr, payload []byte) {
					sess.recordPayload(0, int64(len(payload)))
					recv(src, payload)
				}
				a, err := rt.DialUDPAttributed(wrappedRecv)
				if err != nil {
					return nil, err
				}
				return &countingAttributedUDPAssoc{AttributedDatagrams: a, onTx: func(n int64) { sess.recordPayload(n, 0) }}, nil
			},
			UDPServer: func(serverName string, recv func(mux.Addr, []byte)) (socks5.Association, string, error) {
				wrappedRecv := func(src mux.Addr, payload []byte) {
					sess.recordPayload(0, int64(len(payload)))
					recv(src, payload)
				}
				a, resolvedName, err := rt.DialUDPToServer(serverName, wrappedRecv)
				if err != nil {
					return nil, "", err
				}
				return &countingUDPAssoc{Association: a, onTx: func(n int64) { sess.recordPayload(n, 0) }}, resolvedName, nil
			},
		}
		if cfgCopy.QUICBlocked() {
			socksCfg.DropUDP = func(dst mux.Addr) bool { return dst.Port == 443 }
		}
		entry := socks5.New(socksCfg)
		if err := entry.Listen(); err != nil {
			return failStart(&CodedError{Code: "listen_failed", Message: fmt.Sprintf("socks5 listen: %s", profiles.RedactError(err)), Err: err})
		}
		socksEntry = entry
		socksAddr = entry.Addr().String()
		addRollback(func() {
			_ = entry.Close()
		})
		sess.wg.Add(1)
		go func() {
			defer sess.wg.Done()
			_ = entry.Serve()
		}()
	}

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}

	// 3. Open HTTP listener if configured (always bound in ModeSystemProxy).
	if needHTTP {
		httpListen := cfgCopy.HTTP
		if httpListen == "" {
			httpListen = "127.0.0.1:0"
		}
		entry := httpproxy.New(httpproxy.Config{
			Listen:   httpListen,
			Username: authUser,
			Password: authPass,
			Dial:     dial,
			DialRoute: func(a mux.Addr, first []byte, dec httpproxy.RouteDecision) (*mux.Stream, string, string, error) {
				return dialWithRoute(a, first, dec.Action, dec.Server, dec.Reason)
			},
			OnTraffic:       sess.recordPayload,
			ShouldBypass:    shouldBypass,
			ProcessResolver: procResolver,
			Route: func(network string, addr mux.Addr) httpproxy.RouteDecision {
				act, srv, rule, reason := evalRoute(network, addr, "")
				return httpproxy.RouteDecision{Action: act, Server: srv, Rule: rule, Reason: reason}
			},
			RouteWithApp: func(network string, addr mux.Addr, app string) httpproxy.RouteDecision {
				act, srv, rule, reason := evalRoute(network, addr, app)
				return httpproxy.RouteDecision{Action: act, Server: srv, Rule: rule, Reason: reason}
			},
			DirectDial: req.Hooks.DialContext,
			OnConnOpen: func(meta httpproxy.ConnMeta) httpproxy.ConnTracker {
				return conns.Open(ConnectionRecord{
					Network:     meta.Network,
					Destination: meta.Host,
					DestIP:      meta.DestIP,
					DestPort:    meta.Port,
					Outbound:    meta.Outbound,
					Rule:        meta.Rule,
					Reason:      meta.Reason,
					App:         meta.App,
				})
			},
			OnConnBlocked: func(meta httpproxy.ConnMeta) {
				conns.RecordBlocked(ConnectionRecord{
					Network:     meta.Network,
					Destination: meta.Host,
					DestIP:      meta.DestIP,
					DestPort:    meta.Port,
					Outbound:    "block",
					Rule:        meta.Rule,
					Reason:      meta.Reason,
					App:         meta.App,
				})
			},
		})
		if err := entry.Listen(); err != nil {
			return failStart(&CodedError{Code: "listen_failed", Message: fmt.Sprintf("http listen: %s", profiles.RedactError(err)), Err: err})
		}
		httpEntry = entry
		httpAddr = entry.Addr().String()
		addRollback(func() {
			_ = entry.Close()
		})
		sess.wg.Add(1)
		go func() {
			defer sess.wg.Done()
			_ = entry.Serve()
		}()
	}

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}

	// 4. Apply OS system proxy ONLY after HTTP listener is bound and serving.
	if req.Mode == ModeSystemProxy {
		if httpAddr == "" {
			return failStart(&CodedError{Code: "listen_failed", Message: "HTTP listener is not ready for system-proxy mode"})
		}
		if err := req.SystemProxy.Apply(sessCtx, httpAddr, socksAddr); err != nil {
			return failStart(&CodedError{Code: "system_proxy_failed", Message: profiles.RedactError(err), Err: err})
		}
		sysProxy = req.SystemProxy
		proxySet = true
		addRollback(func() {
			rctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
			defer cancel()
			if rerr := req.SystemProxy.Restore(rctx); rerr != nil {
				sess.rollbackMu.Lock()
				if sess.rollbackErr == nil {
					sess.rollbackErr = wrapRestoreErr("system-proxy", rerr)
				}
				sess.rollbackMu.Unlock()
			}
		})
	}

	if err := sessCtx.Err(); err != nil {
		return failStart(err)
	}

	// 5. Start TUN stack if in ModeTUN.
	if req.Mode == ModeTUN {
		var fatalOnce sync.Once
		onTunFatal := func(ferr error) {
			fatalOnce.Do(func() {
				if ferr == nil {
					ferr = errors.New("tun device closed unexpectedly")
				}
				go e.handleFatalSessionError(sess, ferr)
			})
		}
		ts, err := req.TunHook.Start(sessCtx, TunStartRequest{
			Config:    &cfgCopy,
			Servers:   rt.Servers,
			Balancer:  rt.Balancer,
			OnPayload: sess.recordPayload,
			OnServerErr: func(err error) {
				if err != nil {
					e.setSessionError(sid, profiles.RedactError(err))
				}
			},
			OnFatal:             onTunFatal,
			SplitTunnel:         req.SplitTunnel,
			SplitMatcher:        splitMatcher,
			Router:              router,
			Connections:         conns,
			OpenServer:          rt.OpenToServer,
			OpenBalanced:        rt.OpenBalanced,
			DialUDPServer:       rt.DialUDPToServer,
			DialUDPBalanced: func(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error) {
				return rt.DialUDPAttributed(recv)
			},
			ResolveStreamServer: rt.ResolveStreamServer,
			LastUDPServer:       rt.LastUDPServerName,
			DirectDial:          req.Hooks.DialContext,
			DirectUDP:           req.Hooks.ListenUDP,
			HijackDNS:           !req.DisableDNSHijack,
			KillSwitch:          req.KillSwitch,
			ProcessResolver:     procResolver,
		})
		if err != nil {
			return failStart(&CodedError{Code: "tun_failed", Message: profiles.RedactError(err), Err: err})
		}
		if fn, ok := ts.(interface{ SetOnFatal(func(error)) }); ok {
			fn.SetOnFatal(onTunFatal)
		}
		tunSess = ts
		addRollback(func() {
			if cerr := ts.Close(); cerr != nil {
				sess.rollbackMu.Lock()
				if sess.rollbackErr == nil {
					sess.rollbackErr = wrapRestoreErr("tun", cerr)
				}
				sess.rollbackMu.Unlock()
			}
		})
	}

	// If a previous session left the Kill Switch engaged, disengage it now that
	// the new session (including TUN/proxy) is up, before publishing StateRunning.
	var prevKSHook KillSwitchHook
	e.mu.Lock()
	if e.killSwitchActive && sessCtx.Err() == nil && sess.fatalErr == nil && e.state == StateStarting && e.active == sess {
		prevKSHook = e.killSwitchHook
	}
	e.mu.Unlock()
	restorePrevKSOnAbort := func() {
		e.mu.Lock()
		useKS := sess.killSwitch
		sessHook := sess.killSwitchHook
		e.mu.Unlock()
		if prevKSHook != nil && useKS {
			hook := sessHook
			if hook == nil {
				hook = prevKSHook
			}
			if hook != nil && hook.Engage(rt.BypassIPs()) == nil {
				e.mu.Lock()
				e.killSwitchActive = true
				e.killSwitchHook = hook
				e.mu.Unlock()
			}
		} else if prevKSHook != nil {
			e.mu.Lock()
			if e.killSwitchHook == prevKSHook {
				e.killSwitchActive = false
				e.killSwitchHook = nil
			}
			e.mu.Unlock()
		}
	}
	if prevKSHook != nil {
		if derr := prevKSHook.Disengage(); derr != nil {
			return failStart(wrapRestoreErr("kill-switch", derr))
		}
		// Disengaging Kill Switch may delete bypass host routes that Kill Switch
		// owned during the outage. Re-sync bypass routes on the new TUN session
		// so TUN owns them before traffic starts.
		if tunSess != nil {
			if bypassIPs := rt.BypassIPs(); len(bypassIPs) > 0 {
				var uerr error
				if upd, ok := tunSess.(interface{ UpdateBypassIPs([]netip.Addr) error }); ok {
					uerr = upd.UpdateBypassIPs(bypassIPs)
				} else if upd, ok := req.TunHook.(interface{ UpdateBypassIPs([]netip.Addr) error }); ok {
					uerr = upd.UpdateBypassIPs(bypassIPs)
				}
				if uerr != nil {
					restorePrevKSOnAbort()
					return failStart(wrapRestoreErr("tun", uerr))
				}
			}
		}
	}

	// Final commit check under engine lock: publish all session fields atomically.
	e.mu.Lock()
	if sessCtx.Err() != nil || sess.fatalErr != nil || e.state != StateStarting || e.active != sess {
		ferr := sess.fatalErr
		e.mu.Unlock()
		// If we already disengaged a previous kill switch right before a late
		// cancel/fatal error while KillSwitch is requested, re-engage it before
		// tearing down the new session so traffic cannot leak.
		restorePrevKSOnAbort()
		err := ferr
		if err == nil {
			err = sessCtx.Err()
		}
		if err == nil {
			err = context.Canceled
		}
		return failStart(err)
	}
	if prevKSHook != nil && e.killSwitchHook == prevKSHook {
		e.killSwitchActive = false
		e.killSwitchHook = nil
	}
	sess.runtime = rt
	sess.socksEntry = socksEntry
	sess.socksAddr = socksAddr
	sess.httpEntry = httpEntry
	sess.httpAddr = httpAddr
	sess.sysProxy = sysProxy
	sess.proxySet = proxySet
	sess.tunSess = tunSess
	sess.startedAt = time.Now()
	sess.published = true
	e.state = StateRunning
	e.emitLocked(Event{
		SessionID:   sid,
		State:       StateRunning,
		ServerState: sess.currentServerState(),
	})
	close(sess.startDone)
	e.mu.Unlock()
	return sid, nil
}

// Stop stops the active session cleanly, rolling back OS settings, closing
// listeners, active streams/UDP associations, and balancer, and waiting for
// background goroutines up to ctx deadline. Stop is idempotent and safe to call
// while idle, failed, starting, or already stopping.
func (e *Engine) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		e.mu.Lock()
		switch e.state {
		case StateIdle:
			if e.ksDisengaging {
				done := e.ksDisengageDone
				e.mu.Unlock()
				select {
				case <-done:
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if !e.killSwitchActive {
				e.mu.Unlock()
				return nil
			}
			hook := e.killSwitchHook
			sid := e.sessionID
			done := make(chan struct{})
			e.ksDisengaging = true
			e.ksDisengageDone = done
			e.mu.Unlock()
			err := e.disengageKillSwitchHook(hook)
			e.mu.Lock()
			e.ksDisengaging = false
			e.ksDisengageDone = nil
			close(done)
			if err != nil {
				e.mu.Unlock()
				return err
			}
			if e.sessionID == sid {
				e.emitLocked(Event{
					SessionID:   sid,
					State:       e.state,
					ServerState: ServerUnknown,
				})
			}
			e.mu.Unlock()
			return nil
		case StateFailed:
			if e.ksDisengaging {
				done := e.ksDisengageDone
				e.mu.Unlock()
				select {
				case <-done:
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			var hook KillSwitchHook
			if e.killSwitchActive {
				hook = e.killSwitchHook
			}
			sid := e.sessionID
			if hook == nil {
				e.state = StateIdle
				e.active = nil
				e.emitLocked(Event{
					SessionID:   sid,
					State:       StateIdle,
					ServerState: ServerUnknown,
				})
				e.mu.Unlock()
				return nil
			}
			done := make(chan struct{})
			e.ksDisengaging = true
			e.ksDisengageDone = done
			e.mu.Unlock()
			err := e.disengageKillSwitchHook(hook)
			e.mu.Lock()
			e.ksDisengaging = false
			e.ksDisengageDone = nil
			close(done)
			if err != nil {
				e.mu.Unlock()
				return err
			}
			e.state = StateIdle
			e.active = nil
			if e.sessionID == sid {
				e.emitLocked(Event{
					SessionID:   sid,
					State:       StateIdle,
					ServerState: ServerUnknown,
				})
			}
			e.mu.Unlock()
			return nil
		case StateStopping:
			sess := e.active
			e.mu.Unlock()
			if sess == nil {
				return nil
			}
			select {
			case <-sess.stopDone:
				// Re-check engine state: if handleFatalSessionError drove
				// StateStopping -> StateFailed (possibly engaging Kill Switch),
				// loop so Stop() still disengages Kill Switch and transitions
				// StateFailed -> StateIdle.
				e.mu.Lock()
				st := e.state
				ksActive := e.killSwitchActive
				err := e.lastStopErr
				e.mu.Unlock()
				if st == StateIdle && !ksActive {
					return err
				}
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		break
	}

	sess := e.active
	wasStarting := e.state == StateStarting
	e.state = StateStopping
	sess.cancel()
	e.emitLocked(Event{
		SessionID:   sess.id,
		State:       StateStopping,
		ServerState: sess.currentServerState(),
	})
	e.mu.Unlock()

	var restoreErr error
	if wasStarting {
		// Wait for Start() to finish its LIFO rollback.
		select {
		case <-sess.startDone:
			sess.rollbackMu.Lock()
			restoreErr = sess.rollbackErr
			sess.rollbackMu.Unlock()
		case <-ctx.Done():
			go func() {
				<-sess.startDone
				sess.rollbackMu.Lock()
				rerr := sess.rollbackErr
				sess.rollbackMu.Unlock()
				e.finishStopAndDisengage(sess, rerr)
			}()
			return ctx.Err()
		}
	} else {
		// Reverse-order teardown: TUN -> SystemProxy -> HTTP -> SOCKS5 -> Balancer/Clients.
		restoreErr = teardownSessionResources(ctx, sess)

		// Wait for listener Serve() goroutines within ctx deadline.
		waitCh := make(chan struct{})
		go func() {
			sess.wg.Wait()
			close(waitCh)
		}()
		select {
		case <-waitCh:
		case <-ctx.Done():
			go func() {
				<-waitCh
				e.finishStopAndDisengage(sess, restoreErr)
			}()
			return ctx.Err()
		}
	}

	return e.finishStopAndDisengage(sess, restoreErr)
}

func (e *Engine) finishStopAndDisengage(sess *session, restoreErr error) error {
	// Intentional Stop always disengages any active Kill Switch.
	e.mu.Lock()
	var ksHook KillSwitchHook
	if e.killSwitchActive {
		ksHook = e.killSwitchHook
	}
	e.mu.Unlock()
	if ksHook != nil {
		if derr := e.disengageKillSwitchHook(ksHook); derr != nil {
			if restoreErr == nil {
				restoreErr = derr
			} else {
				restoreErr = errors.Join(restoreErr, derr)
			}
		}
	}
	e.finishStop(sess, restoreErr)
	return restoreErr
}

func (e *Engine) disengageKillSwitchHook(hook KillSwitchHook) error {
	if hook != nil {
		if err := hook.Disengage(); err != nil {
			re := wrapRestoreErr("kill-switch", err)
			e.mu.Lock()
			e.lastErr = re.Message
			e.lastStopErr = re
			e.mu.Unlock()
			return re
		}
	}
	e.mu.Lock()
	if hook == nil || e.killSwitchHook == hook {
		e.killSwitchActive = false
		e.killSwitchHook = nil
	}
	e.mu.Unlock()
	return nil
}

// ReloadRouting validates and atomically swaps the live session's Router for new flows
// while keeping already-established TCP streams and UDP flows on their original route (R1).
// On any validation error, the existing working policy remains untouched.
// If no session is running, it returns RoutingStatusSaved (not Applied).
func (e *Engine) ReloadRouting(routing *RoutingConfig, split SplitTunnelConfig) (RoutingReloadResult, error) {
	return e.reloadRouting(0, routing, split)
}

// ReloadRoutingForSession applies a policy only if it still targets the session
// that supplied the platform-specific state used to construct that policy.
func (e *Engine) ReloadRoutingForSession(sessionID uint64, routing *RoutingConfig, split SplitTunnelConfig) (RoutingReloadResult, error) {
	if sessionID == 0 {
		return RoutingReloadResult{Status: RoutingStatusSaved, Reason: "no session selected"}, nil
	}
	return e.reloadRouting(sessionID, routing, split)
}

func (e *Engine) reloadRouting(sessionID uint64, routing *RoutingConfig, split SplitTunnelConfig) (RoutingReloadResult, error) {
	if e == nil {
		return RoutingReloadResult{Status: RoutingStatusSaved}, errors.New("core: nil engine")
	}

	e.mu.Lock()
	if e.state != StateRunning || e.active == nil || !e.active.published || e.active.runtime == nil {
		e.mu.Unlock()
		return RoutingReloadResult{
			Applied: false,
			Status:  RoutingStatusSaved,
			Reason:  "session is not running; changes will take effect on next connect",
		}, nil
	}
	sess := e.active
	if sessionID != 0 && sess.id != sessionID {
		e.mu.Unlock()
		return RoutingReloadResult{Status: RoutingStatusSaved, Reason: "session changed before reload"}, nil
	}
	cfgCopy := sess.cfgSnapshot
	servers := sess.runtime.Servers
	tunSess := sess.tunSess
	oldRouter := sess.routerPtr.Load()
	e.mu.Unlock()

	if routing != nil {
		if err := routing.Validate(); err != nil {
			return RoutingReloadResult{
				Applied:        false,
				Status:         RoutingStatusPendingApply,
				PolicyRevision: sess.policyRev.Load(),
				Reason:         profiles.RedactError(err),
			}, err
		}
	}

	normRouting, normServerNames, err := NormalizeRoutingConfig(&cfgCopy, servers, routing, split)
	if err != nil {
		return RoutingReloadResult{
			Applied:        false,
			Status:         RoutingStatusPendingApply,
			PolicyRevision: sess.policyRev.Load(),
			Reason:         profiles.RedactError(err),
		}, err
	}

	newRouter, err := NewRouter(normRouting, normServerNames...)
	if err != nil {
		return RoutingReloadResult{
			Applied:        false,
			Status:         RoutingStatusPendingApply,
			PolicyRevision: sess.policyRev.Load(),
			Reason:         profiles.RedactError(err),
		}, err
	}
	if oldRouter != nil {
		newRouter.CopyDNSCacheFrom(oldRouter)
	}

	// Re-check session is still the active running session before publishing atomically.
	e.mu.Lock()
	if e.state != StateRunning || e.active != sess || !sess.published {
		e.mu.Unlock()
		return RoutingReloadResult{
			Applied: false,
			Status:  RoutingStatusSaved,
			Reason:  "session ended before reload completed",
		}, nil
	}
	// If in TUN mode, update the TUN stack's router if supported; otherwise report NeedsReconnect honestly.
	if sess.mode == ModeTUN && tunSess != nil {
		if reloader, ok := tunSess.(interface{ SetRouter(*Router) }); ok {
			reloader.SetRouter(newRouter)
		} else {
			e.mu.Unlock()
			return RoutingReloadResult{
				Applied:        false,
				Status:         RoutingStatusPendingApply,
				PolicyRevision: sess.policyRev.Load(),
				NeedsReconnect: true,
				Reason:         "active TUN driver requires reconnect to apply updated routing policy",
			}, nil
		}
	}
	sess.routerPtr.Store(newRouter)
	sess.router = newRouter
	newRev := sess.policyRev.Add(1)
	srvState := sess.currentServerState()
	e.emitLocked(Event{
		SessionID:   sess.id,
		State:       e.state,
		ServerState: srvState,
		Notice:      fmt.Sprintf("routing policy reloaded (rev=%d)", newRev),
	})
	e.mu.Unlock()

	return RoutingReloadResult{
		Applied:        true,
		Status:         RoutingStatusActive,
		PolicyRevision: newRev,
		Reason:         "routing policy updated atomically for new flows",
	}, nil
}

// EvaluateActiveRoute evaluates target against the LIVE running session's Router (R2).
// Returns (decision, true) when a session is active, or (zero, false) when idle.
func (e *Engine) EvaluateActiveRoute(target RouteTarget) (RouteDecision, bool) {
	return e.evaluateActiveRoute(0, target)
}

// EvaluateActiveRouteForSession keeps a route check tied to the same session
// as any platform-specific eligibility information presented with its result.
func (e *Engine) EvaluateActiveRouteForSession(sessionID uint64, target RouteTarget) (RouteDecision, bool) {
	if sessionID == 0 {
		return RouteDecision{}, false
	}
	return e.evaluateActiveRoute(sessionID, target)
}

func (e *Engine) evaluateActiveRoute(sessionID uint64, target RouteTarget) (RouteDecision, bool) {
	if e == nil {
		return RouteDecision{}, false
	}
	e.mu.Lock()
	if e.state != StateRunning || e.active == nil || !e.active.published {
		e.mu.Unlock()
		return RouteDecision{}, false
	}
	sess := e.active
	if sessionID != 0 && sess.id != sessionID {
		e.mu.Unlock()
		return RouteDecision{}, false
	}
	r := sess.routerPtr.Load()
	e.mu.Unlock()

	if r == nil {
		return RouteDecision{
			Action:        RouteActionProxy,
			Outbound:      "proxy",
			Reason:        "profile default",
			PolicySource:  "active",
			ExplanationEN: "Active session routes all traffic through VPN (no active custom rules)",
			ExplanationRU: "Активная сессия направляет весь трафик через VPN (без активных правил)",
		}, true
	}
	dec := r.Evaluate(target)
	dec.PolicySource = "active"
	return dec, true
}

// SetKillSwitchPolicy updates the Kill Switch preference on any currently
// active session so mid-session toggles take effect immediately on unexpected
// failure without requiring a reconnect.
func (e *Engine) SetKillSwitchPolicy(enabled bool, hook KillSwitchHook) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != nil {
		e.active.killSwitch = enabled
		if enabled && hook != nil && e.active.killSwitchHook == nil {
			e.active.killSwitchHook = hook
		}
	}
}

// FailKillSwitch clears the active Kill Switch flag when platform-level
// blocking failed to engage (for example, Android VpnService.establish returned
// null), records the error, and emits an updated event so callers never display
// a false-positive active Kill Switch.
func (e *Engine) FailKillSwitch(reason string) {
	clean := profiles.SanitizeText(strings.TrimSpace(reason))
	e.mu.Lock()
	e.killSwitchActive = false
	e.killSwitchHook = nil
	if clean != "" {
		if e.lastErr == "" {
			e.lastErr = clean
		} else if !strings.Contains(e.lastErr, clean) {
			e.lastErr = e.lastErr + "; " + clean
		}
		errObj := errors.New(clean)
		if e.lastStopErr == nil {
			e.lastStopErr = errObj
		} else {
			e.lastStopErr = errors.Join(e.lastStopErr, errObj)
		}
	}
	e.emitLocked(Event{
		SessionID:   e.sessionID,
		State:       e.state,
		ServerState: ServerUnknown,
		Error:       e.lastErr,
	})
	e.mu.Unlock()
}

// DisengageKillSwitch manually turns off an engaged Kill Switch without
// starting a new VPN session. Safe and idempotent when not active.
func (e *Engine) DisengageKillSwitch() error {
	e.mu.Lock()
	if !e.killSwitchActive {
		e.mu.Unlock()
		return nil
	}
	hook := e.killSwitchHook
	e.mu.Unlock()

	if err := e.disengageKillSwitchHook(hook); err != nil {
		return err
	}

	e.mu.Lock()
	srvState := ServerUnknown
	if e.active != nil {
		srvState = e.active.currentServerState()
	}
	e.emitLocked(Event{
		SessionID:   e.sessionID,
		State:       e.state,
		ServerState: srvState,
		Notice:      "kill switch disengaged",
	})
	e.mu.Unlock()
	return nil
}

// OnNetworkOrPowerChange notifies the Engine that the host network changed or
// the system woke from sleep. If a session is running, it proactively closes
// stale pooled transport connections and resets backoff state across every
// balanced server, then emits an informative event. Safe to call from any
// goroutine in any engine state.
func (e *Engine) OnNetworkOrPowerChange() {
	clearDesktopProcessCache()
	e.mu.Lock()
	if e.state != StateRunning || e.active == nil || !e.active.published || e.active.runtime == nil {
		e.mu.Unlock()
		return
	}
	sess := e.active
	rt := sess.runtime
	router := sess.router
	tunSess := sess.tunSess
	sid := sess.id
	noticeFn := sess.notice
	e.mu.Unlock()

	rt.ResetConnections()
	if router != nil {
		router.ClearDNSCache()
	}
	if rc, ok := tunSess.(interface{ ResetDNSCache() }); ok {
		rc.ResetDNSCache()
	}

	const msg = "network or power change detected; transport connections reset"
	if noticeFn != nil {
		noticeFn(msg)
	}

	e.mu.Lock()
	if e.active == sess && e.state == StateRunning && e.sessionID == sid {
		e.emitLocked(Event{
			SessionID:   sid,
			State:       StateRunning,
			ServerState: sess.currentServerState(),
			Notice:      msg,
		})
	}
	e.mu.Unlock()
}

func teardownSessionResources(ctx context.Context, sess *session) error {
	var restoreErr error
	if sess.tunSess != nil {
		if err := sess.tunSess.Close(); err != nil {
			restoreErr = wrapRestoreErr("tun", err)
		}
	}
	if sess.proxySet && sess.sysProxy != nil {
		if err := sess.sysProxy.Restore(ctx); err != nil {
			re := wrapRestoreErr("system-proxy", err)
			if restoreErr == nil {
				restoreErr = re
			} else {
				restoreErr = errors.Join(restoreErr, re)
			}
		}
	}
	if sess.httpEntry != nil {
		_ = sess.httpEntry.Close()
	}
	if sess.socksEntry != nil {
		_ = sess.socksEntry.Close()
	}
	if sess.runtime != nil {
		sess.runtime.Close()
	}
	return restoreErr
}

func (e *Engine) handleFatalSessionError(sess *session, ferr error) {
	if sess == nil {
		return
	}
	if ferr == nil {
		ferr = errors.New("tun device closed unexpectedly")
	}
	cleanErr := profiles.RedactError(ferr)

	e.mu.Lock()
	if e.active != sess {
		e.mu.Unlock()
		return
	}
	var (
		useKS  bool
		ksHook KillSwitchHook
	)
	switch e.state {
	case StateStarting:
		if sess.fatalErr == nil {
			sess.fatalErr = ferr
		}
		sess.cancel()
		e.mu.Unlock()
		return
	case StateRunning:
		useKS = sess.killSwitch
		ksHook = sess.killSwitchHook
		e.state = StateStopping
		sess.cancel()
		e.emitLocked(Event{
			SessionID:   sess.id,
			State:       StateStopping,
			ServerState: sess.currentServerState(),
			Error:       cleanErr,
		})
		e.mu.Unlock()
	default:
		// Already idle, failed, or stopping.
		e.mu.Unlock()
		return
	}

	// Engage Kill Switch BEFORE tearing down TUN/session resources so there is
	// no window where traffic leaks out the host default route.
	var (
		ksEngaged bool
		ksErr     error
		bypassIPs []netip.Addr
	)
	if useKS && ksHook != nil {
		bypassIPs = sess.runtime.BypassIPs()
		if err := ksHook.Engage(bypassIPs); err != nil {
			ksErr = wrapRestoreErr("kill-switch", err)
			cleanErr += " (Kill Switch failed: " + profiles.RedactError(err) + ")"
		} else {
			ksEngaged = true
		}
	}

	rctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()

	restoreErr := teardownSessionResources(rctx, sess)
	// After TUN teardown deletes TUN-owned bypass host routes, refresh Kill
	// Switch bypass routes so Kill Switch installs and owns <serverIP>/32 (/128).
	if ksEngaged && len(bypassIPs) > 0 {
		if upd, ok := ksHook.(interface{ UpdateBypassIPs([]netip.Addr) error }); ok {
			if uerr := upd.UpdateBypassIPs(bypassIPs); uerr != nil {
				re := wrapRestoreErr("kill-switch", uerr)
				if restoreErr == nil {
					restoreErr = re
				} else {
					restoreErr = errors.Join(restoreErr, re)
				}
			}
		}
	}
	if ksErr != nil {
		if restoreErr == nil {
			restoreErr = ksErr
		} else {
			restoreErr = errors.Join(restoreErr, ksErr)
		}
	}
	sess.wg.Wait()
	if e.conns != nil {
		e.conns.CloseAllActive()
	}

	e.mu.Lock()
	if ksEngaged {
		e.killSwitchActive = true
		e.killSwitchHook = ksHook
	}
	if e.active == sess {
		e.active = nil
		e.state = StateFailed
		e.lastErr = cleanErr
		e.lastStopErr = restoreErr
		e.emitLocked(Event{
			SessionID:   sess.id,
			State:       StateFailed,
			ServerState: ServerUnknown,
			Error:       cleanErr,
		})
	}
	close(sess.stopDone)
	e.mu.Unlock()
}

func (e *Engine) finishStop(sess *session, restoreErr error) {
	if e.conns != nil {
		e.conns.CloseAllActive()
	}
	e.mu.Lock()
	if e.active == sess {
		e.active = nil
		e.state = StateIdle
		e.lastStopErr = restoreErr
		if restoreErr != nil {
			e.lastErr = profiles.RedactError(restoreErr)
		}
		e.emitLocked(Event{
			SessionID:   sess.id,
			State:       StateIdle,
			ServerState: ServerUnknown,
			Error:       e.lastErr,
		})
	}
	close(sess.stopDone)
	e.mu.Unlock()
}

// Snapshot returns a consistent, secret-free point-in-time snapshot of Engine
// state, server health, and traffic counters.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	snap := Snapshot{
		SessionID:        e.sessionID,
		State:            e.state,
		ServerState:      ServerUnknown,
		LastError:        e.lastErr,
		KillSwitchActive: e.killSwitchActive,
	}
	sess := e.active
	var (
		rt        *Runtime
		startedAt time.Time
		published bool
	)
	if sess != nil {
		snap.Mode = sess.mode
		snap.ProfileID = sess.profileID
		snap.ProfileName = sess.profileName
		if sess.published {
			published = true
			snap.SOCKS5Addr = sess.socksAddr
			snap.HTTPAddr = sess.httpAddr
			snap.StartedAt = sess.startedAt
			snap.PolicyRevision = sess.policyRev.Load()
			snap.RoutingStatus = RoutingStatusActive
			startedAt = sess.startedAt
			rt = sess.runtime
		}
	}
	e.mu.Unlock()

	if sess == nil || !published {
		return snap
	}

	if !startedAt.IsZero() && snap.State == StateRunning {
		if d := time.Since(startedAt); d > 0 {
			snap.UptimeSec = int64(d / time.Second)
		}
	}
	snap.Counters.PayloadTxBytes = sess.payloadTx.Load()
	snap.Counters.PayloadRxBytes = sess.payloadRx.Load()

	if rt == nil {
		return snap
	}

	var bStats []balance.ServerStatus
	if rt.Balancer != nil {
		bStats = rt.Balancer.Status()
	}

	sess.obsMu.Lock()
	obsCopy := make([]serverObs, len(sess.serverObs))
	copy(obsCopy, sess.serverObs)
	sess.obsMu.Unlock()

	servers := make([]ServerSnapshot, len(rt.Clients))
	var anyOK, anyFailed, anyKnown bool
	for i, tc := range rt.Clients {
		cs := tc.Status()
		var failures int
		var cooling bool
		if i < len(bStats) {
			failures = bStats[i].Failures
			cooling = bStats[i].Cooling
		}
		udpTx, udpRx := rt.DirectUDPStats(i)

		st := ServerUnknown
		var latMs int64
		var lastLatAt time.Time
		if i < len(obsCopy) {
			st = obsCopy[i].state
			latMs = obsCopy[i].latencyMs
			lastLatAt = obsCopy[i].lastLatencyAt
		}
		if cooling {
			st = ServerFailed
		}
		switch st {
		case ServerOK:
			anyOK = true
			anyKnown = true
		case ServerFailed, ServerDegraded:
			anyFailed = true
			anyKnown = true
		}

		var srv config.Link
		if i < len(rt.Servers) {
			srv = rt.Servers[i]
		}
		servers[i] = ServerSnapshot{
			Index:            i,
			Name:             serverDisplayName(srv, i),
			Address:          profiles.SanitizeText(srv.Server),
			State:            st,
			LatencyMs:        latMs,
			LastLatencyAt:    lastLatAt,
			PoolConns:        cs.PoolConns,
			ActiveStreams:    cs.ActiveStreams,
			CutoffLimit:      cs.CutoffLimit,
			Failures:         failures,
			Cooling:          cooling,
			TransportTxBytes: cs.BytesSent,
			TransportRxBytes: cs.BytesRecv,
			DirectUDPTxBytes: udpTx,
			DirectUDPRxBytes: udpRx,
		}

		snap.Counters.TransportTxBytes += cs.BytesSent
		snap.Counters.TransportRxBytes += cs.BytesRecv
		snap.Counters.DirectUDPTxBytes += udpTx
		snap.Counters.DirectUDPRxBytes += udpRx
		snap.Counters.PoolConns += cs.PoolConns
		snap.Counters.ActiveStreams += cs.ActiveStreams
		if cs.CutoffLimit > 0 && (snap.Counters.CutoffLimit == 0 || cs.CutoffLimit < snap.Counters.CutoffLimit) {
			snap.Counters.CutoffLimit = cs.CutoffLimit
		}
		snap.Counters.Failures += failures
		if cooling {
			snap.Counters.Cooling++
		}
	}

	snap.Servers = servers
	switch {
	case !anyKnown:
		snap.ServerState = ServerUnknown
	case anyOK && anyFailed:
		snap.ServerState = ServerDegraded
	case anyOK:
		snap.ServerState = ServerOK
	default:
		snap.ServerState = ServerFailed
	}
	return snap
}

func (e *Engine) recordServerActivity(sid uint64, idx int, ok bool) {
	e.mu.Lock()
	sess := e.active
	if sess == nil || sess.id != sid {
		e.mu.Unlock()
		return // discard stale activity from an old session
	}
	e.mu.Unlock()

	sess.obsMu.Lock()
	if idx < 0 || idx >= len(sess.serverObs) {
		sess.obsMu.Unlock()
		return
	}
	prevAgg := sess.serverStateLocked()
	if ok {
		sess.serverObs[idx].state = ServerOK
	} else {
		sess.serverObs[idx].state = ServerFailed
	}
	nextAgg := sess.serverStateLocked()
	sess.obsMu.Unlock()

	if nextAgg != prevAgg {
		e.mu.Lock()
		if e.active == sess && e.sessionID == sid {
			e.emitLocked(Event{
				SessionID:   sid,
				State:       e.state,
				ServerState: nextAgg,
			})
		}
		e.mu.Unlock()
	}
}

func (e *Engine) recordServerProbe(sid uint64, idx int, reachable bool, latencyMs int64) {
	e.mu.Lock()
	sess := e.active
	if sess == nil || sess.id != sid {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	sess.obsMu.Lock()
	if idx < 0 || idx >= len(sess.serverObs) {
		sess.obsMu.Unlock()
		return
	}
	prevAgg := sess.serverStateLocked()
	if reachable {
		sess.serverObs[idx].state = ServerOK
		sess.serverObs[idx].latencyMs = latencyMs
		sess.serverObs[idx].lastLatencyAt = time.Now().UTC()
	} else {
		sess.serverObs[idx].state = ServerFailed
	}
	nextAgg := sess.serverStateLocked()
	sess.obsMu.Unlock()

	if nextAgg != prevAgg {
		e.mu.Lock()
		if e.active == sess && e.sessionID == sid {
			e.emitLocked(Event{
				SessionID:   sid,
				State:       e.state,
				ServerState: nextAgg,
			})
		}
		e.mu.Unlock()
	}
}

func (e *Engine) setSessionError(sid uint64, msg string) {
	clean := profiles.SanitizeText(msg)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil || e.active.id != sid {
		return
	}
	e.lastErr = clean
	e.emitLocked(Event{
		SessionID:   sid,
		State:       e.state,
		ServerState: e.active.currentServerState(),
		Error:       clean,
	})
}

type countingUDPAssoc struct {
	socks5.Association
	onTx func(int64)
}

func (c *countingUDPAssoc) Send(dst mux.Addr, payload []byte) error {
	err := c.Association.Send(dst, payload)
	if err == nil && len(payload) > 0 && c.onTx != nil {
		c.onTx(int64(len(payload)))
	}
	return err
}

type countingAttributedUDPAssoc struct {
	AttributedDatagrams
	onTx func(int64)
}

func (c *countingAttributedUDPAssoc) Send(dst mux.Addr, payload []byte) error {
	err := c.AttributedDatagrams.Send(dst, payload)
	if err == nil && len(payload) > 0 && c.onTx != nil {
		c.onTx(int64(len(payload)))
	}
	return err
}
