// Package balance spreads a client's traffic across its protoM servers.
//
// Modes:
//
//   - single: every connection goes to the first server in the configured order;
//     the next one is used only when it fails.
//   - site (default): each site always goes to the same active server, so a site
//     sees one stable IP while the client as a whole uses several. Binding uses
//     rendezvous hashing, so when a server fails only its sites move.
//   - random: each new stream goes to any active server.
//
// Active limits how many servers are used at once; the rest wait as spares. With
// failover on (the default), a server that cannot be used is skipped for a while,
// its pause growing on repeated failures, and traffic moves on. A server that is
// merely slow to answer does not hold a stream up: after HedgeDelay the next one
// is tried in parallel and the first answer wins. A datagram association whose
// server stops answering is reopened on another server. With failover off, a
// stream fails instead of moving, and datagrams stay on the same server.
//
// Pins override all of this: a pinned site goes only through its server, and if
// that server cannot be used, the connection fails. This holds for streams and
// for datagrams.
package balance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	transport "github.com/dracula-q/protoM/apis/client"
	mux "github.com/dracula-q/protoM/apis/stream"
)

// Mode selects how streams spread over the servers.
type Mode string

const (
	ModeSingle Mode = "single"
	ModeSite   Mode = "site"
	ModeRandom Mode = "random"
)

const (
	cooldownBase = 15 * time.Second
	cooldownMax  = 10 * time.Minute

	// A server whose UDP association failed is not retried for this long, so
	// a dead server does not cost a connection attempt per datagram.
	udpRetry = 5 * time.Second

	// DefaultHedgeDelay is how long a stream waits for a server before the
	// next one is tried in parallel.
	DefaultHedgeDelay = 3 * time.Second
)

// Datagrams is one datagram association.
type Datagrams interface {
	Send(dst mux.Addr, payload []byte) error
	Close() error
	// Lost is closed when an association opened with reportLoss has lost its
	// server for good.
	Lost() <-chan struct{}
}

// Backend is one server.
type Backend interface {
	// Open opens a stream carrying first, which may be empty. It returns an
	// error only if the server could not be used. A target's refusal comes back
	// through the stream's WaitReady.
	Open(a mux.Addr, first []byte) (*mux.Stream, error)
	DialUDP(recv func(src mux.Addr, payload []byte), reportLoss bool) (Datagrams, error)
	Close()
}

// ContextBackend is optionally implemented by backends that support canceling
// an in-flight Open when hedging selects a faster server.
type ContextBackend interface {
	OpenContext(ctx context.Context, a mux.Addr, first []byte) (*mux.Stream, error)
}

// FromClient adapts a transport client.
func FromClient(c *transport.Client) Backend { return clientBackend{c} }

type clientBackend struct{ *transport.Client }

func (c clientBackend) OpenContext(ctx context.Context, a mux.Addr, first []byte) (*mux.Stream, error) {
	return c.Client.OpenContext(ctx, a, first)
}

func (c clientBackend) DialUDP(recv func(mux.Addr, []byte), reportLoss bool) (Datagrams, error) {
	return c.Client.DialUDP(recv, reportLoss)
}

// ServerStatus describes one backend's health in the balancer.
type ServerStatus struct {
	Index    int
	Failures int
	Cooling  bool
}

// Status returns a snapshot of every backend's failure/cooldown state.
func (b *Balancer) Status() []ServerStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	out := make([]ServerStatus, len(b.servers))
	for i, s := range b.servers {
		out[i] = ServerStatus{
			Index:    s.id,
			Failures: s.failures,
			Cooling:  s.downTill.After(now),
		}
	}
	return out
}

// Options configures a balancer.
type Options struct {
	Mode       Mode
	Active     int            // servers in use at once; 0 or too large means all
	NoFailover bool           // fail a stream instead of moving it to another server
	Pins       map[string]int // site (domain or IP) -> index of its only server
	// HedgeDelay is how long to wait for a server before trying the next one
	// in parallel (default DefaultHedgeDelay).
	HedgeDelay time.Duration
}

// ErrNoServers is returned when there is nothing to connect to.
var ErrNoServers = errors.New("balance: no servers configured")

