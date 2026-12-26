package logbuf

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

func TestRingRedactionBoundingAndFilter(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	now := t0
	var mu sync.Mutex
	r := NewRingWithClock(3, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	})

	secretKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	secretID := "deadbeefcafebabe"
	secretSub := "https://alice:hunter2@sub.example.com/sub/supersecrettoken99?token=xyz123"
	secretLink := "protom://" + secretID + ":" + secretKey + "@1.2.3.4:443?dialect_secret=" + secretKey

	r.Add(LevelInfo, "engine", "starting with "+secretLink)
	r.Add(LevelWarn, "sub", "fetch failed for "+secretSub)
	r.AddError("auth", "denied", errors.New("Bearer my-jwt-token password=topsecret key="+secretKey))
	r.Add(LevelInfo, "tun", "connected ok")

	// Ring capacity is 3, so entry 1 was evicted and entries 2..4 remain.
	all := r.List("", "")
	if len(all) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(all))
	}
	if all[0].Seq != 2 || all[1].Seq != 3 || all[2].Seq != 4 {
		t.Fatalf("unexpected seqs: %+v", all)
	}

	// Verify strict secret redaction across all entries.
	joined := FormatText(all)
	for _, forbidden := range []string{
		secretKey,
		secretID,
		"hunter2",
		"supersecrettoken99",
		"xyz123",
		"my-jwt-token",
		"topsecret",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("secret %q leaked into log ring output:\n%s", forbidden, joined)
		}
	}

	// Filter by level and query.
	warns := r.List("warn", "")
	if len(warns) != 1 || warns[0].Component != "sub" {
		t.Fatalf("unexpected warn filter result: %+v", warns)
	}
	errs := r.List("ERROR", "denied")
	if len(errs) != 1 || errs[0].Level != LevelError {
		t.Fatalf("unexpected error+query filter result: %+v", errs)
	}
	none := r.List("info", "nonexistent")
	if len(none) != 0 {
		t.Fatalf("expected 0 entries for nonexistent query, got %d", len(none))
	}

	// Clear resets entries while preserving monotonic Seq.
	r.Clear()
	if r.Len() != 0 || len(r.List("all", "")) != 0 {
		t.Fatalf("expected empty ring after Clear")
	}
	after := r.Add(LevelInfo, "engine", "restarted")
	if after.Seq != 5 {
		t.Fatalf("expected monotonic seq 5 after Clear, got %d", after.Seq)
	}
}

func TestRingSubscribeAndConcurrentAccess(t *testing.T) {
	r := NewRing(50)
	ch, cancel := r.Subscribe()
	defer cancel()

	var changes int
	var cbMu sync.Mutex
	r.SetOnChange(func() {
		cbMu.Lock()
		changes++
		cbMu.Unlock()
	})

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				r.Addf(LevelInfo, "worker", "g=%d i=%d", id, i)
				_ = r.List("", "worker")
			}
		}(g)
	}
	wg.Wait()

	if r.Len() != 50 {
		t.Fatalf("expected ring capped at 50, got %d", r.Len())
	}
	select {
	case e := <-ch:
		if e.Component != "worker" {
			t.Fatalf("unexpected subscribed entry: %+v", e)
		}
	default:
		t.Fatalf("expected at least one entry on subscriber channel")
	}
	cbMu.Lock()
	gotChanges := changes
	cbMu.Unlock()
	if gotChanges != 200 {
		t.Fatalf("expected 200 change callbacks, got %d", gotChanges)
	}
}

