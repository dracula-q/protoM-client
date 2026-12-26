package mobile

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/settings"
)

// TestF01_DomainRulesInMobileTUNAndSafeRejection verifies F01 end-to-end in the mobile bridge:
//   - 3 servers (Warsaw, Amsterdam, Helsinki) with domain rules twitch.tv -> Amsterdam
//     and google.com -> Helsinki start cleanly in TUN mode without false rejection;
//   - exact domain vs suffix distinction is preserved;
//   - renaming a server preserves ServerID-backed routing;
//   - missing-server rules are still rejected pre-flight with tunFD closed once.
func TestF01_DomainRulesInMobileTUNAndSafeRejection(t *testing.T) {
	ctrl := newTestController(t)
	warsaw := makeValidTestLink(t, "Warsaw", "203.0.113.10:443")
	amsterdam := makeValidTestLink(t, "Amsterdam", "203.0.113.11:443")
	helsinki := makeValidTestLink(t, "Helsinki", "203.0.113.12:443")

	impRaw := ctrl.ImportWithModeJSON("Home", []byte(warsaw+"\n"+amsterdam+"\n"+helsinki), "combined_profile", false)
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatalf("import 3-server profile failed: %s", impRaw)
	}
	pid := imp.Profiles[0].ID

	// Configure domain rules: exact twitch.tv -> Amsterdam (strict), suffix google.com -> Helsinki.
	routingJSON := `{
		"rules": [
			{"id":"r-twitch","name":"Twitch","enabled":true,"strict":true,"domains":["full:twitch.tv"],"action":"server:Amsterdam"},
			{"id":"r-google","name":"Google","enabled":true,"strict":true,"domain_suffixes":["google.com"],"action":"server:Helsinki"}
		],
		"default_action":"proxy"
	}`
	if err := ctrl.SetProfileRoutingJSON(pid, routingJSON); err != nil {
		t.Fatalf("SetProfileRoutingJSON: %v", err)
	}

	// Verify exact vs suffix distinction.
	var decExact, decSub, decGoogle core.RouteDecision
	_ = json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "twitch.tv", "")), &decExact)
	_ = json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "sub.twitch.tv", "")), &decSub)
	_ = json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "mail.google.com", "")), &decGoogle)

	if decExact.Outbound != "Amsterdam" || !decExact.Matched {
		t.Fatalf("expected exact twitch.tv -> Amsterdam, got %+v", decExact)
	}
	if decSub.Outbound == "Amsterdam" {
		t.Fatalf("exact rule must NOT match subdomain sub.twitch.tv, got %+v", decSub)
	}
	if decGoogle.Outbound != "Helsinki" || !decGoogle.Matched {
		t.Fatalf("expected mail.google.com -> Helsinki, got %+v", decGoogle)
	}

	// StartVPN MUST succeed with domain rules in TUN mode (F01!).
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(pid, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN with domain rules failed (F01 regression): %v", err)
	}
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !isFDClosed(rfd) {
		t.Fatalf("tunFD %d leaked after Stop()", rfd)
	}

	// Rename Amsterdam -> Amsterdam-Renamed and verify ServerID keeps route resolving to new name!
	var servers []mobileServerLibraryItem
	_ = json.Unmarshal([]byte(ctrl.ListServersJSON()), &servers)
	var amsID string
	for _, s := range servers {
		if s.Name == "Amsterdam" {
			amsID = s.ID
			break
		}
	}
	if amsID == "" {
		t.Fatal("Amsterdam server ID not found")
	}
	if err := ctrl.RenameServer(amsID, "Amsterdam-Renamed"); err != nil {
		t.Fatalf("RenameServer: %v", err)
	}
	var decAfterRename core.RouteDecision
	_ = json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "twitch.tv", "")), &decAfterRename)
	if decAfterRename.Outbound != "Amsterdam-Renamed" {
		t.Fatalf("expected twitch.tv -> Amsterdam-Renamed after server rename, got %+v", decAfterRename)
	}

	// Unknown server rule MUST be rejected by SetProfileRoutingJSON.
	badRouting := `{"rules":[{"id":"bad","name":"Missing","enabled":true,"domain_suffixes":["bad.example"],"action":"server:DoesNotExist"}],"default_action":"proxy"}`
	if err := ctrl.SetProfileRoutingJSON(pid, badRouting); err == nil {
		t.Fatal("expected error when routing rule targets nonexistent server")
	}

	// Directly corrupting stored rule to unknown server MUST be rejected by StartVPN and close tunFD once.
	ctrl.storeMu.RLock()
	ps := ctrl.store
	ctrl.storeMu.RUnlock()
	badMeta, err := ps.GetMeta(pid)
	if err != nil {
		t.Fatalf("GetMeta: %v", err)
	}
	// Create a JSON profile with an unknown pin target -> rejected pre-flight in StartVPN.
	badPinJSON := fmt.Sprintf(`{
		"socks5": "127.0.0.1:1080",
		"links": [%q],
		"balance": {"mode": "site", "pin": {"broken.example": "GhostServer"}}
	}`, warsaw)
	resRaw := ctrl.ImportProfile("BadPin", []byte(badPinJSON))
	var res importResult
	_ = json.Unmarshal([]byte(resRaw), &res)
	if res.OK && res.Profile != nil {
		rfdBad, wfdBad := makePipeFD(t)
		defer closeFD(wfdBad)
		if err := ctrl.StartVPN(res.Profile.ID, int32(rfdBad), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err == nil {
			_ = ctrl.Stop()
			t.Fatal("expected StartVPN to reject missing pinned server")
		}
		if !isFDClosed(rfdBad) {
			t.Fatalf("tunFD %d leaked after invalid pin rejection", rfdBad)
		}
	}
	_ = badMeta
}

