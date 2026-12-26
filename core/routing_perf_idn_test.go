package core_test

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/dracula-q/protoM-client/core"
)

func TestRouterAndSplitMatcher_IDNPunycodeAndTLDZones(t *testing.T) {
	// 1. core.Router with Cyrillic TLD zone (.рф / рф), exact Cyrillic domain,
	//    subdomain-only wildcard, keyword, and ASCII TLD zones (.ru, .ir, .cn).
	cfg := core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:      "exact-gosuslugi",
				Name:    "Gosuslugi Exact",
				Domains: []string{"full:госуслуги.рф"},
				Action:  core.RouteActionBlock,
			},
			{
				ID:             "zone-rf",
				Name:           "RF Zone",
				DomainSuffixes: []string{".рф"},
				Action:         core.RouteActionDirect,
			},
			{
				ID:      "zone-ru-plus",
				Name:    "RU Zone",
				Domains: []string{"+.ru", "domain:ir", ".cn"},
				Action:  core.RouteActionDirect,
			},
			{
				ID:      "sub-only-idn",
				Name:    "Subdomain Only IDN",
				Domains: []string{"*.пример.рф"},
				Action:  core.RouteActionProxy,
			},
			{
				ID:             "kw-idn",
				Name:           "Keyword IDN",
				DomainKeywords: []string{"президент"},
				Action:         core.RouteActionDirect,
			},
		},
		DefaultAction: core.RouteActionProxy,
	}

	r, err := core.NewRouter(cfg)
	if err != nil {
		t.Fatalf("NewRouter IDN: %v", err)
	}

	cases := []struct {
		host   string
		want   core.RouteAction
		ruleID string
	}{
		// Exact Cyrillic match in Unicode, uppercase Unicode, and Punycode (госуслуги.рф -> xn--c1aapkosapc.xn--p1ai)
		{"госуслуги.рф", core.RouteActionBlock, "exact-gosuslugi"},
		{"ГОСУСЛУГИ.РФ.", core.RouteActionBlock, "exact-gosuslugi"},
		{"xn--c1aapkosapc.xn--p1ai", core.RouteActionBlock, "exact-gosuslugi"},
		// Subdomain of госуслуги.рф falls through exact rule to .рф suffix zone
		{"lk.госуслуги.рф", core.RouteActionDirect, "zone-rf"},
		{"lk.xn--c1aapkosapc.xn--p1ai", core.RouteActionDirect, "zone-rf"},
		// Bare TLD apex and arbitrary Cyrillic/ASCII subdomains under .рф
		{"рф", core.RouteActionDirect, "zone-rf"},
		{"xn--p1ai", core.RouteActionDirect, "zone-rf"},
		{"почта.рф", core.RouteActionDirect, "zone-rf"},
		{"sub.xn--80a1acny.xn--p1ai", core.RouteActionDirect, "zone-rf"},
		// Single-label TLD zones .ru, .ir, .cn
		{"ya.ru", core.RouteActionDirect, "zone-ru-plus"},
		{"a.b.c.ya.ru", core.RouteActionDirect, "zone-ru-plus"},
		{"ru", core.RouteActionDirect, "zone-ru-plus"},
		{"example.ir", core.RouteActionDirect, "zone-ru-plus"},
		{"a.b.example.cn", core.RouteActionDirect, "zone-ru-plus"},
		// Unmatched external domain -> default proxy
		{"example.com", core.RouteActionProxy, ""},
		{"notru.com", core.RouteActionProxy, ""},
		// Keyword IDN matching punycode label
		{"президент.example.com", core.RouteActionDirect, "kw-idn"},
	}

	for _, tc := range cases {
		dec := r.Evaluate(core.RouteTarget{Network: "tcp", Host: tc.host})
		if dec.Action != tc.want || dec.RuleID != tc.ruleID {
			t.Errorf("Router.Evaluate(%q) = {Action:%q RuleID:%q}, want {Action:%q RuleID:%q}",
				tc.host, dec.Action, dec.RuleID, tc.want, tc.ruleID)
		}
	}

	// DNS cache with Cyrillic domain -> IP lookup matches .рф rule.
	ip := netip.MustParseAddr("198.51.100.55")
	r.RecordDNS("кремль.рф", []netip.Addr{ip}, time.Minute)
	if dec := r.Evaluate(core.RouteTarget{Network: "tcp", IP: ip}); dec.Action != core.RouteActionDirect || dec.RuleID != "zone-rf" {
		t.Fatalf("DNS-cached Cyrillic host did not match .рф zone: %+v", dec)
	}

	// 2. core.SplitMatcher IDN + TLD consistency (including *.рф subdomain-only).
	sm, err := core.NewSplitMatcher(core.SplitTunnelConfig{
		Mode:    core.SplitTunnelExclude,
		Domains: []string{".рф", "ru", "*.пример.example"},
	})
	if err != nil {
		t.Fatalf("NewSplitMatcher IDN: %v", err)
	}
	if !sm.ShouldDirect("госуслуги.рф", netip.Addr{}) {
		t.Fatal("SplitMatcher: expected госуслуги.рф to go direct")
	}
	if !sm.ShouldDirect("xn--c1aapkosapc.xn--p1ai", netip.Addr{}) {
		t.Fatal("SplitMatcher: expected punycode госуслуги.рф to go direct")
	}
	if !sm.ShouldDirect("рф", netip.Addr{}) || !sm.ShouldDirect("xn--p1ai", netip.Addr{}) {
		t.Fatal("SplitMatcher: expected рф / xn--p1ai apex to go direct")
	}
	if !sm.ShouldDirect("mail.ya.ru", netip.Addr{}) {
		t.Fatal("SplitMatcher: expected mail.ya.ru to go direct")
	}
	if sm.ShouldDirect("пример.example", netip.Addr{}) {
		t.Fatal("SplitMatcher: *.пример.example must NOT match apex")
	}
	if !sm.ShouldDirect("sub.пример.example", netip.Addr{}) {
		t.Fatal("SplitMatcher: *.пример.example must match subdomain")
	}
	if sm.ShouldDirect("example.org", netip.Addr{}) {
		t.Fatal("SplitMatcher: example.org must not go direct")
	}
}

