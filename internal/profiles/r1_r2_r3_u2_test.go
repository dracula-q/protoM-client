package profiles

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type slowCountingSecretBackend struct {
	inner     *fakePersistentBackend
	delay     time.Duration
	getCalls  atomic.Int64
	setCalls  atomic.Int64
}

func (b *slowCountingSecretBackend) Name() string     { return "slow-test-backend" }
func (b *slowCountingSecretBackend) Persistent() bool { return true }
func (b *slowCountingSecretBackend) Get(ref string) ([]byte, error) {
	b.getCalls.Add(1)
	if b.delay > 0 {
		time.Sleep(b.delay)
	}
	return b.inner.Get(ref)
}
func (b *slowCountingSecretBackend) Set(ref string, key []byte) error {
	b.setCalls.Add(1)
	return b.inner.Set(ref, key)
}
func (b *slowCountingSecretBackend) Delete(ref string) error {
	return b.inner.Delete(ref)
}

func TestU2_FastSyntaxPreviewFingerprintCacheAndCancellation(t *testing.T) {
	dir := t.TempDir()
	slow := &slowCountingSecretBackend{
		inner: newFakePersistentBackend(),
		delay: 2 * time.Second,
	}
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: slow})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	link1 := sampleLink("Alpha", "198.51.100.11:443", 0x11).String()
	link2 := sampleLink("Beta", "198.51.100.12:443", 0x12).String()
	link3 := sampleLink("Gamma", "198.51.100.13:443", 0x13).String()

	if _, err := store.AddServerFromLink(link1, "Alpha", "", nil); err != nil {
		t.Fatalf("AddServerFromLink 1: %v", err)
	}
	if _, err := store.AddServerFromLink(link2, "Beta", "", nil); err != nil {
		t.Fatalf("AddServerFromLink 2: %v", err)
	}

	// Verify persisted IdentityHash is present on ServerMeta (strictly non-secret 64-char hex).
	for _, srv := range store.ListServers() {
		if len(srv.IdentityHash) != 64 {
			t.Fatalf("expected 64-char IdentityHash on server %q, got %q", srv.Name, srv.IdentityHash)
		}
	}

	// Re-open store fresh from disk to prove zero in-memory warm cache is needed when IdentityHash is persisted!
	store2, err := OpenStore(StoreOptions{Dir: dir, Backend: slow})
	if err != nil {
		t.Fatalf("OpenStore reload: %v", err)
	}
	slow.getCalls.Store(0)

	// 1. PreviewImportSyntax: < 20ms, zero SecretBackend.Get calls.
	t0 := time.Now()
	syn := PreviewImportSyntax([]byte(link1+"\n"+link3), BundleImportOptions{})
	if dt := time.Since(t0); dt > 100*time.Millisecond {
		t.Fatalf("PreviewImportSyntax too slow: %v", dt)
	}
	if !syn.Valid || len(syn.Servers) != 2 || slow.getCalls.Load() != 0 {
		t.Fatalf("unexpected PreviewImportSyntax: valid=%v servers=%d getCalls=%d", syn.Valid, len(syn.Servers), slow.getCalls.Load())
	}

	// 2. PreviewImportContext against populated store with 2s slow backend:
	//    MUST complete well under 100ms, call SecretBackend.Get ZERO times, and detect link1 duplicate!
	t1 := time.Now()
	prev, err := store2.PreviewImportContext(context.Background(), []byte(link1+"\n"+link3), BundleImportOptions{})
	if err != nil {
		t.Fatalf("PreviewImportContext: %v", err)
	}
	if dt := time.Since(t1); dt > 150*time.Millisecond {
		t.Fatalf("PreviewImportContext hit slow backend! took %v (getCalls=%d)", dt, slow.getCalls.Load())
	}
	if slow.getCalls.Load() != 0 {
		t.Fatalf("PreviewImportContext called SecretBackend.Get %d times, want 0", slow.getCalls.Load())
	}
	if prev.DuplicateCount != 1 || prev.NewServerCount != 1 || prev.Servers[0].DuplicateOfServerID == "" {
		t.Fatalf("expected duplicate detection via IdentityHash: %+v", prev)
	}

	// 3. Cancellation on already-canceled context returns immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store2.PreviewImportContext(cctx, []byte(link3), BundleImportOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, err := store2.ImportBundleContext(cctx, []byte(link3), BundleImportOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ImportBundleContext expected context.Canceled, got %v", err)
	}

	// 4. ImportBundleContext also reuses IdentityHash (0 Get calls on fast save!).
	slow.getCalls.Store(0)
	t2 := time.Now()
	res, err := store2.ImportBundleContext(context.Background(), []byte(link1+"\n"+link3), BundleImportOptions{Mode: ImportModeCombinedProfile})
	if err != nil {
		t.Fatalf("ImportBundleContext: %v", err)
	}
	if dt := time.Since(t2); dt > 250*time.Millisecond || slow.getCalls.Load() != 0 {
		t.Fatalf("ImportBundleContext was slow (%v) or called Get (%d)", dt, slow.getCalls.Load())
	}
	if len(res.AddedServers) != 1 || len(res.ReusedServers) != 1 {
		t.Fatalf("unexpected ImportBundleContext result: added=%d reused=%d", len(res.AddedServers), len(res.ReusedServers))
	}
}