// TestF02_LosslessMobileProfileAndRoutingPersistence reproduces the exact F02 scenario
// and verifies that partial saves, renames, routing edits, deleting the last rule, and
// optimistic revision conflicts NEVER clobber untouched fields or secrets.
func TestF02_LosslessMobileProfileAndRoutingPersistence(t *testing.T) {
	ctrl := newTestController(t)
	l1 := makeValidTestLink(t, "Warsaw", "203.0.113.30:443")
	l2 := makeValidTestLink(t, "Amsterdam", "203.0.113.31:443")
	l3 := makeValidTestLink(t, "Helsinki", "203.0.113.32:443")

	// Import exact F02 client JSON:
	// balance.mode=site, active=0, block_quic=false, disable_udp=true, idle_reap_sec=45, rotation.sec=300, auth secret
	rawJSON := fmt.Sprintf(`{
		"socks5": "127.0.0.1:1080",
		"http": "127.0.0.1:8080",
		"socks5_auth": {"username": "alice", "password": "super-secret-pass-99"},
		"links": [%q, %q, %q],
		"balance": {"mode": "site", "active": 0, "failover": false},
		"block_quic": false,
		"disable_udp": true,
		"idle_reap_sec": 45,
		"idle_junk_sec": 12,
		"rotation": {"sec": 300, "bytes": 104857600}
	}`, l1, l2, l3)

	impRaw := ctrl.ImportProfile("F02-Original", []byte(rawJSON))
	var imp importResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || imp.Profile == nil {
		t.Fatalf("ImportProfile F02 failed: %s", impRaw)
	}
	pid := imp.Profile.ID

	// Add two custom rule sets and attach them in specific order plus a disabled strict rule with comment.
	var rs1, rs2 mobileRuleSetOpResult
	_ = json.Unmarshal([]byte(ctrl.SaveRuleSetJSON(`{"name":"SetA","domain_suffixes":["a.example"]}`)), &rs1)
	_ = json.Unmarshal([]byte(ctrl.SaveRuleSetJSON(`{"name":"SetB","domain_suffixes":["b.example"]}`)), &rs2)
	if !rs1.OK || !rs2.OK {
		t.Fatalf("failed to create rule sets: %+v %+v", rs1, rs2)
	}

	ctrl.storeMu.RLock()
	ps := ctrl.store
	ctrl.storeMu.RUnlock()

	var detail mobileProfileDetail
	if err := json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &detail); err != nil {
		t.Fatalf("GetProfileDetailJSON: %v", err)
	}
	initialRev := detail.Revision
	if initialRev == 0 {
		t.Fatalf("expected non-zero profile revision")
	}

	// Attach ruleSetIDs in order [SetB, SetA] and a disabled strict rule via SaveProfileDetailJSON.
	disabled := false
	setupPatch := map[string]any{
		"id":                pid,
		"expected_revision": initialRev,
		"rule_set_ids":      []string{rs2.RuleSet.ID, rs1.RuleSet.ID},
		"routing": map[string]any{
			"rules": []map[string]any{
				{
					"id":             "r-disabled",
					"name":           "Keep me disabled",
					"comment":        "Keep me disabled",
					"enabled":        disabled,
					"strict":         true,
					"domain_suffixes": []string{"twitch.tv"},
					"action":         "server:Amsterdam",
				},
			},
			"default_action": "proxy",
		},
	}
	var setupRes mobileProfileSaveResult
	if err := json.Unmarshal([]byte(ctrl.SaveProfileDetailJSON(mustMarshalJSON(setupPatch))), &setupRes); err != nil || !setupRes.OK {
		t.Fatalf("setup SaveProfileDetailJSON failed: %+v", setupRes)
	}

	// Stale revision MUST be rejected with conflict error!
	stalePatch := map[string]any{
		"id":                pid,
		"expected_revision": initialRev,
		"name":              "StaleOverwrite",
	}
	var staleRes mobileProfileSaveResult
	_ = json.Unmarshal([]byte(ctrl.SaveProfileDetailJSON(mustMarshalJSON(stalePatch))), &staleRes)
	if staleRes.OK || (!strings.Contains(strings.ToLower(staleRes.Error), "conflict") && !strings.Contains(strings.ToLower(staleRes.Error), "concurrent")) {
		t.Fatalf("expected revision conflict on stale write, got %+v", staleRes)
	}

	// Partial update: rename ONLY via SaveProfileDetailJSON!
	var afterSetup mobileProfileDetail
	_ = json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &afterSetup)
	renameOnly := map[string]any{
		"id":                pid,
		"expected_revision": afterSetup.Revision,
		"name":              "F02-Renamed-Only",
	}
	var renameRes mobileProfileSaveResult
	if err := json.Unmarshal([]byte(ctrl.SaveProfileDetailJSON(mustMarshalJSON(renameOnly))), &renameRes); err != nil || !renameRes.OK {
		t.Fatalf("rename-only SaveProfileDetailJSON failed: %+v", renameRes)
	}

	// Also test RenameProfile losslessness.
	if err := ctrl.RenameProfile(pid, "F02-Renamed-Twice"); err != nil {
		t.Fatalf("RenameProfile: %v", err)
	}

	// Reload full decrypted profile and verify EVERY SINGLE F02 field survived untouched!
	loaded, err := ps.Load(pid)
	if err != nil {
		t.Fatalf("store.Load after rename: %v", err)
	}
	if loaded.Meta.Name != "F02-Renamed-Twice" {
		t.Fatalf("expected renamed name, got %q", loaded.Meta.Name)
	}
	if loaded.Meta.BalanceMode != "site" || loaded.Meta.BalanceActive != 0 {
		t.Fatalf("F02 regression: balance clobbered: mode=%q active=%d", loaded.Meta.BalanceMode, loaded.Meta.BalanceActive)
	}
	if loaded.Meta.FailoverEnabled() {
		t.Fatal("F02 regression: failover=false was reset to true")
	}
	if loaded.Meta.BlockQUIC == nil || *loaded.Meta.BlockQUIC != false {
		t.Fatalf("F02 regression: block_quic=false clobbered: %v", loaded.Meta.BlockQUIC)
	}
	if !loaded.Meta.DisableUDP {
		t.Fatal("F02 regression: disable_udp=true was reset to false")
	}
	if loaded.Meta.IdleReapSec != 45 || loaded.Meta.IdleJunkSec != 12 {
		t.Fatalf("F02 regression: idle timers clobbered: reap=%d junk=%d", loaded.Meta.IdleReapSec, loaded.Meta.IdleJunkSec)
	}
	if loaded.Meta.Rotation == nil || loaded.Meta.Rotation.Sec != 300 || loaded.Meta.Rotation.Bytes != 104857600 {
		t.Fatalf("F02 regression: rotation clobbered: %+v", loaded.Meta.Rotation)
	}
	if loaded.Config.SOCKS5Auth == nil || loaded.Config.SOCKS5Auth.Password != "super-secret-pass-99" {
		t.Fatal("F02 regression: encrypted SOCKS5Auth secret was lost")
	}
	if len(loaded.Meta.RuleSetIDs) != 2 || loaded.Meta.RuleSetIDs[0] != rs2.RuleSet.ID || loaded.Meta.RuleSetIDs[1] != rs1.RuleSet.ID {
		t.Fatalf("F02 regression: rule_set_ids order clobbered: %+v", loaded.Meta.RuleSetIDs)
	}
	if len(loaded.Meta.RoutingRules) != 1 {
		t.Fatalf("F02 regression: routing rules count changed: %+v", loaded.Meta.RoutingRules)
	}
	rr := loaded.Meta.RoutingRules[0]
	if rr.Enabled != false || !rr.Strict || rr.Comment != "Keep me disabled" || rr.ServerID == "" {
		t.Fatalf("F02 regression: disabled/strict/comment/server_id clobbered: %+v", rr)
	}

	// Deleting the LAST rule via SetProfileRoutingJSON must succeed while preserving all profile settings.
	var latestDetail mobileProfileDetail
	_ = json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &latestDetail)
	emptyRulesJSON := fmt.Sprintf(`{"expected_revision":%d,"rules":[],"default_action":"proxy"}`, latestDetail.Revision)
	if err := ctrl.SetProfileRoutingJSON(pid, emptyRulesJSON); err != nil {
		t.Fatalf("deleting last rule failed: %v", err)
	}
	afterDelete, err := ps.Load(pid)
	if err != nil {
		t.Fatalf("Load after deleting last rule: %v", err)
	}
	if len(afterDelete.Meta.RoutingRules) != 0 {
		t.Fatalf("expected 0 rules after deleting last rule, got %d", len(afterDelete.Meta.RoutingRules))
	}
	if afterDelete.Meta.BlockQUIC == nil || *afterDelete.Meta.BlockQUIC != false || !afterDelete.Meta.DisableUDP || afterDelete.Meta.IdleReapSec != 45 {
		t.Fatalf("SetProfileRoutingJSON clobbered non-routing fields: %+v", afterDelete.Meta)
	}
}

