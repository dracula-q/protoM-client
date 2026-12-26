package core

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	transport "github.com/dracula-q/protoM/apis/client"
	udp "github.com/dracula-q/protoM/apis/datagram"
	netx "github.com/dracula-q/protoM/apis/network"
	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// IsLoopbackListen reports whether addr binds to a loopback interface
// (127.0.0.0/8, ::1, or localhost).
func IsLoopbackListen(addr string) bool {
	return netx.IsLoopbackListen(addr)
}

// BuildClientConfig converts a parsed server link and client configuration into
// a transport.ClientConfig with optional platform socket hooks and notice callback.
func BuildClientConfig(link config.Link, cfg *config.Client, hooks SocketHooks, notice func(string)) transport.ClientConfig {
	var safeNotice func(string)
	if notice != nil {
		safeNotice = func(msg string) {
			notice(profiles.SanitizeText(msg))
		}
	}
	return transport.Configure(link, cfg, transport.Hooks(hooks), safeNotice)
}

// RuntimeOptions configures BuildRuntime.
type RuntimeOptions struct {
	Hooks             SocketHooks
	Notice            func(string)
	AllowEmptySOCKS5  bool
	ConnectTimeout    time.Duration
	SessionGeneration uint64
	OnServerActivity  func(index int, ok bool)
}

const (
	wireOverrideATYP     byte = 0xFE
	udpRouteTagATYP      byte = 0xFD
	wireOverrideRingSize      = 4096
)

// AttributedDatagrams is a balanced UDP association bound to a specific client
// socket, destination, and session generation. Chosen server names are recorded
// only after a successful Send, updated on exit switches, and cleared on close.
type AttributedDatagrams interface {
	balance.Datagrams
	SendWithRouteHost(wireDst mux.Addr, routeHost string, payload []byte) error
	ServerForDest(wireDst mux.Addr) string
	OnRouteChange(fn func(wireDst mux.Addr, serverName string))
	ReleaseDest(wireDst mux.Addr)
}

type udpSlotEntry struct {
	assoc   *attributedUDPAssoc
	wireDst mux.Addr
	gen     uint64
}

type udpDestKey struct {
	atyp byte
	host string
	port uint16
}

func makeUDPDestKey(a mux.Addr) udpDestKey {
	return udpDestKey{
		atyp: a.ATYP,
		host: normalizeMatchHost(a.Host),
		port: a.Port,
	}
}

// Runtime owns the transport clients, UDP association trackers, and balancer
// created for one client configuration.
type Runtime struct {
	Config   *config.Client
	Servers  []config.Link
	Clients  []*transport.Client
	Balancer *balance.Balancer

	sessionGen  uint64
	serverNames []string
	serverIndex config.ServerNameIndex
	backends    []*trackedBackend
	pins        map[string]int
	udpTrackers []*udpAssocTracker
	closeOnce   sync.Once

	streamMu      sync.Mutex
	streamServers map[*mux.Stream]int

	udpSlotMu  sync.RWMutex
	udpSlots   map[uint16]udpSlotEntry
	udpSlotSeq uint16

	wireMu        sync.RWMutex
	wireOverrides [wireOverrideRingSize]mux.Addr
	wireValid     [wireOverrideRingSize]bool
	wireSeq       atomic.Uint32
}

