package logbuf

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

func TestRingDebugLevelSanitizationAndMultiFilter(t *testing.T) {
	r := NewRing(20)
	secretKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	e1 := r.Add(LevelDebug, "tunnel", "sniffed sni with key="+secretKey)
	e2 := r.Add(Level("DBG"), "router", "matched rule direct")
	_ = r.Add(LevelInfo, "engine", "session running")
	_ = r.Add(LevelWarn, "balance", "server degraded")
	_ = r.Add(LevelError, "tun", "read error")

	if e1.Level != LevelDebug || e2.Level != LevelDebug {
		t.Fatalf("expected LevelDebug normalization, got %q / %q", e1.Level, e2.Level)
	}
	if strings.Contains(e1.Message, secretKey) {
		t.Fatalf("secret leaked in DEBUG log entry: %q", e1.Message)
	}

	debugOnly := r.List("debug", "")
	if len(debugOnly) != 2 {
		t.Fatalf("expected 2 debug entries, got %d: %+v", len(debugOnly), debugOnly)
	}
	if got := r.List("dbg", "router"); len(got) != 1 || got[0].Component != "router" {
		t.Fatalf("unexpected dbg+query filter: %+v", got)
	}

	multi := r.ListLevels([]Level{LevelDebug, LevelError}, "")
	if len(multi) != 3 {
		t.Fatalf("expected 3 debug+error entries, got %d: %+v", len(multi), multi)
	}

	formatted := FormatText(debugOnly)
	if !strings.Contains(formatted, "[DEBUG]") {
		t.Fatalf("FormatText missing [DEBUG]: %s", formatted)
	}

	bundleBytes, err := BuildBundle(BundleMeta{App: "protom", Version: "test"}, core.Snapshot{}, r.List("", ""), "")
	if err != nil {
		t.Fatalf("BuildBundle: %v", err)
	}
	if strings.Contains(string(bundleBytes), secretKey) {
		t.Fatalf("secret leaked into bundle from debug entry")
	}
	var parsed DiagnosticBundle
	if err := json.Unmarshal(bundleBytes, &parsed); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}
	if parsed.Logs[0].Level != LevelDebug {
		t.Fatalf("expected LevelDebug preserved in bundle, got %q", parsed.Logs[0].Level)
	}
}

func TestThroughputHistoryDetailedStreamsAndPerServer(t *testing.T) {
	h := NewThroughputHistory(RecommendedSampleCapacity)
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	snap0 := core.Snapshot{
		Counters: core.Counters{
			PayloadTxBytes: 1000,
			PayloadRxBytes: 2000,
			ActiveStreams:  2,
		},
		Servers: []core.ServerSnapshot{
			{Name: "eu-1", TransportTxBytes: 1100, TransportRxBytes: 2100, ActiveStreams: 2},
			{Name: "us-1", TransportTxBytes: 500, TransportRxBytes: 500, ActiveStreams: 0},
		},
	}
	s0, ok := h.RecordSnapshot(t0, snap0)
	if !ok || s0.ActiveStreams != 2 || len(s0.Servers) != 2 {
		t.Fatalf("unexpected baseline detailed sample: %+v ok=%t", s0, ok)
	}

	// +1s: eu-1 +2000 TX / +4000 RX (3 streams), us-1 +1000 TX / +3000 RX (1 stream).
	snap1 := core.Snapshot{
		Counters: core.Counters{
			PayloadTxBytes: 4000,
			PayloadRxBytes: 9000,
			ActiveStreams:  4,
		},
		Servers: []core.ServerSnapshot{
			{Name: "eu-1", TransportTxBytes: 3100, TransportRxBytes: 6100, ActiveStreams: 3},
			{Name: "us-1", TransportTxBytes: 1500, TransportRxBytes: 3500, ActiveStreams: 1},
		},
	}
	s1, ok := h.RecordSnapshot(t0.Add(time.Second), snap1)
	if !ok || s1.TxBps != 3000 || s1.RxBps != 7000 || s1.ActiveStreams != 4 {
		t.Fatalf("unexpected 1s aggregate sample: %+v", s1)
	}
	if s1.Servers["eu-1"].TxBps != 2000 || s1.Servers["eu-1"].RxBps != 4000 || s1.Servers["eu-1"].ActiveStreams != 3 {
		t.Fatalf("unexpected eu-1 server sample: %+v", s1.Servers["eu-1"])
	}
	if s1.Servers["us-1"].TxBps != 1000 || s1.Servers["us-1"].RxBps != 3000 || s1.Servers["us-1"].ActiveStreams != 1 {
		t.Fatalf("unexpected us-1 server sample: %+v", s1.Servers["us-1"])
	}

	// +10s: test window slicing and per-server projection.
	snap2 := core.Snapshot{
		Counters: core.Counters{
			PayloadTxBytes: 13000,
			PayloadRxBytes: 27000,
			ActiveStreams:  1,
		},
		Servers: []core.ServerSnapshot{
			{Name: "eu-1", TransportTxBytes: 12100, TransportRxBytes: 24100, ActiveStreams: 1},
		},
	}
	if _, ok := h.RecordSnapshot(t0.Add(10*time.Second), snap2); !ok {
		t.Fatalf("10s sample failed")
	}

	euSeries := h.SamplesForServer("eu-1")
	if len(euSeries) != 3 || euSeries[1].TxBps != 2000 || euSeries[2].TxBps != 1000 || euSeries[2].ActiveStreams != 1 {
		t.Fatalf("unexpected eu-1 projected series: %+v", euSeries)
	}
	usSeries := h.SamplesForServer("us-1")
	if len(usSeries) != 3 || usSeries[1].RxBps != 3000 || usSeries[2].RxBps != 0 {
		t.Fatalf("unexpected us-1 projected series: %+v", usSeries)
	}

	win5 := h.SamplesWindow(5*time.Second, "")
	if len(win5) != 1 || !win5[0].Time.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("expected 1 sample in trailing 5s window, got %+v", win5)
	}

	// Verify JSON backward compatibility & round-trip.
	raw, err := json.Marshal(s1)
	if err != nil {
		t.Fatalf("marshal TrafficSample: %v", err)
	}
	var decoded TrafficSample
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal TrafficSample: %v", err)
	}
	if decoded.ActiveStreams != 4 || decoded.Servers["eu-1"].RxBps != 4000 {
		t.Fatalf("decoded sample mismatch: %+v", decoded)
	}

	// Mutating returned sample's Servers map must not mutate internal ring state.
	s1.Servers["eu-1"] = ServerTraffic{TxBps: 999999}
	all := h.Samples()
	if all[1].Servers["eu-1"].TxBps != 2000 {
		t.Fatalf("mutating returned sample corrupted internal history: %+v", all[1].Servers["eu-1"])
	}
}