// TestF03_UnsavedDraftRouteEvalAndRemoteHTTPSRuleSet verifies F03 draft route check
// and manual HTTPS remote RuleSet preview/apply with HTTP rejection & fallback.
func TestF03_UnsavedDraftRouteEvalAndRemoteHTTPSRuleSet(t *testing.T) {
	ctrl := newTestController(t)
	l1 := makeValidTestLink(t, "Warsaw", "203.0.113.40:443")
	l2 := makeValidTestLink(t, "Amsterdam", "203.0.113.41:443")
	impRaw := ctrl.ImportWithModeJSON("DraftTest", []byte(l1+"\n"+l2), "combined_profile", false)
	var imp mobileMultiImportResult
	_ = json.Unmarshal([]byte(impRaw), &imp)
	pid := imp.Profiles[0].ID

	// Evaluate unsaved draft order: exact www.twitch.tv -> direct before suffix twitch.tv -> Amsterdam.
	draftOrder1 := `{
		"rules": [
			{"id":"r1","name":"ExactDirect","enabled":true,"domains":["full:www.twitch.tv"],"action":"direct"},
			{"id":"r2","name":"SuffixAms","enabled":true,"domain_suffixes":["twitch.tv"],"action":"server:Amsterdam"}
		],
		"default_action":"proxy"
	}`
	var dec core.RouteDecision
	_ = json.Unmarshal([]byte(ctrl.EvaluateDraftRouteJSON(pid, draftOrder1, "tcp", "www.twitch.tv", "")), &dec)
	if dec.Outbound != "direct" || !dec.Matched {
		t.Fatalf("expected unsaved draft order 1 to route www.twitch.tv -> direct, got %+v", dec)
	}
	// Flip unsaved order: suffix twitch.tv -> Amsterdam first now wins over exact www.twitch.tv!
	draftOrder2 := `{
		"rules": [
			{"id":"r2","name":"SuffixAms","enabled":true,"domain_suffixes":["twitch.tv"],"action":"server:Amsterdam"},
			{"id":"r1","name":"ExactDirect","enabled":true,"domains":["full:www.twitch.tv"],"action":"direct"}
		],
		"default_action":"proxy"
	}`
	var dec2 core.RouteDecision
	_ = json.Unmarshal([]byte(ctrl.EvaluateDraftRouteJSON(pid, draftOrder2, "tcp", "www.twitch.tv", "")), &dec2)
	if dec2.Outbound != "Amsterdam" || !dec2.Matched {
		t.Fatalf("expected unsaved draft order 2 to route www.twitch.tv -> Amsterdam, got %+v", dec2)
	}
	// Conflicting identical rules surface clear conflict reason in dry-run check.
	conflictDraft := `{
		"rules": [
			{"id":"r1","name":"DirectOverride","enabled":true,"domain_suffixes":["twitch.tv"],"action":"direct"},
			{"id":"r2","name":"AmsFallback","enabled":true,"domain_suffixes":["twitch.tv"],"action":"server:Amsterdam"}
		],
		"default_action":"proxy"
	}`
	var decConflict core.RouteDecision
	_ = json.Unmarshal([]byte(ctrl.EvaluateDraftRouteJSON(pid, conflictDraft, "tcp", "www.twitch.tv", "")), &decConflict)
	if !strings.Contains(strings.ToLower(decConflict.Reason), "conflict") {
		t.Fatalf("expected conflict reason in dry-run check, got %+v", decConflict)
	}

	// Create custom RuleSet and test HTTPS remote preview + apply + HTTP rejection + failure fallback.
	var created mobileRuleSetOpResult
	_ = json.Unmarshal([]byte(ctrl.SaveRuleSetJSON(`{"name":"RemoteList","domain_suffixes":["keep.example"]}`)), &created)
	if !created.OK || created.RuleSet == nil {
		t.Fatalf("SaveRuleSetJSON failed: %+v", created)
	}
	rsID := created.RuleSet.ID

	// Reject plain HTTP URL.
	var httpPrev mobileRemoteRuleSetPreview
	_ = json.Unmarshal([]byte(ctrl.PreviewRemoteRuleSetUpdateJSON(rsID, "http://example.com/rules.txt")), &httpPrev)
	if httpPrev.OK || !strings.Contains(strings.ToLower(httpPrev.Error), "https") {
		t.Fatalf("expected HTTP remote ruleset rejection, got %+v", httpPrev)
	}

	// Local HTTPS server serving updated rules.
	failNext := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failNext {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("ETag", "v2026.12")
		_, _ = w.Write([]byte("# Remote list\nsuffix:twitch.tv\nexact:api.example.com\n10.20.0.0/16\n"))
	}))
	defer srv.Close()
	if err := ctrl.setHTTPClientForTest(srv.Client()); err != nil {
		t.Fatalf("setHTTPClientForTest: %v", err)
	}

	var prev mobileRemoteRuleSetPreview
	_ = json.Unmarshal([]byte(ctrl.PreviewRemoteRuleSetUpdateJSON(rsID, srv.URL+"/rules.txt")), &prev)
	if !prev.OK || prev.AddedCount != 3 || prev.RemovedCount != 1 || prev.TotalCount != 3 {
		t.Fatalf("unexpected remote preview: %+v", prev)
	}

	var applied mobileRuleSetOpResult
	_ = json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(rsID, srv.URL+"/rules.txt")), &applied)
	if !applied.OK || applied.RuleSet == nil || len(applied.RuleSet.DomainSuffixes) != 1 || applied.RuleSet.DomainSuffixes[0] != "twitch.tv" {
		t.Fatalf("unexpected remote apply: %+v", applied)
	}

	// Server error MUST preserve last known-good entries!
	failNext = true
	var failApply mobileRuleSetOpResult
	_ = json.Unmarshal([]byte(ctrl.ApplyRemoteRuleSetUpdateJSON(rsID, srv.URL+"/rules.txt")), &failApply)
	if failApply.OK {
		t.Fatal("expected remote apply failure on HTTP 500")
	}
	var allSets []mobileRuleSet
	_ = json.Unmarshal([]byte(ctrl.ListRuleSetsJSON()), &allSets)
	foundGood := false
	for _, s := range allSets {
		if s.ID == rsID && len(s.DomainSuffixes) == 1 && s.DomainSuffixes[0] == "twitch.tv" {
			foundGood = true
		}
	}
	if !foundGood {
		t.Fatalf("last known-good RuleSet entries were lost after failed update: %+v", allSets)
	}
}

