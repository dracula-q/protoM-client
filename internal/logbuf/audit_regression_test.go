package logbuf

import (
	"strings"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

func TestSanitizeIdempotentAndComprehensiveRedaction(t *testing.T) {
	hex64 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cases := []struct {
		name      string
		in        string
		forbidden []string
	}{
		{
			name:      "sub path with 64-hex and query token",
			in:        "fetch https://sub.example.net/sub/" + hex64 + "?token=supersecret99 http status 503",
			forbidden: []string{hex64, "supersecret99", "]]"},
		},
		{
			name:      "ipv6 protom link",
			in:        "connect protom://0102030405060708:" + hex64 + "@[2001:db8::1]:443?secret=" + hex64 + "&epoch=2026-04&via=198.51.100.5:443#myserver",
			forbidden: []string{hex64, "2001:db8::1", "198.51.100.5", "myserver"},
		},
		{
			name:      "bearer with punctuation",
			in:        "Authorization: Bearer tok!secret$123%xyz",
			forbidden: []string{"tok!", "secret$123", "%xyz"},
		},
		{
			name:      "token-only url userinfo",
			in:        "GET https://my-secret-token@sub.example.com/feed",
			forbidden: []string{"my-secret-token"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			once := Sanitize(tc.in)
			twice := Sanitize(once)
			if once != twice {
				t.Fatalf("Sanitize is not idempotent:\n once=%q\ntwice=%q", once, twice)
			}
			for _, f := range tc.forbidden {
				if strings.Contains(once, f) {
					t.Fatalf("forbidden substring %q present in %q", f, once)
				}
			}
		})
	}
}

func TestSanitizeSnapshotScrubsRawServerAddrName(t *testing.T) {
	snap := core.Snapshot{
		Servers: []core.ServerSnapshot{
			{Index: 0, Name: "203.0.113.10:443", Address: "203.0.113.10:443"},
			{Index: 1, Name: "[2001:db8::1]:443", Address: "[2001:db8::1]:443"},
			{Index: 2, Name: "nl-ams-1", Address: "198.51.100.9:443"},
		},
	}
	clean := SanitizeSnapshot(snap)
	if clean.Servers[0].Name != "server-1" || clean.Servers[0].Address != "" {
		t.Fatalf("unexpected server 0: %+v", clean.Servers[0])
	}
	if clean.Servers[1].Name != "server-2" || clean.Servers[1].Address != "" {
		t.Fatalf("unexpected server 1: %+v", clean.Servers[1])
	}
	if clean.Servers[2].Name != "nl-ams-1" || clean.Servers[2].Address != "" {
		t.Fatalf("unexpected server 2: %+v", clean.Servers[2])
	}
}

func TestThroughputHistoryBackwardClockJumpRecovers(t *testing.T) {
	h := NewThroughputHistory(10)
	t0 := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	if _, ok := h.Record(t0, 100, 200); !ok {
		t.Fatal("baseline record failed")
	}
	// Simulate 5-minute backward NTP jump (stripped monotonic clock).
	tBack := t0.Add(-5 * time.Minute)
	if _, ok := h.Record(tBack, 150, 250); ok {
		t.Fatal("expected backward jump sample to reset baseline without emitting")
	}
	// Next sample +1s after tBack must succeed instead of staying frozen for 5 minutes.
	s, ok := h.Record(tBack.Add(time.Second), 1150, 2250)
	if !ok || s.TxBps != 1000 || s.RxBps != 2000 {
		t.Fatalf("expected recovery after backward clock jump, got %+v ok=%v", s, ok)
	}
}
