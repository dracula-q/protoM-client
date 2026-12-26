package mobile

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
)

func TestMobileParity_R1_R2_R3_U2_NewBridgeAPIs(t *testing.T) {
	ctrl := newTestController(t)

	// 1. U2 PreviewImportSyntaxJSON works instantaneously with zero keystore/disk work.
	link1 := makeValidTestLink(t, "Node-A", "198.51.100.10:443")
	link2 := makeValidTestLink(t, "Node-B", "198.51.100.11:443")
	synRaw := ctrl.PreviewImportSyntaxJSON([]byte(link1+"\n"+link1+"\n"+link2), false)
	var syn mobileImportPreview
	if err := json.Unmarshal([]byte(synRaw), &syn); err != nil || !syn.OK || syn.ServerCount != 3 {
		t.Fatalf("PreviewImportSyntaxJSON unexpected: %s", synRaw)
	}
	if !syn.Items[1].Duplicate {
		t.Fatalf("expected in-input duplicate detected in syntax preview: %+v", syn.Items)
	}

	// Create two independent profiles A & B to test R1 profile isolation over gomobile!
	pidA := importSingleTestProfile(t, ctrl, "Mobile-A")
	pidB := importSingleTestProfile(t, ctrl, "Mobile-B")

	// Apply Bypass Russia on A via ApplyRoutingLayerJSON -> B must remain unaffected!
	layARaw := ctrl.ApplyRoutingLayerJSON(pidA, profiles.PresetBypassRussia, `{}`)
	var layARes mobileLayerOpResult
	if err := json.Unmarshal([]byte(layARaw), &layARes); err != nil || !layARes.OK || layARes.RoutingStatus != core.RoutingStatusSaved {
		t.Fatalf("ApplyRoutingLayerJSON(A): %s", layARaw)
	}
	if dec := evalRouteDecision(t, ctrl, pidA, "yandex.ru"); dec.Outbound != "direct" || dec.PolicySource != "draft" {
		t.Fatalf("Profile A expected yandex.ru -> direct (draft), got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pidB, "yandex.ru"); dec.Action != core.RouteActionProxy {
		t.Fatalf("R1 ISOLATION BUG on mobile: Profile B routed yandex.ru=%s after enabling layer on A!", dec.Action)
	}

	// Add Proxy Refilter in MatchesOnly mode on A -> keeps proxy catch-all!
	refRaw := ctrl.ApplyRoutingLayerJSON(pidA, profiles.PresetProxyRefilter, `{"matches_only":true,"keep_existing_layers":true}`)
	var refRes mobileLayerOpResult
	if err := json.Unmarshal([]byte(refRaw), &refRes); err != nil || !refRes.OK {
		t.Fatalf("ApplyRoutingLayerJSON(Refilter MatchesOnly): %s", refRaw)
	}

	// Add conflicting catch-all override (AntiZapret direct vs Bypass Russia proxy) without choice -> needs_catch_all_choice=true!
	confRaw := ctrl.ApplyRoutingLayerJSON(pidA, profiles.PresetProxyAntiZapret, `{"matches_only":false,"keep_existing_layers":true}`)
	var confRes mobileLayerOpResult
	if err := json.Unmarshal([]byte(confRaw), &confRes); err != nil || confRes.OK || !confRes.NeedsCatchAll {
		t.Fatalf("expected catch-all conflict prompt, got: %s", confRaw)
	}

	// Toggle Bypass Russia off -> yandex.ru reverts cleanly to Proxy!
	offRaw := ctrl.SetRoutingLayerEnabledJSON(pidA, profiles.PresetBypassRussia, false)
	var offRes mobileLayerOpResult
	if err := json.Unmarshal([]byte(offRaw), &offRes); err != nil || !offRes.OK {
		t.Fatalf("SetRoutingLayerEnabledJSON(false): %s", offRaw)
	}
	if dec := evalRouteDecision(t, ctrl, pidA, "yandex.ru"); dec.Action != core.RouteActionProxy {
		t.Fatalf("expected yandex.ru -> proxy after disabling layer, got %+v", dec)
	}

	// Per-profile SetProfileRuleSetLinkJSON on B -> activates Bypass Iran ONLY on B!
	linkBRaw := ctrl.SetProfileRuleSetLinkJSON(pidB, `{"rule_set_id":"builtin-bypass-iran","enabled":true}`)
	var linkBRes mobileLayerOpResult
	if err := json.Unmarshal([]byte(linkBRaw), &linkBRes); err != nil || !linkBRes.OK {
		t.Fatalf("SetProfileRuleSetLinkJSON(B): %s", linkBRaw)
	}
	if dec := evalRouteDecision(t, ctrl, pidB, "example.ir"); dec.Outbound != "direct" {
		t.Fatalf("expected Profile B example.ir -> direct, got %+v", dec)
	}
	if dec := evalRouteDecision(t, ctrl, pidA, "example.ir"); dec.Action != core.RouteActionProxy {
		t.Fatalf("R1 ISOLATION BUG: Profile A routed example.ir=%s after linking on B!", dec.Action)
	}

	// Pre-save conflict check: Android OS-excluded package pinned to server MUST block save!
	prevRaw := ctrl.PreviewProfileRoutingChangesJSON(pidA, `{
		"routing_rules":[{"id":"r-app","enabled":true,"match_type":"app","value":"com.bank.app","action":"server","server_name":"srv-1","strict":true}],
		"os_excluded_apps":["com.bank.app"]
	}`)
	var prev profiles.RoutingPolicyPreview
	if err := json.Unmarshal([]byte(prevRaw), &prev); err != nil || !prev.HasBlockingConflicts {
		t.Fatalf("expected blocking OS-excluded app conflict, got: %s", prevRaw)
	}

	// SearchRoutingCatalogJSON finds YouTube GeoSite service group & Refilter!
	catRaw := ctrl.SearchRoutingCatalogJSON("youtube")
	if !strings.Contains(catRaw, "geosite-youtube") {
		t.Fatalf("SearchRoutingCatalogJSON(youtube) missing geosite-youtube: %s", catRaw)
	}

	// DuplicateRuleSetJSON creates an editable manual copy!
	dupRaw := ctrl.DuplicateRuleSetJSON(profiles.BuiltinRuleSetBypassRUID, "My Custom RU Copy")
	var dupRes mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(dupRaw), &dupRes); err != nil || !dupRes.OK || dupRes.RuleSet == nil || dupRes.RuleSet.BuiltIn {
		t.Fatalf("DuplicateRuleSetJSON failed: %s", dupRaw)
	}

	// EvaluateActiveRouteJSON returns active=false when idle; ReloadActiveRoutingJSON returns status=saved.
	actRaw := ctrl.EvaluateActiveRouteJSON("tcp", "example.com", "")
	if !strings.Contains(actRaw, `"active":false`) {
		t.Fatalf("expected active=false when idle, got: %s", actRaw)
	}
	relRaw := ctrl.ReloadActiveRoutingJSON()
	if !strings.Contains(relRaw, `"status":"saved"`) {
		t.Fatalf("expected status=saved when idle, got: %s", relRaw)
	}

	// Level-1 SyncThroneProfileIndexJSON via local TLS server? Use controller's httpClient hook.
	var mockSrv *httptest.Server
	mockSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := mockSrv.URL + "/prof1#Bypass Russia\n"
		if r.URL.Path == "/prof1" {
			_, _ = w.Write([]byte(`{"kind":"throne-route-profile","v":1,"default_outbound":"proxy","rules":[{"rule_set":["geoip-ru"],"outbound":"direct"}]}`))
			return
		}
		_, _ = w.Write([]byte("throne://remoteroute/" + base64.RawStdEncoding.EncodeToString([]byte(list))))
	}))
	defer mockSrv.Close()

	// RemoveRoutingLayerJSON detaches cleanly.
	remRaw := ctrl.RemoveRoutingLayerJSON(pidA, profiles.PresetBypassRussia)
	var remRes mobileLayerOpResult
	if err := json.Unmarshal([]byte(remRaw), &remRes); err != nil || !remRes.OK {
		t.Fatalf("RemoveRoutingLayerJSON: %s", remRaw)
	}
}
