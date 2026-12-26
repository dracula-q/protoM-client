package profiles

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	config "github.com/dracula-q/protoM/apis/profile"
)

func boolPtr(v bool) *bool    { return &v }
func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func assertOnlyNameAndVersionChanged(t *testing.T, before, after ProfileMeta, wantName string) {
	t.Helper()
	if after.Name != wantName {
		t.Fatalf("Name = %q, want %q", after.Name, wantName)
	}
	if after.SecretVer <= before.SecretVer {
		t.Fatalf("SecretVer did not advance: before=%d after=%d", before.SecretVer, after.SecretVer)
	}
	normBefore := before.Clone()
	normAfter := after.Clone()
	normBefore.Name = ""
	normAfter.Name = ""
	normBefore.SecretVer = 0
	normAfter.SecretVer = 0
	normBefore.SecretRef = ""
	normAfter.SecretRef = ""
	normBefore.BlobFile = ""
	normAfter.BlobFile = ""
	normBefore.UpdatedAt = normBefore.CreatedAt
	normAfter.UpdatedAt = normAfter.CreatedAt

	if !reflect.DeepEqual(normBefore, normAfter) {
		t.Fatalf("F02 loss detected!\nbefore: %+v\nafter:  %+v", normBefore, normAfter)
	}
}