// Balancer routes streams and datagrams to backends.
//
// Lock order: Balancer.mu is a leaf lock with respect to backends (never hold
// Balancer.mu across Backend.Open, Backend.DialUDP, or Backend.Close).
type Balancer struct {
	opt     Options
	servers []*server // in configured order
	order   []*server // random order: the first Active are active, the rest spares
	pins    map[string]*server
	salt    [16]byte
	now     func() time.Time

	mu sync.Mutex
}

type server struct {
	Backend
	id       int
	failures int
	downTill time.Time
}

// New creates a balancer.
func New(backends []Backend, opt Options) (*Balancer, error) {
	if len(backends) == 0 {
		return nil, ErrNoServers
	}
	switch opt.Mode {
	case "":
		opt.Mode = ModeSite
	case ModeSingle, ModeSite, ModeRandom:
	default:
		return nil, fmt.Errorf("balance: unknown mode %q", opt.Mode)
	}
	if opt.HedgeDelay <= 0 {
		opt.HedgeDelay = DefaultHedgeDelay
	}
	if opt.Active <= 0 || opt.Active > len(backends) {
		opt.Active = len(backends)
	}
	b := &Balancer{opt: opt, now: time.Now, pins: make(map[string]*server)}
	if _, err := rand.Read(b.salt[:]); err != nil {
		return nil, err
	}
	for i, be := range backends {
		b.servers = append(b.servers, &server{Backend: be, id: i})
	}
	for _, p := range randPerm(len(b.servers)) {
		b.order = append(b.order, b.servers[p])
	}
	for site, idx := range opt.Pins {
		if idx < 0 || idx >= len(b.servers) {
			return nil, fmt.Errorf("balance: pin %q points to server %d of %d", site, idx+1, len(b.servers))
		}
		norm := normalizeHost(site)
		if norm == "" {
			return nil, errors.New("balance: pin has an empty site")
		}
		if prev, dup := b.pins[norm]; dup {
			if prev != b.servers[idx] {
				return nil, fmt.Errorf("balance: conflicting pins for %q", norm)
			}
			return nil, fmt.Errorf("balance: duplicate pin for %q", norm)
		}
		b.pins[norm] = b.servers[idx]
	}
	return b, nil
}

func randPerm(n int) []int {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	for i := n - 1; i > 0; i-- {
		var v [8]byte
		rand.Read(v[:])
		j := int(binary.LittleEndian.Uint64(v[:]) % uint64(i+1))
		p[i], p[j] = p[j], p[i]
	}
	return p
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(h)
	trimmed := strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if ip, err := netip.ParseAddr(trimmed); err == nil {
		return ip.Unmap().WithZone("").String()
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

// pinned returns the server a host is pinned to: by the host itself, or by its
// closest pinned parent domain, so pinning a site covers its subdomains.
func (b *Balancer) pinned(host string) *server {
	if len(b.pins) == 0 {
		return nil
	}
	host = normalizeHost(host)
	if s, ok := b.pins[host]; ok {
		return s
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	for {
		_, parent, found := strings.Cut(host, ".")
		if !found {
			return nil
		}
		if s, ok := b.pins[parent]; ok {
			return s
		}
		host = parent
	}
}

// SiteKey reduces a host to what should share a server: the last two labels of
// a domain, or three under short second-level labels such as "co.uk". This is a
// heuristic, not the public suffix list; a wrong guess only means that two sites
// share a server, or that a site spans two. An IP address is its own key.
func SiteKey(host string) string {
	host = normalizeHost(host)
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	labels := strings.Split(host, ".")
	n := 2
	if len(labels) >= 3 && len(labels[len(labels)-2]) <= 3 && len(labels[len(labels)-1]) == 2 {
		n = 3
	}
	if len(labels) <= n {
		return host
	}
	return strings.Join(labels[len(labels)-n:], ".")
}

// candidates returns the servers to try for a host, best first. Without failover
// only the first is tried.
func (b *Balancer) candidates(host string) []*server {
	var ordered []*server
	switch b.opt.Mode {
	case ModeSingle:
		ordered = b.servers
	default:
		ordered = append(b.rank(b.order[:b.opt.Active], host), b.rank(b.order[b.opt.Active:], host)...)
	}
	if b.opt.NoFailover {
		return ordered[:1]
	}
	// Servers that are cooling down go last, but are still tried: giving up on
	// all of them would never recover.
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	var up, down []*server
	for _, s := range ordered {
		if s.downTill.After(now) {
			down = append(down, s)
		} else {
			up = append(up, s)
		}
	}
	return append(up, down...)
}

// rank orders servers for a host: by a hash of its site in site mode, at random
// otherwise.
func (b *Balancer) rank(set []*server, host string) []*server {
	type scored struct {
		s     *server
		score uint64
	}
	var random [8]byte
	rand.Read(random[:])
	out := make([]scored, len(set))
	for i, s := range set {
		k := append([]byte(nil), b.salt[:]...)
		if b.opt.Mode == ModeSite {
			k = append(k, SiteKey(host)...)
		} else {
			k = append(k, random[:]...)
		}
		k = binary.LittleEndian.AppendUint64(k, uint64(s.id))
		sum := sha256.Sum256(k)
		out[i] = scored{s, binary.LittleEndian.Uint64(sum[:])}
	}
	sort.Slice(out, func(x, y int) bool { return out[x].score > out[y].score })
	res := make([]*server, len(out))
	for i, o := range out {
		res[i] = o.s
	}
	return res
}

func (b *Balancer) fail(s *server) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pause := min(cooldownBase<<min(s.failures, 10), cooldownMax)
	s.failures++
	s.downTill = b.now().Add(pause)
}

// suspect moves a server that is slow to answer to the back of the queue for a
// while, without counting a failure: if its answer does come, ok clears this.
func (b *Balancer) suspect(s *server) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now := b.now(); !s.downTill.After(now) {
		s.downTill = now.Add(cooldownBase)
	}
}

func (b *Balancer) ok(s *server) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s.failures, s.downTill = 0, time.Time{}
}