// BuildRuntime validates cfg and constructs the transport clients and balancer.
func BuildRuntime(cfg *config.Client, opts RuntimeOptions) (*Runtime, error) {
	if cfg == nil {
		return nil, &CodedError{Code: "invalid_config", Message: "client config is nil"}
	}
	if err := cfg.ValidateWithOptions(!opts.AllowEmptySOCKS5); err != nil {
		return nil, &CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err}
	}
	servers, err := cfg.Servers()
	if err != nil {
		return nil, &CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err}
	}
	pins, err := cfg.PinIndexes(servers)
	if err != nil {
		return nil, &CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err}
	}

	clients := make([]*transport.Client, 0, len(servers))
	trackers := make([]*udpAssocTracker, 0, len(servers))
	backends := make([]balance.Backend, 0, len(servers))
	tracked := make([]*trackedBackend, 0, len(servers))
	serverNames := make([]string, 0, len(servers))

	gen := opts.SessionGeneration
	if gen == 0 {
		gen = 1
	}
	rt := &Runtime{
		Config:        cfg,
		Servers:       servers,
		sessionGen:    gen,
		pins:          pins,
		streamServers: make(map[*mux.Stream]int),
		udpSlots:      make(map[uint16]udpSlotEntry),
	}

	for i, s := range servers {
		cc := BuildClientConfig(s, cfg, opts.Hooks, opts.Notice)
		if opts.ConnectTimeout > 0 {
			cc.ConnectTimeout = opts.ConnectTimeout
		}
		tc := transport.NewClient(cc)
		tracker := newUDPAssocTracker()
		tb := &trackedBackend{
			index:        i,
			rt:           rt,
			client:       tc,
			udpTracker:   tracker,
			onActivity:   opts.OnServerActivity,
			onStream:     rt.recordStreamServer,
			resolveWired: rt.resolveWireAddr,
		}
		clients = append(clients, tc)
		trackers = append(trackers, tracker)
		backends = append(backends, tb)
		tracked = append(tracked, tb)
		serverNames = append(serverNames, serverDisplayName(s, i))
	}

	bal, err := balance.New(backends, balance.Options{
		Mode:       balance.Mode(cfg.Balance.Mode),
		Active:     cfg.Balance.Active,
		NoFailover: !cfg.Balance.FailoverOn(),
		Pins:       pins,
	})
	if err != nil {
		for _, tc := range clients {
			tc.Close()
		}
		return nil, &CodedError{Code: "invalid_balance", Message: profiles.RedactError(err), Err: err}
	}

	rt.Clients = clients
	rt.Balancer = bal
	rt.udpTrackers = trackers
	rt.backends = tracked
	rt.serverNames = serverNames
	rt.serverIndex = config.NewServerNameIndex(serverNames)
	return rt, nil
}

// ServerName returns the sanitized display name for server index i.
func (r *Runtime) ServerName(index int) string {
	if r == nil || index < 0 || index >= len(r.serverNames) {
		return ""
	}
	return r.serverNames[index]
}

// ServerNames returns a copy of all server display names in profile order.
func (r *Runtime) ServerNames() []string {
	if r == nil || len(r.serverNames) == 0 {
		return nil
	}
	return append([]string(nil), r.serverNames...)
}

func (r *Runtime) recordStreamServer(st *mux.Stream, index int) {
	if r == nil || st == nil {
		return
	}
	const maxTrackedStreams = 4096
	r.streamMu.Lock()
	if r.streamServers == nil {
		r.streamServers = make(map[*mux.Stream]int)
	}
	if len(r.streamServers) >= maxTrackedStreams {
		// Prevent unbounded growth if callers dial Balancer directly without TakeStreamServer.
		clear(r.streamServers)
	}
	r.streamServers[st] = index
	r.streamMu.Unlock()
}

// TakeStreamServer returns the server index and display name that produced st,
// removing the mapping entry.
func (r *Runtime) TakeStreamServer(st *mux.Stream) (int, string, bool) {
	if r == nil || st == nil {
		return -1, "", false
	}
	r.streamMu.Lock()
	idx, ok := r.streamServers[st]
	if ok {
		delete(r.streamServers, st)
	}
	r.streamMu.Unlock()
	if !ok {
		return -1, "", false
	}
	return idx, r.ServerName(idx), true
}

// LastUDPServerName is deprecated and always returns "" so global runtime UDP
// activity can never bleed across independent UDP flows or fabricate a server
// name before a per-flow Send succeeds. Use DialUDPAttributed instead.
func (r *Runtime) LastUDPServerName() string {
	return ""
}

// DialUDPAttributed opens a balanced UDP association whose per-destination
// server selection is bound exclusively to this association and session
// generation (zero cross-flow bleed).
func (r *Runtime) DialUDPAttributed(recv func(src mux.Addr, payload []byte)) (AttributedDatagrams, error) {
	if r == nil || r.Balancer == nil {
		return nil, fmt.Errorf("core: runtime balancer is nil")
	}
	dgram, err := r.Balancer.DialUDP(recv)
	if err != nil {
		return nil, err
	}
	return &attributedUDPAssoc{
		rt:          r,
		gen:         r.sessionGen,
		inner:       dgram,
		destSlots:   make(map[udpDestKey]uint16),
		destServers: make(map[udpDestKey]string),
	}, nil
}

