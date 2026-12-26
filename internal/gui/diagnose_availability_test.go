package gui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

func TestConnectedReportNeverUsesLegacyNotTestedFallback(t *testing.T) {
	for _, l := range []Localizer{NewLocalizer(LangEN), NewLocalizer(LangRU)} {
		// A connected result always comes from the full diagnostic run. Even
		// when a transfer produced no throughput (e.g. an override with empty
		// size lists), the report must not fall back to a connectivity-only view.
		_, report := l.formatDiagnoseLines(core.DiagnoseResult{Connected: true, HandshakeMs: 1}, false)
		if strings.Contains(report, "NOT TESTED") || strings.Contains(report, "НЕ ПРОВЕРЯЛОСЬ") ||
			strings.Contains(report, "CONNECTED") || strings.Contains(report, "СОЕДИНЕНИЕ ЕСТЬ") {
			t.Fatalf("legacy connectivity-only report leaked: %s", report)
		}
		if !strings.Contains(report, l.T("rep.transfer")) {
			t.Fatalf("full report lost transfer row: %s", report)
		}
	}
}

func TestCancelledAndFailedReportsAreTruthful(t *testing.T) {
	for _, l := range []Localizer{NewLocalizer(LangEN), NewLocalizer(LangRU)} {
		_, cancelled := l.formatDiagnoseLines(core.DiagnoseResult{Connected: true, HandshakeMs: 1}, true)
		if !strings.Contains(cancelled, l.T("rep.cancelled")) || strings.Contains(cancelled, l.T("rep.pass")) {
			t.Fatalf("cancelled report claims success: %s", cancelled)
		}
		_, failed := l.formatDiagnoseLines(core.DiagnoseResult{}, false)
		if !strings.Contains(failed, l.T("rep.failed")) || !strings.Contains(failed, l.T("rep.fail")) {
			t.Fatalf("failed report does not show failure: %s", failed)
		}
	}
}

func TestFullDiagnoseReportShowsMeasuredResults(t *testing.T) {
	for _, l := range []Localizer{NewLocalizer(LangEN), NewLocalizer(LangRU)} {
		_, report := l.formatDiagnoseLines(core.DiagnoseResult{
			Connected:   true,
			HandshakeMs: 84,
			Throughput:  8.96,
			UDPDirect:   true,
			UDPAnswered: 4,
			UDPSent:     4,
			UDPRTT:      18 * time.Millisecond,
		}, false)
		if !strings.Contains(report, l.T("rep.pass")) ||
			!strings.Contains(report, "4/4") || !strings.Contains(report, "9.4") ||
			!strings.Contains(report, l.T("rep.udp")) {
			t.Fatalf("full diagnose report lost measured results: %s", report)
		}
	}
}

func TestDiagnoseResultJSONHasNoLegacyExtendedAvailabilityField(t *testing.T) {
	res := core.DiagnoseResult{
		Connected:   true,
		HandshakeMs: 84,
		Throughput:  8.96,
		UDPDirect:   true,
		UDPAnswered: 4,
		UDPSent:     4,
		UDPRTT:      18 * time.Millisecond,
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	if _, ok := obj["extended_available"]; ok {
		t.Fatalf("legacy extended_available field present: %s", raw)
	}
	for _, key := range []string{"connected", "throughput_mib_s", "udp_direct", "udp_sent", "udp_answered", "udp_rtt_ns"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("missing %q in JSON: %s", key, raw)
		}
	}
	var round core.DiagnoseResult
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if round != (core.DiagnoseResult{
		Connected: true, HandshakeMs: 84, Throughput: 8.96,
		UDPDirect: true, UDPAnswered: 4, UDPSent: 4, UDPRTT: 18 * time.Millisecond,
	}) {
		t.Fatalf("JSON round-trip mismatch: %+v", round)
	}
}