// Open opens a stream carrying first, the application's first data, which may be
// empty. A failure here means no allowed server could be used, not that the
// target refused: that is reported by Stream.WaitReady. Until a server answers,
// nothing has come back from the target, so first may go to several servers: each
// is a separate fresh connection to the target, and only one survives.
//
// Candidates are tried in order. When one fails, the next starts at once; when
// one is merely slow, the next starts after HedgeDelay while the first keeps
// trying, and the first to answer wins. The losers' streams are reset.
func (b *Balancer) Open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if len(first) == 0 || ReplaySafe(first) {
		return b.open(a, first)
	}
	// Data that may act on the target goes only after the server's answer,
	// exactly once.
	st, err := b.open(a, nil)
	if err != nil {
		return nil, err
	}
	if st != nil && st.WaitReady() == nil {
		if _, err := st.Write(first); err != nil {
			st.Reset()
			return nil, err
		}
	}
	return st, nil
}

// ReplaySafe reports whether data can reach a target twice without effect: it
// holds only TLS handshake records (a ClientHello, possibly cut short), which
// do nothing until a handshake completes. Anything else, such as a plain HTTP
// request or TLS early data, may act on the target, so it is sent once.
func ReplaySafe(b []byte) bool {
	if len(b) < 5 {
		return false
	}
	for len(b) > 0 {
		if len(b) < 5 {
			return true // the next record's header is cut short
		}
		if (b[0] != 0x16 && b[0] != 0x14) || b[1] != 0x03 {
			return false
		}
		n := 5 + (int(b[3])<<8 | int(b[4]))
		if n > len(b) {
			return true // the record is cut short
		}
		b = b[n:]
	}
	return true
}

func (b *Balancer) open(a mux.Addr, first []byte) (*mux.Stream, error) {
	if s := b.pinned(a.Host); s != nil {
		st, err := s.Open(a, first)
		if err != nil {
			b.fail(s)
			return nil, fmt.Errorf("pinned server unavailable: %w", err)
		}
		b.ok(s)
		return st, nil
	}
	cands := b.candidates(a.Host)
	if len(cands) == 1 {
		st, err := cands[0].Open(a, first)
		if err != nil {
			b.fail(cands[0])
			return nil, err
		}
		b.ok(cands[0])
		return st, nil
	}

	type result struct {
		st  *mux.Stream
		err error
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan result, len(cands))
	next, pending := 0, 0
	launch := func() bool {
		if next == len(cands) {
			return false
		}
		s := cands[next]
		next++
		pending++
		go func() {
			var st *mux.Stream
			var err error
			if cb, ok := s.Backend.(ContextBackend); ok {
				st, err = cb.OpenContext(ctx, a, first)
			} else {
				st, err = s.Open(a, first)
			}
			if err != nil {
				if ctx.Err() == nil {
					b.fail(s)
				}
			} else {
				b.ok(s)
			}
			results <- result{st, err}
		}()
		return true
	}
	launch()
	hedge := time.NewTimer(b.opt.HedgeDelay)
	defer hedge.Stop()
	var last error
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.err == nil {
				cancel()
				go func(n int) { // reset whatever else still answers
					for ; n > 0; n-- {
						if r := <-results; r.st != nil {
							r.st.Reset()
						}
					}
				}(pending)
				return r.st, nil
			}
			last = r.err
			if launch() {
				hedge.Reset(b.opt.HedgeDelay)
			}
		case <-hedge.C:
			b.suspect(cands[next-1])
			if launch() {
				hedge.Reset(b.opt.HedgeDelay)
			}
		}
	}
	return nil, last
}

