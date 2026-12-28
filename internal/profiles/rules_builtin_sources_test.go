package profiles

import (
	"bytes"
	"context"
	"crypto/tls"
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
	"time"
)

func TestSRSDecodeDomainSetVersion0AndRejectUnknownVersion(t *testing.T) {
	// Real public MetaCubeX/SagerNet/Hiddify rule-sets ship domain-set version 0
	// (written by sing-box domain.Matcher.Write()); legacy fixtures use version 1.
	for _, tc := range []struct {
		outerVer byte
		wantVer  string
	}{
		{outerVer: 1, wantVer: "srs-v1"},
		{outerVer: 2, wantVer: "srs-v2"},
	} {
		var stream bytes.Buffer
		writeUvarint(&stream, 1)
		stream.WriteByte(srsRuleTypeDefault)
		stream.WriteByte(srsItemDomain)
		stream.Write(encodeTestSuccinctSetVersion(0,
			[]string{"exact.example"},
			[]string{".example.com", "suffix.org"},
		))
		stream.WriteByte(srsItemDomainKeyword)
		writeSRSStringSlice(&stream, []string{"keyword"})
		stream.WriteByte(srsItemFinal)
		stream.WriteByte(0)

		rep, err := ParseRuleSetPayload(buildTestSRSPayload(tc.outerVer, stream.Bytes()))
		if err != nil {
			t.Fatalf("outer=%d version0 decode failed: %v", tc.outerVer, err)
		}
		if rep.DetectedVersion != tc.wantVer {
			t.Fatalf("DetectedVersion = %q, want %q", rep.DetectedVersion, tc.wantVer)
		}
		if !slices.Equal(rep.Entries.Domains, []string{"exact.example"}) {
			t.Fatalf("Domains = %v", rep.Entries.Domains)
		}
		if !slices.Contains(rep.Entries.Suffixes, "example.com") || !slices.Contains(rep.Entries.Suffixes, "suffix.org") {
			t.Fatalf("Suffixes = %v", rep.Entries.Suffixes)
		}
		if !slices.Equal(rep.Entries.Keywords, []string{"keyword"}) {
			t.Fatalf("Keywords = %v", rep.Entries.Keywords)
		}
	}

	// Version-0 payloads must still obey the existing trie/label node cap.
	var tooManyLabels bytes.Buffer
	writeUvarint(&tooManyLabels, 1)
	tooManyLabels.WriteByte(srsRuleTypeDefault)
	tooManyLabels.WriteByte(srsItemDomain)
	tooManyLabels.WriteByte(0) // domain-set version 0
	writeUvarint(&tooManyLabels, 0)
	writeUvarint(&tooManyLabels, 0)
	writeUvarint(&tooManyLabels, maxSRSTrieNodes+1)
	if _, err := ParseRuleSetPayload(buildTestSRSPayload(1, tooManyLabels.Bytes())); !errors.Is(err, ErrRuleSetTooLarge) {
		t.Fatalf("expected ErrRuleSetTooLarge for oversized v0 labels cap, got %v", err)
	}

	// Validation must stay strict: unknown domain-set versions remain rejected.
	for _, badDomainVer := range []byte{2, 7, 255} {
		var stream bytes.Buffer
		writeUvarint(&stream, 1)
		stream.WriteByte(srsRuleTypeDefault)
		stream.WriteByte(srsItemDomain)
		stream.Write(encodeTestSuccinctSetVersion(badDomainVer, []string{"bad.example"}, nil))
		stream.WriteByte(srsItemFinal)
		stream.WriteByte(0)
		_, err := ParseRuleSetPayload(buildTestSRSPayload(2, stream.Bytes()))
		if !errors.Is(err, ErrRuleSetInvalidPayload) {
			t.Fatalf("domain-set version %d: expected ErrRuleSetInvalidPayload, got %v", badDomainVer, err)
		}
		if !strings.Contains(err.Error(), "unsupported SRS domain set version") {
			t.Fatalf("domain-set version %d: unexpected error %v", badDomainVer, err)
		}
	}
}

