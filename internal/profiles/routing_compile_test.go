package profiles_test

import (
	"slices"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
	"github.com/dracula-q/protoM-client/core"
	"github.com/dracula-q/protoM-client/internal/profiles"
	"github.com/dracula-q/protoM-client/internal/profiles/routingcompile"
)

func makeTestServerLink(name, addr string, seed byte) string {
	var uid [8]byte
	var psk, sec [32]byte
	uid[0] = seed
	psk[0] = seed + 1
	sec[0] = seed + 2
	return (config.Link{
		Name:          name,
		Server:        addr,
		Epoch:         "v1",
		UserID:        uid,
		PSK:           psk,
		DialectSecret: sec,
	}).String()
}

func TestBug1SplitTunnelParityAndOverrideWithoutConflict(t *testing.T) {
	splitExclude := core.SplitTunnelConfig{
		Mode:    core.SplitTunnelExclude,
		Domains: []string{"bypass.example", "*.subonly.example"},
		CIDRs:   []string{"203.0.113.0/24"},
		Apps:    []string{"local-backup"},
	}

	// 1. Profile with zero custom rules: BuildCoreRoutingConfig MUST match RoutingConfigFromSplit
	// so dry-run Route Check and live runtime agree 100% on bypass.example -> Direct!
	emptyMeta := profiles.ProfileMeta{
		ID:          "p-empty",
		Name:        "Plain Profile",
		ServerCount: 1,
		ServerNames: []string{"nl-ams-1"},
	}
	rcEmpty := routingcompile.BuildCoreRoutingConfig(emptyMeta, splitExclude, nil)

	for _, tc := range []struct {
		target core.RouteTarget
		want   core.RouteAction
	}{
		{core.RouteTarget{Network: "tcp", Host: "bypass.example", Port: 443}, core.RouteActionDirect},
		{core.RouteTarget{Network: "tcp", Host: "api.bypass.example", Port: 443}, core.RouteActionDirect},
		{core.RouteTarget{Network: "tcp", Host: "a.subonly.example", Port: 443}, core.RouteActionDirect},
		{core.RouteTarget{Network: "tcp", Host: "subonly.example", Port: 443}, core.RouteActionProxy},
		{core.RouteTarget{Network: "tcp", Host: "203.0.113.42", Port: 443}, core.RouteActionDirect},
		{core.RouteTarget{Network: "tcp", Host: "example.org", App: "local-backup", Port: 443}, core.RouteActionDirect},
		{core.RouteTarget{Network: "tcp", Host: "example.org", Port: 443}, core.RouteActionProxy},
	} {
		dec, err := core.EvaluateRoute(rcEmpty, tc.target)
		if err != nil {
			t.Fatalf("EvaluateRoute(%+v): %v", tc.target, err)
		}
		if dec.Action != tc.want {
			t.Fatalf("EvaluateRoute(%+v) action = %q, want %q (reason=%s rule=%s)", tc.target, dec.Action, tc.want, dec.Reason, dec.Rule)
		}
	}

	// 2. Profile with explicit server rules + attached RuleSets + single-domain Bypass VPN:
	//    - bypass.example MUST still evaluate to Direct.
	//    - explicit rule overriding a single-entry splitCfg MUST NOT trigger core.ErrConflictingRules!
	singleSplit := core.SplitTunnelConfig{
		Mode:    core.SplitTunnelExclude,
		Domains: []string{"override.example"},
	}
	overrideMeta := profiles.ProfileMeta{
		ID:          "p-override",
		Name:        "Override Profile",
		ServerCount: 2,
		ServerNames: []string{"Warsaw", "Amsterdam"},
		BalanceMode: "site",
		RuleSetIDs:  []string{profiles.BuiltinRuleSetBypassLANID},
		RoutingRules: []profiles.RouteRule{
			{
				ID:         "r-pin-override",
				Enabled:    true,
				MatchType:  profiles.RouteMatchDomainSuffix,
				Value:      "override.example",
				Action:     profiles.RouteActionServer,
				ServerName: "Warsaw",
				Strict:     true,
			},
		},
	}
	rcOverride := routingcompile.BuildCoreRoutingConfig(overrideMeta, singleSplit, profiles.BuiltinRuleSetTemplates())
	router, err := core.NewRouter(rcOverride, "Warsaw", "Amsterdam")
	if err != nil {
		t.Fatalf("NewRouter failed on profile rule overriding single split-exclude domain: %v", err)
	}
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "override.example"}); dec.Action != core.ServerAction("Warsaw") {
		t.Fatalf("override.example action = %q, want server:Warsaw", dec.Action)
	}
	if dec := router.Evaluate(core.RouteTarget{Network: "tcp", Host: "192.168.1.1"}); dec.Action != core.RouteActionDirect {
		t.Fatalf("192.168.1.1 action = %q, want direct", dec.Action)
	}
}

