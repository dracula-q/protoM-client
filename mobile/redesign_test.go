package mobile

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/logbuf"
	"github.com/dracula-q/protoM-client/internal/subscriptions"
)

func makeValidTestLink(t *testing.T, name, addr string) string {
	t.Helper()
	var uid [8]byte
	var psk [32]byte
	for i := range uid {
		uid[i] = byte(i + 1 + len(name))
	}
	for i := range psk {
		psk[i] = byte(i + 17 + len(addr))
	}
	link := config.Link{
		UserID:        uid,
		PSK:           psk,
		DialectSecret: psk,
		Epoch:         "1",
		Server:        addr,
		Name:          name,
	}
	return link.String()
}

func newTestController(t *testing.T) *Controller {
	t.Helper()
	ctrl, err := NewController(t.TempDir(), newMemSecretBridge(true), &stubPlatformBridge{}, nil)
	if err != nil {
		t.Fatalf("NewController: %v", err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })
	return ctrl
}

func TestConnectionsJSONAndClearClosed(t *testing.T) {
	ctrl := newTestController(t)
	tr := ctrl.engine.ConnectionTracker()

	h1 := tr.Open(core.ConnectionRecord{
		Network:     "tcp",
		Destination: "www.twitch.tv",
		DestIP:      "151.101.66.167",
		DestPort:    443,
		Outbound:    "Amsterdam",
		Rule:        "twitch.tv",
		Reason:      "rule:server",
	})
	h1.AddBytes(1200, 4800)

	h2 := tr.Open(core.ConnectionRecord{
		Network:     "udp",
		Destination: "dns.google",
		DestIP:      "8.8.8.8",
		DestPort:    53,
		Outbound:    "direct",
		Rule:        "bypass-lan",
		Reason:      "rule:direct",
	})
	h2.Close()

	raw := ctrl.ConnectionsJSON()
	var snap core.ConnectionsSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatalf("unmarshal ConnectionsJSON: %v", err)
	}
	if snap.ActiveCount != 1 || snap.ClosedCount != 1 || len(snap.Connections) != 2 {
		t.Fatalf("unexpected connections snapshot: %+v", snap)
	}
	if snap.Connections[0].Destination != "www.twitch.tv" || snap.Connections[0].RxBytes != 4800 {
		t.Fatalf("unexpected active connection: %+v", snap.Connections[0])
	}

	ctrl.ClearClosedConnections()
	var after core.ConnectionsSnapshot
	if err := json.Unmarshal([]byte(ctrl.ConnectionsJSON()), &after); err != nil {
		t.Fatalf("unmarshal after clear: %v", err)
	}
	if after.ActiveCount != 1 || after.ClosedCount != 0 {
		t.Fatalf("expected 1 active and 0 closed after clear, got %+v", after)
	}
	h1.Close()
}

func TestEnhancedTrafficHistoryAndDebugLogs(t *testing.T) {
	ctrl := newTestController(t)
	t0 := time.Now().UTC().Add(-5 * time.Second)

	ctrl.throughput.RecordDetailed(t0, 0, 0, 2, []logbuf.ServerCounters{
		{Name: "Amsterdam", TxBytes: 0, RxBytes: 0, ActiveStreams: 2},
		{Name: "Helsinki", TxBytes: 0, RxBytes: 0, ActiveStreams: 0},
	})
	ctrl.throughput.RecordDetailed(t0.Add(time.Second), 2000, 8000, 5, []logbuf.ServerCounters{
		{Name: "Amsterdam", TxBytes: 1500, RxBytes: 6000, ActiveStreams: 3},
		{Name: "Helsinki", TxBytes: 500, RxBytes: 2000, ActiveStreams: 2},
	})

	var all []mobileTrafficSample
	if err := json.Unmarshal([]byte(ctrl.GetTrafficHistoryJSON()), &all); err != nil {
		t.Fatalf("unmarshal traffic history: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 samples, got %d", len(all))
	}
	last := all[1]
	if last.ActiveStreams != 5 || last.RxBps != 8000 || last.Servers["Amsterdam"].RxBps != 6000 {
		t.Fatalf("unexpected detailed sample: %+v", last)
	}

	var perSrv []mobileTrafficSample
	if err := json.Unmarshal([]byte(ctrl.GetTrafficHistoryForServerJSON("Helsinki")), &perSrv); err != nil {
		t.Fatalf("unmarshal per-server traffic history: %v", err)
	}
	if len(perSrv) != 2 || perSrv[1].RxBps != 2000 || perSrv[1].ActiveStreams != 2 {
		t.Fatalf("unexpected Helsinki projection: %+v", perSrv)
	}

	canaryLink := makeValidTestLink(t, "SecretNode", "198.51.100.22:443")
	ctrl.logs.Add(logbuf.LevelDebug, "routing", "loaded rules for "+canaryLink)
	dbgJSON := ctrl.GetLogsJSON("debug", "")
	if !strings.Contains(dbgJSON, `"level":"debug"`) {
		t.Fatalf("expected debug log entry in %s", dbgJSON)
	}
	if strings.Contains(dbgJSON, "198.51.100.22") || strings.Contains(dbgJSON, canaryLink) {
		t.Fatalf("debug log leaked secret link: %s", dbgJSON)
	}
}

