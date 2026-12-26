// Package tunnel bridges raw L3 IP packets from a TUN device into protoM
// multiplexed TCP streams and UDP datagram associations using gVisor's
// userspace TCP/IP netstack.
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/balance"
)

const (
	defaultNICID            tcpip.NICID = 1
	defaultMTU                          = 1400
	defaultChannelQueue                 = 512
	defaultMaxTCPInFlight               = 512
	defaultMaxUDPFlows                  = 512
	defaultUDPIdleTimeout               = 60 * time.Second
	defaultTCPReceiveWindow             = 256 << 10
	defaultTCPCopyBufSize               = 32 << 10
)

// PacketDevice is the L3 packet I/O interface satisfied by platform.TunDevice
// and by in-memory test TUN pairs.
type PacketDevice interface {
	ReadPacket(buf []byte) (int, error)
	WritePacket(pkt []byte) (int, error)
	MTU() int
	Close() error
}

// Dialer is the protoM outbound interface directly satisfied by *balance.Balancer.
type Dialer interface {
	Open(a mux.Addr, first []byte) (*mux.Stream, error)
	DialUDP(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error)
}

// IPv6Policy governs how IPv6 packets arriving on the TUN interface are handled.
type IPv6Policy string

const (
	// IPv6Block (default) registers IPv6 in netstack and cleanly rejects/drops
	// IPv6 packets so IPv6 never silently leaks outside the tunnel.
	IPv6Block IPv6Policy = "block"
	// IPv6Tunnel forwards IPv6 TCP/UDP traffic through the protoM dialer.
	IPv6Tunnel IPv6Policy = "tunnel"
)

// Config configures a userspace TUN Stack.
type Config struct {
	MTU         int
	BlockQUIC   bool
	IPv6Policy  IPv6Policy
	DNSAddr     netip.Addr // optional virtual DNS server IP inside TUN (e.g. 198.18.0.2)
	UpstreamDNS string     // upstream DNS host:port forwarded through protoM (e.g. 1.1.1.1:53)
	// HijackDNS intercepts ALL UDP and TCP port-53 traffic entering the TUN stack
	// regardless of destination IP (except explicitly excluded split-tunnel IPs),
	// resolves it via UpstreamDNS through the tunnel, and replies using the
	// original queried destination IP as source. Enabled by default whenever
	// DNSAddr is configured (unless DisableDNSHijack is true).
	HijackDNS        bool
	DisableDNSHijack bool
	// SplitMatcher optionally routes direct/bypassed destinations via DirectDial/DirectUDP.
	SplitMatcher *SplitMatcher
	// Router optionally evaluates ordered profile routing rules (direct/proxy/server/block).
	// When active, Router takes precedence over SplitMatcher.
	Router *core.Router
	// Connections optionally tracks live and recently closed TUN connections on core.Engine.
	Connections *core.ConnectionTracker
	// OpenServer dials a specific named server for "server:<name>" routing rules.
	OpenServer func(serverName string, a mux.Addr, first []byte) (*mux.Stream, string, error)
	// OpenBalanced opens a balanced TCP stream keeping wireDst as the exit target
	// while using routingHost (SNI/HTTP Host/DNS domain) for site hashing and pins.
	OpenBalanced func(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error)
	// DialUDPServer opens a UDP association strictly on a specific named server
	// for "server:<name>" UDP routing rules.
	DialUDPServer func(serverName string, recv func(src mux.Addr, payload []byte)) (balance.Datagrams, string, error)
	// DialUDPBalanced opens a per-association attributed balanced UDP association
	// bound to the session generation so per-flow outbound attribution never bleeds.
	DialUDPBalanced func(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error)
	// ResolveStreamServer identifies the actual server name and selection reason chosen by Dialer.Open.
	ResolveStreamServer func(st *mux.Stream, host string) (serverName string, reason string)
	// LastUDPServer is deprecated (never used for per-flow attribution).
	LastUDPServer func() string
	// OnRouteError is optionally invoked when a strict routing rule or pinned
	// server fails at runtime (e.g. pinned server outage even with failover=true).
	OnRouteError func(err error)
	// SniffDomain forces TLS ClientHello SNI and HTTP Host sniffing on new TCP flows
	// even when no domain routing rules are active. Sniffing is enabled automatically
	// whenever Router or SplitMatcher contains domain rules.
	SniffDomain bool
	// SniffTimeout bounds how long TCP domain sniffing waits for initial client bytes
	// (default 150ms).
	SniffTimeout time.Duration
	// DirectDial opens a direct outbound TCP connection bypassing the protoM tunnel
	// for split-tunnel direct destinations. Defaults to net.Dialer when nil.
	DirectDial func(ctx context.Context, network, addr string) (net.Conn, error)
	// DirectUDP opens a direct outbound UDP socket bypassing the protoM tunnel
	// for split-tunnel direct UDP flows. Defaults to net.ListenUDP when nil.
	DirectUDP func(ctx context.Context, network, addr string) (*net.UDPConn, error)
	// ProcessResolver optionally resolves a local client socket (network, src, dst)
	// to the owning desktop process executable path or name for per-app routing
	// and live connection attribution.
	ProcessResolver      func(network string, src, dst netip.AddrPort) (string, bool)
	MaxTCPInFlight       int
	MaxUDPFlows          int
	UDPIdleTimeout       time.Duration
	TCPReceiveBufferSize int
	Notice               func(string)
	// OnFatal is invoked asynchronously at most once when the underlying
	// PacketDevice encounters an unexpected fatal error while Close has not
	// been called. Callers may safely invoke Stack.Close from inside OnFatal.
	OnFatal func(error)
}

