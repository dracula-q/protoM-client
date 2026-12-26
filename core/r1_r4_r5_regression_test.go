package core

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
)

func TestR1_R2_R4_UnknownAppFailClosedExactPathNoConfusionAndDryRunHonesty(t *testing.T) {
	// 1. Exact Unix absolute path rule MUST NOT match a different path with the same suffix/basename (R4).
	cfg := RoutingConfig{
		DefaultAction: RouteActionProxy,
		Outbound: OutboundPolicy{
			Mode:        "site",
			ServerOrder: []string{"Exit-1", "Exit-2", "Exit-3"},
			ActiveCount: 0, // active=0 means all 3 exits!
		},
		Rules: []RouteRule{
			{
				ID:     "app-opt-a",
				Name:   "Opt A Worker",
				Apps:   []string{"/opt/a/worker"},
				Action: ServerAction("Exit-1"),
				Strict: true,
			},
			{
				ID:     "app-opt-b",
				Name:   "Opt B Worker",
				Apps:   []string{"/usr/local/opt/a/worker"},
				Action: ServerAction("Exit-2"),
				Strict: true,
			},
			{
				ID:             "domain-boundary",
				Name:           "Example Boundary",
				DomainSuffixes: []string{"example.org"},
				Action:         RouteActionDirect,
			},
			{
				ID:             "idn-rf",
				Name:           "RF Zone",
				DomainSuffixes: []string{".рф"},
				Action:         RouteActionDirect,
			},
		},
	}

	router, err := NewRouter(cfg, "Exit-1", "Exit-2", "Exit-3")
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	// Same basename & trailing suffix in two distinct absolute paths MUST route to different servers!
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "shared.test", App: "/opt/a/worker"}); dec.Action != ServerAction("Exit-1") {
		t.Fatalf("/opt/a/worker routed to %+v, want server:Exit-1", dec)
	}
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "shared.test", App: "/usr/local/opt/a/worker"}); dec.Action != ServerAction("Exit-2") {
		t.Fatalf("/usr/local/opt/a/worker routed to %+v, want server:Exit-2 (path suffix collision bug!)", dec)
	}

	// Domain boundary check: example.org MUST NOT match notexample.org; case & trailing dot MUST match!
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "EXAMPLE.ORG."}); dec.Action != RouteActionDirect {
		t.Fatalf("EXAMPLE.ORG. -> %+v, want direct", dec)
	}
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "sub.example.org"}); dec.Action != RouteActionDirect {
		t.Fatalf("sub.example.org -> %+v, want direct", dec)
	}
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "notexample.org"}); dec.Action != RouteActionProxy {
		t.Fatalf("notexample.org matched example.org! got %+v", dec)
	}
	// .рф and xn--p1ai Punycode parity:
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "сайт.рф"}); dec.Action != RouteActionDirect {
		t.Fatalf("сайт.рф -> %+v, want direct", dec)
	}
	if dec := router.Evaluate(RouteTarget{Network: "tcp", Host: "test.xn--p1ai"}); dec.Action != RouteActionDirect {
		t.Fatalf("test.xn--p1ai -> %+v, want direct", dec)
	}

	// R2 Honesty: multi-server balancer ("site") MUST NOT claim a specific server name before flow creation!
	balDec := router.Evaluate(RouteTarget{Network: "tcp", Host: "unmatched.test"})
	if balDec.Outbound != "proxy" {
		t.Fatalf("multi-server site balancer dry-run claimed outbound=%q, want \"proxy\"", balDec.Outbound)
	}
	if !strings.Contains(strings.ToLower(balDec.ExplanationEN), "balancer") {
		t.Fatalf("expected balancer explanation in dry-run, got %q", balDec.ExplanationEN)
	}

	// R2 Honesty: IP-only target without DNS/SNI when domain rules exist MUST report InsufficientData!
	ipDec := router.Evaluate(RouteTarget{Network: "tcp", IP: netip.MustParseAddr("93.184.216.34")})
	if !ipDec.InsufficientData {
		t.Fatalf("expected InsufficientData=true for IP-only target without DNS/SNI, got %+v", ipDec)
	}

	// R4 Fail-closed unknown process owner under strict app rule:
	// MUST NOT silently leak direct or proxy; blocks with reason="unknown_app_owner"!
	unkDec := router.Evaluate(RouteTarget{Network: "tcp", Host: "unmatched.test", AppUnknown: true})
	if unkDec.Action != RouteActionBlock || unkDec.Reason != "unknown_app_owner" || !unkDec.InsufficientData {
		t.Fatalf("unknown process owner under strict app rule did not fail closed: %+v", unkDec)
	}

	// Also verify AppSplitInclude ("Only selected apps via VPN", default=direct) with unknown owner
	// fails closed instead of silently leaking Direct!
	inclRouter, err := NewRouter(RoutingConfig{
		DefaultAction: RouteActionDirect,
		Rules: []RouteRule{{
			ID:     "app-split-include",
			Name:   "App Split Include",
			Apps:   []string{"allowed-app"},
			Action: RouteActionProxy,
		}},
	})
	if err != nil {
		t.Fatalf("NewRouter AppSplitInclude: %v", err)
	}
	if d := inclRouter.Evaluate(RouteTarget{Network: "tcp", Host: "sensitive.test", AppUnknown: true}); d.Action != RouteActionBlock || d.Reason != "unknown_app_owner" {
		t.Fatalf("AppSplitInclude leaked direct for unknown process owner! got %+v", d)
	}
}