func (b *Balancer) dialUDP(candidates []*server, recv func(mux.Addr, []byte)) (Datagrams, *server, error) {
	var last error
	for _, s := range candidates {
		d, err := s.DialUDP(recv, true)
		if err == nil {
			b.ok(s)
			return d, s, nil
		}
		b.fail(s)
		last = err
	}
	return nil, nil, last
}

const (
	// maxQueued bounds the datagrams waiting for one server's association to
	// open; more are dropped, as on any congested path.
	maxQueued = 64
	// maxRoutes bounds the remembered destination-to-server assignments.
	maxRoutes = 4096
)

// DialUDP starts a datagram association. Each destination goes to a server by
// the same rules as streams: a pinned site to its server; otherwise by mode, per
// destination: by site in site mode, at random in random mode, and to the first
// server in single mode. A destination keeps its server for the association's
// life, so the far end sees one address. Each server's association opens on
// first use; datagrams sent meanwhile wait in a short queue.
//
// An association that loses its server is dropped, and its destinations move by
// the same rules on their next datagram: to another server with failover on, or
// back to the same one, once it answers again, with failover off.
//
// One association opens at once, so that a client with no reachable server
// learns it here.
func (b *Balancer) DialUDP(recv func(src mux.Addr, payload []byte)) (Datagrams, error) {
	cands := b.candidates("")
	d, s, err := b.dialUDP(cands, recv)
	if err != nil && len(b.pins) > 0 {
		// If the default candidate(s) failed (e.g. single mode with failover off),
		// still allow UDP ASSOCIATE if a pinned server is reachable.
		tried := make(map[*server]bool, len(cands))
		for _, c := range cands {
			tried[c] = true
		}
		var pinnedCands []*server
		for _, ps := range b.pins {
			if !tried[ps] {
				tried[ps] = true
				pinnedCands = append(pinnedCands, ps)
			}
		}
		if len(pinnedCands) > 0 {
			d, s, err = b.dialUDP(pinnedCands, recv)
		}
	}
	if err != nil {
		return nil, err
	}
	entry := &assocEntry{d: d}
	r := &udpRouter{
		b: b, recv: recv, done: make(chan struct{}),
		assocs:   map[*server]*assocEntry{s: entry},
		opening:  map[*server][]queued{},
		failedAt: map[*server]time.Time{},
		routes:   map[string]*server{},
	}
	r.watch(entry, s)
	return r, nil
}

type queued struct {
	dst     mux.Addr
	payload []byte
}

type assocEntry struct {
	d      Datagrams
	sendMu sync.Mutex
}

func (e *assocEntry) send(dst mux.Addr, payload []byte) error {
	e.sendMu.Lock()
	defer e.sendMu.Unlock()
	return e.d.Send(dst, payload)
}

// udpRouter routes datagrams across multiple per-server associations.
//
// Lock order: udpRouter.mu -> Balancer.mu (never reverse). Never hold
// udpRouter.mu while acquiring assocEntry.sendMu or calling Datagrams.Send/Close.
type udpRouter struct {
	b    *Balancer
	recv func(mux.Addr, []byte)
	done chan struct{}

	mu       sync.Mutex
	closed   bool
	assocs   map[*server]*assocEntry // open associations
	opening  map[*server][]queued    // associations being opened, with waiting datagrams
	failedAt map[*server]time.Time   // last failure, to space out retries
	routes   map[string]*server      // destination -> its server
}

var (
	errClosed      = errors.New("balance: association closed")
	errNoUDPServer = errors.New("balance: no server available for datagrams")
)

