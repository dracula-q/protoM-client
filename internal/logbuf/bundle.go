package logbuf

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

// BundleSchemaVersion is the schema version emitted in DiagnosticBundle JSON.
const BundleSchemaVersion = 1

// BundleMeta carries non-secret client environment metadata in a diagnostic bundle.
type BundleMeta struct {
	App         string    `json:"app"`
	Version     string    `json:"version"`
	OS          string    `json:"os"`
	Arch        string    `json:"arch"`
	Mode        string    `json:"mode,omitempty"`
	MemoryOnly  bool      `json:"memory_only,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
}

// DiagnosticBundle is the redacted JSON + human-readable diagnostic export payload.
type DiagnosticBundle struct {
	SchemaVersion int           `json:"schema_version"`
	Meta          BundleMeta    `json:"meta"`
	Snapshot      core.Snapshot `json:"snapshot"`
	DiagReport    string        `json:"diag_report,omitempty"`
	Logs          []Entry       `json:"logs"`
	SummaryText   string        `json:"summary_text"`
}

// SanitizeSnapshot returns a deep-copied, secret-free copy of snap suitable
// for diagnostic export (raw server addresses are omitted; strings are scrubbed).
func SanitizeSnapshot(snap core.Snapshot) core.Snapshot {
	out := snap
	out.ProfileID = Sanitize(out.ProfileID)
	out.ProfileName = Sanitize(out.ProfileName)
	out.SOCKS5Addr = Sanitize(out.SOCKS5Addr)
	out.HTTPAddr = Sanitize(out.HTTPAddr)
	out.LastError = Sanitize(out.LastError)
	if len(snap.Servers) > 0 {
		out.Servers = make([]core.ServerSnapshot, len(snap.Servers))
		for i, s := range snap.Servers {
			rawAddr := strings.TrimSpace(s.Address)
			name := strings.TrimSpace(Sanitize(s.Name))
			if looksLikeServerAddr(name, rawAddr) {
				name = fmt.Sprintf("server-%d", s.Index+1)
			}
			s.Name = name
			// Never include raw server IP/host:port in exported diagnostics.
			s.Address = ""
			out.Servers[i] = s
		}
	}
	return out
}

func looksLikeServerAddr(name, rawAddr string) bool {
	if name == "" {
		return false
	}
	if rawAddr != "" && strings.Contains(name, rawAddr) {
		return true
	}
	if _, _, err := net.SplitHostPort(name); err == nil {
		return true
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	if _, err := netip.ParseAddr(trimmed); err == nil {
		return true
	}
	return false
}

// BuildBundle constructs a formatted, strictly redacted JSON diagnostic bundle
// containing environment metadata, sanitized session snapshot, diagnostic report,
// redacted log entries, and a human-readable summary.
func BuildBundle(meta BundleMeta, snapshot core.Snapshot, logs []Entry, diagText string) ([]byte, error) {
	if meta.App == "" {
		meta.App = "protom"
	} else {
		meta.App = Sanitize(meta.App)
	}
	meta.Version = Sanitize(meta.Version)
	if meta.OS == "" {
		meta.OS = runtime.GOOS
	} else {
		meta.OS = Sanitize(meta.OS)
	}
	if meta.Arch == "" {
		meta.Arch = runtime.GOARCH
	} else {
		meta.Arch = Sanitize(meta.Arch)
	}
	meta.Mode = Sanitize(meta.Mode)
	if meta.GeneratedAt.IsZero() {
		meta.GeneratedAt = time.Now().UTC()
	} else {
		meta.GeneratedAt = meta.GeneratedAt.UTC()
	}

	cleanSnap := SanitizeSnapshot(snapshot)
	cleanDiag := strings.TrimSpace(Sanitize(diagText))

	cleanLogs := make([]Entry, len(logs))
	for i, e := range logs {
		cleanLogs[i] = Entry{
			Seq:       e.Seq,
			Time:      e.Time.UTC(),
			Level:     NormalizeLevel(e.Level),
			Component: Sanitize(e.Component),
			Message:   Sanitize(e.Message),
		}
	}

	summary := buildHumanSummary(meta, cleanSnap, cleanLogs, cleanDiag)

	bundle := DiagnosticBundle{
		SchemaVersion: BundleSchemaVersion,
		Meta:          meta,
		Snapshot:      cleanSnap,
		DiagReport:    cleanDiag,
		Logs:          cleanLogs,
		SummaryText:   summary,
	}

	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal diagnostic bundle: %w", err)
	}
	return append(data, '\n'), nil
}

func buildHumanSummary(meta BundleMeta, snap core.Snapshot, logs []Entry, diagText string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "protoM diagnostic bundle (%s)\n", meta.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "app        %s %s (%s/%s)\n", meta.App, meta.Version, meta.OS, meta.Arch)
	if meta.Mode != "" {
		fmt.Fprintf(&b, "mode       %s\n", meta.Mode)
	}
	fmt.Fprintf(&b, "state      %s (session=%d server=%s kill_switch=%t)\n",
		snap.State, snap.SessionID, snap.ServerState, snap.KillSwitchActive)
	if snap.ProfileName != "" {
		fmt.Fprintf(&b, "profile    %s\n", snap.ProfileName)
	}
	if snap.LastError != "" {
		fmt.Fprintf(&b, "last_error %s\n", snap.LastError)
	}
	fmt.Fprintf(&b, "traffic    payload_tx=%d payload_rx=%d wire_tx=%d wire_rx=%d streams=%d pool=%d\n",
		snap.Counters.PayloadTxBytes,
		snap.Counters.PayloadRxBytes,
		snap.Counters.TransportTxBytes+snap.Counters.DirectUDPTxBytes,
		snap.Counters.TransportRxBytes+snap.Counters.DirectUDPRxBytes,
		snap.Counters.ActiveStreams,
		snap.Counters.PoolConns,
	)
	if diagText != "" {
		b.WriteString("\n--- diagnostics ---\n")
		b.WriteString(diagText)
		b.WriteByte('\n')
	}
	if len(logs) > 0 {
		b.WriteString("\n--- logs ---\n")
		b.WriteString(FormatText(logs))
		b.WriteByte('\n')
	}
	return b.String()
}

// WriteBundleFile writes data to a new file named protom-diag-YYYYMMDD-HHMMSS.json
// inside dir with restrictive 0600 permissions, never overwriting an existing file.
func WriteBundleFile(dir string, data []byte) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("diagnostic export directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create export dir: %w", err)
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	for attempt := 0; attempt < 100; attempt++ {
		name := fmt.Sprintf("protom-diag-%s.json", stamp)
		if attempt > 0 {
			name = fmt.Sprintf("protom-diag-%s-%d.json", stamp, attempt)
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", fmt.Errorf("create diagnostic bundle file: %w", err)
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(path)
			return "", fmt.Errorf("write diagnostic bundle: %w", writeErr)
		}
		if closeErr != nil {
			_ = os.Remove(path)
			return "", fmt.Errorf("close diagnostic bundle: %w", closeErr)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(path, 0o600)
		}
		return path, nil
	}
	return "", errors.New("could not allocate unique diagnostic bundle filename")
}