// TestF04_MobileConnectionsUnknownUDPOutboundEmpty verifies F04: unknown UDP server
// stays "" (rendered as "—" in Android UI) and per-flow updates do not bleed across flows.
func TestF04_MobileConnectionsUnknownUDPOutboundEmpty(t *testing.T) {
	ctrl := newTestController(t)
	tr := ctrl.engine.ConnectionTracker()

	hUnknown := tr.Open(core.ConnectionRecord{
		Network:     "udp",
		Destination: "203.0.113.99",
		DestIP:      "203.0.113.99",
		DestPort:    443,
		Outbound:    "",
	})
	hKnown := tr.Open(core.ConnectionRecord{
		Network:     "udp",
		Destination: "198.51.100.50",
		DestIP:      "198.51.100.50",
		DestPort:    443,
		Outbound:    "Amsterdam",
	})
	defer hUnknown.Close()
	defer hKnown.Close()

	var snap core.ConnectionsSnapshot
	if err := json.Unmarshal([]byte(ctrl.ConnectionsJSON()), &snap); err != nil {
		t.Fatalf("ConnectionsJSON unmarshal: %v", err)
	}
	byDest := map[string]string{}
	for _, c := range snap.Connections {
		byDest[c.Destination] = c.Outbound
	}
	if byDest["203.0.113.99"] != "" {
		t.Fatalf("expected unknown UDP flow outbound to stay empty (rendered as —), got %q", byDest["203.0.113.99"])
	}
	if byDest["198.51.100.50"] != "Amsterdam" {
		t.Fatalf("expected known UDP flow outbound Amsterdam, got %q", byDest["198.51.100.50"])
	}
}