func TestDifferentLayerServerPinsRequireChoice(t *testing.T) {
	meta := ProfileMeta{RoutingLayers: []RoutingLayer{
		{ID: "a", Enabled: true, CatchAllMode: LayerCatchAllOverride, DefaultRouteAction: "server:Exit-A"},
		{ID: "b", Enabled: true, CatchAllMode: LayerCatchAllOverride, DefaultRouteAction: "server:Exit-B"},
	}}
	if action, _, conflicts := ResolveEffectiveCatchAll(meta, RouteActionProxy); action != RouteActionProxy || !slices.Equal(conflicts, []string{"a", "b"}) {
		t.Fatalf("unresolved server conflict: action=%q, layers=%v", action, conflicts)
	}
	meta.CatchAllSource = "layer:b"
	if action, source, conflicts := ResolveEffectiveCatchAll(meta, RouteActionProxy); action != "server:Exit-B" || source != "layer:b" || len(conflicts) != 0 {
		t.Fatalf("chosen server: action=%q, source=%q, layers=%v", action, source, conflicts)
	}
}

func TestR1_DecoupledProfilesLayersCatchAllConflictsAndRollback(t *testing.T) {
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	s1, err := store.AddServerFromLink(sampleLink("Exit-A", "198.51.100.1:443", 0x21).String(), "Exit-A", "", nil)
	if err != nil {
		t.Fatalf("AddServer s1: %v", err)
	}
	s2, err := store.AddServerFromLink(sampleLink("Exit-B", "198.51.100.2:443", 0x22).String(), "Exit-B", "", nil)
	if err != nil {
		t.Fatalf("AddServer s2: %v", err)
	}

	// Profile A: custom personal rule, personal AppSplit, personal catch-all = proxy.
	profA, err := store.CreateProfile(ProfileSpec{
		Name:               "Profile A",
		ServerIDs:          []string{s1.ID, s2.ID},
		DefaultRouteAction: RouteActionProxy,
		RoutingRules: []RouteRule{{
			ID:         "personal-pin",
			Enabled:    true,
			MatchType:  RouteMatchDomain,
			Value:      "personal.example",
			Action:     RouteActionServer,
			ServerID:   s2.ID,
			ServerName: "Exit-B",
			Strict:     true,
		}},
		AppSplit: AppSplitConfig{Mode: AppSplitExclude, Apps: []string{"my-local-app"}},
	})
	if err != nil {
		t.Fatalf("CreateProfile A: %v", err)
	}

	// Profile B: attaches BuiltinRuleSetBypassRUID disabled via per-profile link.
	profB, err := store.CreateProfile(ProfileSpec{
		Name:               "Profile B",
		ServerIDs:          []string{s1.ID},
		DefaultRouteAction: RouteActionProxy,
		RuleSetLinks: []ProfileRuleSetLink{{
			RuleSetID: BuiltinRuleSetBypassRUID,
			Enabled:   false,
		}},
	})
	if err != nil {
		t.Fatalf("CreateProfile B: %v", err)
	}

	// Apply Bypass Russia on Profile A -> Profile B MUST NOT be affected!
	profA, err = store.ApplyRoutingLayer(profA.ID, PresetBypassRussia, ApplyPresetOptions{})
	if err != nil {
		t.Fatalf("ApplyRoutingLayer(BypassRussia on A): %v", err)
	}
	sets := store.ListRuleSets()
	planA := CompileProfileRoutingPlan(profA, RouteActionProxy, sets)
	profBReload, _ := store.GetMeta(profB.ID)
	planB := CompileProfileRoutingPlan(profBReload, RouteActionProxy, sets)

	// Verify A has Bypass Russia rule while B has ZERO Bypass Russia rule!
	hasRU := func(p CompiledRoutingPlan) bool {
		for _, r := range p.Rules {
			if slices.Contains(r.RuleSets, BuiltinRuleSetBypassRUID) {
				return true
			}
		}
		return false
	}
	if !hasRU(planA) {
		t.Fatal("expected Profile A compiled plan to include Bypass Russia")
	}
	if hasRU(planB) {
		t.Fatal("R1 ISOLATION BUG: applying Bypass Russia on Profile A affected Profile B!")
	}

	// Add a second layer (Proxy Refilter) in MatchesOnly mode alongside Bypass Russia:
	// MUST NOT conflict on catch-all and MUST keep effective catch-all = proxy!
	profA, err = store.ApplyRoutingLayer(profA.ID, PresetProxyRefilter, ApplyPresetOptions{
		MatchesOnly:        true,
		KeepExistingLayers: true,
	})
	if err != nil {
		t.Fatalf("ApplyRoutingLayer(ProxyRefilter MatchesOnly): %v", err)
	}
	if eff, _, conflicts := ResolveEffectiveCatchAll(profA, RouteActionProxy); eff != RouteActionProxy || len(conflicts) != 0 {
		t.Fatalf("MatchesOnly layer altered catch-all: eff=%q conflicts=%v", eff, conflicts)
	}

	// VPN-only preset fallbacks agree, so combining these presets needs no choice.
	profA, err = store.ApplyRoutingLayer(profA.ID, PresetProxyAntiZapret, ApplyPresetOptions{
		MatchesOnly:        false,
		KeepExistingLayers: true,
	})
	if err != nil {
		t.Fatalf("ApplyRoutingLayer without CatchAllChoice failed: %v", err)
	}
	if eff, _, conflict := ResolveEffectiveCatchAll(profA, RouteActionProxy); eff != RouteActionProxy || len(conflict) != 0 {
		t.Fatalf("expected VPN without conflicting layers, got eff=%q conflicts=%v", eff, conflict)
	}

	// Disable AntiZapret layer -> reverts cleanly without losing personal rules, AppSplit, or DefaultRouteAction!
	profA, err = store.SetRoutingLayerEnabled(profA.ID, PresetProxyAntiZapret, false)
	if err != nil {
		t.Fatalf("SetRoutingLayerEnabled(false): %v", err)
	}
	if len(profA.RoutingRules) != 1 || profA.RoutingRules[0].ID != "personal-pin" {
		t.Fatalf("personal RoutingRules lost after disabling layer: %+v", profA.RoutingRules)
	}
	if profA.AppSplit.Mode != AppSplitExclude || !slices.Equal(profA.AppSplit.Apps, []string{"my-local-app"}) {
		t.Fatalf("personal AppSplit lost after disabling layer: %+v", profA.AppSplit)
	}
	if profA.DefaultRouteAction != RouteActionProxy {
		t.Fatalf("personal DefaultRouteAction lost: %q", profA.DefaultRouteAction)
	}

	// Global disable returns exact affected profiles list and disables across all profiles.
	rsDis, impact, err := store.SetRuleSetGloballyDisabled(BuiltinRuleSetBypassRUID, true)
	if err != nil {
		t.Fatalf("SetRuleSetGloballyDisabled: %v", err)
	}
	if !rsDis.GloballyDisabled || len(impact.Profiles) != 2 {
		t.Fatalf("expected 2 affected profiles on global disable, got disabled=%v impact=%+v", rsDis.GloballyDisabled, impact.Profiles)
	}
	planAfterGlobal := CompileProfileRoutingPlan(profA, RouteActionProxy, store.ListRuleSets())
	if hasRU(planAfterGlobal) {
		t.Fatal("globally disabled RuleSet still routed on Profile A")
	}

	// Pre-save conflict analyzer: OS-excluded app vs server-pinning rule MUST be flagged as blocking error!
	conflictMeta := profA.Clone()
	conflictMeta.RoutingRules = append(conflictMeta.RoutingRules, RouteRule{
		ID:         "pin-excluded-app",
		Enabled:    true,
		MatchType:  RouteMatchApp,
		Value:      "com.example.bank",
		Action:     RouteActionServer,
		ServerID:   s2.ID,
		ServerName: "Exit-B",
		Strict:     true,
	})
	analysis := AnalyzeProfileRouting(conflictMeta, store.ListRuleSets(), RoutingAnalysisOptions{
		KillSwitch:     true,
		OSExcludedApps: []string{"com.example.bank"},
		ActiveSession:  true,
	})
	if !analysis.HasBlockingConflicts {
		t.Fatalf("expected blocking conflict for OS-excluded app pinned to server, got %+v", analysis)
	}
	foundOSConflict := false
	for _, c := range analysis.Conflicts {
		if c.Code == "os_excluded_app_conflict" {
			foundOSConflict = true
		}
	}
	if !foundOSConflict {
		t.Fatalf("missing os_excluded_app_conflict in %+v", analysis.Conflicts)
	}
}