func TestBug2DisabledRuleSetNeverRoutesAndAttachmentStatusSync(t *testing.T) {
	store, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	srv, err := store.AddServerFromLink(makeTestServerLink("Amsterdam", "198.51.100.10:443", 0x10), "Amsterdam", "", nil)
	if err != nil {
		t.Fatalf("AddServerFromLink: %v", err)
	}

	// Create profile listing Bypass Iran in RuleSetIDs AND in an explicit RouteMatchRuleSet rule,
	// while Bypass Iran remains Enabled == false (its safe default!).
	prof, err := store.CreateProfile(profiles.ProfileSpec{
		Name:       "Desync Repro",
		ServerIDs:  []string{srv.ID},
		RuleSetIDs: []string{profiles.BuiltinRuleSetBypassLANID, profiles.BuiltinRuleSetBypassIranID},
		RoutingRules: []profiles.RouteRule{
			{
				ID:        "r-iran-set",
				Enabled:   true,
				MatchType: profiles.RouteMatchRuleSet,
				Value:     profiles.BuiltinRuleSetBypassIranID,
				Action:    profiles.RouteActionDirect,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	iranRS, err := store.GetRuleSet(profiles.BuiltinRuleSetBypassIranID)
	if err != nil {
		t.Fatalf("GetRuleSet(BypassIran): %v", err)
	}
	if iranRS.Enabled {
		t.Fatal("expected Bypass Iran to be disabled by default")
	}
	if got := profiles.RuleSetAttachmentStatus(iranRS, prof); got != profiles.RuleSetStatusAttachedDisabled {
		t.Fatalf("RuleSetAttachmentStatus = %q, want %q", got, profiles.RuleSetStatusAttachedDisabled)
	}

	// CRITICAL Bug 2 assertion: example.ir MUST route via Proxy (NOT Direct) while Bypass Iran is disabled!
	rcDisabled := routingcompile.BuildCoreRoutingConfig(prof, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, store.ListRuleSets())
	for _, host := range []string{"example.ir", "shaparak.ir", "digikala.com"} {
		dec, err := core.EvaluateRoute(rcDisabled, core.RouteTarget{Network: "tcp", Host: host, Port: 443})
		if err != nil {
			t.Fatalf("EvaluateRoute(%s): %v", host, err)
		}
		if dec.Action != core.RouteActionProxy {
			t.Fatalf("BUG 2 REGRESSION: disabled Bypass Iran routed %s as %q (rule=%q set=%q), want proxy!", host, dec.Action, dec.Rule, dec.RuleSet)
		}
	}

	// 1-click AttachRuleSetToProfile(..., attach=true) activates Bypass Iran on THIS profile
	// via per-profile RuleSetLinks WITHOUT mutating global RuleSet.Enabled (R1)!
	profAttached, iranEnabled, err := store.AttachRuleSetToProfile(prof.ID, profiles.BuiltinRuleSetBypassIranID, true)
	if err != nil {
		t.Fatalf("AttachRuleSetToProfile(true): %v", err)
	}
	if iranEnabled.Enabled {
		t.Fatal("R1 isolation: AttachRuleSetToProfile(true) must NOT mutate global RuleSet.Enabled")
	}
	if got := profiles.RuleSetAttachmentStatus(iranEnabled, profAttached); got != profiles.RuleSetStatusActive {
		t.Fatalf("RuleSetAttachmentStatus after attach = %q, want %q", got, profiles.RuleSetStatusActive)
	}

	rcActive := routingcompile.BuildCoreRoutingConfig(profAttached, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, store.ListRuleSets())
	for _, host := range []string{"example.ir", "shaparak.ir", "digikala.com"} {
		dec, err := core.EvaluateRoute(rcActive, core.RouteTarget{Network: "tcp", Host: host, Port: 443})
		if err != nil {
			t.Fatalf("EvaluateRoute(%s active): %v", host, err)
		}
		if dec.Action != core.RouteActionDirect {
			t.Fatalf("active Bypass Iran routed %s as %q, want direct", host, dec.Action)
		}
	}

	// Toggling SetRuleSetEnabled(false) switches status back to attached_disabled and stops routing .ir Direct.
	iranOff, err := store.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, false)
	if err != nil {
		t.Fatalf("SetRuleSetEnabled(false): %v", err)
	}
	if got := profiles.RuleSetAttachmentStatus(iranOff, profAttached); got != profiles.RuleSetStatusAttachedDisabled {
		t.Fatalf("status after SetRuleSetEnabled(false) = %q, want %q", got, profiles.RuleSetStatusAttachedDisabled)
	}
	rcOffAgain := routingcompile.BuildCoreRoutingConfig(profAttached, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, store.ListRuleSets())
	if dec, _ := core.EvaluateRoute(rcOffAgain, core.RouteTarget{Network: "tcp", Host: "example.ir"}); dec.Action != core.RouteActionProxy {
		t.Fatalf("disabled Bypass Iran still matched example.ir: %+v", dec)
	}

	// Detaching removes from both RuleSetIDs and RouteMatchRuleSet rules -> status not_attached!
	_, _ = store.SetRuleSetEnabled(profiles.BuiltinRuleSetBypassIranID, true)
	profDetached, iranStillOn, err := store.AttachRuleSetToProfile(prof.ID, profiles.BuiltinRuleSetBypassIranID, false)
	if err != nil {
		t.Fatalf("AttachRuleSetToProfile(false): %v", err)
	}
	if got := profiles.RuleSetAttachmentStatus(iranStillOn, profDetached); got != profiles.RuleSetStatusNotAttached {
		t.Fatalf("status after detach = %q, want %q", got, profiles.RuleSetStatusNotAttached)
	}
	rcDetached := routingcompile.BuildCoreRoutingConfig(profDetached, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, store.ListRuleSets())
	if dec, _ := core.EvaluateRoute(rcDetached, core.RouteTarget{Network: "tcp", Host: "example.ir"}); dec.Action != core.RouteActionProxy {
		t.Fatalf("detached Bypass Iran still matched example.ir: %+v", dec)
	}
}

func TestAppSplitExcludeIncludeAndDefaultRouteActionLosslessF02(t *testing.T) {
	dir := t.TempDir()
	store, err := profiles.OpenStore(profiles.StoreOptions{
		Dir:     dir,
		Backend: profiles.NewMemorySecretBackend(),
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	// Note: NewMemorySecretBackend marks store in-memory; test persistent lossless F02 via a persistent secret stub.
	_ = store

	pStore, err := profiles.OpenStore(profiles.StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore mem: %v", err)
	}
	srv, err := pStore.AddServerFromLink(makeTestServerLink("Helsinki", "198.51.100.20:443", 0x20), "Helsinki", "", nil)
	if err != nil {
		t.Fatalf("AddServer: %v", err)
	}

	// 1. AppSplit Exclude: firefox goes Direct even when Proxy AntiZapret is active!
	profExcl, err := pStore.CreateProfile(profiles.ProfileSpec{
		Name:               "App Exclude",
		ServerIDs:          []string{srv.ID},
		DefaultRouteAction: profiles.RouteActionProxy,
		RuleSetIDs:         []string{profiles.BuiltinRuleSetBypassLANID, profiles.BuiltinRuleSetProxyAntiZapretID},
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitExclude,
			Apps: []string{"firefox", "steam.exe"},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile AppExclude: %v", err)
	}
	_, _ = pStore.SetRuleSetEnabled(profiles.BuiltinRuleSetProxyAntiZapretID, true)

	rcExcl := routingcompile.BuildCoreRoutingConfig(profExcl, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if dec, err := core.EvaluateRoute(rcExcl, core.RouteTarget{Network: "tcp", Host: "youtube.com", App: "/usr/lib/firefox/firefox"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("excluded app firefox -> got (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcExcl, core.RouteTarget{Network: "tcp", Host: "store.steampowered.com", App: `C:\Program Files (x86)\Steam\steam.exe`}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("excluded app steam.exe -> got (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcExcl, core.RouteTarget{Network: "tcp", Host: "example.com", App: "curl"}); err != nil || dec.Action != core.RouteActionProxy {
		t.Fatalf("non-excluded app curl -> got (%+v, %v), want proxy", dec, err)
	}

	// 2. AppSplit Include: only telegram-desktop goes Proxy; LAN stays Direct; other apps fall back to Direct!
	profIncl, err := pStore.CreateProfile(profiles.ProfileSpec{
		Name:       "App Include",
		ServerIDs:  []string{srv.ID},
		RuleSetIDs: []string{profiles.BuiltinRuleSetBypassLANID},
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitInclude,
			Apps: []string{"telegram-desktop"},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile AppInclude: %v", err)
	}
	rcIncl := routingcompile.BuildCoreRoutingConfig(profIncl, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if dec, err := core.EvaluateRoute(rcIncl, core.RouteTarget{Network: "tcp", Host: "149.154.167.50", App: "/usr/bin/telegram-desktop"}); err != nil || dec.Action != core.RouteActionProxy {
		t.Fatalf("included app telegram-desktop internet -> got (%+v, %v), want proxy", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcIncl, core.RouteTarget{Network: "tcp", Host: "192.168.1.1", App: "/usr/bin/telegram-desktop"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("included app telegram-desktop LAN -> got (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcIncl, core.RouteTarget{Network: "tcp", Host: "example.org", App: "chromium"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("non-included app chromium -> got (%+v, %v), want direct", dec, err)
	}

	// 3. Legacy Direct fallback becomes VPN; renames preserve rules and credentials.
	blockQUIC := false
	profDirect, err := pStore.CreateProfile(profiles.ProfileSpec{
		Name:               "AntiZapret Custom",
		ServerIDs:          []string{srv.ID},
		DefaultRouteAction: profiles.RouteActionDirect,
		BlockQUIC:          &blockQUIC,
		DisableUDP:         true,
		SOCKS5Auth:         &config.SOCKS5Auth{Username: "u1", Password: "secret-f02-password"},
		RuleSetIDs:         []string{profiles.BuiltinRuleSetBypassLANID, profiles.BuiltinRuleSetProxyAntiZapretID},
		RoutingRules: []profiles.RouteRule{
			{
				ID:        "r-custom-ru",
				Enabled:   true,
				MatchType: profiles.RouteMatchDomain,
				Value:     ".рф",
				Action:    profiles.RouteActionDirect,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile DefaultRouteAction=direct: %v", err)
	}
	if profDirect.DefaultRouteAction != profiles.RouteActionProxy {
		t.Fatalf("DefaultRouteAction = %q, want proxy", profDirect.DefaultRouteAction)
	}
	if profDirect.RoutingRules[0].Value != "xn--p1ai" {
		t.Fatalf("expected .рф rule normalized to xn--p1ai, got %q", profDirect.RoutingRules[0].Value)
	}

	// Rename-only SaveProfile MUST preserve the migrated VPN fallback, auth, flags, and rules!
	afterSave, err := pStore.SaveProfile(profDirect.ID, profiles.ProfileSpec{
		ExpectedRevision: profDirect.Revision(),
		Name:             "AntiZapret Renamed",
	})
	if err != nil {
		t.Fatalf("SaveProfile rename: %v", err)
	}
	if afterSave.DefaultRouteAction != profiles.RouteActionProxy || !afterSave.HasAuth || !afterSave.DisableUDP || afterSave.BlockQUIC == nil || *afterSave.BlockQUIC {
		t.Fatalf("F02 loss on SaveProfile: %+v", afterSave)
	}
	if !slices.Equal(afterSave.RuleSetIDs, profDirect.RuleSetIDs) {
		t.Fatalf("RuleSetIDs lost: got %v, want %v", afterSave.RuleSetIDs, profDirect.RuleSetIDs)
	}

	// Rename-only PatchProfile MUST ALSO preserve the migrated VPN fallback!
	newName := "AntiZapret Patched"
	afterPatch, err := pStore.PatchProfile(profDirect.ID, profiles.ProfilePatch{
		ExpectedRevision: afterSave.Revision(),
		Name:             &newName,
	})
	if err != nil {
		t.Fatalf("PatchProfile rename: %v", err)
	}
	if afterPatch.DefaultRouteAction != profiles.RouteActionProxy {
		t.Fatalf("DefaultRouteAction lost on PatchProfile: %q", afterPatch.DefaultRouteAction)
	}

	rcAntiZapret := routingcompile.BuildCoreRoutingConfig(afterPatch, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if dec, _ := core.EvaluateRoute(rcAntiZapret, core.RouteTarget{Network: "tcp", Host: "youtube.com"}); dec.Action != core.RouteActionProxy {
		t.Fatalf("youtube.com under Proxy AntiZapret = %q, want proxy", dec.Action)
	}
	if dec, _ := core.EvaluateRoute(rcAntiZapret, core.RouteTarget{Network: "tcp", Host: "госуслуги.рф"}); dec.Action != core.RouteActionDirect {
		t.Fatalf("госуслуги.рф under .рф rule = %q, want direct", dec.Action)
	}
	if dec, _ := core.EvaluateRoute(rcAntiZapret, core.RouteTarget{Network: "tcp", Host: "unblocked.example.org"}); dec.Action != core.RouteActionProxy {
		t.Fatalf("unblocked.example.org with migrated fallback = %q, want proxy", dec.Action)
	}

	// 4. AppSplit Include ("Only via VPN") with EMPTY Apps list MUST default to Direct
	//    (not Proxy!) and activate ShouldUseProfileRouter so zero apps route through VPN!
	emptyIncludeMeta := profiles.ProfileMeta{
		ID:          "p-empty-include",
		Name:        "Empty App Include",
		ServerCount: 1,
		ServerNames: []string{"Helsinki"},
		AppSplit: profiles.AppSplitConfig{
			Mode: profiles.AppSplitInclude,
			Apps: nil,
		},
	}
	if !profiles.ShouldUseProfileRouter(emptyIncludeMeta) {
		t.Fatal("ShouldUseProfileRouter must be true for AppSplitInclude even with empty Apps")
	}
	rcEmptyIncl := routingcompile.BuildCoreRoutingConfig(emptyIncludeMeta, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, nil)
	if rcEmptyIncl.DefaultAction != core.RouteActionDirect {
		t.Fatalf("AppSplitInclude(empty) DefaultAction = %q, want direct", rcEmptyIncl.DefaultAction)
	}
	if dec, err := core.EvaluateRoute(rcEmptyIncl, core.RouteTarget{Network: "tcp", Host: "example.com", App: "firefox"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("AppSplitInclude(empty) firefox -> (%+v, %v), want direct", dec, err)
	}

	// 5. Dangling RouteMatchRuleSet referencing a deleted/missing custom RuleSet must be
	//    skipped cleanly instead of crashing core.NewRouter!
	danglingMeta := profiles.ProfileMeta{
		ID:          "p-dangling",
		Name:        "Dangling Set",
		ServerCount: 1,
		ServerNames: []string{"Helsinki"},
		RoutingRules: []profiles.RouteRule{{
			ID:        "r-dangling",
			Enabled:   true,
			MatchType: profiles.RouteMatchRuleSet,
			Value:     "deleted-custom-set-id",
			Action:    profiles.RouteActionDirect,
		}},
	}
	rcDangling := routingcompile.BuildCoreRoutingConfig(danglingMeta, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if dec, err := core.EvaluateRoute(rcDangling, core.RouteTarget{Network: "tcp", Host: "example.org"}); err != nil || dec.Action != core.RouteActionProxy {
		t.Fatalf("dangling RouteMatchRuleSet crashed or misrouted: (%+v, %v)", dec, err)
	}

	// 6. AppSplitInclude ("Only via VPN") combined with a "proxy" preset (ApplyRoutingPreset(PresetBypassRussia)
	//    sets DefaultRouteAction="proxy") MUST still route non-included apps Direct (and preserve .ru Direct +
	//    foreign hosts Proxy for included apps, and Direct for all apps when Apps is empty)!
	presetAppProf, err := pStore.CreateProfile(profiles.ProfileSpec{
		Name:      "Preset + AppInclude",
		ServerIDs: []string{srv.ID},
	})
	if err != nil {
		t.Fatalf("CreateProfile presetAppProf: %v", err)
	}
	presetAppProf, err = pStore.ApplyRoutingPreset(presetAppProf.ID, profiles.PresetBypassRussia)
	if err != nil {
		t.Fatalf("ApplyRoutingPreset(PresetBypassRussia): %v", err)
	}
	if effAct, _, _ := profiles.ResolveEffectiveCatchAll(presetAppProf, profiles.RouteActionProxy); effAct != profiles.RouteActionProxy {
		t.Fatalf("expected PresetBypassRussia effective catch-all=proxy, got %q", effAct)
	}
	inclCfg := profiles.AppSplitConfig{Mode: profiles.AppSplitInclude, Apps: []string{"telegram-desktop"}}
	presetAppProf, err = pStore.PatchProfile(presetAppProf.ID, profiles.ProfilePatch{
		ExpectedRevision: presetAppProf.Revision(),
		AppSplit:         &inclCfg,
	})
	if err != nil {
		t.Fatalf("PatchProfile AppSplitInclude: %v", err)
	}
	rcPresetIncl := routingcompile.BuildCoreRoutingConfig(presetAppProf, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if rcPresetIncl.DefaultAction != core.RouteActionDirect {
		t.Fatalf("PresetBypassRussia + AppSplitInclude DefaultAction = %q, want direct", rcPresetIncl.DefaultAction)
	}
	if dec, err := core.EvaluateRoute(rcPresetIncl, core.RouteTarget{Network: "tcp", Host: "example.org", App: "app_alpha"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("non-included app_alpha under PresetBypassRussia+AppSplitInclude -> (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcPresetIncl, core.RouteTarget{Network: "tcp", Host: "yandex.ru", App: "telegram-desktop"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("included telegram-desktop on yandex.ru under PresetBypassRussia -> (%+v, %v), want direct", dec, err)
	}
	if dec, err := core.EvaluateRoute(rcPresetIncl, core.RouteTarget{Network: "tcp", Host: "example.org", App: "telegram-desktop"}); err != nil || dec.Action != core.RouteActionProxy {
		t.Fatalf("included telegram-desktop on example.org -> (%+v, %v), want proxy", dec, err)
	}

	// Same with empty Apps list under PresetBypassRussia -> all apps go Direct!
	emptyInclCfg := profiles.AppSplitConfig{Mode: profiles.AppSplitInclude, Apps: nil}
	presetEmptyProf, err := pStore.PatchProfile(presetAppProf.ID, profiles.ProfilePatch{
		ExpectedRevision: presetAppProf.Revision(),
		AppSplit:         &emptyInclCfg,
	})
	if err != nil {
		t.Fatalf("PatchProfile empty AppSplitInclude: %v", err)
	}
	rcPresetEmpty := routingcompile.BuildCoreRoutingConfig(presetEmptyProf, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if dec, err := core.EvaluateRoute(rcPresetEmpty, core.RouteTarget{Network: "tcp", Host: "example.org", App: "telegram-desktop"}); err != nil || dec.Action != core.RouteActionDirect {
		t.Fatalf("PresetBypassRussia + empty AppSplitInclude -> (%+v, %v), want direct", dec, err)
	}

	// Obsolete global Block becomes VPN inside the scope; an empty selection
	// still captures no applications, rather than turning into a system blocker.
	blockAct := profiles.RouteActionBlock
	presetBlockProf, err := pStore.PatchProfile(presetEmptyProf.ID, profiles.ProfilePatch{
		ExpectedRevision:   presetEmptyProf.Revision(),
		DefaultRouteAction: &blockAct,
	})
	if err != nil {
		t.Fatalf("PatchProfile block: %v", err)
	}
	rcPresetBlock := routingcompile.BuildCoreRoutingConfig(presetBlockProf, core.SplitTunnelConfig{Mode: core.SplitTunnelDisabled}, pStore.ListRuleSets())
	if presetBlockProf.DefaultRouteAction != profiles.RouteActionProxy || rcPresetBlock.DefaultAction != core.RouteActionDirect {
		t.Fatalf("legacy Block + empty app include = (%q, %q), want (proxy, direct)", presetBlockProf.DefaultRouteAction, rcPresetBlock.DefaultAction)
	}
}
