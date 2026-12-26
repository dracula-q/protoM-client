package profiles

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestF03BypassIranCoverageAndLosslessMultilineDuplicates(t *testing.T) {
	templates := BuiltinRuleSetTemplates()
	var iran *RuleSet
	for i := range templates {
		if templates[i].ID == BuiltinRuleSetBypassIranID {
			iran = &templates[i]
			break
		}
	}
	if iran == nil {
		t.Fatal("BuiltinRuleSetBypassIranID missing from BuiltinRuleSetTemplates()")
	}
	if iran.Enabled {
		t.Fatal("Bypass Iran must NEVER be auto-enabled by default")
	}
	if len(iran.CIDRs) != 0 || len(iran.Suffixes) == 0 {
		t.Fatalf("expected Bypass Iran starter template to contain domain suffixes only (0 GeoIP CIDRs), got suffixes=%d cidrs=%d", len(iran.Suffixes), len(iran.CIDRs))
	}
	if iran.SourceVersion == "" || iran.SourceLicense == "" {
		t.Fatalf("expected SourceVersion and SourceLicense on Bypass Iran, got ver=%q lic=%q", iran.SourceVersion, iran.SourceLicense)
	}
	enCov := iran.CoverageSummary("en")
	ruCov := iran.CoverageSummary("ru")
	if !strings.Contains(strings.ToLower(enCov), "suffixes only") || !strings.Contains(enCov, "no GeoIP CIDRs") {
		t.Fatalf("unexpected EN coverage summary: %q", enCov)
	}
	if !strings.Contains(strings.ToLower(ruCov), "только суффиксы") || !strings.Contains(ruCov, "HTTPS") {
		t.Fatalf("unexpected RU coverage summary: %q", ruCov)
	}

	// Multiline inspection: types, header metadata, duplicates, line errors, and lossless round-trip.
	input := strings.Join([]string{
		"# version: 2026.12.19-r1",
		"# SPDX-License-Identifier: MIT",
		"twitch.tv",
		"exact:api.twitch.tv",
		"keyword:livevideo",
		"198.51.100.0/24",
		"2001:db8::1",
		"suffix:twitch.tv",         // duplicate of line 3
		"full:API.TWITCH.TV",       // duplicate of line 4
		"DOMAIN-KEYWORD,livevideo", // duplicate of line 5
		"IP-CIDR,198.51.100.42/24", // duplicate of line 6 after masking
		"bad//host",                // invalid on line 12
		"DOMAIN,login.example.ir",
		"+.shaparak.ir",
	}, "\n")

	rep := InspectRuleSetLines(input)
	if rep.DetectedVersion != "2026.12.19-r1" || rep.DetectedLicense != "MIT" {
		t.Fatalf("header metadata not detected: ver=%q lic=%q", rep.DetectedVersion, rep.DetectedLicense)
	}
	if len(rep.Duplicates) != 4 {
		t.Fatalf("expected 4 duplicates, got %d: %+v", len(rep.Duplicates), rep.Duplicates)
	}
	if rep.Duplicates[0].Line != 8 || rep.Duplicates[0].FirstSeenLine != 3 || rep.Duplicates[0].Kind != "suffix" {
		t.Fatalf("unexpected duplicate[0]: %+v", rep.Duplicates[0])
	}
	if len(rep.Errors) != 1 || rep.Errors[0].Line != 12 {
		t.Fatalf("expected 1 error on line 12, got %+v", rep.Errors)
	}

	// CleanedText round-trip must preserve exact, suffix, keyword, and CIDR counts with zero duplicates/errors.
	cleaned, dupCount := DeduplicateRuleSetLines(input)
	if dupCount != 4 {
		t.Fatalf("DeduplicateRuleSetLines dupCount = %d, want 4", dupCount)
	}
	rep2 := InspectRuleSetLines(cleaned)
	if len(rep2.Errors) != 0 || len(rep2.Duplicates) != 0 {
		t.Fatalf("CleanedText had errors or duplicates: errs=%+v dups=%+v", rep2.Errors, rep2.Duplicates)
	}
	if len(rep2.Entries.Domains) != 2 || len(rep2.Entries.Suffixes) != 2 || len(rep2.Entries.Keywords) != 1 || len(rep2.Entries.CIDRs) != 2 {
		t.Fatalf("CleanedText lost entry types: %+v", rep2.Entries)
	}
}

