package mobile

import (
	"strings"

	"github.com/dracula-q/protoM-client/internal/profiles"
)

const (
	// diagnoseTotalStages mirrors the default full diagnostic plan:
	// connect + 6 download sizes + 2 upload sizes + UDP check.
	diagnoseTotalStages int32 = 10

	// diagnoseLabelMaxRunes keeps progress labels readable while bounding wire
	// payloads to the UI (rune-safe truncation preserves UTF-8).
	diagnoseLabelMaxRunes = 96
)

// diagnoseProgressTracker converts the line-oriented diagnostic report into
// stable, bounded stage progress. Header and indented explanation lines are
// ignored; each real check emits a stage once, while UDP sub-checks update the
// current stage label without inflating the step counter past the plan total.
type diagnoseProgressTracker struct {
	step  int32
	total int32
}

func newDiagnoseProgressTracker() *diagnoseProgressTracker {
	return &diagnoseProgressTracker{total: diagnoseTotalStages}
}

func (t *diagnoseProgressTracker) observe(rawLine string, emit func(step, total int32, label string)) {
	if t == nil || emit == nil {
		return
	}
	// Indented lines are explanatory details from the diagnostic report.
	if strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t") {
		return
	}
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" || strings.HasPrefix(trimmed, "==") {
		return
	}
	clean := truncateRunes(strings.TrimSpace(profiles.SanitizeText(trimmed)), diagnoseLabelMaxRunes)
	if clean == "" {
		return
	}

	newStage := false
	switch {
	case strings.HasPrefix(trimmed, "connect:"),
		strings.HasPrefix(trimmed, "download "),
		strings.HasPrefix(trimmed, "upload "),
		strings.HasPrefix(trimmed, "udp:"):
		newStage = true
	case strings.HasPrefix(trimmed, "udp sizes:"), strings.HasPrefix(trimmed, "udp size "):
		// Sub-stages of the UDP check share the final stage slot.
		newStage = t.step == 0 || t.step >= t.total
	default:
		newStage = t.step == 0
	}
	if newStage {
		t.step++
		if t.step > t.total {
			t.step = t.total
		}
	}
	if t.step == 0 {
		t.step = 1
	}
	emit(t.step, t.total, clean)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if runes := []rune(s); len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return s
}