// Send routes one datagram. A datagram for a server whose association is still
// opening is queued, and Send returns at once.
func (r *udpRouter) Send(dst mux.Addr, payload []byte) error {
	key := normalizeHost(dst.Host)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errClosed
	}
	if s, ok := r.routes[key]; ok {
		if e := r.assocs[s]; e != nil {
			r.mu.Unlock()
			return e.send(dst, payload)
		}
		if _, ok := r.opening[s]; ok {
			r.enqueueLocked(s, dst, payload)
			r.mu.Unlock()
			return nil
		}
		delete(r.routes, key) // its server was lost: choose again
	}
	// A new destination: choose its server, once.
	pin := r.b.pinned(dst.Host)
	cands := []*server{pin}
	if pin == nil {
		cands = r.b.candidates(dst.Host)
	}
	now := r.b.now()
	for _, s := range cands {
		if e := r.assocs[s]; e != nil {
			r.routeLocked(key, s)
			r.mu.Unlock()
			return e.send(dst, payload)
		}
		if _, ok := r.opening[s]; ok {
			r.routeLocked(key, s)
			r.enqueueLocked(s, dst, payload)
			r.mu.Unlock()
			return nil
		}
		if t, ok := r.failedAt[s]; ok && now.Sub(t) < udpRetry {
			continue
		}
		r.routeLocked(key, s)
		r.opening[s] = nil
		r.enqueueLocked(s, dst, payload)
		r.mu.Unlock()
		go r.open(s)
		return nil
	}
	r.mu.Unlock()
	if pin != nil {
		return errors.New("pinned server unavailable")
	}
	return errNoUDPServer
}

func (r *udpRouter) routeLocked(key string, s *server) {
	if len(r.routes) >= maxRoutes {
		for k := range r.routes { // forget an arbitrary one
			delete(r.routes, k)
			break
		}
	}
	r.routes[key] = s
}

func (r *udpRouter) enqueueLocked(s *server, dst mux.Addr, payload []byte) {
	if q := r.opening[s]; len(q) < maxQueued {
		r.opening[s] = append(q, queued{dst, append([]byte(nil), payload...)})
	}
}

// open opens a server's association and sends what waited for it. If it
// fails, the waiting datagrams are routed again, to another server if allowed.
func (r *udpRouter) open(s *server) {
	d, err := s.DialUDP(r.recv, true)
	if err != nil {
		r.b.fail(s)
	} else {
		r.b.ok(s)
	}
	r.mu.Lock()
	q := r.opening[s]
	delete(r.opening, s)
	if r.closed {
		r.mu.Unlock()
		if d != nil {
			d.Close()
		}
		return
	}
	if err != nil {
		r.failedAt[s] = r.b.now()
		r.forgetLocked(s)
		r.mu.Unlock()
		for _, m := range q {
			r.Send(m.dst, m.payload)
		}
		return
	}
	entry := &assocEntry{d: d}
	// Hold sendMu before publishing so queued datagrams leave in order before
	// any subsequent Send() call can overtake them.
	entry.sendMu.Lock()
	r.assocs[s] = entry
	r.mu.Unlock()
	r.watch(entry, s)
	for _, m := range q {
		entry.d.Send(m.dst, m.payload)
	}
	entry.sendMu.Unlock()
}

// forgetLocked drops the routes to a server, so its destinations choose again.
func (r *udpRouter) forgetLocked(s *server) {
	for k, v := range r.routes {
		if v == s {
			delete(r.routes, k)
		}
	}
}

// watch waits for an association to lose its server.
func (r *udpRouter) watch(e *assocEntry, s *server) {
	go func() {
		select {
		case <-r.done:
			return
		case <-e.d.Lost():
		}
		e.d.Close()
		r.b.fail(s)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed || r.assocs[s] != e {
			return
		}
		delete(r.assocs, s)
		r.failedAt[s] = r.b.now()
		r.forgetLocked(s)
	}()
}

// Lost never fires: the router replaces lost associations itself.
func (r *udpRouter) Lost() <-chan struct{} { return nil }

func (r *udpRouter) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.done)
	assocs := r.assocs
	r.assocs = nil
	r.mu.Unlock()
	for _, e := range assocs {
		e.d.Close()
	}
	return nil
}

// Close closes every backend.
func (b *Balancer) Close() {
	for _, s := range b.servers {
		s.Close()
	}
}