func TestImportPreviewMultiModeAndServerLibraryCRUD(t *testing.T) {
	ctrl := newTestController(t)
	link1 := makeValidTestLink(t, "Amsterdam", "203.0.113.10:443")
	link2 := makeValidTestLink(t, "Helsinki", "203.0.113.11:443")
	mixed := link1 + "\nnot-a-valid-link\n" + link2

	// Preview detects line-numbered error without leaking secret link.
	prevRaw := ctrl.PreviewImportJSON([]byte(mixed), false)
	if strings.Contains(prevRaw, link1) || strings.Contains(prevRaw, link2) {
		t.Fatalf("preview leaked raw link: %s", prevRaw)
	}
	var prev mobileImportPreview
	if err := json.Unmarshal([]byte(prevRaw), &prev); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if prev.OK || len(prev.Errors) == 0 || prev.Errors[0].Line != 2 {
		t.Fatalf("expected line 2 error in preview, got %+v", prev)
	}

	// Import two links as per_server profiles.
	twoLinks := link1 + "\n" + link2
	impRaw := ctrl.ImportWithModeJSON("", []byte(twoLinks), "per_server", false)
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil {
		t.Fatalf("unmarshal import: %v", err)
	}
	if !imp.OK || imp.AddedServers != 2 || len(imp.Profiles) != 2 {
		t.Fatalf("unexpected per_server import result: %+v", imp)
	}

	// List shared server library & verify zero secret leak.
	srvRaw := ctrl.ListServersJSON()
	if strings.Contains(srvRaw, "protom://") || strings.Contains(srvRaw, "203.0.113.10") {
		t.Fatalf("ListServersJSON leaked secret/address: %s", srvRaw)
	}
	var servers []mobileServerLibraryItem
	if err := json.Unmarshal([]byte(srvRaw), &servers); err != nil {
		t.Fatalf("unmarshal servers: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(servers))
	}

	// Rename & Duplicate server.
	if err := ctrl.RenameServer(servers[0].ID, "Amsterdam-Edge"); err != nil {
		t.Fatalf("RenameServer: %v", err)
	}
	dupRaw := ctrl.DuplicateServerJSON(servers[0].ID, "Amsterdam-Backup")
	var dup mobileServerOpResult
	if err := json.Unmarshal([]byte(dupRaw), &dup); err != nil || !dup.OK || dup.Server == nil {
		t.Fatalf("DuplicateServerJSON failed: %s", dupRaw)
	}

	// Delete server replacing references in profiles.
	delRaw := ctrl.DeleteServerJSON(servers[0].ID, dup.Server.ID, false)
	var del mobileServerDeleteResult
	if err := json.Unmarshal([]byte(delRaw), &del); err != nil || !del.OK {
		t.Fatalf("DeleteServerJSON with replacement failed: %s", delRaw)
	}
}

func TestProfileDetailRoutingRuleSetsAndDryRunEval(t *testing.T) {
	ctrl := newTestController(t)
	link1 := makeValidTestLink(t, "Warsaw", "203.0.113.20:443")
	link2 := makeValidTestLink(t, "Amsterdam", "203.0.113.21:443")

	impRaw := ctrl.ImportWithModeJSON("Home", []byte(link1+"\n"+link2), "combined_profile", false)
	var imp mobileMultiImportResult
	if err := json.Unmarshal([]byte(impRaw), &imp); err != nil || !imp.OK || len(imp.Profiles) != 1 {
		t.Fatalf("import combined failed: %s", impRaw)
	}
	pid := imp.Profiles[0].ID

	// Save custom RuleSet.
	rsSaveRaw := ctrl.SaveRuleSetJSON(`{"name":"Streaming","domain_suffixes":["twitch.tv"],"cidrs":["198.51.100.0/24"]}`)
	var rsOp mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(rsSaveRaw), &rsOp); err != nil || !rsOp.OK || rsOp.RuleSet == nil {
		t.Fatalf("SaveRuleSetJSON failed: %s", rsSaveRaw)
	}

	// Save profile detail with reordered servers, single mode, failover, and custom routing rules.
	var detail mobileProfileDetail
	if err := json.Unmarshal([]byte(ctrl.GetProfileDetailJSON(pid)), &detail); err != nil {
		t.Fatalf("GetProfileDetailJSON: %v", err)
	}
	if len(detail.ServerIDs) != 2 {
		t.Fatalf("expected 2 server IDs in detail, got %+v", detail)
	}
	detail.BalanceMode = "single"
	detail.Failover = true
	detail.ServerIDs = []string{detail.ServerIDs[1], detail.ServerIDs[0]}
	saveRaw := ctrl.SaveProfileDetailJSON(mustMarshalJSON(detail))
	var saveRes mobileProfileSaveResult
	if err := json.Unmarshal([]byte(saveRaw), &saveRes); err != nil || !saveRes.OK {
		t.Fatalf("SaveProfileDetailJSON failed: %s", saveRaw)
	}

	// Set ordered routing rules and evaluate dry-run domains.
	routingJSON := `{
		"rules": [
			{"id":"r1","name":"Twitch","domains":["suffix:twitch.tv"],"action":"server:Amsterdam"},
			{"id":"r2","name":"Local","cidrs":["10.0.0.0/8"],"action":"direct"}
		],
		"default_action":"proxy"
	}`
	if err := ctrl.SetProfileRoutingJSON(pid, routingJSON); err != nil {
		t.Fatalf("SetProfileRoutingJSON: %v", err)
	}

	var dec1 core.RouteDecision
	if err := json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "www.twitch.tv", "")), &dec1); err != nil {
		t.Fatalf("EvaluateRouteJSON twitch: %v", err)
	}
	if dec1.Outbound != "Amsterdam" || !dec1.Matched {
		t.Fatalf("expected www.twitch.tv -> Amsterdam, got %+v", dec1)
	}

	var dec2 core.RouteDecision
	if err := json.Unmarshal([]byte(ctrl.EvaluateRouteJSON(pid, "tcp", "10.1.2.3", "")), &dec2); err != nil {
		t.Fatalf("EvaluateRouteJSON LAN: %v", err)
	}
	if dec2.Outbound != "direct" {
		t.Fatalf("expected 10.1.2.3 -> direct, got %+v", dec2)
	}

	// Duplicate profile & delete custom rule set.
	dupProfRaw := ctrl.DuplicateProfileJSON(pid, "Home Copy")
	var dupProf mobileProfileSaveResult
	if err := json.Unmarshal([]byte(dupProfRaw), &dupProf); err != nil || !dupProf.OK || dupProf.Profile == nil {
		t.Fatalf("DuplicateProfileJSON failed: %s", dupProfRaw)
	}
	delRsRaw := ctrl.DeleteRuleSetJSON(rsOp.RuleSet.ID)
	var delRs mobileRuleSetOpResult
	if err := json.Unmarshal([]byte(delRsRaw), &delRs); err != nil || !delRs.OK {
		t.Fatalf("DeleteRuleSetJSON failed: %s", delRsRaw)
	}
}

