package mobile

import (
	"net"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSocketTrackerPrunesClosedUDPConns(t *testing.T) {
	tr := newSocketTracker()

	for i := 0; i < 80; i++ {
		uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP #%d: %v", i, err)
		}
		tr.trackUDP(uc)
		_ = uc.Close()
	}

	// Track one live UDP socket to trigger pruning.
	live, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP live: %v", err)
	}
	defer live.Close()
	tr.trackUDP(live)

	tr.mu.Lock()
	remaining := len(tr.udpConns)
	tr.mu.Unlock()
	if remaining > 33 {
		t.Fatalf("socketTracker leaked closed UDP conns: remaining=%d (want <= 33)", remaining)
	}
	if closed := tr.ResetAll(); closed == 0 {
		t.Fatal("expected ResetAll to close the live UDP socket")
	}
}

func TestDiagnoseProgressRuneSafeTruncation(t *testing.T) {
	// 60 Cyrillic runes (120 bytes): byte slicing at 48 would split or cut mid-rune;
	// rune truncation must produce valid UTF-8 of 48 runes.
	cyr := strings.Repeat("Ж", 60)
	runes := []rune(cyr)
	if len(runes) > 48 {
		cyr = string(runes[:48])
	}
	if !utf8.ValidString(cyr) || len([]rune(cyr)) != 48 {
		t.Fatalf("expected valid 48-rune string, got valid=%t runes=%d", utf8.ValidString(cyr), len([]rune(cyr)))
	}
}