func TestBuiltinSourcesUseCurrentPublicURLsAndNoDeadLegacyURLs(t *testing.T) {
	deadURLs := []string{
		"SagerNet/sing-geosite/rule-set/geosite-ru.srs",
		"SagerNet/sing-geosite/rule-set/geosite-ru-available-only-inside.srs",
		"SagerNet/sing-geosite/rule-set/geosite-ir.srs",
		"MetaCubeX/meta-rules-dat/sing/geo/geosite/ru.srs",
		"MetaCubeX/meta-rules-dat/sing/geo/geosite/ru-available-only-inside.srs",
		"MetaCubeX/meta-rules-dat/sing/geo/geosite/ir.srs",
		"SagerNet/sing-geosite/rule-set/geosite-category-banks-ru.srs",
		"SagerNet/sing-geosite/rule-set/geosite-wikipedia.srs",
		"MetaCubeX/meta-rules-dat/sing/geo/geosite/wikipedia.srs",
		"SagerNet/sing-geoip/rule-set/geoip-private.srs",
		"SagerNet/sing-geoip/rule-set/geoip-telegram.srs",
		"SagerNet/sing-geoip/rule-set/geoip-cloudflare.srs",
	}
	checkNoDead := func(label, rawURL string) {
		t.Helper()
		if _, err := ValidateRemoteRuleSetURL(rawURL); err != nil {
			t.Fatalf("%s has invalid URL %q: %v", label, rawURL, err)
		}
		for _, dead := range deadURLs {
			if strings.Contains(rawURL, dead) {
				t.Fatalf("%s still points to dead upstream URL %q", label, rawURL)
			}
		}
	}

	byID := make(map[string]RuleSet)
	for _, rs := range BuiltinRuleSetTemplates() {
		byID[rs.ID] = rs
		if rs.ID == BuiltinRuleSetBypassLANID {
			continue
		}
		if len(rs.SourceParts) == 0 {
			t.Fatalf("%s has no SourceParts", rs.ID)
		}
		partURLs := make([]string, len(rs.SourceParts))
		for i, part := range rs.SourceParts {
			checkNoDead(rs.ID+" part "+part.Tag, part.URL)
			for _, mirror := range part.Mirrors {
				checkNoDead(rs.ID+" mirror "+part.Tag, mirror)
			}
			if !part.Required {
				t.Fatalf("%s part %s must remain required", rs.ID, part.Tag)
			}
			partURLs[i] = part.URL
		}
		if rs.RemoteURL != partURLs[0] || !slices.Equal(rs.RemoteURLs, partURLs) {
			t.Fatalf("%s RemoteURL/RemoteURLs drift from SourceParts: remote=%q urls=%v parts=%v", rs.ID, rs.RemoteURL, rs.RemoteURLs, partURLs)
		}
	}

	wantParts := map[string]map[string]string{
		BuiltinRuleSetBypassRUID: {
			"geoip-ru":                         "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/ru.srs",
			"geosite-ru":                       "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geosite-ru.srs",
			"geosite-category-ru":              "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ru.srs",
			"geosite-ru-available-only-inside": "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-available-only-inside.srs",
		},
		BuiltinRuleSetBypassIranID: {
			"geoip-ir":   "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geoip-ir.srs",
			"geosite-ir": "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-ir.srs",
		},
		BuiltinRuleSetBypassChinaID: {
			"geoip-cn":   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.srs",
			"geosite-cn": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs",
		},
		BuiltinRuleSetProxyChinaBlockedID: {
			"geosite-geolocation-!cn": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/geolocation-!cn.srs",
		},
		BuiltinRuleSetBlockAdsID: {
			"geosite-category-ads-all": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ads-all.srs",
		},
	}
	for id, expected := range wantParts {
		rs := byID[id]
		got := make(map[string]string, len(rs.SourceParts))
		for _, part := range rs.SourceParts {
			got[part.Tag] = part.URL
		}
		for tag, wantURL := range expected {
			if got[tag] != wantURL {
				t.Fatalf("%s part %s URL = %q, want %q", id, tag, got[tag], wantURL)
			}
		}
	}

	// Catalog entries must not advertise removed/404 upstream slugs either.
	for _, entry := range ListThroneSRSIndex() {
		checkNoDead("catalog "+entry.Tag, entry.URL)
		for _, mirror := range entry.Mirrors {
			checkNoDead("catalog mirror "+entry.Tag, mirror)
		}
	}
	for tag, wantURL := range map[string]string{
		"geosite-ru":                       "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geosite-ru.srs",
		"geosite-ru-available-only-inside": "https://raw.githubusercontent.com/runetfreedom/russia-v2ray-rules-dat/release/sing-box/rule-set-geosite/geosite-ru-available-only-inside.srs",
		"geosite-ir":                       "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-ir.srs",
		"geosite-category-ir":              "https://raw.githubusercontent.com/Chocolate4U/Iran-sing-box-rules/rule-set/geosite-category-ir.srs",
		"geosite-wikimedia":                "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/wikimedia.srs",
		"geosite-category-bank-ru":         "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-bank-ru.srs",
		"geoip-private":                    "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/private.srs",
		"geoip-telegram":                   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/telegram.srs",
		"geoip-cloudflare":                 "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cloudflare.srs",
	} {
		entry, ok := LookupThroneSRSIndex(tag)
		if !ok {
			t.Fatalf("catalog missing %s", tag)
		}
		if entry.URL != wantURL {
			t.Fatalf("catalog %s URL = %q, want %q", tag, entry.URL, wantURL)
		}
	}
}