// Stats captures live counters for a Stack.
type Stats struct {
	ActiveTCP      int64
	ActiveUDP      int64
	BlockedQUIC    int64
	BlockedIPv6    int64
	BlockedRules   int64
	SniffedDomains int64
	DNSQueriesUDP  int64
	DNSQueriesTCP  int64
	DirectTCP      int64
	DirectUDP      int64
	PacketsIn      int64
	PacketsOut     int64
}

// Stack terminates L3 IP packets from a PacketDevice in gVisor netstack and
// bridges TCP streams and UDP flows directly to a protoM Dialer.
type Stack struct {
	dev       PacketDevice
	dialer    Dialer
	cfg       Config
	dns       dnsInterceptor
	dnsCache  *dnsCache
	split     *SplitMatcher
	routerPtr atomic.Pointer[core.Router]
	conns     *core.ConnectionTracker

	netstack *stack.Stack
	linkEP   *channel.Endpoint
	udpMgr   *udpTable

	ctx    context.Context
	cancel context.CancelFunc

	closeMu   sync.Mutex
	closing   bool
	onFatal   func(error)
	fatalErr  error
	fatalSent bool
	closeOnce sync.Once
	wg        sync.WaitGroup

	tcpMu      sync.Mutex
	activeTCPs map[*activeTCP]struct{}

	activeTCP      atomic.Int64
	activeUDP      atomic.Int64
	blockedQUIC    atomic.Int64
	blockedIPv6    atomic.Int64
	blockedRules   atomic.Int64
	sniffedDomains atomic.Int64
	dnsQueriesUDP  atomic.Int64
	dnsQueriesTCP  atomic.Int64
	directTCP      atomic.Int64
	directUDP      atomic.Int64
	packetsIn      atomic.Int64
	packetsOut     atomic.Int64
}