func (r *Runtime) allocUDPSlot(assoc *attributedUDPAssoc, wireDst mux.Addr, gen uint64) (uint16, bool) {
	r.udpSlotMu.Lock()
	defer r.udpSlotMu.Unlock()
	if r.udpSlots == nil {
		r.udpSlots = make(map[uint16]udpSlotEntry)
	}
	for range 65535 {
		r.udpSlotSeq++
		if r.udpSlotSeq == 0 {
			r.udpSlotSeq = 1
		}
		slot := r.udpSlotSeq
		if _, used := r.udpSlots[slot]; !used {
			r.udpSlots[slot] = udpSlotEntry{
				assoc:   assoc,
				wireDst: wireDst,
				gen:     gen,
			}
			return slot, true
		}
	}
	return 0, false
}

func (r *Runtime) lookupUDPSlot(slot uint16) (udpSlotEntry, bool) {
	r.udpSlotMu.RLock()
	e, ok := r.udpSlots[slot]
	r.udpSlotMu.RUnlock()
	return e, ok
}

func (r *Runtime) releaseUDPSlot(slot uint16, assoc *attributedUDPAssoc) {
	if slot == 0 {
		return
	}
	r.udpSlotMu.Lock()
	if cur, ok := r.udpSlots[slot]; ok && cur.assoc == assoc {
		delete(r.udpSlots, slot)
	}
	r.udpSlotMu.Unlock()
}

type attributedUDPAssoc struct {
	rt    *Runtime
	gen   uint64
	inner balance.Datagrams

	mu          sync.Mutex
	closed      bool
	destSlots   map[udpDestKey]uint16
	destServers map[udpDestKey]string
	onChange    func(wireDst mux.Addr, serverName string)
}

func (a *attributedUDPAssoc) Send(dst mux.Addr, payload []byte) error {
	return a.SendWithRouteHost(dst, "", payload)
}

func (a *attributedUDPAssoc) SendWithRouteHost(wireDst mux.Addr, routeHost string, payload []byte) error {
	if a == nil || a.inner == nil {
		return net.ErrClosed
	}
	key := makeUDPDestKey(wireDst)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return net.ErrClosed
	}
	slot, ok := a.destSlots[key]
	if !ok {
		var allocOK bool
		slot, allocOK = a.rt.allocUDPSlot(a, wireDst, a.gen)
		if !allocOK {
			a.mu.Unlock()
			return fmt.Errorf("core: udp attribution slot table exhausted")
		}
		a.destSlots[key] = slot
	}
	a.mu.Unlock()

	host := normalizeMatchHost(routeHost)
	if host == "" {
		host = wireDst.Host
	}
	tagged := mux.Addr{
		ATYP: udpRouteTagATYP,
		Host: host,
		Port: slot,
	}
	return a.inner.Send(tagged, payload)
}

func (a *attributedUDPAssoc) recordSent(gen uint64, wireDst mux.Addr, serverName string) {
	if a == nil || serverName == "" {
		return
	}
	key := makeUDPDestKey(wireDst)
	a.mu.Lock()
	if a.closed || gen != a.gen {
		a.mu.Unlock()
		return
	}
	prev := a.destServers[key]
	a.destServers[key] = serverName
	var cb func(mux.Addr, string)
	if prev != serverName {
		cb = a.onChange
	}
	a.mu.Unlock()
	if cb != nil {
		cb(wireDst, serverName)
	}
}

func (a *attributedUDPAssoc) ServerForDest(wireDst mux.Addr) string {
	if a == nil {
		return ""
	}
	key := makeUDPDestKey(wireDst)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ""
	}
	srv := a.destServers[key]
	a.mu.Unlock()
	return srv
}

func (a *attributedUDPAssoc) OnRouteChange(fn func(wireDst mux.Addr, serverName string)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if !a.closed {
		a.onChange = fn
	}
	a.mu.Unlock()
}

func (a *attributedUDPAssoc) ReleaseDest(wireDst mux.Addr) {
	if a == nil {
		return
	}
	key := makeUDPDestKey(wireDst)
	a.mu.Lock()
	slot := a.destSlots[key]
	delete(a.destSlots, key)
	delete(a.destServers, key)
	a.mu.Unlock()
	if slot != 0 && a.rt != nil {
		a.rt.releaseUDPSlot(slot, a)
	}
}

func (a *attributedUDPAssoc) Lost() <-chan struct{} {
	if a == nil || a.inner == nil {
		return nil
	}
	return a.inner.Lost()
}