func TestRouter_DesktopAppMatchingAndDefaultActions(t *testing.T) {
	cfg := core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:     "app-basename",
				Name:   "Firefox Basename",
				Apps:   []string{"firefox"},
				Action: core.RouteActionDirect,
			},
			{
				ID:     "app-exe",
				Name:   "Chrome Exe",
				Apps:   []string{"Chrome.EXE"},
				Action: core.RouteActionDirect,
			},
			{
				ID:     "app-exact-unix",
				Name:   "Exact Curl Path",
				Apps:   []string{"/usr/bin/curl"},
				Action: core.RouteActionDirect,
			},
			{
				ID:     "app-exact-win",
				Name:   "Exact Win Path",
				Apps:   []string{`C:\Program Files\Telegram Desktop\Telegram.exe`},
				Action: core.RouteActionDirect,
			},
			{
				ID:     "app-path-suffix",
				Name:   "Path Suffix",
				Apps:   []string{"CustomBrowser/browser.exe"},
				Action: core.RouteActionDirect,
			},
			{
				ID:     "app-android",
				Name:   "Android Package",
				Apps:   []string{"com.whatsapp"},
				Action: core.RouteActionDirect,
			},
		},
		DefaultAction: core.RouteActionProxy,
	}

	r, err := core.NewRouter(cfg)
	if err != nil {
		t.Fatalf("NewRouter Apps: %v", err)
	}
	if !r.HasAppRules() {
		t.Fatal("expected Router.HasAppRules() == true")
	}

	cases := []struct {
		app    string
		want   core.RouteAction
		ruleID string
	}{
		// Basename with/without .exe, case-insensitive, Linux & Windows paths
		{"firefox", core.RouteActionDirect, "app-basename"},
		{"FIREFOX.EXE", core.RouteActionDirect, "app-basename"},
		{"/usr/lib/firefox/firefox", core.RouteActionDirect, "app-basename"},
		{`C:\Program Files\Mozilla Firefox\firefox.exe`, core.RouteActionDirect, "app-basename"},
		{"/usr/bin/firefox-esr", core.RouteActionProxy, ""}, // must NOT falsely match substring!
		// Rule with .exe matches Linux binary without .exe and Windows binary with .exe
		{"/opt/google/chrome/chrome", core.RouteActionDirect, "app-exe"},
		{`C:\Program Files\Google\Chrome\Application\chrome.exe`, core.RouteActionDirect, "app-exe"},
		// Exact Unix path does not match different directory
		{"/usr/bin/curl", core.RouteActionDirect, "app-exact-unix"},
		{"/opt/local/curl", core.RouteActionProxy, ""},
		// Exact Windows path with normalized slashes (case-insensitive)
		{`c:/program files/telegram desktop/telegram.exe`, core.RouteActionDirect, "app-exact-win"},
		{`C:\Other\Telegram.exe`, core.RouteActionProxy, ""},
		// Relative slash path suffix matches at "/" boundary only
		{`C:\Users\alice\Apps\CustomBrowser\browser.exe`, core.RouteActionDirect, "app-path-suffix"},
		{`C:\Users\alice\Apps\MyCustomBrowser\browser.exe`, core.RouteActionProxy, ""},
		// Android package exact match
		{"com.whatsapp", core.RouteActionDirect, "app-android"},
		{"com.whatsapp.w4b", core.RouteActionProxy, ""},
	}

	for _, tc := range cases {
		dec := r.Evaluate(core.RouteTarget{Network: "tcp", Host: "example.com", App: tc.app})
		if dec.Action != tc.want || dec.RuleID != tc.ruleID {
			t.Errorf("Router.Evaluate(App=%q) = {Action:%q RuleID:%q}, want {Action:%q RuleID:%q}",
				tc.app, dec.Action, dec.RuleID, tc.want, tc.ruleID)
		}
	}

	// DefaultAction: direct with explicit Proxy rule (AntiZapret / Include style).
	directDefaultCfg := core.RoutingConfig{
		Rules: []core.RouteRule{
			{
				ID:             "proxy-blocked",
				Name:           "Blocked Sites",
				DomainSuffixes: []string{"blocked.example"},
				Action:         core.RouteActionProxy,
			},
			{
				ID:     "block-ads",
				Name:   "Ads",
				Domains: []string{"ads.example"},
				Action: core.RouteActionBlock,
			},
		},
		DefaultAction: core.RouteActionDirect,
	}
	rDir, err := core.NewRouter(directDefaultCfg)
	if err != nil {
		t.Fatalf("NewRouter DefaultAction=direct: %v", err)
	}
	if !rDir.Active() {
		t.Fatal("expected Active() == true for DefaultAction=direct")
	}
	if dec := rDir.Evaluate(core.RouteTarget{Host: "sub.blocked.example"}); dec.Action != core.RouteActionProxy || dec.RuleID != "proxy-blocked" {
		t.Fatalf("expected proxy rule match, got %+v", dec)
	}
	if dec := rDir.Evaluate(core.RouteTarget{Host: "ads.example"}); dec.Action != core.RouteActionBlock || dec.RuleID != "block-ads" {
		t.Fatalf("expected block rule match, got %+v", dec)
	}
	if dec := rDir.Evaluate(core.RouteTarget{Host: "normal.example"}); dec.Action != core.RouteActionDirect || dec.Matched {
		t.Fatalf("expected DefaultAction=direct fallback, got %+v", dec)
	}

	// DefaultAction: block with zero rules still Active().
	rBlk, err := core.NewRouter(core.RoutingConfig{DefaultAction: core.RouteActionBlock})
	if err != nil {
		t.Fatalf("NewRouter DefaultAction=block: %v", err)
	}
	if !rBlk.Active() {
		t.Fatal("expected Active() == true for DefaultAction=block")
	}
	if dec := rBlk.Evaluate(core.RouteTarget{Host: "anything.example"}); dec.Action != core.RouteActionBlock {
		t.Fatalf("expected DefaultAction=block, got %+v", dec)
	}
}