func TestR1_R5_LiveAtomicRoutingReloadAndDNSCachePreservation(t *testing.T) {
	// Verify Router.CopyDNSCacheFrom preserves live entries and drops expired ones across atomic reload.
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	r1, err := NewRouter(RoutingConfig{
		DefaultAction: RouteActionProxy,
		Rules: []RouteRule{{
			ID:             "r-v1",
			DomainSuffixes: []string{"hotreload.example"},
			Action:         RouteActionDirect,
		}},
	})
	if err != nil {
		t.Fatalf("NewRouter r1: %v", err)
	}
	r1.now = func() time.Time { return now }
	sharedIP := netip.MustParseAddr("198.51.100.55")
	r1.RecordDNS("hotreload.example", []netip.Addr{sharedIP}, 60*time.Second)

	r2, err := NewRouter(RoutingConfig{
		DefaultAction: RouteActionProxy,
		Rules: []RouteRule{{
			ID:             "r-v2",
			DomainSuffixes: []string{"hotreload.example"},
			Action:         RouteActionBlock,
		}},
	})
	if err != nil {
		t.Fatalf("NewRouter r2: %v", err)
	}
	r2.now = func() time.Time { return now }
	r2.CopyDNSCacheFrom(r1)

	if dec := r2.Evaluate(RouteTarget{Network: "tcp", IP: sharedIP}); dec.Action != RouteActionBlock {
		t.Fatalf("reloaded router lost copied DNS entry: got %+v, want block", dec)
	}

	// Advance clock past DNS TTL -> entry must expire!
	now = now.Add(61 * time.Second)
	if dec := r2.Evaluate(RouteTarget{Network: "tcp", IP: sharedIP}); dec.Action != RouteActionProxy || !dec.InsufficientData {
		t.Fatalf("expired DNS entry still matched: %+v", dec)
	}

	// Idle Engine ReloadRouting returns RoutingStatusSaved (never falsely "active"!) and EvaluateActiveRoute returns active=false.
	eng := NewEngine()
	if _, active := eng.EvaluateActiveRoute(RouteTarget{Host: "example.com"}); active {
		t.Fatal("idle Engine reported active=true on EvaluateActiveRoute")
	}
	res, err := eng.ReloadRouting(&RoutingConfig{DefaultAction: RouteActionDirect}, SplitTunnelConfig{})
	if err != nil || res.Applied || res.Status != RoutingStatusSaved {
		t.Fatalf("idle Engine.ReloadRouting = (%+v, %v), want Saved/not applied", res, err)
	}
}