func TestF02LosslessProfileAndRulesPersistence(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	// Create two custom RuleSets to verify multi-set order preservation.
	rsA, err := store.UpsertRuleSet(RuleSet{
		Name:          "Set Alpha",
		Source:        RuleSetSourceManual,
		Enabled:       true,
		DefaultAction: RouteActionDirect,
		Suffixes:      []string{"alpha.example"},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet A: %v", err)
	}
	rsB, err := store.UpsertRuleSet(RuleSet{
		Name:          "Set Beta",
		Source:        RuleSetSourceManual,
		Enabled:       true,
		DefaultAction: RouteActionProxy,
		Domains:       []string{"exact.beta.example"},
	})
	if err != nil {
		t.Fatalf("UpsertRuleSet B: %v", err)
	}

	warsaw := sampleLink("Warsaw", "198.51.100.10:443", 0x10)
	amsterdam := sampleLink("Amsterdam", "198.51.100.20:443", 0x20)
	helsinki := sampleLink("Helsinki", "198.51.100.30:443", 0x30)

	const canaryAuthPass = "canary-socks-secret-f02-xyz987"

	// Exact F02 scenario JSON on 3 exits:
	// balance.mode=site, active=0, block_quic=false, disable_udp=true, idle_reap_sec=45, rotation.sec=300
	// plus failover=false, idle_junk_sec=20, full rotation fields, proxy auth, IP+domain pins,
	// disabled rule with Strict+Comment+exact match, non-alphabetical RuleSetIDs, AppSplit, SubscriptionID.
	rawJSON := `{
		"name": "Streams Original",
		"socks5": "127.0.0.1:1089",
		"http": "127.0.0.1:8089",
		"socks5_auth": {"username": "streamer", "password": "` + canaryAuthPass + `"},
		"links": [
			"` + warsaw.String() + `",
			"` + amsterdam.String() + `",
			"` + helsinki.String() + `"
		],
		"balance": {
			"mode": "site",
			"active": 0,
			"failover": false,
			"pin": {
				"2001:db8::8888": "Helsinki",
				"twitch.tv": "Amsterdam"
			}
		},
		"block_quic": false,
		"disable_udp": true,
		"idle_reap_sec": 45,
		"idle_junk_sec": 20,
		"rotation": {
			"bytes": 1048576,
			"sec": 300,
			"streams": 32,
			"hold_ms": 15,
			"grace_sec": 10
		},
		"routing_rules": [
			{
				"id": "rule-disabled-strict",
				"enabled": false,
				"match_type": "domain_exact",
				"value": "staging.twitch.tv",
				"action": "server",
				"server_name": "Warsaw",
				"strict": true,
				"comment": "keep disabled staging pin"
			},
			{
				"id": "rule-google-hel",
				"enabled": true,
				"match_type": "domain_suffix",
				"value": "google.com",
				"action": "server",
				"server_name": "Helsinki",
				"strict": true,
				"comment": "search pin"
			}
		],
		"rule_set_ids": ["` + rsB.ID + `", "` + rsA.ID + `"],
		"app_split": {
			"mode": "exclude",
			"apps": ["org.mozilla.firefox", "com.valvesoftware.steam"]
		}
	}`

	impRes, err := store.ImportBundle([]byte(rawJSON), BundleImportOptions{
		SubscriptionID: "sub-f02",
		ModeDefaults: ModeDefaults{
			DefaultMode:      "tun",
			AllowEmptySOCKS5: true,
		},
	})
	if err != nil {
		t.Fatalf("ImportBundle F02 JSON: %v", err)
	}
	profID := impRes.PrimaryProfileID
	orig, err := store.GetMeta(profID)
	if err != nil {
		t.Fatalf("GetMeta orig: %v", err)
	}

	// Confirm initial imported values match F02 setup (including IPv6 pin -> CIDR /128).
	if orig.BalanceMode != "site" || orig.BalanceActive != 0 || orig.Failover == nil || *orig.Failover {
		t.Fatalf("unexpected initial balance: mode=%q active=%d failover=%v", orig.BalanceMode, orig.BalanceActive, orig.Failover)
	}
	if orig.BlockQUIC == nil || *orig.BlockQUIC || !orig.DisableUDP || orig.IdleReapSec != 45 || orig.IdleJunkSec != 20 {
		t.Fatalf("unexpected initial transport flags: %+v", orig)
	}
	if orig.Rotation == nil || orig.Rotation.Sec != 300 || orig.Rotation.Bytes != 1048576 || orig.Rotation.Streams != 32 || orig.Rotation.HoldMs != 15 || orig.Rotation.GraceSec != 10 {
		t.Fatalf("unexpected initial rotation: %+v", orig.Rotation)
	}
	if !slices.Equal(orig.RuleSetIDs, []string{rsB.ID, rsA.ID}) {
		t.Fatalf("initial RuleSetIDs order lost: got %v, want [%s %s]", orig.RuleSetIDs, rsB.ID, rsA.ID)
	}
	if len(orig.RoutingRules) != 4 {
		t.Fatalf("expected 4 routing rules (2 pins + 2 extra), got %+v", orig.RoutingRules)
	}
	if orig.RoutingRules[0].MatchType != RouteMatchCIDR || orig.RoutingRules[0].Value != "2001:db8::8888/128" || !orig.RoutingRules[0].Strict {
		t.Fatalf("IPv6 pin did not migrate to strict CIDR /128: %+v", orig.RoutingRules[0])
	}
	if orig.RoutingRules[2].Enabled || !orig.RoutingRules[2].Strict || orig.RoutingRules[2].Comment != "keep disabled staging pin" || orig.RoutingRules[2].MatchType != RouteMatchDomainExact || orig.RoutingRules[2].ServerID == "" {
		t.Fatalf("disabled strict rule fields lost on import: %+v", orig.RoutingRules[2])
	}

	// 1. Rename-only via partial UI-style ProfileSpec (the exact F02 reproducer!).
	partialUISpec := ProfileSpec{
		ExpectedRevision: orig.Revision(),
		Name:             "Streams Renamed UI",
		ServerIDs:        slices.Clone(orig.ServerIDs),
		BalanceMode:      orig.BalanceMode,
		BalanceActive:    0, // "All"
		Failover:         boolPtr(false),
	}
	afterUISave, err := store.SaveProfile(profID, partialUISpec)
	if err != nil {
		t.Fatalf("SaveProfile partialUISpec: %v", err)
	}
	assertOnlyNameAndVersionChanged(t, orig, afterUISave, "Streams Renamed UI")

	// 2. Rename-only via minimal SaveProfile(ProfileSpec{Name: ...}).
	afterMinSave, err := store.SaveProfile(profID, ProfileSpec{
		ExpectedRevision: afterUISave.Revision(),
		Name:             "Streams Minimal Rename",
	})
	if err != nil {
		t.Fatalf("SaveProfile minimal: %v", err)
	}
	assertOnlyNameAndVersionChanged(t, afterUISave, afterMinSave, "Streams Minimal Rename")

	// 3. Rename-only via PatchProfile.
	afterPatch, err := store.PatchProfile(profID, ProfilePatch{
		ExpectedRevision: afterMinSave.Revision(),
		Name:             strPtr("Streams Patched Name"),
	})
	if err != nil {
		t.Fatalf("PatchProfile rename: %v", err)
	}
	assertOnlyNameAndVersionChanged(t, afterMinSave, afterPatch, "Streams Patched Name")

	// 4. Reopen store from disk (restart reload) and verify both metadata AND decrypted Config/Secrets.
	reopened, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	reloadedMeta, err := reopened.GetMeta(profID)
	if err != nil {
		t.Fatalf("GetMeta after reopen: %v", err)
	}
	assertOnlyNameAndVersionChanged(t, orig, reloadedMeta, "Streams Patched Name")

	loaded, err := reopened.Load(profID)
	if err != nil {
		t.Fatalf("Load after reopen: %v", err)
	}
	if loaded.Config.Balance.Mode != "site" || loaded.Config.Balance.Active != 0 || loaded.Config.Balance.FailoverOn() {
		t.Fatalf("loaded Balance clobbered: %+v", loaded.Config.Balance)
	}
	if loaded.Config.QUICBlocked() || !loaded.Config.DisableUDP || loaded.Config.IdleReapSec != 45 || loaded.Config.IdleJunkSec != 20 {
		t.Fatalf("loaded QUIC/UDP/Idle clobbered: block_quic=%v disable_udp=%v reap=%d junk=%d",
			loaded.Config.QUICBlocked(), loaded.Config.DisableUDP, loaded.Config.IdleReapSec, loaded.Config.IdleJunkSec)
	}
	if loaded.Config.Rotation != (config.Rotation{Bytes: 1048576, Sec: 300, Streams: 32, HoldMs: 15, GraceSec: 10}) {
		t.Fatalf("loaded Rotation clobbered: %+v", loaded.Config.Rotation)
	}
	if loaded.Config.SOCKS5 != "127.0.0.1:1089" || loaded.Config.HTTP != "127.0.0.1:8089" {
		t.Fatalf("loaded proxy listeners clobbered: socks5=%q http=%q", loaded.Config.SOCKS5, loaded.Config.HTTP)
	}
	if loaded.Config.SOCKS5Auth == nil || loaded.Config.SOCKS5Auth.Username != "streamer" || loaded.Config.SOCKS5Auth.Password != canaryAuthPass {
		t.Fatalf("loaded SOCKS5Auth lost: %+v", loaded.Config.SOCKS5Auth)
	}

	// Verify canary password NEVER appears in profiles.json on disk.
	rawIndex, err := os.ReadFile(reopened.IndexPath())
	if err != nil {
		t.Fatalf("read profiles.json: %v", err)
	}
	if strings.Contains(string(rawIndex), canaryAuthPass) {
		t.Fatalf("SECRET LEAK: canary SOCKS5Auth password found in profiles.json!")
	}
}

func TestF02NullVsFalseActiveZeroEmptyCollectionsRollbackAndConflicts(t *testing.T) {
	dir := t.TempDir()
	backend := newFakePersistentBackend()
	store, err := OpenStore(StoreOptions{Dir: dir, Backend: backend})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	s1, _ := store.AddServerFromLink(sampleLink("Warsaw", "198.51.100.1:443", 0x01).String(), "Warsaw", "", nil)
	s2, _ := store.AddServerFromLink(sampleLink("Amsterdam", "198.51.100.2:443", 0x02).String(), "Amsterdam", "", nil)

	// Start with active=2, BlockQUIC=nil (null -> default true), Failover=nil (null -> default true), 1 rule, 1 ruleSet, AppSplit.
	p, err := store.CreateProfile(ProfileSpec{
		Name:          "Edge Cases",
		ServerIDs:     []string{s1.ID, s2.ID},
		BalanceMode:   "site",
		BalanceActive: 2,
		Failover:      nil,
		BlockQUIC:     nil,
		DisableUDP:    true,
		IdleReapSec:   30,
		RuleSetIDs:    []string{BuiltinRuleSetBypassLANID},
		RoutingRules: []RouteRule{{
			ID:        "r-last",
			Enabled:   false,
			MatchType: RouteMatchDomainExact,
			Value:     "only.example.org",
			Action:    RouteActionServer,
			ServerID:  s2.ID,
			Strict:    true,
			Comment:   "sole rule",
		}},
		AppSplit: AppSplitConfig{
			Mode: AppSplitInclude,
			Apps: []string{"org.telegram.messenger"},
		},
	})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if p.BlockQUIC != nil || p.Failover != nil {
		t.Fatalf("expected nil BlockQUIC & Failover on null init, got block_quic=%v failover=%v", p.BlockQUIC, p.Failover)
	}

	// Transition Active: 2 -> 0 ("All"), BlockQUIC: nil -> false, DisableUDP: true -> false, IdleReapSec: 30 -> 0.
	p2, err := store.PatchProfile(p.ID, ProfilePatch{
		ExpectedRevision: p.Revision(),
		BalanceActive:    intPtr(0),
		BlockQUIC:        boolPtr(false),
		DisableUDP:       boolPtr(false),
		IdleReapSec:      intPtr(0),
	})
	if err != nil {
		t.Fatalf("PatchProfile 0/false: %v", err)
	}
	if p2.BalanceActive != 0 || p2.BlockQUIC == nil || *p2.BlockQUIC || p2.DisableUDP || p2.IdleReapSec != 0 {
		t.Fatalf("0/false patch failed: %+v", p2)
	}
	// Disabled rule must still be intact and disabled!
	if len(p2.RoutingRules) != 1 || p2.RoutingRules[0].Enabled || !p2.RoutingRules[0].Strict || p2.RoutingRules[0].Comment != "sole rule" {
		t.Fatalf("disabled rule mutated during general patch: %+v", p2.RoutingRules)
	}

	// Explicitly delete the last remaining rule, clear RuleSetIDs, clear BlockQUIC back to nil, and disable AppSplit.
	emptyRules := []RouteRule{}
	emptySets := []string{}
	p3, err := store.PatchProfile(p.ID, ProfilePatch{
		ExpectedRevision: p2.Revision(),
		ClearBlockQUIC:   true,
		RoutingRules:     &emptyRules,
		RuleSetIDs:       &emptySets,
		AppSplit:         &AppSplitConfig{Mode: AppSplitDisabled},
	})
	if err != nil {
		t.Fatalf("PatchProfile clear collections: %v", err)
	}
	if len(p3.RoutingRules) != 0 || len(p3.RuleSetIDs) != 0 || p3.BlockQUIC != nil || p3.AppSplit.NormalizedMode() != AppSplitDisabled || len(p3.AppSplit.Apps) != 0 {
		t.Fatalf("expected empty rules/sets/block_quic/app_split, got %+v", p3)
	}

	// Also verify SaveProfile with non-nil empty []RouteRule{} deletes the last rule!
	pWithRule, err := store.PatchProfile(p.ID, ProfilePatch{
		ExpectedRevision: p3.Revision(),
		RoutingRules: &[]RouteRule{{
			Enabled:   true,
			MatchType: RouteMatchDomain,
			Value:     "temp.example",
			Action:    RouteActionDirect,
		}},
	})
	if err != nil || len(pWithRule.RoutingRules) != 1 {
		t.Fatalf("re-add 1 rule failed: %v %+v", err, pWithRule.RoutingRules)
	}
	pClearedViaSave, err := store.SaveProfile(p.ID, ProfileSpec{
		ExpectedRevision: pWithRule.Revision(),
		Name:             pWithRule.Name,
		RoutingRules:     []RouteRule{},
	})
	if err != nil || len(pClearedViaSave.RoutingRules) != 0 {
		t.Fatalf("SaveProfile with []RouteRule{} did not delete last rule: err=%v rules=%+v", err, pClearedViaSave.RoutingRules)
	}

	// Validation failure must roll back cleanly without advancing Revision or mutating state.
	revBeforeBad := pClearedViaSave.Revision()
	_, err = store.PatchProfile(p.ID, ProfilePatch{
		ExpectedRevision: revBeforeBad,
		SOCKS5:           strPtr("0.0.0.0:1080"), // external listen without AllowExternalListen
	})
	if err == nil {
		t.Fatal("expected external listen validation error")
	}
	afterBad, err := store.GetMeta(p.ID)
	if err != nil || afterBad.Revision() != revBeforeBad || afterBad.SOCKS5 != pClearedViaSave.SOCKS5 {
		t.Fatalf("state mutated after failed validation: got %+v, want rev=%d", afterBad, revBeforeBad)
	}

	// Stale ExpectedRevision on same Store instance MUST return ErrProfileConflict!
	_, err = store.SaveProfile(p.ID, ProfileSpec{
		ExpectedRevision: p.Revision(), // stale v1!
		Name:             "Stale Draft Overwrite",
	})
	if !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("expected ErrProfileConflict on stale ExpectedRevision, got %v", err)
	}
	if cur, _ := store.GetMeta(p.ID); cur.Name != "Edge Cases" {
		t.Fatalf("stale draft overwrote profile name: %q", cur.Name)
	}
}