func TestRouter_HighScalePerformance_50kDomainsAnd10kCIDRs(t *testing.T) {
	const (
		numExact  = 25_000
		numSuffix = 25_000
		numV4     = 8_000
		numV6     = 2_000
	)

	exactDomains := make([]string, numExact)
	for i := range numExact {
		exactDomains[i] = fmt.Sprintf("exact-%d.site-%d.example.org", i, i%1000)
	}
	suffixDomains := make([]string, numSuffix+2)
	for i := range numSuffix {
		suffixDomains[i] = fmt.Sprintf("zone-%d.region.test", i)
	}
	suffixDomains[numSuffix] = "ru"
	suffixDomains[numSuffix+1] = "рф"

	cidrs := make([]string, 0, numV4+numV6)
	for i := range numV4 {
		// 100.64.0.0/10 .. 198.x.x.x spaced /24 blocks across 11.x.x.0/24 .. 42.x.x.0/24
		a := 11 + (i / 65536)
		b := (i / 256) % 256
		c := i % 256
		cidrs = append(cidrs, fmt.Sprintf("%d.%d.%d.0/24", a, b, c))
	}
	for i := range numV6 {
		cidrs = append(cidrs, fmt.Sprintf("2001:db8:%x::/48", i))
	}

	compileStart := time.Now()
	r, err := core.NewRouter(core.RoutingConfig{
		RuleSets: []core.RuleSet{
			{
				ID:             "large-regional",
				Name:           "Large Regional DB",
				Domains:        exactDomains,
				DomainSuffixes: suffixDomains,
				CIDRs:          cidrs,
			},
		},
		Rules: []core.RouteRule{
			{
				ID:       "r-regional",
				Name:     "Regional Direct",
				RuleSets: []string{"large-regional"},
				Action:   core.RouteActionDirect,
			},
		},
		DefaultAction: core.RouteActionProxy,
	})
	compileDur := time.Since(compileStart)
	if err != nil {
		t.Fatalf("NewRouter(50k domains + 10k CIDRs): %v", err)
	}
	t.Logf("Compiled 50,002 domains + 10,000 CIDRs in %v", compileDur)

	// Verify correctness at boundaries (first, middle, last, TLD, IDN, IPv4, IPv6, misses).
	mustMatch := []core.RouteTarget{
		{Network: "tcp", Host: "exact-0.site-0.example.org"},
		{Network: "tcp", Host: "exact-24999.site-999.example.org"},
		{Network: "tcp", Host: "a.b.c.zone-0.region.test"},
		{Network: "tcp", Host: "deep.sub.zone-24999.region.test"},
		{Network: "tcp", Host: "bank.ru"},
		{Network: "tcp", Host: "госуслуги.рф"},
		{Network: "tcp", IP: netip.MustParseAddr("11.0.0.42")},
		{Network: "tcp", IP: netip.MustParseAddr("11.31.63.254")}, // i=7999 -> b=31, c=63
		{Network: "tcp", IP: netip.MustParseAddr("2001:db8:0::1")},
		{Network: "tcp", IP: netip.MustParseAddr("2001:db8:7cf::ffff")}, // i=1999 = 0x7cf
	}
	for _, tgt := range mustMatch {
		if dec := r.Evaluate(tgt); dec.Action != core.RouteActionDirect || dec.RuleSet != "Large Regional DB" {
			t.Fatalf("expected Direct via Large Regional DB for %+v, got %+v", tgt, dec)
		}
	}

	mustMiss := []core.RouteTarget{
		{Network: "tcp", Host: "sub.exact-0.site-0.example.org"}, // exact rule must not match subdomain
		{Network: "tcp", Host: "miss.unknown-domain.example.net"},
		{Network: "tcp", IP: netip.MustParseAddr("8.8.8.8")},
		{Network: "tcp", IP: netip.MustParseAddr("11.31.64.1")}, // i=8000 (just past last /24)
		{Network: "tcp", IP: netip.MustParseAddr("2001:db8:7d0::1")},
	}
	for _, tgt := range mustMiss {
		if dec := r.Evaluate(tgt); dec.Action != core.RouteActionProxy {
			t.Fatalf("expected Proxy miss for %+v, got %+v", tgt, dec)
		}
	}

	// Benchmark evaluation latency across 5,000 mixed hits & misses (domain + IPv4 + IPv6).
	probes := []core.RouteTarget{
		{Network: "tcp", Host: "exact-12345.site-345.example.org"},
		{Network: "tcp", Host: "a.b.c.zone-19999.region.test"},
		{Network: "tcp", Host: "not-in-set.sub.example.com"},
		{Network: "tcp", IP: netip.MustParseAddr("11.15.200.7")},
		{Network: "tcp", IP: netip.MustParseAddr("203.0.113.9")},
		{Network: "tcp", IP: netip.MustParseAddr("2001:db8:3e8::42")},
		{Network: "tcp", IP: netip.MustParseAddr("2606:4700:4700::1111")},
	}
	const iters = 5000
	evalStart := time.Now()
	for i := range iters {
		_ = r.Evaluate(probes[i%len(probes)])
	}
	evalDur := time.Since(evalStart)
	avg := evalDur / iters
	t.Logf("Evaluated %d probes against 50k domains + 10k CIDRs in %v (avg %v/eval)", iters, evalDur, avg)
	// Even under -race detector, O(labels) + O(log N) evaluates in a few microseconds.
	if avg > 100*time.Microsecond {
		t.Fatalf("high-scale Router.Evaluate too slow: avg %v/eval (want < 100µs)", avg)
	}
}