func TestR5_LiveEngineAtomicReloadRollsBackOnInvalidAndAppliesToNewFlows(t *testing.T) {
	// Start a real Engine with 3 configured exits (active=0) in ModeLocal (zero external internet) and verify:
	// 1. Live ReloadRouting updates PolicyRevision & returns RoutingStatusActive
	// 2. EvaluateActiveRoute immediately reflects the newly reloaded rule
	// 3. Invalid ReloadRouting returns error and preserves the previously active working policy!
	makeLink := func(name, addr string, seed byte) string {
		var uid [8]byte
		var psk, sec [32]byte
		uid[0], psk[0], sec[0] = seed, seed+1, seed+2
		return (config.Link{
			Name:          name,
			Server:        addr,
			Epoch:         "2026-12",
			UserID:        uid,
			PSK:           psk,
			DialectSecret: sec,
		}).String()
	}
	cfg := &config.Client{
		SOCKS5: "127.0.0.1:0",
		HTTP:   "127.0.0.1:0",
		Links: []string{
			makeLink("Exit-1", "127.0.0.1:19441", 0x41),
			makeLink("Exit-2", "127.0.0.1:19442", 0x42),
			makeLink("Exit-3", "127.0.0.1:19443", 0x43),
		},
		Balance: config.Balance{
			Mode:   "site",
			Active: 0, // active=0 means all 3 exits!
		},
	}
	eng := NewEngine()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initRouting := &RoutingConfig{
		DefaultAction: RouteActionProxy,
		Rules: []RouteRule{{
			ID:             "initial-direct",
			Name:           "Initial Direct",
			DomainSuffixes: []string{"target.test"},
			Action:         RouteActionDirect,
		}},
	}
	if _, err := eng.Start(ctx, StartRequest{
		Mode:        ModeLocal,
		ProfileID:   "p-reload",
		ProfileName: "Reload Profile",
		Config:      cfg,
		Routing:     initRouting,
	}); err != nil {
		t.Fatalf("Engine.Start: %v", err)
	}
	defer func() { _ = eng.Stop(context.Background()) }()

	snap1 := eng.Snapshot()
	if snap1.PolicyRevision != 1 || snap1.RoutingStatus != RoutingStatusActive {
		t.Fatalf("initial snapshot policy state: rev=%d status=%q", snap1.PolicyRevision, snap1.RoutingStatus)
	}
	if dec, active := eng.EvaluateActiveRoute(RouteTarget{Network: "tcp", Host: "target.test"}); !active || dec.Action != RouteActionDirect || dec.PolicySource != "active" {
		t.Fatalf("initial active route mismatch: (%+v, active=%v)", dec, active)
	}

	// Atomically reload policy: target.test -> block!
	rel, err := eng.ReloadRouting(&RoutingConfig{
		DefaultAction: RouteActionProxy,
		Rules: []RouteRule{{
			ID:             "reloaded-block",
			Name:           "Reloaded Block",
			DomainSuffixes: []string{"target.test"},
			Action:         RouteActionBlock,
		}},
	}, SplitTunnelConfig{})
	if err != nil || !rel.Applied || rel.Status != RoutingStatusActive || rel.PolicyRevision != 2 {
		t.Fatalf("ReloadRouting failed: (%+v, %v)", rel, err)
	}
	if dec, active := eng.EvaluateActiveRoute(RouteTarget{Network: "tcp", Host: "target.test"}); !active || dec.Action != RouteActionBlock {
		t.Fatalf("post-reload active route mismatch: (%+v, active=%v)", dec, active)
	}

	// Attempt invalid reload (unknown server target) -> MUST fail & keep rev=2 block policy working!
	badRel, err := eng.ReloadRouting(&RoutingConfig{
		DefaultAction: RouteActionProxy,
		Rules: []RouteRule{{
			ID:             "bad-srv",
			DomainSuffixes: []string{"target.test"},
			Action:         ServerAction("non-existent-server"),
		}},
	}, SplitTunnelConfig{})
	if err == nil || badRel.Applied {
		t.Fatalf("expected invalid ReloadRouting to fail, got (%+v, %v)", badRel, err)
	}
	if dec, active := eng.EvaluateActiveRoute(RouteTarget{Network: "tcp", Host: "target.test"}); !active || dec.Action != RouteActionBlock {
		t.Fatalf("failed reload corrupted working active policy! got (%+v, active=%v)", dec, active)
	}
}