func TestThroughputHistoryDeltaAndReset(t *testing.T) {
	h := NewThroughputHistory(3)
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	s0, ok := h.Record(t0, 1000, 2000)
	if !ok || s0.TxBps != 0 || s0.RxBps != 0 {
		t.Fatalf("expected initial anchor sample (0,0), got %+v ok=%t", s0, ok)
	}

	// Same timestamp ignored.
	if _, ok := h.Record(t0, 1500, 3000); ok {
		t.Fatalf("expected duplicate timestamp to be ignored")
	}

	// +1s: +1024 TX, +4096 RX => 1024 B/s, 4096 B/s.
	s1, ok := h.Record(t0.Add(time.Second), 2024, 6096)
	if !ok || s1.TxBps != 1024 || s1.RxBps != 4096 {
		t.Fatalf("unexpected 1s sample: %+v ok=%t", s1, ok)
	}

	// Counter reset (lower values) clamped to 0.
	s2, ok := h.Record(t0.Add(2*time.Second), 100, 200)
	if !ok || s2.TxBps != 0 || s2.RxBps != 0 {
		t.Fatalf("expected clamped 0 on counter decrease, got %+v ok=%t", s2, ok)
	}

	// +2s: +2000 TX, +6000 RX => 1000 B/s, 3000 B/s; evicts s0 because cap=3.
	s3, ok := h.Record(t0.Add(4*time.Second), 2100, 6200)
	if !ok || s3.TxBps != 1000 || s3.RxBps != 3000 {
		t.Fatalf("unexpected 2s sample: %+v ok=%t", s3, ok)
	}

	samples := h.Samples()
	if len(samples) != 3 {
		t.Fatalf("expected 3 samples, got %d", len(samples))
	}
	if samples[0].TxBps != 1024 || samples[2].RxBps != 3000 {
		t.Fatalf("unexpected samples slice: %+v", samples)
	}
	if latest := h.Latest(); latest.RxBps != 3000 {
		t.Fatalf("unexpected latest sample: %+v", latest)
	}

	h.Reset()
	if h.Len() != 0 || len(h.Samples()) != 0 {
		t.Fatalf("expected empty history after Reset")
	}
}

func TestDiagnosticBundleRedactionAndFilePerms(t *testing.T) {
	secretKey := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	secretSub := "https://user:pass99@vpn.example.org/sub/tokensecret777?key=mysecretkey"
	secretLink := "protom://0123456789abcdef:" + secretKey + "@203.0.113.10:443"

	snap := core.Snapshot{
		SessionID:   7,
		State:       core.StateRunning,
		Mode:        core.ModeTUN,
		ProfileName: "main " + secretLink,
		ServerState: core.ServerOK,
		LastError:   "failed fetching " + secretSub,
		Counters: core.Counters{
			PayloadTxBytes: 12345,
			PayloadRxBytes: 67890,
		},
		Servers: []core.ServerSnapshot{
			{
				Index:   0,
				Name:    "edge-1",
				Address: "203.0.113.10:443",
				State:   core.ServerOK,
			},
		},
	}

	ring := NewRing(10)
	ring.Add(LevelError, "sub", "sync error "+secretSub)

	data, err := BuildBundle(
		BundleMeta{App: "protom-gui", Version: "1.0.0", Mode: "tun"},
		snap,
		ring.List("", ""),
		"report with "+secretLink+" and password=mysecretpw",
	)
	if err != nil {
		t.Fatalf("BuildBundle failed: %v", err)
	}

	raw := string(data)
	for _, forbidden := range []string{
		secretKey,
		"pass99",
		"tokensecret777",
		"mysecretkey",
		"mysecretpw",
		"203.0.113.10:443",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("sensitive material %q leaked into diagnostic bundle:\n%s", forbidden, raw)
		}
	}

	var parsed DiagnosticBundle
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("bundle JSON invalid: %v", err)
	}
	if parsed.SchemaVersion != BundleSchemaVersion {
		t.Fatalf("unexpected schema version %d", parsed.SchemaVersion)
	}
	if len(parsed.Snapshot.Servers) != 1 || parsed.Snapshot.Servers[0].Address != "" {
		t.Fatalf("expected server address stripped, got %+v", parsed.Snapshot.Servers)
	}
	if len(parsed.Logs) != 1 {
		t.Fatalf("expected 1 log entry in bundle, got %d", len(parsed.Logs))
	}

	dir := t.TempDir()
	path1, err := WriteBundleFile(dir, data)
	if err != nil {
		t.Fatalf("WriteBundleFile failed: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(path1), "protom-diag-") || !strings.HasSuffix(path1, ".json") {
		t.Fatalf("unexpected filename: %s", path1)
	}
	info, err := os.Stat(path1)
	if err != nil {
		t.Fatalf("stat bundle file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms, got %o", info.Mode().Perm())
	}

	// Calling again in the same second must not overwrite path1.
	path2, err := WriteBundleFile(dir, data)
	if err != nil {
		t.Fatalf("second WriteBundleFile failed: %v", err)
	}
	if path2 == path1 {
		t.Fatalf("expected unique path on second write, got same %s", path2)
	}
}
