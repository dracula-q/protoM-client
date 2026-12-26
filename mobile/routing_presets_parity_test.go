package mobile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/settings"
)

func importSingleTestProfile(t *testing.T, ctrl *Controller, name string) string {
	t.Helper()
	link := makeValidTestLink(t, "Warsaw", "203.0.113.40:443")
	impRaw := ctrl.ImportWithModeJSON(name, []byte(link), "combined_profile", false)
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatalf("ImportWithModeJSON failed: %s", impRaw)
	}
	return imp.Profiles[0].ID
}

func evalRouteDecision(t *testing.T, ctrl *Controller, pid, host string) core.RouteDecision {
	t.Helper()
	raw := ctrl.EvaluateRouteJSON(pid, "tcp", host, "")
	var dec core.RouteDecision
	if err := json.Unmarshal([]byte(raw), &dec); err != nil {
		t.Fatalf("unmarshal EvaluateRouteJSON(%q): %v (%s)", host, err, raw)
	}
	return dec
}

// TestBug1_SplitTunnelExcludeParityBetweenEvaluateAndRuntime proves Bug 1 is fixed:
// bypass.example in split-tunnel exclude mode resolves to Direct in BOTH EvaluateRouteJSON,
// EvaluateDraftRouteJSON, and the compiled runtime VPN core.RoutingConfig.
func TestBug1_SplitTunnelExcludeParityBetweenEvaluateAndRuntime(t *testing.T) {
	ctrl := newTestController(t)
	pid := importSingleTestProfile(t, ctrl, "ParityProfile")

	// Configure split-tunnel exclude with bypass.example.
	if err := ctrl.SetSplitTunnelJSON(`{"mode":"exclude","domains":["bypass.example"]}`); err != nil {
		t.Fatalf("SetSplitTunnelJSON: %v", err)
	}

	// 1. Dry-run EvaluateRouteJSON -> Direct for bypass.example, Proxy for normal.example.
	decBypass := evalRouteDecision(t, ctrl, pid, "bypass.example")
	decSub := evalRouteDecision(t, ctrl, pid, "api.bypass.example")
	decNormal := evalRouteDecision(t, ctrl, pid, "normal.example")
	if decBypass.Action != core.RouteActionDirect || decBypass.Outbound != "direct" {
		t.Fatalf("expected bypass.example -> direct in EvaluateRouteJSON, got %+v", decBypass)
	}
	if decSub.Action != core.RouteActionDirect || decSub.Outbound != "direct" {
		t.Fatalf("expected api.bypass.example -> direct in EvaluateRouteJSON, got %+v", decSub)
	}
	if decNormal.Action != core.RouteActionProxy || decNormal.Outbound == "direct" {
		t.Fatalf("expected normal.example -> proxy in EvaluateRouteJSON, got %+v", decNormal)
	}

	// 2. Draft EvaluateDraftRouteJSON -> exact same parity.
	var draftDec core.RouteDecision
	if err := json.Unmarshal([]byte(ctrl.EvaluateDraftRouteJSON(pid, `{"rules":[],"default_action":"proxy"}`, "tcp", "bypass.example", "")), &draftDec); err != nil {
		t.Fatalf("unmarshal EvaluateDraftRouteJSON: %v", err)
	}
	if draftDec.Action != core.RouteActionDirect || draftDec.Outbound != "direct" {
		t.Fatalf("expected bypass.example -> direct in EvaluateDraftRouteJSON, got %+v", draftDec)
	}

	// 3. Runtime routing config compiled for StartVPN -> exact same decision.
	ctrl.storeMu.RLock()
	meta, err := ctrl.store.GetMeta(pid)
	if err != nil {
		ctrl.storeMu.RUnlock()
		t.Fatalf("GetMeta: %v", err)
	}
	splitCfg := vpnDestinationRules(ctrl.settingsStore.Get().SplitTunnel)
	rtCfg := compileProfileRoutingConfigPtr(meta, splitCfg, ctrl.store.ListRuleSets(), ctrl.store.ListServers())
	ctrl.storeMu.RUnlock()

	if rtCfg == nil {
		t.Fatal("expected non-nil runtime core.RoutingConfig when split exclude is active")
	}
	rtRouter, err := core.NewRouter(*rtCfg, meta.ServerNames...)
	if err != nil {
		t.Fatalf("core.NewRouter(runtime): %v", err)
	}
	rtBypass := rtRouter.Evaluate(core.RouteTarget{Network: "tcp", Host: "bypass.example"})
	rtNormal := rtRouter.Evaluate(core.RouteTarget{Network: "tcp", Host: "normal.example"})
	if rtBypass.Action != decBypass.Action || rtBypass.Outbound != decBypass.Outbound {
		t.Fatalf("runtime vs dry-run mismatch for bypass.example: runtime=%+v eval=%+v", rtBypass, decBypass)
	}
	if rtNormal.Action != decNormal.Action || rtNormal.Outbound != decNormal.Outbound {
		t.Fatalf("runtime vs dry-run mismatch for normal.example: runtime=%+v eval=%+v", rtNormal, decNormal)
	}

	// 4. StartVPN accepts the compiled routing config cleanly and closes tunFD on Stop.
	rfd, wfd := makePipeFD(t)
	defer closeFD(wfd)
	if err := ctrl.StartVPN(pid, int32(rfd), 1500, "198.18.0.1/30", "198.18.0.2", "block"); err != nil {
		t.Fatalf("StartVPN with split exclude failed: %v", err)
	}
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// TestBug2_RuleSetEnabledAttachmentSyncParity proves Bug 2 is fixed:
// disabled Bypass Iran NEVER routes example.ir even if listed in meta.RuleSetIDs,
// and attachment_status stays 100% synchronized across attach/disable/enable/detach.
func TestBug2_RuleSetEnabledAttachmentSyncParity(t *testing.T) {
	ctrl := newTestController(t)
	pid := importSingleTestProfile(t, ctrl, "IranSyncProfile")
	if err := ctrl.SetSelectedProfile(pid); err != nil {
		t.Fatalf("SetSelectedProfile: %v", err)
	}

	findSet := func(id string) mobileRuleSet {
		t.Helper()
		var sets []mobileRuleSet
		if err := json.Unmarshal([]byte(ctrl.ListRuleSetsForProfileJSON(pid)), &sets); err != nil {
			t.Fatalf("unmarshal ListRuleSetsForProfileJSON: %v", err)
		}
		for _, rs := range sets {
			if rs.ID == id {
				return rs
			}
		}
		t.Fatalf("RuleSet %q not found in catalog", id)
		return mobileRuleSet{}
	}

	// Initially Bypass Iran is not attached and disabled -> example.ir goes to proxy.
	iran := findSet(profiles.BuiltinRuleSetBypassIranID)
	if iran.AttachmentStatus != profiles.RuleSetStatusNotAttached || iran.Enabled {
		t.Fatalf("expected initial Bypass Iran not_attached & disabled, got status=%q enabled=%t", iran.AttachmentStatus, iran.Enabled)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.ir"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected unattached Bypass Iran to route example.ir -> proxy, got %+v", dec)
	}

	// Attach Bypass Iran -> attaches on this profile via per-profile RuleSetLinks without mutating global Enabled -> status=active, example.ir -> direct.
	attRaw, err := ctrl.AttachRuleSetToProfile(pid, profiles.BuiltinRuleSetBypassIranID, true)
	if err != nil {
		t.Fatalf("AttachRuleSetToProfile(true): %v", err)
	}
	var attRes mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(attRaw), &attRes); err != nil || !attRes.OK || attRes.RuleSet == nil {
		t.Fatalf("unexpected attach result: %s", attRaw)
	}
	if attRes.RuleSet.AttachmentStatus != profiles.RuleSetStatusActive || attRes.RuleSet.GloballyDisabled {
		t.Fatalf("expected active & not globally disabled after attach, got %+v", attRes.RuleSet)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.ir"); dec.Outbound != "direct" {
		t.Fatalf("expected active Bypass Iran to route example.ir -> direct, got %+v", dec)
	}

	// Disable Bypass Iran while STILL attached in meta.RuleSetIDs -> status=attached_disabled,
	// and BOTH dry-run AND runtime MUST NOT route example.ir direct!
	disRaw, err := ctrl.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, false)
	if err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}
	var disRes mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(disRaw), &disRes); err != nil || !disRes.OK || disRes.RuleSet == nil {
		t.Fatalf("unexpected disable result: %s", disRaw)
	}
	if disRes.RuleSet.AttachmentStatus != profiles.RuleSetStatusAttachedDisabled || disRes.RuleSet.Enabled {
		t.Fatalf("expected attached_disabled & enabled=false, got %+v", disRes.RuleSet)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.ir"); dec.Action != core.RouteActionProxy {
		t.Fatalf("disabled Bypass Iran MUST NOT route example.ir direct, got %+v", dec)
	}
	// Verify compiled runtime config agrees 100%.
	ctrl.storeMu.RLock()
	meta, _ := ctrl.store.GetMeta(pid)
	rtCfg := compileProfileRoutingConfig(meta, core.SplitTunnelConfig{}, ctrl.store.ListRuleSets(), ctrl.store.ListServers())
	ctrl.storeMu.RUnlock()
	rtRouter, err := core.NewRouter(rtCfg, meta.ServerNames...)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	if rtDec := rtRouter.Evaluate(core.RouteTarget{Network: "tcp", Host: "example.ir"}); rtDec.Action != core.RouteActionProxy {
		t.Fatalf("runtime router routed example.ir=%s despite disabled Bypass Iran", rtDec.Action)
	}

	// Re-enable -> active again -> direct.
	if _, err := ctrl.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, true); err != nil {
		t.Fatalf("SetRuleSetEnabled(true): %v", err)
	}
	if rs := findSet(profiles.BuiltinRuleSetBypassIranID); rs.AttachmentStatus != profiles.RuleSetStatusActive || !rs.Enabled {
		t.Fatalf("expected active after re-enable, got %+v", rs)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.ir"); dec.Outbound != "direct" {
		t.Fatalf("expected re-enabled Bypass Iran to route example.ir -> direct, got %+v", dec)
	}

	// Detach -> not_attached -> proxy.
	detRaw, err := ctrl.AttachRuleSetToProfile(pid, profiles.BuiltinRuleSetBypassIranID, false)
	if err != nil {
		t.Fatalf("AttachRuleSetToProfile(false): %v", err)
	}
	var detRes mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(detRaw), &detRes); err != nil || !detRes.OK || detRes.RuleSet == nil {
		t.Fatalf("unexpected detach result: %s", detRaw)
	}
	if detRes.RuleSet.AttachmentStatus != profiles.RuleSetStatusNotAttached {
		t.Fatalf("expected not_attached after detach, got %+v", detRes.RuleSet)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.ir"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected detached Bypass Iran to route example.ir -> proxy, got %+v", dec)
	}
}