func (a *attributedUDPAssoc) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	slots := make([]uint16, 0, len(a.destSlots))
	for _, slot := range a.destSlots {
		slots = append(slots, slot)
	}
	a.destSlots = nil
	a.destServers = nil
	a.onChange = nil
	inner := a.inner
	a.mu.Unlock()

	if a.rt != nil {
		for _, slot := range slots {
			a.rt.releaseUDPSlot(slot, a)
		}
	}
	if inner != nil {
		return inner.Close()
	}
	return nil
}

// IsPinned reports whether host matches a configured balance.pin rule.
func (r *Runtime) IsPinned(host string) bool {
	if r == nil || len(r.pins) == 0 {
		return false
	}
	norm := normalizeMatchHost(host)
	if norm == "" {
		return false
	}
	if _, ok := r.pins[norm]; ok {
		return true
	}
	if _, err := netip.ParseAddr(norm); err == nil {
		return false
	}
	for {
		_, parent, found := strings.Cut(norm, ".")
		if !found {
			return false
		}
		if _, ok := r.pins[parent]; ok {
			return true
		}
		norm = parent
	}
}

// ResolveStreamServer identifies the actual server name and selection reason
// ("pin" or "profile default") for a stream opened via Balancer.Open.
func (r *Runtime) ResolveStreamServer(st *mux.Stream, host string) (serverName string, reason string) {
	if _, name, ok := r.TakeStreamServer(st); ok && name != "" {
		serverName = name
	} else if len(r.serverNames) == 1 {
		serverName = r.serverNames[0]
	} else {
		serverName = "proxy"
	}
	if r.IsPinned(host) {
		reason = "pin"
	} else {
		reason = "profile default"
	}
	return serverName, reason
}

func (r *Runtime) findServerIndex(serverName string) int {
	if r == nil {
		return -1
	}
	idx, err := r.serverIndex.Lookup(serverName)
	if err != nil {
		return -1
	}
	return idx
}

// OpenToServer opens a stream directly on the named server in r (matched
// exactly or by a unique case-insensitive display name). Even when
// general failover is enabled, it never silently falls back to another server.
func (r *Runtime) OpenToServer(serverName string, a mux.Addr, first []byte) (*mux.Stream, string, error) {
	if r == nil {
		return nil, "", fmt.Errorf("core: runtime is nil")
	}
	idx := r.findServerIndex(serverName)
	if idx < 0 || idx >= len(r.backends) {
		return nil, "", fmt.Errorf("%w: routing server %q not found in active profile", ErrPinnedServerUnavailable, strings.TrimSpace(serverName))
	}
	st, err := r.backends[idx].Open(a, first)
	if err != nil {
		return nil, "", fmt.Errorf("%w: server %q: %w", ErrPinnedServerUnavailable, r.serverNames[idx], err)
	}
	r.TakeStreamServer(st)
	return st, r.serverNames[idx], nil
}

// DialUDPToServer opens a UDP datagram association strictly on the named server
// in r (used for "server:<name>" UDP routing rules). Even when general failover
// is enabled, it never silently falls back to another server.
func (r *Runtime) DialUDPToServer(serverName string, recv func(src mux.Addr, payload []byte)) (balance.Datagrams, string, error) {
	if r == nil {
		return nil, "", fmt.Errorf("core: runtime is nil")
	}
	idx := r.findServerIndex(serverName)
	if idx < 0 || idx >= len(r.backends) {
		return nil, "", fmt.Errorf("%w: routing server %q not found in active profile", ErrPinnedServerUnavailable, strings.TrimSpace(serverName))
	}
	dgram, err := r.backends[idx].DialUDP(recv, false)
	if err != nil {
		return nil, "", fmt.Errorf("%w: server %q: %w", ErrPinnedServerUnavailable, r.serverNames[idx], err)
	}
	return dgram, r.serverNames[idx], nil
}

// OpenWithServer opens a stream via the balancer and reports the actual chosen
// server name and selection reason ("pin" or "profile default").
func (r *Runtime) OpenWithServer(a mux.Addr, first []byte) (*mux.Stream, string, string, error) {
	if r == nil || r.Balancer == nil {
		return nil, "", "", fmt.Errorf("core: runtime balancer is nil")
	}
	st, err := r.Balancer.Open(a, first)
	if err != nil {
		return nil, "", "", err
	}
	name, reason := r.ResolveStreamServer(st, a.Host)
	return st, name, reason, nil
}

