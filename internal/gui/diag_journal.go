package gui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

// diagStageStatus is the factual state of one full-diagnostics stage.
type diagStageStatus string

const (
	diagStagePending   diagStageStatus = "pending"
	diagStageRunning   diagStageStatus = "running"
	diagStageOK        diagStageStatus = "ok"
	diagStageFailed    diagStageStatus = "failed"
	diagStageSkipped   diagStageStatus = "skipped"
	diagStageCancelled diagStageStatus = "cancelled"
)

// diagStageEntry is one readable journal row (stage, state, duration, result).
type diagStageEntry struct {
	Key        string
	Status     diagStageStatus
	DurationMs int64
	Detail     string
}

// diagOutcome is the overall state of the latest full diagnostic run.
type diagOutcome string

const (
	diagOutcomeRunning   diagOutcome = "running"
	diagOutcomeOK        diagOutcome = "ok"
	diagOutcomeFailed    diagOutcome = "failed"
	diagOutcomeCancelled diagOutcome = "cancelled"
)

var (
	diagIPv4Re     = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	diagIPv6Re     = regexp.MustCompile(`\[[0-9a-fA-F:]+\](?::\d+)?`)
	diagHostPortRe = regexp.MustCompile(`\b[a-zA-Z0-9][a-zA-Z0-9._-]*\.[a-zA-Z]{2,}:\d{1,5}\b`)
)

// redactDiagDetail strips secrets, links, addresses and host:port pairs from a
// diagnostic detail line before it is stored or rendered.
func redactDiagDetail(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = profiles.SanitizeText(s)
	s = diagIPv4Re.ReplaceAllString(s, "[REDACTED]")
	s = diagIPv6Re.ReplaceAllString(s, "[REDACTED]")
	s = diagHostPortRe.ReplaceAllString(s, "[REDACTED]")
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > 260 {
		s = string([]rune(s)[:259]) + "…"
	}
	return s
}

// diagRunTracker records live stage timestamps and sanitized report lines
// during one full diagnostics run.
type diagRunTracker struct {
	start time.Time

	connectStart, connectEnd   time.Time
	transferStart, transferEnd time.Time
	udpStart, udpEnd           time.Time

	connectOK         bool
	connectFailed     bool
	connectFailDetail string
	connectLine       string
	transferStarted   bool
	transferFailed    bool
	transferLines     []string
	udpStarted        bool
	udpFailed         bool
	udpLine           string
	current           string
}

func newDiagRunTracker(now time.Time) *diagRunTracker {
	t := &diagRunTracker{start: now}
	t.connectStart = now
	t.current = "connect"
	return t
}

func (t *diagRunTracker) markRunning(key string, now time.Time) {
	if key == "" {
		return
	}
	t.current = key
	switch key {
	case "connect":
		if t.connectStart.IsZero() {
			t.connectStart = now
		}
	case "transfer":
		if t.transferStart.IsZero() {
			t.transferStart = now
		}
		t.transferStarted = true
	case "udp":
		if t.transferEnd.IsZero() {
			t.transferEnd = now
		}
		if t.udpStart.IsZero() {
			t.udpStart = now
		}
		t.udpStarted = true
	}
}

func (t *diagRunTracker) applyStep(step int, total int, label string, now time.Time) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "handshake":
		t.markRunning("connect", now)
	case "transfer":
		if t.connectEnd.IsZero() {
			t.connectEnd = now
		}
		t.markRunning("transfer", now)
	case "udp":
		if t.connectEnd.IsZero() {
			t.connectEnd = now
		}
		if t.transferEnd.IsZero() {
			t.transferEnd = now
		}
		t.markRunning("udp", now)
	case "complete", "done":
		t.current = "transfer"
		if t.udpStart.IsZero() && !t.udpEnd.IsZero() {
			t.current = "udp"
		}
	}
}