func TestLegacyBuiltinSourceUpgradePreservesCachedRulesAndOverrides(t *testing.T) {
	const (
		oldError = "profiles: fetch https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-ru.srs: profiles: remote rule set server returned unexpected HTTP status: HTTP 404"
	)
	fetchedAt := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	updatedAt := time.Date(2026, 12, 20, 10, 1, 0, 0, time.UTC)
	templates := make(map[string]RuleSet)
	for _, rs := range BuiltinRuleSetTemplates() {
		templates[rs.ID] = rs
	}

	legacyIDs := []string{
		BuiltinRuleSetBypassRUID,
		BuiltinRuleSetBypassIranID,
		BuiltinRuleSetBypassChinaID,
		BuiltinRuleSetProxyChinaBlockedID,
		BuiltinRuleSetBlockAdsID,
	}
	var stored []RuleSet
	for i, id := range legacyIDs {
		tpl := templates[id]
		legacy := legacyBuiltinSourceSnapshots(id)[0]
		rs := RuleSet{
			ID:               id,
			Name:             tpl.Name,
			Description:      tpl.Description,
			Source:           RuleSetSourceBuiltin,
			TemplateKey:      tpl.TemplateKey,
			BuiltIn:          true,
			Enabled:          i%2 == 0,
			GloballyDisabled: i == 2,
			LocalEdited:      i == 1,
			DefaultAction:    tpl.DefaultAction,
			RemoteURL:        legacy.remoteURL,
			RemoteURLs:       slices.Clone(legacy.remoteURLs),
			Country:          tpl.Country,
			Tags:             slices.Clone(tpl.Tags),
			SourceVersion:    "cached-legacy-version",
			SourceLicense:    "cached-legacy-license",
			LastFetchedAt:    fetchedAt,
			LastBytes:        98765,
			LastError:        oldError,
			Domains:          []string{"cached-exact.example"},
			Suffixes:         []string{"cached-suffix.example"},
			Keywords:         []string{"cachedkeyword"},
			CIDRs:            []string{"203.0.113.0/24"},
			UpdatedAt:        updatedAt,
		}
		if i != 3 {
			// One fixture intentionally stores only legacy RemoteURL/RemoteURLs without
			// SourceParts (older store format) to verify both forms are upgraded.
			rs.SourceParts = cloneRuleSetSourceParts(legacy.parts)
		}
		stored = append(stored, rs)
	}

	// Separate store-level fixture: a built-in whose user changed the URL override
	// must keep its custom URL and cached entries untouched.
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	oldIndex := indexFile{
		SchemaVersion:  SchemaVersion,
		Revision:       7,
		BuiltinsSeeded: true,
		RuleSets:       stored,
	}
	raw, err := json.MarshalIndent(oldIndex, "", "  ")
	if err != nil {
		t.Fatalf("marshal legacy index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), raw, 0o600); err != nil {
		t.Fatalf("write legacy index: %v", err)
	}
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	for i, id := range legacyIDs {
		got, err := store.GetRuleSet(id)
		if err != nil {
			t.Fatalf("GetRuleSet(%s): %v", id, err)
		}
		tpl := templates[id]
		if got.RemoteURL != tpl.RemoteURL || !slices.Equal(got.RemoteURLs, tpl.RemoteURLs) || !ruleSetSourcePartsEqual(got.SourceParts, tpl.SourceParts) {
			t.Fatalf("%s legacy source not upgraded: url=%q urls=%v parts=%+v", id, got.RemoteURL, got.RemoteURLs, got.SourceParts)
		}
		if got.Enabled != (i%2 == 0) || got.GloballyDisabled != (i == 2) || got.LocalEdited != (i == 1) {
			t.Fatalf("%s flags changed during upgrade: enabled=%v disabled=%v local=%v", id, got.Enabled, got.GloballyDisabled, got.LocalEdited)
		}
		if !got.LastFetchedAt.Equal(fetchedAt) || got.LastBytes != 98765 || got.LastError != oldError ||
			got.SourceVersion != "cached-legacy-version" || got.SourceLicense != "cached-legacy-license" {
			t.Fatalf("%s cached metadata changed during upgrade: %+v", id, got)
		}
		if !slices.Equal(got.Domains, []string{"cached-exact.example"}) ||
			!slices.Equal(got.Suffixes, []string{"cached-suffix.example"}) ||
			!slices.Equal(got.Keywords, []string{"cachedkeyword"}) ||
			!slices.Equal(got.CIDRs, []string{"203.0.113.0/24"}) {
			t.Fatalf("%s cached working rules changed during upgrade: %+v", id, got)
		}
	}

	// Custom URL override on a built-in must not be overwritten by legacy migration.
	dirCustom := t.TempDir()
	customTpl := templates[BuiltinRuleSetBypassRUID]
	customRS := RuleSet{
		ID:            BuiltinRuleSetBypassRUID,
		Name:          customTpl.Name,
		Source:        RuleSetSourceBuiltin,
		TemplateKey:   customTpl.TemplateKey,
		BuiltIn:       true,
		Enabled:       true,
		DefaultAction: RouteActionDirect,
		RemoteURL:     "https://example.invalid/my-custom-rules.srs",
		RemoteURLs:    []string{"https://example.invalid/my-custom-rules.srs"},
		Suffixes:      []string{"my-custom.example"},
		UpdatedAt:     updatedAt,
	}
	customRaw, _ := json.MarshalIndent(indexFile{
		SchemaVersion:  SchemaVersion,
		Revision:       2,
		BuiltinsSeeded: true,
		RuleSets:       []RuleSet{customRS},
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dirCustom, "profiles.json"), customRaw, 0o600); err != nil {
		t.Fatalf("write custom index: %v", err)
	}
	customStore, err := OpenStore(StoreOptions{Dir: dirCustom, Backend: newFakePersistentBackend()})
	if err != nil {
		t.Fatalf("OpenStore custom: %v", err)
	}
	gotCustom, err := customStore.GetRuleSet(BuiltinRuleSetBypassRUID)
	if err != nil {
		t.Fatalf("GetRuleSet custom: %v", err)
	}
	if gotCustom.RemoteURL != customRS.RemoteURL || !slices.Equal(gotCustom.RemoteURLs, customRS.RemoteURLs) {
		t.Fatalf("custom built-in URL override was overwritten: url=%q urls=%v", gotCustom.RemoteURL, gotCustom.RemoteURLs)
	}
	if !slices.Equal(gotCustom.Suffixes, []string{"my-custom.example"}) {
		t.Fatalf("custom built-in entries lost: %v", gotCustom.Suffixes)
	}
}

func TestBuiltinUpdateFailurePreservesWorkingRulesAndSuccessClearsError(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: newFakePersistentBackend()})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	fetchedAt := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

	var fail atomic.Bool
	fail.Store(true)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "upstream missing", http.StatusNotFound)
			return
		}
		switch r.URL.Path {
		case "/geoip-ru.srs":
			var stream bytes.Buffer
			writeUvarint(&stream, 1)
			stream.WriteByte(srsRuleTypeDefault)
			stream.WriteByte(srsItemIPCIDR)
			stream.Write(encodeTestIPSet([]testIPRange{{from: netip.MustParseAddr("198.51.100.0"), to: netip.MustParseAddr("198.51.100.255")}}))
			stream.WriteByte(srsItemFinal)
			stream.WriteByte(0)
			_, _ = w.Write(buildTestSRSPayload(2, stream.Bytes()))
		case "/geosite-ru.srs":
			var stream bytes.Buffer
			writeUvarint(&stream, 1)
			stream.WriteByte(srsRuleTypeDefault)
			stream.WriteByte(srsItemDomain)
			// Real public MetaCubeX/SagerNet/Hiddify payloads use domain-set version 0.
			stream.Write(encodeTestSuccinctSetVersion(0,
				[]string{"updated.example"},
				[]string{".ru", "fresh-suffix.example"},
			))
			stream.WriteByte(srsItemFinal)
			stream.WriteByte(0)
			_, _ = w.Write(buildTestSRSPayload(1, stream.Bytes()))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Configure the built-in template with local mock endpoints while keeping cached rules/flags.
	rs, err := store.GetRuleSet(BuiltinRuleSetBypassRUID)
	if err != nil {
		t.Fatalf("GetRuleSet: %v", err)
	}
	rs.Enabled = true
	rs.LocalEdited = true
	rs.RemoteURL = srv.URL + "/geoip-ru.srs"
	rs.RemoteURLs = []string{srv.URL + "/geoip-ru.srs", srv.URL + "/geosite-ru.srs"}
	rs.SourceParts = []RuleSetSourcePart{
		{Tag: "geoip-ru", URL: srv.URL + "/geoip-ru.srs", Required: true},
		{Tag: "geosite-ru", URL: srv.URL + "/geosite-ru.srs", Required: true},
	}
	rs.Domains = []string{"working-exact.example"}
	rs.Suffixes = []string{"working-suffix.example"}
	rs.Keywords = []string{"workingkeyword"}
	rs.CIDRs = []string{"192.0.2.0/24"}
	rs.LastFetchedAt = fetchedAt
	rs.LastBytes = 4242
	rs.LastError = "previous error"
	rs.SourceVersion = "working-v1"
	if _, err := store.UpsertRuleSet(rs); err != nil {
		t.Fatalf("UpsertRuleSet: %v", err)
	}

	client := srv.Client()
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // local httptest TLS only

	// Failure (HTTP 404) must preserve every working entry and record LastError.
	_, _, err = store.UpdateRemoteRuleSetWithOptions(context.Background(), BuiltinRuleSetBypassRUID, RemoteRuleSetFetchOptions{
		HTTPClient: client,
		Now:        func() time.Time { return fetchedAt.Add(time.Hour) },
	})
	if err == nil {
		t.Fatal("expected HTTP 404 update failure")
	}
	if !errors.Is(err, ErrRuleSetHTTPStatus) || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected HTTP 404 ErrRuleSetHTTPStatus, got %v", err)
	}
	afterFail, err := store.GetRuleSet(BuiltinRuleSetBypassRUID)
	if err != nil {
		t.Fatalf("GetRuleSet after failure: %v", err)
	}
	if !slices.Equal(afterFail.Domains, []string{"working-exact.example"}) ||
		!slices.Equal(afterFail.Suffixes, []string{"working-suffix.example"}) ||
		!slices.Equal(afterFail.Keywords, []string{"workingkeyword"}) ||
		!slices.Equal(afterFail.CIDRs, []string{"192.0.2.0/24"}) {
		t.Fatalf("failed update corrupted working rules: %+v", afterFail)
	}
	if !afterFail.Enabled || !afterFail.LocalEdited || !afterFail.LastFetchedAt.Equal(fetchedAt) ||
		afterFail.LastBytes != 4242 || afterFail.SourceVersion != "working-v1" || afterFail.LastError == "" {
		t.Fatalf("failed update corrupted metadata/flags: %+v", afterFail)
	}

	// Success with version-0 SRS merges both required parts, replaces entries, clears LastError,
	// and preserves Enabled/LocalEdited flags.
	fail.Store(false)
	saved, prev, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), BuiltinRuleSetBypassRUID, RemoteRuleSetFetchOptions{
		HTTPClient: client,
		Now:        func() time.Time { return fetchedAt.Add(2 * time.Hour) },
	})
	if err != nil || prev == nil {
		t.Fatalf("expected successful update, got prev=%v err=%v", prev, err)
	}
	if !saved.Enabled || !saved.LocalEdited || saved.LastError != "" || saved.LastBytes == 0 {
		t.Fatalf("successful update unexpected metadata/flags: %+v", saved)
	}
	if !slices.Contains(saved.Suffixes, "ru") || !slices.Contains(saved.Suffixes, "fresh-suffix.example") ||
		!slices.Contains(saved.Domains, "updated.example") || !slices.Contains(saved.CIDRs, "198.51.100.0/24") {
		t.Fatalf("successful update missing parsed v0 SRS entries: %+v", saved)
	}
	if slices.Contains(saved.Suffixes, "working-suffix.example") {
		t.Fatalf("successful update did not replace old entries: %+v", saved)
	}
	if saved.LastFetchedAt.IsZero() || !saved.LastFetchedAt.Equal(fetchedAt.Add(2*time.Hour)) {
		t.Fatalf("LastFetchedAt = %v", saved.LastFetchedAt)
	}

	// Proxy China Blocked (single-part, version-0 SRS) must also succeed via the same update path.
	blockedDir := t.TempDir()
	blockedStore, err := OpenStore(StoreOptions{Dir: blockedDir, Backend: newFakePersistentBackend()})
	if err != nil {
		t.Fatalf("OpenStore blocked: %v", err)
	}
	blocked, err := blockedStore.GetRuleSet(BuiltinRuleSetProxyChinaBlockedID)
	if err != nil {
		t.Fatalf("GetRuleSet blocked: %v", err)
	}
	blocked.RemoteURL = srv.URL + "/geosite-geolocation.srs"
	blocked.RemoteURLs = []string{srv.URL + "/geosite-geolocation.srs"}
	blocked.SourceParts = []RuleSetSourcePart{{Tag: "geosite-geolocation-!cn", URL: srv.URL + "/geosite-geolocation.srs", Required: true}}
	blocked.Suffixes = []string{"old-blocked.example"}
	if _, err := blockedStore.UpsertRuleSet(blocked); err != nil {
		t.Fatalf("UpsertRuleSet blocked: %v", err)
	}
	var blockedSrv *httptest.Server
	blockedSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var stream bytes.Buffer
		writeUvarint(&stream, 1)
		stream.WriteByte(srsRuleTypeDefault)
		stream.WriteByte(srsItemDomain)
		stream.Write(encodeTestSuccinctSetVersion(0, []string{"google.com"}, []string{"youtube.com"}))
		stream.WriteByte(srsItemFinal)
		stream.WriteByte(0)
		_, _ = w.Write(buildTestSRSPayload(2, stream.Bytes()))
	}))
	defer blockedSrv.Close()
	blocked.RemoteURL = blockedSrv.URL + "/geosite-geolocation.srs"
	blocked.RemoteURLs = []string{blockedSrv.URL + "/geosite-geolocation.srs"}
	blocked.SourceParts = []RuleSetSourcePart{{Tag: "geosite-geolocation-!cn", URL: blockedSrv.URL + "/geosite-geolocation.srs", Required: true}}
	if _, err := blockedStore.UpsertRuleSet(blocked); err != nil {
		t.Fatalf("UpsertRuleSet blocked mock: %v", err)
	}
	blockedClient := blockedSrv.Client()
	blockedClient.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // local httptest TLS only
	blockedSaved, _, err := blockedStore.UpdateRemoteRuleSetWithOptions(context.Background(), BuiltinRuleSetProxyChinaBlockedID, RemoteRuleSetFetchOptions{
		HTTPClient: blockedClient,
	})
	if err != nil {
		t.Fatalf("Proxy China Blocked mock update failed: %v", err)
	}
	if !slices.Contains(blockedSaved.Suffixes, "youtube.com") || !slices.Contains(blockedSaved.Domains, "google.com") {
		t.Fatalf("Proxy China Blocked update missing parsed entries: %+v", blockedSaved)
	}
}