// OpenBalanced opens a stream via the balancer using routingHost (for example a
// TUN sniffed TLS SNI, HTTP Host, or DNS-learned domain) for site hashing and
// balance.pin matching while keeping wireDst intact as the actual exit target.
func (r *Runtime) OpenBalanced(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error) {
	if r == nil || r.Balancer == nil {
		return nil, "", "", fmt.Errorf("core: runtime balancer is nil")
	}
	routeHost := normalizeMatchHost(routingHost)
	if routeHost == "" || strings.EqualFold(routeHost, strings.TrimSpace(wireDst.Host)) {
		return r.OpenWithServer(wireDst, first)
	}
	slot := uint16(r.wireSeq.Add(1) % wireOverrideRingSize)
	r.wireMu.Lock()
	r.wireOverrides[slot] = wireDst
	r.wireValid[slot] = true
	r.wireMu.Unlock()

	routeAddr := mux.Addr{
		ATYP: wireOverrideATYP,
		Host: routeHost,
		Port: slot,
	}
	st, err := r.Balancer.Open(routeAddr, first)
	if err != nil {
		return nil, "", "", err
	}
	name, reason := r.ResolveStreamServer(st, routeHost)
	return st, name, reason, nil
}

func (r *Runtime) resolveWireAddr(a mux.Addr) mux.Addr {
	if r == nil || a.ATYP != wireOverrideATYP {
		return a
	}
	slot := int(a.Port)
	if slot < 0 || slot >= wireOverrideRingSize {
		return a
	}
	r.wireMu.RLock()
	ok := r.wireValid[slot]
	orig := r.wireOverrides[slot]
	r.wireMu.RUnlock()
	if ok {
		return orig
	}
	return a
}

// DirectUDPStats returns monotonic direct-UDP wire bytes for server index i.
func (r *Runtime) DirectUDPStats(index int) (tx, rx int64) {
	if r == nil || index < 0 || index >= len(r.udpTrackers) {
		return 0, 0
	}
	return r.udpTrackers[index].totals()
}

// ResetConnections resets pooled transport connections and backoff state across
// all servers (for example after system wake from sleep or a network switch).
func (r *Runtime) ResetConnections() {
	if r == nil {
		return
	}
	for _, tc := range r.Clients {
		if tc != nil {
			tc.ResetConnections()
		}
	}
}

// BypassIPs collects unique server/entry IP literals and currently resolved
// remote transport IPs so a Kill Switch firewall can keep VPN servers reachable.
func (r *Runtime) BypassIPs() []netip.Addr {
	if r == nil {
		return nil
	}
	seen := make(map[netip.Addr]struct{})
	var out []netip.Addr
	addIP := func(ip netip.Addr) {
		if !ip.IsValid() {
			return
		}
		ip = ip.Unmap()
		if _, ok := seen[ip]; !ok {
			seen[ip] = struct{}{}
			out = append(out, ip)
		}
	}
	addHostPort := func(hp string) {
		host, _, err := net.SplitHostPort(hp)
		if err != nil {
			host = hp
		}
		host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
		if ip, err := netip.ParseAddr(host); err == nil {
			addIP(ip)
		}
	}
	for _, s := range r.Servers {
		addHostPort(s.Server)
		for _, via := range s.Via {
			addHostPort(via)
		}
	}
	for _, tc := range r.Clients {
		if tc == nil {
			continue
		}
		for _, ip := range tc.ResolvedRemoteIPs() {
			addIP(ip)
		}
	}
	return out
}

// Close closes the balancer, all transport clients, and any tracked UDP associations.
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		for _, tr := range r.udpTrackers {
			tr.closeAll()
		}
		if r.Balancer != nil {
			r.Balancer.Close()
		}
	})
}

// serverDisplayName returns a secret-free label for server index i.
func serverDisplayName(s config.Link, idx int) string {
	if s.Name != "" {
		return profiles.SanitizeText(s.Name)
	}
	if s.Server != "" {
		return profiles.SanitizeText(s.Server)
	}
	return fmt.Sprintf("server-%d", idx+1)
}

