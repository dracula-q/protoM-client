package core

import (
	"bytes"
	"context"
	"strings"
	"sync"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/internal/diag"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// Probe performs a lightweight reachability check against serverIndex using
// diag.Probe (never heavy transfers) and returns the handshake+check latency.
func Probe(ctx context.Context, cfg *config.Client, serverIndex int, hooks SocketHooks) (ProbeResult, error) {
	if cfg == nil {
		return ProbeResult{}, &CodedError{Code: "invalid_config", Message: "client config is nil"}
	}
	servers, err := cfg.Servers()
	if err != nil {
		return ProbeResult{}, &CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err}
	}
	if serverIndex < 0 || serverIndex >= len(servers) {
		return ProbeResult{}, ErrInvalidServerIndex
	}
	srv := servers[serverIndex]
	name := serverDisplayName(srv, serverIndex)
	cc := BuildClientConfig(srv, cfg, hooks, nil)
	took, err := diag.Probe(ctx, cc)
	if err != nil {
		msg := profiles.RedactError(err)
		return ProbeResult{
			ServerIndex: serverIndex,
			ServerName:  name,
			Reachable:   false,
			Error:       msg,
		}, err
	}
	return ProbeResult{
		ServerIndex: serverIndex,
		ServerName:  name,
		Reachable:   true,
		Latency:     took,
		LatencyMs:   took.Milliseconds(),
	}, nil
}

// Diagnose runs an explicit on-demand full diagnostic check against serverIndex
// using diag.RunContext. All progress lines and report output are redacted.
func Diagnose(ctx context.Context, cfg *config.Client, serverIndex int, hooks SocketHooks, progress func(string)) (DiagnoseResult, error) {
	if cfg == nil {
		return DiagnoseResult{}, &CodedError{Code: "invalid_config", Message: "client config is nil"}
	}
	servers, err := cfg.Servers()
	if err != nil {
		return DiagnoseResult{}, &CodedError{Code: "invalid_config", Message: profiles.RedactError(err), Err: err}
	}
	if serverIndex < 0 || serverIndex >= len(servers) {
		return DiagnoseResult{}, ErrInvalidServerIndex
	}
	srv := servers[serverIndex]
	name := serverDisplayName(srv, serverIndex)
	cc := BuildClientConfig(srv, cfg, hooks, nil)

	var extraSecrets []string
	if cfg.SOCKS5Auth != nil && cfg.SOCKS5Auth.Password != "" {
		extraSecrets = append(extraSecrets, cfg.SOCKS5Auth.Password)
	}
	w := &sanitizingLineWriter{
		secrets:  extraSecrets,
		progress: progress,
	}
	res := diag.RunContext(ctx, diag.Target{Name: name, Cfg: cc}, diag.Options{}, w)
	w.Flush()

	out := DiagnoseResult{
		ServerIndex: serverIndex,
		ServerName:  name,
		Connected:   res.Connected,
		Handshake:   res.Handshake,
		HandshakeMs: res.Handshake.Milliseconds(),
		Cut:         res.Cut,
		CutDownload: res.CutDownload,
		CutUpload:   res.CutUpload,
		Throughput:  res.Throughput,
		UDPDirect:   res.UDPDirect,
		UDPAnswered: res.UDPAnswered,
		UDPSent:     res.UDPSent,
		UDPRTT:      res.UDPRTT,
		Report:      w.String(),
	}
	if ctx.Err() != nil {
		out.Error = profiles.RedactError(ctx.Err())
		return out, ctx.Err()
	}
	return out, nil
}

func sameServerConfig(a, b *config.Client, serverIndex int) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	sa, errA := a.Servers()
	sb, errB := b.Servers()
	if errA != nil || errB != nil || serverIndex < 0 || serverIndex >= len(sa) || len(sa) != len(sb) {
		return false
	}
	return sa[serverIndex].Server == sb[serverIndex].Server &&
		sa[serverIndex].Epoch == sb[serverIndex].Epoch &&
		sa[serverIndex].UserID == sb[serverIndex].UserID
}

func (e *Engine) resolveDiagTarget(cfg *config.Client, serverIndex int) (*config.Client, uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil || !e.active.published || e.active.runtime == nil {
		return cfg, 0
	}
	if cfg == nil {
		return e.active.runtime.Config, e.active.id
	}
	if sameServerConfig(cfg, e.active.runtime.Config, serverIndex) {
		return cfg, e.active.id
	}
	return cfg, 0
}

// Probe runs a lightweight server probe and updates the active session's server
// health snapshot if probing the active session's own config.
func (e *Engine) Probe(ctx context.Context, cfg *config.Client, serverIndex int, hooks SocketHooks) (ProbeResult, error) {
	cfg, sessID := e.resolveDiagTarget(cfg, serverIndex)
	res, err := Probe(ctx, cfg, serverIndex, hooks)
	if sessID != 0 {
		e.recordServerProbe(sessID, serverIndex, res.Reachable, res.LatencyMs)
	}
	return res, err
}

// Diagnose runs an explicit full diagnostic check and updates the active
// session's server health snapshot if diagnosing the active session's own config.
func (e *Engine) Diagnose(ctx context.Context, cfg *config.Client, serverIndex int, hooks SocketHooks, progress func(string)) (DiagnoseResult, error) {
	cfg, sessID := e.resolveDiagTarget(cfg, serverIndex)
	res, err := Diagnose(ctx, cfg, serverIndex, hooks, progress)
	if sessID != 0 && ctx.Err() == nil {
		e.recordServerProbe(sessID, serverIndex, res.Connected, res.HandshakeMs)
	}
	return res, err
}

// sanitizingLineWriter redacts each line written by diag.RunContext before
// buffering it and forwarding it to an optional progress callback.
type sanitizingLineWriter struct {
	mu       sync.Mutex
	secrets  []string
	progress func(string)
	pending  bytes.Buffer
	full     strings.Builder
}

func (w *sanitizingLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending.Write(p)
	for {
		b := w.pending.Bytes()
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			break
		}
		line := string(b[:nl])
		w.pending.Next(nl + 1)
		clean := profiles.SanitizeWithSecrets(line, w.secrets...)
		w.full.WriteString(clean)
		w.full.WriteByte('\n')
		if w.progress != nil {
			w.progress(clean)
		}
	}
	return len(p), nil
}

func (w *sanitizingLineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending.Len() == 0 {
		return
	}
	clean := profiles.SanitizeWithSecrets(w.pending.String(), w.secrets...)
	w.pending.Reset()
	w.full.WriteString(clean)
	if w.progress != nil {
		w.progress(clean)
	}
}

func (w *sanitizingLineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.full.String()
}