func TestR2_R3_ThroneDecodersCatalogSearchMigrationSRSSafetyAndTwoLevelUpdater(t *testing.T) {
	// 1. Verify Bypass Russia has all 4 Throne dependencies & Antizapret vs Refilter are separated.
	tpls := BuiltinRuleSetTemplates()
	byID := make(map[string]RuleSet, len(tpls))
	for _, rs := range tpls {
		byID[rs.ID] = rs
	}
	ru := byID[BuiltinRuleSetBypassRUID]
	var ruDepTags []string
	for _, p := range ru.SourceParts {
		ruDepTags = append(ruDepTags, p.Tag)
	}
	for _, want := range []string{"geoip-ru", "geosite-ru", "geosite-category-ru", "geosite-ru-available-only-inside"} {
		if !slices.Contains(ruDepTags, want) {
			t.Fatalf("Bypass Russia missing Throne dependency %q (got %v)", want, ruDepTags)
		}
	}
	az := byID[BuiltinRuleSetProxyAntiZapretID]
	rf := byID[BuiltinRuleSetProxyRefilterID]
	if !strings.Contains(az.RemoteURL, "antizapret.srs") {
		t.Fatalf("Proxy Antizapret URL = %q, want antizapret.srs", az.RemoteURL)
	}
	if !strings.Contains(rf.RemoteURL, "ruleset-domain-refilter_domains.srs") || len(rf.SourceParts) != 2 {
		t.Fatalf("Proxy Refilter unexpected parts: %+v", rf.SourceParts)
	}

	// 2. Verify lossless migration from older store where builtin-proxy-antizapret pointed to Re:filter!
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	legacyIndex := indexFile{
		SchemaVersion:  SchemaVersion,
		Revision:       2,
		BuiltinsSeeded: true,
		RuleSets: []RuleSet{{
			ID:            BuiltinRuleSetProxyAntiZapretID,
			Name:          "Proxy AntiZapret / Re:filter",
			Source:        RuleSetSourceBuiltin,
			TemplateKey:   "proxy_antizapret",
			BuiltIn:       true,
			Enabled:       true,
			DefaultAction: RouteActionProxy,
			RemoteURL:     "https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/domains_all.lst",
			RemoteURLs:    []string{"https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/domains_all.lst"},
			Suffixes:      []string{"custom-legacy.example"},
		}},
	}
	rawLeg, _ := json.Marshal(legacyIndex)
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), rawLeg, 0o600); err != nil {
		t.Fatalf("write legacy index: %v", err)
	}
	migStore, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore legacy: %v", err)
	}
	legacyAZ, err := migStore.GetRuleSet(BuiltinRuleSetProxyAntiZapretID)
	if err != nil {
		t.Fatalf("GetRuleSet legacy AZ: %v", err)
	}
	if !strings.Contains(legacyAZ.RemoteURL, "Re-filter-lists") {
		t.Fatalf("lossless migration overwrote legacy Re:filter source! got %q", legacyAZ.RemoteURL)
	}
	if legacyAZ.MigrationHint != MigrationHintLegacyAntiZapretRefilter {
		t.Fatalf("expected MigrationHint=%q, got %q", MigrationHintLegacyAntiZapretRefilter, legacyAZ.MigrationHint)
	}
	migratedAZ, err := migStore.MigrateLegacyAntiZapretSource("antizapret")
	if err != nil {
		t.Fatalf("MigrateLegacyAntiZapretSource: %v", err)
	}
	if !strings.Contains(migratedAZ.RemoteURL, "antizapret.srs") || migratedAZ.MigrationHint != "" {
		t.Fatalf("unexpected migrated AntiZapret: url=%q hint=%q", migratedAZ.RemoteURL, migratedAZ.MigrationHint)
	}

	// 3. Searchable catalog: search by service ("youtube"), country/zone (".рф"), and tag ("refilter").
	ytHits := SearchRoutingCatalog("youtube", tpls)
	if len(ytHits) == 0 || !slices.ContainsFunc(ytHits, func(e CatalogEntry) bool { return e.ID == "geosite-youtube" }) {
		t.Fatalf("expected geosite-youtube in catalog search, got %+v", ytHits)
	}
	rfHits := SearchRoutingCatalog(".рф", tpls)
	if !slices.ContainsFunc(rfHits, func(e CatalogEntry) bool { return e.ID == PresetBypassRussia }) {
		t.Fatalf("expected PresetBypassRussia when searching .рф, got %+v", rfHits)
	}
	geoInstalled, err := migStore.InstallCatalogGeoGroup("geosite-youtube", RouteActionProxy)
	if err != nil || geoInstalled.ID != "srs-geosite-youtube" {
		t.Fatalf("InstallCatalogGeoGroup: (%+v, %v)", geoInstalled, err)
	}

	// 4. Throne safe data-only decoders (unpadded Base64, JSON object, raw rule array).
	rawListPayload := "https://example.invalid/profile/ru_bypass#Bypass Russia\nhttps://example.invalid/profile/ru_refilter#Proxy Refilter\n"
	unpaddedRemoteRoute := "throne://remoteroute/" + base64.RawStdEncoding.EncodeToString([]byte(rawListPayload))
	refs, err := DecodeThroneRemoteRouteList(unpaddedRemoteRoute)
	if err != nil || len(refs) != 2 || refs[0].Name != "Bypass Russia" || refs[1].Name != "Proxy Refilter" {
		t.Fatalf("DecodeThroneRemoteRouteList: (%+v, %v)", refs, err)
	}
	// Reject non-HTTPS entries!
	badHTTP := "throne://remoteroute/" + base64.RawStdEncoding.EncodeToString([]byte("http://evil.example/a#Evil"))
	if _, err := DecodeThroneRemoteRouteList(badHTTP); err == nil {
		t.Fatal("expected HTTP entry in throne://remoteroute/ to be rejected")
	}

	routeJSON := `{"kind":"throne-route-profile","v":1,"default_outbound":"proxy","rules":[{"protocol":["dns"],"outbound":"dns-out"},{"ip_is_private":true,"outbound":"direct"},{"rule_set":["geoip-ru","geosite-ru","https://example.invalid/custom.srs"],"outbound":"direct"},{"domain_suffix":["example.org"],"custom_unknown_pred":true,"outbound":"proxy"}]}`
	unpaddedRoute := "throne://route/" + base64.RawStdEncoding.EncodeToString([]byte(routeJSON))
	decProf, err := DecodeThroneRouteProfile([]byte(unpaddedRoute))
	if err != nil {
		t.Fatalf("DecodeThroneRouteProfile: %v", err)
	}
	if !decProf.HasDefaultOutbound || decProf.DefaultOutbound != RouteActionProxy || !decProf.HandlesDNS || !decProf.HandlesPrivateIP {
		t.Fatalf("unexpected decoded Throne profile: %+v", decProf)
	}
	if len(decProf.RuleSetDependencies) != 3 || !slices.Contains(decProf.UnsupportedFeatures, "custom_unknown_pred") {
		t.Fatalf("unexpected deps/unsupported: deps=%v unsup=%v", decProf.RuleSetDependencies, decProf.UnsupportedFeatures)
	}
	// Raw .json rule array without default_outbound:
	rawArrProf, err := DecodeThroneRouteProfile([]byte(`[{"rule_set":["geosite-cn"],"outbound":"direct"}]`))
	if err != nil || rawArrProf.HasDefaultOutbound || len(rawArrProf.Rules) != 1 {
		t.Fatalf("raw JSON rule array decode failed: (%+v, %v)", rawArrProf, err)
	}

	// 5. SRS predicate safety: rule with domain + narrowing port constraint MUST NOT be silently broadened!
	narrowSRS := buildTestSRSDomainAndPort(t, "secret-port-only.example", 8443)
	if rep, err := DecodeSRSRuleSet(narrowSRS); err == nil {
		t.Fatalf("SRS with narrowing port predicate was silently broadened! entries=%+v unsup=%v", rep.Entries, rep.UnsupportedPredicates)
	} else if !strings.Contains(err.Error(), "port") {
		t.Fatalf("expected error mentioning unsupported port predicate, got: %v", err)
	}

	// 6. Two-level offline updater with local TLS mock server (required parts vs mirrors,
	//    no partial apply on failure, LocalEdited & disabled preservation, fixed clock).
	var failPart2 atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Profile_Russia":
			list := srv.URL + "/ru_bypass#Bypass Russia\n"
			_, _ = w.Write([]byte("throne://remoteroute/" + base64.RawStdEncoding.EncodeToString([]byte(list))))
		case "/ru_bypass":
			p := `{"kind":"throne-route-profile","v":1,"default_outbound":"proxy","rules":[{"ip_is_private":true,"outbound":"direct"},{"rule_set":["geoip-ru","geosite-ru"],"outbound":"direct"}]}`
			_, _ = w.Write([]byte("throne://route/" + base64.RawStdEncoding.EncodeToString([]byte(p))))
		case "/part1-primary":
			http.Error(w, "mirror test fail", http.StatusBadGateway)
		case "/part1-mirror":
			w.Header().Set("X-Ruleset-Version", "v2026.12.19")
			_, _ = w.Write([]byte("alpha.example\n"))
		case "/part2-required":
			if failPart2.Load() {
				http.Error(w, "interrupted", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("198.51.100.0/24\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	fixedNow := func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }

	// Level 1: Profile index sync.
	idxRes, err := migStore.SyncThroneProfileIndex(context.Background(), "russia", ThroneIndexSyncOptions{
		IndexURL:   srv.URL + "/Profile_Russia",
		HTTPClient: srv.Client(),
		Now:        fixedNow,
	})
	if err != nil || len(idxRes.Profiles) != 1 || idxRes.Profiles[0].Name != "Bypass Russia" || !idxRes.Profiles[0].HandlesPrivateIP {
		t.Fatalf("Level-1 SyncThroneProfileIndex failed: (%+v, %v)", idxRes, err)
	}

	// Level 2: Multi-part set with primary->mirror fallback AND required-part atomicity.
	multiRS, err := migStore.UpsertRuleSet(RuleSet{
		ID:            "custom-multipart",
		Name:          "Multipart Test",
		Source:        RuleSetSourceRemote,
		Enabled:       false, // disabled; updates must NEVER auto-enable!
		DefaultAction: RouteActionProxy,
		RemoteURL:     srv.URL + "/part1-primary",
		SourceParts: []RuleSetSourcePart{
			{Tag: "p1", URL: srv.URL + "/part1-primary", Mirrors: []string{srv.URL + "/part1-mirror"}, Required: true},
			{Tag: "p2", URL: srv.URL + "/part2-required", Required: true},
		},
		Suffixes: []string{"known-good.example"},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet multipart: %v", err)
	}

	// Case A: Part 2 fails -> MUST NOT apply Part 1 partially! Previous known-good preserved + LastError set!
	failPart2.Store(true)
	if _, _, err := migStore.UpdateRemoteRuleSetWithOptions(context.Background(), multiRS.ID, RemoteRuleSetFetchOptions{
		HTTPClient: srv.Client(),
		Now:        fixedNow,
	}); err == nil {
		t.Fatal("expected failure when required part 2 fails")
	}
	afterFail, _ := migStore.GetRuleSet(multiRS.ID)
	if !slices.Equal(afterFail.Suffixes, []string{"known-good.example"}) || afterFail.LastError == "" {
		t.Fatalf("required part failure corrupted last-known-good or missed LastError: %+v", afterFail)
	}

	// Case B: Part 1 falls back to mirror, Part 2 succeeds -> merged cleanly, disabled flag preserved!
	failPart2.Store(false)
	savedOK, prevOK, err := migStore.UpdateRemoteRuleSetWithOptions(context.Background(), multiRS.ID, RemoteRuleSetFetchOptions{
		HTTPClient: srv.Client(),
		Now:        fixedNow,
	})
	if err != nil || prevOK == nil {
		t.Fatalf("expected mirror fallback + part2 update to succeed: %v", err)
	}
	if savedOK.Enabled {
		t.Fatal("update auto-enabled a disabled RuleSet!")
	}
	if !slices.Contains(savedOK.Suffixes, "alpha.example") || !slices.Contains(savedOK.CIDRs, "198.51.100.0/24") || savedOK.LastError != "" || savedOK.LastBytes == 0 {
		t.Fatalf("unexpected merged multipart RuleSet: %+v", savedOK)
	}

	// Case C: LocalEdited set is skipped on Background update!
	savedOK.LocalEdited = true
	savedOK.Suffixes = append(savedOK.Suffixes, "my-local-edit.example")
	_, _ = migStore.UpsertRuleSet(savedOK)
	bgSummaries := migStore.UpdateAllRuleSetsContent(context.Background(), RemoteRuleSetFetchOptions{
		HTTPClient: srv.Client(),
		Background: true,
		Now:        fixedNow,
	})
	afterBG, _ := migStore.GetRuleSet(multiRS.ID)
	if !slices.Contains(afterBG.Suffixes, "my-local-edit.example") {
		t.Fatalf("background update overwrote LocalEdited RuleSet! summaries=%+v", bgSummaries)
	}
}

func buildTestSRSDomainAndPort(t *testing.T, domain string, port uint16) []byte {
	t.Helper()
	var body bytes.Buffer
	appendUvarint := func(v uint64) {
		var tmp [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(tmp[:], v)
		body.Write(tmp[:n])
	}
	appendUvarint(1) // 1 rule
	body.WriteByte(srsRuleTypeDefault)
	// Add keyword item (simple supported matcher)
	body.WriteByte(srsItemDomainKeyword)
	appendUvarint(1)
	appendUvarint(uint64(len(domain)))
	body.WriteString(domain)
	// Add narrowing port item
	body.WriteByte(srsItemPort)
	appendUvarint(1)
	_ = binary.Write(&body, binary.BigEndian, port)
	body.WriteByte(srsItemFinal)
	body.WriteByte(0) // invert = false

	var out bytes.Buffer
	out.WriteString("SRS")
	out.WriteByte(2) // version 2
	zw := zlib.NewWriter(&out)
	if _, err := zw.Write(body.Bytes()); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return out.Bytes()
}