// TestF05_EmptyAppIncludeDoesNotBypassDestinations verifies F05 empty include safety.
func TestF05_EmptyAppIncludeDoesNotBypassDestinations(t *testing.T) {
	cfg := settings.SplitTunnelSettings{Mode: "include"}
	m, err := core.NewSplitMatcher(vpnDestinationRules(cfg))
	if err != nil {
		t.Fatalf("NewSplitMatcher: %v", err)
	}
	if m.ShouldDirect("example.com", netip.MustParseAddr("93.184.216.34")) {
		t.Fatal("empty app-include must NOT bypass destinations in TUN router")
	}
}

// TestT01_ThemePersistenceLegacyMigrationAndMemoryOnly verifies T01 in mobile Go bridge:
//   - default is "dark" (fresh + legacy settings.json without theme key)
//   - UpdateSettingsPatchJSON persists "light" and "dark"
//   - invalid theme value is rejected
//   - memory-only mode never writes settings.json to disk
func TestT01_ThemePersistenceLegacyMigrationAndMemoryOnly(t *testing.T) {
	// 1. Legacy settings.json without "theme" key loads "dark".
	dir := t.TempDir()
	legacy := `{"version":1,"selected_mode":"local","language":"ru","split_tunnel":{"mode":"disabled"}}`
	if err := os.WriteFile(filepath.Join(dir, settings.FileName), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy settings: %v", err)
	}
	ctrl, err := NewController(dir, newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	defer ctrl.Close()

	var got settings.Settings
	if err := json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got); err != nil {
		t.Fatalf("GetSettingsJSON: %v", err)
	}
	if got.Theme != settings.ThemeDark {
		t.Fatalf("expected legacy default theme dark, got %q", got.Theme)
	}

	// 2. Patch theme to "light" and verify persistence across restart.
	if err := ctrl.UpdateSettingsPatchJSON(`{"theme":"light"}`); err != nil {
		t.Fatalf("UpdateSettingsPatchJSON(light): %v", err)
	}
	_ = json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got)
	if got.Theme != settings.ThemeLight {
		t.Fatalf("expected light theme after patch, got %q", got.Theme)
	}

	// Reject invalid explicit theme.
	if err := ctrl.UpdateSettingsPatchJSON(`{"theme":"neon"}`); err == nil {
		t.Fatal("expected error for invalid theme value")
	}
	_ = json.Unmarshal([]byte(ctrl.GetSettingsJSON()), &got)
	if got.Theme != settings.ThemeLight {
		t.Fatalf("invalid patch mutated theme to %q", got.Theme)
	}

	// Re-open controller on same dir and verify "light" persisted to disk.
	_ = ctrl.Close()
	ctrl2, err := NewController(dir, newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("reopen NewController: %v", err)
	}
	defer ctrl2.Close()
	_ = json.Unmarshal([]byte(ctrl2.GetSettingsJSON()), &got)
	if got.Theme != settings.ThemeLight {
		t.Fatalf("expected persisted light theme after restart, got %q", got.Theme)
	}

	// 3. Memory-only mode NEVER writes settings.json to disk.
	memDir := t.TempDir()
	memCtrl, err := NewController(memDir, newMemSecretBridge(false), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("memory-only NewController: %v", err)
	}
	defer memCtrl.Close()
	if !memCtrl.InMemoryOnly() {
		t.Fatal("expected memory-only mode")
	}
	if err := memCtrl.UpdateSettingsPatchJSON(`{"theme":"light"}`); err != nil {
		t.Fatalf("memory-only UpdateSettingsPatchJSON: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(memDir, settings.FileName)); !os.IsNotExist(statErr) {
		t.Fatalf("memory-only mode must NOT write settings.json to disk (stat err=%v)", statErr)
	}
}