// udpAssocTracker tracks live *udp.Assoc instances for one server backend and
// banks their final stats when closed so DirectUDP counters remain strictly
// monotonic with zero double-counting.
type udpAssocTracker struct {
	mu        sync.Mutex
	active    map[*udp.Assoc]struct{}
	retiredTx int64
	retiredRx int64
}

func newUDPAssocTracker() *udpAssocTracker {
	return &udpAssocTracker{active: make(map[*udp.Assoc]struct{})}
}

func (t *udpAssocTracker) add(a *udp.Assoc) {
	t.mu.Lock()
	t.active[a] = struct{}{}
	t.mu.Unlock()
}

func (t *udpAssocTracker) retire(a *udp.Assoc) {
	t.mu.Lock()
	if _, ok := t.active[a]; ok {
		st := a.Stats()
		t.retiredTx += st.DirectBytesSent
		t.retiredRx += st.DirectBytesRecv
		delete(t.active, a)
	}
	t.mu.Unlock()
}

func (t *udpAssocTracker) totals() (tx, rx int64) {
	t.mu.Lock()
	tx, rx = t.retiredTx, t.retiredRx
	for a := range t.active {
		st := a.Stats()
		tx += st.DirectBytesSent
		rx += st.DirectBytesRecv
	}
	t.mu.Unlock()
	return tx, rx
}

func (t *udpAssocTracker) closeAll() {
	t.mu.Lock()
	list := make([]*udp.Assoc, 0, len(t.active))
	for a := range t.active {
		list = append(list, a)
	}
	t.mu.Unlock()
	for _, a := range list {
		_ = a.Close()
		t.retire(a)
	}
}

type trackedAssoc struct {
	index   int
	rt      *Runtime
	assoc   *udp.Assoc
	tracker *udpAssocTracker
}

func (ta *trackedAssoc) Send(dst mux.Addr, payload []byte) error {
	if dst.ATYP == udpRouteTagATYP && ta.rt != nil {
		entry, ok := ta.rt.lookupUDPSlot(dst.Port)
		if !ok || entry.assoc == nil {
			return net.ErrClosed
		}
		if err := ta.assoc.Send(entry.wireDst, payload); err != nil {
			return err
		}
		entry.assoc.recordSent(entry.gen, entry.wireDst, ta.rt.ServerName(ta.index))
		return nil
	}
	return ta.assoc.Send(dst, payload)
}

func (ta *trackedAssoc) Lost() <-chan struct{} {
	return ta.assoc.Lost()
}

func (ta *trackedAssoc) Close() error {
	err := ta.assoc.Close()
	ta.tracker.retire(ta.assoc)
	return err
}

// trackedBackend wraps *transport.Client to satisfy balance.Backend and
// balance.ContextBackend while collecting direct-UDP stats and server health.
type trackedBackend struct {
	index        int
	rt           *Runtime
	client       *transport.Client
	udpTracker   *udpAssocTracker
	onActivity   func(index int, ok bool)
	onStream     func(st *mux.Stream, index int)
	resolveWired func(a mux.Addr) mux.Addr
}

func (b *trackedBackend) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if b.resolveWired != nil {
		a = b.resolveWired(a)
	}
	st, err := b.client.Open(a, first)
	if b.onActivity != nil {
		b.onActivity(b.index, err == nil)
	}
	if err == nil && st != nil && b.onStream != nil {
		b.onStream(st, b.index)
	}
	return st, err
}

func (b *trackedBackend) OpenContext(ctx context.Context, a mux.Addr, first []byte) (*mux.Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.resolveWired != nil {
		a = b.resolveWired(a)
	}
	st, err := b.client.OpenContext(ctx, a, first)
	if b.onActivity != nil && ctx.Err() == nil {
		b.onActivity(b.index, err == nil)
	}
	if err == nil && st != nil && b.onStream != nil {
		b.onStream(st, b.index)
	}
	return st, err
}

func (b *trackedBackend) DialUDP(recv func(src mux.Addr, payload []byte), reportLoss bool) (balance.Datagrams, error) {
	a, err := b.client.DialUDP(recv, reportLoss)
	if b.onActivity != nil {
		b.onActivity(b.index, err == nil)
	}
	if err != nil {
		return nil, err
	}
	b.udpTracker.add(a)
	return &trackedAssoc{index: b.index, rt: b.rt, assoc: a, tracker: b.udpTracker}, nil
}

func (b *trackedBackend) Close() {
	b.udpTracker.closeAll()
	b.client.Close()
}