// New builds and starts a userspace TCP/IP stack attached to dev and dialer.
func New(dev PacketDevice, dialer Dialer, cfg Config) (*Stack, error) {
	if dev == nil {
		return nil, errors.New("tunnel: nil PacketDevice")
	}
	if dialer == nil {
		return nil, errors.New("tunnel: nil Dialer")
	}
	if cfg.MTU <= 0 {
		if m := dev.MTU(); m > 0 {
			cfg.MTU = m
		} else {
			cfg.MTU = defaultMTU
		}
	}
	if cfg.IPv6Policy == "" {
		cfg.IPv6Policy = IPv6Block
	}
	switch cfg.IPv6Policy {
	case IPv6Block, IPv6Tunnel:
	default:
		return nil, fmt.Errorf("tunnel: invalid IPv6Policy %q (must be %q or %q)", cfg.IPv6Policy, IPv6Block, IPv6Tunnel)
	}
	if cfg.MaxTCPInFlight <= 0 {
		cfg.MaxTCPInFlight = defaultMaxTCPInFlight
	}
	if cfg.MaxUDPFlows <= 0 {
		cfg.MaxUDPFlows = defaultMaxUDPFlows
	}
	if cfg.UDPIdleTimeout <= 0 {
		cfg.UDPIdleTimeout = defaultUDPIdleTimeout
	}
	if cfg.TCPReceiveBufferSize <= 0 {
		cfg.TCPReceiveBufferSize = defaultTCPReceiveWindow
	}

	if cfg.SplitMatcher != nil {
		if err := cfg.SplitMatcher.Validate(); err != nil {
			return nil, err
		}
	}

	dns, err := newDNSInterceptor(cfg.DNSAddr, cfg.UpstreamDNS, cfg.HijackDNS, cfg.DisableDNSHijack)
	if err != nil {
		return nil, err
	}

	s := stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol,
			ipv6.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol,
			udp.NewProtocol,
			icmp.NewProtocol4,
			icmp.NewProtocol6,
		},
	})

	// Configure TCP tuning (SACK + bounded receive/send buffers).
	sack := tcpip.TCPSACKEnabled(true)
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	rcvRange := tcpip.TCPReceiveBufferSizeRangeOption{
		Min:     4 << 10,
		Default: cfg.TCPReceiveBufferSize,
		Max:     4 << 20,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &rcvRange)
	sndRange := tcpip.TCPSendBufferSizeRangeOption{
		Min:     4 << 10,
		Default: cfg.TCPReceiveBufferSize,
		Max:     4 << 20,
	}
	_ = s.SetTransportProtocolOption(tcp.ProtocolNumber, &sndRange)

	linkEP := channel.New(defaultChannelQueue, uint32(cfg.MTU), "")
	if tcperr := s.CreateNIC(defaultNICID, linkEP); tcperr != nil {
		s.Close()
		linkEP.Close()
		return nil, fmt.Errorf("tunnel: CreateNIC: %s", tcperr)
	}
	// Promiscuous + spoofing allow the userspace stack to accept packets for
	// any destination IP and emit replies with the original target IP as source.
	if tcperr := s.SetPromiscuousMode(defaultNICID, true); tcperr != nil {
		s.Close()
		linkEP.Close()
		return nil, fmt.Errorf("tunnel: SetPromiscuousMode: %s", tcperr)
	}
	if tcperr := s.SetSpoofing(defaultNICID, true); tcperr != nil {
		s.Close()
		linkEP.Close()
		return nil, fmt.Errorf("tunnel: SetSpoofing: %s", tcperr)
	}
	s.SetRouteTable([]tcpip.Route{
		{Destination: netip.MustParsePrefix("0.0.0.0/0"), NIC: defaultNICID},
		{Destination: netip.MustParsePrefix("::/0"), NIC: defaultNICID},
	})

	ctx, cancel := context.WithCancel(context.Background())
	st := &Stack{
		dev:        dev,
		dialer:     dialer,
		cfg:        cfg,
		dns:        dns,
		dnsCache:   newDNSCache(),
		split:      cfg.SplitMatcher,
		conns:      cfg.Connections,
		netstack:   s,
		linkEP:     linkEP,
		ctx:        ctx,
		cancel:     cancel,
		onFatal:    cfg.OnFatal,
		activeTCPs: make(map[*activeTCP]struct{}),
	}
	st.routerPtr.Store(cfg.Router)
	st.udpMgr = newUDPTable(st)

	tcpFwd := tcp.NewForwarder(s, cfg.TCPReceiveBufferSize, cfg.MaxTCPInFlight, st.handleTCP)
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)

	udpFwd := udp.NewForwarder(s, st.handleUDP)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)

	st.wg.Add(3)
	go st.readLoop()
	go st.writeLoop()
	go st.udpMgr.reapLoop()

	return st, nil
}

// Stats returns a snapshot of tunnel stack counters.
func (st *Stack) Stats() Stats {
	return Stats{
		ActiveTCP:      st.activeTCP.Load(),
		ActiveUDP:      st.activeUDP.Load(),
		BlockedQUIC:    st.blockedQUIC.Load(),
		BlockedIPv6:    st.blockedIPv6.Load(),
		BlockedRules:   st.blockedRules.Load(),
		SniffedDomains: st.sniffedDomains.Load(),
		DNSQueriesUDP:  st.dnsQueriesUDP.Load(),
		DNSQueriesTCP:  st.dnsQueriesTCP.Load(),
		DirectTCP:      st.directTCP.Load(),
		DirectUDP:      st.directUDP.Load(),
		PacketsIn:      st.packetsIn.Load(),
		PacketsOut:     st.packetsOut.Load(),
	}
}

// DNSCacheLookup returns the most recently cached non-expired domain name for ip.
func (st *Stack) DNSCacheLookup(ip netip.Addr) (string, bool) {
	if st == nil || st.dnsCache == nil {
		return "", false
	}
	return st.dnsCache.Lookup(ip)
}

// SetRouter atomically swaps the live Router used for new TCP/UDP flows in the TUN
// stack while preserving active DNS cache entries and keeping existing flows on their
// original route (R1).
func (st *Stack) SetRouter(r *core.Router) {
	if st == nil {
		return
	}
	old := st.routerPtr.Load()
	if r != nil && old != nil {
		r.CopyDNSCacheFrom(old)
	}
	st.routerPtr.Store(r)
}

func (st *Stack) activeRouter() *core.Router {
	if st == nil {
		return nil
	}
	return st.routerPtr.Load()
}