func TestF02SubscriptionSyncConflictAndMemoryOnlyPreservation(t *testing.T) {
	// 1. Subscription sync preserves user SOCKS5Auth + rules + flags, and rejects stale pre-sync UI drafts!
	store, err := OpenStore(StoreOptions{MemoryOnly: true})
	if err != nil {
		t.Fatalf("OpenStore memory-only: %v", err)
	}

	n1v1 := sampleLink("SubNode-1", "198.51.100.50:443", 0x51)
	if _, err := store.SyncSubscriptionFeed("sub-live", []SyncFeedEntry{{Name: "SubProfile", Raw: []byte(n1v1.String())}}); err != nil {
		t.Fatalf("initial SyncSubscriptionFeed: %v", err)
	}
	profs := store.List()
	if len(profs) != 1 {
		t.Fatalf("expected 1 profile, got %d", len(profs))
	}
	subProf := profs[0]

	// User customizes the subscription profile with SOCKS5Auth, BlockQUIC=false, DisableUDP=true, Rotation, and a disabled rule.
	customized, err := store.PatchProfile(subProf.ID, ProfilePatch{
		ExpectedRevision: subProf.Revision(),
		BlockQUIC:        boolPtr(false),
		DisableUDP:       boolPtr(true),
		IdleReapSec:      intPtr(45),
		Rotation:         &config.Rotation{Sec: 300},
		SOCKS5Auth:       &config.SOCKS5Auth{Username: "u1", Password: "secret-sub-proxy-pass"},
		RoutingRules: &[]RouteRule{{
			ID:        "custom-disabled",
			Enabled:   false,
			MatchType: RouteMatchDomainExact,
			Value:     "custom.local",
			Action:    RouteActionDirect,
			Comment:   "user note",
		}},
	})
	if err != nil {
		t.Fatalf("customize sub profile: %v", err)
	}
	staleDraftRev := customized.Revision()

	// No-op subscription poll (identical link) must NOT clobber customizations OR trigger false conflict!
	diffNoop, err := store.SyncSubscriptionFeed("sub-live", []SyncFeedEntry{{Name: "SubProfile", Raw: []byte(n1v1.String())}})
	if err != nil || diffNoop.Changed != 0 || diffNoop.Unchanged != 1 {
		t.Fatalf("noop sync unexpected diff=%+v err=%v", diffNoop, err)
	}
	afterNoop, _ := store.GetMeta(subProf.ID)
	if afterNoop.Revision() != staleDraftRev {
		t.Fatalf("noop subscription sync unnecessarily bumped revision: got %d, want %d", afterNoop.Revision(), staleDraftRev)
	}

	// Real subscription change (node IP rotates) advances Revision while preserving user's auth, flags, and disabled rules!
	n1v2 := sampleLink("SubNode-1", "203.0.113.77:8443", 0x51)
	diffRot, err := store.SyncSubscriptionFeed("sub-live", []SyncFeedEntry{{Name: "SubProfile", Raw: []byte(n1v2.String())}})
	if err != nil || diffRot.Changed != 1 {
		t.Fatalf("rotated sync unexpected diff=%+v err=%v", diffRot, err)
	}

	// Stale UI draft opened before the IP rotation MUST fail with ErrProfileConflict!
	if _, err := store.PatchProfile(subProf.ID, ProfilePatch{
		ExpectedRevision: staleDraftRev,
		Name:             strPtr("Stale Pre-Sync Name"),
	}); !errors.Is(err, ErrProfileConflict) {
		t.Fatalf("expected ErrProfileConflict after subscription IP rotation, got %v", err)
	}

	// Verify rotated server address AND all user customizations (including SOCKS5Auth!) survived intact in memory-only mode.
	loaded, err := store.Load(subProf.ID)
	if err != nil {
		t.Fatalf("Load after rotated sync: %v", err)
	}
	if loaded.Servers[0].Server != "203.0.113.77:8443" {
		t.Fatalf("expected rotated server IP, got %q", loaded.Servers[0].Server)
	}
	if loaded.Config.QUICBlocked() || !loaded.Config.DisableUDP || loaded.Config.IdleReapSec != 45 || loaded.Config.Rotation.Sec != 300 {
		t.Fatalf("user transport settings lost after subscription sync: %+v", loaded.Config)
	}
	if loaded.Config.SOCKS5Auth == nil || loaded.Config.SOCKS5Auth.Password != "secret-sub-proxy-pass" {
		t.Fatalf("user SOCKS5Auth lost after link-based subscription sync: %+v", loaded.Config.SOCKS5Auth)
	}
	if len(loaded.Meta.RoutingRules) != 1 || loaded.Meta.RoutingRules[0].Enabled || loaded.Meta.RoutingRules[0].Comment != "user note" {
		t.Fatalf("user disabled rule lost after subscription sync: %+v", loaded.Meta.RoutingRules)
	}

	// Re-loading fresh revision allows user edit to succeed cleanly.
	if _, err := store.PatchProfile(subProf.ID, ProfilePatch{
		ExpectedRevision: loaded.Meta.Revision(),
		Name:             strPtr("SubProfile Fresh Edit"),
	}); err != nil {
		t.Fatalf("fresh post-sync PatchProfile failed: %v", err)
	}
}