func TestShorohAndWorkspaceSettingsPersistence(t *testing.T) {
	ctrl := newTestController(t)
	patch := `{"shoroh":{"enabled":false,"reduced_motion":true,"interactive":false},"wide_split_panels":false}`
	if err := ctrl.UpdateSettingsJSON(patch); err != nil {
		t.Fatalf("UpdateSettingsJSON: %v", err)
	}
	raw := ctrl.GetSettingsJSON()
	if !strings.Contains(raw, `"enabled":false`) || !strings.Contains(raw, `"reduced_motion":true`) || !strings.Contains(raw, `"cursor_reaction":false`) {
		t.Fatalf("unexpected settings JSON after Shoroh patch: %s", raw)
	}
}

func TestSubscriptionSyncSummaryDiffNames(t *testing.T) {
	sum := toSyncSummary(subscriptions.SyncResult{
		Added:        1,
		Updated:      2,
		Changed:      1,
		Unchanged:    1,
		Removed:      1,
		Total:        3,
		ProfileIDs:   []string{"p1", "p2"},
		ServerIDs:    []string{"s1", "s2"},
		AddedNames:   []string{"Helsinki"},
		UpdatedNames: []string{"Frankfurt"},
		RemovedNames: []string{"OldNode"},
	})
	raw := mustMarshalJSON(sum)
	if !strings.Contains(raw, `"added_names":["Helsinki"]`) ||
		!strings.Contains(raw, `"updated_names":["Frankfurt"]`) ||
		!strings.Contains(raw, `"removed_names":["OldNode"]`) ||
		!strings.Contains(raw, `"changed":1`) ||
		!strings.Contains(raw, `"unchanged":1`) {
		t.Fatalf("unexpected sync summary JSON: %s", raw)
	}
}
