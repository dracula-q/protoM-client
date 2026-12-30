package profiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/net/idna"
)

func TestUpgradeObsoleteBuiltinDescriptionOnly(t *testing.T) {
	stored := BuiltinRuleSetTemplates()
	custom := "My custom explanation"
	for i := range stored {
		switch stored[i].ID {
		case BuiltinRuleSetProxyAntiZapretID:
			stored[i].Description = "Route Antizapret blocked domains & IP ranges via VPN (antizapret.srs; best paired with Default = Direct)."
		case BuiltinRuleSetProxyChinaBlockedID:
			stored[i].Description = custom
		}
	}
	got, changed := mergeBuiltinRuleSetTemplates(stored)
	if !changed {
		t.Fatal("obsolete built-in description wasn't upgraded")
	}
	for _, rs := range got {
		if rs.ID == BuiltinRuleSetProxyAntiZapretID && strings.Contains(rs.Description, "Default = Direct") {
			t.Errorf("obsolete direct fallback promise: %s", rs.Description)
		}
		if rs.ID == BuiltinRuleSetProxyChinaBlockedID && rs.Description != custom {
			t.Errorf("lost user's description: %q", rs.Description)
		}
	}
	if _, changed := mergeBuiltinRuleSetTemplates(got); changed {
		t.Error("description migration is not idempotent")
	}
}

func TestPresetSearchSeparatesMatchActionFromVPNFallback(t *testing.T) {
	templates := map[string]string{}
	for _, rs := range BuiltinRuleSetTemplates() {
		templates[rs.ID] = rs.DefaultAction
	}
	entries := map[string]CatalogEntry{}
	for _, entry := range SearchRoutingCatalog("", nil) {
		if entry.Kind == "preset" {
			entries[entry.ID] = entry
		}
	}
	for _, p := range RoutingPresetCatalog() {
		// Presets contain an explicit LAN exception plus their named group.
		// Global Proxy contains the LAN exception only.
		mainGroup := p.RuleSetIDs[len(p.RuleSetIDs)-1]
		want := templates[mainGroup]
		e, ok := entries[p.ID]
		if !ok || want == "" || e.DefaultAction != want || e.CatchAllAction != RouteActionProxy {
			t.Errorf("%s: catalog match=%q fallback=%q; want %q and VPN", p.ID, e.DefaultAction, e.CatchAllAction, want)
		}
	}
}