// ResetDNSCache clears all DNS-learned IP -> domain mappings in the TUN stack
// and attached Router (e.g. after a network switch).
func (st *Stack) ResetDNSCache() {
	if st == nil {
		return
	}
	if st.dnsCache != nil {
		st.dnsCache.Clear()
	}
	if r := st.activeRouter(); r != nil {
		r.ClearDNSCache()
	}
}

// Close shuts down the TUN device, cancels all active TCP streams and UDP
// associations, closes gVisor netstack, and waits for all background goroutines
// to exit cleanly.
func (st *Stack) Close() error {
	var devErr error
	st.closeOnce.Do(func() {
		st.closeMu.Lock()
		st.closing = true
		st.closeMu.Unlock()

		st.cancel()
		st.udpMgr.closeAll()
		st.abortAllTCP()
		st.linkEP.Close()
		devErr = st.dev.Close()
		st.netstack.Close()
		st.netstack.Wait()
		st.wg.Wait()
	})
	return devErr
}

func (st *Stack) enterHandler() bool {
	st.closeMu.Lock()
	defer st.closeMu.Unlock()
	if st.closing {
		return false
	}
	st.wg.Add(1)
	return true
}

// SetOnFatal registers a callback invoked asynchronously at most once when the
// underlying PacketDevice fails unexpectedly while Close has not been called.
// If an unexpected fatal device error already occurred before SetOnFatal was
// called, fn is invoked asynchronously immediately.
func (st *Stack) SetOnFatal(fn func(error)) {
	if st == nil {
		return
	}
	st.closeMu.Lock()
	if st.closing {
		st.closeMu.Unlock()
		return
	}
	st.onFatal = fn
	var fireErr error
	if fn != nil && st.fatalErr != nil && !st.fatalSent {
		st.fatalSent = true
		fireErr = st.fatalErr
	}
	st.closeMu.Unlock()

	if fireErr != nil {
		go fn(fireErr)
	}
}

func (st *Stack) reportFatal(err error) {
	if err == nil {
		err = errors.New("tunnel: device closed unexpectedly")
	}
	st.closeMu.Lock()
	if st.closing {
		st.closeMu.Unlock()
		return
	}
	if st.fatalErr == nil {
		st.fatalErr = err
	}
	var fn func(error)
	if !st.fatalSent && st.onFatal != nil {
		st.fatalSent = true
		fn = st.onFatal
	}
	st.closeMu.Unlock()

	if fn != nil {
		go fn(err)
	}
}

func isFatalWriteErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, os.ErrClosed) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	return isFatalWriteErrno(err)
}

func (st *Stack) readLoop() {
	defer st.wg.Done()
	// Allocate room for jumbo/max IP packets cleanly above MTU.
	bufSize := max(st.cfg.MTU+256, 65536)
	buf := make([]byte, bufSize)
	for {
		n, err := st.dev.ReadPacket(buf)
		if err != nil {
			st.reportFatal(fmt.Errorf("tunnel: device read: %w", err))
			return
		}
		if n < 1 {
			continue
		}
		pktBytes := buf[:n]
		ver := header.IPVersion(pktBytes)
		var proto tcpip.NetworkProtocolNumber
		switch ver {
		case header.IPv4Version:
			if n < header.IPv4MinimumSize {
				continue
			}
			proto = header.IPv4ProtocolNumber
		case header.IPv6Version:
			if n < header.IPv6MinimumSize {
				continue
			}
			proto = header.IPv6ProtocolNumber
		default:
			continue
		}

		// Copy packet bytes into an owned gVisor PacketBuffer before reusing buf.
		payload := make([]byte, n)
		copy(payload, pktBytes)
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(payload),
		})
		st.packetsIn.Add(1)
		st.linkEP.InjectInbound(proto, pkt)
		pkt.DecRef()
	}
}

func (st *Stack) writeLoop() {
	defer st.wg.Done()
	outBuf := make([]byte, 0, max(st.cfg.MTU+256, 4096))
	for {
		pkt := st.linkEP.ReadContext(st.ctx)
		if pkt == nil {
			return
		}
		outBuf = outBuf[:0]
		for _, slice := range pkt.AsSlices() {
			outBuf = append(outBuf, slice...)
		}
		pkt.DecRef()
		if len(outBuf) == 0 {
			continue
		}
		if _, err := st.dev.WritePacket(outBuf); err != nil {
			select {
			case <-st.ctx.Done():
				return
			default:
			}
			if isFatalWriteErr(err) {
				st.reportFatal(fmt.Errorf("tunnel: device write: %w", err))
				return
			}
			continue
		}
		st.packetsOut.Add(1)
	}
}
