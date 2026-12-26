package tunnel

import (
	"net/netip"
	"testing"
	"time"

	routeinfo "github.com/dracula-q/protoM/apis/routing"
)

func TestDNSRouteRequiresKnownQuestionAndAnswerChain(t *testing.T) {
	q := buildDNSQuery(100, "direct.test", 1)
	resp := buildDNSResponse(q, false)
	other := []byte{3, 'c', 'd', 'n', 0}
	forged := append(append([]byte{}, resp[:len(q)]...), other...)
	forged = append(forged, resp[len(q)+2:]...)
	if _, _, _, ok := routeinfo.ParseDNSResponse(forged); ok {
		t.Fatal("unrelated address trusted")
	}
	// Append CNAME direct.test -> cdn after the address.
	chain := append(forged, 0xc0, 12, 0, 5, 0, 1, 0, 0, 0, 7, 0, 5)
	chain = append(chain, other...)
	chain[7] = 2
	name, ips, ttl, ok := routeinfo.ParseDNSResponse(chain)
	if !ok || name != "direct.test" || len(ips) != 1 || ttl != 7*time.Second {
		t.Fatalf("chain: %s %v %v", name, ips, ttl)
	}
	if _, _, _, ok := routeinfo.ParseDNSResponse(chain[:len(chain)-1]); ok {
		t.Fatal("incomplete chain accepted")
	}
	m, err := NewSplitMatcher(SplitConfig{Mode: SplitExclude, Domains: []string{"direct.test"}})
	if err != nil {
		t.Fatal(err)
	}
	st := &Stack{split: m}
	var queries dnsQueries
	ip := netip.MustParseAddr("203.0.113.42")
	queries.receive(st, resp)
	queries.sent(buildDNSQuery(100, "other.test", 1))
	queries.receive(st, resp)
	if m.ShouldDirect("", ip) {
		t.Fatal("unmatched response affected policy")
	}
	queries.sent(q)
	queries.receive(st, resp)
	if !m.ShouldDirect("", ip) {
		t.Fatal("matching response lost")
	}
	m.RecordDNS("private.test", ips, time.Minute)
	m.RecordDNS("direct.test", ips, time.Minute)
	if m.ShouldDirect("", ip) {
		t.Fatal("shared address bypassed VPN")
	}
}
