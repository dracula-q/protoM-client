// Package core provides the reusable, headless protoM client engine, factory,
// profile validation, and diagnostics used by CLI, desktop, and mobile clients.
//
// core has no global session state, installs no signal handlers, never calls
// os.Exit or log.Fatal, and depends on platform/TUN layers only through
// dependency-inversion interfaces.
package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	mux "github.com/dracula-q/protoM/apis/stream"
	"github.com/dracula-q/protoM-client/internal/balance"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// EventVersion is the schema version carried by every Event emitted by Engine.
const EventVersion = 1

// Mode selects how local traffic enters the protoM session.
type Mode string

const (
	ModeLocal       Mode = "local"
	ModeSystemProxy Mode = "system-proxy"
	ModeTUN         Mode = "tun"
)

// State represents the serialized lifecycle state of an Engine session.
type State string

const (
	StateIdle     State = "idle"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateFailed   State = "failed"
)

// ServerHealth separates local listener readiness from remote server reachability.
type ServerHealth string

const (
	ServerUnknown  ServerHealth = "unknown"
	ServerOK       ServerHealth = "ok"
	ServerDegraded ServerHealth = "degraded"
	ServerFailed   ServerHealth = "failed"
)

// CodedError is a structured error with a stable machine-readable code.
type CodedError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Err     error  `json:"-"`
}