func TestThroneCatalogTemplatesPresetsIDNAndSeamlessStoreMerge(t *testing.T) {
	templates := BuiltinRuleSetTemplates()
	wantIDs := []string{
		BuiltinRuleSetBypassLANID,
		BuiltinRuleSetBypassRUID,
		BuiltinRuleSetProxyAntiZapretID,
		BuiltinRuleSetProxyRefilterID,
		BuiltinRuleSetProxyRUBlockedID,
		BuiltinRuleSetBypassIranID,
		BuiltinRuleSetBypassChinaID,
		BuiltinRuleSetProxyChinaBlockedID,
		BuiltinRuleSetBlockAdsID,
	}
	if len(templates) != len(wantIDs) {
		t.Fatalf("len(BuiltinRuleSetTemplates()) = %d, want %d", len(templates), len(wantIDs))
	}
	for i, wantID := range wantIDs {
		rs := templates[i]
		if rs.ID != wantID {
			t.Fatalf("template[%d].ID = %q, want %q", i, rs.ID, wantID)
		}
		if wantID == BuiltinRuleSetBypassLANID {
			if !rs.Enabled {
				t.Fatal("builtin-bypass-lan must be enabled by default")
			}
		} else {
			if rs.Enabled {
				t.Fatalf("%s must be disabled by default", rs.ID)
			}
			if len(rs.EffectiveRemoteURLs()) == 0 {
				t.Fatalf("%s must configure upstream EffectiveRemoteURLs()", rs.ID)
			}
			enCov := rs.CoverageSummary("en")
			ruCov := rs.CoverageSummary("ru")
			if !strings.Contains(enCov, "HTTPS") || !strings.Contains(ruCov, "HTTPS") {
				t.Fatalf("%s CoverageSummary missing HTTPS update guidance: en=%q ru=%q", rs.ID, enCov, ruCov)
			}
		}
	}

	// Verify IDN Punycode (.рф -> xn--p1ai, госуслуги.рф -> xn--c1aaceme9acfqh.xn--p1ai)
	// and Throne prefixes (domain:, full:, suffix:, keyword:, ip:, cidr:, +., *.).
	wantGosuslugi, _ := idna.Lookup.ToASCII("госуслуги.рф")
	wantSberbank, _ := idna.Lookup.ToASCII("сбербанк.рф")
	wantPresident, _ := idna.Lookup.ToASCII("президент.рф")
	wantKwGosuslugi, _ := idna.Lookup.ToASCII("госуслуги")
	for _, tc := range []struct {
		inMT   string
		inVal  string
		wantMT string
		wantV  string
	}{
		{RouteMatchDomain, ".рф", RouteMatchDomain, "xn--p1ai"},
		{RouteMatchDomain, "госуслуги.рф", RouteMatchDomain, wantGosuslugi},
		{RouteMatchDomain, "+.Сбербанк.рф", RouteMatchDomain, wantSberbank},
		{RouteMatchDomain, "domain:yandex.ru", RouteMatchDomain, "yandex.ru"},
		{RouteMatchDomain, "suffix:*.vk.com", RouteMatchDomain, "vk.com"},
		{RouteMatchDomain, "full:api.gosuslugi.ru", RouteMatchDomainExact, "api.gosuslugi.ru"},
		{RouteMatchDomain, "exact:ПРЕЗИДЕНТ.РФ", RouteMatchDomainExact, wantPresident},
		{RouteMatchDomain, "keyword:госуслуги", RouteMatchDomainKeyword, wantKwGosuslugi},
		{RouteMatchDomain, "ip:77.88.8.8", RouteMatchCIDR, "77.88.8.8/32"},
		{RouteMatchDomain, "cidr:5.255.255.0/24", RouteMatchCIDR, "5.255.255.0/24"},
		{"", "185.15.56.42/24", RouteMatchCIDR, "185.15.56.0/24"},
	} {
		gotMT, gotV, err := NormalizeRouteRuleInput(tc.inMT, tc.inVal)
		if err != nil {
			t.Fatalf("NormalizeRouteRuleInput(%q, %q) failed: %v", tc.inMT, tc.inVal, err)
		}
		if gotMT != tc.wantMT || gotV != tc.wantV {
			t.Fatalf("NormalizeRouteRuleInput(%q, %q) = (%q, %q), want (%q, %q)", tc.inMT, tc.inVal, gotMT, gotV, tc.wantMT, tc.wantV)
		}
	}

	// Verify InspectRuleSetLines handles IDN .рф, Throne syntax, Re:filter .lst lines, and inline trailing comments.
	rep := InspectRuleSetLines(strings.Join([]string{
		"; Re:filter list header",
		".рф # Cyrillic TLD",
		"+.госуслуги.рф",
		"domain:sberbank.ru",
		"full:login.mos.ru",
		"keyword:tinkoff",
		"ip:77.88.8.1",
		"cidr:185.15.56.0/22",
	}, "\n"))
	if len(rep.Errors) != 0 {
		t.Fatalf("unexpected InspectRuleSetLines errors: %+v", rep.Errors)
	}
	if !slices.Contains(rep.Entries.Suffixes, "xn--p1ai") || !slices.Contains(rep.Entries.Suffixes, wantGosuslugi) {
		t.Fatalf("IDN .рф suffixes missing: %+v", rep.Entries.Suffixes)
	}
	if !slices.Equal(rep.Entries.Domains, []string{"login.mos.ru"}) || !slices.Equal(rep.Entries.CIDRs, []string{"77.88.8.1/32", "185.15.56.0/22"}) {
		t.Fatalf("unexpected parsed entries: %+v", rep.Entries)
	}

	// Verify seamless merge of newly added built-in templates into an OLDER pre-existing store on disk!
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	oldIndex := indexFile{
		SchemaVersion:  SchemaVersion,
		Revision:       3,
		BuiltinsSeeded: true,
		RuleSets: []RuleSet{
			{
				ID:            BuiltinRuleSetBypassLANID,
				Name:          "Bypass LAN / Private",
				Source:        RuleSetSourceBuiltin,
				TemplateKey:   "bypass_lan",
				BuiltIn:       true,
				Enabled:       false, // user explicitly turned Bypass LAN off!
				DefaultAction: RouteActionDirect,
				Suffixes:      []string{"local"},
			},
			{
				ID:            BuiltinRuleSetBypassIranID,
				Name:          "Bypass Iran",
				Source:        RuleSetSourceBuiltin,
				TemplateKey:   "bypass_iran",
				BuiltIn:       true,
				Enabled:       true, // user explicitly turned Bypass Iran on and customized suffixes!
				DefaultAction: RouteActionDirect,
				Suffixes:      []string{"ir", "mycustom.ir"},
			},
		},
	}
	rawOld, err := json.MarshalIndent(oldIndex, "", "  ")
	if err != nil {
		t.Fatalf("marshal old index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), rawOld, 0o600); err != nil {
		t.Fatalf("write old profiles.json: %v", err)
	}

	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore on older index: %v", err)
	}
	mergedSets := store.ListRuleSets()
	if len(mergedSets) != len(wantIDs) {
		t.Fatalf("ListRuleSets() on older store returned %d sets, want %d", len(mergedSets), len(wantIDs))
	}
	lanAfter, _ := store.GetRuleSet(BuiltinRuleSetBypassLANID)
	if lanAfter.Enabled || !slices.Equal(lanAfter.Suffixes, []string{"local"}) {
		t.Fatalf("existing user-disabled Bypass LAN overwritten: %+v", lanAfter)
	}
	iranAfter, _ := store.GetRuleSet(BuiltinRuleSetBypassIranID)
	if !iranAfter.Enabled || !slices.Contains(iranAfter.Suffixes, "mycustom.ir") {
		t.Fatalf("existing user-edited Bypass Iran overwritten: %+v", iranAfter)
	}
	if len(iranAfter.EffectiveRemoteURLs()) != 2 {
		t.Fatalf("expected backfilled MetaCubeX RemoteURLs on older Bypass Iran, got %v", iranAfter.EffectiveRemoteURLs())
	}

	// Verify ApplyRoutingPreset across presets preserves custom personal RoutingRules & enables attached sets!
	srv, err := store.AddServerFromLink(sampleLink("Frankfurt", "198.51.100.77:443", 0x77).String(), "Frankfurt", "", nil)
	if err != nil {
		t.Fatalf("AddServerFromLink: %v", err)
	}
	prof, err := store.CreateProfile(ProfileSpec{
		Name:      "Preset Test",
		ServerIDs: []string{srv.ID},
		RoutingRules: []RouteRule{
			{
				ID:        "r-personal",
				Enabled:   true,
				MatchType: RouteMatchDomainExact,
				Value:     "mywork.internal.corp",
				Action:    RouteActionDirect,
				Comment:   "keep personal rule",
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	// Apply "Bypass Russia" as a decoupled layer (R1): preserves personal DefaultRouteAction & RoutingRules
	// and NEVER mutates global RuleSet.Enabled!
	profRU, err := store.ApplyRoutingPreset(prof.ID, PresetBypassRussia)
	if err != nil {
		t.Fatalf("ApplyRoutingPreset(BypassRussia): %v", err)
	}
	if effAct, _, _ := ResolveEffectiveCatchAll(profRU, RouteActionProxy); effAct != RouteActionProxy {
		t.Fatalf("BypassRussia effective catch-all = %q, want proxy", effAct)
	}
	if profRU.DefaultRouteAction != "" {
		t.Fatalf("BypassRussia overwrote personal DefaultRouteAction = %q, want empty", profRU.DefaultRouteAction)
	}
	if !slices.Equal(profRU.RuleSetIDs, []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetBypassRUID}) {
		t.Fatalf("BypassRussia RuleSetIDs = %v", profRU.RuleSetIDs)
	}
	if len(profRU.RoutingRules) != 1 || profRU.RoutingRules[0].Value != "mywork.internal.corp" {
		t.Fatalf("personal RoutingRules lost during ApplyRoutingPreset: %+v", profRU.RoutingRules)
	}
	ruSet, _ := store.GetRuleSet(BuiltinRuleSetBypassRUID)
	if ruSet.Enabled {
		t.Fatalf("R1 isolation: ApplyRoutingPreset must NOT mutate global RuleSet.Enabled on BypassRUID")
	}
	if RuleSetAttachmentStatus(ruSet, profRU) != RuleSetStatusActive {
		t.Fatalf("expected Bypass Russia active on profRU, got %s", RuleSetAttachmentStatus(ruSet, profRU))
	}
	if gotPreset := DetectActiveRoutingPreset(profRU, store.ListRuleSets()); gotPreset != PresetBypassRussia {
		t.Fatalf("DetectActiveRoutingPreset = %q, want %q", gotPreset, PresetBypassRussia)
	}

	// Switch to "Proxy AntiZapret" -> effective catch-all remains VPN, personal rule preserved,
	// global RuleSet.Enabled still untouched!
	profAZ, err := store.ApplyRoutingPreset(prof.ID, PresetProxyAntiZapret)
	if err != nil {
		t.Fatalf("ApplyRoutingPreset(ProxyAntiZapret): %v", err)
	}
	if effAct, _, _ := ResolveEffectiveCatchAll(profAZ, RouteActionProxy); effAct != RouteActionProxy {
		t.Fatalf("ProxyAntiZapret effective catch-all = %q, want VPN", effAct)
	}
	if !slices.Equal(profAZ.RuleSetIDs, []string{BuiltinRuleSetBypassLANID, BuiltinRuleSetProxyAntiZapretID}) {
		t.Fatalf("unexpected ProxyAntiZapret RuleSetIDs: %+v", profAZ.RuleSetIDs)
	}
	if len(profAZ.RoutingRules) != 1 || profAZ.RoutingRules[0].Comment != "keep personal rule" {
		t.Fatalf("personal rule lost after second preset switch: %+v", profAZ.RoutingRules)
	}
	azSet, _ := store.GetRuleSet(BuiltinRuleSetProxyAntiZapretID)
	if azSet.Enabled || RuleSetAttachmentStatus(azSet, profAZ) != RuleSetStatusActive {
		t.Fatalf("expected AntiZapret set active on profile without global mutation, got enabled=%v status=%s", azSet.Enabled, RuleSetAttachmentStatus(azSet, profAZ))
	}
	if RuleSetAttachmentStatus(ruSet, profAZ) != RuleSetStatusAttachedDisabled {
		t.Fatalf("expected Bypass Russia layer disabled (attached_disabled) after switching to AntiZapret, got %s", RuleSetAttachmentStatus(ruSet, profAZ))
	}
}

func TestMirrorURLRewritingAndMultiURLMultiFormatFetchWithFallback(t *testing.T) {
	const ghRaw = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ru.json"
	if got := RewriteRuleSetMirrorURL(ghRaw, "direct"); got != ghRaw {
		t.Fatalf("direct mirror changed URL: %q", got)
	}
	if got := RewriteRuleSetMirrorURL(ghRaw, "jsdelivr_fastly"); got != "https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@sing/geo/geosite/category-ru.json" {
		t.Fatalf("jsdelivr_fastly URL = %q", got)
	}
	if got := RewriteRuleSetMirrorURL(ghRaw, "jsdelivr_cf"); got != "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@sing/geo/geosite/category-ru.json" {
		t.Fatalf("jsdelivr_cf URL = %q", got)
	}
	const nonGH = "https://rules.example.org/custom/list.lst"
	if got := RewriteRuleSetMirrorURL(nonGH, "jsdelivr_fastly"); got != nonGH {
		t.Fatalf("non-GitHub URL modified by mirror rewrite: %q", got)
	}
	// Modern GitHub raw links with refs/heads/ and refs/tags/ must strip refs/{heads,tags}/ so jsDelivr does not 404!
	const ghRefsHeads = "https://raw.githubusercontent.com/1andrevich/Re-filter-lists/refs/heads/main/domains_all.lst"
	if got := RewriteRuleSetMirrorURL(ghRefsHeads, "jsdelivr_fastly"); got != "https://fastly.jsdelivr.net/gh/1andrevich/Re-filter-lists@main/domains_all.lst" {
		t.Fatalf("refs/heads mirror rewrite = %q", got)
	}
	const ghRefsTags = "https://raw.githubusercontent.com:443/MetaCubeX/meta-rules-dat/refs/tags/v2026.12/geo/geoip/ru.json"
	if got := RewriteRuleSetMirrorURL(ghRefsTags, "jsdelivr_cf"); got != "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@v2026.12/geo/geoip/ru.json" {
		t.Fatalf("refs/tags mirror rewrite = %q", got)
	}
	// SSRF host guard must catch trailing-dot localhost. / sub.localhost. and CGNAT 100.64.0.0/10!
	for _, privHost := range []string{"localhost", "localhost.", "sub.localhost.", "127.0.0.1", "100.64.1.2", "[::1]"} {
		if !isPrivateOrLocalRuleSetHost(privHost) {
			t.Fatalf("isPrivateOrLocalRuleSetHost(%q) = false, want true", privHost)
		}
	}
	if isPrivateOrLocalRuleSetHost("raw.githubusercontent.com") {
		t.Fatal("raw.githubusercontent.com falsely classified as private/local")
	}

	// DeleteRuleSet must protect built-in RuleSets (never unlink & resurrect) and unlink custom sets case-insensitively!
	delStore, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore delStore: %v", err)
	}
	if err := delStore.DeleteRuleSet(BuiltinRuleSetBypassIranID, true); !errors.Is(err, ErrBuiltinRuleSetProtected) {
		t.Fatalf("DeleteRuleSet(builtin) err = %v, want ErrBuiltinRuleSetProtected", err)
	}
	delSrv, _ := delStore.AddServerFromLink(sampleLink("S1", "198.51.100.88:443", 0x88).String(), "S1", "", nil)
	customDelRS, err := delStore.UpsertRuleSet(RuleSet{
		ID:       "custom-case-id",
		Name:     "Custom Case Set",
		Source:   RuleSetSourceManual,
		Enabled:  true,
		Suffixes: []string{"custom.example"},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet custom: %v", err)
	}
	delProf, err := delStore.CreateProfile(ProfileSpec{
		Name:       "Case Unlink Profile",
		ServerIDs:  []string{delSrv.ID},
		RuleSetIDs: []string{customDelRS.ID},
		RoutingRules: []RouteRule{{
			ID:        "r-custom-set",
			Enabled:   true,
			MatchType: RouteMatchRuleSet,
			Value:     customDelRS.ID,
			Action:    RouteActionDirect,
		}},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := delStore.DeleteRuleSet("CUSTOM-CASE-ID", false); !errors.Is(err, ErrRuleSetInUse) {
		t.Fatalf("DeleteRuleSet(uppercase, unlink=false) err = %v, want ErrRuleSetInUse", err)
	}
	if err := delStore.DeleteRuleSet("CUSTOM-CASE-ID", true); err != nil {
		t.Fatalf("DeleteRuleSet(uppercase, unlink=true): %v", err)
	}
	afterDelProf, _ := delStore.GetMeta(delProf.ID)
	if len(afterDelProf.RuleSetIDs) != 0 || len(afterDelProf.RoutingRules) != 0 {
		t.Fatalf("expected case-insensitive unlink to clean RuleSetIDs and RoutingRules, got %+v", afterDelProf)
	}

	// Build a local TLS server serving:
	// - /geosite.json (sing-box JSON using BOTH single string AND []string fields in rules[]!)
	// - /geoip.srs (binary sing-box .srs IPSet)
	// - /refilter.lst (plain text Re:filter list with IDN .рф)
	var failSecond atomic.Bool
	var srsStream bytes.Buffer
	writeUvarint(&srsStream, 1)
	srsStream.WriteByte(srsRuleTypeDefault)
	srsStream.WriteByte(srsItemIPCIDR)
	srsStream.Write(encodeTestIPSet([]testIPRange{
		{FromTo("77.88.0.0", "77.88.255.255").from, FromTo("77.88.0.0", "77.88.255.255").to},
	}))
	srsStream.WriteByte(srsItemFinal)
	srsStream.WriteByte(0)
	srsPayload := buildTestSRSPayload(2, srsStream.Bytes())

	tlsSRV := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/geosite.json":
			// Notice single string for "domain" and "domain_keyword", array for "domain_suffix"!
			_, _ = w.Write([]byte(`{
				"version": 2,
				"rules": [
					{
						"domain": "api.gosuslugi.ru",
						"domain_suffix": [".ru", ".рф", "sberbank.ru"],
						"domain_keyword": "yandex",
						"domain_regex": "^ignored\\.regex$"
					}
				]
			}`))
		case "/geoip.srs":
			if failSecond.Load() {
				http.Error(w, "upstream 503", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write(srsPayload)
		case "/refilter.lst":
			_, _ = w.Write([]byte("gosuslugi.ru\n5.255.255.0/24\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSRV.Close()

	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	multiRS, err := store.UpsertRuleSet(RuleSet{
		ID:            "custom-multi-ru",
		Name:          "Multi-Format RU",
		Source:        RuleSetSourceRemote,
		Enabled:       false,
		DefaultAction: RouteActionDirect,
		RemoteURLs: []string{
			tlsSRV.URL + "/geosite.json",
			tlsSRV.URL + "/geoip.srs",
			tlsSRV.URL + "/refilter.lst",
		},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet multi: %v", err)
	}
	if len(multiRS.EffectiveRemoteURLs()) != 3 {
		t.Fatalf("EffectiveRemoteURLs = %v, want 3 URLs", multiRS.EffectiveRemoteURLs())
	}

	updated, prev, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), multiRS.ID, RemoteRuleSetFetchOptions{
		HTTPClient: tlsSRV.Client(),
		Mirror:     "jsdelivr_fastly",
	})
	if err != nil {
		t.Fatalf("UpdateRemoteRuleSetWithOptions(3 formats): %v", err)
	}
	if updated.Enabled {
		t.Fatal("UpdateRemoteRuleSetWithOptions must NOT auto-enable a disabled RuleSet")
	}
	if !slices.Equal(updated.Domains, []string{"api.gosuslugi.ru"}) {
		t.Fatalf("merged Domains = %v", updated.Domains)
	}
	for _, wantSuf := range []string{"ru", "xn--p1ai", "sberbank.ru", "gosuslugi.ru"} {
		if !slices.Contains(updated.Suffixes, wantSuf) {
			t.Fatalf("merged Suffixes %v missing %q", updated.Suffixes, wantSuf)
		}
	}
	if !slices.Equal(updated.Keywords, []string{"yandex"}) {
		t.Fatalf("merged Keywords = %v", updated.Keywords)
	}
	if !slices.Equal(updated.CIDRs, []string{"77.88.0.0/16", "5.255.255.0/24"}) {
		t.Fatalf("merged CIDRs = %v", updated.CIDRs)
	}
	if prev.NextCount != updated.EntryCount() || len(prev.RemoteURLs) != 3 {
		t.Fatalf("unexpected preview summary: %+v", prev)
	}

	// Now make the 2nd URL (/geoip.srs) fail with HTTP 503 -> entire multi-URL update MUST abort
	// and preserve the last-known-good merged entries untouched!
	failSecond.Store(true)
	if _, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), multiRS.ID, RemoteRuleSetFetchOptions{
		HTTPClient: tlsSRV.Client(),
	}); !errors.Is(err, ErrRuleSetHTTPStatus) {
		t.Fatalf("expected ErrRuleSetHTTPStatus when 2nd URL fails, got %v", err)
	}
	stillIntact, err := store.GetRuleSet(multiRS.ID)
	if err != nil {
		t.Fatalf("GetRuleSet after failed multi-URL fetch: %v", err)
	}
	if stillIntact.EntryCount() != updated.EntryCount() || len(stillIntact.CIDRs) != 2 {
		t.Fatalf("last-known-good RuleSet corrupted after partial multi-URL failure: %+v", stillIntact)
	}
}

func FromTo(from, to string) testIPRange {
	return testIPRange{
		from: mustParseAddr(from),
		to:   mustParseAddr(to),
	}
}

func mustParseAddr(s string) (ip netip.Addr) {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return ip
}