func TestF03RemoteHTTPSRuleSetPreviewApplyBoundsAndFallback(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	srvMeta, err := store.AddServerFromLink(sampleLink("Warsaw", "198.51.100.10:443", 0x11).String(), "Warsaw", "", nil)
	if err != nil {
		t.Fatalf("AddServer: %v", err)
	}

	// Attach Bypass Iran to a profile to verify affected-profile impact preview.
	prof, err := store.CreateProfile(ProfileSpec{
		Name:       "Regional Profile",
		ServerIDs:  []string{srvMeta.ID},
		RuleSetIDs: []string{BuiltinRuleSetBypassIranID},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	// 1. Plain HTTP URL MUST be rejected (strict HTTPS required).
	plainSRV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ir\n"))
	}))
	defer plainSRV.Close()

	if _, _, err := store.PreviewRemoteRuleSet(context.Background(), BuiltinRuleSetBypassIranID, plainSRV.URL+"/rules.txt", plainSRV.Client()); !errors.Is(err, ErrInvalidRuleSetURL) {
		t.Fatalf("expected ErrInvalidRuleSetURL for http:// URL, got %v", err)
	}

	// 2. Serve valid regional payload over TLS with secret token in query to verify redaction + diff preview.
	const secretToken = "super-secret-ruleset-token-999"
	mode := "valid_text"
	var tlsSRV *httptest.Server
	tlsSRV = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "valid_text":
			w.Header().Set("ETag", `"v2026.12.19"`)
			_, _ = w.Write([]byte(strings.Join([]string{
				"# version: 2026.12.19",
				"# license: GPL-3.0-only",
				"ir",
				"shaparak.ir",
				"exact:ebanking.bmi.ir",
				"keyword:shaparak",
				"5.160.0.0/14",
				"2a01:5ec0::/32",
			}, "\n")))
		case "valid_json":
			_, _ = w.Write([]byte(`{
				"version": "2026.12.20",
				"license": "Apache-2.0",
				"rules": [{
					"domain": ["ebanking.bmi.ir", "portal.cbi.ir"],
					"domain_suffix": ["ir", "shaparak.ir"],
					"ip_cidr": ["5.160.0.0/14", "185.143.232.0/22"]
				}]
			}`))
		case "http_500":
			http.Error(w, "upstream outage", http.StatusBadGateway)
		case "captive_html":
			_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Captive Portal</body></html>"))
		case "oversized":
			_, _ = w.Write([]byte(strings.Repeat("a.ir\n", 1024)))
		case "downgrade_redirect":
			http.Redirect(w, r, plainSRV.URL+"/downgraded.txt", http.StatusFound)
		}
	}))
	defer tlsSRV.Close()

	remoteURL := tlsSRV.URL + "/iran-full.txt?token=" + secretToken

	// Preview MUST NOT mutate stored Bypass Iran or auto-enable it!
	preview, impact, err := store.PreviewRemoteRuleSet(context.Background(), BuiltinRuleSetBypassIranID, remoteURL, tlsSRV.Client())
	if err != nil {
		t.Fatalf("PreviewRemoteRuleSet: %v", err)
	}
	if strings.Contains(preview.RedactedURL, secretToken) {
		t.Fatalf("SECRET LEAK in RedactedURL: %q", preview.RedactedURL)
	}
	if len(impact.Profiles) != 1 || impact.Profiles[0].ProfileID != prof.ID {
		t.Fatalf("expected affected profile %q in impact, got %+v", prof.ID, impact)
	}
	if preview.SourceVersion != "2026.12.19" || preview.SourceLicense != "GPL-3.0-only" {
		t.Fatalf("unexpected preview metadata: ver=%q lic=%q", preview.SourceVersion, preview.SourceLicense)
	}
	if preview.Diff.AddedCIDRs != 2 || preview.Diff.AddedDomains != 1 || preview.Diff.AddedKeywords != 1 {
		t.Fatalf("unexpected preview diff: %+v", preview.Diff)
	}
	if preview.Candidate.Enabled {
		t.Fatal("PreviewRemoteRuleSet must NOT auto-enable a disabled RuleSet!")
	}

	// Store before Apply must still hold the original starter template (0 CIDRs).
	beforeApply, _ := store.GetRuleSet(BuiltinRuleSetBypassIranID)
	if len(beforeApply.CIDRs) != 0 {
		t.Fatalf("Preview mutated stored RuleSet prematurely: %+v", beforeApply)
	}

	// Apply preview and verify persistence + updated CoverageSummary.
	applied, err := store.ApplyRemoteRuleSetUpdate(preview)
	if err != nil {
		t.Fatalf("ApplyRemoteRuleSetUpdate: %v", err)
	}
	if len(applied.CIDRs) != 2 || applied.SourceVersion != "2026.12.19" || applied.SourceLicense != "GPL-3.0-only" || applied.LastFetchedAt.IsZero() {
		t.Fatalf("unexpected applied RuleSet: %+v", applied)
	}
	if strings.Contains(strings.ToLower(applied.CoverageSummary("en")), "no geoip cidrs") {
		t.Fatalf("CoverageSummary still says no GeoIP CIDRs after CIDR update: %q", applied.CoverageSummary("en"))
	}

	// 3. Subsequent failures (HTTP 502, HTML captive portal, size limit, HTTPS->HTTP downgrade)
	// MUST preserve the last known-good applied RuleSet on disk and redact token in errors!
	for _, failMode := range []string{"http_500", "captive_html", "downgrade_redirect"} {
		mode = failMode
		_, _, uerr := store.UpdateRemoteRuleSet(context.Background(), BuiltinRuleSetBypassIranID, tlsSRV.Client())
		if uerr == nil {
			t.Fatalf("expected failure for mode=%s", failMode)
		}
		if strings.Contains(uerr.Error(), secretToken) {
			t.Fatalf("SECRET LEAK in %s error: %q", failMode, uerr.Error())
		}
	}

	// Explicit MaxBytes cap rejection.
	mode = "oversized"
	curRS, _ := store.GetRuleSet(BuiltinRuleSetBypassIranID)
	if _, berr := PreviewRemoteRuleSetUpdateWithOptions(context.Background(), curRS, RemoteRuleSetFetchOptions{
		HTTPClient: tlsSRV.Client(),
		MaxBytes:   512,
	}); !errors.Is(berr, ErrRuleSetTooLarge) {
		t.Fatalf("expected ErrRuleSetTooLarge, got %v", berr)
	}

	// Verify stored RuleSet STILL matches last known-good v2026.12.19!
	stillGood, err := store.GetRuleSet(BuiltinRuleSetBypassIranID)
	if err != nil {
		t.Fatalf("GetRuleSet after failures: %v", err)
	}
	if stillGood.SourceVersion != "2026.12.19" || len(stillGood.CIDRs) != 2 || len(stillGood.Domains) != 1 {
		t.Fatalf("last known-good RuleSet corrupted after failed updates: %+v", stillGood)
	}

	// 4. JSON remote RuleSet format update succeeds cleanly.
	mode = "valid_json"
	updatedJSON, _, err := store.UpdateRemoteRuleSet(context.Background(), BuiltinRuleSetBypassIranID, tlsSRV.Client())
	if err != nil {
		t.Fatalf("UpdateRemoteRuleSet JSON: %v", err)
	}
	if updatedJSON.SourceVersion != "2026.12.20" || updatedJSON.SourceLicense != "Apache-2.0" || len(updatedJSON.Domains) != 2 {
		t.Fatalf("unexpected JSON RuleSet update: %+v", updatedJSON)
	}
}