func (e *CodedError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *CodedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

var (
	// ErrBusy is returned when Start is called while a session is already active or transitioning.
	ErrBusy = &CodedError{Code: "busy", Message: "engine is already starting, running, or stopping"}

	// ErrInvalidMode is returned when StartRequest.Mode is unsupported.
	ErrInvalidMode = &CodedError{Code: "invalid_mode", Message: "mode must be local, system-proxy, or tun"}

	// ErrMissingHook is returned when a mode requires a platform/TUN hook that was not supplied.
	ErrMissingHook = &CodedError{Code: "missing_hook", Message: "required platform or TUN hook is not configured"}

	// ErrInvalidServerIndex is returned when Probe or Diagnose receives an out-of-range server index.
	ErrInvalidServerIndex = &CodedError{Code: "invalid_server", Message: "server index out of range"}
)

// RestoreError is returned by Stop when restoring OS proxy settings or tearing
// down a TUN interface fails. Listeners and transport connections are still
// closed, and RecoveryPending indicates the caller should retry restoration.
type RestoreError struct {
	Component       string `json:"component"`
	RecoveryPending bool   `json:"recovery_pending"`
	Message         string `json:"message"`
	Err             error  `json:"-"`
}

func (e *RestoreError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("restore %s failed (recovery_pending=%t): %s", e.Component, e.RecoveryPending, e.Message)
}

func (e *RestoreError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// SocketHooks injects platform-specific outbound socket and resolver hooks
// (for example, Android VpnService.protect(fd) or TUN bypass routing).
type SocketHooks struct {
	DialContext      func(ctx context.Context, network, addr string) (net.Conn, error)
	ListenUDP        func(ctx context.Context, network, addr string) (*net.UDPConn, error)
	ResolveIP        func(ctx context.Context, host string) (net.IP, error)
	ResolveIPs       func(ctx context.Context, host string) ([]net.IP, error)
	OnServerUDPPorts func(host string, lo, hi uint16)
}

// SystemProxyHook abstracts OS system proxy configuration for ModeSystemProxy.
type SystemProxyHook interface {
	Apply(ctx context.Context, httpAddr string, socksAddr string) error
	Restore(ctx context.Context) error
}

// KillSwitchHook abstracts OS firewall / packet-filter blocking to prevent
// traffic leaks when a VPN session drops unexpectedly.
type KillSwitchHook interface {
	Engage(bypassIPs []netip.Addr) error
	Disengage() error
}

// TunSession represents an active TUN data plane owned by a running session.
type TunSession interface {
	Close() error
}

// TunStartRequest passes the initialized protoM balancer and hooks to a TunHook.
type TunStartRequest struct {
	Config      *config.Client
	Servers     []config.Link
	Balancer    *balance.Balancer
	OnPayload   func(tx, rx int64)
	OnServerErr func(err error)
	// OnFatal is invoked asynchronously if the TUN device fails unexpectedly
	// (e.g. EOF or closed descriptor) while the session is active.
	OnFatal func(err error)
	// SplitTunnel and SplitMatcher pass validated split-tunnel rules into TUN mode.
	SplitTunnel  SplitTunnelConfig
	SplitMatcher *SplitMatcher
	// Router passes compiled ordered profile routing rules (optional; supersedes SplitMatcher when active).
	Router *Router
	// Connections tracks live and recently closed TUN connections on the Engine.
	Connections *ConnectionTracker
	// OpenServer dials a specific named server for "server:<name>" routing rules.
	OpenServer func(serverName string, a mux.Addr, first []byte) (*mux.Stream, string, error)
	// OpenBalanced opens a balanced TCP stream keeping wireDst as the exit target
	// while using routingHost (SNI/HTTP Host/DNS domain) for site hashing and pins.
	OpenBalanced func(wireDst mux.Addr, routingHost string, first []byte) (*mux.Stream, string, string, error)
	// DialUDPServer opens a UDP association strictly on a specific named server
	// for "server:<name>" UDP routing rules.
	DialUDPServer func(serverName string, recv func(src mux.Addr, payload []byte)) (balance.Datagrams, string, error)
	// DialUDPBalanced opens a per-association attributed balanced UDP association
	// bound to this session generation so per-flow outbound server selection never
	// bleeds across independent UDP flows or sockets.
	DialUDPBalanced func(recv func(src mux.Addr, payload []byte)) (balance.Datagrams, error)
	// ResolveStreamServer identifies the actual server name and reason ("pin" or "profile default")
	// chosen by Balancer.Open for st.
	ResolveStreamServer func(st *mux.Stream, host string) (serverName string, reason string)
	// LastUDPServer is deprecated and returns "" (retained only for API compatibility;
	// use DialUDPBalanced for per-flow UDP attribution).
	LastUDPServer func() string
	// DirectDial and DirectUDP dial split-tunnel direct traffic outside the TUN interface.
	DirectDial func(ctx context.Context, network, addr string) (net.Conn, error)
	DirectUDP  func(ctx context.Context, network, addr string) (*net.UDPConn, error)
	// HijackDNS enables port-53 DNS hijacking in the TUN stack (true by default in TUN mode).
	HijackDNS bool
	// KillSwitch indicates whether the session has Kill Switch armed (used by
	// privileged TUN helpers to engage Kill Switch immediately on unexpected
	// client death before tearing down TUN routes).
	KillSwitch bool
	// ProcessResolver optionally resolves a local socket (network, src, dst) to
	// the owning desktop process executable path or name for per-app routing and
	// connection attribution in TUN mode.
	ProcessResolver func(network string, src, dst netip.AddrPort) (string, bool)
}

// TunHook abstracts OS TUN creation and packet stack startup for ModeTUN.
type TunHook interface {
	Start(ctx context.Context, req TunStartRequest) (TunSession, error)
}

// StartRequest describes all inputs required to start an Engine session.
type StartRequest struct {
	Mode        Mode
	ProfileID   string
	ProfileName string
	Config      *config.Client

	// HTTPAddr optionally overrides Config.HTTP when starting a session.
	// In ModeSystemProxy, if both Config.HTTP and HTTPAddr are empty, the engine
	// binds an ephemeral loopback HTTP listener ("127.0.0.1:0") before applying
	// OS system proxy settings.
	HTTPAddr string

	// SkipLocalListeners skips binding SOCKS5/HTTP listeners in ModeTUN.
	SkipLocalListeners bool

	// AllowExternalListen permits non-loopback SOCKS5/HTTP listen addresses.
	AllowExternalListen bool

	// Hooks injects outbound socket/resolver hooks (optional).
	Hooks SocketHooks

	// SystemProxy is required for ModeSystemProxy.
	SystemProxy SystemProxyHook

	// TunHook is required for ModeTUN.
	TunHook TunHook

	// Notice receives sanitized operational notices (optional).
	Notice func(string)

	// ConnectTimeout optionally overrides the transport handshake/dial timeout.
	ConnectTimeout time.Duration

	// SplitTunnel configures optional domain, CIDR, and per-app split tunneling.
	SplitTunnel SplitTunnelConfig

	// Routing configures optional ordered profile routing rules, rule sets,
	// and default outbound policy. When non-nil, Routing takes precedence over
	// SplitTunnel while preserving full backward compatibility when nil.
	Routing *RoutingConfig

	// DisableDNSHijack disables default port-53 DNS hijacking in ModeTUN.
	DisableDNSHijack bool

	// KillSwitch enables automatic kill-switch engagement on unexpected session failure.
	KillSwitch bool

	// KillSwitchHook implements OS-level traffic blocking when KillSwitch is enabled.
	KillSwitchHook KillSwitchHook

	// ProcessResolver optionally resolves a local socket (network, src, dst) to
	// the owning desktop process executable path or name for per-app routing and
	// connection attribution across Local, System Proxy, and TUN modes.
	// When nil on desktop (Linux/Windows), Engine defaults to platform.ResolveSocketProcess.
	ProcessResolver func(network string, src, dst netip.AddrPort) (string, bool)
}

// Counters reports traffic and pool metrics for the current or last session.
// PayloadTxBytes/PayloadRxBytes track application payload bytes cleanly separate
// from TransportTxBytes/TransportRxBytes (encrypted TCP wire bytes, monotonic
// across rotations) and DirectUDPTxBytes/DirectUDPRxBytes (direct UDP wire bytes).
type Counters struct {
	PayloadTxBytes   int64 `json:"payload_tx_bytes"`
	PayloadRxBytes   int64 `json:"payload_rx_bytes"`
	TransportTxBytes int64 `json:"transport_tx_bytes"`
	TransportRxBytes int64 `json:"transport_rx_bytes"`
	DirectUDPTxBytes int64 `json:"direct_udp_tx_bytes"`
	DirectUDPRxBytes int64 `json:"direct_udp_rx_bytes"`
	PoolConns        int   `json:"pool_conns"`
	ActiveStreams    int   `json:"active_streams"`
	CutoffLimit      int   `json:"cutoff_limit"`
	Failures         int   `json:"failures"`
	Cooling          int   `json:"cooling"`
}

// ServerSnapshot holds per-server health and transport statistics.
type ServerSnapshot struct {
	Index            int          `json:"index"`
	Name             string       `json:"name"`
	Address          string       `json:"address"`
	State            ServerHealth `json:"state"`
	LatencyMs        int64        `json:"latency_ms,omitempty"`
	LastLatencyAt    time.Time    `json:"last_latency_at,omitempty"`
	PoolConns        int          `json:"pool_conns"`
	ActiveStreams    int          `json:"active_streams"`
	CutoffLimit      int          `json:"cutoff_limit"`
	Failures         int          `json:"failures"`
	Cooling          bool         `json:"cooling"`
	TransportTxBytes int64        `json:"transport_tx_bytes"`
	TransportRxBytes int64        `json:"transport_rx_bytes"`
	DirectUDPTxBytes int64        `json:"direct_udp_tx_bytes"`
	DirectUDPRxBytes int64        `json:"direct_udp_rx_bytes"`
}

// RoutingApplyStatus reports the explicit lifecycle state of profile routing changes (R1).
type RoutingApplyStatus string

const (
	// RoutingStatusSaved indicates changes were persisted while idle or for a non-active profile.
	RoutingStatusSaved RoutingApplyStatus = "saved"
	// RoutingStatusPendingApply indicates changes were saved for the active profile but require reconnect or core confirmation.
	RoutingStatusPendingApply RoutingApplyStatus = "pending_apply"
	// RoutingStatusActive indicates core confirmed the updated routing policy is live for new flows.
	RoutingStatusActive RoutingApplyStatus = "active"
)

// RoutingReloadResult reports the confirmed outcome of Engine.ReloadRouting (R1).
type RoutingReloadResult struct {
	Applied        bool               `json:"applied"`
	Status         RoutingApplyStatus `json:"status"`
	PolicyRevision uint64             `json:"policy_revision"`
	NeedsReconnect bool               `json:"needs_reconnect,omitempty"`
	Reason         string             `json:"reason,omitempty"`
}

// Snapshot is a consistent, secret-free point-in-time view of Engine state.
type Snapshot struct {
	SessionID        uint64             `json:"session_id"`
	State            State              `json:"state"`
	Mode             Mode               `json:"mode,omitempty"`
	ProfileID        string             `json:"profile_id,omitempty"`
	ProfileName      string             `json:"profile_name,omitempty"`
	SOCKS5Addr       string             `json:"socks5_addr,omitempty"`
	HTTPAddr         string             `json:"http_addr,omitempty"`
	ServerState      ServerHealth       `json:"server_state"`
	LastError        string             `json:"last_error,omitempty"`
	StartedAt        time.Time          `json:"started_at,omitempty"`
	UptimeSec        int64              `json:"uptime_sec"`
	KillSwitchActive bool               `json:"kill_switch_active"`
	PolicyRevision   uint64             `json:"policy_revision,omitempty"`
	RoutingStatus    RoutingApplyStatus `json:"routing_status,omitempty"`
	Counters         Counters           `json:"counters"`
	Servers          []ServerSnapshot   `json:"servers,omitempty"`
}

// Event is a versioned state/health notification delivered by Subscribe.
type Event struct {
	Version          int          `json:"version"`
	SessionID        uint64       `json:"session"`
	State            State        `json:"state"`
	ServerState      ServerHealth `json:"server"`
	Error            string       `json:"error,omitempty"`
	KillSwitchActive bool         `json:"kill_switch_active"`
	Notice           string       `json:"notice,omitempty"`
}

// ValidateOptions configures in-memory profile validation.
type ValidateOptions struct {
	Name                string
	DefaultSOCKS5       string
	AllowEmptySOCKS5    bool
	AllowExternalListen bool
}

// ValidationSummary summarizes a valid profile without exposing any secret fields.
type ValidationSummary struct {
	Name        string   `json:"name,omitempty"`
	Format      string   `json:"format,omitempty"`
	ServerCount int      `json:"server_count"`
	ServerNames []string `json:"server_names,omitempty"`
	SOCKS5      string   `json:"socks5,omitempty"`
	HTTP        string   `json:"http,omitempty"`
	HasAuth     bool     `json:"has_auth"`
	BalanceMode string   `json:"balance_mode,omitempty"`
	BlockQUIC   bool     `json:"block_quic"`
	DisableUDP  bool     `json:"disable_udp"`
}

// ValidationResult is the structured, secret-redacted outcome of Validate.
type ValidationResult struct {
	Valid   bool              `json:"valid"`
	Code    string            `json:"code,omitempty"`
	Field   string            `json:"field,omitempty"`
	Message string            `json:"message,omitempty"`
	Summary ValidationSummary `json:"summary,omitempty"`
}

// ProbeResult is the outcome of a lightweight server reachability check.
type ProbeResult struct {
	ServerIndex int           `json:"server_index"`
	ServerName  string        `json:"server_name"`
	Reachable   bool          `json:"reachable"`
	Latency     time.Duration `json:"latency_ns"`
	LatencyMs   int64         `json:"latency_ms"`
	Error       string        `json:"error,omitempty"`
}

// DiagnoseResult is the outcome of an explicit full diagnostic run.
type DiagnoseResult struct {
	ServerIndex int           `json:"server_index"`
	ServerName  string        `json:"server_name"`
	Connected   bool          `json:"connected"`
	Handshake   time.Duration `json:"handshake_ns"`
	HandshakeMs int64         `json:"handshake_ms"`
	Cut         bool          `json:"cut"`
	CutDownload int64         `json:"cut_download"`
	CutUpload   int64         `json:"cut_upload"`
	Throughput  float64       `json:"throughput_mib_s"`
	UDPDirect   bool          `json:"udp_direct"`
	UDPAnswered int           `json:"udp_answered"`
	UDPSent     int           `json:"udp_sent"`
	UDPRTT      time.Duration `json:"udp_rtt_ns"`
	Report      string        `json:"report"`
	Error       string        `json:"error,omitempty"`
}

func redactErr(err error) string {
	return profiles.RedactError(err)
}

func isValidMode(m Mode) bool {
	return m == ModeLocal || m == ModeSystemProxy || m == ModeTUN
}

func wrapRestoreErr(component string, err error) *RestoreError {
	if err == nil {
		return nil
	}
	var re *RestoreError
	if errors.As(err, &re) {
		return re
	}
	return &RestoreError{
		Component:       component,
		RecoveryPending: true,
		Message:         profiles.RedactError(err),
		Err:             err,
	}
}