// TestRoutingPresetsIDNZoneDefaultActionAndMirror verifies:
//   - ListRoutingPresetsJSON & ApplyRoutingPreset (Bypass Russia, Proxy AntiZapret)
//   - Cyrillic .рф IDN domain zone matching
//   - DefaultRouteAction: direct persistence & runtime parity
//   - RuleSetMirror getter/setter/validation & ListRuleSets payload fields
func TestRoutingPresetsIDNZoneDefaultActionAndMirror(t *testing.T) {
	ctrl := newTestController(t)
	pid := importSingleTestProfile(t, ctrl, "ThroneProfile")

	// 1. ListRoutingPresetsJSON returns all 6 built-in presets.
	var presets []mobileRoutingPreset
	if err := json.Unmarshal([]byte(ctrl.ListRoutingPresetsJSON()), &presets); err != nil {
		t.Fatalf("unmarshal ListRoutingPresetsJSON: %v", err)
	}
	if len(presets) < 6 {
		t.Fatalf("expected at least 6 routing presets, got %d", len(presets))
	}

	// Add a custom personal rule before applying a preset to verify presets preserve custom rules.
	if err := ctrl.SetProfileRoutingJSON(pid, `{"rules":[{"id":"custom-block","name":"Tracker","enabled":true,"domain_suffixes":["tracker.invalid"],"action":"block"}]}`); err != nil {
		t.Fatalf("SetProfileRoutingJSON custom rule: %v", err)
	}

	// 2. Apply "Bypass Russia" preset layer: .ru & .рф go Direct, unmatched goes Proxy, custom rule preserved,
	//    personal profile.DefaultRouteAction untouched!
	resRaw, err := ctrl.ApplyRoutingPreset(pid, profiles.PresetBypassRussia)
	if err != nil {
		t.Fatalf("ApplyRoutingPreset(bypass-russia): %v", err)
	}
	var res mobileProfileSaveResult
	if err := json.Unmarshal([]byte(resRaw), &res); err != nil || !res.OK || res.Profile == nil {
		t.Fatalf("unexpected preset apply result: %s", resRaw)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "yandex.ru"); dec.Outbound != "direct" {
		t.Fatalf("expected yandex.ru -> direct under Bypass Russia, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "госуслуги.рф"); dec.Outbound != "direct" {
		t.Fatalf("expected госуслуги.рф -> direct under Bypass Russia, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "example.com"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected example.com -> proxy under Bypass Russia, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "ads.tracker.invalid"); dec.Outbound != "block" {
		t.Fatalf("expected custom rule preserved after preset apply, got %+v", dec)
	}

	// 3. Apply "Proxy AntiZapret" preset layer: effective catch-all == direct, blocked sites -> proxy!
	azRaw, err := ctrl.ApplyRoutingPreset(pid, profiles.PresetProxyAntiZapret)
	if err != nil {
		t.Fatalf("ApplyRoutingPreset(proxy-antizapret): %v", err)
	}
	var azRes mobileProfileSaveResult
	if err := json.Unmarshal([]byte(azRaw), &azRes); err != nil || !azRes.OK || azRes.Profile == nil {
		t.Fatalf("unexpected AntiZapret preset result: %s", azRaw)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "discord.com"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected discord.com -> proxy under Proxy AntiZapret, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "unlisted.example.org"); dec.Outbound != "direct" {
		t.Fatalf("expected unlisted.example.org -> direct under Proxy AntiZapret, got %+v", dec)
	}

	// Verify profile detail reports effective_catch_all=direct, routing_layers, and active_preset_id.
	var detail mobileProfileDetail
	if err := json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &detail); err != nil {
		t.Fatalf("unmarshal GetProfileDetailJSON: %v", err)
	}
	if detail.EffectiveCatchAll != profiles.RouteActionDirect {
		t.Fatalf("expected effective_catch_all=direct in detail, got %q", detail.EffectiveCatchAll)
	}
	if detail.ActivePresetID != profiles.PresetProxyAntiZapret {
		t.Fatalf("expected active_preset_id=%q, got %q", profiles.PresetProxyAntiZapret, detail.ActivePresetID)
	}

	// 4. Explicit .рф zone rule + DefaultRouteAction: direct via SetProfileRoutingJSON.
	if err := ctrl.SetProfileRoutingJSON(pid, `{
		"rules": [
			{"id":"zone-rf","name":"RF zone","enabled":true,"domain_suffixes":[".рф"],"action":"proxy"}
		],
		"default_action":"direct"
	}`); err != nil {
		t.Fatalf("SetProfileRoutingJSON .рф: %v", err)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "портал.рф"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected портал.рф -> proxy via .рф zone rule, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "plain.example.net"); dec.Outbound != "direct" {
		t.Fatalf("expected plain.example.net -> direct via DefaultRouteAction, got %+v", dec)
	}

	// 5. Mirror getter/setter/validation.
	if got := ctrl.GetRuleSetMirror(); got != settings.RuleSetMirrorDirect {
		t.Fatalf("expected default mirror=direct, got %q", got)
	}
	if err := ctrl.SetRuleSetMirror(settings.RuleSetMirrorJSDelivrFastly); err != nil {
		t.Fatalf("SetRuleSetMirror(jsdelivr_fastly): %v", err)
	}
	if got := ctrl.GetRuleSetMirror(); got != settings.RuleSetMirrorJSDelivrFastly {
		t.Fatalf("expected mirror=jsdelivr_fastly, got %q", got)
	}
	if err := ctrl.SetRuleSetMirror(settings.RuleSetMirrorJSDelivrCF); err != nil {
		t.Fatalf("SetRuleSetMirror(jsdelivr_cf): %v", err)
	}
	if !strings.Contains(ctrl.GetSettingsJSON(), `"rule_set_mirror":"jsdelivr_cf"`) {
		t.Fatalf("expected rule_set_mirror in GetSettingsJSON: %s", ctrl.GetSettingsJSON())
	}
	if err := ctrl.SetRuleSetMirror("invalid_mirror"); err == nil {
		t.Fatal("expected error for invalid mirror")
	}

	// 6. ListRuleSetsJSON exposes attachment_status, remote_urls, and honest coverage_summary.
	var sets []mobileRuleSet
	if err := json.Unmarshal([]byte(ctrl.ListRuleSetsForProfileJSON(pid)), &sets); err != nil {
		t.Fatalf("unmarshal ListRuleSetsForProfileJSON: %v", err)
	}
	var foundRU, foundAZ, foundRF bool
	for _, rs := range sets {
		if rs.ID == profiles.BuiltinRuleSetBypassRUID {
			foundRU = true
			if len(rs.RemoteURLs) < 4 || rs.CoverageSummary == "" {
				t.Fatalf("expected 4 Throne dependencies & coverage_summary on Bypass Russia, got %+v", rs)
			}
		}
		if rs.ID == profiles.BuiltinRuleSetProxyAntiZapretID {
			foundAZ = true
			if rs.AttachmentStatus != profiles.RuleSetStatusActive || len(rs.RemoteURLs) < 1 || rs.CoverageSummary == "" {
				t.Fatalf("expected active AntiZapret with remote_urls & coverage_summary, got %+v", rs)
			}
		}
		if rs.ID == profiles.BuiltinRuleSetProxyRefilterID {
			foundRF = true
			if len(rs.RemoteURLs) < 2 || rs.CoverageSummary == "" {
				t.Fatalf("expected Refilter with 2 .srs remote_urls & coverage_summary, got %+v", rs)
			}
		}
	}
	if !foundRU || !foundAZ || !foundRF {
		t.Fatalf("missing expected built-in rule sets: foundRU=%t foundAZ=%t foundRF=%t", foundRU, foundAZ, foundRF)
	}

	// 7. Remote RuleSet preview/apply works through controller HTTP client.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("domain:blocked-test.example\n198.51.100.0/24\n"))
	}))
	defer srv.Close()
	ctrl.storeMu.Lock()
	ctrl.httpClient = srv.Client()
	ctrl.storeMu.Unlock()

	prevRaw := ctrl.PreviewRemoteRuleSetUpdateJSON(profiles.BuiltinRuleSetProxyAntiZapretID, srv.URL+"/list.txt")
	var prev mobileRemoteRuleSetPreview
	if err := json.Unmarshal([]byte(prevRaw), &prev); err != nil || !prev.OK || prev.TotalCount < 2 {
		t.Fatalf("PreviewRemoteRuleSetUpdateJSON failed: %s", prevRaw)
	}
	applyRaw := ctrl.ApplyRemoteRuleSetUpdateJSON(profiles.BuiltinRuleSetProxyAntiZapretID, srv.URL+"/list.txt")
	var applyRes mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(applyRaw), &applyRes); err != nil || !applyRes.OK || applyRes.RuleSet == nil {
		t.Fatalf("ApplyRemoteRuleSetUpdateJSON failed: %s", applyRaw)
	}
	if len(applyRes.RuleSet.CIDRs) != 1 || applyRes.RuleSet.CIDRs[0] != "198.51.100.0/24" {
		t.Fatalf("expected updated CIDR in applied rule set, got %+v", applyRes.RuleSet)
	}
}