func (t *diagRunTracker) applyLine(line string, now time.Time) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "==") {
		return
	}
	lower := strings.ToLower(trim)
	switch {
	case strings.HasPrefix(lower, "connect:"):
		if t.connectEnd.IsZero() {
			t.connectEnd = now
		}
		if strings.Contains(lower, "failed") {
			t.connectFailed = true
			t.connectOK = false
			rest := trim[len("connect:"):]
			rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "FAILED:"))
			t.connectFailDetail = redactDiagDetail(rest)
			t.current = "connect"
			return
		}
		t.connectOK = true
		t.connectLine = redactDiagDetail(trim)
		t.markRunning("transfer", now)
	case strings.HasPrefix(lower, "download") || strings.HasPrefix(lower, "upload"):
		if t.connectEnd.IsZero() {
			t.connectEnd = now
		}
		t.markRunning("transfer", now)
		if strings.Contains(lower, "cut") || strings.Contains(lower, "failed") {
			t.transferFailed = true
		}
		if len(t.transferLines) < 2 {
			t.transferLines = append(t.transferLines, redactDiagDetail(trim))
		}
	case strings.HasPrefix(lower, "udp:"):
		if t.transferEnd.IsZero() {
			t.transferEnd = now
		}
		t.markRunning("udp", now)
		t.udpEnd = now
		if strings.Contains(lower, "failed") || strings.Contains(lower, "error") {
			t.udpFailed = true
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trim, "udp:"))
		t.udpLine = redactDiagDetail(rest)
	}
}

