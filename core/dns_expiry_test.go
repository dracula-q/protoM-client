package core

import (
	"net/netip"
	"testing"
	"time"
)

func TestExcludedIPRespectsShortDNSLifetime(t *testing.T) {
	m, err := NewSplitMatcher(SplitTunnelConfig{Mode: SplitTunnelExclude, Domains: []string{"direct.test"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	m.now = func() time.Time { return now }
	ip := netip.MustParseAddr("203.0.113.2")
	ips := []netip.Addr{ip}
	m.RecordDNS("direct.test", ips, 0)
	if m.ShouldDirect("", ip) {
		t.Fatal("zero TTL cached")
	}
	m.RecordDNS("direct.test", ips, time.Second)
	if !m.ShouldDirect("", ip) {
		t.Fatal("short-lived DNS answer ignored")
	}
	now = now.Add(time.Second)
	if m.ShouldDirect("", ip) {
		t.Fatal("bypass outlived DNS entry")
	}
}
