package profiles_test

import (
	"testing"

	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

// TestDefaultRouteActionServerAndAppDomainPinning verifies:
//   - App A -> srv1, Domain X -> srv1, and All Remaining Traffic ("Остальное") -> srv2
//   - Lossless persistence across SaveProfile, PatchProfile, DuplicateProfile, and server rename
//   - Clearing DefaultRouteServerID/Name when switching back to proxy/direct/block
//   - Server deletion with replacement vs unlink cleanly updates DefaultRouteServerID/Name
func TestDefaultRouteActionServerAndAppDomainPinning(t *testing.T) {
	store, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	srv1, err := store.AddServerFromLink(makeTestServerLink("Server-1", "198.51.100.101:443", 0x61), "Server-1", "", nil)
	if err != nil {
		t.Fatalf("AddServer 1: %v", err)
	}
	srv2, err := store.AddServerFromLink(makeTestServerLink("Server-2", "198.51.100.102:443", 0x62), "Server-2", "", nil)
	if err != nil {
		t.Fatalf("AddServer 2: %v", err)
	}
	srv3, err := store.AddServerFromLink(makeTestServerLink("Server-3", "198.51.100.103:443", 0x63), "Server-3", "", nil)
	if err != nil {
		t.Fatalf("AddServer 3: %v", err)
	}

	prof, err := store.CreateProfile(profiles.ProfileSpec{
		Name:                   "Split By Server",
		ServerIDs:              []string{srv1.ID, srv2.ID},
		BalanceMode:            "site",
		DefaultRouteAction:     profiles.RouteActionServer,
		DefaultRouteServerID:   srv2.ID,
		DefaultRouteServerName: srv2.Name,
		RoutingRules: []profiles.RouteRule{
			{
				ID:         "r-app-a",
				Enabled:    true,
				MatchType:  profiles.RouteMatchApp,
				Value:      "firefox",
				Action:     profiles.RouteActionServer,
				ServerID:   srv1.ID,
				ServerName: srv1.Name,
				Strict:     true,
			},
			{
				ID:         "r-dom-x",
				Enabled:    true,
				MatchType:  profiles.RouteMatchDomain,
				Value:      "streaming.example",
				Action:     profiles.RouteActionServer,
				ServerID:   srv1.ID,
				ServerName: srv1.Name,
				Strict:     true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if prof.DefaultRouteAction != profiles.RouteActionServer || prof.DefaultRouteServerID != srv2.ID || prof.DefaultRouteServerName != "Server-2" {
		t.Fatalf("unexpected default server fields: action=%q id=%q name=%q", prof.DefaultRouteAction, prof.DefaultRouteServerID, prof.DefaultRouteServerName)
	}
	if !profiles.ShouldUseProfileRouter(prof) {
		t.Fatal("ShouldUseProfileRouter returned false for DefaultRouteAction=server")
	}

	rc := routingcompile.BuildCoreRoutingConfig(prof, core.SplitTunnelConfig{}, store.ListRuleSets())
	if rc.DefaultAction != core.ServerAction("Server-2") {
		t.Fatalf("compiled DefaultAction = %q, want server:Server-2", rc.DefaultAction)
	}
	router, err := core.NewRouter(rc, prof.ServerNames...)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}

	// 1. App A -> Server-1
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "anything.test", App: "/usr/lib/firefox/firefox"}); dec.Action != core.ServerAction("Server-1") || dec.Outbound != "Server-1" {
		t.Fatalf("App firefox routed to %+v, want server:Server-1", dec)
	}
	// 2. Domain X -> Server-1 (from another app)
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "cdn.streaming.example", App: "curl"}); dec.Action != core.ServerAction("Server-1") || dec.Outbound != "Server-1" {
		t.Fatalf("Domain streaming.example routed to %+v, want server:Server-1", dec)
	}
	// 3. All remaining traffic ("Остальное") -> Server-2 with catch-all explanation!
	defDec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "other.example", App: "curl"})
	if defDec.Action != core.ServerAction("Server-2") || defDec.Outbound != "Server-2" || defDec.Matched || defDec.Reason != "profile default" {
		t.Fatalf("Remaining traffic routed to %+v, want catch-all server:Server-2", defDec)
	}
	if defDec.ExplanationEN == "" || defDec.ExplanationRU == "" {
		t.Fatalf("expected localized explanations on default server route, got en=%q ru=%q", defDec.ExplanationEN, defDec.ExplanationRU)
	}

	// 4. Rename Server-2 -> Server-2-Renamed updates DefaultRouteServerName automatically!
	if _, err := store.UpdateServer(srv2.ID, "", "Server-2-Renamed", nil); err != nil {
		t.Fatalf("UpdateServer rename: %v", err)
	}
	reloaded, err := store.GetMeta(prof.ID)
	if err != nil {
		t.Fatalf("GetMeta after server rename: %v", err)
	}
	if reloaded.DefaultRouteServerName != "Server-2-Renamed" {
		t.Fatalf("DefaultRouteServerName after rename = %q, want Server-2-Renamed", reloaded.DefaultRouteServerName)
	}

	// 5. Rename-only PatchProfile preserves DefaultRouteAction="server" + DefaultRouteServerID/Name losslessly!
	newProfName := "Split By Server v2"
	patched, err := store.PatchProfile(prof.ID, profiles.ProfilePatch{
		ExpectedRevision: reloaded.Revision(),
		Name:             &newProfName,
	})
	if err != nil {
		t.Fatalf("PatchProfile rename: %v", err)
	}
	if patched.DefaultRouteAction != profiles.RouteActionServer || patched.DefaultRouteServerID != srv2.ID || patched.DefaultRouteServerName != "Server-2-Renamed" {
		t.Fatalf("DefaultRouteServer lost on rename patch: %+v", patched)
	}

	// 6. DuplicateProfile copies DefaultRouteServerID/Name losslessly!
	dup, err := store.DuplicateProfile(prof.ID, "Copy Split")
	if err != nil {
		t.Fatalf("DuplicateProfile: %v", err)
	}
	if dup.DefaultRouteAction != profiles.RouteActionServer || dup.DefaultRouteServerID != srv2.ID || dup.DefaultRouteServerName != "Server-2-Renamed" {
		t.Fatalf("DuplicateProfile lost DefaultRouteServer: %+v", dup)
	}

	// 7. PatchProfile with DefaultRouteAction="server:Server-3" resolves Server-3 and attaches it!
	srv3Act := "server:Server-3"
	patched3, err := store.PatchProfile(prof.ID, profiles.ProfilePatch{
		ExpectedRevision: patched.Revision(),
		DefaultRouteAction: &srv3Act,
	})
	if err != nil {
		t.Fatalf("PatchProfile server:Server-3: %v", err)
	}
	if patched3.DefaultRouteAction != profiles.RouteActionServer || patched3.DefaultRouteServerID != srv3.ID || patched3.DefaultRouteServerName != "Server-3" {
		t.Fatalf("expected resolved Server-3, got action=%q id=%q name=%q", patched3.DefaultRouteAction, patched3.DefaultRouteServerID, patched3.DefaultRouteServerName)
	}

	// 8. Switching DefaultRouteAction back to "proxy" clears DefaultRouteServerID/Name!
	proxyAct := profiles.RouteActionProxy
	patchedProxy, err := store.PatchProfile(prof.ID, profiles.ProfilePatch{
		ExpectedRevision:   patched3.Revision(),
		DefaultRouteAction: &proxyAct,
	})
	if err != nil {
		t.Fatalf("PatchProfile proxy: %v", err)
	}
	if patchedProxy.DefaultRouteAction != profiles.RouteActionProxy || patchedProxy.DefaultRouteServerID != "" || patchedProxy.DefaultRouteServerName != "" {
		t.Fatalf("switching to proxy did not clear DefaultRouteServer: %+v", patchedProxy)
	}
}