func TestBypassRussiaUpdateFetchesAllPartsAtomically(t *testing.T) {
	var failPart atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/available.srs" && failPart.Load() {
			http.Error(w, "missing part", http.StatusNotFound)
			return
		}
		var stream bytes.Buffer
		writeUvarint(&stream, 1)
		stream.WriteByte(srsRuleTypeDefault)
		switch r.URL.Path {
		case "/geoip.srs":
			stream.WriteByte(srsItemIPCIDR)
			stream.Write(encodeTestIPSet([]testIPRange{{
				from: netip.MustParseAddr("198.51.100.0"),
				to:   netip.MustParseAddr("198.51.100.255"),
			}}))
		case "/geosite.srs":
			stream.WriteByte(srsItemDomain)
			stream.Write(encodeTestSuccinctSetVersion(0,
				[]string{"exact-ru.example"},
				[]string{".ru", "xn--p1ai"},
			))
		case "/category.srs":
			stream.WriteByte(srsItemDomain)
			stream.Write(encodeTestSuccinctSetVersion(0, nil, []string{"category-only.example"}))
		case "/available.srs":
			stream.WriteByte(srsItemDomain)
			stream.Write(encodeTestSuccinctSetVersion(0, nil, []string{"available-only.example"}))
		default:
			http.NotFound(w, r)
			return
		}
		stream.WriteByte(srsItemFinal)
		stream.WriteByte(0)
		_, _ = w.Write(buildTestSRSPayload(2, stream.Bytes()))
	}))
	defer srv.Close()

	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	tpl, err := store.GetRuleSet(BuiltinRuleSetBypassRUID)
	if err != nil {
		t.Fatalf("GetRuleSet: %v", err)
	}
	urls := map[string]string{
		"geoip-ru":                         srv.URL + "/geoip.srs",
		"geosite-ru":                       srv.URL + "/geosite.srs",
		"geosite-category-ru":              srv.URL + "/category.srs",
		"geosite-ru-available-only-inside": srv.URL + "/available.srs",
	}
	tpl.Enabled = true
	tpl.RemoteURL = urls["geoip-ru"]
	tpl.RemoteURLs = []string{urls["geoip-ru"], urls["geosite-ru"], urls["geosite-category-ru"], urls["geosite-ru-available-only-inside"]}
	// Preserve the shipped tag order and point every independent part at the local mock.
	tpl.SourceParts = make([]RuleSetSourcePart, len(tpl.SourceParts))
	for i, part := range tpl.SourceParts {
		tpl.SourceParts[i] = RuleSetSourcePart{Tag: part.Tag, URL: urls[part.Tag], Required: true}
	}
	tpl.Domains = []string{"cached-old.example"}
	tpl.Suffixes = []string{"cached-old.example"}
	tpl.CIDRs = []string{"203.0.113.0/24"}
	if _, err := store.UpsertRuleSet(tpl); err != nil {
		t.Fatalf("UpsertRuleSet: %v", err)
	}
	client := srv.Client()
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // local httptest TLS only
	saved, prev, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), BuiltinRuleSetBypassRUID, RemoteRuleSetFetchOptions{
		HTTPClient: client,
	})
	if err != nil || prev == nil {
		t.Fatalf("full Bypass Russia update failed: prev=%v err=%v", prev, err)
	}
	if !slices.Contains(saved.Domains, "exact-ru.example") ||
		!slices.Contains(saved.Suffixes, "ru") || !slices.Contains(saved.Suffixes, "xn--p1ai") ||
		!slices.Contains(saved.Suffixes, "category-only.example") ||
		!slices.Contains(saved.Suffixes, "available-only.example") ||
		!slices.Contains(saved.CIDRs, "198.51.100.0/24") {
		t.Fatalf("combined multi-part update dropped a group: %+v", saved)
	}
	if slices.Contains(saved.Domains, "cached-old.example") || slices.Contains(saved.Suffixes, "cached-old.example") ||
		slices.Contains(saved.CIDRs, "203.0.113.0/24") {
		t.Fatalf("successful update retained stale cached entries: %+v", saved)
	}
	if !saved.Enabled || saved.GloballyDisabled || len(saved.SourceParts) != 4 {
		t.Fatalf("flags or source parts lost after full update: %+v", saved)
	}

	// If any required part fails, the whole update fails atomically and keeps all
	// previously working groups instead of applying a partial subset.
	failPart.Store(true)
	if _, _, err := store.UpdateRemoteRuleSetWithOptions(context.Background(), BuiltinRuleSetBypassRUID, RemoteRuleSetFetchOptions{
		HTTPClient: client,
	}); err == nil || !errors.Is(err, ErrRuleSetHTTPStatus) {
		t.Fatalf("expected partial failure to abort update, got %v", err)
	}
	afterFail, err := store.GetRuleSet(BuiltinRuleSetBypassRUID)
	if err != nil {
		t.Fatalf("GetRuleSet after partial failure: %v", err)
	}
	if !slices.Contains(afterFail.Suffixes, "category-only.example") ||
		!slices.Contains(afterFail.Suffixes, "available-only.example") ||
		!slices.Contains(afterFail.CIDRs, "198.51.100.0/24") || !afterFail.Enabled {
		t.Fatalf("partial failure corrupted last-known-good groups: %+v", afterFail)
	}
	if strings.TrimSpace(afterFail.LastError) == "" {
		t.Fatal("partial failure did not record LastError")
	}
}