// TestBugHuntRegressions_RedactedURLRoundTripCatchAllParsePayloadAndURLHost verifies
// all 3 defects reported in #76 stay permanently fixed:
//  1. Redacted [REDACTED] remote_url/remote_urls round-tripping through ListRuleSetsJSON ->
//     SaveRuleSetJSON & ApplyRemoteRuleSetUpdateJSON preserves stored unredacted URLs & metadata.
//  2. Unsupported default_action ("server:...") is rejected explicitly instead of silently dropped.
//  3. ParseRuleSetPayloadText decodes sing-box JSON / Throne text, and EvaluateRouteJSON
//     normalizes pasted URLs (https://host/path) and host:port cleanly.
func TestBugHuntRegressions_RedactedURLRoundTripCatchAllParsePayloadAndURLHost(t *testing.T) {
	ctrl := newTestController(t)
	pid := importSingleTestProfile(t, ctrl, "RegressionProfile")

	// Live TLS server serving a custom single-URL RuleSet.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/secret-token-path/ads.txt" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("youtube.com\nexact:api.only.example\n+.sub.example\nip:198.51.100.7\n"))
	}))
	defer srv.Close()
	ctrl.storeMu.Lock()
	ctrl.httpClient = srv.Client()
	ctrl.storeMu.Unlock()

	secretURL := srv.URL + "/secret-token-path/ads.txt"

	// 1a. Create custom single-URL remote RuleSet.
	createRaw := ctrl.SaveRuleSetJSON(`{"name":"CustomRemote","remote_url":"` + secretURL + `","domain_suffixes":["initial.example"]}`)
	var created mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(createRaw), &created); err != nil || !created.OK || created.RuleSet == nil {
		t.Fatalf("SaveRuleSetJSON create failed: %s", createRaw)
	}
	customID := created.RuleSet.ID
	if !strings.Contains(created.RuleSet.RemoteURL, "[REDACTED]") {
		t.Fatalf("expected UI remote_url to be redacted, got %q", created.RuleSet.RemoteURL)
	}

	// Simulate Android Edit -> Save round-trip sending redacted remote_url & remote_urls back.
	editPayload, _ := json.Marshal(created.RuleSet)
	savedRaw := ctrl.SaveRuleSetJSON(string(editPayload))
	var saved mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(savedRaw), &saved); err != nil || !saved.OK {
		t.Fatalf("SaveRuleSetJSON round-trip failed: %s", savedRaw)
	}

	// 1-click Update with "" AND even with redacted URL MUST fetch the real stored secretURL!
	for _, override := range []string{"", created.RuleSet.RemoteURL} {
		updRaw := ctrl.ApplyRemoteRuleSetUpdateJSON(customID, override)
		var upd mobileRuleSetOpResult
		if err := json.Unmarshal([]byte(updRaw), &upd); err != nil || !upd.OK || upd.RuleSet == nil {
			t.Fatalf("ApplyRemoteRuleSetUpdateJSON(override=%q) failed: %s", override, updRaw)
		}
		if len(upd.RuleSet.DomainSuffixes) < 2 || len(upd.RuleSet.CIDRs) != 1 {
			t.Fatalf("unexpected updated entries for override=%q: %+v", override, upd.RuleSet)
		}
	}

	// 1b. Round-trip built-in single-URL Block Ads set through ListRuleSetsJSON -> SaveRuleSetJSON
	// and verify stored unredacted GitHub URL, BuiltIn, TemplateKey, and CoverageNote stay intact!
	var allSets []mobileRuleSet
	if err := json.Unmarshal([]byte(ctrl.ListRuleSetsForProfileJSON(pid)), &allSets); err != nil {
		t.Fatalf("ListRuleSetsForProfileJSON: %v", err)
	}
	var blockAds mobileRuleSet
	for _, rs := range allSets {
		if rs.ID == profiles.BuiltinRuleSetBlockAdsID {
			blockAds = rs
			break
		}
	}
	if blockAds.ID == "" {
		t.Fatal("builtin-block-ads not found")
	}
	blockAdsPayload, _ := json.Marshal(blockAds)
	if resRaw := ctrl.SaveRuleSetJSON(string(blockAdsPayload)); !strings.Contains(resRaw, `"ok":true`) {
		t.Fatalf("SaveRuleSetJSON builtin-block-ads failed: %s", resRaw)
	}
	ctrl.storeMu.RLock()
	storedAds, err := ctrl.store.GetRuleSet(profiles.BuiltinRuleSetBlockAdsID)
	ctrl.storeMu.RUnlock()
	if err != nil {
		t.Fatalf("GetRuleSet(builtin-block-ads): %v", err)
	}
	if !storedAds.BuiltIn || len(storedAds.EffectiveRemoteURLs()) == 0 || strings.Contains(storedAds.EffectiveRemoteURLs()[0], "[REDACTED]") {
		t.Fatalf("builtin-block-ads metadata or unredacted URL corrupted on SaveRuleSetJSON: %+v", storedAds)
	}

	// 2. Catch-all default_action supports valid "server:<name>" (e.g. "server:Warsaw"),
	//    while unknown servers ("server:NonExistent") or unsupported values ("bogus") MUST be rejected!
	if err := ctrl.SetProfileRoutingJSON(pid, `{"rules":[],"default_action":"server:NonExistent"}`); err == nil {
		t.Fatal("expected SetProfileRoutingJSON to reject unknown server in default_action=server:NonExistent")
	}
	if err := ctrl.SetProfileRoutingJSON(pid, `{"rules":[],"default_action":"bogus"}`); err == nil {
		t.Fatal("expected SetProfileRoutingJSON to reject unsupported default_action=bogus")
	}
	if err := ctrl.SetProfileRoutingJSON(pid, `{"rules":[],"default_action":"server:Warsaw"}`); err != nil {
		t.Fatalf("expected SetProfileRoutingJSON to accept valid default_action=server:Warsaw, got %v", err)
	}
	if dec := evalRouteDecision(t, ctrl, pid, "remaining.example"); dec.Action != core.ServerAction("Warsaw") || dec.Outbound != "Warsaw" {
		t.Fatalf("expected default_action=server:Warsaw to route remaining.example to Warsaw, got %+v", dec)
	}

	// 3a. ParseRuleSetPayloadText decodes sing-box JSON and Throne text cleanly.
	singJSON := `{"version":2,"rules":[{"domain":["exact.test"],"domain_suffix":["youtube.com"],"ip_cidr":["198.51.100.0/24"]}]}`
	parsed, err := ctrl.ParseRuleSetPayloadText([]byte(singJSON))
	if err != nil {
		t.Fatalf("ParseRuleSetPayloadText(sing-box JSON): %v", err)
	}
	if !strings.Contains(parsed, "youtube.com") || !strings.Contains(parsed, "exact:exact.test") || !strings.Contains(parsed, "198.51.100.0/24") {
		t.Fatalf("unexpected ParseRuleSetPayloadText output: %q", parsed)
	}

	// 3b. EvaluateRouteJSON extracts host cleanly from pasted URLs and host:port.
	if err := ctrl.SetProfileRoutingJSON(pid, `{"rules":[{"id":"r-yt","name":"YouTube","enabled":true,"domain_suffixes":["youtube.com"],"action":"direct"}],"default_action":"proxy"}`); err != nil {
		t.Fatalf("SetProfileRoutingJSON youtube: %v", err)
	}
	for _, pasted := range []string{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "www.youtube.com:443", "www.youtube.com/shorts"} {
		dec := evalRouteDecision(t, ctrl, pid, pasted)
		if dec.Action != core.RouteActionDirect {
			t.Fatalf("expected pasted %q -> direct, got %+v", pasted, dec)
		}
	}
}