func elapsedMs(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

// liveStages builds a readable in-progress snapshot (state + elapsed duration).
func (t *diagRunTracker) liveStages(now time.Time) []diagStageEntry {
	if now.Before(t.start) {
		now = t.start
	}
	stages := []diagStageEntry{
		{Key: "connect", Status: diagStagePending},
		{Key: "transfer", Status: diagStagePending},
		{Key: "udp", Status: diagStagePending},
		{Key: "result", Status: diagStagePending},
	}
	// Connect
	if t.connectFailed {
		stages[0].Status = diagStageFailed
		stages[0].DurationMs = elapsedMs(t.connectStart, nonZero(t.connectEnd, now))
		stages[0].Detail = t.connectFailDetail
	} else if t.connectOK || !t.connectEnd.IsZero() {
		stages[0].Status = diagStageOK
		stages[0].DurationMs = elapsedMs(t.connectStart, nonZero(t.connectEnd, now))
	} else {
		stages[0].Status = diagStageRunning
		stages[0].DurationMs = elapsedMs(t.connectStart, now)
	}
	// Transfer
	if t.transferFailed {
		stages[1].Status = diagStageFailed
		stages[1].DurationMs = elapsedMs(t.transferStart, nonZero(t.transferEnd, now))
	} else if !t.transferEnd.IsZero() {
		stages[1].Status = diagStageOK
		stages[1].DurationMs = elapsedMs(t.transferStart, t.transferEnd)
	} else if t.transferStarted && t.current == "transfer" {
		stages[1].Status = diagStageRunning
		stages[1].DurationMs = elapsedMs(t.transferStart, now)
	} else if t.transferStarted {
		stages[1].Status = diagStageOK
		stages[1].DurationMs = elapsedMs(t.transferStart, nonZero(t.transferEnd, now))
	}
	// UDP
	if t.udpFailed {
		stages[2].Status = diagStageFailed
		stages[2].DurationMs = elapsedMs(t.udpStart, nonZero(t.udpEnd, now))
	} else if !t.udpEnd.IsZero() {
		stages[2].Status = diagStageOK
		stages[2].DurationMs = elapsedMs(t.udpStart, t.udpEnd)
	} else if t.udpStarted && t.current == "udp" {
		stages[2].Status = diagStageRunning
		stages[2].DurationMs = elapsedMs(t.udpStart, now)
	}
	if stages[3].Status == diagStagePending && (t.current == "transfer" || t.current == "udp") && !t.connectFailed {
		// Result stays pending until the run is finalized.
	}
	return stages
}

func nonZero(t, fallback time.Time) time.Time {
	if t.IsZero() {
		return fallback
	}
	return t
}

// finish computes final factual stage results for success, failure and cancel.
func (t *diagRunTracker) finish(res core.DiagnoseResult, runErr error, cancelled bool, loc Localizer, end time.Time) (diagOutcome, int64, []diagStageEntry) {
	if end.Before(t.start) {
		end = t.start
	}
	totalMs := end.Sub(t.start).Milliseconds()
	if totalMs < 0 {
		totalMs = 0
	}
	stages := []diagStageEntry{
		{Key: "connect", Status: diagStagePending},
		{Key: "transfer", Status: diagStagePending},
		{Key: "udp", Status: diagStagePending},
		{Key: "result", Status: diagStagePending},
	}
	connectOK := res.Connected || t.connectOK
	if connectOK {
		stages[0].Status = diagStageOK
		stages[0].Detail = loc.T("diag.detailConnectOK")
		if res.HandshakeMs > 0 {
			stages[0].DurationMs = res.HandshakeMs
		} else {
			stages[0].DurationMs = elapsedMs(t.connectStart, nonZero(t.connectEnd, end))
		}
	} else if cancelled && !t.connectFailed {
		stages[0].Status = diagStageCancelled
		stages[0].Detail = loc.T("diag.detailCancelled")
		stages[0].DurationMs = elapsedMs(t.connectStart, nonZero(t.connectEnd, end))
	} else {
		stages[0].Status = diagStageFailed
		detail := t.connectFailDetail
		if detail == "" && res.Error != "" {
			detail = redactDiagDetail(res.Error)
		}
		if detail == "" {
			if runErr != nil && !cancelled {
				detail = redactDiagDetail(profiles.RedactError(runErr))
			}
			if detail == "" {
				detail = loc.T("diag.detailFailed")
			}
		}
		stages[0].Detail = detail
		stages[0].DurationMs = elapsedMs(t.connectStart, nonZero(t.connectEnd, end))
	}

	// Transfer
	if res.Connected {
		switch {
		case cancelled && t.current == "transfer" && t.udpStart.IsZero():
			stages[1].Status = diagStageCancelled
			stages[1].Detail = loc.T("diag.detailCancelled")
			stages[1].DurationMs = elapsedMs(t.transferStart, end)
		case res.Cut || t.transferFailed:
			stages[1].Status = diagStageFailed
			stages[1].Detail = loc.T("diag.detailCut")
			for _, ln := range t.transferLines {
				if strings.Contains(strings.ToLower(ln), "cut") {
					stages[1].Detail = ln
					break
				}
			}
			stages[1].DurationMs = elapsedMs(t.transferStart, nonZero(t.transferEnd, end))
		default:
			stages[1].Status = diagStageOK
			if res.Throughput > 0 {
				stages[1].Detail = loc.F("diag.detailTransferOK", loc.Rate(res.Throughput*1048576))
			} else if len(t.transferLines) > 0 {
				stages[1].Detail = strings.Join(t.transferLines, "; ")
			} else {
				stages[1].Detail = loc.T("rep.ok")
			}
			stages[1].DurationMs = elapsedMs(t.transferStart, nonZero(t.transferEnd, end))
		}
	} else if cancelled && t.transferStarted {
		stages[1].Status = diagStageCancelled
		stages[1].Detail = loc.T("diag.detailCancelled")
		stages[1].DurationMs = elapsedMs(t.transferStart, end)
	} else {
		stages[1].Status = diagStageSkipped
		stages[1].Detail = loc.T("diag.detailSkipped")
	}

	// UDP
	if res.UDPSent > 0 {
		stages[2].Status = diagStageOK
		if t.udpFailed {
			stages[2].Status = diagStageFailed
		}
		rtt := loc.Latency(res.UDPRTT.Milliseconds(), res.UDPRTT > 0, false)
		stages[2].Detail = loc.F("diag.detailUDP", res.UDPAnswered, res.UDPSent, rtt)
		if t.udpLine != "" && t.udpFailed {
			stages[2].Detail = t.udpLine
		}
		stages[2].DurationMs = elapsedMs(t.udpStart, nonZero(t.udpEnd, end))
	} else if cancelled && t.current == "udp" && t.udpStarted {
		stages[2].Status = diagStageCancelled
		stages[2].Detail = loc.T("diag.detailCancelled")
		stages[2].DurationMs = elapsedMs(t.udpStart, nonZero(t.udpEnd, end))
	} else {
		stages[2].Status = diagStageSkipped
		stages[2].Detail = loc.T("diag.detailUDPSkipped")
	}

	// Overall outcome & result row.
	outcome := diagOutcomeOK
	switch {
	case cancelled:
		outcome = diagOutcomeCancelled
	case !res.Connected || res.Cut || runErr != nil:
		outcome = diagOutcomeFailed
	}
	failedStageKey := ""
	for _, st := range stages[:3] {
		if st.Status == diagStageFailed || st.Status == diagStageCancelled || st.Status == diagStageRunning {
			failedStageKey = st.Key
			break
		}
	}
	stages[3].DurationMs = totalMs
	switch outcome {
	case diagOutcomeCancelled:
		stages[3].Status = diagStageCancelled
		if failedStageKey != "" {
			stages[3].Detail = loc.F("diag.detailResultCancelled", loc.T("diag.stage."+failedStageKey))
		} else {
			stages[3].Detail = loc.T("diag.detailCancelled")
		}
	case diagOutcomeFailed:
		stages[3].Status = diagStageFailed
		if failedStageKey == "" {
			failedStageKey = "connect"
		}
		stages[3].Detail = loc.F("diag.detailResultFailed", loc.T("diag.stage."+failedStageKey))
	default:
		stages[3].Status = diagStageOK
		stages[3].Detail = loc.T("diag.detailResultOk")
	}
	return outcome, totalMs, stages
}

// stagesFromResult synthesizes a factual journal (used for deterministic test
// seeds and non-streaming backends).
func stagesFromResult(res core.DiagnoseResult, cancelled bool, loc Localizer) []diagStageEntry {
	now := time.Now()
	tr := newDiagRunTracker(now)
	if res.Connected {
		tr.connectOK = true
		tr.connectEnd = now
	}
	if res.Connected {
		tr.transferStarted = true
		tr.transferStart = now
		tr.transferEnd = now
		tr.current = "transfer"
	}
	if res.UDPSent > 0 {
		tr.udpStarted = true
		tr.udpStart = now
		tr.udpEnd = now
		tr.current = "udp"
	}
	if cancelled {
		if !res.Connected {
			tr.current = "connect"
		} else if res.UDPSent == 0 {
			tr.current = "transfer"
			tr.udpStart = time.Time{}
		}
	}
	_, _, stages := tr.finish(res, nil, cancelled, loc, now)
	// Deterministic durations for seeded/demo journals come straight from the result.
	if res.Connected {
		stages[0].DurationMs = res.HandshakeMs
		stages[1].DurationMs = res.HandshakeMs
	}
	if res.UDPSent > 0 {
		stages[2].DurationMs = res.UDPRTT.Milliseconds()
	}
	if stages[3].DurationMs == 0 {
		stages[3].DurationMs = stages[0].DurationMs + stages[1].DurationMs
	}
	return stages
}

// diagStageLabel returns the localized human-readable stage name.
func diagStageLabel(loc Localizer, key string) string {
	return loc.T("diag.stage." + key)
}

// formatDiagStageStatus returns the localized status word and palette tone key.
func formatDiagStageStatus(loc Localizer, status diagStageStatus) string {
	return loc.T("diag.status." + string(status))
}

func formatDiagElapsed(loc Localizer, ms int64) string {
	if ms < 0 {
		ms = 0
	}
	if ms < 1000 {
		return fmt.Sprintf("%d %s", ms, loc.T("unit.ms"))
	}
	return fmt.Sprintf("%.1f %s", float64(ms)/1000.0, loc.T("unit.s"))
}
